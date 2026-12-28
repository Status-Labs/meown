package api

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"slices"
	"strings"
	"unicode/utf8"

	"meown/server/internal/store"
)

// Projects and tasks as an MCP server over Streamable HTTP: one JSON-RPC request per POST, answered
// with plain JSON. https://modelcontextprotocol.io/specification/2025-06-18/basic/transports

var mcpVersions = []string{"2025-11-25", "2025-06-18", "2025-03-26"}

const mcpInstructions = "The team's projects and tasks in Meown. Set a task's status to doing when you start on it, " +
	"blocked when you're stuck and done when it's finished, and comment with what others need to know."

type object = map[string]any

func str(desc string) object {
	o := object{"type": "string"}
	if desc != "" {
		o["description"] = desc
	}
	return o
}

func oneOf(values ...string) object { return object{"type": "string", "enum": values} }

func inputs(props object, required ...string) object {
	if required == nil {
		required = []string{}
	}
	return object{"type": "object", "properties": props, "required": required}
}

// toolArgs are the arguments of every tool; each uses some.
type toolArgs struct {
	Ref     string `json:"ref"`
	Project string `json:"project"`
	Query   string `json:"query"`
	Comment string `json:"comment"`
	store.TaskInput
}

type mcpTool struct {
	name, desc string
	input      object
	run        func(a *API, ctx context.Context, u store.User, projects []store.Project, args toolArgs) (any, error)
}

// taskBrief is a task as tools show it: people by username, so agents can mention them.
type taskBrief struct {
	Ref       string   `json:"ref"`
	Title     string   `json:"title"`
	Status    string   `json:"status"`
	Priority  string   `json:"priority"`
	Assignee  string   `json:"assignee,omitempty"`
	CreatedBy string   `json:"created_by"`
	Updated   string   `json:"updated"`
	Body      string   `json:"body,omitempty"`
	Comments  []string `json:"comments,omitempty"`
}

func brief(t store.Task) taskBrief {
	b := taskBrief{Ref: t.Ref, Title: t.Title, Status: t.Status, Priority: t.Priority, CreatedBy: t.CreatedBy.Username, Updated: t.UpdatedAt.Format("2006-01-02 15:04 UTC")}
	if t.Assignee != nil {
		b.Assignee = t.Assignee.Username
	}
	return b
}

var refField = str("The task, like WEM-12")

func taskFields(more object) object {
	f := object{"title": str("What done looks like, in a few words"), "body": str("The description: what and why"), "priority": oneOf(store.Priorities...),
		"assignee": str("A username. Empty for nobody. Giving a task to someone tells them"), "status": oneOf(store.Statuses...)}
	for k, v := range more {
		f[k] = v
	}
	return f
}

var mcpTools = []mcpTool{
	{"list_projects", "List the projects you can use. A project's key starts its tasks' refs, like WEM-12.", inputs(object{}),
		func(_ *API, _ context.Context, _ store.User, projects []store.Project, _ toolArgs) (any, error) {
			list := []object{}
			for _, p := range projects {
				list = append(list, object{"key": p.Key, "name": p.Name})
			}
			return object{"projects": list}, nil
		}},
	{"list_tasks", "List tasks, open ones first by priority.", inputs(object{"project": str("A project's key. Leave out for all"),
		"status": oneOf(append(slices.Clone(store.Statuses), "open")...), "assignee": str("A username"), "query": str("Text in the title or description")}),
		func(a *API, ctx context.Context, _ store.User, projects []store.Project, args toolArgs) (any, error) {
			if args.Project != "" {
				p, err := projectByKey(projects, args.Project)
				if err != nil {
					return nil, err
				}
				projects = []store.Project{p}
			}
			var ids []int64
			for _, p := range projects {
				ids = append(ids, p.ID)
			}
			f := store.TaskFilter{Query: args.Query, Limit: 50}
			if args.Status != nil {
				f.Status = *args.Status
			}
			if args.Assignee != nil {
				f.Assignee = *args.Assignee
			}
			tasks, err := a.store.Tasks(ctx, ids, f)
			list := []taskBrief{}
			for _, t := range tasks {
				list = append(list, brief(t))
			}
			return object{"tasks": list}, err
		}},
	{"get_task", "Get a task with its description and latest comments.", inputs(object{"ref": refField}, "ref"),
		func(a *API, ctx context.Context, _ store.User, projects []store.Project, args toolArgs) (any, error) {
			p, n, err := byRef(projects, args.Ref)
			if err != nil {
				return nil, err
			}
			t, err := a.store.Task(ctx, p.ID, n)
			if err != nil {
				return nil, err
			}
			b := brief(t)
			b.Body = t.Body
			comments, err := a.agentContext(ctx, store.AgentTask{ConversationID: t.ConversationID}, 0)
			if comments != "" {
				b.Comments = strings.Split(comments, "\n@")
				for i := range b.Comments[1:] {
					b.Comments[i+1] = "@" + b.Comments[i+1]
				}
			}
			return b, err
		}},
	{"create_task", "Create a task. Keep it to one outcome.", inputs(taskFields(object{"project": str("The project's key, like WEM")}), "project", "title"),
		func(a *API, ctx context.Context, u store.User, projects []store.Project, args toolArgs) (any, error) {
			p, err := projectByKey(projects, args.Project)
			if err != nil {
				return nil, err
			}
			t, err := a.newTask(ctx, u, p, args.TaskInput, 0)
			return brief(t), err
		}},
	{"update_task", "Change a task: give only the fields to change. Add a comment to say why, if it isn't obvious.",
		inputs(taskFields(object{"ref": refField, "comment": str("")}), "ref"),
		func(a *API, ctx context.Context, u store.User, projects []store.Project, args toolArgs) (any, error) {
			p, n, err := byRef(projects, args.Ref)
			if err != nil {
				return nil, err
			}
			if err := checkComment(args.Comment, true); err != nil {
				return nil, err
			}
			t, err := a.changeTask(ctx, u, p, n, args.TaskInput)
			if err == nil && args.Comment != "" {
				err = a.comment(ctx, u, t.ConversationID, args.Comment)
			}
			return brief(t), err
		}},
	{"add_comment", "Comment on a task. Mention people as @username to tell them.", inputs(object{"ref": refField, "comment": str("")}, "ref", "comment"),
		func(a *API, ctx context.Context, u store.User, projects []store.Project, args toolArgs) (any, error) {
			p, n, err := byRef(projects, args.Ref)
			if err != nil {
				return nil, err
			}
			if err := checkComment(args.Comment, false); err != nil {
				return nil, err
			}
			t, err := a.store.Task(ctx, p.ID, n)
			if err != nil {
				return nil, err
			}
			return object{"ok": true}, a.comment(ctx, u, t.ConversationID, args.Comment)
		}},
}

func checkComment(s string, optional bool) error {
	n := utf8.RuneCountInString(strings.TrimSpace(s))
	if n == 0 && !(optional && s == "") || n > 4000 {
		return store.InputError("a comment must be 1-4000 characters")
	}
	return nil
}

func projectByKey(projects []store.Project, key string) (store.Project, error) {
	var found []store.Project
	var keys []string
	for _, p := range projects {
		keys = append(keys, p.Key)
		if strings.EqualFold(p.Key, strings.TrimSpace(key)) {
			found = append(found, p)
		}
	}
	switch {
	case len(found) == 1:
		return found[0], nil
	case len(found) > 1:
		return store.Project{}, store.InputError("more than one of your workspaces has a project " + key)
	case len(keys) == 0:
		return store.Project{}, store.InputError("you aren't in any project yet")
	}
	return store.Project{}, store.InputError("no project " + key + "; there are: " + strings.Join(keys, ", "))
}

func byRef(projects []store.Project, ref string) (store.Project, int64, error) {
	key, n, ok := store.ParseRef(ref)
	if !ok {
		return store.Project{}, 0, store.InputError("ref must be a task like WEM-12")
	}
	p, err := projectByKey(projects, key)
	return p, n, err
}

func (a *API) mcp(w http.ResponseWriter, r *http.Request) {
	body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, 256<<10))
	var req struct {
		ID     json.RawMessage `json:"id"`
		Method string          `json:"method"`
		Params struct {
			ProtocolVersion string          `json:"protocolVersion"`
			Name            string          `json:"name"`
			Arguments       json.RawMessage `json:"arguments"`
		} `json:"params"`
	}
	fail := func(code int, msg string) {
		id := req.ID
		if id == nil {
			id = json.RawMessage("null")
		}
		writeJSON(w, http.StatusOK, object{"jsonrpc": "2.0", "id": id, "error": object{"code": code, "message": msg}})
	}
	if err != nil || json.Unmarshal(body, &req) != nil {
		fail(-32700, "send one JSON-RPC request")
		return
	}
	if req.ID == nil { // a notification
		w.WriteHeader(http.StatusAccepted)
		return
	}
	reply := func(result any) {
		writeJSON(w, http.StatusOK, object{"jsonrpc": "2.0", "id": req.ID, "result": result})
	}
	switch req.Method {
	case "initialize":
		v := req.Params.ProtocolVersion
		if !slices.Contains(mcpVersions, v) {
			v = mcpVersions[0]
		}
		reply(object{"protocolVersion": v, "capabilities": object{"tools": object{}}, "serverInfo": object{"name": "meown", "version": "1"}, "instructions": mcpInstructions})
	case "ping":
		reply(object{})
	case "tools/list":
		list := []object{}
		for _, t := range mcpTools {
			list = append(list, object{"name": t.name, "description": t.desc, "inputSchema": t.input})
		}
		reply(object{"tools": list})
	case "tools/call":
		i := slices.IndexFunc(mcpTools, func(t mcpTool) bool { return t.name == req.Params.Name })
		if i < 0 {
			fail(-32602, "no tool "+req.Params.Name)
			return
		}
		text, isError, err := a.callTool(r.Context(), mcpTools[i], currentUser(r), req.Params.Arguments)
		if err != nil {
			a.internal(w, r, err)
			return
		}
		reply(object{"content": []object{{"type": "text", "text": text}}, "isError": isError})
	default:
		fail(-32601, "no method "+req.Method)
	}
}

func (a *API) callTool(ctx context.Context, t mcpTool, u store.User, raw json.RawMessage) (text string, isError bool, err error) {
	var args toolArgs
	if len(raw) > 0 {
		if err := json.Unmarshal(raw, &args); err != nil {
			return "wrong arguments: " + err.Error(), true, nil
		}
	}
	all, err := a.store.Projects(ctx, u.ID)
	if err != nil {
		return "", false, err
	}
	projects := slices.DeleteFunc(all, func(p store.Project) bool { return p.Archived })
	result, err := t.run(a, ctx, u, projects, args)
	var input store.InputError
	if errors.As(err, &input) {
		return input.Error(), true, nil
	}
	if errors.Is(err, store.ErrNotFound) {
		return "no such task", true, nil
	}
	if err != nil {
		return "", false, err
	}
	var b strings.Builder
	enc := json.NewEncoder(&b)
	enc.SetEscapeHTML(false)
	enc.SetIndent("", " ")
	err = enc.Encode(result)
	return strings.TrimSpace(b.String()), false, err
}
