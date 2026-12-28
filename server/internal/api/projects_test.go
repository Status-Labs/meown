package api_test

import (
	"encoding/json"
	"strings"
	"testing"
	"time"

	"meown/server/internal/api"
	"meown/server/internal/apitest"
	"meown/server/internal/store"
)

type detail struct {
	Task         store.Task
	History      []store.TaskEvent
	Conversation store.Conversation
}

// tool calls an MCP tool and returns its text.
func tool(c *client, name string, args map[string]any) (text string, isError bool, status int) {
	c.t.Helper()
	var res struct {
		Result struct {
			Content []struct{ Text string }
			IsError bool
		}
	}
	status = c.do("POST", "/mcp", map[string]any{"jsonrpc": "2.0", "id": 1, "method": "tools/call", "params": map[string]any{"name": name, "arguments": args}}, &res)
	if len(res.Result.Content) > 0 {
		text = res.Result.Content[0].Text
	}
	return text, res.Result.IsError, status
}

func TestProjects(t *testing.T) {
	srv, _ := apitest.NewWith(t, api.Options{AuthPerMinute: 100000, AuthBurst: 100000, RunnerToken: runnerToken})
	owner, member, guest, outsider := signup(t, srv, "owner"), signup(t, srv, "member"), signup(t, srv, "guest"), signup(t, srv, "outsider")
	var ws store.Workspace
	owner.do("POST", "/workspaces", map[string]string{"name": "Acme"}, &ws)
	wsPath := "/workspaces/" + itoa(ws.ID)
	var convs struct{ Conversations []store.Conversation }
	owner.do("GET", "/conversations", nil, &convs)
	general := convs.Conversations[0]
	for c, body := range map[*client]map[string]any{member: {"role": "member"}, guest: {"role": "guest", "channel_ids": []int64{general.ID}}} {
		var inv store.Invite
		owner.do("POST", wsPath+"/invites", body, &inv)
		if s := c.do("POST", "/invites/"+inv.Code+"/accept", nil, nil); s != 200 {
			t.Fatalf("join: %d", s)
		}
	}
	bot := map[string]any{"username": "helper", "agent": "claude", "provider": "anthropic", "model": "m", "api_key": "sk-ant-0123456789abcdef"}
	var helper, other store.Agent
	owner.do("POST", wsPath+"/agents", bot, &helper)
	bot["username"] = "other"
	owner.do("POST", wsPath+"/agents", bot, &other)

	var p store.Project
	for _, bad := range []map[string]any{{"key": "W", "name": "x"}, {"key": "WEM", "name": " "}, {"key": "1AB", "name": "x"}} {
		if s := owner.do("POST", wsPath+"/projects", bad, nil); s != 400 {
			t.Errorf("%v: %d", bad, s)
		}
	}
	if s := member.do("POST", wsPath+"/projects", map[string]any{"key": "wem", "name": "WeMail", "bot_ids": []int64{helper.ID}}, &p); s != 201 || p.Key != "WEM" || len(p.Bots) != 1 {
		t.Fatalf("create: %d %+v", s, p)
	}
	if s := owner.do("POST", wsPath+"/projects", map[string]any{"key": "WEM", "name": "again"}, nil); s != 400 {
		t.Errorf("the same key twice: %d", s)
	}
	tasks := "/projects/" + itoa(p.ID) + "/tasks"

	// A task made from a message, given to a person: they follow it and see one unread message.
	var m store.Message
	owner.do("POST", "/conversations/"+itoa(general.ID)+"/messages", map[string]any{"body": "the login page is broken"}, &m)
	var one store.Task
	if s := owner.do("POST", tasks, map[string]any{"title": " Fix the login page ", "assignee": "member", "message_id": m.ID}, &one); s != 201 ||
		one.Ref != "WEM-1" || one.Title != "Fix the login page" || one.Status != "todo" || one.Priority != "normal" || one.Assignee.Username != "member" || one.Source.MessageID != m.ID {
		t.Fatalf("task: %d %+v", s, one)
	}
	list := func(c *client, path string) (tasks []store.Conversation) {
		var l struct{ Conversations []store.Conversation }
		c.do("GET", path, nil, &l)
		for _, c := range l.Conversations {
			if c.Kind == "task" {
				tasks = append(tasks, c)
			}
		}
		return tasks
	}
	if l := list(member, "/conversations?tasks=1"); len(l) != 1 || *l[0].Name != "WEM-1" || *l[0].UnreadCount != 1 || l[0].LastMessage.Body != "Assigned to @member" {
		t.Errorf("member's tasks: %+v", l)
	}
	if l := list(member, "/conversations"); len(l) != 0 {
		t.Errorf("older clients would show tasks as DMs: %+v", l)
	}

	// Guests, outsiders and bots that weren't added can't see any of it.
	discussion := "/conversations/" + itoa(one.ConversationID) + "/messages"
	for name, c := range map[string]*client{"guest": guest, "outsider": outsider} {
		for _, path := range []string{"/projects/" + itoa(p.ID) + "/tasks", tasks + "/1", discussion} {
			if s := c.do("GET", path, nil, nil); s != 404 {
				t.Errorf("%s got %s: %d", name, path, s)
			}
		}
		if s := c.do("POST", discussion, map[string]any{"body": "hi"}, nil); s != 404 {
			t.Errorf("%s commented: %d", name, s)
		}
		if s := c.do("PATCH", tasks+"/1", map[string]any{"status": "done"}, nil); s != 404 {
			t.Errorf("%s changed it: %d", name, s)
		}
	}
	for _, who := range []string{"guest", "outsider", "other", "nobody"} {
		if s := owner.do("PATCH", tasks+"/1", map[string]any{"assignee": who}, nil); s != 400 {
			t.Errorf("assigned to %s: %d", who, s)
		}
	}

	// History, and closing.
	member.do("PATCH", tasks+"/1", map[string]any{"status": "doing", "body": "secret plan"}, nil)
	var done store.Task
	member.do("PATCH", tasks+"/1", map[string]any{"status": "done"}, &done)
	var d detail
	owner.do("GET", tasks+"/1", nil, &d)
	if done.ClosedAt == nil || len(d.History) != 2 || d.History[0].Actor.Username != "member" || *d.History[0].Change["status"][1] != "doing" ||
		d.History[0].Change["body"][1] != nil || d.Conversation.ID != one.ConversationID || d.Task.Body != "secret plan" {
		t.Errorf("detail: %+v", d)
	}

	// Giving a task to an agent starts it, with the task as context and a token for its projects.
	var two store.Task
	member.do("POST", tasks, map[string]any{"title": "Write a haiku", "body": "About cats.", "assignee": "helper"}, &two)
	runner := &client{t: t, base: srv.URL, token: runnerToken}
	var c struct {
		ID         int64
		Context    string
		TasksToken string `json:"tasks_token"`
		Inputs     []store.AgentInput
	}
	if s := runner.do("POST", "/runner/claim", map[string]string{"runner": "r1"}, &c); s != 200 || c.TasksToken == "" || len(c.Inputs) != 1 ||
		c.Inputs[0].Text != "Assigned to @helper" || !strings.Contains(c.Context, "WEM-2") || !strings.Contains(c.Context, "About cats.") {
		t.Fatalf("claim: %d %+v", s, c)
	}
	owner.do("GET", tasks+"/2", nil, &d)
	if d.Task.Status != "doing" {
		t.Errorf("a started task is %s", d.Task.Status)
	}
	agent := &client{t: t, base: srv.URL, token: c.TasksToken}
	if s := agent.do("GET", "/conversations", nil, nil); s != 401 {
		t.Errorf("the agent's token works outside its tools: %d", s)
	}
	for _, bad := range []string{c.TasksToken + "0", "mwt_1_", "mwt_999_" + strings.SplitN(c.TasksToken, "_", 3)[2]} {
		if s := (&client{t: t, base: srv.URL, token: bad}).do("POST", "/mcp", map[string]any{"jsonrpc": "2.0", "id": 1, "method": "ping"}, nil); s != 401 {
			t.Errorf("token %s: %d", bad, s)
		}
	}
	if text, isErr, _ := tool(agent, "update_task", map[string]any{"ref": "wem-2", "status": "done", "comment": "Five, seven, five."}); isErr || !strings.Contains(text, `"status": "done"`) {
		t.Errorf("update_task: %s", text)
	}
	if text, isErr, _ := tool(agent, "create_task", map[string]any{"project": "WEM", "title": "Read it", "assignee": "owner"}); isErr || !strings.Contains(text, "WEM-3") {
		t.Errorf("create_task: %s", text)
	}
	if text, _, _ := tool(agent, "get_task", map[string]any{"ref": "WEM-2"}); !strings.Contains(text, "Five, seven, five.") {
		t.Errorf("get_task: %s", text)
	}
	var tl struct {
		Tasks []struct{ Ref string }
	}
	text, _, _ := tool(agent, "list_tasks", map[string]any{"status": "open"})
	if json.Unmarshal([]byte(text), &tl); len(tl.Tasks) != 1 || tl.Tasks[0].Ref != "WEM-3" {
		t.Errorf("list_tasks: %s", text)
	}
	for _, args := range []map[string]any{{"ref": "WEM-99"}, {"ref": "NOPE-1"}, {"ref": "x"}} {
		if text, isErr, _ := tool(agent, "get_task", args); !isErr {
			t.Errorf("%v: %s", args, text)
		}
	}

	// In a task's discussion, a plain "stop" reaches the agent that's working there.
	member.do("POST", "/conversations/"+itoa(two.ConversationID)+"/messages", map[string]any{"body": "stop"}, nil)
	for i := 0; ; i++ {
		var res struct{ Stop bool }
		runner.do("POST", "/runner/tasks/"+itoa(c.ID)+"/sync", map[string]any{"runner": "r1"}, &res)
		if res.Stop {
			break
		}
		if i == 100 {
			t.Fatal("the agent wasn't stopped")
		}
		time.Sleep(20 * time.Millisecond)
	}

	// Taking the project away stops the agent's work there, and its token with it.
	owner.do("PATCH", "/projects/"+itoa(p.ID), map[string]any{"bot_ids": []int64{}}, &p)
	if text, isErr, _ := tool(agent, "list_tasks", nil); !isErr && strings.Contains(text, "WEM") {
		t.Errorf("still sees tasks: %s", text)
	}
	if s := runner.do("POST", "/runner/tasks/"+itoa(c.ID)+"/sync", map[string]any{"runner": "r1", "after": 0, "progress": ""}, nil); s != 410 {
		t.Errorf("sync after losing the project: %d", s)
	}
	d = detail{}
	owner.do("GET", tasks+"/2", nil, &d)
	if f := d.Conversation.FormerMembers; len(f) != 1 || f[0].Username != "helper" {
		t.Errorf("its comments lost their author: %+v", f)
	}

	// People can use the same tools with an API token.
	var tok struct{ Token string }
	member.do("POST", "/tokens", map[string]string{"name": "mcp"}, &tok)
	if text, isErr, _ := tool(&client{t: t, base: srv.URL, token: tok.Token}, "list_projects", nil); isErr || !strings.Contains(text, "WeMail") {
		t.Errorf("list_projects: %s", text)
	}

	// Someone who leaves has no open tasks left.
	owner.do("PATCH", tasks+"/3", map[string]any{"assignee": "member"}, nil)
	member.do("GET", "/me", nil, &m)
	owner.do("DELETE", wsPath+"/members/"+itoa(m.ID), nil, nil)
	owner.do("GET", tasks+"/3", nil, &d)
	if d.Task.Assignee != nil {
		t.Errorf("still assigned to %+v", d.Task.Assignee)
	}
	if s := member.do("GET", discussion, nil, nil); s != 404 {
		t.Errorf("a past member can still read tasks: %d", s)
	}
}
