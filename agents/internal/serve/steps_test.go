package serve

import (
	"strings"
	"testing"

	"meown/agents/internal/runner"
)

func TestStepLog(t *testing.T) {
	var l stepLog
	l.nextTurn()
	for _, e := range []runner.Event{
		{Kind: "thought", Text: "I should "}, {Kind: "thought", Text: "look."},
		{Kind: "tool", ID: "a", Text: "ls", Status: "pending", Input: "ls -l"},
		{Kind: "tool", ID: "b", Text: "cat"},
		{Kind: "tool", ID: "a", Status: "completed", Output: "file"},
		{Kind: "text", Text: "One file."}, {Kind: "plan", Text: "ignored"},
	} {
		l.add(e)
	}
	got := l.take()
	want := []step{{1, "thought", "", "", "I should look.", ""}, {2, "tool", "ls", "ls -l", "file", "completed"}, {3, "tool", "cat", "", "", ""}, {4, "text", "", "", "One file.", ""}}
	if len(got) != len(want) {
		t.Fatalf("%+v", got)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Errorf("step %d: %+v", i, got[i])
		}
	}
	if more := l.take(); len(more) != 0 {
		t.Errorf("sent again: %+v", more)
	}
	// A report that failed is sent again, with what changed since.
	l.putBack(got[3:])
	l.add(runner.Event{Kind: "text", Text: " That's all."})
	if again := l.take(); len(again) != 1 || again[0].Output != "One file. That's all." {
		t.Errorf("after a failure: %+v", again)
	}
	// The next turn may use the same IDs.
	l.nextTurn()
	l.add(runner.Event{Kind: "text", Text: "Hi"})
	l.add(runner.Event{Kind: "tool", ID: "a", Text: "pwd"})
	if next := l.take(); len(next) != 2 || next[0].Seq != 5 || next[1].Seq != 6 {
		t.Errorf("next turn: %+v", next)
	}
	for range 60 {
		l.add(runner.Event{Kind: "tool", ID: strings.Repeat("x", len(l.steps)), Output: strings.Repeat("é", maxOutput)})
	}
	n := 0
	for range 100 {
		b := l.take()
		if n += len(b); len(b) == 0 {
			break
		}
	}
	if n != 60 {
		t.Errorf("large steps: %d sent", n)
	}
}
