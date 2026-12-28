// Package gateway is an agent container's only way out. Each task has its own gateway on its own
// unix socket, and it does three things:
//
//   - requests to /model/... go to the task's model provider, with the real API key added here,
//     so the key never enters the container;
//   - requests to /mcp/<name> go to that connection's MCP server, with its token added the same way;
//   - everything else is an ordinary web proxy that only reaches public addresses.
package gateway

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/http/httputil"
	"net/netip"
	"net/url"
	"strings"
	"syscall"
	"time"
)

// Provider is a model API. Only the listed paths can be used with the key: enough to run models,
// not to manage the account the key belongs to.
type Provider struct {
	Name string
	Base string // the provider's URL; agents see it as http://127.0.0.1:<port>/model
	auth func(h http.Header, key string)
	post []string
	get  []string
}

func bearer(h http.Header, key string) { h.Set("Authorization", "Bearer "+key) }

var Providers = map[string]Provider{
	"openrouter": {Name: "openrouter", Base: "https://openrouter.ai/api/v1", auth: bearer,
		post: []string{"/chat/completions", "/responses"}, get: []string{"/models"}},
	"openai": {Name: "openai", Base: "https://api.openai.com/v1", auth: bearer,
		post: []string{"/responses", "/responses/compact", "/chat/completions"}, get: []string{"/models"}},
	"anthropic": {Name: "anthropic", Base: "https://api.anthropic.com",
		auth: func(h http.Header, key string) { h.Set("X-Api-Key", key) },
		post: []string{"/v1/messages", "/v1/messages/count_tokens"}, get: []string{"/v1/models"}},
}

func (p Provider) allows(method, path string) bool {
	list := p.get
	if method == http.MethodPost {
		list = p.post
	} else if method != http.MethodGet {
		return false
	}
	for _, a := range list {
		if path == a {
			return true
		}
	}
	return false
}

// Connection is another app's MCP server that the agent may use.
type Connection struct {
	Name  string `json:"name"`
	URL   string `json:"url"`
	Token string `json:"token"` // empty if it needs none
	// Own marks the Meown server the runner works for, which may be on this machine or network.
	Own bool `json:"-"`
}

type Gateway struct {
	provider Provider
	log      *slog.Logger
	model    *httputil.ReverseProxy
	apps     map[string]http.Handler
	web      *http.Transport
	dial     func(ctx context.Context, network, addr string) (net.Conn, error)
}

// New makes a gateway for one task. private lets connections use private addresses, for tests.
func New(p Provider, key string, conns []Connection, private bool, log *slog.Logger) (*Gateway, error) {
	base, err := url.Parse(p.Base)
	if err != nil {
		return nil, err
	}
	if key == "" {
		return nil, errors.New("no API key for " + p.Name)
	}
	d := &net.Dialer{Timeout: 15 * time.Second, Control: publicOnly}
	g := &Gateway{provider: p, log: log, dial: d.DialContext}
	g.web = &http.Transport{DialContext: d.DialContext, IdleConnTimeout: 90 * time.Second, TLSHandshakeTimeout: 15 * time.Second}
	g.apps = map[string]http.Handler{}
	for _, c := range conns {
		h, err := g.app(c, private || c.Own)
		if err != nil {
			return nil, err
		}
		g.apps[c.Name] = h
	}
	g.model = &httputil.ReverseProxy{
		FlushInterval: -1, // models stream their answers
		Rewrite: func(r *httputil.ProxyRequest) {
			r.Out.URL.Scheme, r.Out.URL.Host, r.Out.Host = base.Scheme, base.Host, base.Host
			r.Out.URL.Path = strings.TrimSuffix(base.Path, "/") + strings.TrimPrefix(r.In.URL.Path, "/model")
			r.Out.URL.RawPath = ""
			// Whatever the agent sent as credentials is a placeholder.
			for _, h := range []string{"Authorization", "X-Api-Key", "Cookie", "Proxy-Authorization"} {
				r.Out.Header.Del(h)
			}
			p.auth(r.Out.Header, key)
		},
		ErrorHandler: func(w http.ResponseWriter, r *http.Request, err error) {
			if r.Context().Err() == nil {
				log.Warn("model request failed", "provider", p.Name, "err", err)
			}
			http.Error(w, "the model provider couldn't be reached", http.StatusBadGateway)
		},
	}
	return g, nil
}

// app forwards to one connection. Only its exact address can be used: MCP needs no other, and the
// token may open more of the app than that.
func (g *Gateway) app(c Connection, private bool) (http.Handler, error) {
	to, err := url.Parse(c.URL)
	if err != nil || to.Host == "" || to.Scheme != "https" && !private {
		return nil, fmt.Errorf("%s needs an https:// address", c.Name)
	}
	tr := g.web
	if private {
		tr = &http.Transport{}
	}
	return &httputil.ReverseProxy{
		Transport:     tr,
		FlushInterval: -1, // answers can be event streams
		Rewrite: func(r *httputil.ProxyRequest) {
			u := *to
			r.Out.URL, r.Out.Host = &u, to.Host
			for _, h := range []string{"Authorization", "X-Api-Key", "Cookie", "Proxy-Authorization"} {
				r.Out.Header.Del(h)
			}
			if c.Token != "" {
				bearer(r.Out.Header, c.Token)
			}
		},
		ErrorHandler: func(w http.ResponseWriter, r *http.Request, err error) {
			if r.Context().Err() == nil {
				g.log.Warn("connection failed", "name", c.Name, "err", err)
			}
			g.refuse(w, c.Name, err)
		},
	}, nil
}

func (g *Gateway) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	switch {
	case r.Method == http.MethodConnect:
		g.connect(w, r)
	case r.URL.IsAbs():
		g.forward(w, r)
	case strings.HasPrefix(r.URL.Path, "/model/"):
		path := strings.TrimPrefix(r.URL.Path, "/model")
		if !g.provider.allows(r.Method, path) {
			g.log.Info("model path refused", "method", r.Method, "path", path)
			http.Error(w, "agents can't use this part of the provider's API", http.StatusForbidden)
			return
		}
		g.model.ServeHTTP(w, r)
	case strings.HasPrefix(r.URL.Path, "/mcp/"):
		if h := g.apps[strings.TrimPrefix(r.URL.Path, "/mcp/")]; h != nil {
			h.ServeHTTP(w, r)
			return
		}
		http.NotFound(w, r)
	default:
		http.NotFound(w, r)
	}
}

// connect tunnels HTTPS to a public site.
func (g *Gateway) connect(w http.ResponseWriter, r *http.Request) {
	if _, port, err := net.SplitHostPort(r.Host); err != nil || port != "443" {
		http.Error(w, "agents can only reach web ports", http.StatusForbidden)
		return
	}
	up, err := g.dial(r.Context(), "tcp", r.Host)
	if err != nil {
		g.refuse(w, r.Host, err)
		return
	}
	defer up.Close()
	hj, ok := w.(http.Hijacker)
	if !ok {
		http.Error(w, "can't tunnel", http.StatusInternalServerError)
		return
	}
	c, buf, err := hj.Hijack()
	if err != nil {
		return
	}
	defer c.Close()
	if _, err := io.WriteString(c, "HTTP/1.1 200 Connection Established\r\n\r\n"); err != nil {
		return
	}
	done := make(chan struct{}, 2)
	go func() { io.Copy(up, buf); closeWrite(up); done <- struct{}{} }()
	go func() { io.Copy(c, up); closeWrite(c); done <- struct{}{} }()
	<-done
	<-done
}

func closeWrite(c net.Conn) {
	if w, ok := c.(interface{ CloseWrite() error }); ok {
		w.CloseWrite()
	}
}

// forward proxies a plain http:// request to a public site.
func (g *Gateway) forward(w http.ResponseWriter, r *http.Request) {
	if p := r.URL.Port(); r.URL.Scheme != "http" || (p != "" && p != "80") {
		http.Error(w, "agents can only reach web ports", http.StatusForbidden)
		return
	}
	(&httputil.ReverseProxy{
		Transport:     g.web,
		FlushInterval: -1,
		Rewrite:       func(r *httputil.ProxyRequest) { r.Out.Header.Del("Proxy-Authorization") },
		ErrorHandler:  func(w http.ResponseWriter, r *http.Request, err error) { g.refuse(w, r.URL.Host, err) },
	}).ServeHTTP(w, r)
}

func (g *Gateway) refuse(w http.ResponseWriter, host string, err error) {
	if errors.Is(err, errPrivate) {
		g.log.Info("private address refused", "host", host)
		http.Error(w, "agents can only reach public addresses", http.StatusForbidden)
		return
	}
	http.Error(w, "couldn't reach "+host, http.StatusBadGateway)
}

var errPrivate = errors.New("address isn't public")

var notPublic = func() (out []netip.Prefix) {
	for _, s := range []string{
		"0.0.0.0/8", "100.64.0.0/10", "192.0.0.0/24", "192.0.2.0/24", "198.18.0.0/15", "198.51.100.0/24",
		"203.0.113.0/24", "240.0.0.0/4", "64:ff9b::/96", "64:ff9b:1::/48", "2001:db8::/32", "2002::/16",
	} {
		out = append(out, netip.MustParsePrefix(s))
	}
	return out
}()

// publicOnly runs on the resolved address just before connecting, so a hostname that points at
// a private address (or changes to one) is refused too.
func publicOnly(_, address string, _ syscall.RawConn) error {
	ap, err := netip.ParseAddrPort(address)
	if err != nil {
		return err
	}
	ip := ap.Addr().Unmap()
	if !ip.IsGlobalUnicast() || ip.IsPrivate() {
		return fmt.Errorf("%w: %s", errPrivate, ip)
	}
	for _, p := range notPublic {
		if p.Contains(ip) {
			return fmt.Errorf("%w: %s", errPrivate, ip)
		}
	}
	return nil
}
