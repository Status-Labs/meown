package main

import (
	"bufio"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"slices"
	"strconv"
	"sync"
)

// mcp serves the Model Context Protocol over stdio (newline-delimited JSON-RPC 2.0), so AI
// agents can read, search and send messages with the CLI's login or MEOWN_TOKEN:
//
//	claude mcp add meown -e MEOWN_TOKEN=mwk_... -- meown mcp
func (a *app) mcp(args []string) error {
	if _, err := a.flags("mcp", args, nil); err != nil {
		return err
	}
	var mu sync.Mutex
	write := func(v any) {
		mu.Lock()
		defer mu.Unlock()
		b, _ := json.Marshal(v)
		a.out.Write(append(b, '\n'))
	}
	sc := bufio.NewScanner(a.in)
	sc.Buffer(make([]byte, 64<<10), 8<<20)
	for sc.Scan() {
		var req struct {
			JSONRPC string          `json:"jsonrpc"`
			ID      json.RawMessage `json:"id"`
			Method  string          `json:"method"`
			Params  json.RawMessage `json:"params"`
		}
		if err := json.Unmarshal(sc.Bytes(), &req); err != nil {
			write(rpcError(nil, -32700, "parse error"))
			continue
		}
		if req.ID == nil {
			continue // a notification (e.g. notifications/initialized): no reply
		}
		res, rerr := a.mcpHandle(req.Method, req.Params)
		if rerr != nil {
			write(rpcError(req.ID, rerr.code, rerr.msg))
			continue
		}
		write(map[string]any{"jsonrpc": "2.0", "id": req.ID, "result": res})
	}
	return sc.Err()
}

type rpcErr struct {
	code int
	msg  string
}

func rpcError(id json.RawMessage, code int, msg string) map[string]any {
	return map[string]any{"jsonrpc": "2.0", "id": id, "error": map[string]any{"code": code, "message": msg}}
}

var mcpVersions = []string{"2025-11-25", "2025-06-18", "2025-03-26", "2024-11-05"}

func (a *app) mcpHandle(method string, params json.RawMessage) (any, *rpcErr) {
	switch method {
	case "initialize":
		var p struct {
			ProtocolVersion string `json:"protocolVersion"`
		}
		json.Unmarshal(params, &p)
		v := mcpVersions[0]
		if slices.Contains(mcpVersions, p.ProtocolVersion) {
			v = p.ProtocolVersion
		}
		return map[string]any{
			"protocolVersion": v,
			"capabilities":    map[string]any{"tools": map[string]any{}},
			"serverInfo":      map[string]any{"name": "meown", "version": "1"},
			"instructions": "Meown is a chat app. Conversations are DMs and workspace channels; refer to one by id, " +
				"@username (a DM) or #channel. Call list_conversations first to see what's there and what's unread.",
		}, nil
	case "ping":
		return map[string]any{}, nil
	case "tools/list":
		return map[string]any{"tools": mcpTools}, nil
	case "tools/call":
		var p struct {
			Name      string         `json:"name"`
			Arguments map[string]any `json:"arguments"`
		}
		if err := json.Unmarshal(params, &p); err != nil {
			return nil, &rpcErr{-32602, "invalid params"}
		}
		out, err := a.mcpCall(p.Name, p.Arguments)
		if errors.Is(err, errUnknownTool) {
			return nil, &rpcErr{-32602, "unknown tool " + p.Name}
		}
		if err != nil {
			return map[string]any{"content": []any{map[string]any{"type": "text", "text": err.Error()}}, "isError": true}, nil
		}
		b, _ := json.Marshal(out)
		return map[string]any{"content": []any{map[string]any{"type": "text", "text": string(b)}}}, nil
	}
	return nil, &rpcErr{-32601, "method not found: " + method}
}

func schema(props map[string]any, required ...string) map[string]any {
	s := map[string]any{"type": "object", "properties": props}
	if required != nil {
		s["required"] = required
	}
	return s
}

var (
	convArg = map[string]any{"type": "string", "description": "conversation id, @username (a DM) or #channel (workspace/#channel if ambiguous)"}
	ro      = map[string]any{"readOnlyHint": true}
)

var mcpTools = []map[string]any{
	{"name": "whoami", "description": "The Meown user these tools act as.", "inputSchema": schema(map[string]any{}), "annotations": ro},
	{"name": "list_conversations", "description": "DMs and channels, most recently active first, with unread counts and the last message.",
		"inputSchema": schema(map[string]any{}), "annotations": ro},
	{"name": "read_messages", "description": "Messages in a conversation, oldest first. Defaults to the latest 30.",
		"inputSchema": schema(map[string]any{
			"conversation": convArg,
			"limit":        map[string]any{"type": "integer", "description": "how many (max 200)", "default": 30},
			"before_id":    map[string]any{"type": "integer", "description": "only messages older than this id, to page back"},
		}, "conversation"), "annotations": ro},
	{"name": "send_message", "description": "Send a message to a conversation (as the signed-in user). Plain text.",
		"inputSchema": schema(map[string]any{
			"conversation": convArg,
			"text":         map[string]any{"type": "string", "description": "the message, up to 4000 characters"},
			"reply_to_id":  map[string]any{"type": "integer", "description": "quote and reply to this message id"},
		}, "conversation", "text"),
		"annotations": map[string]any{"readOnlyHint": false, "destructiveHint": false, "openWorldHint": true}},
	{"name": "search_messages", "description": "Search messages you can read; words match by prefix. Newest first.",
		"inputSchema": schema(map[string]any{
			"query":        map[string]any{"type": "string"},
			"conversation": convArg,
		}, "query"), "annotations": ro},
}

var errUnknownTool = errors.New("unknown tool")

// compact is the shape tools return for messages: small, with names resolved.
type compactMsg struct {
	ID           int64    `json:"id"`
	Conversation int64    `json:"conversation_id"`
	From         string   `json:"from"`
	Text         string   `json:"text"`
	At           string   `json:"at"`
	Edited       bool     `json:"edited,omitempty"`
	ReplyTo      *int64   `json:"reply_to_id,omitempty"`
	Attachments  []string `json:"attachments,omitempty"`
}

func (a *app) compact(ms []message) []compactMsg {
	out := make([]compactMsg, 0, len(ms))
	for _, m := range ms {
		c := compactMsg{ID: m.ID, Conversation: m.ConversationID, From: a.authorUsername(m.AuthorID), Text: m.Body,
			At: m.CreatedAt.UTC().Format("2006-01-02T15:04Z"), Edited: m.EditedAt != nil}
		if m.ReplyTo != nil {
			c.ReplyTo = &m.ReplyTo.ID
		}
		for _, at := range m.Attachments {
			c.Attachments = append(c.Attachments, at.Name+" "+a.cfg.Server+at.URL)
		}
		out = append(out, c)
	}
	return out
}

func (a *app) authorUsername(id int64) string {
	for _, c := range a.convs {
		for _, m := range c.Members {
			if m.ID == id {
				return "@" + m.Username
			}
		}
	}
	return "user " + strconv.FormatInt(id, 10)
}

func str(args map[string]any, k string) string { s, _ := args[k].(string); return s }
func num(args map[string]any, k string) int64  { f, _ := args[k].(float64); return int64(f) }

func (a *app) mcpCall(name string, args map[string]any) (any, error) {
	if _, err := a.whoami(); err != nil {
		return nil, err
	}
	a.convs = nil // conversations change while an agent works; reload per call
	if _, err := a.conversations(); err != nil {
		return nil, err
	}
	switch name {
	case "whoami":
		return a.me, nil
	case "list_conversations":
		type row struct {
			ID     int64       `json:"id"`
			Name   string      `json:"name"`
			Unread int         `json:"unread"`
			Last   *compactMsg `json:"last_message,omitempty"`
		}
		out := []row{}
		for _, c := range a.convs {
			r := row{ID: c.ID, Name: a.label(c), Unread: c.UnreadCount}
			if c.LastMessage != nil {
				r.Last = &a.compact([]message{*c.LastMessage})[0]
			}
			out = append(out, r)
		}
		return out, nil
	case "read_messages":
		c, err := a.resolve(str(args, "conversation"))
		if err != nil {
			return nil, err
		}
		limit := num(args, "limit")
		if limit <= 0 {
			limit = 30
		}
		path := fmt.Sprintf("/conversations/%d/messages?limit=%d", c.ID, min(limit, 200))
		if b := num(args, "before_id"); b > 0 {
			path += fmt.Sprintf("&before=%d", b)
		}
		var res struct{ Messages []message }
		if err := a.call("GET", path, nil, &res); err != nil {
			return nil, err
		}
		return map[string]any{"conversation": a.label(c), "messages": a.compact(res.Messages)}, nil
	case "send_message":
		c, err := a.resolve(str(args, "conversation"))
		if err != nil {
			return nil, err
		}
		req := map[string]any{"body": str(args, "text")}
		if r := num(args, "reply_to_id"); r > 0 {
			req["reply_to_id"] = r
		}
		var m message
		if err := a.call("POST", fmt.Sprintf("/conversations/%d/messages", c.ID), req, &m); err != nil {
			return nil, err
		}
		return map[string]any{"sent": a.compact([]message{m})[0], "conversation": a.label(c)}, nil
	case "search_messages":
		q := "/search?q=" + url.QueryEscape(str(args, "query"))
		if ref := str(args, "conversation"); ref != "" {
			c, err := a.resolve(ref)
			if err != nil {
				return nil, err
			}
			q += fmt.Sprintf("&conversation_id=%d", c.ID)
		}
		var res struct{ Messages []message }
		if err := a.call("GET", q, nil, &res); err != nil {
			return nil, err
		}
		return a.compact(res.Messages), nil
	}
	return nil, errUnknownTool
}
