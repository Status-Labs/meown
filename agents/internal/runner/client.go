package runner

import (
	"context"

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
		emit(Event{Kind: "tool", ID: string(u.ToolCall.ToolCallId), Text: u.ToolCall.Title, Status: string(u.ToolCall.Status)})
	case u.ToolCallUpdate != nil:
		title, _ := u.ToolCallUpdate.Title.Value()
		status, _ := u.ToolCallUpdate.Status.Value()
		if title != "" || status != "" {
			emit(Event{Kind: "tool", ID: string(u.ToolCallUpdate.ToolCallId), Text: title, Status: string(status)})
		}
	case u.Plan != nil:
		for _, e := range u.Plan.Entries {
			emit(Event{Kind: "plan", Text: e.Content, Status: string(e.Status)})
		}
	}
	return nil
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
