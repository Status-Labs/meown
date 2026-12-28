package serve

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"meown/agents/internal/runner"
)

// fakeMeown hands out one task and records what the runner reports.
type fakeMeown struct {
	mu       sync.Mutex
	claimed  bool
	stop     bool
	gone     bool
	flaky    int     // answer this many requests with 503 first
	followUp []input // arrive before the first finish
	answers  []string
	steps    map[float64]string // by seq
	finish   map[string]any
	ended    chan struct{}
}

func (f *fakeMeown) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	defer f.mu.Unlock()
	var body map[string]any
	json.NewDecoder(r.Body).Decode(&body)
	reply := func(v any) { json.NewEncoder(w).Encode(v) }
	after, _ := body["after"].(float64)
	var more []input
	for _, in := range f.followUp {
		if float64(in.ID) > after {
			more = append(more, in)
		}
	}
	switch op := r.URL.Path[strings.LastIndex(r.URL.Path, "/")+1:]; {
	case r.Header.Get("Authorization") != "Bearer tok":
		w.WriteHeader(401)
	case op == "claim" && f.claimed:
		f.mu.Unlock()
		select {
		case <-r.Context().Done():
		case <-time.After(50 * time.Millisecond):
		}
		f.mu.Lock()
		w.WriteHeader(204)
	case op == "claim":
		f.claimed = true
		reply(task{ID: 7, BotID: 1, ConversationID: 2, Username: "helper", TimeLimitMinutes: 1, APIKey: "k", Context: "@ann: earlier",
			Inputs: []input{{ID: 1, From: "ann", Text: "count"}}})
	case f.gone || f.finish != nil:
		w.WriteHeader(410)
	case f.flaky > 0:
		f.flaky--
		w.WriteHeader(503)
	case op == "sync":
		steps, _ := body["steps"].([]any)
		for _, s := range steps {
			m := s.(map[string]any)
			if f.steps == nil {
				f.steps = map[float64]string{}
			}
			f.steps[m["seq"].(float64)] = m["kind"].(string) + ":" + m["title"].(string) + m["output"].(string)
		}
		reply(obj{"stop": f.stop, "inputs": more})
	case op == "answer":
		f.answers = append(f.answers, body["text"].(string))
		w.WriteHeader(204)
	case op == "finish":
		if body["state"] == "done" && len(more) > 0 {
			reply(obj{"finished": false})
			return
		}
		f.finish = body
		close(f.ended)
		reply(obj{"finished": true})
	}
}

type fakeAgent struct {
	emit    func(runner.Event)
	prompts []string
	block   bool
	stopped chan struct{}
	closed  chan struct{}
}

func (a *fakeAgent) Prompt(_ context.Context, text string) (string, error) {
	a.prompts = append(a.prompts, text)
	a.emit(runner.Event{Kind: "text", Text: "Let me look."})
	a.emit(runner.Event{Kind: "tool", ID: "1", Text: "ls", Status: "completed"})
	if a.block {
		<-a.stopped
		return "cancelled", nil
	}
	a.emit(runner.Event{Kind: "text", Text: "It's "})
	a.emit(runner.Event{Kind: "text", Text: "42"})
	return "end_turn", nil
}
func (a *fakeAgent) Stop(done <-chan struct{}, _ time.Duration) { close(a.stopped); <-done }
func (a *fakeAgent) Close()                                     { close(a.closed) }

func start(t *testing.T, f *fakeMeown, a *fakeAgent, startErr error) (shutdown func()) {
	t.Helper()
	f.ended, a.stopped, a.closed = make(chan struct{}), make(chan struct{}), make(chan struct{})
	srv := httptest.NewServer(f)
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() {
		done <- Run(ctx, Options{URL: srv.URL, Token: "tok", Dir: t.TempDir(), Max: 1, Agent: runner.Config{Log: slog.New(slog.DiscardHandler)},
			report: 10 * time.Millisecond,
			start: func(_ context.Context, c runner.Config) (agent, error) {
				a.emit = c.OnEvent
				return a, startErr
			}})
	}()
	shutdown = sync.OnceFunc(func() {
		cancel()
		if err := <-done; err != nil {
			t.Error(err)
		}
		srv.Close()
	})
	t.Cleanup(shutdown)
	return shutdown
}

func wait(t *testing.T, c <-chan struct{}) {
	t.Helper()
	select {
	case <-c:
	case <-time.After(10 * time.Second):
		t.Fatal("timed out")
	}
}

func TestAnswersAndFollowUps(t *testing.T) {
	f, a := &fakeMeown{followUp: []input{{ID: 2, From: "bob", Text: "and sort"}}, flaky: 1}, &fakeAgent{}
	start(t, f, a, nil)
	wait(t, f.ended)
	if strings.Join(f.answers, "|") != "It's 42|It's 42" || f.finish["state"] != "done" || f.finish["after"] != 2.0 {
		t.Errorf("answers %q, finish %v", f.answers, f.finish)
	}
	// All steps are there before the task ends.
	if len(f.steps) != 6 || f.steps[1] != "text:Let me look." || f.steps[2] != "tool:ls" || f.steps[6] != "text:It's 42" {
		t.Errorf("steps %v", f.steps)
	}
	if len(a.prompts) != 2 || !strings.Contains(a.prompts[0], "@ann: earlier") || !strings.HasSuffix(a.prompts[0], "@ann: count\n") || a.prompts[1] != "@bob: and sort\n" {
		t.Errorf("prompts %q", a.prompts)
	}
}

func TestStop(t *testing.T) {
	f, a := &fakeMeown{stop: true}, &fakeAgent{block: true}
	start(t, f, a, nil)
	wait(t, f.ended)
	wait(t, a.closed)
	if f.finish["state"] != "stopped" || f.finish["error"] != nil {
		t.Errorf("finish %v", f.finish)
	}
}

func TestTaskGone(t *testing.T) {
	f, a := &fakeMeown{gone: true}, &fakeAgent{block: true}
	start(t, f, a, nil)
	wait(t, a.closed)
	if f.finish != nil || f.answers != nil {
		t.Errorf("reported on a task that's gone: %v %v", f.finish, f.answers)
	}
}

func TestShutdownAndStartFailure(t *testing.T) {
	f, a := &fakeMeown{}, &fakeAgent{block: true}
	shutdown := start(t, f, a, nil)
	time.Sleep(200 * time.Millisecond)
	shutdown()
	if f.finish["state"] != "failed" || !strings.Contains(f.finish["error"].(string), "shutting down") {
		t.Errorf("shutdown: %v", f.finish)
	}
	f = &fakeMeown{}
	start(t, f, &fakeAgent{}, errors.New("no image\nagent output: secrets"))
	wait(t, f.ended)
	if f.finish["error"] != "couldn't start the agent: no image" {
		t.Errorf("start failure: %v", f.finish)
	}
}

func TestServerAddress(t *testing.T) {
	for u, ok := range map[string]bool{"https://chat.example.com": true, "http://127.0.0.1:8080/": true, "http://localhost:1": true,
		"http://chat.example.com": false, "chat.example.com": false, "": false} {
		if _, err := newMeown(u, "t", "r"); (err == nil) != ok {
			t.Errorf("%q: %v", u, err)
		}
	}
}
