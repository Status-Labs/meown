package api_test

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"meown/server/internal/store"
)

type hookEvent struct {
	Type    string
	BotID   int64 `json:"bot_id"`
	Message store.Message
	Command string
	Text    string
	User    store.User
}

// fakeBot is a webhook endpoint that checks signatures and answers /echo.
func fakeBot(t *testing.T, secret *string) (*httptest.Server, <-chan hookEvent) {
	got := make(chan hookEvent, 16)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		m := hmac.New(sha256.New, []byte(*secret))
		m.Write([]byte(r.Header.Get("X-Meown-Timestamp") + "."))
		m.Write(body)
		if r.Header.Get("X-Meown-Signature") != "v1="+hex.EncodeToString(m.Sum(nil)) {
			t.Errorf("bad webhook signature")
			w.WriteHeader(401)
			return
		}
		var e hookEvent
		json.Unmarshal(body, &e)
		got <- e
		if e.Type == "command" && e.Command == "echo" {
			json.NewEncoder(w).Encode(map[string]string{"text": "echo: " + e.Text})
		}
	}))
	t.Cleanup(srv.Close)
	return srv, got
}

func next(t *testing.T, ch <-chan hookEvent) hookEvent {
	t.Helper()
	select {
	case e := <-ch:
		return e
	case <-time.After(5 * time.Second):
		t.Fatal("no webhook event")
		return hookEvent{}
	}
}

func TestBots(t *testing.T) {
	srv := newServer(t)
	owner, member, stranger := signup(t, srv, "owner"), signup(t, srv, "member"), signup(t, srv, "stranger")
	var ws store.Workspace
	owner.do("POST", "/workspaces", map[string]string{"name": "Acme"}, &ws)
	var inv store.Invite
	owner.do("POST", "/workspaces/"+itoa(ws.ID)+"/invites", map[string]string{"role": "member"}, &inv)
	member.do("POST", "/invites/"+inv.Code+"/accept", nil, nil)
	general := owner.conversations()["general"]

	secret := ""
	hookSrv, events := fakeBot(t, &secret)
	req := map[string]any{"username": "helper", "display_name": "Helper", "webhook_url": hookSrv.URL,
		"commands": []map[string]string{{"command": "/Echo", "description": "Say it back"}}}
	if s := member.do("POST", "/workspaces/"+itoa(ws.ID)+"/bots", req, nil); s != 403 && s != 404 {
		t.Fatalf("member created a bot: %d", s)
	}
	var created struct {
		store.Bot
		Token         string
		WebhookSecret string `json:"webhook_secret"`
	}
	if s := owner.do("POST", "/workspaces/"+itoa(ws.ID)+"/bots", req, &created); s != 201 || !created.Bot.User.Bot ||
		created.Commands[0].Command != "echo" || !strings.HasPrefix(created.Token, "mwk_") {
		t.Fatalf("create bot: %d %+v", s, created)
	}
	secret = created.WebhookSecret
	bot := &client{t: t, base: srv.URL, token: created.Token, id: created.ID}
	var me store.User
	if bot.do("GET", "/me", nil, &me); !me.Bot || me.Username != "helper" {
		t.Fatalf("bot /me: %+v", me)
	}
	if s := (&client{t: t, base: srv.URL}).do("POST", "/auth/login", map[string]string{"username": "helper", "password": "!"}, nil); s != 401 {
		t.Fatalf("password login as a bot: %d", s)
	}
	if s := bot.do("POST", "/workspaces", map[string]string{"name": "Escape"}, nil); s != 403 {
		t.Fatalf("bot created a workspace: %d", s)
	}
	if s := bot.do("POST", "/invites/"+inv.Code+"/accept", nil, nil); s != 403 {
		t.Fatalf("bot accepted an invite: %d", s)
	}
	// Bots join channels like guests: only when added.
	if _, ok := bot.conversations()["general"]; ok {
		t.Fatal("bot joined #general without being added")
	}
	owner.do("POST", "/conversations/"+itoa(general.ID)+"/members", map[string]string{"username": "helper"}, nil)

	// Messages reach the bot's webhook, signed.
	member.do("POST", "/conversations/"+itoa(general.ID)+"/messages", map[string]any{"body": "hi bot"}, nil)
	if e := next(t, events); e.Type != "message.created" || e.Message.Body != "hi bot" || e.BotID != created.ID {
		t.Fatalf("webhook: %+v", e)
	}

	// Slash commands.
	var cmds struct{ Commands []store.CommandInfo }
	member.do("GET", "/conversations/"+itoa(general.ID)+"/commands", nil, &cmds)
	if len(cmds.Commands) != 1 || cmds.Commands[0].Command != "echo" || cmds.Commands[0].Bot.Username != "helper" {
		t.Fatalf("commands: %+v", cmds)
	}
	var res struct{ Message *store.Message }
	if s := member.do("POST", "/conversations/"+itoa(general.ID)+"/commands", map[string]string{"command": "echo", "text": "ping"}, &res); s != 200 ||
		res.Message == nil || res.Message.Body != "echo: ping" || res.Message.AuthorID != created.ID {
		t.Fatalf("run command: %d %+v", s, res.Message)
	}
	if e := next(t, events); e.Type != "command" || e.Text != "ping" || e.User.Username != "member" {
		t.Fatalf("command webhook: %+v", e)
	}
	if s := member.do("POST", "/conversations/"+itoa(general.ID)+"/commands", map[string]string{"command": "nope"}, nil); s != 404 {
		t.Fatalf("unknown command: %d", s)
	}

	// A bot's own messages (and the command reply above) don't come back to it.
	bot.do("POST", "/conversations/"+itoa(general.ID)+"/messages", map[string]any{"body": "beep"}, nil)
	member.do("POST", "/conversations/"+itoa(general.ID)+"/messages", map[string]any{"body": "after"}, nil)
	if e := next(t, events); e.Message.Body != "after" {
		t.Fatalf("bot got its own message: %+v", e)
	}

	// DMs: people in the workspace, yes; strangers, no.
	if s := member.do("POST", "/dms", map[string]string{"username": "helper"}, nil); s != 201 {
		t.Fatalf("member DM bot: %d", s)
	}
	if s := bot.do("POST", "/dms", map[string]string{"username": "stranger"}, nil); s != 403 {
		t.Fatalf("bot DM stranger: %d", s)
	}
	if s := stranger.do("POST", "/dms", map[string]string{"username": "helper"}, nil); s != 403 {
		t.Fatalf("stranger DM bot: %d", s)
	}

	var bots struct{ Bots []store.Bot }
	if member.do("GET", "/workspaces/"+itoa(ws.ID)+"/bots", nil, &bots); len(bots.Bots) != 1 || *bots.Bots[0].WebhookURL != hookSrv.URL {
		t.Fatalf("list bots: %+v", bots)
	}
	var updated store.Bot
	if s := owner.do("PATCH", "/bots/"+itoa(created.ID), map[string]any{"webhook_url": "", "commands": []any{}}, &updated); s != 200 ||
		updated.WebhookURL != nil || len(updated.Commands) != 0 {
		t.Fatalf("update bot: %d %+v", s, updated)
	}
	if s := member.do("PATCH", "/bots/"+itoa(created.ID), map[string]any{"display_name": "x"}, nil); s != 404 {
		t.Fatalf("member updated bot: %d", s)
	}

	var reset struct{ Token string }
	owner.do("POST", "/bots/"+itoa(created.ID)+"/credentials", nil, &reset)
	if s := bot.do("GET", "/me", nil, nil); s != 401 {
		t.Fatalf("old bot token after reset: %d", s)
	}
	bot.token = reset.Token
	if s := bot.do("GET", "/me", nil, nil); s != 200 {
		t.Fatalf("new bot token: %d", s)
	}

	if s := owner.do("DELETE", "/workspaces/"+itoa(ws.ID)+"/members/"+itoa(created.ID), nil, nil); s != 409 {
		t.Fatalf("removing a bot as a member: %d", s)
	}
	if s := owner.do("DELETE", "/bots/"+itoa(created.ID), nil, nil); s != 204 {
		t.Fatalf("delete bot: %d", s)
	}
	if s := bot.do("GET", "/me", nil, nil); s != 401 {
		t.Fatalf("deleted bot's token: %d", s)
	}
	for _, m := range owner.conversations()["general"].Members {
		if m.ID == created.ID {
			t.Fatal("deleted bot still in #general")
		}
	}
	var msgs struct{ Messages []store.Message }
	owner.do("GET", "/conversations/"+itoa(general.ID)+"/messages", nil, &msgs)
	if len(msgs.Messages) != 4 {
		t.Fatalf("bot's messages should stay: %d", len(msgs.Messages))
	}
}
