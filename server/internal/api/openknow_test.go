package api_test

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"meown/server/internal/api"
	"meown/server/internal/apitest"
	"meown/server/internal/store"
)

// fakeOpenKnow keeps sessions and their readers like OpenKnow does for a bot.
type fakeOpenKnow struct {
	sync.Mutex
	uploads []map[string]any
	readers []string
	team    bool
}

func (f *fakeOpenKnow) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	f.Lock()
	defer f.Unlock()
	answer := func(status int, v any) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(status)
		json.NewEncoder(w).Encode(v)
	}
	who := map[string]map[string]string{
		"Bearer okt_bot_0123456789abcd":    {"email": "agents@acme.test", "role": "member", "kind": "bot"},
		"Bearer okt_other_0123456789abcd":  {"email": "other@acme.test", "role": "member", "kind": "bot"},
		"Bearer okt_person_0123456789abcd": {"email": "ann@acme.test", "role": "admin", "kind": "person"},
	}[r.Header.Get("Authorization")]
	var req struct {
		Trace       map[string]any
		Grants      []string
		Add, Remove []string
		Team        bool
	}
	json.NewDecoder(r.Body).Decode(&req)
	switch {
	case who == nil:
		answer(401, map[string]string{"error": "bad token"})
	case r.URL.Path == "/api/me":
		answer(200, who)
	case r.URL.Path == "/api/traces":
		b, _ := json.Marshal(req.Trace)
		if strings.Contains(string(b), "hunter2") {
			answer(422, map[string]any{"error": "rejected", "findings": []map[string]string{{"label": "Password"}}})
			return
		}
		f.uploads = append(f.uploads, req.Trace)
		f.readers, f.team = req.Grants, req.Team
		answer(201, map[string]any{"id": "abc", "grants": f.readers, "team": f.team})
	case r.URL.Path == "/api/traces/abc/grants":
		f.readers = slices.DeleteFunc(append(f.readers, req.Add...), func(s string) bool { return slices.Contains(req.Remove, s) })
		f.team = req.Team
		answer(200, map[string]any{"grants": f.readers, "team": f.team})
	default:
		answer(404, map[string]string{})
	}
}

func TestOpenKnow(t *testing.T) {
	fake := &fakeOpenKnow{}
	ok := httptest.NewServer(fake)
	defer ok.Close()
	srv, _ := apitest.NewWith(t, api.Options{AuthPerMinute: 100000, AuthBurst: 100000, RunnerToken: runnerToken, AllowPrivateWebhooks: true})
	owner, member := signup(t, srv, "owner"), signup(t, srv, "member")
	var ws store.Workspace
	owner.do("POST", "/workspaces", map[string]string{"name": "Acme"}, &ws)
	var inv store.Invite
	owner.do("POST", "/workspaces/"+itoa(ws.ID)+"/invites", map[string]any{"role": "member"}, &inv)
	member.do("POST", "/invites/"+inv.Code+"/accept", nil, nil)

	path := "/workspaces/" + itoa(ws.ID)
	agent := map[string]any{"username": "helper", "agent": "claude", "provider": "anthropic", "model": "m", "api_key": "sk-0123456789abcdef"}
	var ag store.Agent
	agent["openknow"] = true
	if s := owner.do("POST", path+"/agents", agent, nil); s != 400 {
		t.Fatalf("saving sessions without a connection: %d", s)
	}
	agent["openknow"] = false
	owner.do("POST", path+"/agents", agent, &ag)
	var dm store.Conversation
	owner.do("POST", "/dms", map[string]string{"username": "helper"}, &dm)

	runner := &client{t: t, base: srv.URL, token: runnerToken}
	// work gives the agent a task, does it, and waits until its session's state is want.
	work := func(ask, output, want string) store.AgentWork {
		t.Helper()
		owner.do("POST", "/conversations/"+itoa(dm.ID)+"/messages", map[string]any{"body": ask}, nil)
		var c claimed
		if s := runner.do("POST", "/runner/claim", map[string]string{"runner": "r1"}, &c); s != 200 {
			t.Fatalf("claim: %d", s)
		}
		task := "/runner/tasks/" + itoa(c.ID)
		runner.do("POST", task+"/sync", map[string]any{"runner": "r1", "after": c.Inputs[0].ID, "steps": []map[string]any{
			{"seq": 1, "kind": "thought", "output": "I'll look."},
			{"seq": 2, "kind": "tool", "title": "List files", "input": "ls", "output": output, "status": "completed"},
			{"seq": 3, "kind": "text", "output": "Done."}}}, nil)
		runner.do("POST", task+"/finish", map[string]any{"runner": "r1", "after": c.Inputs[0].ID, "state": "done"}, nil)
		var got store.AgentWork
		for range 150 {
			var ms struct{ Messages []store.Message }
			owner.do("GET", "/conversations/"+itoa(dm.ID)+"/messages", nil, &ms)
			for _, m := range ms.Messages {
				if m.Work != nil && m.Work.TaskID == c.ID {
					got = *m.Work
				}
			}
			if got.State == "done" && got.Session == want {
				return got
			}
			time.Sleep(20 * time.Millisecond)
		}
		t.Fatalf("session is %+v, want %s", got, want)
		return got
	}
	work("before it's connected", "a", "")

	set := func(c *client, body map[string]any) int {
		b := map[string]any{"url": ok.URL}
		for k, v := range body {
			b[k] = v
		}
		return c.do("PUT", path+"/openknow", b, nil)
	}
	const bot = "okt_bot_0123456789abcd"
	for name, body := range map[string]map[string]any{
		"nobody can read": {"token": bot}, "bad email": {"token": bot, "readers": []string{"ann"}}, "no token": {"team": true},
		"wrong token": {"token": "okt_wrong", "team": true}, "a person's token": {"token": "okt_person_0123456789abcd", "team": true},
	} {
		if s := set(owner, body); s != 400 {
			t.Errorf("%s: %d", name, s)
		}
	}
	if s := set(member, map[string]any{"token": bot, "team": true}); s != 403 {
		t.Fatalf("a member connected OpenKnow: %d", s)
	}
	if s := member.do("GET", path+"/openknow", nil, nil); s != 403 {
		t.Fatalf("a member saw the settings: %d", s)
	}
	if s := set(owner, map[string]any{"token": bot, "readers": []string{"Bob@acme.test", "ann@acme.test"}}); s != 200 {
		t.Fatalf("connect: %d", s)
	}
	work("connected, but not turned on", "a", "")
	agent["openknow"], agent["api_key"] = true, ""
	owner.do("PUT", "/agents/"+itoa(ag.ID), agent, nil)

	w := work("count the files\nplease", "a b c", "saved")
	fake.Lock()
	b, _ := json.Marshal(fake.uploads)
	if len(fake.uploads) != 1 || fake.team || !slices.Equal(fake.readers, []string{"ann@acme.test", "bob@acme.test"}) || w.SessionURL != ok.URL+"/t/abc" {
		t.Fatalf("saved %s for %v team=%v at %s", b, fake.readers, fake.team, w.SessionURL)
	}
	for _, want := range []string{`"agent":"claude-code"`, `"title":"count the files"`, `@owner: count the files`, `I'll look.`, `"name":"List files"`, `"output":"a b c"`, `"text":"Done."`} {
		if !strings.Contains(string(b), want) {
			t.Errorf("the session lacks %s: %s", want, b)
		}
	}
	fake.Unlock()

	if w := work("a secret", "password: hunter2", "failed"); !strings.Contains(w.SessionError, "Password") || w.SessionURL != "" {
		t.Fatalf("refused: %+v", w)
	}

	// Changing the readers changes them for what's saved already.
	if s := set(owner, map[string]any{"token": "okt_other_0123456789abcd", "team": true}); s != 400 {
		t.Fatalf("switched to a bot that can't change saved sessions: %d", s)
	}
	if s := set(owner, map[string]any{"readers": []string{"cat@acme.test", "bob@acme.test"}}); s != 200 {
		t.Fatalf("change readers: %d", s)
	}
	for i := 0; ; i++ {
		var res struct {
			OpenKnow store.OpenKnow
			Updating int
		}
		owner.do("GET", path+"/openknow", nil, &res)
		if res.Updating == 0 {
			break
		}
		if i > 150 {
			t.Fatal("readers weren't updated")
		}
		time.Sleep(20 * time.Millisecond)
	}
	fake.Lock()
	slices.Sort(fake.readers)
	if !slices.Equal(fake.readers, []string{"bob@acme.test", "cat@acme.test"}) {
		t.Fatalf("readers are %v", fake.readers)
	}
	fake.Unlock()

	if s := owner.do("DELETE", path+"/openknow", nil, nil); s != 204 {
		t.Fatalf("disconnect: %d", s)
	}
	work("after disconnecting", "a", "")
}
