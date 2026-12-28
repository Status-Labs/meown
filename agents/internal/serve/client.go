package serve

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"strings"
	"time"

	"meown/agents/internal/gateway"
)

// errGone means the task isn't ours any more: it ended, or the agent was removed.
var errGone = errors.New("the task has ended")

// meown talks to a Meown server's runner API.
type meown struct {
	base, token, runner string
	mcp                 string // the server's own tools
	http                *http.Client
}

func newMeown(base, token, runner string) (*meown, error) {
	u, err := url.Parse(strings.TrimSuffix(base, "/"))
	if err != nil || u.Host == "" {
		return nil, errors.New("MEOWN_URL must be the server's address, like https://chat.example.com")
	}
	// API keys come with tasks, so they mustn't cross a network unencrypted.
	ip := net.ParseIP(u.Hostname())
	if local := u.Hostname() == "localhost" || ip != nil && ip.IsLoopback(); u.Scheme != "https" && !(u.Scheme == "http" && local) {
		return nil, errors.New("MEOWN_URL must be https:// unless the server is on this machine")
	}
	if token == "" {
		return nil, errors.New("set MEOWN_RUNNER_TOKEN to the server's runner token")
	}
	return &meown{base: u.String() + "/api/v1/runner", mcp: u.String() + "/api/v1/mcp", token: token, runner: runner, http: &http.Client{
		Timeout:       45 * time.Second,
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}}, nil
}

type input struct {
	ID   int64  `json:"id"`
	From string `json:"from"`
	Text string `json:"text"`
}

type task struct {
	ID               int64                `json:"id"`
	BotID            int64                `json:"bot_id"`
	ConversationID   int64                `json:"conversation_id"`
	Username         string               `json:"username"`
	Agent            string               `json:"agent"`
	Provider         string               `json:"provider"`
	Model            string               `json:"model"`
	Instructions     string               `json:"instructions"`
	TimeLimitMinutes int                  `json:"time_limit_minutes"`
	APIKey           string               `json:"api_key"`
	Context          string               `json:"context"`
	Inputs           []input              `json:"inputs"`
	Connections      []gateway.Connection `json:"connections"`
	// TasksToken opens Meown's own tools, for projects and tasks. Empty if the agent has no project.
	TasksToken string `json:"tasks_token"`
}

type obj = map[string]any

// post sends a request once. ok is false for an empty (204) answer.
func (m *meown) post(ctx context.Context, path string, body obj, out any) (ok bool, retry bool, err error) {
	body["runner"] = m.runner
	b, _ := json.Marshal(body)
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, m.base+path, bytes.NewReader(b))
	if err != nil {
		return false, false, err
	}
	req.Header.Set("Authorization", "Bearer "+m.token)
	req.Header.Set("Content-Type", "application/json")
	res, err := m.http.Do(req)
	if err != nil {
		return false, true, err
	}
	defer res.Body.Close()
	switch {
	case res.StatusCode == http.StatusNoContent:
		return false, false, nil
	case res.StatusCode == http.StatusOK:
		return true, false, json.NewDecoder(res.Body).Decode(out)
	case res.StatusCode == http.StatusGone:
		return false, false, errGone
	}
	msg, _ := io.ReadAll(io.LimitReader(res.Body, 300))
	return false, res.StatusCode >= 500, fmt.Errorf("Meown answered %s: %s", res.Status, bytes.TrimSpace(msg))
}

// must is post, retried for a while so a restart of the Meown server doesn't lose anything.
func (m *meown) must(ctx context.Context, path string, body obj, out any) error {
	ctx, cancel := context.WithTimeout(ctx, 80*time.Second)
	defer cancel()
	for wait := time.Second; ; wait = min(2*wait, 10*time.Second) {
		_, retry, err := m.post(ctx, path, body, out)
		if err == nil || !retry {
			return err
		}
		select {
		case <-ctx.Done():
			return err
		case <-time.After(wait):
		}
	}
}

func (m *meown) claim(ctx context.Context) (t task, ok bool, err error) {
	ok, _, err = m.post(ctx, "/claim", obj{}, &t)
	return t, ok, err
}
