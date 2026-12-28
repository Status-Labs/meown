package gateway

import (
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
)

func start(t *testing.T, provider string, upstream http.HandlerFunc, conns ...Connection) *httptest.Server {
	t.Helper()
	up := httptest.NewServer(upstream)
	t.Cleanup(up.Close)
	p := Providers[provider]
	p.Base = up.URL + strings.TrimPrefix(p.Base, "https://"+mustHost(p.Base))
	g, err := New(p, "real-key", conns, true, slog.New(slog.DiscardHandler))
	if err != nil {
		t.Fatal(err)
	}
	s := httptest.NewServer(g)
	t.Cleanup(s.Close)
	return s
}

func mustHost(raw string) string { u, _ := url.Parse(raw); return u.Host }

func TestModelKeyIsAddedAndPlaceholderDropped(t *testing.T) {
	for provider, tc := range map[string]struct{ path, upstream, header, want string }{
		"openrouter": {"/chat/completions", "/api/v1/chat/completions", "Authorization", "Bearer real-key"},
		"openai":     {"/responses", "/v1/responses", "Authorization", "Bearer real-key"},
		"anthropic":  {"/v1/messages", "/v1/messages", "X-Api-Key", "real-key"},
	} {
		t.Run(provider, func(t *testing.T) {
			var got *http.Request
			s := start(t, provider, func(w http.ResponseWriter, r *http.Request) { got = r })
			req, _ := http.NewRequest("POST", s.URL+"/model"+tc.path+"?beta=true", strings.NewReader("{}"))
			req.Header.Set("Authorization", "Bearer placeholder")
			req.Header.Set("X-Api-Key", "placeholder")
			res, err := http.DefaultClient.Do(req)
			if err != nil || res.StatusCode != 200 {
				t.Fatal(res, err)
			}
			if got.URL.Path != tc.upstream || got.URL.RawQuery != "beta=true" || got.Header.Get(tc.header) != tc.want {
				t.Fatalf("upstream got %s %v", got.URL, got.Header)
			}
			for _, vs := range got.Header {
				if strings.Contains(strings.Join(vs, " "), "placeholder") {
					t.Fatalf("placeholder was passed on: %v", got.Header)
				}
			}
		})
	}
}

func TestModelPathsAreLimited(t *testing.T) {
	s := start(t, "openrouter", func(w http.ResponseWriter, r *http.Request) { t.Errorf("reached provider: %s", r.URL) })
	for _, path := range []string{"/keys", "/credits", "/chat/completions/../keys", "/chat/completions/%2e%2e/keys", "/models/../keys"} {
		req, _ := http.NewRequest("GET", s.URL, nil)
		req.URL.Opaque = "/model" + path // send it exactly as written
		res, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		if res.StatusCode != http.StatusForbidden {
			t.Errorf("%s: %s", path, res.Status)
		}
	}
}

func TestWebProxyRefusesPrivateAddresses(t *testing.T) {
	s := start(t, "openai", func(http.ResponseWriter, *http.Request) {})
	proxy, _ := url.Parse(s.URL)
	c := &http.Client{Transport: &http.Transport{Proxy: http.ProxyURL(proxy)}}
	for _, target := range []string{
		"http://127.0.0.1/", "http://localhost/", "http://10.0.0.1/", "http://169.254.169.254/metadata/v1/",
		"http://[::1]/", "http://[::ffff:127.0.0.1]/", "http://100.100.1.1/", "http://93.184.215.14:22/",
	} {
		res, err := c.Get(target)
		if err != nil {
			t.Fatal(target, err)
		}
		b, _ := io.ReadAll(res.Body)
		if res.StatusCode != http.StatusForbidden {
			t.Errorf("%s: %s %s", target, res.Status, b)
		}
	}
	for _, target := range []string{"https://127.0.0.1/", "https://192.168.1.1/", "https://example.com:22/"} {
		if _, err := c.Get(target); err == nil || !strings.Contains(err.Error(), "Forbidden") {
			t.Errorf("%s: %v", target, err)
		}
	}
}

func TestConnections(t *testing.T) {
	var got *http.Request
	app := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { got = r }))
	defer app.Close()
	s := start(t, "openai", func(http.ResponseWriter, *http.Request) {}, Connection{Name: "tasks", URL: app.URL + "/api/mcp?team=1", Token: "real-token"}, Connection{Name: "open", URL: app.URL + "/mcp", Token: ""})
	call := func(path string) int {
		got = nil
		req, _ := http.NewRequest("POST", s.URL, strings.NewReader("{}"))
		req.URL.Opaque = path
		req.Header.Set("Authorization", "Bearer from-the-agent")
		req.Header.Set("Mcp-Session-Id", "s1")
		res, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		return res.StatusCode
	}
	if s := call("/mcp/tasks?team=2"); s != 200 || got.URL.String() != "/api/mcp?team=1" || got.Header.Get("Authorization") != "Bearer real-token" || got.Header.Get("Mcp-Session-Id") != "s1" {
		t.Errorf("tasks: %d %+v", s, got)
	}
	if s := call("/mcp/open"); s != 200 || got.Header.Get("Authorization") != "" {
		t.Errorf("open: %d %+v", s, got)
	}
	for _, path := range []string{"/mcp/", "/mcp/other", "/mcp/tasks/admin", "/mcp/tasks/../../admin", "/mcp/tasks%2f..%2fadmin"} {
		if s := call(path); s != 404 || got != nil {
			t.Errorf("%s: %d, reached the app: %v", path, s, got != nil)
		}
	}
	// For real tasks, connections can't lead into the runner's own network.
	g, err := New(Providers["openai"], "k", []Connection{{Name: "local", URL: "https://127.0.0.1/mcp", Token: "t"}}, false, slog.New(slog.DiscardHandler))
	if err != nil {
		t.Fatal(err)
	}
	w := httptest.NewRecorder()
	g.ServeHTTP(w, httptest.NewRequest("POST", "/mcp/local", strings.NewReader("{}")))
	if w.Code != http.StatusForbidden {
		t.Errorf("private address: %d", w.Code)
	}
	if _, err := New(Providers["openai"], "k", []Connection{{Name: "plain", URL: "http://example.com/mcp", Token: "t"}}, false, slog.New(slog.DiscardHandler)); err == nil {
		t.Error("a token could be sent unencrypted")
	}
}
