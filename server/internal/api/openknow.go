package api

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/mail"
	"net/url"
	"slices"
	"strings"
	"time"

	"meown/server/internal/store"
)

// A workspace can save what its AI agents did as sessions on an OpenKnow server
// (github.com/Status-Labs/openknow), through a bot account there. Owners choose which agents, and
// who can read their sessions; changing the readers changes them for saved sessions too.

const (
	maxReaders      = 50      // OpenKnow's limit for one request
	maxSessionBytes = 8 << 20 // of text; OpenKnow takes 10 MB
	maxSessionTries = 12      // about 6 hours
)

// OpenKnowRequest connects a workspace to OpenKnow. Leave token out to keep the current one.
type OpenKnowRequest struct {
	URL     string   `json:"url"`
	Token   string   `json:"token,omitempty"`
	Readers []string `json:"readers"` // email addresses on OpenKnow
	Team    bool     `json:"team"`    // everyone on its team
}

type openKnowSettings struct {
	// OpenKnow is null if the workspace isn't connected.
	OpenKnow *store.OpenKnow `json:"openknow"`
	// Updating counts saved sessions that the current readers don't apply to yet.
	Updating int `json:"updating"`
}

func openKnowKey(wsID int64, url string) string {
	return fmt.Sprintf("workspace %d openknow %s", wsID, url)
}

func (a *API) getOpenKnow(w http.ResponseWriter, r *http.Request) {
	id, ok := pathID(w, r)
	if !ok {
		return
	}
	if _, ok := a.requireRole(w, r, id, store.RoleOwner); !ok {
		return
	}
	a.writeOpenKnow(w, r, id)
}

func (a *API) writeOpenKnow(w http.ResponseWriter, r *http.Request, wsID int64) {
	var res openKnowSettings
	o, err := a.store.OpenKnow(r.Context(), wsID)
	if err == nil {
		res.OpenKnow = &o
		res.Updating, err = a.store.UnsyncedSessions(r.Context(), wsID)
	}
	if err != nil && !errors.Is(err, store.ErrNotFound) {
		a.internal(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, res)
}

func (a *API) setOpenKnow(w http.ResponseWriter, r *http.Request) {
	id, ok := pathID(w, r)
	if !ok {
		return
	}
	var req OpenKnowRequest
	if !readJSON(w, r, &req) {
		return
	}
	if _, ok := a.requireRole(w, r, id, store.RoleOwner); !ok {
		return
	}
	bad := func(msg string) { writeError(w, http.StatusBadRequest, "invalid_openknow", msg) }
	old, err := a.store.OpenKnow(r.Context(), id)
	if err != nil && !errors.Is(err, store.ErrNotFound) {
		a.internal(w, r, err)
		return
	}
	connected := err == nil

	o := store.OpenKnow{URL: strings.TrimRight(strings.TrimSpace(req.URL), "/"), Team: req.Team, Readers: []string{}}
	u, err := url.Parse(o.URL)
	if err != nil || u.Host == "" || u.User != nil || u.RawQuery != "" || u.Fragment != "" || len(o.URL) > 500 ||
		u.Scheme != "https" && !(u.Scheme == "http" && a.opts.AllowPrivateWebhooks) {
		bad("OpenKnow needs an https:// address")
		return
	}
	for _, s := range req.Readers {
		if s = strings.ToLower(strings.TrimSpace(s)); s == "" {
			continue
		}
		if m, err := mail.ParseAddress(s); err != nil || m.Address != s {
			bad("not an email address: " + cut(s, 100))
			return
		}
		o.Readers = append(o.Readers, s)
	}
	slices.Sort(o.Readers)
	o.Readers = slices.Compact(o.Readers)
	if len(o.Readers) > maxReaders {
		bad(fmt.Sprintf("at most %d readers", maxReaders))
		return
	}
	// OpenKnow would show a bot's session to its whole team if nobody was named.
	if len(o.Readers) == 0 && !o.Team {
		bad("add at least one reader, or choose the whole team")
		return
	}

	token := strings.TrimSpace(req.Token)
	switch {
	case len(token) > 500 || strings.ContainsFunc(token, func(r rune) bool { return r <= ' ' || r > '~' }):
		bad("that doesn't look like a token")
		return
	case connected && o.URL != old.URL:
		bad("disconnect first to use another OpenKnow server")
		return
	case token == "" && !connected:
		bad("a bot's token is needed")
		return
	case token == "":
		o.Account, o.TokenHint, o.Sealed = old.Account, old.TokenHint, old.Sealed
	default:
		if o.Account, err = a.openKnowBot(r.Context(), o.URL, token); err != nil {
			bad(err.Error())
			return
		}
		if connected && o.Account != old.Account {
			bad("that token is for another bot, which can't change the readers of saved sessions; disconnect first to use it")
			return
		}
		o.TokenHint, o.Sealed = keyHint(token), a.seal(openKnowKey(id, o.URL), token)
	}
	if slices.Contains(o.Readers, o.Account) {
		bad(o.Account + " is the bot itself, and bots can't sign in to read")
		return
	}
	if err := a.store.SetOpenKnow(r.Context(), id, o); err != nil {
		a.internal(w, r, err)
		return
	}
	if err := a.store.RetrySessions(r.Context(), id); err != nil {
		a.internal(w, r, err)
		return
	}
	a.agents.wakeSessions()
	a.writeOpenKnow(w, r, id)
}

// canSaveSessions writes a 400 if an agent is to save sessions but its workspace isn't connected.
func (a *API) canSaveSessions(w http.ResponseWriter, r *http.Request, wsID int64, want bool) bool {
	if !want {
		return true
	}
	_, err := a.store.OpenKnow(r.Context(), wsID)
	if errors.Is(err, store.ErrNotFound) {
		writeError(w, http.StatusBadRequest, "invalid_openknow", "connect the workspace to OpenKnow first")
	} else if err != nil {
		a.internal(w, r, err)
	}
	return err == nil
}

func (a *API) deleteOpenKnow(w http.ResponseWriter, r *http.Request) {
	id, ok := pathID(w, r)
	if !ok {
		return
	}
	if _, ok := a.requireRole(w, r, id, store.RoleOwner); !ok {
		return
	}
	if err := a.store.DeleteOpenKnow(r.Context(), id); err != nil {
		a.internal(w, r, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// callOpenKnow returns the status, or an error if there was no answer. out is filled in if the
// answer is JSON.
func (a *API) callOpenKnow(ctx context.Context, method, url, token string, body, out any) (int, error) {
	var b []byte
	if body != nil {
		var err error
		if b, err = json.Marshal(body); err != nil {
			return 0, err
		}
	}
	req, err := http.NewRequestWithContext(ctx, method, url, bytes.NewReader(b))
	if err != nil {
		return 0, err
	}
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("Content-Type", "application/json")
	client := outsideClient(a.opts.AllowPrivateWebhooks, time.Minute)
	defer client.CloseIdleConnections()
	res, err := client.Do(req)
	if err != nil {
		return 0, err
	}
	defer res.Body.Close()
	data, err := io.ReadAll(io.LimitReader(res.Body, 1<<20))
	if err != nil {
		return 0, err
	}
	if err := json.Unmarshal(data, out); err != nil && res.StatusCode < 300 {
		return 0, errors.New("the answer isn't from OpenKnow")
	}
	return res.StatusCode, nil
}

// openKnowBot checks a token and returns its bot's email address.
func (a *API) openKnowBot(ctx context.Context, url, token string) (string, error) {
	ctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	var me struct{ Email, Role, Kind string }
	status, err := a.callOpenKnow(ctx, http.MethodGet, url+"/api/me", token, nil, &me)
	switch {
	case errors.Is(err, errPrivateAddr):
		return "", errors.New("that address isn't public")
	case err != nil:
		return "", errors.New("couldn't reach OpenKnow at that address")
	case status == http.StatusUnauthorized || status == http.StatusForbidden:
		return "", errors.New("OpenKnow didn't accept the token")
	case status != http.StatusOK || me.Email == "":
		return "", fmt.Errorf("OpenKnow answered %d at that address", status)
	case me.Kind != "bot":
		// People's readers must accept and be approved, one session at a time.
		return "", errors.New("that's a person's token; make a bot on OpenKnow and use its token")
	case me.Role == "guest":
		return "", errors.New("that bot is a guest on OpenKnow, so it can't save sessions; make it a member")
	}
	return strings.ToLower(me.Email), nil
}

// ---- saving sessions ----

func (g *agents) wakeSessions() {
	select {
	case g.sessions <- struct{}{}:
	default:
	}
}

// SaveSessions saves finished tasks on OpenKnow and keeps their readers up to date, until ctx ends.
func (a *API) SaveSessions(ctx context.Context) {
	for {
		j, err := a.store.NextSession(ctx)
		if err == nil {
			if err := a.saveSession(ctx, j); err != nil && ctx.Err() == nil {
				a.log.Warn("save session on OpenKnow", "task_id", j.TaskID, "try", j.Tries, "err", err)
				if j.SessionID == nil && j.Tries >= maxSessionTries {
					a.sessionFailed(ctx, j.TaskID, "OpenKnow couldn't be reached")
				}
			}
			continue
		}
		if !errors.Is(err, store.ErrNotFound) && ctx.Err() == nil {
			a.log.Error("next session", "err", err)
		}
		select {
		case <-ctx.Done():
			return
		case <-a.agents.sessions:
		case <-time.After(15 * time.Second):
		}
	}
}

// saveSession does a job. After an error it's tried again later.
func (a *API) saveSession(ctx context.Context, j store.SessionJob) error {
	o, err := a.store.OpenKnow(ctx, j.WorkspaceID)
	if err != nil {
		return err
	}
	token, err := a.unseal(openKnowKey(j.WorkspaceID, o.URL), o.Sealed)
	if err != nil {
		return err
	}
	var res struct {
		ID, URL, Error string
		Grants         []string
		Team           bool
		Findings       []struct{ Label string }
	}
	if j.SessionID != nil {
		without := func(from, list []string) []string {
			return slices.DeleteFunc(slices.Clone(from), func(s string) bool { return slices.Contains(list, s) })
		}
		status, err := a.callOpenKnow(ctx, http.MethodPost, o.URL+"/api/traces/"+url.PathEscape(*j.SessionID)+"/grants", token, map[string]any{
			"add": without(o.Readers, j.Readers), "remove": without(j.Readers, o.Readers), "team": o.Team}, &res)
		switch {
		case err != nil:
			return err
		case status == http.StatusNotFound || status == http.StatusConflict:
			return a.store.SessionGone(ctx, j.TaskID)
		case status != http.StatusOK:
			return fmt.Errorf("readers: %d %s", status, cut(res.Error, 200))
		}
		slices.Sort(res.Grants)
		return a.store.SessionReaders(ctx, j.TaskID, slices.Concat([]string{}, res.Grants), res.Team)
	}

	parts, err := a.store.SessionParts(ctx, j.TaskID)
	if err != nil {
		return err
	}
	trace := newSession(j, parts)
	if trace == nil {
		return a.store.SessionFailed(ctx, j.TaskID, "")
	}
	status, err := a.callOpenKnow(ctx, http.MethodPost, o.URL+"/api/traces", token,
		map[string]any{"trace": trace, "grants": o.Readers, "team": o.Team}, &res)
	switch {
	case err != nil:
		return err
	case status == http.StatusUnprocessableEntity:
		why := "OpenKnow found something that looks like a secret in it"
		if len(res.Findings) > 0 && res.Findings[0].Label != "" {
			why += " (" + cut(res.Findings[0].Label, 80) + ")"
		}
		return a.sessionFailed(ctx, j.TaskID, why)
	case status == http.StatusBadRequest || status == http.StatusRequestEntityTooLarge || status == http.StatusConflict:
		return a.sessionFailed(ctx, j.TaskID, "OpenKnow refused it: "+cut(res.Error, 200))
	case status != http.StatusOK && status != http.StatusCreated || res.ID == "":
		return fmt.Errorf("upload: %d %s", status, cut(res.Error, 200))
	}
	slices.Sort(res.Grants)
	// The link is built here, so that it can only lead to the server the owner chose.
	if err := a.store.SessionSaved(ctx, j.TaskID, res.ID, o.URL+"/t/"+url.PathEscape(res.ID), slices.Concat([]string{}, res.Grants), res.Team); err != nil {
		return err
	}
	a.showSession(ctx, j.TaskID)
	return nil
}

func (a *API) sessionFailed(ctx context.Context, taskID int64, why string) error {
	err := a.store.SessionFailed(ctx, taskID, why)
	a.showSession(ctx, taskID)
	return err
}

// showSession shows on the task's message whether its session was saved.
func (a *API) showSession(ctx context.Context, taskID int64) {
	t, _, err := a.store.AgentTask(ctx, taskID)
	if err != nil || t.StatusMessageID == nil {
		return
	}
	if m, err := a.store.Message(ctx, *t.StatusMessageID); err == nil {
		a.publishMessage(ctx, "message.updated", m)
	}
}

// session is a task in OpenKnow's trace format.
type session struct {
	SchemaVersion int              `json:"schema_version"`
	Agent         string           `json:"agent"`
	SessionID     string           `json:"session_id"`
	Title         string           `json:"title"`
	Cwd           string           `json:"cwd"`
	Model         string           `json:"model"`
	CreatedAt     time.Time        `json:"created_at"`
	UpdatedAt     time.Time        `json:"updated_at"`
	Messages      []sessionMessage `json:"messages"`
}

type sessionMessage struct {
	Role      string        `json:"role"`
	Text      string        `json:"text"`
	CreatedAt time.Time     `json:"created_at"`
	Tools     []sessionTool `json:"tools,omitempty"`
}

type sessionTool struct {
	Name   string `json:"name"`
	Status string `json:"status,omitempty"`
	Input  string `json:"input,omitempty"`
	Output string `json:"output"`
	Error  bool   `json:"error,omitempty"`
}

// newSession returns nil if the agent did nothing, or there's nothing left to show.
func newSession(j store.SessionJob, parts []store.SessionPart) *session {
	kind := j.Agent
	if kind == "claude" {
		kind = "claude-code"
	}
	s := &session{SchemaVersion: 1, Agent: kind, SessionID: fmt.Sprintf("meown-task-%d", j.TaskID), Cwd: "Meown", Model: j.Model}
	size, asked, did := 0, false, false
	fit := func(text string) string {
		if size += len(text); size > maxSessionBytes {
			return "(left out: the session is too long)"
		}
		return text
	}
	for _, p := range parts {
		if s.CreatedAt.IsZero() {
			s.CreatedAt = p.At
		}
		s.UpdatedAt = p.At
		if p.From != "" {
			if !asked {
				line, _, _ := strings.Cut(strings.TrimSpace(p.Output), "\n")
				s.Title, asked = cut(line, 100), true
			}
			s.Messages = append(s.Messages, sessionMessage{Role: "user", Text: fit("@" + p.From + ": " + p.Output), CreatedAt: p.At})
			continue
		}
		did = true
		if p.Kind == "tool" {
			if n := len(s.Messages); n == 0 || s.Messages[n-1].Role != "assistant" {
				s.Messages = append(s.Messages, sessionMessage{Role: "assistant", CreatedAt: p.At})
			}
			name := p.Title
			if name == "" {
				name = "Tool"
			}
			m := &s.Messages[len(s.Messages)-1]
			m.Tools = append(m.Tools, sessionTool{Name: name, Status: p.Status, Input: fit(p.Input), Output: fit(p.Output), Error: p.Status == "failed"})
			continue
		}
		text := p.Output
		if p.Kind == "thought" { // OpenKnow has no field for these
			text = "**Thinking**\n\n" + text
		}
		s.Messages = append(s.Messages, sessionMessage{Role: "assistant", Text: fit(text), CreatedAt: p.At})
	}
	if !asked || !did {
		return nil
	}
	return s
}
