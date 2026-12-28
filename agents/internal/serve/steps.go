package serve

import (
	"slices"
	"strings"
	"unicode/utf8"

	"meown/agents/internal/runner"
)

const (
	maxSteps  = 5000      // in a task; later ones aren't recorded
	maxInput  = 10 << 10  // bytes of what a tool was given
	maxOutput = 20 << 10  // bytes of what a tool answered, or of a thought
	maxReport = 400 << 10 // bytes of steps in one report, roughly
)

// step is one thing the agent did, as Meown shows it.
type step struct {
	Seq    int    `json:"seq"`
	Kind   string `json:"kind"` // thought, text or tool
	Title  string `json:"title"`
	Input  string `json:"input"`
	Output string `json:"output"`
	Status string `json:"status"`
}

// stepLog records what the agent does, and which steps Meown hasn't heard about.
type stepLog struct {
	steps   []step
	tools   map[string]int // this turn's tool calls, by ID; IDs may repeat in the next
	changed map[int]bool   // indexes in steps
	apart   bool           // the next text starts a new step
}

func (l *stepLog) nextTurn() { l.tools, l.apart = nil, true }

func (l *stepLog) add(e runner.Event) {
	if l.changed == nil {
		l.changed = map[int]bool{}
	}
	i := len(l.steps) - 1
	switch e.Kind {
	case "thought", "text":
		if e.Text == "" {
			return
		}
		if i < 0 || l.apart || l.steps[i].Kind != e.Kind {
			if i = l.new(e.Kind); i < 0 {
				return
			}
		}
		if s := &l.steps[i]; len(s.Output) < 4*maxOutput {
			s.Output += e.Text
		}
	case "tool":
		var ok bool
		if i, ok = l.tools[e.ID]; !ok {
			if i = l.new("tool"); i < 0 {
				return
			}
			if l.tools == nil {
				l.tools = map[string]int{}
			}
			l.tools[e.ID] = i
		}
		s := &l.steps[i]
		for _, f := range []struct {
			to   *string
			from string
			max  int
		}{{&s.Title, e.Text, 500}, {&s.Input, e.Input, maxInput}, {&s.Output, e.Output, maxOutput}, {&s.Status, e.Status, 20}} {
			if f.from != "" {
				*f.to = shorten(f.from, f.max)
			}
		}
	default:
		return
	}
	l.changed[i] = true
}

// new adds a step and returns its index, or -1 if there are too many.
func (l *stepLog) new(kind string) int {
	if len(l.steps) >= maxSteps {
		return -1
	}
	l.apart = false
	l.steps = append(l.steps, step{Seq: len(l.steps) + 1, Kind: kind})
	return len(l.steps) - 1
}

// take returns steps that changed since they were last taken, the oldest first, as many as fit
// in a report.
func (l *stepLog) take() (out []step) {
	var ids []int
	for i := range l.changed {
		ids = append(ids, i)
	}
	slices.Sort(ids)
	size := 0
	for _, i := range ids {
		s := l.steps[i]
		s.Output = shorten(s.Output, maxOutput)
		if size += len(s.Title) + len(s.Input) + len(s.Output); size > maxReport && len(out) > 0 {
			break
		}
		out = append(out, s)
		delete(l.changed, i)
	}
	return out
}

func (l *stepLog) putBack(steps []step) {
	for _, s := range steps {
		l.changed[s.Seq-1] = true
	}
}

// shorten cuts the middle out of a long text: its start says what it is, and its end how it went.
func shorten(s string, max int) string {
	if len(s) <= max {
		return s
	}
	head, tail := max/2, len(s)-max/2
	for head > 0 && !utf8.RuneStart(s[head]) {
		head--
	}
	for tail < len(s) && !utf8.RuneStart(s[tail]) {
		tail++
	}
	return strings.TrimRight(s[:head], "\n") + "\n…\n" + strings.TrimLeft(s[tail:], "\n")
}
