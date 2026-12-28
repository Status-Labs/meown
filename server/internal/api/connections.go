package api

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"time"

	"meown/server/internal/store"
)

// Connections let an agent use other apps through their MCP servers (Streamable HTTP). The token
// is kept like the agent's API key: encrypted here, and added to requests outside its container.

// ConnectionRequest is an app an agent can use. Leave token out to keep the one saved for the
// same url, or if the app needs none.
type ConnectionRequest struct {
	Name  string `json:"name"`
	URL   string `json:"url"`
	Token string `json:"token,omitempty"`
}

// runnerConnection is a connection as the runner gets it.
type runnerConnection struct {
	Name  string `json:"name"`
	URL   string `json:"url"`
	Token string `json:"token"`
}

const maxConnections = 10

var connectionRE = regexp.MustCompile(`^[a-z0-9][a-z0-9_-]{0,31}$`)

func connectionKey(botID int64, url string) string {
	return fmt.Sprintf("%d connection %s", botID, url)
}

// checkConnections validates an agent's connections and tries the new ones. It returns a function
// that encrypts their tokens once the agent's id is known, or nil if the request leaves them alone.
func (a *API) checkConnections(w http.ResponseWriter, r *http.Request, req *[]ConnectionRequest, old []store.Connection) (seal func(botID int64) []store.Connection, ok bool) {
	bad := func(msg string) (func(int64) []store.Connection, bool) {
		writeError(w, http.StatusBadRequest, "invalid_connection", msg)
		return nil, false
	}
	if req == nil {
		return nil, true
	}
	list := *req
	if len(list) > maxConnections {
		return bad(fmt.Sprintf("an agent can have at most %d connections", maxConnections))
	}
	kept := make([][]byte, len(list))
	hints := make([]string, len(list))
	seen := map[string]bool{}
	for i := range list {
		c := &list[i]
		c.Name, c.URL, c.Token = strings.ToLower(strings.TrimSpace(c.Name)), strings.TrimSpace(c.URL), strings.TrimSpace(c.Token)
		if !connectionRE.MatchString(c.Name) {
			return bad("a connection's name can have a-z, 0-9, - and _, such as shyup")
		}
		if c.Name == "meown" {
			return bad("agents already have Meown's own tools; pick another name")
		}
		if seen[c.Name] {
			return bad("two connections are called " + c.Name)
		}
		seen[c.Name] = true
		u, err := url.Parse(c.URL)
		if err != nil || u.Host == "" || u.User != nil || u.Fragment != "" || len(c.URL) > 500 ||
			u.Scheme != "https" && !(u.Scheme == "http" && a.opts.AllowPrivateWebhooks) {
			return bad(c.Name + " needs an https:// address")
		}
		if len(c.Token) > 4000 || strings.ContainsFunc(c.Token, func(r rune) bool { return r <= ' ' || r > '~' }) {
			return bad("that doesn't look like a token for " + c.Name)
		}
		if c.Token == "" {
			same := false
			for _, o := range old {
				// Only for the same address: a saved token mustn't go anywhere else.
				if o.URL == c.URL && (!same || o.Name == c.Name) {
					same, kept[i], hints[i] = true, o.Sealed, o.TokenHint
				}
			}
			if same {
				continue
			}
		}
		hints[i] = keyHint(c.Token)
		if err := a.tryConnection(r.Context(), *c); err != nil {
			return bad(err.Error())
		}
	}
	return func(botID int64) []store.Connection {
		out := make([]store.Connection, len(list))
		for i, c := range list {
			out[i] = store.Connection{Name: c.Name, URL: c.URL, TokenHint: hints[i], Sealed: kept[i]}
			if c.Token != "" {
				out[i].Sealed = a.seal(connectionKey(botID, c.URL), c.Token)
			}
		}
		return out
	}, true
}

// tryConnection introduces itself to an app's MCP server, so mistakes show up when an owner saves
// them and not in the middle of a task.
func (a *API) tryConnection(ctx context.Context, c ConnectionRequest) error {
	const hello = `{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-06-18","capabilities":{},"clientInfo":{"name":"meown","version":"1"}}}`
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.URL, strings.NewReader(hello))
	if err != nil {
		return errors.New(c.Name + " needs an https:// address")
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json, text/event-stream")
	if c.Token != "" {
		req.Header.Set("Authorization", "Bearer "+c.Token)
	}
	client := outsideClient(a.opts.AllowPrivateWebhooks, 10*time.Second)
	defer client.CloseIdleConnections()
	res, err := client.Do(req)
	if err != nil {
		if errors.Is(err, errPrivateAddr) {
			return errors.New(c.Name + "'s address isn't public, so agents can't reach it")
		}
		return errors.New("couldn't reach " + c.Name + " at that address")
	}
	defer res.Body.Close()
	io.Copy(io.Discard, io.LimitReader(res.Body, 512))
	kind := res.Header.Get("Content-Type")
	switch {
	case res.StatusCode == http.StatusUnauthorized || res.StatusCode == http.StatusForbidden:
		if c.Token == "" {
			return errors.New(c.Name + " needs a token")
		}
		return errors.New(c.Name + " didn't accept the token")
	case res.StatusCode != http.StatusOK:
		return fmt.Errorf("%s answered %d at that address; it should be its MCP address, often ending in /mcp", c.Name, res.StatusCode)
	case !strings.HasPrefix(kind, "application/json") && !strings.HasPrefix(kind, "text/event-stream"):
		return errors.New("that isn't an MCP address for " + c.Name + "; those often end in /mcp")
	}
	return nil
}

func (a *API) openConnections(botID int64, list []store.Connection) ([]runnerConnection, error) {
	out := make([]runnerConnection, len(list))
	for i, c := range list {
		out[i] = runnerConnection{Name: c.Name, URL: c.URL}
		if len(c.Sealed) > 0 {
			t, err := a.unseal(connectionKey(botID, c.URL), c.Sealed)
			if err != nil {
				return nil, err
			}
			out[i].Token = t
		}
	}
	return out, nil
}
