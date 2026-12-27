package api

import (
	"encoding/json"
	"errors"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"unicode/utf8"

	"meown/server/internal/store"
)

// CreateBotRequest adds a bot to a workspace. webhook_url receives messages in the bot's
// conversations and its slash commands; leave it out for bots that only use the API.
type CreateBotRequest struct {
	Username    string             `json:"username"`
	DisplayName string             `json:"display_name,omitempty"`
	WebhookURL  *string            `json:"webhook_url,omitempty"`
	Commands    []store.BotCommand `json:"commands,omitempty"`
}

// UpdateBotRequest changes the fields given. An empty webhook_url removes the webhook;
// commands replaces the whole list.
type UpdateBotRequest struct {
	DisplayName *string             `json:"display_name,omitempty"`
	WebhookURL  *string             `json:"webhook_url,omitempty"`
	Commands    *[]store.BotCommand `json:"commands,omitempty"`
}

// RunCommandRequest runs a bot's slash command: "/weather berlin" is {command: "weather", text: "berlin"}.
type RunCommandRequest struct {
	Command string `json:"command"`
	Text    string `json:"text"`
}

type botCredentials struct {
	store.Bot
	// Token is the bot's API token (scopes read, write). Shown once.
	Token string `json:"token"`
	// WebhookSecret verifies the X-Meown-Signature of webhook requests. Shown once.
	WebhookSecret string `json:"webhook_secret"`
}

type botList struct {
	Bots []store.Bot `json:"bots"`
}

type commandList struct {
	Commands []store.CommandInfo `json:"commands"`
}

type commandResult struct {
	// Message is the bot's reply, if its webhook answered with {"text": "..."}.
	Message *store.Message `json:"message"`
}

var commandRE = regexp.MustCompile(`^[a-z0-9_-]{1,32}$`)

func validWebhook(w http.ResponseWriter, raw *string) bool {
	if raw == nil || *raw == "" {
		return true
	}
	u, err := url.Parse(*raw)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" || len(*raw) > 2000 {
		writeError(w, http.StatusBadRequest, "invalid_webhook_url", "webhook_url must be an http(s) URL")
		return false
	}
	return true
}

func validCommands(w http.ResponseWriter, cmds []store.BotCommand) bool {
	if len(cmds) > 25 {
		writeError(w, http.StatusBadRequest, "invalid_commands", "a bot can have at most 25 commands")
		return false
	}
	for i := range cmds {
		cmds[i].Command = strings.TrimPrefix(strings.ToLower(strings.TrimSpace(cmds[i].Command)), "/")
		if !commandRE.MatchString(cmds[i].Command) || utf8.RuneCountInString(cmds[i].Description) > 200 {
			writeError(w, http.StatusBadRequest, "invalid_commands", "commands are 1-32 characters (a-z, 0-9, _ -) with descriptions up to 200")
			return false
		}
	}
	return true
}

func (a *API) listBots(w http.ResponseWriter, r *http.Request) {
	id, ok := pathID(w, r)
	if !ok {
		return
	}
	if _, ok := a.requireRole(w, r, id, store.RoleOwner, store.RoleMember); !ok {
		return
	}
	bots, err := a.store.Bots(r.Context(), id)
	if err != nil {
		a.internal(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, botList{Bots: bots})
}

func (a *API) createBot(w http.ResponseWriter, r *http.Request) {
	id, ok := pathID(w, r)
	if !ok {
		return
	}
	var req CreateBotRequest
	if !readJSON(w, r, &req) {
		return
	}
	if _, ok := a.requireRole(w, r, id, store.RoleOwner); !ok {
		return
	}
	req.Username = strings.ToLower(strings.TrimSpace(req.Username))
	if !usernameRE.MatchString(req.Username) {
		writeError(w, http.StatusBadRequest, "invalid_username", "username must be 2-32 characters: a-z, 0-9, _")
		return
	}
	name := cleanName(req.DisplayName)
	if name == "" {
		name = req.Username
	}
	if !validWebhook(w, req.WebhookURL) || !validCommands(w, req.Commands) {
		return
	}
	if req.WebhookURL != nil && *req.WebhookURL == "" {
		req.WebhookURL = nil
	}
	secret := newToken()
	bot, err := a.store.CreateBot(r.Context(), id, currentUser(r).ID, req.Username, name, req.WebhookURL, secret, req.Commands)
	if errors.Is(err, store.ErrConflict) {
		writeError(w, http.StatusConflict, "username_taken", "that username is taken")
		return
	}
	if err != nil {
		a.internal(w, r, err)
		return
	}
	token, err := a.botToken(r, bot.ID)
	if err != nil {
		a.internal(w, r, err)
		return
	}
	writeJSON(w, http.StatusCreated, botCredentials{Bot: bot, Token: token, WebhookSecret: secret})
}

func (a *API) botToken(r *http.Request, botID int64) (string, error) {
	token := apiTokenPrefix + strings.TrimPrefix(newToken(), "mw_")
	_, err := a.store.CreateToken(r.Context(), botID, "bot", token, []string{"read", "write"})
	return token, err
}

// ownBot loads the bot in the path and checks the caller owns its workspace.
func (a *API) ownBot(w http.ResponseWriter, r *http.Request) (store.Bot, bool) {
	id, ok := pathID(w, r)
	if !ok {
		return store.Bot{}, false
	}
	bot, err := a.store.Bot(r.Context(), id)
	if errors.Is(err, store.ErrNotFound) {
		writeError(w, http.StatusNotFound, "bot_not_found", "no such bot")
		return bot, false
	}
	if err != nil {
		a.internal(w, r, err)
		return bot, false
	}
	role, err := a.store.Role(r.Context(), bot.WorkspaceID, currentUser(r).ID)
	if err != nil || role != store.RoleOwner {
		writeError(w, http.StatusNotFound, "bot_not_found", "no such bot")
		return bot, false
	}
	return bot, true
}

func (a *API) updateBot(w http.ResponseWriter, r *http.Request) {
	var req UpdateBotRequest
	if !readJSON(w, r, &req) {
		return
	}
	bot, ok := a.ownBot(w, r)
	if !ok {
		return
	}
	if req.DisplayName != nil {
		n := cleanName(*req.DisplayName)
		if n == "" {
			writeError(w, http.StatusBadRequest, "invalid_display_name", "display name must be 1-64 characters")
			return
		}
		req.DisplayName = &n
	}
	var cmds []store.BotCommand
	if req.Commands != nil {
		cmds = *req.Commands
		if cmds == nil {
			cmds = []store.BotCommand{}
		}
		if !validCommands(w, cmds) {
			return
		}
	}
	if !validWebhook(w, req.WebhookURL) {
		return
	}
	bot, err := a.store.UpdateBot(r.Context(), bot.ID, req.DisplayName, req.WebhookURL, cmds)
	if err != nil {
		a.internal(w, r, err)
		return
	}
	if req.DisplayName != nil {
		a.publishUser(r.Context(), bot.User)
	}
	writeJSON(w, http.StatusOK, bot)
}

// resetBotCredentials revokes the bot's tokens and issues a new token and webhook secret.
func (a *API) resetBotCredentials(w http.ResponseWriter, r *http.Request) {
	bot, ok := a.ownBot(w, r)
	if !ok {
		return
	}
	secret := newToken()
	if err := a.store.ResetBotCredentials(r.Context(), bot.ID, secret); err != nil {
		a.internal(w, r, err)
		return
	}
	token, err := a.botToken(r, bot.ID)
	if err != nil {
		a.internal(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, botCredentials{Bot: bot, Token: token, WebhookSecret: secret})
}

func (a *API) deleteBot(w http.ResponseWriter, r *http.Request) {
	bot, ok := a.ownBot(w, r)
	if !ok {
		return
	}
	left, stopped, err := a.store.RemoveBot(r.Context(), bot.ID, currentUser(r).ID)
	if err != nil {
		a.internal(w, r, err)
		return
	}
	a.hub.Disconnect(bot.ID)
	for _, t := range stopped {
		a.agents.status(r.Context(), t, "Stopped: this agent was removed.")
	}
	for _, c := range left {
		a.publishConversation(r, c, "conversation.updated")
	}
	w.WriteHeader(http.StatusNoContent)
}

func (a *API) listCommands(w http.ResponseWriter, r *http.Request) {
	id, ok := pathID(w, r)
	if !ok || !a.requireMember(w, r, id) {
		return
	}
	cmds, err := a.store.Commands(r.Context(), id)
	if err != nil {
		a.internal(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, commandList{Commands: cmds})
}

// runCommand sends a slash command to the bot that handles it and waits (up to 5 s) for the
// answer. A reply of {"text": "..."} is posted to the conversation as the bot.
func (a *API) runCommand(w http.ResponseWriter, r *http.Request) {
	id, ok := pathID(w, r)
	if !ok {
		return
	}
	var req RunCommandRequest
	if !readJSON(w, r, &req) {
		return
	}
	if !a.requireMember(w, r, id) {
		return
	}
	req.Command = strings.TrimPrefix(strings.ToLower(strings.TrimSpace(req.Command)), "/")
	if utf8.RuneCountInString(req.Text) > 4000 {
		writeError(w, http.StatusBadRequest, "invalid_body", "command text can be at most 4000 characters")
		return
	}
	hook, err := a.store.CommandHook(r.Context(), id, req.Command)
	if errors.Is(err, store.ErrNotFound) {
		writeError(w, http.StatusNotFound, "command_not_found", "no bot here handles /"+req.Command)
		return
	}
	if err != nil {
		a.internal(w, r, err)
		return
	}
	if hook.URL == "" {
		writeError(w, http.StatusBadGateway, "bot_unreachable", "the bot has no webhook")
		return
	}
	me := currentUser(r)
	body, _ := json.Marshal(map[string]any{"type": "command", "bot_id": hook.BotID, "conversation_id": id,
		"command": req.Command, "text": req.Text, "user": me})
	resp, status, err := a.hooks.post(r.Context(), hook, body)
	if err != nil || status >= 300 {
		a.log.Warn("slash command failed", "bot_id", hook.BotID, "status", status, "err", err)
		writeError(w, http.StatusBadGateway, "bot_unreachable", "the bot didn't answer")
		return
	}
	var reply struct {
		Text string `json:"text"`
	}
	json.Unmarshal(resp, &reply)
	reply.Text = strings.TrimSpace(reply.Text)
	if reply.Text == "" {
		writeJSON(w, http.StatusOK, commandResult{})
		return
	}
	if utf8.RuneCountInString(reply.Text) > 4000 {
		reply.Text = string([]rune(reply.Text)[:4000])
	}
	msg, _, err := a.store.CreateMessage(r.Context(), id, hook.BotID, reply.Text, nil, nil, nil)
	if err != nil {
		a.internal(w, r, err)
		return
	}
	a.signMessage(&msg)
	members, err := a.store.MemberIDs(r.Context(), id)
	if err != nil {
		a.internal(w, r, err)
		return
	}
	a.publish(members, "message.created", msg)
	a.hooks.message(msg, true)
	writeJSON(w, http.StatusOK, commandResult{Message: &msg})
}
