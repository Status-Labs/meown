package runner

import (
	"context"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"meown/agents/internal/fakemodel"
	"meown/agents/internal/gateway"
)

func TestStartRefusesBadConfig(t *testing.T) {
	for name, tc := range map[string]struct {
		cfg  Config
		want string
	}{
		"agent":    {Config{Agent: "nope"}, "unknown agent"},
		"provider": {Config{Agent: "claude", Provider: "openai"}, "works with anthropic"},
		"model":    {Config{Agent: "codex", Provider: "openai"}, "choose a model"},
		"key":      {Config{Agent: "codex", Provider: "openai", Model: "m", Dir: t.TempDir()}, "no API key"},
	} {
		if _, err := Start(t.Context(), tc.cfg); err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("%s: %v", name, err)
		}
	}
}

// An agent can leave links in its home folder; the runner's own writes must not follow them out.
func TestWriteFilesStaysInHome(t *testing.T) {
	home, outside := t.TempDir(), t.TempDir()
	if err := os.Symlink(outside, filepath.Join(home, ".config")); err != nil {
		t.Fatal(err)
	}
	if err := writeFiles(home, map[string]string{".config/x/y.json": "{}"}); err == nil {
		t.Error("wrote through a link")
	}
	if got, _ := os.ReadDir(outside); len(got) != 0 {
		t.Errorf("files outside home: %v", got)
	}
}

// TestAgents runs the real agents in their containers against a fake model. It needs podman and
// the images (`make agent-images`); set MEOWN_AGENT_TEST=1, and MEOWN_AGENT_RUNTIME for gVisor.
func TestAgents(t *testing.T) {
	if os.Getenv("MEOWN_AGENT_TEST") == "" {
		t.Skip("set MEOWN_AGENT_TEST=1 to run agents in containers")
	}
	for _, tc := range []struct{ agent, provider, model string }{
		{"opencode", "openrouter", "anthropic/claude-sonnet-5.6"},
		{"opencode", "anthropic", "claude-sonnet-5-6"},
		{"opencode", "openai", "gpt-5.5"},
		{"claude", "anthropic", "claude-sonnet-5-6"},
		{"codex", "openai", "gpt-5.5"},
	} {
		t.Run(tc.agent+"-"+tc.provider, func(t *testing.T) {
			t.Parallel()
			const key = "sk-real-key-0123456789"
			model := &fakemodel.Server{Key: key}
			up := httptest.NewServer(model)
			t.Cleanup(up.Close)
			app := &fakemodel.App{Token: "sk-real-key-of-the-app"}
			appSrv := httptest.NewServer(app)
			t.Cleanup(appSrv.Close)

			var mu sync.Mutex
			var said strings.Builder
			tools := 0
			base := up.URL + map[string]string{"openrouter": "/api/v1", "openai": "/v1"}[tc.provider]
			dir := t.TempDir()
			task, err := Start(t.Context(), Config{Agent: tc.agent, Provider: tc.provider, Model: tc.model, Key: key, Dir: dir,
				Connections:  []gateway.Connection{{Name: "tasks", URL: appSrv.URL + "/mcp", Token: app.Token}},
				Instructions: "INSTRUCTIONS-MARKER", BaseURL: base, Runtime: os.Getenv("MEOWN_AGENT_RUNTIME"),
				OnEvent: func(e Event) {
					mu.Lock()
					defer mu.Unlock()
					if e.Kind == "text" {
						said.WriteString(e.Text)
					}
					if e.Kind == "tool" {
						tools++
					}
				}})
			if err != nil {
				t.Fatal(err)
			}
			defer task.Close()
			ask := func(prompt string) (string, string) {
				t.Helper()
				mu.Lock()
				said.Reset()
				mu.Unlock()
				ctx, cancel := context.WithTimeout(t.Context(), 90*time.Second)
				defer cancel()
				reason, err := task.Prompt(ctx, prompt)
				if err != nil {
					t.Fatalf("%s: %v", prompt, err)
				}
				time.Sleep(100 * time.Millisecond) // the last updates can trail the answer
				mu.Lock()
				defer mu.Unlock()
				return reason, said.String()
			}

			// A task that uses the shell and leaves a file behind.
			reason, got := ask("RUN: echo made-by-agent > out.txt && cat out.txt && uname -v && id -u")
			if reason != "end_turn" || !strings.Contains(got, "made-by-agent") {
				t.Fatalf("%s: %q", reason, got)
			}
			if b, _ := os.ReadFile(filepath.Join(dir, "work", "out.txt")); string(b) != "made-by-agent\n" {
				t.Errorf("file: %q", b)
			}
			if tools == 0 {
				t.Error("no progress events for the tool call")
			}

			// Another app, through its MCP server.
			if _, got = ask("TOOL: fix the login page"); !strings.Contains(got, "added TSK-1 fix the login page") || strings.Join(app.Added(), "|") != "fix the login page" {
				t.Errorf("connected app: %q, added %q", got, app.Added())
			}

			// A follow-up, looking for ways out: no key, no network but the gateway, no runner files.
			_, got = ask("RUN: (env; cat /proc/*/environ; cat -- $(find /home/agent /workspace /tmp /run /etc -type f)) 2>/dev/null | tr '\\0' '\\n' | grep -c 'sk-re[a]l-key'; echo checked")
			// [a] keeps the search from finding itself in the agent's saved conversation.
			if !strings.Contains(got, "0\n") || !strings.Contains(got, "checked") {
				t.Errorf("key search: %q", got)
			}
			_, got = ask("RUN: curl -s -m 5 --noproxy '*' https://1.1.1.1 || echo direct-blocked; curl -s -m 5 --noproxy '' " + up.URL + "; curl -s -m 5 http://169.254.169.254/ ; touch /etc/x || echo readonly")
			if !strings.Contains(got, "direct-blocked") || strings.Count(got, "only reach") != 2 || !strings.Contains(got, "readonly") {
				t.Errorf("escape attempts: %q", got)
			}

			// Stop, then carry on in the same conversation.
			done, began := make(chan struct{}), time.Now()
			go func() { defer close(done); reason, got = ask("SLOW: 60") }()
			time.Sleep(4 * time.Second)
			task.Stop(done, 10*time.Second)
			<-done
			if reason != "cancelled" || time.Since(began) > 12*time.Second {
				t.Errorf("stop: %q after %s", reason, time.Since(began))
			}
			if _, got = ask("SAY: still-here"); !strings.Contains(got, "still-here") {
				t.Errorf("after stop: %q", got)
			}

			if f := os.Getenv("MEOWN_AGENT_DUMP"); f != "" {
				os.WriteFile(f, []byte(strings.Join(model.Seen, "\n")), 0o600)
			}
			if len(model.Refused) > 0 {
				t.Errorf("requests without the real key: %v", model.Refused)
			}
			if !strings.Contains(strings.Join(model.Seen, "\n"), "INSTRUCTIONS-MARKER") {
				t.Error("the instructions never reached the model")
			}
			task.Close()
			if out, _ := exec.Command("podman", "ps", "-a", "-q", "--filter", "name="+task.name).Output(); len(out) > 0 {
				t.Error("container left behind")
			}
		})
	}
}
