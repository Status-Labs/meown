package runner

import (
	"context"
	"encoding/json"
	"strings"

	acp "github.com/coder/acp-go-sdk"
)

// client answers the agent's requests. Agents use their own container's files and shell, so the
// file and terminal methods, which would act on the runner's machine, are refused.
type client struct{ t *Task }

var _ acp.Client = (*client)(nil)

// RequestPermission allows everything: the container is the boundary, and nobody is watching to
// answer. "Once" is preferred so agents don't store a wider rule.
func (c *client) RequestPermission(_ context.Context, r acp.RequestPermissionRequest) (acp.RequestPermissionResponse, error) {
	cancelled := acp.RequestPermissionResponse{Outcome: acp.NewRequestPermissionOutcomeCancelled()}
	if c.t.isStopping() {
		return cancelled, nil
	}
	for _, kind := range []acp.PermissionOptionKind{acp.PermissionOptionKindAllowOnce, acp.PermissionOptionKindAllowAlways} {
		for _, o := range r.Options {
			if o.Kind == kind {
				return acp.RequestPermissionResponse{Outcome: acp.NewRequestPermissionOutcomeSelected(o.OptionId)}, nil
			}
		}
	}
	return cancelled, nil
}

func (c *client) SessionUpdate(_ context.Context, n acp.SessionNotification) error {
	emit, u := c.t.cfg.OnEvent, n.Update
	switch {
	case u.AgentMessageChunk != nil:
		if x := u.AgentMessageChunk.Content.Text; x != nil {
			emit(Event{Kind: "text", Text: x.Text})
		}
	case u.AgentThoughtChunk != nil:
		if x := u.AgentThoughtChunk.Content.Text; x != nil {
			emit(Event{Kind: "thought", Text: x.Text})
		}
	case u.ToolCall != nil:
		emit(Event{Kind: "tool", ID: string(u.ToolCall.ToolCallId), Text: u.ToolCall.Title, Status: string(u.ToolCall.Status),
			Input: toolInput(u.ToolCall.RawInput), Output: toolOutput(u.ToolCall.Content, u.ToolCall.RawOutput)})
	case u.ToolCallUpdate != nil:
		title, _ := u.ToolCallUpdate.Title.Value()
		status, _ := u.ToolCallUpdate.Status.Value()
		in, _ := u.ToolCallUpdate.RawInput.Value()
		content, _ := u.ToolCallUpdate.Content.Value()
		out, _ := u.ToolCallUpdate.RawOutput.Value()
		e := Event{Kind: "tool", ID: string(u.ToolCallUpdate.ToolCallId), Text: title, Status: string(status), Input: toolInput(in), Output: toolOutput(content, out)}
		if e.Text+e.Status+e.Input+e.Output != "" {
			emit(e)
		}
	case u.Plan != nil:
		for _, e := range u.Plan.Entries {
			emit(Event{Kind: "plan", Text: e.Content, Status: string(e.Status)})
		}
	}
	return nil
}

// toolInput is what a tool was given, for people to read: a shell tool's command, or the JSON.
func toolInput(raw json.RawMessage) string {
	var m map[string]json.RawMessage
	if json.Unmarshal(raw, &m) == nil {
		if len(m) == 0 {
			return ""
		}
		var s string
		if json.Unmarshal(m["command"], &s) == nil && s != "" {
			return s
		}
		var words []string
		if json.Unmarshal(m["command"], &words) == nil && len(words) > 0 {
			return strings.Join(words, " ")
		}
	}
	return readable(raw)
}

// toolOutput is what a tool answered. Agents put it in content, in the raw output, or in both.
func toolOutput(content []acp.ToolCallContent, raw json.RawMessage) string {
	var parts []string
	for _, c := range content {
		switch {
		case c.Content != nil && c.Content.Content.Text != nil:
			parts = append(parts, c.Content.Content.Text.Text)
		case c.Diff != nil:
			d := c.Diff.Path
			if c.Diff.OldText != nil && *c.Diff.OldText != "" {
				d += "\n- " + strings.ReplaceAll(strings.TrimSuffix(*c.Diff.OldText, "\n"), "\n", "\n- ")
			}
			parts = append(parts, d+"\n+ "+strings.ReplaceAll(strings.TrimSuffix(c.Diff.NewText, "\n"), "\n", "\n+ "))
		}
	}
	if s := strings.Join(parts, "\n"); strings.TrimSpace(s) != "" {
		return s
	}
	var m map[string]json.RawMessage
	if json.Unmarshal(raw, &m) == nil {
		for _, k := range []string{"output", "aggregated_output", "formatted_output", "stdout", "error"} {
			var s string
			if json.Unmarshal(m[k], &s) == nil && s != "" {
				return s
			}
		}
	}
	return readable(raw)
}

// readable is a JSON string's text, or other JSON as it is.
func readable(raw json.RawMessage) string {
	var s string
	if json.Unmarshal(raw, &s) == nil {
		return s // also for null
	}
	if s = string(raw); s == "{}" || s == "[]" {
		return ""
	}
	return s
}

func (c *client) ReadTextFile(context.Context, acp.ReadTextFileRequest) (r acp.ReadTextFileResponse, err error) {
	return r, acp.NewMethodNotFound("fs/read_text_file")
}
func (c *client) WriteTextFile(context.Context, acp.WriteTextFileRequest) (r acp.WriteTextFileResponse, err error) {
	return r, acp.NewMethodNotFound("fs/write_text_file")
}
func (c *client) CreateTerminal(context.Context, acp.CreateTerminalRequest) (r acp.CreateTerminalResponse, err error) {
	return r, acp.NewMethodNotFound("terminal/create")
}
func (c *client) KillTerminal(context.Context, acp.KillTerminalRequest) (r acp.KillTerminalResponse, err error) {
	return r, acp.NewMethodNotFound("terminal/kill")
}
func (c *client) TerminalOutput(context.Context, acp.TerminalOutputRequest) (r acp.TerminalOutputResponse, err error) {
	return r, acp.NewMethodNotFound("terminal/output")
}
func (c *client) ReleaseTerminal(context.Context, acp.ReleaseTerminalRequest) (r acp.ReleaseTerminalResponse, err error) {
	return r, acp.NewMethodNotFound("terminal/release")
}
func (c *client) WaitForTerminalExit(context.Context, acp.WaitForTerminalExitRequest) (r acp.WaitForTerminalExitResponse, err error) {
	return r, acp.NewMethodNotFound("terminal/wait_for_exit")
}
func (c *client) CreateElicitation(context.Context, acp.CreateElicitationRequest) (r acp.CreateElicitationResponse, err error) {
	return r, acp.NewMethodNotFound("elicitation/create")
}
func (c *client) CompleteElicitation(context.Context, acp.CompleteElicitationNotification) error {
	return nil
}
