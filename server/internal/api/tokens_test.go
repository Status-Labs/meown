package api_test

import (
	"context"
	"strings"
	"testing"

	"github.com/coder/websocket"

	"meown/server/internal/store"
)

func TestAPITokens(t *testing.T) {
	srv := newServer(t)
	alice, bob := signup(t, srv, "alice"), signup(t, srv, "bob")
	var dm store.Conversation
	alice.do("POST", "/dms", map[string]string{"username": "bob"}, &dm)
	msgs := "/conversations/" + itoa(dm.ID) + "/messages"

	var ro, rw struct {
		store.APIToken
		Token string
	}
	if s := alice.do("POST", "/tokens", map[string]any{"name": "reader", "scopes": []string{"read"}}, &ro); s != 201 || !strings.HasPrefix(ro.Token, "mwk_") {
		t.Fatalf("create read token: %d %+v", s, ro)
	}
	alice.do("POST", "/tokens", map[string]any{"name": "agent"}, &rw)
	if strings.Join(rw.Scopes, ",") != "read,write" {
		t.Fatalf("default scopes: %v", rw.Scopes)
	}
	if s := alice.do("POST", "/tokens", map[string]any{"name": "x", "scopes": []string{"admin"}}, nil); s != 400 {
		t.Fatalf("bad scope: %d", s)
	}

	reader := &client{t: t, base: srv.URL, token: ro.Token, id: alice.id}
	agent := &client{t: t, base: srv.URL, token: rw.Token, id: alice.id}
	var me store.User
	if s := reader.do("GET", "/me", nil, &me); s != 200 || me.ID != alice.id {
		t.Fatalf("read token GET: %d", s)
	}
	var e struct{ Error struct{ Code string } }
	if s := reader.do("POST", msgs, map[string]any{"body": "hi"}, &e); s != 403 || e.Error.Code != "insufficient_scope" {
		t.Fatalf("read token POST: %d %+v", s, e)
	}
	if s := agent.do("POST", msgs, map[string]any{"body": "hello from an agent"}, nil); s != 201 {
		t.Fatalf("write token POST: %d", s)
	}
	// Tokens can't manage tokens, so a leaked one can't mint more.
	if s := agent.do("POST", "/tokens", map[string]any{"name": "more"}, &e); s != 403 || e.Error.Code != "session_required" {
		t.Fatalf("token creating token: %d %+v", s, e)
	}
	// Tokens work on the event socket too.
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	ws, _, err := websocket.Dial(ctx, strings.Replace(srv.URL, "http", "ws", 1)+"/api/v1/events?token="+rw.Token, nil)
	if err != nil {
		t.Fatalf("event socket with token: %v", err)
	}
	ws.CloseNow()

	var list struct{ Tokens []store.APIToken }
	alice.do("GET", "/tokens", nil, &list)
	if len(list.Tokens) != 2 || list.Tokens[0].LastUsedAt == nil {
		t.Fatalf("token list: %+v", list.Tokens)
	}
	if s := bob.do("DELETE", "/tokens/"+itoa(rw.ID), nil, nil); s != 404 {
		t.Fatalf("revoking someone else's token: %d", s)
	}
	if s := alice.do("DELETE", "/tokens/"+itoa(rw.ID), nil, nil); s != 204 {
		t.Fatalf("revoke: %d", s)
	}
	if s := agent.do("GET", "/me", nil, nil); s != 401 {
		t.Fatalf("revoked token still works: %d", s)
	}
}
