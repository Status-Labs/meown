package api

import (
	"context"
	"errors"
	"net/http"
	"strconv"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"meown/server/internal/preview"
	"meown/server/internal/store"
)

// loadMessage finds a live message the user can see, writing a 404 otherwise.
func (a *API) loadMessage(w http.ResponseWriter, r *http.Request) (int64, store.MessageInfo, bool) {
	id, ok := pathID(w, r)
	if !ok {
		return 0, store.MessageInfo{}, false
	}
	mi, err := a.store.MessageInfo(r.Context(), id)
	if err != nil && !errors.Is(err, store.ErrNotFound) {
		a.internal(w, r, err)
		return 0, mi, false
	}
	if err != nil || mi.Deleted {
		writeError(w, http.StatusNotFound, "message_not_found", "no such message")
		return 0, mi, false
	}
	member, err := a.store.IsMember(r.Context(), mi.ConversationID, currentUser(r).ID)
	if err != nil {
		a.internal(w, r, err)
		return 0, mi, false
	}
	if !member {
		writeError(w, http.StatusNotFound, "message_not_found", "no such message")
		return 0, mi, false
	}
	return id, mi, true
}

// publishMessage sends the message's current state to everyone in its conversation.
func (a *API) publishMessage(ctx context.Context, typ string, m store.Message) {
	a.signMessage(&m)
	a.publishTo(ctx, m.ConversationID, typ, m)
}

// publishTo sends an event to a conversation's members. For a task, people who don't follow it get
// it too, in case they have it open; a new message then comes as task.message, which doesn't notify.
func (a *API) publishTo(ctx context.Context, convID int64, typ string, data any) {
	members, others, err := a.store.Audience(ctx, convID)
	if err != nil {
		a.log.Error("load members", "err", err)
		return
	}
	a.publish(members, typ, data)
	if typ == "message.created" {
		typ = "task.message"
	}
	if len(others) > 0 {
		a.publish(others, typ, data)
	}
}

func (a *API) editMessage(w http.ResponseWriter, r *http.Request) {
	id, mi, ok := a.loadMessage(w, r)
	if !ok {
		return
	}
	if mi.AuthorID != currentUser(r).ID {
		writeError(w, http.StatusForbidden, "forbidden", "you can only edit your own messages")
		return
	}
	var req EditMessageRequest
	if !readJSON(w, r, &req) {
		return
	}
	req.Body = strings.TrimSpace(req.Body)
	if (req.Body == "" && !mi.HasAttachments) || utf8.RuneCountInString(req.Body) > 4000 {
		writeError(w, http.StatusBadRequest, "invalid_body", "message must be 1-4000 characters, or have attachments")
		return
	}
	newLink := preview.FirstLink(req.Body) != preview.FirstLink(mi.Body)
	if newLink {
		if err := a.dropPreview(r.Context(), id); err != nil {
			a.internal(w, r, err)
			return
		}
	}
	m, err := a.store.EditMessage(r.Context(), id, req.Body)
	if err != nil {
		a.internal(w, r, err)
		return
	}
	if newLink {
		a.previews.message(m)
	}
	a.publishMessage(r.Context(), "message.updated", m)
	a.signMessage(&m)
	writeJSON(w, http.StatusOK, m)
}

// deleteMessage: authors delete their own messages; workspace owners can delete any in their channels.
func (a *API) deleteMessage(w http.ResponseWriter, r *http.Request) {
	id, mi, ok := a.loadMessage(w, r)
	if !ok {
		return
	}
	if me := currentUser(r).ID; mi.AuthorID != me {
		conv, err := a.store.Conversation(r.Context(), mi.ConversationID)
		if err != nil {
			a.internal(w, r, err)
			return
		}
		role := ""
		if conv.WorkspaceID != nil {
			role, _ = a.store.Role(r.Context(), *conv.WorkspaceID, me)
		}
		if role != store.RoleOwner {
			writeError(w, http.StatusForbidden, "forbidden", "you can only delete your own messages")
			return
		}
	}
	keys, err := a.store.DeleteMessage(r.Context(), id)
	if err != nil {
		a.internal(w, r, err)
		return
	}
	for _, k := range keys {
		_ = a.blobs.Delete(r.Context(), k)
	}
	a.publishTo(r.Context(), mi.ConversationID, "message.deleted", map[string]int64{"id": id, "conversation_id": mi.ConversationID})
	w.WriteHeader(http.StatusNoContent)
}

// validEmoji accepts a short token without spaces or control characters (an emoji, or a name like ":shipit:").
func validEmoji(e string) bool {
	if e == "" || len(e) > 32 {
		return false
	}
	for _, r := range e {
		if unicode.IsSpace(r) || unicode.IsControl(r) {
			return false
		}
	}
	return true
}

func (a *API) react(on bool) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		emoji := r.PathValue("emoji")
		if !validEmoji(emoji) {
			writeError(w, http.StatusBadRequest, "invalid_emoji", "emoji must be 1-32 bytes without spaces")
			return
		}
		id, _, ok := a.loadMessage(w, r)
		if !ok {
			return
		}
		m, err := a.store.SetReaction(r.Context(), id, currentUser(r).ID, emoji, on)
		if err != nil {
			a.internal(w, r, err)
			return
		}
		a.publishMessage(r.Context(), "message.updated", m)
		a.signMessage(&m)
		writeJSON(w, http.StatusOK, m)
	}
}

// markRead records that the user has read up to message_id; their other devices clear the unread badge.
func (a *API) markRead(w http.ResponseWriter, r *http.Request) {
	id, ok := pathID(w, r)
	if !ok || !a.requireMember(w, r, id) {
		return
	}
	var req ReadRequest
	if !readJSON(w, r, &req) {
		return
	}
	me := currentUser(r).ID
	last, err := a.store.MarkRead(r.Context(), id, me, req.MessageID)
	if err != nil {
		a.internal(w, r, err)
		return
	}
	ev := map[string]int64{"conversation_id": id, "last_read_id": last}
	a.publish([]int64{me}, "conversation.read", ev)
	writeJSON(w, http.StatusOK, ev)
}

// typing tells the other members someone is typing. Clients send it at most every few seconds.
func (a *API) typing(w http.ResponseWriter, r *http.Request) {
	id, ok := pathID(w, r)
	if !ok || !a.requireMember(w, r, id) {
		return
	}
	members, err := a.store.MemberIDs(r.Context(), id)
	if err != nil {
		a.internal(w, r, err)
		return
	}
	me := currentUser(r).ID
	others := members[:0]
	for _, m := range members {
		if m != me {
			others = append(others, m)
		}
	}
	a.publish(others, "typing", map[string]int64{"conversation_id": id, "user_id": me})
	w.WriteHeader(http.StatusNoContent)
}

// presence lists which of the user's contacts are online now; changes arrive as presence events.
func (a *API) presence(w http.ResponseWriter, r *http.Request) {
	ids, err := a.store.Contacts(r.Context(), currentUser(r).ID)
	if err != nil {
		a.internal(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"online": a.hub.Online(ids)})
}

// presenceGrace avoids flicker when a client briefly reconnects.
const presenceGrace = 3 * time.Second

func (a *API) publishPresence(userID int64, online bool) {
	ids, err := a.store.Contacts(context.Background(), userID)
	if err != nil {
		a.log.Error("load contacts", "err", err)
		return
	}
	a.publish(ids, "presence", map[string]any{"user_id": userID, "online": online})
}

func (a *API) search(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	conv, _ := strconv.ParseInt(q.Get("conversation_id"), 10, 64)
	msgs, err := a.store.Search(r.Context(), currentUser(r).ID, q.Get("q"), conv, 30)
	if err != nil {
		a.internal(w, r, err)
		return
	}
	for i := range msgs {
		a.signMessage(&msgs[i])
	}
	writeJSON(w, http.StatusOK, map[string]any{"messages": msgs})
}
