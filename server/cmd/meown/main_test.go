package main

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"meown/server/internal/apitest"
)

type cli struct {
	t   *testing.T
	env map[string]string
}

// run executes a CLI command and returns exit code, stdout and stderr.
func (c *cli) run(stdin string, args ...string) (int, string, string) {
	c.t.Helper()
	var out, errOut bytes.Buffer
	code := run(context.Background(), args, strings.NewReader(stdin), &out, &errOut, func(k string) string { return c.env[k] })
	return code, out.String(), errOut.String()
}

func apiSignup(t *testing.T, base, name string) string {
	resp, err := http.Post(base+"/api/v1/auth/signup", "application/json",
		strings.NewReader(`{"username":"`+name+`","password":"password1"}`))
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	var res struct{ Token string }
	json.NewDecoder(resp.Body).Decode(&res)
	return res.Token
}

func TestCLI(t *testing.T) {
	srv, _ := apitest.New(t)
	bobToken := apiSignup(t, srv.URL, "bob")
	apiSignup(t, srv.URL, "alice")
	dir := t.TempDir()
	c := &cli{t: t, env: map[string]string{"MEOWN_CONFIG_DIR": dir}}

	if code, out, errs := c.run("alice\npassword1\n", "login", "-server", srv.URL); code != 0 || !strings.Contains(out, "as alice") {
		t.Fatalf("login: %d %q %q", code, out, errs)
	}
	if st, err := os.Stat(filepath.Join(dir, "config.json")); err != nil || st.Mode().Perm() != 0o600 {
		t.Fatalf("config not private: %v %v", st, err)
	}
	if code, _, errs := c.run("", "send", "@bob", "hello", "from", "the", "cli"); code != 0 {
		t.Fatalf("send: %s", errs)
	}
	code, out, _ := c.run("", "ls")
	if code != 0 || !strings.Contains(out, "@bob") {
		t.Fatalf("ls: %q", out)
	}
	f := filepath.Join(dir, "notes.txt")
	os.WriteFile(f, []byte("numbers"), 0o600)
	if code, _, errs := c.run("piped text\n", "send", "@bob", "-file", f, "-"); code != 0 {
		t.Fatalf("send file + stdin: %s", errs)
	}
	code, out, _ = c.run("", "read", "@bob", "-json")
	var res struct{ Messages []message }
	json.Unmarshal([]byte(out), &res)
	if code != 0 || len(res.Messages) != 2 || res.Messages[0].Body != "hello from the cli" ||
		res.Messages[1].Body != "piped text" || res.Messages[1].Attachments[0].Name != "notes.txt" {
		t.Fatalf("read -json: %q", out)
	}
	if _, out, _ := c.run("", "read", "@bob"); !strings.Contains(out, "alice: hello from the cli") || !strings.Contains(out, "📎 notes.txt") {
		t.Fatalf("read: %q", out)
	}
	if _, out, _ := c.run("", "search", "pip"); !strings.Contains(out, "piped text") {
		t.Fatalf("search: %q", out)
	}

	// An agent token, used through the environment.
	code, out, _ = c.run("", "token", "create", "agent", "-read-only", "-json")
	var tok struct{ Token string }
	json.Unmarshal([]byte(out), &tok)
	if code != 0 || !strings.HasPrefix(tok.Token, "mwk_") {
		t.Fatalf("token create: %q", out)
	}
	agent := &cli{t: t, env: map[string]string{"MEOWN_CONFIG_DIR": t.TempDir(), "MEOWN_SERVER": srv.URL, "MEOWN_TOKEN": tok.Token}}
	if code, out, _ := agent.run("", "whoami"); code != 0 || !strings.Contains(out, "@alice") {
		t.Fatalf("token whoami: %q", out)
	}
	code, _, errs := agent.run("", "send", "@bob", "nope", "-json")
	if code != 1 || !strings.Contains(errs, `"code":"insufficient_scope"`) {
		t.Fatalf("read-only token send: %d %q", code, errs)
	}
	if code, _, errs := c.run("", "read", "#nope"); code != 1 || !strings.Contains(errs, "no channel #nope") {
		t.Fatalf("unknown channel: %d %q", code, errs)
	}

	// tail prints messages as they arrive.
	ctx, cancel := context.WithCancel(context.Background())
	var tailOut syncBuf
	done := make(chan int)
	go func() {
		done <- run(ctx, []string{"tail"}, strings.NewReader(""), &tailOut, &bytes.Buffer{}, func(k string) string { return c.env[k] })
	}()
	deadline := time.Now().Add(5 * time.Second)
	for !strings.Contains(tailOut.String(), "bob: live from bob") && time.Now().Before(deadline) {
		var dm struct{ ID int64 }
		post(t, srv.URL, bobToken, "/dms", `{"username":"alice"}`, &dm)
		post(t, srv.URL, bobToken, "/conversations/"+itoa(dm.ID)+"/messages", `{"body":"live from bob"}`, nil)
		time.Sleep(200 * time.Millisecond)
	}
	cancel()
	if code := <-done; code != 0 || !strings.Contains(tailOut.String(), "bob: live from bob") {
		t.Fatalf("tail: %d %q", code, tailOut.String())
	}
}

func itoa(n int64) string { b, _ := json.Marshal(n); return string(b) }

func post(t *testing.T, base, token, path, body string, out any) {
	req, _ := http.NewRequest("POST", base+"/api/v1"+path, strings.NewReader(body))
	req.Header.Set("Authorization", "Bearer "+token)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if out != nil {
		json.NewDecoder(resp.Body).Decode(out)
	}
}

// syncBuf is a bytes.Buffer safe to read while tail writes to it.
type syncBuf struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (s *syncBuf) Write(p []byte) (int, error) { s.mu.Lock(); defer s.mu.Unlock(); return s.b.Write(p) }
func (s *syncBuf) String() string              { s.mu.Lock(); defer s.mu.Unlock(); return s.b.String() }

func TestBotCommandsAndMCP(t *testing.T) {
	srv, _ := apitest.New(t)
	apiSignup(t, srv.URL, "bob")
	aliceToken := apiSignup(t, srv.URL, "alice")
	post(t, srv.URL, aliceToken, "/workspaces", `{"name":"Acme"}`, nil)
	c := &cli{t: t, env: map[string]string{"MEOWN_CONFIG_DIR": t.TempDir(), "MEOWN_SERVER": srv.URL, "MEOWN_TOKEN": aliceToken}}

	code, out, errs := c.run("", "bot", "create", "acme", "helper", "-webhook", "http://127.0.0.1:9/hook", "-command", "echo: Say it back", "-json")
	var created struct {
		ID    int64
		Token string
	}
	json.Unmarshal([]byte(out), &created)
	if code != 0 || !strings.HasPrefix(created.Token, "mwk_") {
		t.Fatalf("bot create: %d %q %q", code, out, errs)
	}
	if _, out, _ := c.run("", "bot", "list", "Acme"); !strings.Contains(out, "@helper") || !strings.Contains(out, "/echo") {
		t.Fatalf("bot list: %q", out)
	}
	if code, _, errs := c.run("", "bot", "update", itoa(created.ID), "-webhook", "http://127.0.0.1:9/v2", "-command", "roll:Roll a die"); code != 0 {
		t.Fatalf("bot update: %s", errs)
	}
	if _, out, _ := c.run("", "bot", "list", "Acme"); !strings.Contains(out, "/v2") || !strings.Contains(out, "/roll") || strings.Contains(out, "/echo") {
		t.Fatalf("bot list after update: %q", out)
	}
	for range 2 { // adding twice is fine
		if code, out, errs := c.run("", "bot", "add", "@helper", "#general"); code != 0 || !strings.Contains(out, "Added @helper") {
			t.Fatalf("bot add: %d %q %q", code, out, errs)
		}
	}
	if _, out, _ := c.run("", "ls", "-json"); !strings.Contains(out, `"username":"helper"`) {
		t.Fatalf("helper not in #general: %s", out)
	}

	// MCP over stdio, as alice.
	in := strings.Join([]string{
		`{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-06-18","capabilities":{},"clientInfo":{"name":"t","version":"1"}}}`,
		`{"jsonrpc":"2.0","method":"notifications/initialized"}`,
		`{"jsonrpc":"2.0","id":2,"method":"tools/list"}`,
		`{"jsonrpc":"2.0","id":3,"method":"tools/call","params":{"name":"send_message","arguments":{"conversation":"#general","text":"hello from mcp"}}}`,
		`{"jsonrpc":"2.0","id":4,"method":"tools/call","params":{"name":"read_messages","arguments":{"conversation":"#general"}}}`,
		`{"jsonrpc":"2.0","id":5,"method":"tools/call","params":{"name":"read_messages","arguments":{"conversation":"#nope"}}}`,
		`{"jsonrpc":"2.0","id":6,"method":"tools/call","params":{"name":"list_conversations","arguments":{}}}`,
		`{"jsonrpc":"2.0","id":7,"method":"bogus"}`,
		`{"jsonrpc":"2.0","id":8,"method":"tools/call","params":{"name":"search_messages","arguments":{"query":"mcp"}}}`,
	}, "\n") + "\n"
	code, out, errs = c.run(in, "mcp")
	if code != 0 {
		t.Fatalf("mcp: %d %s", code, errs)
	}
	lines := strings.Split(strings.TrimSpace(out), "\n")
	if len(lines) != 8 {
		t.Fatalf("want 8 responses (no reply to the notification), got %d:\n%s", len(lines), out)
	}
	type resp struct {
		ID     int
		Result struct {
			ProtocolVersion string
			Tools           []struct{ Name string }
			Content         []struct{ Text string }
			IsError         bool
		}
		Error *struct{ Code int }
	}
	rs := map[int]resp{}
	for _, l := range lines {
		var r resp
		if err := json.Unmarshal([]byte(l), &r); err != nil {
			t.Fatalf("bad line %q", l)
		}
		rs[r.ID] = r
	}
	if rs[1].Result.ProtocolVersion != "2025-06-18" {
		t.Errorf("initialize: %+v", rs[1])
	}
	if len(rs[2].Result.Tools) != 5 {
		t.Errorf("tools/list: %+v", rs[2].Result.Tools)
	}
	text := func(id int) string {
		if len(rs[id].Result.Content) == 0 {
			return ""
		}
		return rs[id].Result.Content[0].Text
	}
	if rs[3].Result.IsError || !strings.Contains(text(3), `"from":"@alice"`) {
		t.Errorf("send_message: %s", text(3))
	}
	if !strings.Contains(text(4), "hello from mcp") || !strings.Contains(text(4), `"conversation":"#general (Acme)"`) {
		t.Errorf("read_messages: %s", text(4))
	}
	if !rs[5].Result.IsError || !strings.Contains(text(5), "no channel #nope") {
		t.Errorf("tool error: %+v", rs[5])
	}
	if !strings.Contains(text(6), `"name":"#general (Acme)"`) {
		t.Errorf("list_conversations: %s", text(6))
	}
	if rs[7].Error == nil || rs[7].Error.Code != -32601 {
		t.Errorf("unknown method: %+v", rs[7])
	}
	if !strings.Contains(text(8), "hello from mcp") {
		t.Errorf("search_messages: %s", text(8))
	}

	if code, _, errs := c.run("", "bot", "delete", itoa(created.ID)); code != 0 {
		t.Fatalf("bot delete: %s", errs)
	}
}
