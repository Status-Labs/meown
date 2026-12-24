package api_test

import (
	"context"
	"net/http"
	"strings"
	"testing"

	"meown/server/internal/api"
	"meown/server/internal/apitest"
)

func TestSignupModes(t *testing.T) {
	srv, st := apitest.NewWith(t, api.Options{Signup: api.SignupInvite, AuthPerMinute: 1000, AuthBurst: 1000})
	ctx := context.Background()
	// The first account comes from the admin command (meown-server adduser), not the API.
	u, err := st.CreateUser(ctx, "admin", "Admin", "!")
	if err != nil {
		t.Fatal(err)
	}
	if err := st.CreateSession(ctx, "mw_admin", u.ID); err != nil {
		t.Fatal(err)
	}
	admin := &client{t: t, base: srv.URL, token: "mw_admin", id: u.ID}
	var ws struct{ ID int64 }
	admin.do("POST", "/workspaces", map[string]string{"name": "Acme"}, &ws)
	var inv struct{ Code string }
	admin.do("POST", "/workspaces/"+itoa(ws.ID)+"/invites", map[string]any{"role": "member"}, &inv)
	if inv.Code == "" {
		t.Fatal("no invite")
	}

	anon := &client{t: t, base: srv.URL}
	var e errBody
	if s := anon.do("POST", "/auth/signup", map[string]string{"username": "eve", "password": "password1"}, &e); s != 403 || e.Error.Code != "invite_required" {
		t.Fatalf("no invite: %d %+v", s, e)
	}
	if s := anon.do("POST", "/auth/signup", map[string]string{"username": "eve", "password": "password1", "invite": "nope"}, &e); s != 403 || e.Error.Code != "invite_invalid" {
		t.Fatalf("bad invite: %d %+v", s, e)
	}
	if s := anon.do("POST", "/auth/signup", map[string]string{"username": "bob", "password": "password1", "invite": inv.Code}, nil); s != 201 {
		t.Fatalf("with invite: %d", s)
	}

	closed, _ := apitest.NewWith(t, api.Options{Signup: api.SignupClosed})
	c := &client{t: t, base: closed.URL}
	if s := c.do("POST", "/auth/signup", map[string]string{"username": "bob", "password": "password1"}, &e); s != 403 || e.Error.Code != "signup_closed" {
		t.Fatalf("closed: %d %+v", s, e)
	}
}

func TestAuthRateLimit(t *testing.T) {
	srv, _ := apitest.NewWith(t, api.Options{AuthPerMinute: 1, AuthBurst: 3, TrustProxy: true})
	login := func(xff string) *http.Response {
		req, _ := http.NewRequest("POST", srv.URL+"/api/v1/auth/login", strings.NewReader(`{"username":"x","password":"wrongwrong"}`))
		if xff != "" {
			req.Header.Set("X-Forwarded-For", xff)
		}
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		resp.Body.Close()
		return resp
	}
	for i := range 3 {
		if r := login("1.2.3.4, 10.0.0.1"); r.StatusCode != 401 {
			t.Fatalf("attempt %d: %d", i, r.StatusCode)
		}
	}
	r := login("9.9.9.9, 10.0.0.1") // a spoofed first entry doesn't get a fresh bucket
	if r.StatusCode != 429 || r.Header.Get("Retry-After") == "" {
		t.Fatalf("want 429 with Retry-After, got %d", r.StatusCode)
	}
	if r := login("1.2.3.4, 10.0.0.2"); r.StatusCode != 401 {
		t.Fatalf("other client: %d", r.StatusCode)
	}
}

type errBody struct {
	Error struct{ Code string }
}
