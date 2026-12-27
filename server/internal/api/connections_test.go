package api_test

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"meown/server/internal/api"
	"meown/server/internal/apitest"
	"meown/server/internal/store"
)

func TestConnections(t *testing.T) {
	srv, _ := apitest.NewWith(t, api.Options{AuthPerMinute: 100000, AuthBurst: 100000, RunnerToken: runnerToken, AllowPrivateWebhooks: true})
	tried := 0
	app := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		tried++
		if strings.HasSuffix(r.URL.Path, "/page") {
			w.Header().Set("Content-Type", "text/html")
		} else if r.URL.Path != "/mcp" && r.URL.Path != "/mcp2" {
			w.WriteHeader(404)
		} else if r.Header.Get("Authorization") != "Bearer app-token-0123456789" {
			w.WriteHeader(401)
		} else {
			w.Header().Set("Content-Type", "application/json")
		}
	}))
	defer app.Close()
	owner, member := signup(t, srv, "owner"), signup(t, srv, "member")
	var ws store.Workspace
	owner.do("POST", "/workspaces", map[string]string{"name": "Acme"}, &ws)
	var inv store.Invite
	owner.do("POST", "/workspaces/"+itoa(ws.ID)+"/invites", map[string]string{"role": "member"}, &inv)
	member.do("POST", "/invites/"+inv.Code+"/accept", nil, nil)

	body := func(conns ...api.ConnectionRequest) map[string]any {
		m := map[string]any{"username": "helper", "agent": "claude", "provider": "anthropic", "model": "m", "api_key": "sk-ant-0123456789abcdef"}
		if conns != nil {
			m["connections"] = conns
		}
		return m
	}
	path := "/workspaces/" + itoa(ws.ID) + "/agents"
	good := api.ConnectionRequest{Name: "shyup", URL: app.URL + "/mcp", Token: "app-token-0123456789"}
	for name, bad := range map[string]api.ConnectionRequest{
		"name": {Name: "my app", URL: good.URL}, "address": {Name: "x", URL: "ftp://example.com"}, "wrong token": {Name: "x", URL: good.URL, Token: "nope-nope"},
		"no token": {Name: "x", URL: good.URL}, "wrong page": {Name: "x", URL: app.URL + "/page"}, "missing": {Name: "x", URL: app.URL + "/other"},
	} {
		if s := owner.do("POST", path, body(bad), nil); s != 400 {
			t.Errorf("%s: %d", name, s)
		}
	}
	if s := owner.do("POST", path, body(good, good), nil); s != 400 {
		t.Errorf("the same name twice: %d", s)
	}
	var ag store.Agent
	if s := owner.do("POST", path, body(good), &ag); s != 201 || len(ag.Connections) != 1 || ag.Connections[0].TokenHint != "6789" {
		t.Fatalf("create: %d %+v", s, ag)
	}

	// Members see which apps it can use, but not where they are.
	var list struct{ Agents []store.Agent }
	member.do("GET", path, nil, &list)
	if c := list.Agents[0].Connections; len(c) != 1 || c[0].Name != "shyup" || c[0].URL != "" || c[0].TokenHint != "" {
		t.Errorf("a member sees %+v", c)
	}

	// Saving again without the token keeps it, but only for the same address.
	put := "/agents/" + itoa(ag.ID)
	keep, moved := good, good
	keep.Token, moved.Token, moved.URL = "", "", app.URL+"/mcp2"
	tried = 0
	if s := owner.do("PUT", put, body(keep), &ag); s != 200 || tried != 0 || ag.Connections[0].TokenHint != "6789" {
		t.Errorf("keep: %d, tried %d, %+v", s, tried, ag.Connections)
	}
	if s := owner.do("PUT", put, body(moved), nil); s != 400 {
		t.Errorf("moved a saved token to another address: %d", s)
	}
	if s := owner.do("PUT", put, body(), &ag); s != 200 || len(ag.Connections) != 1 {
		t.Errorf("leaving connections out should keep them: %d %+v", s, ag.Connections)
	}

	// The runner gets the token.
	var dm store.Conversation
	owner.do("POST", "/dms", map[string]string{"username": "helper"}, &dm)
	owner.do("POST", "/conversations/"+itoa(dm.ID)+"/messages", map[string]any{"body": "hello"}, nil)
	runner := &client{t: t, base: srv.URL, token: runnerToken}
	var c struct{ Connections []api.ConnectionRequest }
	if s := runner.do("POST", "/runner/claim", map[string]string{"runner": "r1"}, &c); s != 200 || len(c.Connections) != 1 || c.Connections[0] != good {
		t.Errorf("claim: %d %+v", s, c)
	}

	none := body()
	none["connections"] = []api.ConnectionRequest{}
	if s := owner.do("PUT", put, none, &ag); s != 200 || len(ag.Connections) != 0 {
		t.Errorf("remove: %d %+v", s, ag.Connections)
	}
}
