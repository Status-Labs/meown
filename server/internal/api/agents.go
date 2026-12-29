package api

import (
	"context"
	"crypto/aes"
	"crypto/cipher"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"errors"
	"fmt"
	"net/http"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"meown/server/internal/store"
)

// AI agents are bots whose work is done on an agent runner (agents/README.md). A DM to an agent,
// a mention of it or a reply to it becomes a task; the runner claims it, reports progress, which
// shows in the bot's status message, and posts answers.

// agentProviders lists the model providers each kind of agent can use. The runner's list
// (agents/internal/runner/agents.go) must include these.
var agentProviders = map[string][]string{
	"opencode": {"openrouter", "anthropic", "openai"},
	"claude":   {"anthropic"},
	"codex":    {"openai"},
}

const (
	runnerQuiet      = 90 * time.Second // a running task fails when its runner is silent this long
	agentQueueLimit  = time.Hour        // a task fails if no runner takes it in this time
	claimWait        = 25 * time.Second
	keepSteps        = 90 * 24 * time.Hour // how long what an agent did can be looked at
	maxAgentStep     = 60 << 10            // bytes of a step's input or output
	maxAgentSteps    = 5000
	maxAgentAnswer   = 5 // messages one answer may be split into
	maxInstructions  = 8000
	maxAgentMinutes  = 12 * 60
	agentContextMsgs = 20
	agentContextLen  = 8000
)

type agents struct {
	a     *API
	queue chan store.Message
	wake  chan struct{}
	// sessions wakes SaveSessions.
	sessions chan struct{}

	mu         sync.Mutex
	runnerSeen time.Time
}

func newAgents(a *API) *agents {
	g := &agents{a: a, queue: make(chan store.Message, 1000), wake: make(chan struct{}, 1), sessions: make(chan struct{}, 1)}
	if a.opts.RunnerToken != "" {
		go g.work() // one at a time, so a conversation's messages reach its agent in order
	}
	return g
}

// message looks for agents that a new message is meant for, in the background.
func (g *agents) message(m store.Message, authorIsBot bool) {
	if authorIsBot || g.a.opts.RunnerToken == "" {
		return
	}
	select {
	case g.queue <- m:
	default:
		g.a.log.Warn("agent queue full; dropping message", "message_id", m.ID)
	}
}

func (g *agents) work() {
	for m := range g.queue {
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		if err := g.handle(ctx, m); err != nil {
			g.a.log.Error("agent message", "message_id", m.ID, "err", err)
		}
		cancel()
	}
}

func (g *agents) handle(ctx context.Context, m store.Message) error {
	list, err := g.a.store.ConversationAgents(ctx, m.ConversationID)
	if err != nil || len(list) == 0 {
		return err
	}
	conv, err := g.a.store.Conversation(ctx, m.ConversationID)
	if err != nil {
		return err
	}
	for _, ag := range list {
		addressed := conv.Kind == "dm" || mentions(m.Body, ag.Username) || m.ReplyTo != nil && m.ReplyTo.AuthorID == ag.ID
		// In a task's discussion, a plain "stop" is for whichever agent is working on it.
		if !addressed && !(conv.Kind == "task" && isStop(m.Body, ag.Username)) {
			continue
		}
		// Tasks spend the workspace's money, so guests can't start them.
		role, err := g.a.store.Role(ctx, ag.WorkspaceID, m.AuthorID)
		if err != nil && !errors.Is(err, store.ErrNotFound) {
			return err
		}
		if role != store.RoleOwner && role != store.RoleMember {
			if err := g.post(ctx, ag.ID, m.ConversationID, "Only members of the workspace can give me tasks.", nil, &m.ID); err != nil {
				return err
			}
			continue
		}
		if isStop(m.Body, ag.Username) {
			err := g.stop(ctx, ag.ID, m.ConversationID, 0)
			if errors.Is(err, store.ErrNotFound) && addressed {
				err = g.post(ctx, ag.ID, m.ConversationID, "I'm not working on anything here.", nil, &m.ID)
			}
			if err != nil && !errors.Is(err, store.ErrNotFound) {
				return err
			}
			continue
		}
		id, created, err := g.a.store.AddAgentInput(ctx, ag.ID, m)
		if err != nil {
			return err
		}
		if !created {
			continue
		}
		text := "Waiting to start…"
		if !g.runnerOnline() {
			text = "Waiting to start… (this server's agent runner isn't connected)"
		}
		st, _, err := g.a.store.CreateMessage(ctx, m.ConversationID, ag.ID, text, nil, nil, &m.ID)
		if errors.Is(err, store.ErrBadReply) { // the message was deleted already
			st, _, err = g.a.store.CreateMessage(ctx, m.ConversationID, ag.ID, text, nil, nil, nil)
		}
		if err != nil {
			return err
		}
		if err := g.a.store.SetTaskStatusMessage(ctx, id, st.ID); err != nil {
			return err
		}
		if st, err = g.a.store.Message(ctx, st.ID); err != nil { // now it knows its task
			return err
		}
		g.a.publishMessage(ctx, "message.created", st)
		select {
		case g.wake <- struct{}{}:
		default:
		}
	}
	return nil
}

// stop asks an agent to stop its task in a conversation: the one with taskID, or any if it's 0.
func (g *agents) stop(ctx context.Context, botID, convID, taskID int64) error {
	t, ended, err := g.a.store.StopAgentTask(ctx, botID, convID, taskID)
	if err != nil {
		return err
	}
	if ended {
		g.status(ctx, t, "Stopped before it started.")
	} else {
		g.status(ctx, t, "Stopping…")
	}
	return nil
}

func (g *agents) runnerOnline() bool {
	g.mu.Lock()
	defer g.mu.Unlock()
	return time.Since(g.runnerSeen) < 2*claimWait
}

func (g *agents) post(ctx context.Context, botID, convID int64, text string, clientID *string, replyTo *int64) error {
	m, created, err := g.a.store.CreateMessage(ctx, convID, botID, text, clientID, nil, replyTo)
	if err != nil || !created {
		return err
	}
	g.a.publishMessage(ctx, "message.created", m)
	return nil
}

// status updates the task's status message.
func (g *agents) status(ctx context.Context, t store.AgentTask, text string) {
	if t.StatusMessageID == nil {
		return
	}
	m, ok, err := g.a.store.SetMessageBody(ctx, *t.StatusMessageID, text)
	if err != nil {
		g.a.log.Error("agent status", "task_id", t.ID, "err", err)
	} else if ok {
		g.a.publishMessage(ctx, "message.updated", m)
	}
}

func isNameRune(b byte) bool { return b == '_' || b >= '0' && b <= '9' || b >= 'a' && b <= 'z' }

// mentions reports whether text has @username as a whole word.
func mentions(text, username string) bool {
	text, at := strings.ToLower(text), "@"+username
	for {
		i := strings.Index(text, at)
		if i < 0 {
			return false
		}
		rest := text[i+len(at):]
		if (i == 0 || !isNameRune(text[i-1])) && (rest == "" || !isNameRune(rest[0])) {
			return true
		}
		text = rest
	}
}

// isStop reports whether the message is just "stop", with or without the mention.
func isStop(text, username string) bool {
	s := strings.TrimSpace(strings.ReplaceAll(strings.ToLower(text), "@"+username, ""))
	return strings.Trim(s, " .!,/") == "stop"
}

// WatchAgentTasks fails tasks that no runner is working on any more, until ctx ends.
func (a *API) WatchAgentTasks(ctx context.Context) {
	if a.opts.RunnerToken == "" {
		return
	}
	var cleaned time.Time
	t := time.NewTicker(15 * time.Second)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
		a.expireAgentTasks(ctx, runnerQuiet, agentQueueLimit)
		if time.Since(cleaned) > time.Hour {
			cleaned = time.Now()
			if err := a.store.DeleteOldAgentSteps(ctx, keepSteps); err != nil && ctx.Err() == nil {
				a.log.Error("delete old agent steps", "err", err)
			}
		}
	}
}

func (a *API) expireAgentTasks(ctx context.Context, quiet, waiting time.Duration) {
	tasks, err := a.store.ExpireAgentTasks(ctx, quiet, waiting)
	if err != nil && ctx.Err() == nil {
		a.log.Error("expire agent tasks", "err", err)
	}
	for _, t := range tasks {
		if t.StartedAt == nil {
			a.agents.status(ctx, t, "Couldn't start: no agent runner was available. Send the task again to retry.")
		} else {
			a.agents.status(ctx, t, "Interrupted: the agent runner stopped. Files are kept; send a message to carry on.")
		}
	}
}

// ---- API keys at rest ----

func (a *API) keyCipher() cipher.AEAD {
	m := hmac.New(sha256.New, a.secret)
	m.Write([]byte("meown agent api keys v1"))
	block, err := aes.NewCipher(m.Sum(nil))
	if err != nil {
		panic(err)
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		panic(err)
	}
	return gcm
}

// sealKey encrypts an API key. It only opens for the same bot.
func (a *API) sealKey(botID int64, key string) []byte {
	return a.seal(strconv.FormatInt(botID, 10), key)
}

func (a *API) openKey(botID int64, sealed []byte) (string, error) {
	return a.unseal(strconv.FormatInt(botID, 10), sealed)
}

// seal encrypts a secret. It only opens for the same owner.
func (a *API) seal(owner, key string) []byte {
	c := a.keyCipher()
	nonce := make([]byte, c.NonceSize())
	_, _ = rand.Read(nonce)
	return c.Seal(nonce, nonce, []byte(key), []byte(owner))
}

func (a *API) unseal(owner string, sealed []byte) (string, error) {
	c := a.keyCipher()
	if len(sealed) < c.NonceSize() {
		return "", errors.New("sealed key too short")
	}
	b, err := c.Open(nil, sealed[:c.NonceSize()], sealed[c.NonceSize():], []byte(owner))
	return string(b), err
}

// ---- managing agents ----

// AgentRequest describes an AI agent. api_key is the model provider's key; it's stored encrypted
// and never returned. Give it a spending limit at the provider.
type AgentRequest struct {
	Username    string `json:"username"`
	DisplayName string `json:"display_name,omitempty"`
	store.AgentConfig
	APIKey string `json:"api_key,omitempty"`
	// Connections replaces the apps the agent can use; leave it out to keep them.
	Connections *[]ConnectionRequest `json:"connections,omitempty"`
}

type agentList struct {
	// Enabled is false when this server isn't set up to run agents.
	Enabled bool          `json:"enabled"`
	Agents  []store.Agent `json:"agents"`
	// Removed agents, for owners only.
	Removed []store.RemovedAgent `json:"removed,omitempty"`
}

var modelRE = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._:/@~-]{0,99}$`)

func validAgent(w http.ResponseWriter, req *AgentRequest) bool {
	bad := func(code, msg string) bool { writeError(w, http.StatusBadRequest, code, msg); return false }
	providers, ok := agentProviders[req.Agent]
	if !ok {
		return bad("invalid_agent", "agent must be opencode, claude or codex")
	}
	if !slices.Contains(providers, req.Provider) {
		return bad("invalid_provider", req.Agent+" works with "+strings.Join(providers, ", "))
	}
	req.Model, req.Instructions, req.APIKey = strings.TrimSpace(req.Model), strings.TrimSpace(req.Instructions), strings.TrimSpace(req.APIKey)
	if !modelRE.MatchString(req.Model) {
		return bad("invalid_model", "enter the provider's name for the model, without spaces")
	}
	if utf8.RuneCountInString(req.Instructions) > maxInstructions {
		return bad("invalid_instructions", fmt.Sprintf("instructions can be at most %d characters", maxInstructions))
	}
	if req.TimeLimitMinutes == 0 {
		req.TimeLimitMinutes = 60
	}
	if req.TimeLimitMinutes < 1 || req.TimeLimitMinutes > maxAgentMinutes {
		return bad("invalid_time_limit", fmt.Sprintf("the time limit must be 1-%d minutes", maxAgentMinutes))
	}
	if req.APIKey != "" && (len(req.APIKey) < 8 || len(req.APIKey) > 500 || strings.ContainsFunc(req.APIKey, func(r rune) bool { return r <= ' ' || r > '~' })) {
		return bad("invalid_api_key", "that doesn't look like an API key")
	}
	return true
}

func keyHint(key string) string {
	if len(key) < 16 {
		return ""
	}
	return key[len(key)-4:]
}

func (a *API) listAgents(w http.ResponseWriter, r *http.Request) {
	id, ok := pathID(w, r)
	if !ok {
		return
	}
	role, ok := a.requireRole(w, r, id, store.RoleOwner, store.RoleMember)
	if !ok {
		return
	}
	list, err := a.store.Agents(r.Context(), id)
	if err != nil {
		a.internal(w, r, err)
		return
	}
	res := agentList{Enabled: a.opts.RunnerToken != "", Agents: list}
	if role == store.RoleOwner {
		if res.Removed, err = a.store.RemovedAgents(r.Context(), id); err != nil {
			a.internal(w, r, err)
			return
		}
	} else {
		for _, ag := range list {
			for i, c := range ag.Connections {
				ag.Connections[i] = store.Connection{Name: c.Name}
			}
		}
	}
	writeJSON(w, http.StatusOK, res)
}

func (a *API) createAgent(w http.ResponseWriter, r *http.Request) {
	id, ok := pathID(w, r)
	if !ok {
		return
	}
	var req AgentRequest
	if !readJSON(w, r, &req) {
		return
	}
	if _, ok := a.requireRole(w, r, id, store.RoleOwner); !ok {
		return
	}
	if a.opts.RunnerToken == "" {
		writeError(w, http.StatusConflict, "agents_disabled", "this server isn't set up to run agents")
		return
	}
	req.Username = strings.TrimPrefix(strings.ToLower(strings.TrimSpace(req.Username)), "@")
	if !usernameRE.MatchString(req.Username) {
		writeError(w, http.StatusBadRequest, "invalid_username", "username must be 2-32 characters: a-z, 0-9, _")
		return
	}
	if !validAgent(w, &req) {
		return
	}
	if req.APIKey == "" {
		writeError(w, http.StatusBadRequest, "invalid_api_key", "an API key is needed")
		return
	}
	name := cleanName(req.DisplayName)
	if name == "" {
		name = req.Username
	}
	conns, ok := a.checkConnections(w, r, req.Connections, nil)
	if !ok || !a.canSaveSessions(w, r, id, req.OpenKnow) {
		return
	}
	ag, err := a.store.CreateAgent(r.Context(), id, currentUser(r).ID, req.Username, name, newToken(), req.AgentConfig, keyHint(req.APIKey),
		func(botID int64) ([]byte, []store.Connection) {
			key := a.sealKey(botID, req.APIKey)
			if conns == nil {
				return key, nil
			}
			return key, conns(botID)
		})
	if errors.Is(err, store.ErrConflict) {
		writeError(w, http.StatusConflict, "username_taken", "that username is taken")
		return
	}
	if err != nil {
		a.internal(w, r, err)
		return
	}
	writeJSON(w, http.StatusCreated, ag)
}

func (a *API) updateAgent(w http.ResponseWriter, r *http.Request) {
	var req AgentRequest
	if !readJSON(w, r, &req) {
		return
	}
	bot, ok := a.ownBot(w, r)
	if !ok {
		return
	}
	old, err := a.store.Agent(r.Context(), bot.ID)
	if errors.Is(err, store.ErrNotFound) {
		writeError(w, http.StatusNotFound, "agent_not_found", "no such agent")
		return
	}
	if err != nil {
		a.internal(w, r, err)
		return
	}
	if !validAgent(w, &req) {
		return
	}
	if req.Provider != old.Provider && req.APIKey == "" {
		writeError(w, http.StatusBadRequest, "invalid_api_key", "a different provider needs its own API key")
		return
	}
	name := cleanName(req.DisplayName)
	if name == "" {
		name = old.DisplayName
	}
	seal, ok := a.checkConnections(w, r, req.Connections, old.Connections)
	if !ok || !a.canSaveSessions(w, r, old.WorkspaceID, req.OpenKnow) {
		return
	}
	var conns []store.Connection
	if seal != nil {
		conns = seal(bot.ID)
	}
	var sealed []byte
	if req.APIKey != "" {
		sealed = a.sealKey(bot.ID, req.APIKey)
	}
	ag, err := a.store.UpdateAgent(r.Context(), bot.ID, name, req.AgentConfig, sealed, keyHint(req.APIKey), conns)
	if err != nil {
		a.internal(w, r, err)
		return
	}
	if ag.DisplayName != old.DisplayName {
		a.publishUser(r.Context(), ag.User)
	}
	writeJSON(w, http.StatusOK, ag)
}

// ---- the runner's side ----

// ClaimRequest names the runner. Each run of a runner needs a new name.
type ClaimRequest struct {
	Runner string `json:"runner"`
}

// SyncRequest reports on a task. after is the id of the last input the runner has.
type SyncRequest struct {
	Runner   string `json:"runner"`
	After    int64  `json:"after"`
	Progress string `json:"progress"`
	// Steps are what the agent did since the last report: new steps, and ones that changed.
	Steps []store.AgentStep `json:"steps,omitempty"`
}

// AnswerRequest is what the agent said in one turn, numbered from 1.
type AnswerRequest struct {
	Runner string `json:"runner"`
	Turn   int    `json:"turn"`
	Text   string `json:"text"`
}

// FinishRequest ends a task as done, stopped or failed; error says why it failed.
type FinishRequest struct {
	Runner string `json:"runner"`
	After  int64  `json:"after"`
	State  string `json:"state"`
	Error  string `json:"error,omitempty"`
	// Summary goes in the status message, such as "2m 10s, 5 steps".
	Summary string `json:"summary,omitempty"`
}

type runnerTask struct {
	ID             int64 `json:"id"`
	BotID          int64 `json:"bot_id"`
	ConversationID int64 `json:"conversation_id"`
	store.AgentConfig
	Username string `json:"username"`
	APIKey   string `json:"api_key"`
	// Context is the conversation just before the task.
	Context string             `json:"context"`
	Inputs  []store.AgentInput `json:"inputs"`
	// Connections are the apps it can use, with their tokens.
	Connections []runnerConnection `json:"connections"`
	// TasksToken opens this server's own MCP tools (POST /api/v1/mcp) while the task runs. Empty if the
	// agent isn't in any project.
	TasksToken string `json:"tasks_token,omitempty"`
}

type syncResponse struct {
	Stop   bool               `json:"stop"`
	Inputs []store.AgentInput `json:"inputs"`
}

type finishResponse struct {
	Finished bool `json:"finished"`
}

func (a *API) runnerOnly(next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		want := sha256.Sum256([]byte(a.opts.RunnerToken))
		got := sha256.Sum256([]byte(bearerToken(r)))
		if a.opts.RunnerToken == "" || subtle.ConstantTimeCompare(want[:], got[:]) != 1 {
			writeError(w, http.StatusUnauthorized, "unauthorized", "invalid runner token")
			return
		}
		a.agents.mu.Lock()
		a.agents.runnerSeen = time.Now()
		a.agents.mu.Unlock()
		next(w, r)
	}
}

func (a *API) claimTask(w http.ResponseWriter, r *http.Request) {
	var req ClaimRequest
	if !readJSON(w, r, &req) {
		return
	}
	if req.Runner == "" || len(req.Runner) > 100 {
		writeError(w, http.StatusBadRequest, "bad_request", "runner must be 1-100 bytes")
		return
	}
	end := time.After(claimWait)
	for {
		t, sealed, err := a.store.ClaimAgentTask(r.Context(), req.Runner)
		if err == nil {
			a.startTask(w, r, req.Runner, t, sealed)
			return
		}
		if r.Context().Err() != nil {
			return
		}
		if !errors.Is(err, store.ErrNotFound) {
			a.internal(w, r, err)
			return
		}
		select {
		case <-a.agents.wake:
		case <-time.After(3 * time.Second): // a task queued through another server
		case <-end:
			w.WriteHeader(http.StatusNoContent)
			return
		case <-r.Context().Done():
			return
		}
	}
}

func (a *API) startTask(w http.ResponseWriter, r *http.Request, runner string, t store.AgentTask, sealed []byte) {
	ctx := r.Context()
	fail := func(err error, say string) {
		a.log.Error("start agent task", "task_id", t.ID, "err", err)
		if _, _, err := a.store.FinishAgentTask(ctx, t.ID, runner, store.TaskFailed, 0); err == nil {
			a.agents.status(ctx, t, say)
		}
		w.WriteHeader(http.StatusNoContent)
	}
	const oops = "Couldn't start, because of a problem on the server."
	key, err := a.openKey(t.BotID, sealed)
	if err != nil {
		fail(err, "Couldn't start: my API key can't be read. A workspace owner needs to enter it again.")
		return
	}
	ag, err := a.store.Agent(ctx, t.BotID)
	if err != nil {
		fail(err, oops)
		return
	}
	conns, err := a.openConnections(t.BotID, ag.Connections)
	if err != nil {
		fail(err, "Couldn't start: a connection's token can't be read. A workspace owner needs to enter it again.")
		return
	}
	inputs, err := a.store.AgentInputs(ctx, t.ID, 0)
	if err != nil {
		fail(err, oops)
		return
	}
	if len(inputs) == 0 {
		fail(errors.New("no inputs"), "Nothing to do: the message was deleted.")
		return
	}
	before, err := a.agentContext(ctx, t, inputs[0].MessageID)
	if err != nil {
		fail(err, oops)
		return
	}
	token, about, err := a.projectWork(ctx, t, ag.User)
	if err != nil {
		fail(err, oops)
		return
	}
	a.agents.status(ctx, t, "Starting…")
	writeJSON(w, http.StatusOK, runnerTask{ID: t.ID, BotID: t.BotID, ConversationID: t.ConversationID, AgentConfig: ag.AgentConfig,
		Username: ag.Username, APIKey: key, Context: about + before, Inputs: inputs, Connections: conns, TasksToken: token})
}

// agentContext is the conversation leading up to a message, oldest first.
func (a *API) agentContext(ctx context.Context, t store.AgentTask, before int64) (string, error) {
	msgs, err := a.store.Messages(ctx, t.ConversationID, before, 0, agentContextMsgs)
	if err != nil {
		return "", err
	}
	conv, err := a.store.Conversation(ctx, t.ConversationID)
	if err != nil {
		return "", err
	}
	names := map[int64]string{}
	for _, u := range slices.Concat(conv.Members, conv.FormerMembers) {
		names[u.ID] = u.Username
	}
	var lines []string
	size := 0
	for _, m := range slices.Backward(msgs) {
		name := names[m.AuthorID]
		if name == "" {
			name = "someone"
		}
		line := "@" + name + ": " + m.Body
		if size += len(line); size > agentContextLen {
			break
		}
		if m.Body != "" {
			lines = append(lines, line)
		}
	}
	slices.Reverse(lines)
	return strings.Join(lines, "\n"), nil
}

// liveTask loads a task the runner is still working on, writing a 410 if it isn't.
func (a *API) liveTask(w http.ResponseWriter, r *http.Request, runner string) (store.AgentTask, bool) {
	id, ok := pathID(w, r)
	if !ok {
		return store.AgentTask{}, false
	}
	t, err := a.store.SeenAgentTask(r.Context(), id, runner)
	if errors.Is(err, store.ErrNotFound) {
		writeError(w, http.StatusGone, "task_gone", "this task has ended")
		return t, false
	}
	if err != nil {
		a.internal(w, r, err)
		return t, false
	}
	return t, true
}

func (a *API) syncTask(w http.ResponseWriter, r *http.Request) {
	var req SyncRequest
	if !readJSONLimit(w, r, &req, 4<<20) {
		return
	}
	t, ok := a.liveTask(w, r, req.Runner)
	if !ok {
		return
	}
	if err := a.saveSteps(r.Context(), t, req.Steps); err != nil {
		a.internal(w, r, err)
		return
	}
	if p := strings.TrimSpace(req.Progress); p != "" && !t.StopRequested {
		a.agents.status(r.Context(), t, "Working… "+cut(p, 500))
	}
	inputs, err := a.store.AgentInputs(r.Context(), t.ID, req.After)
	if err != nil {
		a.internal(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, syncResponse{Stop: t.StopRequested, Inputs: inputs})
}

// saveSteps keeps what the agent did, and shows it to those who have the task open.
func (a *API) saveSteps(ctx context.Context, t store.AgentTask, steps []store.AgentStep) error {
	steps = slices.DeleteFunc(steps, func(s store.AgentStep) bool {
		return s.Seq < 1 || s.Seq > maxAgentSteps || s.Kind != "thought" && s.Kind != "text" && s.Kind != "tool"
	})
	if len(steps) == 0 {
		return nil
	}
	for i := range steps {
		s := &steps[i]
		s.Title, s.Status = cut(s.Title, 500), cut(s.Status, 20)
		s.Input, s.Output = cut(s.Input, maxAgentStep), cut(s.Output, maxAgentStep)
	}
	if err := a.store.SaveAgentSteps(ctx, t.ID, steps); err != nil {
		return err
	}
	who, err := a.store.AgentWatchers(ctx, t.ID)
	if err != nil {
		return err
	}
	a.publish(who, "agent.steps", agentSteps{TaskID: t.ID, Steps: steps})
	return nil
}

type agentSteps struct {
	TaskID int64             `json:"task_id"`
	Steps  []store.AgentStep `json:"steps"`
}

// agentTask loads the task in the path for someone who may watch and stop it: an owner or member
// of the agent's workspace who can read the conversation. For others it writes a 404.
func (a *API) agentTask(w http.ResponseWriter, r *http.Request) (store.AgentTask, bool) {
	id, ok := pathID(w, r)
	if !ok {
		return store.AgentTask{}, false
	}
	t, ws, err := a.store.AgentTask(r.Context(), id)
	if err == nil {
		var role string
		role, err = a.store.Role(r.Context(), ws, currentUser(r).ID)
		if err == nil && role != store.RoleOwner && role != store.RoleMember {
			err = store.ErrNotFound
		}
	}
	if err == nil {
		if ok, err = a.store.IsMember(r.Context(), t.ConversationID, currentUser(r).ID); err == nil && !ok {
			err = store.ErrNotFound
		}
	}
	if err != nil {
		a.failed(w, r, err, "task")
	}
	return t, err == nil
}

func (a *API) agentTaskSteps(w http.ResponseWriter, r *http.Request) {
	t, ok := a.agentTask(w, r)
	if !ok {
		return
	}
	steps, err := a.store.AgentSteps(r.Context(), t.ID)
	if err != nil {
		a.internal(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, agentSteps{TaskID: t.ID, Steps: steps})
}

// stopAgentTask stops a task. One that has already ended is fine too.
func (a *API) stopAgentTask(w http.ResponseWriter, r *http.Request) {
	t, ok := a.agentTask(w, r)
	if !ok {
		return
	}
	if err := a.agents.stop(r.Context(), t.BotID, t.ConversationID, t.ID); err != nil && !errors.Is(err, store.ErrNotFound) {
		a.internal(w, r, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (a *API) answerTask(w http.ResponseWriter, r *http.Request) {
	var req AnswerRequest
	if !readJSONLimit(w, r, &req, 1<<20) {
		return
	}
	t, ok := a.liveTask(w, r, req.Runner)
	if !ok {
		return
	}
	for i, part := range splitAnswer(req.Text) {
		id := fmt.Sprintf("agent-%d-%d-%d", t.ID, req.Turn, i)
		if err := a.agents.post(r.Context(), t.BotID, t.ConversationID, part, &id, nil); err != nil {
			a.internal(w, r, err)
			return
		}
	}
	w.WriteHeader(http.StatusNoContent)
}

func (a *API) finishTask(w http.ResponseWriter, r *http.Request) {
	var req FinishRequest
	if !readJSON(w, r, &req) {
		return
	}
	id, ok := pathID(w, r)
	if !ok {
		return
	}
	text := map[string]string{store.TaskDone: "Finished", store.TaskStopped: "Stopped", store.TaskFailed: "Failed"}[req.State]
	if text == "" {
		writeError(w, http.StatusBadRequest, "bad_request", "state must be done, stopped or failed")
		return
	}
	t, finished, err := a.store.FinishAgentTask(r.Context(), id, req.Runner, req.State, req.After)
	if errors.Is(err, store.ErrNotFound) {
		writeError(w, http.StatusGone, "task_gone", "this task has ended")
		return
	}
	if err != nil {
		a.internal(w, r, err)
		return
	}
	if finished {
		if s := strings.TrimSpace(req.Summary); s != "" {
			text += " (" + cut(s, 200) + ")"
		}
		if s := strings.TrimSpace(req.Error); s != "" {
			text += ": " + cut(s, 1000)
		}
		a.agents.status(r.Context(), t, text)
		a.agents.wakeSessions()
	}
	writeJSON(w, http.StatusOK, finishResponse{Finished: finished})
}

// cut shortens s to n characters.
func cut(s string, n int) string {
	if utf8.RuneCountInString(s) <= n {
		return s
	}
	return string([]rune(s)[:n-1]) + "…"
}

// splitAnswer breaks a long answer into messages, at line ends where it can.
func splitAnswer(s string) []string {
	const max = 4000
	var parts []string
	rest := []rune(strings.TrimSpace(s))
	for len(rest) > 0 {
		if len(rest) <= max {
			return append(parts, string(rest))
		}
		if len(parts) == maxAgentAnswer-1 {
			const note = "\n\n(The rest of this answer was too long to post.)"
			return append(parts, strings.TrimSpace(string(rest[:max-len(note)]))+note)
		}
		at := max
		for i := max; i > max/2; i-- {
			if rest[i-1] == '\n' {
				at = i
				break
			}
		}
		if p := strings.TrimSpace(string(rest[:at])); p != "" {
			parts = append(parts, p)
		}
		rest = []rune(strings.TrimSpace(string(rest[at:])))
	}
	return parts
}
