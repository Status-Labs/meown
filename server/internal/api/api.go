// Package api serves the public HTTP + WebSocket API under /api/v1.
// Every client (web, desktop, CLI, bots, AI agents) uses this same API.
package api

import (
	"context"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"regexp"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/coder/websocket"
	"golang.org/x/crypto/bcrypt"

	"meown/server/internal/blob"
	"meown/server/internal/hub"
	"meown/server/internal/store"
)

type API struct {
	store *store.Store
	hub   *hub.Hub
	blobs blob.Store
	// secret signs file download links.
	secret   []byte
	log      *slog.Logger
	hooks    *hooks
	agents   *agents
	previews *previews
	opts     Options
	// authLimit caps sign-in and sign-up attempts per client address.
	authLimit *limiter
}

// Options are less common settings.
type Options struct {
	// AllowPrivateWebhooks lets bot webhooks reach loopback and private addresses
	// (for running bots on the same machine or network; keep off on a public server).
	AllowPrivateWebhooks bool
	// Signup is who may create an account: SignupOpen (default), SignupInvite (with a valid
	// workspace invite code) or SignupClosed (only meown-server adduser).
	Signup string
	// TrustProxy takes the client address from X-Forwarded-For (set it behind Caddy or nginx).
	TrustProxy bool
	// AuthPerMinute and AuthBurst limit sign-in and sign-up attempts per address (default 10, 10).
	AuthPerMinute, AuthBurst int
	// RunnerToken lets agent runners fetch tasks. Without it, AI agents are off.
	RunnerToken string
	// NoLinkPreviews keeps the server from opening links in messages.
	NoLinkPreviews bool
}

const (
	SignupOpen   = "open"
	SignupInvite = "invite"
	SignupClosed = "closed"
)

func New(s *store.Store, h *hub.Hub, blobs blob.Store, secret []byte, log *slog.Logger, opts Options) *API {
	if opts.Signup == "" {
		opts.Signup = SignupOpen
	}
	if opts.AuthPerMinute <= 0 {
		opts.AuthPerMinute = 10
	}
	if opts.AuthBurst <= 0 {
		opts.AuthBurst = 10
	}
	a := &API{store: s, hub: h, blobs: blobs, secret: secret, log: log, opts: opts,
		authLimit: newLimiter(opts.AuthPerMinute, opts.AuthBurst), hooks: newHooks(s, log, opts.AllowPrivateWebhooks)}
	a.agents = newAgents(a)
	a.previews = newPreviews(a)
	return a
}

// CORS lets the desktop app (origin tauri://localhost) and other clients call the API.
// Auth is a bearer token, never a cookie, so allowing any origin doesn't enable CSRF.
func CORS(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasPrefix(r.URL.Path, "/api/") {
			h := w.Header()
			h.Set("Access-Control-Allow-Origin", "*")
			h.Set("Access-Control-Allow-Headers", "Authorization, Content-Type")
			h.Set("Access-Control-Allow-Methods", "GET, POST, PUT, PATCH, DELETE, OPTIONS")
			h.Set("Access-Control-Max-Age", "86400")
			if r.Method == http.MethodOptions {
				w.WriteHeader(http.StatusNoContent)
				return
			}
		}
		next.ServeHTTP(w, r)
	})
}

// ---- helpers ----

type ctxKey struct{}

// caller is who is making the request: a session (scopes nil) or an API token.
type caller struct {
	user   store.User
	scopes []string
}

func currentUser(r *http.Request) store.User { return r.Context().Value(ctxKey{}).(caller).user }

func isToken(r *http.Request) bool { return r.Context().Value(ctxKey{}).(caller).scopes != nil }

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

// Errors are always {"error": {"code": "...", "message": "..."}} so agents can branch on code.
func writeError(w http.ResponseWriter, status int, code, msg string) {
	writeJSON(w, status, map[string]any{"error": map[string]string{"code": code, "message": msg}})
}

func (a *API) internal(w http.ResponseWriter, r *http.Request, err error) {
	a.log.Error("request failed", "method", r.Method, "path", r.URL.Path, "err", err)
	writeError(w, http.StatusInternalServerError, "internal", "internal error")
}

func readJSON(w http.ResponseWriter, r *http.Request, v any) bool {
	return readJSONLimit(w, r, v, 64<<10)
}

func readJSONLimit(w http.ResponseWriter, r *http.Request, v any, limit int64) bool {
	r.Body = http.MaxBytesReader(w, r.Body, limit)
	if err := json.NewDecoder(r.Body).Decode(v); err != nil {
		writeError(w, http.StatusBadRequest, "bad_request", "invalid JSON body")
		return false
	}
	return true
}

func bearerToken(r *http.Request) string {
	if h := r.Header.Get("Authorization"); strings.HasPrefix(h, "Bearer ") {
		return strings.TrimPrefix(h, "Bearer ")
	}
	// Browsers can't set headers on WebSocket requests, so /events also accepts ?token=.
	if r.URL.Path == "/api/v1/events" {
		return r.URL.Query().Get("token")
	}
	return ""
}

func (a *API) authed(next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		token := bearerToken(r)
		if token == "" {
			writeError(w, http.StatusUnauthorized, "unauthorized", "missing bearer token")
			return
		}
		var c caller
		var err error
		if strings.HasPrefix(token, apiTokenPrefix) {
			c.user, c.scopes, err = a.store.UserByAPIToken(r.Context(), token)
		} else {
			c.user, err = a.store.UserBySession(r.Context(), token)
		}
		if errors.Is(err, store.ErrNotFound) {
			writeError(w, http.StatusUnauthorized, "unauthorized", "invalid or expired token")
			return
		}
		if err != nil {
			a.internal(w, r, err)
			return
		}
		if c.scopes != nil && !allowed(c.scopes, r.Method) {
			writeError(w, http.StatusForbidden, "insufficient_scope", "this API token is read-only")
			return
		}
		next(w, r.WithContext(context.WithValue(r.Context(), ctxKey{}, c)))
	}
}

func pathID(w http.ResponseWriter, r *http.Request) (int64, bool) {
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil || id <= 0 {
		writeError(w, http.StatusBadRequest, "bad_request", "invalid id")
		return 0, false
	}
	return id, true
}

func newToken() string {
	b := make([]byte, 32)
	_, _ = rand.Read(b)
	return "mw_" + base64.RawURLEncoding.EncodeToString(b)
}

// ---- auth ----

var usernameRE = regexp.MustCompile(`^[a-z0-9_]{2,32}$`)

type authResponse struct {
	Token string     `json:"token"`
	User  store.User `json:"user"`
}

func (a *API) signup(w http.ResponseWriter, r *http.Request) {
	var c Credentials
	if a.rateLimited(w, r) || !readJSON(w, r, &c) {
		return
	}
	switch a.opts.Signup {
	case SignupClosed:
		writeError(w, http.StatusForbidden, "signup_closed", "sign-up is closed on this server; ask an admin for an account")
		return
	case SignupInvite:
		if c.Invite == "" {
			writeError(w, http.StatusForbidden, "invite_required", "sign-up needs an invite link on this server")
			return
		}
		if _, err := a.store.Invite(r.Context(), c.Invite); errors.Is(err, store.ErrNotFound) || errors.Is(err, store.ErrInviteInvalid) {
			writeError(w, http.StatusForbidden, "invite_invalid", "that invite link has expired or was revoked")
			return
		} else if err != nil {
			a.internal(w, r, err)
			return
		}
	}
	c.Username = strings.ToLower(strings.TrimSpace(c.Username))
	c.DisplayName = strings.TrimSpace(c.DisplayName)
	if !usernameRE.MatchString(c.Username) {
		writeError(w, http.StatusBadRequest, "invalid_username", "username must be 2-32 characters: a-z, 0-9, _")
		return
	}
	if n := len(c.Password); n < 8 || n > 72 {
		writeError(w, http.StatusBadRequest, "invalid_password", "password must be 8-72 bytes")
		return
	}
	if c.DisplayName == "" {
		c.DisplayName = c.Username
	}
	if utf8.RuneCountInString(c.DisplayName) > 64 {
		writeError(w, http.StatusBadRequest, "invalid_display_name", "display name must be at most 64 characters")
		return
	}
	hash, err := bcrypt.GenerateFromPassword([]byte(c.Password), bcrypt.DefaultCost)
	if err != nil {
		a.internal(w, r, err)
		return
	}
	u, err := a.store.CreateUser(r.Context(), c.Username, c.DisplayName, string(hash))
	if errors.Is(err, store.ErrConflict) {
		writeError(w, http.StatusConflict, "username_taken", "that username is taken")
		return
	}
	if err != nil {
		a.internal(w, r, err)
		return
	}
	a.startSession(w, r, u, http.StatusCreated)
}

func (a *API) login(w http.ResponseWriter, r *http.Request) {
	var c Credentials
	if a.rateLimited(w, r) || !readJSON(w, r, &c) {
		return
	}
	u, hash, err := a.store.UserCredentials(r.Context(), strings.ToLower(strings.TrimSpace(c.Username)))
	if err != nil && !errors.Is(err, store.ErrNotFound) {
		a.internal(w, r, err)
		return
	}
	if !passwordMatches(hash, c.Password) || err != nil {
		writeError(w, http.StatusUnauthorized, "invalid_credentials", "wrong username or password")
		return
	}
	a.startSession(w, r, u, http.StatusOK)
}

// noPassword stands in for accounts that don't exist or can't sign in with a password (bots).
var noPassword, _ = bcrypt.GenerateFromPassword([]byte(newToken()), bcrypt.DefaultCost)

// passwordMatches takes as long for a missing or unusable hash as for a real one, so response
// times don't reveal which usernames exist.
func passwordMatches(hash, password string) bool {
	h := []byte(hash)
	if _, err := bcrypt.Cost(h); err != nil {
		h = noPassword
	}
	return bcrypt.CompareHashAndPassword(h, []byte(password)) == nil
}

func (a *API) startSession(w http.ResponseWriter, r *http.Request, u store.User, status int) {
	token := newToken()
	if err := a.store.CreateSession(r.Context(), token, u.ID); err != nil {
		a.internal(w, r, err)
		return
	}
	writeJSON(w, status, authResponse{Token: token, User: u})
}

func (a *API) logout(w http.ResponseWriter, r *http.Request) {
	if err := a.store.DeleteSession(r.Context(), bearerToken(r)); err != nil {
		a.internal(w, r, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (a *API) me(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, currentUser(r))
}

func (a *API) searchUsers(w http.ResponseWriter, r *http.Request) {
	q := strings.ToLower(strings.TrimSpace(r.URL.Query().Get("q")))
	if q == "" {
		writeJSON(w, http.StatusOK, map[string]any{"users": []store.User{}})
		return
	}
	users, err := a.store.SearchUsers(r.Context(), q, currentUser(r).ID, 10)
	if err != nil {
		a.internal(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"users": users})
}

// ---- conversations ----

func (a *API) conversations(w http.ResponseWriter, r *http.Request) {
	convs, err := a.store.Conversations(r.Context(), currentUser(r).ID, r.URL.Query().Get("tasks") == "1")
	if err != nil {
		a.internal(w, r, err)
		return
	}
	for i := range convs {
		a.signConversation(&convs[i])
	}
	writeJSON(w, http.StatusOK, map[string]any{"conversations": convs})
}

func (a *API) openDM(w http.ResponseWriter, r *http.Request) {
	var req UsernameRequest
	if !readJSON(w, r, &req) {
		return
	}
	me := currentUser(r)
	other, err := a.store.UserByUsername(r.Context(), strings.ToLower(strings.TrimSpace(req.Username)))
	if errors.Is(err, store.ErrNotFound) {
		writeError(w, http.StatusNotFound, "user_not_found", "no user with that username")
		return
	}
	if err != nil {
		a.internal(w, r, err)
		return
	}
	if other.ID == me.ID {
		writeError(w, http.StatusBadRequest, "bad_request", "you can't DM yourself")
		return
	}
	if me.Bot || other.Bot {
		ok, err := a.store.BotDMAllowed(r.Context(), me.ID, other.ID)
		if err != nil {
			a.internal(w, r, err)
			return
		}
		if !ok {
			writeError(w, http.StatusForbidden, "bot_dm_not_allowed", "bots can only DM people in their workspace")
			return
		}
	}
	conv, created, err := a.store.OpenDM(r.Context(), me.ID, other.ID)
	if err != nil {
		a.internal(w, r, err)
		return
	}
	a.signConversation(&conv)
	status := http.StatusOK
	if created {
		status = http.StatusCreated
		a.publish([]int64{me.ID, other.ID}, "conversation.created", conv)
	}
	writeJSON(w, status, conv)
}

// requireMember writes a 404 (not 403, to avoid leaking existence) if the user isn't in the conversation.
func (a *API) requireMember(w http.ResponseWriter, r *http.Request, convID int64) bool {
	ok, err := a.store.IsMember(r.Context(), convID, currentUser(r).ID)
	if err != nil {
		a.internal(w, r, err)
		return false
	}
	if !ok {
		writeError(w, http.StatusNotFound, "conversation_not_found", "no such conversation")
	}
	return ok
}

func (a *API) messages(w http.ResponseWriter, r *http.Request) {
	id, ok := pathID(w, r)
	if !ok || !a.requireMember(w, r, id) {
		return
	}
	q := r.URL.Query()
	before, _ := strconv.ParseInt(q.Get("before"), 10, 64)
	after, _ := strconv.ParseInt(q.Get("after"), 10, 64)
	around, _ := strconv.ParseInt(q.Get("around"), 10, 64)
	limit, _ := strconv.Atoi(q.Get("limit"))
	if limit <= 0 || limit > 200 {
		limit = 50
	}
	var msgs []store.Message
	var err error
	if around > 0 {
		msgs, err = a.store.MessagesAround(r.Context(), id, around, limit)
	} else {
		msgs, err = a.store.Messages(r.Context(), id, before, after, limit)
	}
	if err != nil {
		a.internal(w, r, err)
		return
	}
	for i := range msgs {
		a.signMessage(&msgs[i])
	}
	writeJSON(w, http.StatusOK, map[string]any{"messages": msgs})
}

func (a *API) sendMessage(w http.ResponseWriter, r *http.Request) {
	id, ok := pathID(w, r)
	if !ok || !a.requireMember(w, r, id) {
		return
	}
	var req SendMessageRequest
	if !readJSON(w, r, &req) {
		return
	}
	req.Body = strings.TrimSpace(req.Body)
	if (req.Body == "" && len(req.AttachmentIDs) == 0) || utf8.RuneCountInString(req.Body) > 4000 {
		writeError(w, http.StatusBadRequest, "invalid_body", "message must be 1-4000 characters, or have attachments")
		return
	}
	if len(req.AttachmentIDs) > maxAttachments {
		writeError(w, http.StatusBadRequest, "too_many_attachments", "a message can have at most 10 attachments")
		return
	}
	if req.ClientID != nil && (*req.ClientID == "" || len(*req.ClientID) > 64) {
		writeError(w, http.StatusBadRequest, "invalid_client_id", "client_id must be 1-64 bytes")
		return
	}
	if err := a.store.FollowTask(r.Context(), id, currentUser(r).ID, mentionedNames(req.Body)); err != nil {
		a.internal(w, r, err)
		return
	}
	msg, created, err := a.store.CreateMessage(r.Context(), id, currentUser(r).ID, req.Body, req.ClientID, req.AttachmentIDs, req.ReplyToID)
	if errors.Is(err, store.ErrBadReply) {
		writeError(w, http.StatusBadRequest, "invalid_reply", "can only reply to a message in this conversation")
		return
	}
	if errors.Is(err, store.ErrBadAttachments) {
		writeError(w, http.StatusBadRequest, "invalid_attachments", "attachments must be your own unsent uploads to this conversation")
		return
	}
	if err != nil {
		a.internal(w, r, err)
		return
	}
	a.signMessage(&msg)
	if msg.ConversationID != id {
		writeError(w, http.StatusConflict, "client_id_reused", "client_id was already used in another conversation")
		return
	}
	if !created {
		writeJSON(w, http.StatusOK, msg)
		return
	}
	a.publishMessage(r.Context(), "message.created", msg)
	a.hooks.message(msg, currentUser(r).Bot)
	a.agents.message(msg, currentUser(r).Bot)
	a.previews.message(msg)
	writeJSON(w, http.StatusCreated, msg)
}

// ---- events ----

func (a *API) publish(userIDs []int64, typ string, data any) {
	b, err := json.Marshal(map[string]any{"type": typ, "data": data})
	if err != nil {
		a.log.Error("encode event", "err", err)
		return
	}
	a.hub.Publish(userIDs, b)
}

// events streams {"type": ..., "data": ...} JSON events over a WebSocket.
// After reconnecting, clients catch up with GET .../messages?after=<last id>.
func (a *API) events(w http.ResponseWriter, r *http.Request) {
	conn, err := websocket.Accept(w, r, &websocket.AcceptOptions{
		CompressionMode: websocket.CompressionDisabled,
		// The token, not a cookie, authorizes the socket, so any origin may connect (e.g. the desktop app).
		OriginPatterns: []string{"*"},
	})
	if err != nil {
		return
	}
	defer conn.CloseNow()
	me := currentUser(r).ID
	client, first := a.hub.Register(me)
	if first {
		go a.publishPresence(me, true)
	}
	defer func() {
		a.hub.Unregister(client)
		time.AfterFunc(presenceGrace, func() {
			if len(a.hub.Online([]int64{me})) == 0 {
				a.publishPresence(me, false)
			}
		})
	}()

	ctx := conn.CloseRead(r.Context())
	ping := time.NewTicker(25 * time.Second)
	defer ping.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case msg, ok := <-client.Send:
			if !ok {
				conn.Close(websocket.StatusTryAgainLater, "too slow, reconnect")
				return
			}
			wctx, cancel := context.WithTimeout(ctx, 10*time.Second)
			err := conn.Write(wctx, websocket.MessageText, msg)
			cancel()
			if err != nil {
				return
			}
		case <-ping.C:
			pctx, cancel := context.WithTimeout(ctx, 10*time.Second)
			err := conn.Ping(pctx)
			cancel()
			if err != nil {
				return
			}
		}
	}
}
