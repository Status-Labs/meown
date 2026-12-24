// Command meown is the Meown command-line client, for people, scripts and AI agents.
//
//	meown login                     sign in (or: meown login --token mwk_...)
//	meown ls                        conversations with unread counts
//	meown read <conv> [-n 20]       recent messages
//	meown send <conv> <text...>     send (text "-" reads stdin; -file to attach, -reply to quote)
//	meown tail [<conv>...]          stream new messages
//	meown search <words...>         search messages
//	meown token list|create|revoke  manage API tokens
//	meown bot list|create|update|add|delete|reset  manage workspace bots
//	meown mcp                       an MCP server (stdio) for AI agents
//
// <conv> is a conversation id, @username (a DM) or #channel (or workspace/#channel).
// Add -json to any command for machine-readable output. MEOWN_SERVER and MEOWN_TOKEN
// override the saved login.
package main

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"os/signal"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/coder/websocket"
	"golang.org/x/term"
)

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()
	os.Exit(run(ctx, os.Args[1:], os.Stdin, os.Stdout, os.Stderr, os.Getenv))
}

const usage = `usage: meown <command> [flags]

  login [-server URL] [-username NAME] [-token TOKEN]   sign in and save the login
  logout                                                forget the saved login
  whoami                                                the signed-in user
  ls                                                    conversations, with unread counts
  read <conv> [-n 20]                                   recent messages
  send <conv> [-file PATH]... [-reply ID] <text...>     send a message ("-" reads stdin)
  tail [<conv>...]                                      print new messages as they arrive
  search <words...>                                     search messages you can read
  token list | create <name> [-read-only] | revoke <id> API tokens for scripts and agents
  bot list <ws> | create <ws> <username> | delete <id>  workspace bots (create/update: -webhook URL,
      | update <id> | add <username> <channel>...       -name N, -command name:description, repeatable)
      | reset <id>                                      add puts a bot in channels; reset issues new credentials
  mcp                                                   serve MCP tools over stdio for AI agents

<conv> is an id, @username (DM) or #channel (workspace/#channel if ambiguous).
Every command takes -json. MEOWN_SERVER and MEOWN_TOKEN override the saved login.
`

// ---- API types (the subset the CLI uses) ----

type user struct {
	ID          int64  `json:"id"`
	Username    string `json:"username"`
	DisplayName string `json:"display_name"`
}

type attachment struct {
	Name string `json:"name"`
	Size int64  `json:"size"`
	URL  string `json:"url"`
}

type message struct {
	ID             int64        `json:"id"`
	ConversationID int64        `json:"conversation_id"`
	AuthorID       int64        `json:"author_id"`
	Body           string       `json:"body"`
	CreatedAt      time.Time    `json:"created_at"`
	EditedAt       *time.Time   `json:"edited_at"`
	Attachments    []attachment `json:"attachments"`
	ReplyTo        *struct {
		ID   int64  `json:"id"`
		Body string `json:"body"`
	} `json:"reply_to"`
}

type conversation struct {
	ID          int64    `json:"id"`
	Kind        string   `json:"kind"`
	WorkspaceID *int64   `json:"workspace_id"`
	Name        *string  `json:"name"`
	Private     bool     `json:"private"`
	Members     []user   `json:"members"`
	LastMessage *message `json:"last_message"`
	UnreadCount int      `json:"unread_count"`
}

type workspace struct {
	ID   int64  `json:"id"`
	Name string `json:"name"`
	Role string `json:"role"`
}

type apiError struct {
	Status  int
	Code    string `json:"code"`
	Message string `json:"message"`
}

func (e *apiError) Error() string { return fmt.Sprintf("%s (%s)", e.Message, e.Code) }

// ---- config ----

type config struct {
	Server string `json:"server"`
	Token  string `json:"token"`
}

type app struct {
	ctx    context.Context
	in     io.Reader
	out    io.Writer
	errOut io.Writer
	env    func(string) string
	json   bool
	cfg    config
	me     *user
	convs  []conversation
	wss    []workspace
}

func (a *app) configPath() string {
	dir := a.env("MEOWN_CONFIG_DIR")
	if dir == "" {
		base, err := os.UserConfigDir()
		if err != nil {
			base = "."
		}
		dir = filepath.Join(base, "meown")
	}
	return filepath.Join(dir, "config.json")
}

func (a *app) loadConfig() {
	if b, err := os.ReadFile(a.configPath()); err == nil {
		json.Unmarshal(b, &a.cfg)
	}
	if v := a.env("MEOWN_SERVER"); v != "" {
		a.cfg.Server = v
	}
	if v := a.env("MEOWN_TOKEN"); v != "" {
		a.cfg.Token = v
	}
	if a.cfg.Server == "" {
		a.cfg.Server = "http://127.0.0.1:8080"
	}
	a.cfg.Server = strings.TrimRight(a.cfg.Server, "/")
}

func (a *app) saveConfig() error {
	p := a.configPath()
	if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
		return err
	}
	b, _ := json.MarshalIndent(a.cfg, "", "  ")
	return os.WriteFile(p, b, 0o600)
}

// ---- HTTP ----

// call sends a request; body may be nil, a []byte (sent raw) or a value (sent as JSON).
func (a *app) call(method, path string, body, out any) error {
	var rd io.Reader
	ct := ""
	switch b := body.(type) {
	case nil:
	case []byte:
		rd, ct = bytes.NewReader(b), "application/octet-stream"
	default:
		j, _ := json.Marshal(b)
		rd, ct = bytes.NewReader(j), "application/json"
	}
	req, err := http.NewRequestWithContext(a.ctx, method, a.cfg.Server+"/api/v1"+path, rd)
	if err != nil {
		return err
	}
	if ct != "" {
		req.Header.Set("Content-Type", ct)
	}
	if a.cfg.Token != "" {
		req.Header.Set("Authorization", "Bearer "+a.cfg.Token)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return fmt.Errorf("can't reach %s: %w", a.cfg.Server, err)
	}
	defer resp.Body.Close()
	if resp.StatusCode >= 300 {
		var e struct{ Error apiError }
		json.NewDecoder(resp.Body).Decode(&e)
		e.Error.Status = resp.StatusCode
		if e.Error.Code == "" {
			e.Error.Code, e.Error.Message = "http_"+strconv.Itoa(resp.StatusCode), resp.Status
		}
		if e.Error.Code == "unauthorized" {
			e.Error.Message += "; run `meown login`"
		}
		return &e.Error
	}
	if out != nil && resp.StatusCode != http.StatusNoContent {
		return json.NewDecoder(resp.Body).Decode(out)
	}
	return nil
}

func (a *app) emit(v any) {
	enc := json.NewEncoder(a.out)
	enc.SetEscapeHTML(false)
	enc.Encode(v)
}

// ---- lookups ----

func (a *app) whoami() (*user, error) {
	if a.me == nil {
		var u user
		if err := a.call("GET", "/me", nil, &u); err != nil {
			return nil, err
		}
		a.me = &u
	}
	return a.me, nil
}

func (a *app) conversations() ([]conversation, error) {
	if a.convs == nil {
		var res struct{ Conversations []conversation }
		if err := a.call("GET", "/conversations", nil, &res); err != nil {
			return nil, err
		}
		var ws struct{ Workspaces []workspace }
		if err := a.call("GET", "/workspaces", nil, &ws); err != nil {
			return nil, err
		}
		a.convs, a.wss = res.Conversations, ws.Workspaces
	}
	return a.convs, nil
}

func (a *app) wsName(id *int64) string {
	for _, w := range a.wss {
		if id != nil && w.ID == *id {
			return w.Name
		}
	}
	return ""
}

// label is how a conversation is shown: "#general (Acme)" or "@bob".
func (a *app) label(c conversation) string {
	if c.Kind == "channel" {
		prefix := "#"
		if c.Private {
			prefix = "🔒"
		}
		return fmt.Sprintf("%s%s (%s)", prefix, deref(c.Name), a.wsName(c.WorkspaceID))
	}
	for _, m := range c.Members {
		if a.me == nil || m.ID != a.me.ID {
			return "@" + m.Username
		}
	}
	return "@" + a.me.Username
}

func deref(s *string) string {
	if s == nil {
		return ""
	}
	return *s
}

// resolve turns an id, @username or [workspace/]#channel into a conversation.
func (a *app) resolve(ref string) (conversation, error) {
	if _, err := a.whoami(); err != nil {
		return conversation{}, err
	}
	if strings.HasPrefix(ref, "@") {
		var c conversation
		err := a.call("POST", "/dms", map[string]string{"username": strings.TrimPrefix(ref, "@")}, &c)
		return c, err
	}
	convs, err := a.conversations()
	if err != nil {
		return conversation{}, err
	}
	if id, err := strconv.ParseInt(ref, 10, 64); err == nil {
		for _, c := range convs {
			if c.ID == id {
				return c, nil
			}
		}
		return conversation{}, fmt.Errorf("no conversation %d", id)
	}
	wsPart, name, hasWS := strings.Cut(ref, "/")
	if !hasWS {
		name, wsPart = wsPart, ""
	}
	name = strings.TrimPrefix(name, "#")
	var found []conversation
	for _, c := range convs {
		if c.Kind == "channel" && deref(c.Name) == name && (wsPart == "" || strings.EqualFold(a.wsName(c.WorkspaceID), wsPart)) {
			found = append(found, c)
		}
	}
	switch len(found) {
	case 0:
		return conversation{}, fmt.Errorf("no channel #%s (use an id, @username or #channel)", name)
	case 1:
		return found[0], nil
	}
	var opts []string
	for _, c := range found {
		opts = append(opts, fmt.Sprintf("%d %s", c.ID, a.label(c)))
	}
	return conversation{}, fmt.Errorf("#%s is in several workspaces; use one of: %s", name, strings.Join(opts, ", "))
}

func (a *app) authorName(id int64) string {
	for _, c := range a.convs {
		for _, m := range c.Members {
			if m.ID == id {
				return m.DisplayName
			}
		}
	}
	return fmt.Sprintf("user %d", id)
}

func (a *app) printMessage(m message, withConv bool) {
	if a.json {
		a.emit(m)
		return
	}
	prefix := ""
	if withConv {
		for _, c := range a.convs {
			if c.ID == m.ConversationID {
				prefix = a.label(c) + " "
			}
		}
	}
	edited := ""
	if m.EditedAt != nil {
		edited = " (edited)"
	}
	fmt.Fprintf(a.out, "%s[%s] %s: %s%s  #%d\n", prefix, m.CreatedAt.Local().Format("Jan 2 15:04"), a.authorName(m.AuthorID), m.Body, edited, m.ID)
	if m.ReplyTo != nil {
		fmt.Fprintf(a.out, "    ↩ reply to #%d: %s\n", m.ReplyTo.ID, m.ReplyTo.Body)
	}
	for _, at := range m.Attachments {
		fmt.Fprintf(a.out, "    📎 %s (%d bytes) %s%s\n", at.Name, at.Size, a.cfg.Server, at.URL)
	}
}

// ---- commands ----

func run(ctx context.Context, args []string, in io.Reader, out, errOut io.Writer, env func(string) string) int {
	a := &app{ctx: ctx, in: in, out: out, errOut: errOut, env: env}
	if len(args) == 0 || args[0] == "help" || args[0] == "-h" || args[0] == "--help" {
		fmt.Fprint(out, usage)
		return 0
	}
	a.loadConfig()
	cmd, rest := args[0], args[1:]
	var err error
	switch cmd {
	case "login":
		err = a.login(rest)
	case "logout":
		err = a.logout()
	case "whoami":
		err = a.cmdWhoami(rest)
	case "ls":
		err = a.ls(rest)
	case "read":
		err = a.read(rest)
	case "send":
		err = a.send(rest)
	case "tail":
		err = a.tail(rest)
	case "search":
		err = a.search(rest)
	case "token":
		err = a.token(rest)
	case "bot":
		err = a.bot(rest)
	case "mcp":
		err = a.mcp(rest)
	default:
		fmt.Fprintf(errOut, "meown: unknown command %q\n\n%s", cmd, usage)
		return 2
	}
	if errors.Is(err, flag.ErrHelp) {
		return 2
	}
	if err != nil {
		if a.json {
			var ae *apiError
			if errors.As(err, &ae) {
				json.NewEncoder(errOut).Encode(map[string]any{"error": ae})
				return 1
			}
			json.NewEncoder(errOut).Encode(map[string]any{"error": map[string]string{"code": "client", "message": err.Error()}})
			return 1
		}
		fmt.Fprintln(errOut, "meown:", err)
		return 1
	}
	return 0
}

// flags parses command flags (anywhere in args) and returns the positional arguments.
func (a *app) flags(name string, args []string, define func(*flag.FlagSet)) ([]string, error) {
	fs := flag.NewFlagSet("meown "+name, flag.ContinueOnError)
	fs.SetOutput(a.errOut)
	fs.BoolVar(&a.json, "json", false, "machine-readable JSON output")
	if define != nil {
		define(fs)
	}
	var pos []string
	for {
		if err := fs.Parse(args); err != nil {
			return nil, err
		}
		args = fs.Args()
		if len(args) == 0 {
			return pos, nil
		}
		pos = append(pos, args[0])
		args = args[1:]
	}
}

func (a *app) login(args []string) error {
	var server, username, token string
	if _, err := a.flags("login", args, func(fs *flag.FlagSet) {
		fs.StringVar(&server, "server", "", "server URL (default http://127.0.0.1:8080)")
		fs.StringVar(&username, "username", "", "username")
		fs.StringVar(&token, "token", "", "use an API token instead of a password")
	}); err != nil {
		return err
	}
	if server != "" {
		a.cfg.Server = strings.TrimRight(server, "/")
	}
	if token != "" {
		a.cfg.Token = token
	} else {
		rd := bufio.NewReader(a.in)
		if username == "" {
			fmt.Fprint(a.errOut, "Username: ")
			line, _ := rd.ReadString('\n')
			username = strings.TrimSpace(line)
		}
		password := a.env("MEOWN_PASSWORD")
		if password == "" {
			fmt.Fprint(a.errOut, "Password: ")
			if f, ok := a.in.(*os.File); ok && term.IsTerminal(int(f.Fd())) {
				b, err := term.ReadPassword(int(f.Fd()))
				fmt.Fprintln(a.errOut)
				if err != nil {
					return err
				}
				password = string(b)
			} else {
				line, _ := rd.ReadString('\n')
				password = strings.TrimRight(line, "\r\n")
			}
		}
		var res struct {
			Token string
			User  user
		}
		a.cfg.Token = ""
		if err := a.call("POST", "/auth/login", map[string]string{"username": username, "password": password}, &res); err != nil {
			return err
		}
		a.cfg.Token = res.Token
	}
	u, err := a.whoami()
	if err != nil {
		return err
	}
	if err := a.saveConfig(); err != nil {
		return err
	}
	if a.json {
		a.emit(map[string]any{"server": a.cfg.Server, "user": u})
	} else {
		fmt.Fprintf(a.out, "Signed in to %s as %s (@%s).\n", a.cfg.Server, u.DisplayName, u.Username)
	}
	return nil
}

func (a *app) logout() error {
	if a.cfg.Token != "" && !strings.HasPrefix(a.cfg.Token, "mwk_") {
		_ = a.call("POST", "/auth/logout", nil, nil)
	}
	err := os.Remove(a.configPath())
	if errors.Is(err, os.ErrNotExist) {
		err = nil
	}
	if err == nil {
		fmt.Fprintln(a.out, "Signed out.")
	}
	return err
}

func (a *app) cmdWhoami(args []string) error {
	if _, err := a.flags("whoami", args, nil); err != nil {
		return err
	}
	u, err := a.whoami()
	if err != nil {
		return err
	}
	if a.json {
		a.emit(u)
	} else {
		fmt.Fprintf(a.out, "%s (@%s) on %s\n", u.DisplayName, u.Username, a.cfg.Server)
	}
	return nil
}

func (a *app) ls(args []string) error {
	if _, err := a.flags("ls", args, nil); err != nil {
		return err
	}
	if _, err := a.whoami(); err != nil {
		return err
	}
	convs, err := a.conversations()
	if err != nil {
		return err
	}
	if a.json {
		a.emit(map[string]any{"conversations": convs, "workspaces": a.wss})
		return nil
	}
	for _, c := range convs {
		unread := ""
		if c.UnreadCount > 0 {
			unread = fmt.Sprintf("  (%d unread)", c.UnreadCount)
		}
		fmt.Fprintf(a.out, "%6d  %s%s\n", c.ID, a.label(c), unread)
	}
	return nil
}

func (a *app) read(args []string) error {
	n := 20
	pos, err := a.flags("read", args, func(fs *flag.FlagSet) { fs.IntVar(&n, "n", 20, "number of messages (max 200)") })
	if err != nil {
		return err
	}
	if len(pos) != 1 {
		return errors.New("usage: meown read <conv> [-n 20]")
	}
	c, err := a.resolve(pos[0])
	if err != nil {
		return err
	}
	var res struct{ Messages []message }
	if err := a.call("GET", fmt.Sprintf("/conversations/%d/messages?limit=%d", c.ID, n), nil, &res); err != nil {
		return err
	}
	if _, err := a.conversations(); err != nil {
		return err
	}
	if a.json {
		a.emit(map[string]any{"conversation_id": c.ID, "messages": res.Messages})
		return nil
	}
	for _, m := range res.Messages {
		a.printMessage(m, false)
	}
	return nil
}

type multi []string

func (m *multi) String() string     { return strings.Join(*m, ",") }
func (m *multi) Set(v string) error { *m = append(*m, v); return nil }

func (a *app) send(args []string) error {
	var files multi
	var reply int64
	pos, err := a.flags("send", args, func(fs *flag.FlagSet) {
		fs.Var(&files, "file", "attach a file (repeatable)")
		fs.Int64Var(&reply, "reply", 0, "reply to a message id")
	})
	if err != nil {
		return err
	}
	if len(pos) < 1 || (len(pos) < 2 && len(files) == 0) {
		return errors.New(`usage: meown send <conv> <text...>   ("-" reads the text from stdin)`)
	}
	c, err := a.resolve(pos[0])
	if err != nil {
		return err
	}
	text := strings.Join(pos[1:], " ")
	if text == "-" {
		b, err := io.ReadAll(a.in)
		if err != nil {
			return err
		}
		text = strings.TrimSpace(string(b))
	}
	var ids []int64
	for _, f := range files {
		data, err := os.ReadFile(f)
		if err != nil {
			return err
		}
		var at struct{ ID int64 }
		if err := a.call("POST", fmt.Sprintf("/conversations/%d/files?name=%s", c.ID, url.QueryEscape(filepath.Base(f))), data, &at); err != nil {
			return fmt.Errorf("upload %s: %w", f, err)
		}
		ids = append(ids, at.ID)
	}
	req := map[string]any{"body": text, "client_id": fmt.Sprintf("cli-%d", time.Now().UnixNano()), "attachment_ids": ids}
	if reply != 0 {
		req["reply_to_id"] = reply
	}
	var m message
	if err := a.call("POST", fmt.Sprintf("/conversations/%d/messages", c.ID), req, &m); err != nil {
		return err
	}
	if a.json {
		a.emit(m)
	} else {
		fmt.Fprintf(a.out, "Sent to %s  #%d\n", a.label(c), m.ID)
	}
	return nil
}

func (a *app) search(args []string) error {
	pos, err := a.flags("search", args, nil)
	if err != nil {
		return err
	}
	if len(pos) == 0 {
		return errors.New("usage: meown search <words...>")
	}
	if _, err := a.whoami(); err != nil {
		return err
	}
	if _, err := a.conversations(); err != nil {
		return err
	}
	var res struct{ Messages []message }
	if err := a.call("GET", "/search?q="+url.QueryEscape(strings.Join(pos, " ")), nil, &res); err != nil {
		return err
	}
	if a.json {
		a.emit(res)
		return nil
	}
	if len(res.Messages) == 0 {
		fmt.Fprintln(a.out, "No messages found.")
	}
	for _, m := range res.Messages {
		a.printMessage(m, true)
	}
	return nil
}

// tail prints new messages as they arrive (all conversations, or just the given ones).
// With -json it prints every event as one JSON object per line.
func (a *app) tail(args []string) error {
	pos, err := a.flags("tail", args, nil)
	if err != nil {
		return err
	}
	if _, err := a.whoami(); err != nil {
		return err
	}
	only := map[int64]bool{}
	for _, ref := range pos {
		c, err := a.resolve(ref)
		if err != nil {
			return err
		}
		only[c.ID] = true
	}
	if _, err := a.conversations(); err != nil {
		return err
	}
	wsURL := strings.Replace(a.cfg.Server, "http", "ws", 1) + "/api/v1/events?token=" + url.QueryEscape(a.cfg.Token)
	conn, _, err := websocket.Dial(a.ctx, wsURL, nil)
	if err != nil {
		return fmt.Errorf("connect to events: %w", err)
	}
	defer conn.CloseNow()
	conn.SetReadLimit(1 << 20)
	if !a.json {
		fmt.Fprintln(a.errOut, "Listening for messages (Ctrl+C to stop)…")
	}
	for {
		_, b, err := conn.Read(a.ctx)
		if err != nil {
			if a.ctx.Err() != nil {
				return nil
			}
			return err
		}
		var ev struct {
			Type string          `json:"type"`
			Data json.RawMessage `json:"data"`
		}
		if json.Unmarshal(b, &ev) != nil {
			continue
		}
		if ev.Type == "conversation.created" || ev.Type == "conversation.updated" {
			a.convs = nil // new names or members
			a.conversations()
		}
		var m message
		isMsg := ev.Type == "message.created" && json.Unmarshal(ev.Data, &m) == nil
		if len(only) > 0 && (!isMsg || !only[m.ConversationID]) {
			continue
		}
		switch {
		case a.json:
			a.out.Write(append(b, '\n'))
		case isMsg:
			a.printMessage(m, len(only) != 1)
		}
	}
}

func (a *app) token(args []string) error {
	if len(args) == 0 {
		return errors.New("usage: meown token list | create <name> [-read-only] | revoke <id>")
	}
	switch args[0] {
	case "list":
		if _, err := a.flags("token list", args[1:], nil); err != nil {
			return err
		}
		var res struct {
			Tokens []struct {
				ID         int64      `json:"id"`
				Name       string     `json:"name"`
				Scopes     []string   `json:"scopes"`
				CreatedAt  time.Time  `json:"created_at"`
				LastUsedAt *time.Time `json:"last_used_at"`
			} `json:"tokens"`
		}
		if err := a.call("GET", "/tokens", nil, &res); err != nil {
			return err
		}
		if a.json {
			a.emit(res)
			return nil
		}
		for _, t := range res.Tokens {
			used := "never used"
			if t.LastUsedAt != nil {
				used = "last used " + t.LastUsedAt.Local().Format("Jan 2 15:04")
			}
			fmt.Fprintf(a.out, "%6d  %-20s %-11s %s\n", t.ID, t.Name, strings.Join(t.Scopes, ","), used)
		}
	case "create":
		readOnly := false
		pos, err := a.flags("token create", args[1:], func(fs *flag.FlagSet) { fs.BoolVar(&readOnly, "read-only", false, "only allow reading") })
		if err != nil {
			return err
		}
		if len(pos) != 1 {
			return errors.New("usage: meown token create <name> [-read-only]")
		}
		scopes := []string{"read", "write"}
		if readOnly {
			scopes = []string{"read"}
		}
		var res struct {
			ID     int64    `json:"id"`
			Name   string   `json:"name"`
			Scopes []string `json:"scopes"`
			Token  string   `json:"token"`
		}
		if err := a.call("POST", "/tokens", map[string]any{"name": pos[0], "scopes": scopes}, &res); err != nil {
			return err
		}
		if a.json {
			a.emit(res)
		} else {
			fmt.Fprintf(a.out, "Created token %q (%s). It won't be shown again:\n%s\n", res.Name, strings.Join(res.Scopes, ","), res.Token)
		}
	case "revoke":
		pos, err := a.flags("token revoke", args[1:], nil)
		if err != nil {
			return err
		}
		if len(pos) != 1 {
			return errors.New("usage: meown token revoke <id>")
		}
		if err := a.call("DELETE", "/tokens/"+pos[0], nil, nil); err != nil {
			return err
		}
		if !a.json {
			fmt.Fprintln(a.out, "Revoked.")
		}
	default:
		return fmt.Errorf("unknown token command %q", args[0])
	}
	return nil
}
