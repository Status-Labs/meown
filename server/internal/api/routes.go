package api

import (
	"net/http"

	"meown/server/internal/store"
)

type authKind int

const (
	authNone    authKind = iota // public
	authUser                    // a session, or an API token (read scope for GET, write scope otherwise)
	authSession                 // a session only: managing API tokens, logging out
	authRunner                  // an agent runner, with the server's runner token
	authMCP                     // authUser, or an agent's token for the task it's working on
)

// route is one endpoint: how to serve it and how to document it. Routes() and the
// OpenAPI spec are both built from this table, so they can't drift apart.
type route struct {
	pattern string // "METHOD /path"
	summary string
	auth    authKind
	query   []param // query parameters
	body    any     // request body type (zero value), or rawBody for raw uploads
	resp    any     // response body type (zero value); nil for 204 / non-JSON
	status  int     // success status; default 200
	h       http.HandlerFunc
}

type param struct{ name, desc string }

// rawBody marks endpoints that take the file itself as the request body.
type rawBody struct{}

// Response wrappers for list endpoints.
type (
	conversationList struct {
		Conversations []store.Conversation `json:"conversations"`
	}
	messageList struct {
		Messages []store.Message `json:"messages"`
	}
	userList struct {
		Users []store.User `json:"users"`
	}
	workspaceList struct {
		Workspaces []store.Workspace `json:"workspaces"`
	}
	memberList struct {
		Members []store.Member `json:"members"`
	}
	tokenList struct {
		Tokens []store.APIToken `json:"tokens"`
	}
	presenceList struct {
		Online []int64 `json:"online"`
	}
	readState struct {
		ConversationID int64 `json:"conversation_id"`
		LastReadID     int64 `json:"last_read_id"`
	}
)

func (a *API) routes() []route {
	return []route{
		// auth and profile
		{pattern: "POST /api/v1/auth/signup", summary: "Create an account and a session", body: Credentials{}, resp: authResponse{}, status: 201, h: a.signup},
		{pattern: "POST /api/v1/auth/login", summary: "Start a session", body: Credentials{}, resp: authResponse{}, h: a.login},
		{pattern: "POST /api/v1/auth/logout", summary: "End this session", auth: authSession, status: 204, h: a.logout},
		{pattern: "GET /api/v1/me", summary: "The signed-in user", auth: authUser, resp: store.User{}, h: a.me},
		{pattern: "PATCH /api/v1/me", summary: "Change your display name", auth: authUser, body: UpdateMeRequest{}, resp: store.User{}, h: a.updateMe},
		{pattern: "PUT /api/v1/me/avatar", summary: "Set your avatar (raw image, max 10 MB; cropped to 256 px)", auth: authUser, body: rawBody{}, resp: store.User{}, h: a.setAvatar},
		{pattern: "DELETE /api/v1/me/avatar", summary: "Remove your avatar", auth: authUser, resp: store.User{}, h: a.clearAvatar},
		{pattern: "GET /api/v1/avatars/{key}", summary: "An avatar image (key from a user's avatar field)", h: a.avatar},
		{pattern: "GET /api/v1/users", summary: "Find users by username prefix", auth: authUser,
			query: []param{{"q", "username prefix"}}, resp: userList{}, h: a.searchUsers},
		{pattern: "GET /api/v1/presence", summary: "Which of your contacts are online", auth: authUser, resp: presenceList{}, h: a.presence},

		// API tokens
		{pattern: "GET /api/v1/tokens", summary: "Your API tokens", auth: authSession, resp: tokenList{}, h: a.listTokens},
		{pattern: "POST /api/v1/tokens", summary: "Create an API token; the secret is only returned now", auth: authSession,
			body: CreateTokenRequest{}, resp: newTokenResponse{}, status: 201, h: a.createToken},
		{pattern: "DELETE /api/v1/tokens/{id}", summary: "Revoke an API token", auth: authSession, status: 204, h: a.revokeToken},

		// conversations and messages
		{pattern: "GET /api/v1/conversations", summary: "Your DMs and channels, most recently active first, with unread counts", auth: authUser,
			query: []param{{"tasks", "1 to include the discussions of tasks you follow"}}, resp: conversationList{}, h: a.conversations},
		{pattern: "POST /api/v1/dms", summary: "Open (or create) a DM with a user", auth: authUser, body: UsernameRequest{}, resp: store.Conversation{}, h: a.openDM},
		{pattern: "GET /api/v1/conversations/{id}/messages", summary: "Messages, ascending. Default: the latest page", auth: authUser,
			query: []param{{"before", "messages older than this id"}, {"after", "messages newer than this id (catch-up)"},
				{"around", "a window around this id"}, {"limit", "page size, max 200 (default 50)"}},
			resp: messageList{}, h: a.messages},
		{pattern: "POST /api/v1/conversations/{id}/messages", summary: "Send a message. Retrying with the same client_id is safe", auth: authUser,
			body: SendMessageRequest{}, resp: store.Message{}, status: 201, h: a.sendMessage},
		{pattern: "PATCH /api/v1/messages/{id}", summary: "Edit your message", auth: authUser, body: EditMessageRequest{}, resp: store.Message{}, h: a.editMessage},
		{pattern: "DELETE /api/v1/messages/{id}", summary: "Delete a message (yours, or any in a channel you own)", auth: authUser, status: 204, h: a.deleteMessage},
		{pattern: "DELETE /api/v1/messages/{id}/preview", summary: "Remove the link preview from your message", auth: authUser, status: 204, h: a.deletePreview},
		{pattern: "PUT /api/v1/messages/{id}/reactions/{emoji}", summary: "React to a message", auth: authUser, resp: store.Message{}, h: a.react(true)},
		{pattern: "DELETE /api/v1/messages/{id}/reactions/{emoji}", summary: "Remove your reaction", auth: authUser, resp: store.Message{}, h: a.react(false)},
		{pattern: "POST /api/v1/conversations/{id}/read", summary: "Mark read up to a message (syncs to your other devices)", auth: authUser, body: ReadRequest{}, resp: readState{}, h: a.markRead},
		{pattern: "POST /api/v1/conversations/{id}/typing", summary: "Tell the others you're typing (at most every 3 s)", auth: authUser, status: 204, h: a.typing},
		{pattern: "POST /api/v1/conversations/{id}/files", summary: "Upload a file (raw body, max 25 MB); attach it by id when sending", auth: authUser,
			query: []param{{"name", "file name"}}, body: rawBody{}, resp: store.Attachment{}, status: 201, h: a.upload},
		{pattern: "GET /api/v1/files/{id}/{variant}/{name}", summary: "Download a file via the signed url / thumb_url of an attachment",
			query: []param{{"exp", "expiry (from the signed link)"}, {"sig", "signature (from the signed link)"}}, h: a.download},
		{pattern: "GET /api/v1/search", summary: "Search messages you can read (words match by prefix), newest first", auth: authUser,
			query: []param{{"q", "search words"}, {"conversation_id", "limit to one conversation"}}, resp: messageList{}, h: a.search},
		{pattern: "GET /api/v1/events", summary: "WebSocket of live events {type, data}; browsers pass ?token=", auth: authUser,
			query: []param{{"token", "session or API token, for clients that can't set headers"}}, h: a.events},

		// workspaces, channels, invites
		{pattern: "GET /api/v1/workspaces", summary: "Your workspaces and your role in each", auth: authUser, resp: workspaceList{}, h: a.listWorkspaces},
		{pattern: "POST /api/v1/workspaces", summary: "Create a workspace (with #general)", auth: authUser, body: NameRequest{}, resp: store.Workspace{}, status: 201, h: a.createWorkspace},
		{pattern: "GET /api/v1/workspaces/{id}/members", summary: "People in a workspace (owners and members)", auth: authUser, resp: memberList{}, h: a.workspaceMembers},
		{pattern: "DELETE /api/v1/workspaces/{id}/members/{user_id}", summary: "Remove someone (owners), or leave (yourself)", auth: authUser, status: 204, h: a.removeMember},
		{pattern: "POST /api/v1/workspaces/{id}/channels", summary: "Create a channel", auth: authUser, body: CreateChannelRequest{}, resp: store.Conversation{}, status: 201, h: a.createChannel},
		{pattern: "POST /api/v1/conversations/{id}/members", summary: "Add a workspace person to a channel", auth: authUser, body: UsernameRequest{}, resp: store.Conversation{}, h: a.addChannelMember},
		{pattern: "POST /api/v1/workspaces/{id}/invites", summary: "Create an invite link (owners)", auth: authUser, body: CreateInviteRequest{}, resp: store.Invite{}, status: 201, h: a.createInvite},
		{pattern: "DELETE /api/v1/workspaces/{id}/invites/{code}", summary: "Revoke an invite", auth: authUser, status: 204, h: a.revokeInvite},
		{pattern: "GET /api/v1/invites/{code}", summary: "Preview an invite", auth: authUser, resp: store.Invite{}, h: a.getInvite},
		{pattern: "POST /api/v1/invites/{code}/accept", summary: "Join a workspace with an invite", auth: authUser, resp: store.Workspace{}, h: a.acceptInvite},

		// bots
		{pattern: "GET /api/v1/workspaces/{id}/bots", summary: "Bots in a workspace", auth: authUser, resp: botList{}, h: a.listBots},
		{pattern: "POST /api/v1/workspaces/{id}/bots", summary: "Create a bot (owners). Returns its API token and webhook secret, once", auth: authUser,
			body: CreateBotRequest{}, resp: botCredentials{}, status: 201, h: a.createBot},
		{pattern: "PATCH /api/v1/bots/{id}", summary: "Change a bot's name, webhook or commands (owners)", auth: authUser, body: UpdateBotRequest{}, resp: store.Bot{}, h: a.updateBot},
		{pattern: "POST /api/v1/bots/{id}/credentials", summary: "Revoke a bot's tokens; issue a new token and webhook secret (owners)", auth: authUser, resp: botCredentials{}, h: a.resetBotCredentials},
		{pattern: "DELETE /api/v1/bots/{id}", summary: "Remove a bot (owners). Its messages stay", auth: authUser, status: 204, h: a.deleteBot},
		{pattern: "GET /api/v1/conversations/{id}/commands", summary: "Slash commands of the bots in a conversation", auth: authUser, resp: commandList{}, h: a.listCommands},
		{pattern: "POST /api/v1/conversations/{id}/commands", summary: "Run a slash command; the bot's reply, if any, is posted and returned", auth: authUser,
			body: RunCommandRequest{}, resp: commandResult{}, h: a.runCommand},

		// AI agents
		{pattern: "GET /api/v1/workspaces/{id}/agents", summary: "AI agents in a workspace, and whether this server can run them", auth: authUser, resp: agentList{}, h: a.listAgents},
		{pattern: "POST /api/v1/workspaces/{id}/agents", summary: "Create an AI agent (owners). Add it to a channel or DM it, then mention it to give it a task", auth: authUser,
			body: AgentRequest{}, resp: store.Agent{}, status: 201, h: a.createAgent},
		{pattern: "PUT /api/v1/agents/{id}", summary: "Change an agent (owners). Leave api_key out to keep the current one; the username can't change", auth: authUser,
			body: AgentRequest{}, resp: store.Agent{}, h: a.updateAgent},
		{pattern: "DELETE /api/v1/agents/{id}", summary: "Remove an agent (owners). Its messages stay", auth: authUser, status: 204, h: a.deleteBot},

		{pattern: "GET /api/v1/workspaces/{id}/openknow", summary: "Where a workspace saves what its AI agents did, and who can read it there (owners)", auth: authUser, resp: openKnowSettings{}, h: a.getOpenKnow},
		{pattern: "PUT /api/v1/workspaces/{id}/openknow", summary: "Connect OpenKnow, or change who can read the agents' sessions, saved ones too (owners)", auth: authUser,
			body: OpenKnowRequest{}, resp: openKnowSettings{}, h: a.setOpenKnow},
		{pattern: "DELETE /api/v1/workspaces/{id}/openknow", summary: "Disconnect OpenKnow (owners). Saved sessions stay there, with their readers", auth: authUser, status: 204, h: a.deleteOpenKnow},

		{pattern: "GET /api/v1/agent-tasks/{id}/steps", summary: "What an AI agent did in a task (owners and members). The id is in its message's work", auth: authUser, resp: agentSteps{}, h: a.agentTaskSteps},
		{pattern: "POST /api/v1/agent-tasks/{id}/stop", summary: "Stop an AI agent's task (owners and members)", auth: authUser, status: 204, h: a.stopAgentTask},

		// projects and tasks
		{pattern: "GET /api/v1/projects", summary: "The projects you can use, in all your workspaces", auth: authUser, resp: projectList{}, h: a.listProjects},
		{pattern: "POST /api/v1/workspaces/{id}/projects", summary: "Create a project (owners and members)", auth: authUser, body: CreateProjectRequest{}, resp: store.Project{}, status: 201, h: a.createProject},
		{pattern: "PATCH /api/v1/projects/{id}", summary: "Change a project's name or bots, or archive it (owners and members)", auth: authUser, body: UpdateProjectRequest{}, resp: store.Project{}, h: a.updateProject},
		{pattern: "GET /api/v1/projects/{id}/tasks", summary: "A project's tasks: open ones by priority, then the latest closed ones", auth: authUser, resp: taskList{}, h: a.listTasks},
		{pattern: "POST /api/v1/projects/{id}/tasks", summary: "Create a task. Assigning it to an AI agent starts the agent", auth: authUser, body: CreateTaskRequest{}, resp: store.Task{}, status: 201, h: a.createTask},
		{pattern: "GET /api/v1/projects/{id}/tasks/{number}", summary: "A task with its history and discussion. Comment by sending messages to the discussion", auth: authUser, resp: taskDetail{}, h: a.getTask},
		{pattern: "PATCH /api/v1/projects/{id}/tasks/{number}", summary: "Change a task", auth: authUser, body: store.TaskInput{}, resp: store.Task{}, h: a.updateTask},
		{pattern: "POST /api/v1/mcp", summary: "Your projects and tasks as an MCP server (Streamable HTTP), for AI tools. Use an API token", auth: authMCP, body: map[string]any{}, resp: map[string]any{}, h: a.mcp},

		// for agent runners
		{pattern: "POST /api/v1/runner/claim", summary: "Wait for a task (up to 25 s); 204 if there is none", auth: authRunner, body: ClaimRequest{}, resp: runnerTask{}, h: a.claimTask},
		{pattern: "POST /api/v1/runner/tasks/{id}/sync", summary: "Report progress and get new messages; at least every 30 s, or the task is failed", auth: authRunner,
			body: SyncRequest{}, resp: syncResponse{}, h: a.syncTask},
		{pattern: "POST /api/v1/runner/tasks/{id}/answer", summary: "Post an answer. Retrying with the same turn is safe", auth: authRunner, body: AnswerRequest{}, status: 204, h: a.answerTask},
		{pattern: "POST /api/v1/runner/tasks/{id}/finish", summary: "End a task. finished is false if there are new messages to answer first", auth: authRunner,
			body: FinishRequest{}, resp: finishResponse{}, h: a.finishTask},

		{pattern: "GET /api/v1/openapi.json", summary: "This API description (OpenAPI 3.1)", h: a.openapi},
	}
}

func (a *API) Routes(mux *http.ServeMux) {
	for _, rt := range a.routes() {
		h := rt.h
		switch rt.auth {
		case authUser:
			h = a.authed(h)
		case authSession:
			h = a.authed(a.sessionOnly(h))
		case authRunner:
			h = a.runnerOnly(h)
		case authMCP:
			h = a.agentOr(h, a.authed(h))
		}
		mux.HandleFunc(rt.pattern, h)
	}
	mux.HandleFunc("/api/", func(w http.ResponseWriter, r *http.Request) {
		writeError(w, http.StatusNotFound, "not_found", "no such endpoint")
	})
}
