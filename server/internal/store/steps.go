package store

import (
	"context"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
)

// AgentWork is the agent task whose progress a message shows.
type AgentWork struct {
	TaskID   int64  `json:"task_id"`
	State    string `json:"state"`    // queued, running, done, stopped or failed
	Stopping bool   `json:"stopping"` // someone asked it to stop
	// Session says whether what it did was saved on OpenKnow: waiting, saved or failed, or empty if
	// it isn't to be. SessionURL is where, and SessionError why not.
	Session      string `json:"session"`
	SessionURL   string `json:"session_url"`
	SessionError string `json:"session_error"`
}

// AgentStep is one thing an agent did in a task. Seq orders them; a step can still change while
// the task runs.
type AgentStep struct {
	Seq  int    `json:"seq"`
	Kind string `json:"kind"` // thought, text (what it said) or tool
	// Title is what a tool is doing, or empty.
	Title  string `json:"title"`
	Input  string `json:"input"`
	Output string `json:"output"` // what the tool answered, or the text of a thought or text
	Status string `json:"status"` // for tools: pending, in_progress, completed or failed
}

// SaveAgentSteps adds steps to a task, or replaces the ones it has.
func (s *Store) SaveAgentSteps(ctx context.Context, taskID int64, steps []AgentStep) error {
	b := &pgx.Batch{}
	clean := func(s string) string { return strings.ReplaceAll(s, "\x00", "") } // Postgres can't store these
	for _, x := range steps {
		b.Queue(`INSERT INTO agent_steps (task_id, seq, kind, title, input, output, status) VALUES ($1, $2, $3, $4, $5, $6, $7)
			ON CONFLICT (task_id, seq) DO UPDATE SET title = excluded.title, input = excluded.input, output = excluded.output, status = excluded.status`,
			taskID, x.Seq, x.Kind, clean(x.Title), clean(x.Input), clean(x.Output), clean(x.Status))
	}
	return s.db.SendBatch(ctx, b).Close()
}

// AgentSteps returns a task's steps in order. Deleting the message that shows the task hides them.
func (s *Store) AgentSteps(ctx context.Context, taskID int64) ([]AgentStep, error) {
	rows, err := s.db.Query(ctx, `SELECT s.seq, s.kind, s.title, s.input, s.output, s.status FROM agent_steps s JOIN agent_tasks t ON t.id = s.task_id
		WHERE s.task_id = $1 AND NOT EXISTS (SELECT 1 FROM messages m WHERE m.id = t.status_message_id AND m.deleted_at IS NOT NULL)
		ORDER BY s.seq`, taskID)
	if err != nil {
		return nil, err
	}
	return pgx.AppendRows([]AgentStep{}, rows, pgx.RowToStructByPos[AgentStep])
}

// DeleteOldAgentSteps removes the steps of tasks that ended longer ago than age.
func (s *Store) DeleteOldAgentSteps(ctx context.Context, age time.Duration) error {
	_, err := s.db.Exec(ctx, `DELETE FROM agent_steps s USING agent_tasks t WHERE t.id = s.task_id AND t.finished_at < now() - $1::interval`, age)
	return err
}

// AgentTask returns a task and the workspace its agent belongs to.
func (s *Store) AgentTask(ctx context.Context, id int64) (t AgentTask, wsID int64, err error) {
	t, err = scanTask(s.db.QueryRow(ctx, `SELECT `+taskCols+`, b.workspace_id FROM agent_tasks t JOIN bots b ON b.user_id = t.bot_id WHERE t.id = $1`, id), &wsID)
	return t, wsID, err
}

// AgentWatchers returns who can see what an agent does in a task: the owners and members of its
// workspace who can read the conversation. Guests can't, since steps show the agent's files and
// what other apps told it.
func (s *Store) AgentWatchers(ctx context.Context, taskID int64) ([]int64, error) {
	rows, err := s.db.Query(ctx, `SELECT wm.user_id FROM agent_tasks t JOIN bots b ON b.user_id = t.bot_id JOIN conversations c ON c.id = t.conversation_id
		JOIN workspace_members wm ON wm.workspace_id = b.workspace_id AND wm.role IN ('owner', 'member')
		WHERE t.id = $1 AND (c.kind = 'task' OR EXISTS (SELECT 1 FROM conversation_members cm WHERE cm.conversation_id = c.id AND cm.user_id = wm.user_id))`, taskID)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, pgx.RowTo[int64])
}
