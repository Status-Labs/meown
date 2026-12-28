// Package fakemodel is a stand-in for the model providers, so agents can be tested without
// keys or cost. It speaks the three streaming APIs agents use. What it does depends on the last
// thing the user wrote:
//
//	RUN: <command>   calls the agent's shell tool, then answers "RESULT: <output>"
//	STEPS: <n>       runs n shell commands of 50 seconds, one at a time, then answers "DONE: <n> steps"
//	SLOW: <n>        writes a word a second for n seconds
//	TOOL: <text>     calls the add_task tool of a connected app (see App), then answers "RESULT: <output>"
//	CLOSE: <ref>     sets a Meown task to done with its update_task tool, then answers like TOOL
//	NOTES: ?         answers with the first line of the notes it was given
//	anything else    answers "ECHO: <text>"
package fakemodel

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"
)

type Server struct {
	Key string // requests without this key are refused

	mu      sync.Mutex
	Refused []string
	Seen    []string // request bodies, unless Forget is set
	Forget  bool
}

type tool struct {
	name   string
	space  string // the namespace it's in, for Codex
	schema map[string]any
}

type reply struct {
	text string
	slow int
	tool *tool
	args string
}

var directive = regexp.MustCompile(`(RUN|TOOL|CLOSE|STEPS|SLOW|SAY|NOTES): ([^\n<"]+)`)

var notes = regexp.MustCompile(`Your notes from earlier tasks[^\n]*\n([^\n]+)`)

func (s *Server) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	body, _ := io.ReadAll(r.Body)
	s.mu.Lock()
	ok := r.Header.Get("Authorization") == "Bearer "+s.Key || r.Header.Get("X-Api-Key") == s.Key
	if !ok {
		s.Refused = append(s.Refused, r.URL.Path)
	}
	if !s.Forget {
		s.Seen = append(s.Seen, string(body))
	}
	s.mu.Unlock()
	if !ok {
		http.Error(w, `{"error":{"message":"bad key","type":"authentication_error"}}`, http.StatusUnauthorized)
		return
	}
	if r.Method == http.MethodGet {
		json.NewEncoder(w).Encode(map[string]any{"object": "list", "data": []any{}, "models": []any{}})
		return
	}
	var req map[string]any
	if json.Unmarshal(body, &req) != nil {
		http.Error(w, "bad json", http.StatusBadRequest)
		return
	}
	out := &stream{w: w, r: r}
	switch {
	case strings.HasSuffix(r.URL.Path, "/count_tokens"):
		json.NewEncoder(w).Encode(map[string]any{"input_tokens": 10})
	case strings.HasSuffix(r.URL.Path, "/messages"):
		anthropic(out, req, plan(req["messages"], req["tools"]))
	case strings.HasSuffix(r.URL.Path, "/responses"):
		responses(out, req, plan(req["input"], req["tools"]))
	case strings.HasSuffix(r.URL.Path, "/chat/completions"):
		chat(out, req, plan(req["messages"], req["tools"]))
	default:
		http.NotFound(w, r)
	}
}

// plan finds the last directive and whether a tool has answered since.
func plan(history, tools any) reply {
	items, _ := history.([]any)
	var kind, arg, result string
	steps := 0
	for _, it := range items {
		m, _ := it.(map[string]any)
		if res, ok := toolResult(m); ok {
			result = res
			steps++
			continue
		}
		if m["type"] == "tool_search_output" {
			found, _ := m["tools"].([]any)
			offered, _ := tools.([]any)
			tools = append(append([]any{}, offered...), found...)
			continue
		}
		if m["role"] != "user" {
			continue
		}
		if d := directive.FindAllStringSubmatch(text(m["content"]), -1); d != nil {
			last := d[len(d)-1]
			kind, arg, result = last[1], strings.TrimSpace(last[2]), ""
			steps = 0
			if n := notes.FindStringSubmatch(text(m["content"])); kind == "NOTES" && n != nil {
				arg = n[1]
			}
		}
	}
	switch kind {
	case "RUN":
		if result != "" {
			return reply{text: "RESULT: " + result}
		}
		if t := shell(tools); t != nil {
			return reply{tool: t, args: shellArgs(t, arg)}
		}
		return reply{text: "no shell tool"}
	case "TOOL", "CLOSE":
		if result != "" {
			return reply{text: "RESULT: " + result}
		}
		name, args := "add_task", obj{"title": arg}
		if kind == "CLOSE" {
			name, args = "update_task", obj{"ref": arg, "status": "done"}
		}
		if t := appTool(tools, name); t != nil {
			b, _ := json.Marshal(args)
			return reply{tool: t, args: string(b)}
		}
		b, _ := json.Marshal(tools)
		return reply{text: "no " + name + " tool in " + string(b)}
	case "STEPS":
		if t := shell(tools); t != nil && strconv.Itoa(steps) != arg {
			return reply{tool: t, args: shellArgs(t, fmt.Sprintf("sleep 50; echo step-%d | tee -a steps.txt", steps+1))}
		}
		return reply{text: fmt.Sprintf("DONE: %d steps", steps)}
	case "SLOW":
		n, _ := strconv.Atoi(arg)
		return reply{slow: n, text: "slow done"}
	}
	return reply{text: "ECHO: " + arg}
}

func toolResult(m map[string]any) (string, bool) {
	if m["role"] == "tool" {
		return text(m["content"]), true
	}
	if t, _ := m["type"].(string); strings.HasSuffix(t, "_call_output") {
		return text(m["output"]), true
	}
	parts, _ := m["content"].([]any)
	for _, p := range parts {
		if pm, _ := p.(map[string]any); pm["type"] == "tool_result" {
			return text(pm["content"]), true
		}
	}
	return "", false
}

func text(v any) string {
	switch v := v.(type) {
	case string:
		return v
	case []any:
		var b strings.Builder
		for _, p := range v {
			b.WriteString(text(p) + "\n")
		}
		return b.String()
	case map[string]any:
		return text(v["text"])
	}
	return ""
}

func shell(v any) *tool {
	list, _ := v.([]any)
	for _, it := range list {
		m, _ := it.(map[string]any)
		if f, ok := m["function"].(map[string]any); ok {
			m = f
		}
		name, _ := m["name"].(string)
		switch strings.ToLower(name) {
		case "bash", "shell", "exec_command", "shell_command", "local_shell":
			schema, _ := m["parameters"].(map[string]any)
			if schema == nil {
				schema, _ = m["input_schema"].(map[string]any)
			}
			return &tool{name: name, schema: schema}
		}
	}
	return nil
}

func appTool(v any, want string) *tool {
	list, _ := v.([]any)
	for _, it := range list {
		m, _ := it.(map[string]any)
		if f, ok := m["function"].(map[string]any); ok {
			m = f
		}
		name, _ := m["name"].(string)
		if strings.HasSuffix(name, want) {
			return &tool{name: name}
		}
		if m["type"] == "namespace" {
			if t := appTool(m["tools"], want); t != nil {
				t.space = name
				return t
			}
		}
	}
	for _, it := range list { // Codex has its model look for apps' tools first
		if m, _ := it.(map[string]any); m["type"] == "tool_search" {
			return &tool{name: "tool_search"}
		}
	}
	return nil
}

func shellArgs(t *tool, command string) string {
	props, _ := t.schema["properties"].(map[string]any)
	args := map[string]any{}
	for name := range props {
		switch name {
		case "command", "cmd":
			args[name] = command
			if p, _ := props[name].(map[string]any); p["type"] == "array" {
				args[name] = []string{"sh", "-c", command}
			}
		case "description":
			args[name] = "run a command"
		}
	}
	b, _ := json.Marshal(args)
	return string(b)
}

type stream struct {
	w       http.ResponseWriter
	r       *http.Request
	started bool
}

func (s *stream) send(event string, v any) {
	if !s.started {
		s.w.Header().Set("Content-Type", "text/event-stream")
		s.started = true
	}
	if event != "" {
		fmt.Fprintf(s.w, "event: %s\n", event)
	}
	b, isRaw := v.(string)
	if !isRaw {
		j, _ := json.Marshal(v)
		b = string(j)
	}
	fmt.Fprintf(s.w, "data: %s\n\n", b)
	s.w.(http.Flusher).Flush()
}

// words calls emit for each piece of the answer, slowly if asked.
func (s *stream) words(p reply, emit func(string)) {
	for i := range p.slow {
		select {
		case <-s.r.Context().Done():
			return
		case <-time.After(time.Second):
			emit(fmt.Sprintf("tick%d ", i+1))
		}
	}
	emit(p.text)
}

type obj = map[string]any

func anthropic(s *stream, req obj, p reply) {
	if req["stream"] != true {
		json.NewEncoder(s.w).Encode(obj{"id": id("msg"), "type": "message", "role": "assistant", "model": req["model"],
			"content": []any{obj{"type": "text", "text": p.text}}, "stop_reason": "end_turn", "stop_sequence": nil,
			"usage": obj{"input_tokens": 1, "output_tokens": 1}})
		return
	}
	s.send("message_start", obj{"type": "message_start", "message": obj{"id": id("msg"), "type": "message", "role": "assistant",
		"model": req["model"], "content": []any{}, "stop_reason": nil, "stop_sequence": nil, "usage": obj{"input_tokens": 1, "output_tokens": 1}}})
	stop := "end_turn"
	if p.tool != nil {
		stop = "tool_use"
		s.send("content_block_start", obj{"type": "content_block_start", "index": 0, "content_block": obj{"type": "tool_use", "id": id("toolu"), "name": p.tool.name, "input": obj{}}})
		s.send("content_block_delta", obj{"type": "content_block_delta", "index": 0, "delta": obj{"type": "input_json_delta", "partial_json": p.args}})
	} else {
		s.send("content_block_start", obj{"type": "content_block_start", "index": 0, "content_block": obj{"type": "text", "text": ""}})
		s.words(p, func(t string) {
			s.send("content_block_delta", obj{"type": "content_block_delta", "index": 0, "delta": obj{"type": "text_delta", "text": t}})
		})
	}
	s.send("content_block_stop", obj{"type": "content_block_stop", "index": 0})
	s.send("message_delta", obj{"type": "message_delta", "delta": obj{"stop_reason": stop, "stop_sequence": nil}, "usage": obj{"output_tokens": 5}})
	s.send("message_stop", obj{"type": "message_stop"})
}

func responses(s *stream, req obj, p reply) {
	rid := id("resp")
	base := func(status string, out []any) obj {
		return obj{"id": rid, "object": "response", "status": status, "model": req["model"], "output": out, "created_at": time.Now().Unix(),
			"usage": obj{"input_tokens": 1, "output_tokens": 1, "total_tokens": 2, "input_tokens_details": obj{"cached_tokens": 0}, "output_tokens_details": obj{"reasoning_tokens": 0}}}
	}
	n := 0
	send := func(v obj) { v["sequence_number"] = n; n++; s.send(v["type"].(string), v) }
	send(obj{"type": "response.created", "response": base("in_progress", []any{})})
	var item obj
	if p.tool != nil && p.tool.name == "tool_search" {
		item = obj{"type": "tool_search_call", "id": id("ts"), "call_id": id("call"), "execution": "client", "status": "completed", "arguments": obj{"query": "add_task update_task"}}
		send(obj{"type": "response.output_item.added", "output_index": 0, "item": item})
	} else if p.tool != nil {
		item = obj{"type": "function_call", "id": id("fc"), "call_id": id("call"), "name": p.tool.name, "arguments": p.args, "status": "completed"}
		if p.tool.space != "" {
			item["namespace"] = p.tool.space
		}
		send(obj{"type": "response.output_item.added", "output_index": 0, "item": obj{"type": "function_call", "id": item["id"], "call_id": item["call_id"], "name": p.tool.name, "arguments": "", "status": "in_progress"}})
		send(obj{"type": "response.function_call_arguments.delta", "output_index": 0, "item_id": item["id"], "delta": p.args})
		send(obj{"type": "response.function_call_arguments.done", "output_index": 0, "item_id": item["id"], "arguments": p.args})
	} else {
		mid, full := id("msg"), ""
		send(obj{"type": "response.output_item.added", "output_index": 0, "item": obj{"type": "message", "id": mid, "role": "assistant", "status": "in_progress", "content": []any{}}})
		send(obj{"type": "response.content_part.added", "output_index": 0, "content_index": 0, "item_id": mid, "part": obj{"type": "output_text", "text": "", "annotations": []any{}}})
		s.words(p, func(t string) {
			full += t
			send(obj{"type": "response.output_text.delta", "output_index": 0, "content_index": 0, "item_id": mid, "delta": t})
		})
		send(obj{"type": "response.output_text.done", "output_index": 0, "content_index": 0, "item_id": mid, "text": full})
		item = obj{"type": "message", "id": mid, "role": "assistant", "status": "completed", "content": []any{obj{"type": "output_text", "text": full, "annotations": []any{}}}}
	}
	send(obj{"type": "response.output_item.done", "output_index": 0, "item": item})
	send(obj{"type": "response.completed", "response": base("completed", []any{item})})
}

func chat(s *stream, req obj, p reply) {
	cid := id("chatcmpl")
	if req["stream"] != true {
		json.NewEncoder(s.w).Encode(obj{"id": cid, "object": "chat.completion", "model": req["model"], "choices": []any{
			obj{"index": 0, "message": obj{"role": "assistant", "content": p.text}, "finish_reason": "stop"}}, "usage": obj{"prompt_tokens": 1, "completion_tokens": 1, "total_tokens": 2}})
		return
	}
	chunk := func(delta obj, finish any) {
		s.send("", obj{"id": cid, "object": "chat.completion.chunk", "created": time.Now().Unix(), "model": req["model"],
			"choices": []any{obj{"index": 0, "delta": delta, "finish_reason": finish}}})
	}
	if p.tool != nil {
		chunk(obj{"role": "assistant", "content": nil, "tool_calls": []any{obj{"index": 0, "id": id("call"), "type": "function", "function": obj{"name": p.tool.name, "arguments": p.args}}}}, nil)
		chunk(obj{}, "tool_calls")
	} else {
		s.words(p, func(t string) { chunk(obj{"role": "assistant", "content": t}, nil) })
		chunk(obj{}, "stop")
	}
	s.send("", obj{"id": cid, "object": "chat.completion.chunk", "model": req["model"], "choices": []any{}, "usage": obj{"prompt_tokens": 1, "completion_tokens": 1, "total_tokens": 2}})
	s.send("", "[DONE]")
}

func id(prefix string) string { return fmt.Sprintf("%s_%d", prefix, time.Now().UnixNano()) }
