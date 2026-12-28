package api

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"net/http"
	"regexp"
	"strconv"
	"strings"

	"meown/server/internal/store"
)

// Projects are boards of tasks. A task's discussion is a conversation, so this file only deals with
// the tasks themselves; comments are messages.

// CreateProjectRequest: key starts the tasks' refs, like WEM for WEM-12, and can't change later.
type CreateProjectRequest struct {
	Key  string `json:"key"`
	Name string `json:"name"`
	// BotIDs are the bots and AI agents that can use the project.
	BotIDs []int64 `json:"bot_ids"`
}

// UpdateProjectRequest changes the fields it has.
type UpdateProjectRequest struct {
	Name     *string  `json:"name,omitempty"`
	BotIDs   *[]int64 `json:"bot_ids,omitempty"`
	Archived *bool    `json:"archived,omitempty"`
}

// CreateTaskRequest needs a title. message_id is the message the task comes from, if any.
type CreateTaskRequest struct {
	store.TaskInput
	MessageID int64 `json:"message_id,omitempty"`
}

type (
	projectList struct {
		Projects []store.Project `json:"projects"`
	}
	taskList struct {
		Tasks []store.Task `json:"tasks"`
	}
	taskDetail struct {
		Task         store.Task         `json:"task"`
		History      []store.TaskEvent  `json:"history"`
		Conversation store.Conversation `json:"conversation"`
	}
)

// failed writes the response for an error from the store.
func (a *API) failed(w http.ResponseWriter, r *http.Request, err error, what string) {
	var input store.InputError
	switch {
	case errors.As(err, &input):
		writeError(w, http.StatusBadRequest, "invalid_"+what, input.Error())
	case errors.Is(err, store.ErrNotFound):
		writeError(w, http.StatusNotFound, what+"_not_found", "no such "+what)
	default:
		a.internal(w, r, err)
	}
}

func (a *API) publishProject(ctx context.Context, wsID int64, typ string, data any) {
	ids, err := a.store.ProjectPeople(ctx, wsID)
	if err != nil {
		a.log.Error("load project people", "err", err)
		return
	}
	a.publish(ids, typ, data)
}

func (a *API) listProjects(w http.ResponseWriter, r *http.Request) {
	list, err := a.store.Projects(r.Context(), currentUser(r).ID)
	if err != nil {
		a.internal(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, projectList{list})
}

func (a *API) createProject(w http.ResponseWriter, r *http.Request) {
	id, ok := pathID(w, r)
	if !ok {
		return
	}
	if _, ok := a.requireRole(w, r, id, store.RoleOwner, store.RoleMember); !ok {
		return
	}
	var req CreateProjectRequest
	if !readJSON(w, r, &req) {
		return
	}
	p, err := a.store.CreateProject(r.Context(), currentUser(r).ID, id, req.Key, req.Name, req.BotIDs)
	if err != nil {
		a.failed(w, r, err, "project")
		return
	}
	a.publishProject(r.Context(), id, "project.updated", p)
	writeJSON(w, http.StatusCreated, p)
}

// project loads the project in the path, writing a 404 if the caller can't use it.
func (a *API) project(w http.ResponseWriter, r *http.Request) (store.Project, bool) {
	id, ok := pathID(w, r)
	if !ok {
		return store.Project{}, false
	}
	p, err := a.store.Project(r.Context(), currentUser(r).ID, id)
	if err != nil {
		a.failed(w, r, err, "project")
	}
	return p, err == nil
}

func (a *API) updateProject(w http.ResponseWriter, r *http.Request) {
	p, ok := a.project(w, r)
	if !ok {
		return
	}
	if _, ok := a.requireRole(w, r, p.WorkspaceID, store.RoleOwner, store.RoleMember); !ok {
		return
	}
	var req UpdateProjectRequest
	if !readJSON(w, r, &req) {
		return
	}
	p, err := a.store.UpdateProject(r.Context(), currentUser(r).ID, p.ID, req.Name, req.BotIDs, req.Archived)
	if err != nil {
		a.failed(w, r, err, "project")
		return
	}
	a.publishProject(r.Context(), p.WorkspaceID, "project.updated", p)
	writeJSON(w, http.StatusOK, p)
}

func (a *API) listTasks(w http.ResponseWriter, r *http.Request) {
	p, ok := a.project(w, r)
	if !ok {
		return
	}
	list, err := a.store.Tasks(r.Context(), []int64{p.ID}, store.TaskFilter{})
	if err != nil {
		a.internal(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, taskList{list})
}

func (a *API) createTask(w http.ResponseWriter, r *http.Request) {
	p, ok := a.project(w, r)
	if !ok {
		return
	}
	var req CreateTaskRequest
	if !readJSONLimit(w, r, &req, 256<<10) {
		return
	}
	if req.MessageID != 0 {
		mi, err := a.store.MessageInfo(r.Context(), req.MessageID)
		ok := err == nil && !mi.Deleted
		if ok {
			ok, err = a.store.IsMember(r.Context(), mi.ConversationID, currentUser(r).ID)
		}
		if err != nil && !errors.Is(err, store.ErrNotFound) {
			a.internal(w, r, err)
			return
		}
		if !ok {
			writeError(w, http.StatusNotFound, "message_not_found", "no such message")
			return
		}
	}
	t, err := a.newTask(r.Context(), currentUser(r), p, req.TaskInput, req.MessageID)
	if err != nil {
		a.failed(w, r, err, "task")
		return
	}
	writeJSON(w, http.StatusCreated, t)
}

func (a *API) newTask(ctx context.Context, by store.User, p store.Project, in store.TaskInput, source int64) (store.Task, error) {
	t, err := a.store.CreateTask(ctx, by.ID, p.ID, in, source)
	if err != nil {
		return t, err
	}
	a.publishProject(ctx, p.WorkspaceID, "task.updated", t)
	a.assigned(ctx, by, t, nil)
	return t, nil
}

func (a *API) changeTask(ctx context.Context, by store.User, p store.Project, number int64, in store.TaskInput) (store.Task, error) {
	t, old, err := a.store.UpdateTask(ctx, by.ID, p.ID, number, in)
	if err != nil {
		return t, err
	}
	if t.UpdatedAt != old.UpdatedAt {
		a.publishProject(ctx, p.WorkspaceID, "task.updated", t)
	}
	a.assigned(ctx, by, t, old.Assignee)
	return t, nil
}

// assigned tells someone they were given a task, with a message in its discussion. The message
// mentions them, so an AI agent starts working on it.
func (a *API) assigned(ctx context.Context, by store.User, t store.Task, before *store.User) {
	who := t.Assignee
	if who == nil || who.ID == by.ID || before != nil && before.ID == who.ID {
		return
	}
	if err := a.comment(ctx, by, t.ConversationID, "Assigned to @"+who.Username); err != nil {
		a.log.Error("announce assignment", "task", t.Ref, "err", err)
	}
}

// comment posts a message in a task's discussion.
func (a *API) comment(ctx context.Context, by store.User, convID int64, text string) error {
	if err := a.store.FollowTask(ctx, convID, by.ID, mentionedNames(text)); err != nil {
		return err
	}
	m, _, err := a.store.CreateMessage(ctx, convID, by.ID, text, nil, nil, nil)
	if err != nil {
		return err
	}
	a.publishMessage(ctx, "message.created", m)
	a.hooks.message(m, by.Bot)
	a.agents.message(m, by.Bot)
	a.previews.message(m)
	return nil
}

var mentionRE = regexp.MustCompile(`(?:^|[^a-z0-9_])@([a-z0-9_]{2,32})`)

func mentionedNames(text string) []string {
	var names []string
	for _, m := range mentionRE.FindAllStringSubmatch(strings.ToLower(text), 50) {
		names = append(names, m[1])
	}
	return names
}

func taskNumber(w http.ResponseWriter, r *http.Request) (int64, bool) {
	n, err := strconv.ParseInt(r.PathValue("number"), 10, 64)
	if err != nil || n <= 0 {
		writeError(w, http.StatusBadRequest, "bad_request", "invalid task number")
		return 0, false
	}
	return n, true
}

func (a *API) getTask(w http.ResponseWriter, r *http.Request) {
	p, ok := a.project(w, r)
	if !ok {
		return
	}
	n, ok := taskNumber(w, r)
	if !ok {
		return
	}
	var d taskDetail
	var err error
	if d.Task, err = a.store.Task(r.Context(), p.ID, n); err != nil {
		a.failed(w, r, err, "task")
		return
	}
	if d.History, err = a.store.TaskEvents(r.Context(), d.Task.ID); err != nil {
		a.internal(w, r, err)
		return
	}
	if d.Conversation, err = a.store.Conversation(r.Context(), d.Task.ConversationID); err != nil {
		a.internal(w, r, err)
		return
	}
	a.signConversation(&d.Conversation)
	writeJSON(w, http.StatusOK, d)
}

func (a *API) updateTask(w http.ResponseWriter, r *http.Request) {
	p, ok := a.project(w, r)
	if !ok {
		return
	}
	n, ok := taskNumber(w, r)
	if !ok {
		return
	}
	var req store.TaskInput
	if !readJSONLimit(w, r, &req, 256<<10) {
		return
	}
	t, err := a.changeTask(r.Context(), currentUser(r), p, n, req)
	if err != nil {
		a.failed(w, r, err, "task")
		return
	}
	writeJSON(w, http.StatusOK, t)
}

// ---- AI agents ----

const agentTokenPrefix = "mwt_"

// agentToken lets an agent use its projects while it works on an agent task. It isn't stored: it's
// checked by its signature, and only works while the task runs.
func (a *API) agentToken(id int64) string {
	m := hmac.New(sha256.New, a.secret)
	fmt.Fprintf(m, "meown agent task v1 %d", id)
	return fmt.Sprintf("%s%d_%s", agentTokenPrefix, id, hex.EncodeToString(m.Sum(nil)))
}

// agentOr serves requests that have an agent's token, and leaves the others to next.
func (a *API) agentOr(h, next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		token := bearerToken(r)
		rest, ok := strings.CutPrefix(token, agentTokenPrefix)
		if !ok {
			next(w, r)
			return
		}
		num, _, _ := strings.Cut(rest, "_")
		id, _ := strconv.ParseInt(num, 10, 64)
		if !hmac.Equal([]byte(token), []byte(a.agentToken(id))) {
			writeError(w, http.StatusUnauthorized, "unauthorized", "invalid token")
			return
		}
		u, err := a.store.WorkingAgent(r.Context(), id)
		if errors.Is(err, store.ErrNotFound) {
			writeError(w, http.StatusUnauthorized, "unauthorized", "this task has ended")
			return
		}
		if err != nil {
			a.internal(w, r, err)
			return
		}
		h(w, r.WithContext(context.WithValue(r.Context(), ctxKey{}, caller{user: u, scopes: []string{"write"}})))
	}
}

// projectWork prepares an agent that is about to start: its token for the projects it can use and,
// in a task's discussion, what the task is. A task it was given moves to doing.
func (a *API) projectWork(ctx context.Context, at store.AgentTask, bot store.User) (token, about string, err error) {
	projects, err := a.store.Projects(ctx, bot.ID)
	if err != nil || len(projects) == 0 {
		return "", "", err
	}
	token = a.agentToken(at.ID)
	t, err := a.store.TaskOf(ctx, at.ConversationID)
	if errors.Is(err, store.ErrNotFound) {
		return token, "", nil
	}
	if err != nil {
		return "", "", err
	}
	for _, p := range projects {
		if p.ID == t.ProjectID && t.Status == "todo" && t.Assignee != nil && t.Assignee.ID == bot.ID {
			doing := "doing"
			if t, err = a.changeTask(ctx, bot, p, t.Number, store.TaskInput{Status: &doing}); err != nil {
				return "", "", err
			}
		}
	}
	about = fmt.Sprintf("(This is the discussion of task %s, \"%s\". Status: %s, priority: %s.", t.Ref, t.Title, t.Status, t.Priority)
	if t.Assignee != nil {
		about += " Assigned to @" + t.Assignee.Username + "."
	}
	if t.Body != "" {
		about += " Its description:\n" + t.Body + "\n"
	}
	return token, about + ")\n", nil
}
