package api_test

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/coder/websocket"

	"meown/server/internal/apitest"
	"meown/server/internal/store"
)

// newServer starts the API on a fresh, throwaway database.
// Set MEOWN_TEST_DATABASE_URL (e.g. the `make db` URL) to run these tests.
func newServer(t *testing.T) *httptest.Server {
	srv, _ := newEnv(t)
	return srv
}

// newEnv is newServer, also returning the store for tests that reach past the API.
func newEnv(t *testing.T) (*httptest.Server, *store.Store) { return apitest.New(t) }

type client struct {
	t     *testing.T
	base  string
	token string
	id    int64
}

// do sends a request and decodes the JSON response into out (if non-nil), returning the status.
func (c *client) do(method, path string, body, out any) int {
	c.t.Helper()
	var rd io.Reader
	if body != nil {
		b, _ := json.Marshal(body)
		rd = bytes.NewReader(b)
	}
	req, _ := http.NewRequest(method, c.base+"/api/v1"+path, rd)
	if c.token != "" {
		req.Header.Set("Authorization", "Bearer "+c.token)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		c.t.Fatal(err)
	}
	defer resp.Body.Close()
	if out != nil {
		json.NewDecoder(resp.Body).Decode(out)
	}
	return resp.StatusCode
}

func signup(t *testing.T, srv *httptest.Server, username string) *client {
	t.Helper()
	c := &client{t: t, base: srv.URL}
	var res struct {
		Token string
		User  store.User
	}
	if s := c.do("POST", "/auth/signup", map[string]string{"username": username, "password": "password1"}, &res); s != 201 {
		t.Fatalf("signup %s: %d", username, s)
	}
	c.token, c.id = res.Token, res.User.ID
	return c
}

func (c *client) conversations() map[string]store.Conversation {
	c.t.Helper()
	var res struct{ Conversations []store.Conversation }
	c.do("GET", "/conversations", nil, &res)
	out := map[string]store.Conversation{}
	for _, conv := range res.Conversations {
		if conv.Name != nil {
			out[*conv.Name] = conv
		}
	}
	return out
}

// events connects to the event socket and returns a channel of event types.
func (c *client) events() <-chan string {
	c.t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	c.t.Cleanup(cancel)
	ws, _, err := websocket.Dial(ctx, strings.Replace(c.base, "http", "ws", 1)+"/api/v1/events?token="+c.token, nil)
	if err != nil {
		c.t.Fatal(err)
	}
	out := make(chan string, 64)
	go func() {
		defer close(out)
		for {
			_, b, err := ws.Read(ctx)
			if err != nil {
				return
			}
			var e struct{ Type string }
			json.Unmarshal(b, &e)
			out <- e.Type
		}
	}()
	return out
}

func expectEvent(t *testing.T, ch <-chan string, want string) {
	t.Helper()
	timeout := time.After(2 * time.Second)
	for {
		select {
		case got := <-ch:
			if got == want {
				return
			}
		case <-timeout:
			t.Fatalf("no %q event", want)
		}
	}
}

func expectNoEvent(t *testing.T, ch <-chan string, unwanted string) {
	t.Helper()
	timeout := time.After(300 * time.Millisecond)
	for {
		select {
		case got := <-ch:
			if got == unwanted {
				t.Fatalf("unexpected %q event", unwanted)
			}
		case <-timeout:
			return
		}
	}
}

func TestWorkspaceChannelsAndGuests(t *testing.T) {
	srv := newServer(t)
	owner, member, guest := signup(t, srv, "owner"), signup(t, srv, "member"), signup(t, srv, "guest")

	var ws store.Workspace
	if s := owner.do("POST", "/workspaces", map[string]string{"name": "Acme"}, &ws); s != 201 || ws.Role != "owner" {
		t.Fatalf("create workspace: %d %+v", s, ws)
	}
	wsPath := fmt.Sprintf("/workspaces/%d", ws.ID)

	var partners, secret store.Conversation
	owner.do("POST", wsPath+"/channels", map[string]any{"name": "Partners"}, &partners)
	owner.do("POST", wsPath+"/channels", map[string]any{"name": "secret", "private": true}, &secret)
	if s := owner.do("POST", wsPath+"/channels", map[string]any{"name": "partners"}, nil); s != 409 {
		t.Fatalf("duplicate channel name: %d", s)
	}

	// A member invite joins every public channel, not private ones.
	var inv store.Invite
	owner.do("POST", wsPath+"/invites", map[string]any{"role": "member"}, &inv)
	if s := member.do("POST", "/invites/"+inv.Code+"/accept", nil, nil); s != 200 {
		t.Fatalf("accept member invite: %d", s)
	}
	got := member.conversations()
	if _, ok := got["general"]; !ok {
		t.Fatal("member should be in #general")
	}
	if _, ok := got["secret"]; ok {
		t.Fatal("member must not see private #secret")
	}

	// A guest invite only reaches the chosen channels.
	if s := member.do("POST", wsPath+"/invites", map[string]any{"role": "guest", "channel_ids": []int64{partners.ID}}, nil); s != 403 {
		t.Fatalf("members can't invite: %d", s)
	}
	owner.do("POST", wsPath+"/invites", map[string]any{"role": "guest", "channel_ids": []int64{partners.ID}}, &inv)
	guestEvents := guest.events()
	guest.do("POST", "/invites/"+inv.Code+"/accept", nil, nil)
	expectEvent(t, guestEvents, "conversation.updated")
	got = guest.conversations()
	if len(got) != 1 || got["partners"].ID != partners.ID || !got["partners"].HasGuests {
		t.Fatalf("guest should see only #partners, flagged as shared: %+v", got)
	}
	general := member.conversations()["general"]
	if s := guest.do("GET", fmt.Sprintf("/conversations/%d/messages", general.ID), nil, nil); s != 404 {
		t.Fatalf("guest reading #general: %d", s)
	}
	if s := guest.do("POST", wsPath+"/channels", map[string]any{"name": "x"}, nil); s != 403 {
		t.Fatalf("guest creating channel: %d", s)
	}
	if s := guest.do("GET", wsPath+"/members", nil, nil); s != 403 {
		t.Fatalf("guest listing members: %d", s)
	}

	// Messages in #partners reach the guest live.
	msgPath := fmt.Sprintf("/conversations/%d/messages", partners.ID)
	owner.do("POST", msgPath, map[string]string{"body": "welcome"}, nil)
	expectEvent(t, guestEvents, "message.created")

	// Revoking the guest stops access and live updates immediately.
	if s := owner.do("DELETE", fmt.Sprintf("%s/members/%d", wsPath, guest.id), nil, nil); s != 204 {
		t.Fatalf("remove guest: %d", s)
	}
	expectEvent(t, guestEvents, "workspace.left")
	owner.do("POST", msgPath, map[string]string{"body": "after removal"}, nil)
	expectNoEvent(t, guestEvents, "message.created")
	if s := guest.do("GET", msgPath, nil, nil); s != 404 {
		t.Fatalf("removed guest reading #partners: %d", s)
	}

	// Private channel: added people see it; outsiders still don't.
	if s := owner.do("POST", fmt.Sprintf("/conversations/%d/members", secret.ID), map[string]string{"username": "member"}, nil); s != 200 {
		t.Fatalf("add member to #secret: %d", s)
	}
	if _, ok := member.conversations()["secret"]; !ok {
		t.Fatal("member should now see #secret")
	}
	if s := owner.do("POST", fmt.Sprintf("/conversations/%d/members", secret.ID), map[string]string{"username": "guest"}, nil); s != 404 {
		t.Fatalf("adding a non-workspace user: %d", s)
	}

	// The only owner can't leave; revoked invites don't work.
	if s := owner.do("DELETE", fmt.Sprintf("%s/members/%d", wsPath, owner.id), nil, nil); s != 409 {
		t.Fatalf("last owner leaving: %d", s)
	}
	owner.do("POST", wsPath+"/invites", map[string]any{"role": "member"}, &inv)
	owner.do("DELETE", wsPath+"/invites/"+inv.Code, nil, nil)
	if s := guest.do("POST", "/invites/"+inv.Code+"/accept", nil, nil); s != 410 {
		t.Fatalf("revoked invite: %d", s)
	}
}

func TestMessagesIdempotentAndPrivate(t *testing.T) {
	srv := newServer(t)
	a, b, c := signup(t, srv, "alice"), signup(t, srv, "bob"), signup(t, srv, "carol")
	var dm store.Conversation
	if s := a.do("POST", "/dms", map[string]string{"username": "bob"}, &dm); s != 201 {
		t.Fatalf("open dm: %d", s)
	}
	path := fmt.Sprintf("/conversations/%d/messages", dm.ID)
	var m1, m2 store.Message
	a.do("POST", path, map[string]string{"body": "hi", "client_id": "x1"}, &m1)
	if s := a.do("POST", path, map[string]string{"body": "hi", "client_id": "x1"}, &m2); s != 200 || m1.ID != m2.ID {
		t.Fatalf("retry should return the same message: %d %d %d", s, m1.ID, m2.ID)
	}
	var page struct{ Messages []store.Message }
	b.do("GET", path, nil, &page)
	if len(page.Messages) != 1 {
		t.Fatalf("bob sees %d messages, want 1", len(page.Messages))
	}
	if s := c.do("GET", path, nil, nil); s != 404 {
		t.Fatalf("carol reading alice/bob DM: %d", s)
	}
}
