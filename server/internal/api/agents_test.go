package api_test

import (
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"time"

	"meown/server/internal/api"
	"meown/server/internal/apitest"
	"meown/server/internal/store"
)

const runnerToken = "test-runner-token-0123456789abcdef"

func newAgentServer(t *testing.T) (*httptest.Server, *store.Store) {
	return apitest.NewWith(t, api.Options{AuthPerMinute: 100000, AuthBurst: 100000, RunnerToken: runnerToken})
}

type claimed struct {
	ID       int64
	Model    string
	Username string
	APIKey   string `json:"api_key"`
	Context  string
	Inputs   []store.AgentInput
}

func TestAgents(t *testing.T) {
	srv, _ := newAgentServer(t)
	owner, member, guest := signup(t, srv, "owner"), signup(t, srv, "member"), signup(t, srv, "guest")
	var ws store.Workspace
	owner.do("POST", "/workspaces", map[string]string{"name": "Acme"}, &ws)
	general := owner.conversations()["general"]
	join := func(c *client, body map[string]any) {
		var inv store.Invite
		owner.do("POST", "/workspaces/"+itoa(ws.ID)+"/invites", body, &inv)
		c.do("POST", "/invites/"+inv.Code+"/accept", nil, nil)
	}
	join(member, map[string]any{"role": "member"})
	join(guest, map[string]any{"role": "guest", "channel_ids": []int64{general.ID}})

	const key = "sk-or-secret-key-value-1234"
	req := map[string]any{"username": "Helper", "display_name": "Helper", "agent": "opencode", "provider": "openrouter",
		"model": "some/model", "instructions": "Be brief.", "api_key": key}
	with := func(k string, v any) map[string]any {
		m := map[string]any{}
		for a, b := range req {
			m[a] = b
		}
		m[k] = v
		return m
	}
	path := "/workspaces/" + itoa(ws.ID) + "/agents"
	for k, v := range map[string]any{"agent": "x", "provider": "x", "model": "a b", "api_key": "", "time_limit_minutes": 9999, "username": "no spaces"} {
		if s := owner.do("POST", path, with(k, v), nil); s != 400 {
			t.Errorf("bad %s: %d", k, s)
		}
	}
	if s := member.do("POST", path, req, nil); s != 403 && s != 404 {
		t.Fatalf("member created an agent: %d", s)
	}
	var ag store.Agent
	if s := owner.do("POST", path, req, &ag); s != 201 || ag.Username != "helper" || !ag.Bot || ag.KeyHint != "1234" || ag.TimeLimitMinutes != 60 {
		t.Fatalf("create: %d %+v", s, ag)
	}
	var list struct {
		Enabled bool
		Agents  []map[string]any
	}
	member.do("GET", path, nil, &list)
	if !list.Enabled || len(list.Agents) != 1 {
		t.Fatalf("list: %+v", list)
	}
	for k, v := range list.Agents[0] {
		if s, _ := v.(string); k == "api_key" || strings.Contains(s, "secret") {
			t.Fatalf("list shows the key: %s=%v", k, v)
		}
	}

	runner := &client{t: t, base: srv.URL, token: runnerToken}
	claim := func() claimed {
		t.Helper()
		var c claimed
		if s := runner.do("POST", "/runner/claim", map[string]string{"runner": "r1"}, &c); s != 200 {
			t.Fatalf("claim: %d", s)
		}
		return c
	}
	if s := owner.do("POST", "/runner/claim", map[string]string{"runner": "r1"}, nil); s != 401 {
		t.Fatalf("a user claimed a task: %d", s)
	}
	conv := "/conversations/" + itoa(general.ID)
	owner.do("POST", conv+"/members", map[string]string{"username": "helper"}, nil)
	send := func(c *client, body string) { c.do("POST", conv+"/messages", map[string]any{"body": body}, nil) }
	// said waits until the agent's messages match, in order; "…" endings match by prefix.
	said := func(want ...string) {
		t.Helper()
		var got []string
		for range 100 {
			var ms struct{ Messages []store.Message }
			owner.do("GET", conv+"/messages", nil, &ms)
			got = nil
			for _, m := range ms.Messages {
				if m.AuthorID == ag.ID {
					got = append(got, m.Body)
					if m.EditedAt != nil {
						t.Fatal("status updates look like edits")
					}
				}
			}
			ok := len(got) == len(want)
			for i := range want {
				ok = ok && strings.HasPrefix(got[i], want[i])
			}
			if ok {
				return
			}
			time.Sleep(20 * time.Millisecond)
		}
		t.Fatalf("agent said %q, want %q", got, want)
	}

	// Only a mention starts a task, and only from members.
	send(member, "background info")
	send(member, "nice @helpers and me@helper_x")
	send(guest, "@helper spend money")
	said("Only members")
	send(member, "@helper: count things")
	said("Only members", "Waiting to start")

	c := claim()
	if c.APIKey != key || c.Model != "some/model" || len(c.Inputs) != 1 || c.Inputs[0].Text != "@helper: count things" ||
		c.Inputs[0].From != "member" || !strings.Contains(c.Context, "@member: background info") || strings.Contains(c.Context, "count things") {
		t.Fatalf("claimed %+v", c)
	}
	task := "/runner/tasks/" + itoa(c.ID)
	var sync struct {
		Stop   bool
		Inputs []store.AgentInput
	}
	after := c.Inputs[0].ID
	report := func(progress string) int {
		sync.Stop, sync.Inputs = false, nil
		return runner.do("POST", task+"/sync", map[string]any{"runner": "r1", "after": after, "progress": progress}, &sync)
	}
	if s := report("3 steps"); s != 200 || sync.Stop || len(sync.Inputs) != 0 {
		t.Fatalf("sync: %d %+v", s, sync)
	}
	said("Only members", "Working… 3 steps")
	if s := runner.do("POST", task+"/sync", map[string]any{"runner": "other"}, nil); s != 410 {
		t.Fatalf("another runner's sync: %d", s)
	}

	// A mention during the task is a follow-up, and the task can't finish without it.
	send(member, "@helper and sort them")
	for range 100 {
		if report(""); len(sync.Inputs) > 0 {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	if len(sync.Inputs) != 1 || sync.Inputs[0].Text != "@helper and sort them" {
		t.Fatalf("follow-up: %+v", sync)
	}
	answer := func(turn int, text string) {
		if s := runner.do("POST", task+"/answer", map[string]any{"runner": "r1", "turn": turn, "text": text}, nil); s != 204 {
			t.Fatalf("answer: %d", s)
		}
	}
	answer(1, "forty-two")
	answer(1, "forty-two") // a retry isn't posted twice
	var fin struct{ Finished bool }
	finish := func(state string) int {
		fin.Finished = false
		return runner.do("POST", task+"/finish", map[string]any{"runner": "r1", "after": after, "state": state, "summary": "5s"}, &fin)
	}
	if finish("done"); fin.Finished {
		t.Fatal("finished without answering the follow-up")
	}
	after = sync.Inputs[0].ID
	if finish("done"); !fin.Finished {
		t.Fatal("not finished")
	}
	said("Only members", "Finished (5s)", "forty-two")
	if s := report(""); s != 410 {
		t.Fatalf("sync after the end: %d", s)
	}

	// Stopping: a waiting task ends at once; a running one is up to the runner.
	send(member, "@helper again")
	said("Only members", "Finished", "forty-two", "Waiting")
	send(member, "@helper stop")
	said("Only members", "Finished", "forty-two", "Stopped before")
	send(member, "@helper stop!")
	said("Only members", "Finished", "forty-two", "Stopped before", "I'm not working")
	send(member, "@helper once more")
	c = claim()
	task, after = "/runner/tasks/"+itoa(c.ID), c.Inputs[0].ID
	// What it does can be watched by members, but not by guests, who can read the channel too.
	watch, stop := "/agent-tasks/"+itoa(c.ID)+"/steps", "/agent-tasks/"+itoa(c.ID)+"/stop"
	for _, out := range []string{"a", "a\x00b"} { // the second replaces the first
		if s := runner.do("POST", task+"/sync", map[string]any{"runner": "r1", "after": after, "steps": []map[string]any{
			{"seq": 2, "kind": "tool", "title": "ls", "input": "ls -l", "output": out, "status": "completed"}, {"seq": 1, "kind": "thought", "output": "hm"},
			{"seq": 3, "kind": "nonsense"}}}, nil); s != 200 {
			t.Fatalf("steps: %d", s)
		}
	}
	var did struct{ Steps []store.AgentStep }
	if s := member.do("GET", watch, nil, &did); s != 200 || len(did.Steps) != 2 || did.Steps[0].Output != "hm" || did.Steps[1].Output != "ab" {
		t.Fatalf("watch: %d %+v", s, did)
	}
	outsider := signup(t, srv, "outsider")
	for name, c := range map[string]*client{"guest": guest, "outsider": outsider} {
		if a, b := c.do("GET", watch, nil, nil), c.do("POST", stop, nil, nil); a != 404 || b != 404 {
			t.Errorf("%s: watch %d, stop %d", name, a, b)
		}
	}
	if s := member.do("POST", stop, nil, nil); s != 204 {
		t.Fatalf("stop: %d", s)
	}
	said("Only members", "Finished", "forty-two", "Stopped before", "I'm not working", "Stopping")
	if report("still going"); !sync.Stop {
		t.Fatal("runner wasn't told to stop")
	}
	finish("stopped")
	said("Only members", "Finished", "forty-two", "Stopped before", "I'm not working", "Stopped (5s)")
	var ms struct{ Messages []store.Message }
	member.do("GET", conv+"/messages", nil, &ms)
	if w := ms.Messages[len(ms.Messages)-1].Work; w == nil || w.TaskID != c.ID || w.State != "stopped" || !w.Stopping {
		t.Errorf("the message's work: %+v", w)
	}
	if s := member.do("POST", stop, nil, nil); s != 204 {
		t.Errorf("stopping it twice: %d", s)
	}

	// Changes: the key stays unless it's replaced, and belongs to its provider.
	put := "/agents/" + itoa(ag.ID)
	if s := owner.do("PUT", put, with("api_key", ""), &ag); s != 200 || ag.KeyHint != "1234" {
		t.Fatalf("update: %d %+v", s, ag)
	}
	ch := with("api_key", "")
	ch["provider"] = "openai"
	if s := owner.do("PUT", put, ch, nil); s != 400 {
		t.Fatalf("changed provider with the old key: %d", s)
	}
	if s := member.do("PUT", put, req, nil); s != 404 {
		t.Fatalf("member changed an agent: %d", s)
	}

	// Removing the agent ends its task.
	send(member, "@helper last one")
	c = claim()
	task = "/runner/tasks/" + itoa(c.ID)
	if s := owner.do("DELETE", put, nil, nil); s != 204 {
		t.Fatalf("delete: %d", s)
	}
	if s := report("x"); s != 410 {
		t.Fatalf("sync for a removed agent: %d", s)
	}

	// Its messages keep an author, and owners keep a record of it, without its key.
	said("Only members", "Finished", "forty-two", "Stopped before", "I'm not working", "Stopped (5s)", "Stopped: this agent was removed")
	general = member.conversations()["general"]
	if len(general.FormerMembers) != 1 || general.FormerMembers[0].ID != ag.ID || slices.ContainsFunc(general.Members, func(u store.User) bool { return u.ID == ag.ID }) {
		t.Fatalf("former members: %+v", general.FormerMembers)
	}
	var record struct {
		Agents  []store.Agent
		Removed []store.RemovedAgent
	}
	owner.do("GET", "/workspaces/"+itoa(ws.ID)+"/agents", nil, &record)
	if len(record.Agents) != 0 || len(record.Removed) != 1 || record.Removed[0].Tasks != 4 || record.Removed[0].RemovedBy != "owner" || record.Removed[0].Model != ag.Model {
		t.Fatalf("record of the removed agent: %+v", record)
	}
	record.Removed = nil
	if member.do("GET", "/workspaces/"+itoa(ws.ID)+"/agents", nil, &record); record.Removed != nil {
		t.Fatalf("a member sees removed agents: %+v", record.Removed)
	}
	if s := owner.do("PUT", put, req, nil); s != 404 {
		t.Fatalf("changed a removed agent: %d", s)
	}
	if s := owner.do("POST", "/dms", map[string]string{"username": "helper"}, nil); s != 403 {
		t.Fatalf("DM with a removed agent: %d", s)
	}
}

func TestAgentDMAndLostRunner(t *testing.T) {
	srv, st := newAgentServer(t)
	owner := signup(t, srv, "owner")
	var ws store.Workspace
	owner.do("POST", "/workspaces", map[string]string{"name": "Acme"}, &ws)
	var ag store.Agent
	owner.do("POST", "/workspaces/"+itoa(ws.ID)+"/agents", map[string]any{"username": "helper", "agent": "claude", "provider": "anthropic",
		"model": "m", "api_key": "sk-ant-0123456789abcdef"}, &ag)
	var dm store.Conversation
	owner.do("POST", "/dms", map[string]string{"username": "helper"}, &dm)
	owner.do("POST", "/conversations/"+itoa(dm.ID)+"/messages", map[string]any{"body": "hello"}, nil) // no mention needed

	runner := &client{t: t, base: srv.URL, token: runnerToken}
	var c claimed
	if s := runner.do("POST", "/runner/claim", map[string]string{"runner": "r1"}, &c); s != 200 || c.APIKey != "sk-ant-0123456789abcdef" {
		t.Fatalf("claim: %d", s)
	}
	if ts, err := st.ExpireAgentTasks(t.Context(), time.Minute, time.Minute); err != nil || len(ts) != 0 {
		t.Fatalf("expired a live task: %v %v", ts, err)
	}
	if ts, err := st.ExpireAgentTasks(t.Context(), 0, time.Minute); err != nil || len(ts) != 1 || ts[0].ID != c.ID || ts[0].StartedAt == nil {
		t.Fatalf("lost runner: %v %v", ts, err)
	}
	if s := runner.do("POST", "/runner/tasks/"+itoa(c.ID)+"/sync", map[string]any{"runner": "r1"}, nil); s != 410 {
		t.Fatalf("sync after expiry: %d", s)
	}
}

func TestAgentsOff(t *testing.T) {
	srv := newServer(t)
	owner := signup(t, srv, "owner")
	var ws store.Workspace
	owner.do("POST", "/workspaces", map[string]string{"name": "Acme"}, &ws)
	if s := owner.do("POST", "/workspaces/"+itoa(ws.ID)+"/agents", map[string]any{"username": "helper"}, nil); s != 409 {
		t.Fatalf("create without a runner token: %d", s)
	}
	if s := (&client{t: t, base: srv.URL}).do("POST", "/runner/claim", map[string]string{"runner": "r"}, nil); s != 401 {
		t.Fatalf("claim without a runner token: %d", s)
	}
}
