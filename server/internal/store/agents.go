package store

import (
	"context"
	"encoding/json"
	"errors"
	"time"

	"github.com/jackc/pgx/v5"
)

// AgentConfig is how an agent works. The API key itself is never included.
type AgentConfig struct {
	Agent            string `json:"agent"`    // opencode, claude or codex
	Provider         string `json:"provider"` // openrouter, anthropic or openai
	Model            string `json:"model"`
	Instructions     string `json:"instructions"`
	TimeLimitMinutes int    `json:"time_limit_minutes"`
	// OpenKnow saves what it does in each task on the workspace's OpenKnow server.
	OpenKnow bool `json:"openknow"`
}

// Agent is a bot run by an AI coding agent.
type Agent struct {
	User
	AgentConfig
	WorkspaceID int64 `json:"workspace_id"`
	// KeyHint is the end of the API key, to tell keys apart.
	KeyHint string `json:"key_hint"`
	// Connections are other apps it can use. Only owners see their addresses.
	Connections []Connection `json:"connections"`
}

// Connection is an app an agent can use through its MCP server.
type Connection struct {
	Name      string `json:"name"`
	URL       string `json:"url,omitempty"`
	TokenHint string `json:"token_hint,omitempty"`
	Sealed    []byte `json:"-"` // the encrypted token; empty if it needs none
}

// storedConnection is a connection in the database, with its token.
type storedConnection struct {
	Connection
	Sealed []byte `json:"sealed"`
}

func connectionsJSON(list []Connection) []byte {
	out := make([]storedConnection, len(list))
	for i, c := range list {
		out[i] = storedConnection{c, c.Sealed}
	}
	b, _ := json.Marshal(out)
	return b
}

// Task states.
const (
	TaskQueued  = "queued"
	TaskRunning = "running"
	TaskDone    = "done"
	TaskStopped = "stopped"
	TaskFailed  = "failed"
)

// AgentTask is one piece of work for an agent, in one conversation.
type AgentTask struct {
	ID              int64
	BotID           int64
	ConversationID  int64
	StatusMessageID *int64
	StopRequested   bool
	StartedAt       *time.Time
}

// AgentInput is a message given to a task.
type AgentInput struct {
	ID        int64  `json:"id"`
	MessageID int64  `json:"message_id"`
	From      string `json:"from"` // the author's username
	Text      string `json:"text"`
}

const agentCols = userCols + `, b.workspace_id, a.agent, a.provider, a.model, a.instructions, a.time_limit_minutes, a.openknow, a.key_hint, a.connections`

const agentFrom = ` FROM agents a JOIN bots b ON b.user_id = a.bot_id JOIN users u ON u.id = a.bot_id `

func scanAgent(r pgx.Row, extra ...any) (Agent, error) {
	var a Agent
	var conns []byte
	var err error
	a.User, err = scanUser(r, append([]any{&a.WorkspaceID, &a.Agent, &a.Provider, &a.Model, &a.Instructions, &a.TimeLimitMinutes, &a.OpenKnow, &a.KeyHint, &conns}, extra...)...)
	if err != nil {
		return a, err
	}
	var stored []storedConnection
	err = json.Unmarshal(conns, &stored)
	a.Connections = make([]Connection, len(stored))
	for i, c := range stored {
		a.Connections[i] = c.Connection
		a.Connections[i].Sealed = c.Sealed
	}
	return a, err
}

// CreateAgent makes a bot with an agent's configuration. seal encrypts the API key and the
// connections' tokens for the new bot's id. Returns ErrConflict if the username is taken.
func (s *Store) CreateAgent(ctx context.Context, wsID, createdBy int64, username, displayName, webhookSecret string, c AgentConfig, keyHint string, seal func(botID int64) ([]byte, []Connection)) (Agent, error) {
	var id int64
	err := pgx.BeginFunc(ctx, s.db, func(tx pgx.Tx) (err error) {
		if id, err = createBot(ctx, tx, wsID, createdBy, username, displayName, nil, webhookSecret, nil); err != nil {
			return err
		}
		key, conns := seal(id)
		_, err = tx.Exec(ctx, `INSERT INTO agents (bot_id, agent, provider, model, instructions, time_limit_minutes, api_key, key_hint, connections, openknow)
			VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10)`, id, c.Agent, c.Provider, c.Model, c.Instructions, c.TimeLimitMinutes, key, keyHint, connectionsJSON(conns), c.OpenKnow)
		return err
	})
	if err != nil {
		return Agent{}, err
	}
	return s.Agent(ctx, id)
}

func (s *Store) Agent(ctx context.Context, id int64) (Agent, error) {
	a, err := scanAgent(s.db.QueryRow(ctx, `SELECT `+agentCols+agentFrom+`WHERE a.bot_id = $1 AND b.removed_at IS NULL`, id))
	if errors.Is(err, pgx.ErrNoRows) {
		return a, ErrNotFound
	}
	return a, err
}

func (s *Store) Agents(ctx context.Context, wsID int64) ([]Agent, error) {
	rows, err := s.db.Query(ctx, `SELECT `+agentCols+agentFrom+`WHERE b.workspace_id = $1 AND b.removed_at IS NULL ORDER BY u.username`, wsID)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, func(r pgx.CollectableRow) (Agent, error) { return scanAgent(r) })
}

// RemovedAgent is the record of an agent that was removed.
type RemovedAgent struct {
	Agent
	RemovedAt time.Time `json:"removed_at"`
	RemovedBy string    `json:"removed_by"` // display name
	Tasks     int       `json:"tasks"`      // how many it was given
}

// RemovedAgents lists a workspace's removed agents, the latest first.
func (s *Store) RemovedAgents(ctx context.Context, wsID int64) ([]RemovedAgent, error) {
	rows, err := s.db.Query(ctx, `SELECT `+agentCols+`, b.removed_at, COALESCE(r.display_name, ''),
		(SELECT count(*) FROM agent_tasks t WHERE t.bot_id = a.bot_id)::int`+agentFrom+`
		LEFT JOIN users r ON r.id = b.removed_by
		WHERE b.workspace_id = $1 AND b.removed_at IS NOT NULL ORDER BY b.removed_at DESC`, wsID)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, func(r pgx.CollectableRow) (a RemovedAgent, err error) {
		a.Agent, err = scanAgent(r, &a.RemovedAt, &a.RemovedBy, &a.Tasks)
		a.RemovedAt = a.RemovedAt.UTC()
		return a, err
	})
}

// UpdateAgent replaces the agent's name and configuration, and its API key and connections if given.
func (s *Store) UpdateAgent(ctx context.Context, id int64, displayName string, c AgentConfig, sealedKey []byte, keyHint string, conns []Connection) (Agent, error) {
	err := pgx.BeginFunc(ctx, s.db, func(tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, `UPDATE users SET display_name = $2 WHERE id = $1`, id, displayName); err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `UPDATE agents SET agent = $2, provider = $3, model = $4, instructions = $5, time_limit_minutes = $6, openknow = $7
			WHERE bot_id = $1`, id, c.Agent, c.Provider, c.Model, c.Instructions, c.TimeLimitMinutes, c.OpenKnow); err != nil {
			return err
		}
		if conns != nil {
			if _, err := tx.Exec(ctx, `UPDATE agents SET connections = $2 WHERE bot_id = $1`, id, connectionsJSON(conns)); err != nil {
				return err
			}
		}
		if sealedKey == nil {
			return nil
		}
		_, err := tx.Exec(ctx, `UPDATE agents SET api_key = $2, key_hint = $3 WHERE bot_id = $1`, id, sealedKey, keyHint)
		return err
	})
	if err != nil {
		return Agent{}, err
	}
	return s.Agent(ctx, id)
}

// ConversationAgents returns the agents in a conversation.
func (s *Store) ConversationAgents(ctx context.Context, convID int64) ([]Agent, error) {
	rows, err := s.db.Query(ctx, `SELECT `+agentCols+agentFrom+`
		JOIN conversation_members cm ON cm.user_id = a.bot_id AND cm.conversation_id = $1`, convID)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, func(r pgx.CollectableRow) (Agent, error) { return scanAgent(r) })
}

const taskCols = `t.id, t.bot_id, t.conversation_id, t.status_message_id, t.stop_requested, t.started_at`

func scanTask(r pgx.Row, extra ...any) (AgentTask, error) {
	var t AgentTask
	err := r.Scan(append([]any{&t.ID, &t.BotID, &t.ConversationID, &t.StatusMessageID, &t.StopRequested, &t.StartedAt}, extra...)...)
	if errors.Is(err, pgx.ErrNoRows) {
		return t, ErrNotFound
	}
	return t, err
}

// AddAgentInput gives a message to the agent's current task in the conversation, or to a new
// task (created is true) if it has none.
func (s *Store) AddAgentInput(ctx context.Context, botID int64, m Message) (taskID int64, created bool, err error) {
	add := func() error {
		return pgx.BeginFunc(ctx, s.db, func(tx pgx.Tx) error {
			created = false
			// The lock keeps the task from finishing without seeing this message.
			err := tx.QueryRow(ctx, `SELECT id FROM agent_tasks WHERE bot_id = $1 AND conversation_id = $2
				AND state IN ('queued', 'running') FOR UPDATE`, botID, m.ConversationID).Scan(&taskID)
			if errors.Is(err, pgx.ErrNoRows) {
				created = true
				err = tx.QueryRow(ctx, `INSERT INTO agent_tasks (bot_id, conversation_id, requested_by) VALUES ($1, $2, $3)
					RETURNING id`, botID, m.ConversationID, m.AuthorID).Scan(&taskID)
			}
			if err != nil {
				return err
			}
			_, err = tx.Exec(ctx, `INSERT INTO agent_inputs (task_id, message_id) VALUES ($1, $2)`, taskID, m.ID)
			return err
		})
	}
	if err = add(); isUniqueViolation(err) {
		err = add() // another server started a task at the same moment
	}
	return taskID, created, err
}

func (s *Store) SetTaskStatusMessage(ctx context.Context, taskID, msgID int64) error {
	_, err := s.db.Exec(ctx, `UPDATE agent_tasks SET status_message_id = $2 WHERE id = $1`, taskID, msgID)
	return err
}

// StopAgentTask asks the runner to stop the agent's task in a conversation, or ends the task
// right away if no runner has it yet (ended is true). Returns ErrNotFound if there's no task, or
// if taskID isn't 0 and it's another one.
func (s *Store) StopAgentTask(ctx context.Context, botID, convID, taskID int64) (t AgentTask, ended bool, err error) {
	var state string
	t, err = scanTask(s.db.QueryRow(ctx, `UPDATE agent_tasks t SET stop_requested = true,
			state = CASE WHEN state = 'queued' THEN 'stopped' ELSE state END,
			finished_at = CASE WHEN state = 'queued' THEN now() END
		WHERE bot_id = $1 AND conversation_id = $2 AND ($3::bigint = 0 OR id = $3) AND state IN ('queued', 'running')
		RETURNING `+taskCols+`, t.state`, botID, convID, taskID), &state)
	return t, state == TaskStopped, err
}

// ClaimAgentTask gives the oldest waiting task to a runner, with the agent's encrypted API key.
// Returns ErrNotFound if nothing is waiting.
func (s *Store) ClaimAgentTask(ctx context.Context, runner string) (t AgentTask, sealedKey []byte, err error) {
	t, err = scanTask(s.db.QueryRow(ctx, `UPDATE agent_tasks t SET state = 'running', runner = $1, seen_at = now(), started_at = now()
		FROM agents a WHERE a.bot_id = t.bot_id AND t.id = (SELECT q.id FROM agent_tasks q JOIN bots b ON b.user_id = q.bot_id
			WHERE q.state = 'queued' AND b.removed_at IS NULL ORDER BY q.id LIMIT 1 FOR UPDATE OF q SKIP LOCKED)
		RETURNING `+taskCols+`, a.api_key`, runner), &sealedKey)
	return t, sealedKey, err
}

// SeenAgentTask records that the runner is still working on a task. Returns ErrNotFound if the
// task isn't the runner's any more (it ended, or the agent was removed from the conversation).
func (s *Store) SeenAgentTask(ctx context.Context, id int64, runner string) (AgentTask, error) {
	return scanTask(s.db.QueryRow(ctx, `UPDATE agent_tasks t SET seen_at = now()
		WHERE id = $1 AND runner = $2 AND state = 'running' AND EXISTS (SELECT 1 FROM conversation_members cm
			WHERE cm.conversation_id = t.conversation_id AND cm.user_id = t.bot_id)
		RETURNING `+taskCols, id, runner))
}

// AgentInputs returns the messages given to a task after the input with id after.
func (s *Store) AgentInputs(ctx context.Context, taskID, after int64) ([]AgentInput, error) {
	rows, err := s.db.Query(ctx, `SELECT i.id, m.id, u.username, m.body FROM agent_inputs i JOIN messages m ON m.id = i.message_id
		JOIN users u ON u.id = m.author_id WHERE i.task_id = $1 AND i.id > $2 AND m.deleted_at IS NULL ORDER BY i.id`, taskID, after)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, func(r pgx.CollectableRow) (AgentInput, error) {
		var i AgentInput
		return i, r.Scan(&i.ID, &i.MessageID, &i.From, &i.Text)
	})
}

// saveSession marks a task that ends (agent_tasks t) to be saved on OpenKnow, if its agent's are.
// Tasks from before the workspace was connected never are.
const saveSession = `session_state = CASE WHEN (SELECT a.openknow AND EXISTS (SELECT 1 FROM openknow o WHERE o.workspace_id = b.workspace_id)
	FROM agents a JOIN bots b ON b.user_id = a.bot_id WHERE a.bot_id = t.bot_id) THEN 'waiting' ELSE '' END, session_next = now()`

// FinishAgentTask ends a runner's task. A task isn't done while it has messages the runner
// hasn't seen (after input id after): then finished is false and the runner carries on.
func (s *Store) FinishAgentTask(ctx context.Context, id int64, runner, state string, after int64) (t AgentTask, finished bool, err error) {
	err = pgx.BeginFunc(ctx, s.db, func(tx pgx.Tx) error {
		t, err = scanTask(tx.QueryRow(ctx, `SELECT `+taskCols+` FROM agent_tasks t
			WHERE id = $1 AND runner = $2 AND state = 'running' FOR UPDATE`, id, runner))
		if err != nil {
			return err
		}
		if state == TaskDone && !t.StopRequested {
			var more bool
			if err := tx.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM agent_inputs i JOIN messages m ON m.id = i.message_id
				WHERE i.task_id = $1 AND i.id > $2 AND m.deleted_at IS NULL)`, id, after).Scan(&more); err != nil || more {
				return err
			}
		}
		finished = true
		_, err := tx.Exec(ctx, `UPDATE agent_tasks t SET state = $2, finished_at = now(), `+saveSession+` WHERE id = $1`, id, state)
		return err
	})
	return t, finished && err == nil, err
}

// ExpireAgentTasks fails tasks whose runner has gone quiet, and tasks no runner ever took.
func (s *Store) ExpireAgentTasks(ctx context.Context, quiet, waiting time.Duration) ([]AgentTask, error) {
	rows, err := s.db.Query(ctx, `UPDATE agent_tasks t SET state = 'failed', finished_at = now(), `+saveSession+`
		WHERE (state = 'running' AND seen_at < now() - $1::interval) OR (state = 'queued' AND created_at < now() - $2::interval)
		RETURNING `+taskCols, quiet, waiting)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, func(r pgx.CollectableRow) (AgentTask, error) { return scanTask(r) })
}

// SetMessageBody changes a message without marking it edited, for progress messages. ok is
// false if the message was deleted or already says that.
func (s *Store) SetMessageBody(ctx context.Context, id int64, body string) (m Message, ok bool, err error) {
	tag, err := s.db.Exec(ctx, `UPDATE messages SET body = $2 WHERE id = $1 AND deleted_at IS NULL AND body <> $2`, id, body)
	if err != nil || tag.RowsAffected() == 0 {
		return m, false, err
	}
	m, err = s.Message(ctx, id)
	return m, err == nil, err
}
