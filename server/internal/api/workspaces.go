package api

import (
	"errors"
	"net/http"
	"regexp"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"meown/server/internal/store"
)

const inviteTTL = 7 * 24 * time.Hour

var channelNameRE = regexp.MustCompile(`^[a-z0-9][a-z0-9_-]{0,39}$`)


// requireRole loads the caller's workspace role and checks it is one of allowed.
// Non-members get a 404 so workspace ids don't leak.
func (a *API) requireRole(w http.ResponseWriter, r *http.Request, wsID int64, allowed ...string) (string, bool) {
	role, err := a.store.Role(r.Context(), wsID, currentUser(r).ID)
	if errors.Is(err, store.ErrNotFound) {
		writeError(w, http.StatusNotFound, "workspace_not_found", "no such workspace")
		return "", false
	}
	if err != nil {
		a.internal(w, r, err)
		return "", false
	}
	for _, ok := range allowed {
		if role == ok {
			return role, true
		}
	}
	writeError(w, http.StatusForbidden, "forbidden", "your role in this workspace can't do that")
	return "", false
}

// publishConversation sends the channel's current state to its members.
func (a *API) publishConversation(r *http.Request, convID int64, typ string) {
	conv, err := a.store.Conversation(r.Context(), convID)
	if err != nil {
		a.log.Error("load conversation for event", "id", convID, "err", err)
		return
	}
	a.signConversation(&conv)
	ids := make([]int64, len(conv.Members))
	for i, m := range conv.Members {
		ids[i] = m.ID
	}
	a.publish(ids, typ, conv)
}

func (a *API) listWorkspaces(w http.ResponseWriter, r *http.Request) {
	ws, err := a.store.Workspaces(r.Context(), currentUser(r).ID)
	if err != nil {
		a.internal(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"workspaces": ws})
}

func (a *API) createWorkspace(w http.ResponseWriter, r *http.Request) {
	if currentUser(r).Bot {
		writeError(w, http.StatusForbidden, "not_for_bots", "bots stay in the workspace that owns them")
		return
	}
	var req NameRequest
	if !readJSON(w, r, &req) {
		return
	}
	req.Name = strings.TrimSpace(req.Name)
	if n := utf8.RuneCountInString(req.Name); n < 1 || n > 64 {
		writeError(w, http.StatusBadRequest, "invalid_name", "workspace name must be 1-64 characters")
		return
	}
	me := currentUser(r)
	ws, general, err := a.store.CreateWorkspace(r.Context(), me.ID, req.Name)
	if err != nil {
		a.internal(w, r, err)
		return
	}
	a.publish([]int64{me.ID}, "workspace.joined", ws)
	a.publishConversation(r, general, "conversation.created")
	writeJSON(w, http.StatusCreated, ws)
}

func (a *API) workspaceMembers(w http.ResponseWriter, r *http.Request) {
	id, ok := pathID(w, r)
	if !ok {
		return
	}
	if _, ok := a.requireRole(w, r, id, store.RoleOwner, store.RoleMember); !ok {
		return
	}
	members, err := a.store.WorkspaceMembers(r.Context(), id)
	if err != nil {
		a.internal(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"members": members})
}

// removeMember lets an owner remove anyone (e.g. revoke a guest), or anyone leave.
func (a *API) removeMember(w http.ResponseWriter, r *http.Request) {
	id, ok := pathID(w, r)
	if !ok {
		return
	}
	userID, err := strconv.ParseInt(r.PathValue("user_id"), 10, 64)
	if err != nil {
		writeError(w, http.StatusBadRequest, "bad_request", "invalid user id")
		return
	}
	me := currentUser(r)
	allowed := []string{store.RoleOwner}
	if userID == me.ID {
		allowed = append(allowed, store.RoleMember, store.RoleGuest)
	}
	if _, ok := a.requireRole(w, r, id, allowed...); !ok {
		return
	}
	if role, err := a.store.Role(r.Context(), id, userID); err == nil && role == store.RoleBot {
		writeError(w, http.StatusConflict, "is_bot", "remove bots with DELETE /api/v1/bots/{id}")
		return
	}
	left, err := a.store.RemoveMember(r.Context(), id, userID)
	switch {
	case errors.Is(err, store.ErrNotFound):
		writeError(w, http.StatusNotFound, "member_not_found", "that user isn't in this workspace")
		return
	case errors.Is(err, store.ErrLastOwner):
		writeError(w, http.StatusConflict, "last_owner", "a workspace must keep at least one owner")
		return
	case err != nil:
		a.internal(w, r, err)
		return
	}
	// Their live updates stop now: events only go to current channel members.
	a.publish([]int64{userID}, "workspace.left", map[string]int64{"workspace_id": id})
	for _, c := range left {
		a.publishConversation(r, c, "conversation.updated")
	}
	w.WriteHeader(http.StatusNoContent)
}

func (a *API) createChannel(w http.ResponseWriter, r *http.Request) {
	id, ok := pathID(w, r)
	if !ok {
		return
	}
	if _, ok := a.requireRole(w, r, id, store.RoleOwner, store.RoleMember); !ok {
		return
	}
	var req CreateChannelRequest
	if !readJSON(w, r, &req) {
		return
	}
	req.Name = strings.TrimPrefix(strings.ToLower(strings.TrimSpace(req.Name)), "#")
	if !channelNameRE.MatchString(req.Name) {
		writeError(w, http.StatusBadRequest, "invalid_name", "channel names are 1-40 characters: a-z, 0-9, - and _")
		return
	}
	convID, err := a.store.CreateChannel(r.Context(), id, currentUser(r).ID, req.Name, req.Private)
	if errors.Is(err, store.ErrConflict) {
		writeError(w, http.StatusConflict, "name_taken", "a channel with that name already exists")
		return
	}
	if err != nil {
		a.internal(w, r, err)
		return
	}
	a.publishConversation(r, convID, "conversation.created")
	conv, err := a.store.Conversation(r.Context(), convID)
	if err != nil {
		a.internal(w, r, err)
		return
	}
	a.signConversation(&conv)
	writeJSON(w, http.StatusCreated, conv)
}

// addChannelMember adds someone from the workspace to a channel the caller is in.
// Guests can't add people.
func (a *API) addChannelMember(w http.ResponseWriter, r *http.Request) {
	id, ok := pathID(w, r)
	if !ok || !a.requireMember(w, r, id) {
		return
	}
	conv, err := a.store.Conversation(r.Context(), id)
	if err != nil {
		a.internal(w, r, err)
		return
	}
	if conv.Kind != "channel" {
		writeError(w, http.StatusBadRequest, "bad_request", "people can only be added to channels")
		return
	}
	if _, ok := a.requireRole(w, r, *conv.WorkspaceID, store.RoleOwner, store.RoleMember); !ok {
		return
	}
	var req UsernameRequest
	if !readJSON(w, r, &req) {
		return
	}
	user, err := a.store.UserByUsername(r.Context(), strings.ToLower(strings.TrimSpace(req.Username)))
	if err == nil {
		_, err = a.store.Role(r.Context(), *conv.WorkspaceID, user.ID)
	}
	if errors.Is(err, store.ErrNotFound) {
		writeError(w, http.StatusNotFound, "user_not_found", "no one with that username is in this workspace")
		return
	}
	if err != nil {
		a.internal(w, r, err)
		return
	}
	added, err := a.store.AddChannelMember(r.Context(), id, user.ID)
	if err != nil {
		a.internal(w, r, err)
		return
	}
	conv, err = a.store.Conversation(r.Context(), id)
	if err != nil {
		a.internal(w, r, err)
		return
	}
	if added {
		// Clients upsert on conversation.updated, so the new member sees the channel appear.
		a.publishConversation(r, id, "conversation.updated")
	}
	a.signConversation(&conv)
	writeJSON(w, http.StatusOK, conv)
}

func (a *API) createInvite(w http.ResponseWriter, r *http.Request) {
	id, ok := pathID(w, r)
	if !ok {
		return
	}
	if _, ok := a.requireRole(w, r, id, store.RoleOwner); !ok {
		return
	}
	var req CreateInviteRequest
	if !readJSON(w, r, &req) {
		return
	}
	switch req.Role {
	case store.RoleMember:
		req.ChannelIDs = nil
	case store.RoleGuest:
		if len(req.ChannelIDs) == 0 {
			writeError(w, http.StatusBadRequest, "channels_required", "pick at least one channel for a guest")
			return
		}
	default:
		writeError(w, http.StatusBadRequest, "invalid_role", `role must be "member" or "guest"`)
		return
	}
	code := strings.TrimPrefix(newToken(), "mw_")[:22]
	if err := a.store.CreateInvite(r.Context(), code, id, currentUser(r).ID, req.Role, req.ChannelIDs, inviteTTL); err != nil {
		a.internal(w, r, err)
		return
	}
	inv, err := a.store.Invite(r.Context(), code)
	if err != nil {
		a.internal(w, r, err)
		return
	}
	writeJSON(w, http.StatusCreated, inv)
}

func (a *API) revokeInvite(w http.ResponseWriter, r *http.Request) {
	id, ok := pathID(w, r)
	if !ok {
		return
	}
	if _, ok := a.requireRole(w, r, id, store.RoleOwner); !ok {
		return
	}
	err := a.store.RevokeInvite(r.Context(), id, r.PathValue("code"))
	if errors.Is(err, store.ErrNotFound) {
		writeError(w, http.StatusNotFound, "invite_not_found", "no active invite with that code")
		return
	}
	if err != nil {
		a.internal(w, r, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (a *API) loadInvite(w http.ResponseWriter, r *http.Request) (store.Invite, bool) {
	inv, err := a.store.Invite(r.Context(), r.PathValue("code"))
	switch {
	case errors.Is(err, store.ErrNotFound):
		writeError(w, http.StatusNotFound, "invite_not_found", "that invite link isn't valid")
	case errors.Is(err, store.ErrInviteInvalid):
		writeError(w, http.StatusGone, "invite_expired", "that invite has expired or was revoked")
	case err != nil:
		a.internal(w, r, err)
	default:
		return inv, true
	}
	return inv, false
}

func (a *API) getInvite(w http.ResponseWriter, r *http.Request) {
	if inv, ok := a.loadInvite(w, r); ok {
		writeJSON(w, http.StatusOK, inv)
	}
}

func (a *API) acceptInvite(w http.ResponseWriter, r *http.Request) {
	if currentUser(r).Bot {
		writeError(w, http.StatusForbidden, "not_for_bots", "bots stay in the workspace that owns them")
		return
	}
	inv, ok := a.loadInvite(w, r)
	if !ok {
		return
	}
	me := currentUser(r)
	joined, err := a.store.AcceptInvite(r.Context(), inv, me.ID)
	if err != nil {
		a.internal(w, r, err)
		return
	}
	ws, err := a.store.Workspace(r.Context(), inv.WorkspaceID, me.ID)
	if err != nil {
		a.internal(w, r, err)
		return
	}
	a.publish([]int64{me.ID}, "workspace.joined", ws)
	for _, c := range joined {
		// Existing members get the new member list; the joiner sees the channel appear.
		a.publishConversation(r, c, "conversation.updated")
	}
	writeJSON(w, http.StatusOK, ws)
}
