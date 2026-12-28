// Package runner runs an AI agent's task in a container and talks to it over the Agent Client
// Protocol (ACP). The container has no network and no API key; see package gateway.
package runner

import (
	"bytes"
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"time"

	acp "github.com/coder/acp-go-sdk"

	"meown/agents/internal/gateway"
)

type Config struct {
	Agent        string
	Provider     string
	Model        string
	Key          string // the provider's API key; stays in this process
	Instructions string
	Connections  []gateway.Connection // other apps it can use; their tokens stay here too
	Dir          string               // the task's folder: its files and the agent's home, kept afterwards

	Podman  string // default "podman"
	Runtime string // OCI runtime, such as a path to runsc; empty: podman's default
	Image   string // overrides the agent's image
	Memory  string // default "2g"
	CPUs    string // default "1"
	Cgroups bool   // enforce the limits with a cgroup per task, for rootless gVisor; see cgroup
	Label   string // marks the container, for RemoveLeftovers

	BaseURL string // overrides the provider's address, for tests
	Log     *slog.Logger
	OnEvent func(Event)
}

// Event is something to show while the agent works.
type Event struct {
	Kind   string // "text" (part of the answer), "thought", "tool" or "plan"
	ID     string // tool calls: updates carry the same ID
	Text   string
	Status string // tool calls: pending, in_progress, completed or failed
	Input  string // tool calls: what the tool was given, such as a command; empty if unchanged
	Output string // tool calls: all it has answered so far; empty if unchanged
}

// Task is a running agent and its conversation.
type Task struct {
	cfg     Config
	name    string
	sockDir string
	cmd     *exec.Cmd
	stderr  *tail
	server  *http.Server
	conn    *acp.ClientSideConnection
	session acp.SessionId
	preface string // instructions to send with the first prompt, if the agent has no other way
	exited  chan struct{}
	close   sync.Once
	cgroup  *cgroup // nil if podman sets the limits

	mu       sync.Mutex
	stopping bool
}

// Start launches the agent and opens a session, ready for Prompt.
func Start(ctx context.Context, cfg Config) (*Task, error) {
	agent, ok := Agents[cfg.Agent]
	if !ok {
		return nil, fmt.Errorf("unknown agent %q", cfg.Agent)
	}
	if !agent.supports(cfg.Provider) {
		return nil, fmt.Errorf("%s works with %s, not %q", cfg.Agent, strings.Join(agent.Providers, ", "), cfg.Provider)
	}
	if cfg.Model == "" {
		return nil, errors.New("choose a model")
	}
	cfg.Podman, cfg.Memory, cfg.CPUs = or(cfg.Podman, "podman"), or(cfg.Memory, "2g"), or(cfg.CPUs, "1")
	cfg.Image = or(cfg.Image, agent.Image)
	if cfg.Log == nil {
		cfg.Log = slog.New(slog.DiscardHandler)
	}
	if cfg.OnEvent == nil {
		cfg.OnEvent = func(Event) {}
	}
	dir, err := filepath.Abs(cfg.Dir)
	if err != nil {
		return nil, err
	}
	cfg.Dir = dir
	work, home := filepath.Join(dir, "work"), filepath.Join(dir, "home")
	for _, d := range []string{work, home} {
		if err := os.MkdirAll(d, 0o700); err != nil {
			return nil, err
		}
	}
	var apps []string
	for _, c := range cfg.Connections {
		apps = append(apps, c.Name)
	}
	if agent.files != nil {
		if err := writeFiles(home, agent.files(cfg.Provider, cfg.Model, apps)); err != nil {
			return nil, err
		}
	}

	t := &Task{cfg: cfg, name: "meown-task-" + strings.ToLower(rand.Text()[:12]), stderr: &tail{max: 8 << 10}, exited: make(chan struct{})}
	started := false
	defer func() {
		if !started {
			t.Close()
		}
	}()
	if err := t.serveGateway(); err != nil {
		return nil, err
	}

	env := map[string]string{
		"HOME":               "/home/agent",
		"MEOWN_BRIDGE_PORT":  bridgePort,
		"HTTP_PROXY":         bridge,
		"HTTPS_PROXY":        bridge,
		"http_proxy":         bridge,
		"https_proxy":        bridge,
		"NO_PROXY":           "127.0.0.1,localhost",
		"no_proxy":           "127.0.0.1,localhost",
		"NODE_USE_ENV_PROXY": "1",
	}
	if agent.env != nil {
		for k, v := range agent.env(cfg.Provider, cfg.Model) {
			env[k] = v
		}
	}
	t.cmd = exec.Command(cfg.Podman, t.podmanArgs(work, home, env, agent.Command)...)
	t.cmd.Stderr = t.stderr
	if cfg.Cgroups {
		if t.cgroup, err = newCgroup(t.name, cfg.Memory, cfg.CPUs); err != nil {
			return nil, err
		}
		attr, dir, err := t.cgroup.attach()
		if err != nil {
			return nil, err
		}
		defer dir.Close()
		t.cmd.SysProcAttr = attr
	}
	in, err := t.cmd.StdinPipe()
	if err != nil {
		return nil, err
	}
	out, err := t.cmd.StdoutPipe()
	if err != nil {
		return nil, err
	}
	if err := t.cmd.Start(); err != nil {
		return nil, err
	}
	pr, pw := io.Pipe()
	go func() {
		_, err := io.Copy(pw, out)
		t.cmd.Wait()
		pw.CloseWithError(errors.Join(err, io.EOF))
		close(t.exited)
	}()
	t.conn = acp.NewClientSideConnection(&client{t: t}, in, pr)
	t.conn.SetLogger(cfg.Log)
	if err := t.open(ctx); err != nil {
		return nil, t.explain(err)
	}
	started = true
	return t, nil
}

func (t *Task) podmanArgs(work, home string, env map[string]string, command []string) []string {
	var args []string
	if t.cfg.Runtime != "" {
		args = append(args, "--runtime", t.cfg.Runtime)
	}
	if t.cfg.Cgroups {
		args = append(args, "--cgroup-manager=cgroupfs")
	}
	args = append(args, "run", "--rm", "-i", "--name", t.name, "--label", "meown-task="+t.cfg.Label, "--pull=never",
		"--log-driver=none", // or podman copies the whole conversation to the system's log
		"--network=none", "--read-only", "--tmpfs", "/tmp:rw,size=512m,mode=1777",
		"--cap-drop=all", "--security-opt=no-new-privileges",
		"--userns=keep-id:uid=1000,gid=1000", "--user", "1000:1000",
		"-v", work+":/workspace", "-v", home+":/home/agent", "-v", t.sockDir+":/run/meown:ro", "-w", "/workspace")
	if t.cfg.Cgroups {
		args = append(args, "--cgroups=disabled") // so everything stays in the task's own
	} else {
		args = append(args, "--memory", t.cfg.Memory, "--memory-swap", t.cfg.Memory, "--cpus", t.cfg.CPUs, "--pids-limit", "512")
	}
	for k, v := range env {
		args = append(args, "-e", k+"="+v)
	}
	return append(append(args, t.cfg.Image), command...)
}

// serveGateway starts the task's own gateway. The socket is the task's identity: only this
// container can reach it, so agents need no credentials.
func (t *Task) serveGateway() error {
	p, ok := gateway.Providers[t.cfg.Provider]
	if !ok {
		return fmt.Errorf("unknown provider %q", t.cfg.Provider)
	}
	p.Base = or(t.cfg.BaseURL, p.Base)
	g, err := gateway.New(p, t.cfg.Key, t.cfg.Connections, t.cfg.BaseURL != "", t.cfg.Log)
	if err != nil {
		return err
	}
	// Socket paths can be at most about 100 characters, so not under the task's folder.
	if t.sockDir, err = os.MkdirTemp("", "meown-gw-"); err != nil {
		return err
	}
	l, err := net.Listen("unix", filepath.Join(t.sockDir, "gateway.sock"))
	if err != nil {
		return err
	}
	t.server = &http.Server{Handler: g, ReadHeaderTimeout: 30 * time.Second}
	go t.server.Serve(l)
	return nil
}

func (t *Task) open(ctx context.Context) error {
	ctx, cancel := context.WithTimeout(ctx, 2*time.Minute)
	defer cancel()
	init, err := t.conn.Initialize(ctx, acp.InitializeRequest{
		ProtocolVersion: acp.ProtocolVersionNumber,
		ClientInfo:      &acp.Implementation{Name: "meown-runner", Version: "0.1"},
	})
	if err != nil {
		return fmt.Errorf("start agent: %w", err)
	}
	if init.ProtocolVersion != acp.ProtocolVersionNumber {
		return fmt.Errorf("the agent speaks ACP version %d, not %d", init.ProtocolVersion, acp.ProtocolVersionNumber)
	}
	req := acp.NewSessionRequest{Cwd: "/workspace", McpServers: []acp.McpServer{}}
	if !Agents[t.cfg.Agent].appsInFiles {
		for _, c := range t.cfg.Connections {
			req.McpServers = append(req.McpServers, acp.McpServer{Http: &acp.McpServerHttpInline{Type: "http", Name: c.Name, Url: appURL(c.Name), Headers: []acp.HttpHeader{}}})
		}
	}
	if s := t.cfg.Instructions; s != "" {
		if init.AgentCapabilities.SessionCapabilities.SystemPrompt != nil {
			req.SystemPrompt = &acp.SystemPrompt{Mode: acp.SystemPromptModeAppend, Content: []acp.ContentBlock{acp.TextBlock(s)}}
		} else {
			t.preface = "Your standing instructions:\n" + s + "\n\nThe task:\n"
		}
	}
	s, err := t.conn.NewSession(ctx, req)
	if err != nil {
		return fmt.Errorf("open session: %w", err)
	}
	t.session = s.SessionId
	return nil
}

// Prompt sends a message and waits until the agent has finished with it. It returns why the
// agent stopped: "end_turn" when done, "cancelled" after Stop. Send one at a time.
func (t *Task) Prompt(ctx context.Context, text string) (string, error) {
	t.mu.Lock()
	t.stopping = false
	t.mu.Unlock()
	text, t.preface = t.preface+text, ""
	res, err := t.conn.Prompt(ctx, acp.PromptRequest{SessionId: t.session, Prompt: []acp.ContentBlock{acp.TextBlock(text)}})
	if err != nil {
		if t.isStopping() {
			return string(acp.StopReasonCancelled), nil
		}
		return "", t.explain(err)
	}
	return string(res.StopReason), nil
}

// Stop asks the agent to stop what it's doing. The conversation stays open for another Prompt.
// An agent that hasn't stopped after grace is ended with Close.
func (t *Task) Stop(done <-chan struct{}, grace time.Duration) {
	t.mu.Lock()
	t.stopping = true
	t.mu.Unlock()
	ctx, cancel := context.WithTimeout(context.Background(), grace)
	defer cancel()
	t.conn.Cancel(ctx, acp.CancelNotification{SessionId: t.session})
	select {
	case <-done:
	case <-t.exited:
	case <-ctx.Done():
		t.cfg.Log.Warn("agent ignored stop; ending it", "task", t.name)
		t.Close()
	}
}

func (t *Task) isStopping() bool {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.stopping
}

// Close ends the agent and removes its container. The task's folder stays.
func (t *Task) Close() {
	t.close.Do(func() {
		if t.cmd != nil && t.cmd.Process != nil {
			ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
			defer cancel()
			exec.CommandContext(ctx, t.cfg.Podman, "rm", "--force", "--ignore", "--time", "2", t.name).Run()
			select {
			case <-t.exited:
			case <-time.After(5 * time.Second):
				t.cmd.Process.Kill()
			}
		}
		if t.cgroup != nil {
			if err := t.cgroup.remove(); err != nil {
				t.cfg.Log.Warn("can't remove the task's cgroup", "task", t.name, "err", err)
			}
		}
		if t.server != nil {
			t.server.Close()
		}
		if t.sockDir != "" {
			os.RemoveAll(t.sockDir)
		}
	})
}

// RemoveLeftovers removes containers with a label, left by a runner that was killed.
func RemoveLeftovers(ctx context.Context, podman, label string) error {
	podman = or(podman, "podman")
	out, err := exec.CommandContext(ctx, podman, "ps", "--all", "--quiet", "--filter", "label=meown-task="+label).Output()
	if err != nil {
		return fmt.Errorf("list containers: %w", err)
	}
	for _, id := range strings.Fields(string(out)) {
		if err := exec.CommandContext(ctx, podman, "rm", "--force", "--time", "2", id).Run(); err != nil {
			return fmt.Errorf("remove container %s: %w", id, err)
		}
	}
	return nil
}

// explain adds the end of the agent's error output, which usually says what went wrong.
func (t *Task) explain(err error) error {
	select {
	case <-t.exited:
	case <-time.After(200 * time.Millisecond):
	}
	if t.cgroup != nil && t.cgroup.outOfMemory() {
		return fmt.Errorf("the task needed more than its %s of memory", t.cfg.Memory)
	}
	if s := strings.TrimSpace(t.stderr.String()); s != "" {
		return fmt.Errorf("%w\nagent output:\n%s", err, s)
	}
	return err
}

// writeFiles writes config below the agent's home. The agent controls that folder between runs,
// so it's opened as a root: a link it leaves there can't redirect a write to somewhere else.
func writeFiles(home string, files map[string]string) error {
	root, err := os.OpenRoot(home)
	if err != nil {
		return err
	}
	defer root.Close()
	for path, body := range files {
		if err := root.MkdirAll(filepath.Dir(path), 0o700); err != nil {
			return err
		}
		if err := root.WriteFile(path, []byte(body), 0o600); err != nil {
			return err
		}
	}
	return nil
}

func or(v, def string) string {
	if v == "" {
		return def
	}
	return v
}

// tail keeps the last max bytes written to it.
type tail struct {
	mu  sync.Mutex
	max int
	b   []byte
}

func (t *tail) Write(p []byte) (int, error) {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.b = append(t.b, p...)
	if over := len(t.b) - t.max; over > 0 {
		t.b = bytes.Clone(t.b[over:])
	}
	return len(p), nil
}

func (t *tail) String() string {
	t.mu.Lock()
	defer t.mu.Unlock()
	return string(t.b)
}
