package runner

import (
	"encoding/json"
	"testing"

	acp "github.com/coder/acp-go-sdk"
)

func TestToolText(t *testing.T) {
	for raw, want := range map[string]string{
		``: "", `null`: "", `{}`: "", `{"command":"ls -l","timeout":5}`: "ls -l", `{"command":["sh","-c","ls"]}`: "sh -c ls",
		`{"path":"a.txt"}`: `{"path":"a.txt"}`, `"text"`: "text",
	} {
		if got := toolInput(json.RawMessage(raw)); got != want {
			t.Errorf("input %s: %q", raw, got)
		}
	}
	old := "a\nb\n"
	content := []acp.ToolCallContent{{Diff: &acp.ToolCallContentDiff{Path: "x.go", OldText: &old, NewText: "a\nc\n"}}}
	if got := toolOutput(content, nil); got != "x.go\n- a\n- b\n+ a\n+ c" {
		t.Errorf("diff: %q", got)
	}
	if got := toolOutput(nil, json.RawMessage(`{"output":"done","metadata":{}}`)); got != "done" {
		t.Errorf("raw output: %q", got)
	}
	if got := toolOutput([]acp.ToolCallContent{acp.ToolContent(acp.TextBlock("hello"))}, json.RawMessage(`"other"`)); got != "hello" {
		t.Errorf("content: %q", got)
	}
}
