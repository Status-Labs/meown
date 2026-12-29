package store

import (
	"context"
	"errors"
	"time"

	"github.com/jackc/pgx/v5"
)

// OpenKnow is where a workspace saves what its agents did, and who can read it there.
type OpenKnow struct {
	URL       string   `json:"url"`
	Account   string   `json:"account"` // the bot's email address there
	TokenHint string   `json:"token_hint"`
	Readers   []string `json:"readers"` // sorted email addresses
	Team      bool     `json:"team"`    // everyone on that server's team
	Sealed    []byte   `json:"-"`
}

func (s *Store) OpenKnow(ctx context.Context, wsID int64) (o OpenKnow, err error) {
	err = s.db.QueryRow(ctx, `SELECT url, account, token_hint, readers, team, token FROM openknow WHERE workspace_id = $1`, wsID).
		Scan(&o.URL, &o.Account, &o.TokenHint, &o.Readers, &o.Team, &o.Sealed)
	if errors.Is(err, pgx.ErrNoRows) {
		err = ErrNotFound
	}
	return o, err
}

func (s *Store) SetOpenKnow(ctx context.Context, wsID int64, o OpenKnow) error {
	_, err := s.db.Exec(ctx, `INSERT INTO openknow (workspace_id, url, account, token_hint, readers, team, token) VALUES ($1, $2, $3, $4, $5, $6, $7)
		ON CONFLICT (workspace_id) DO UPDATE SET url = excluded.url, account = excluded.account, token_hint = excluded.token_hint,
			readers = excluded.readers, team = excluded.team, token = excluded.token`,
		wsID, o.URL, o.Account, o.TokenHint, o.Readers, o.Team, o.Sealed)
	return err
}

// DeleteOpenKnow disconnects a workspace. Saved sessions stay on OpenKnow, with their readers.
func (s *Store) DeleteOpenKnow(ctx context.Context, wsID int64) error {
	return pgx.BeginFunc(ctx, s.db, func(tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, `UPDATE agent_tasks t SET session_id = NULL, session_state = CASE WHEN session_state = 'waiting' THEN '' ELSE session_state END
			FROM bots b WHERE b.user_id = t.bot_id AND b.workspace_id = $1`, wsID); err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `UPDATE agents a SET openknow = false FROM bots b WHERE b.user_id = a.bot_id AND b.workspace_id = $1`, wsID); err != nil {
			return err
		}
		_, err := tx.Exec(ctx, `DELETE FROM openknow WHERE workspace_id = $1`, wsID)
		return err
	})
}

// SessionJob is a finished task to save on OpenKnow, or one saved there whose readers changed.
type SessionJob struct {
	TaskID      int64
	WorkspaceID int64
	Agent       string
	Model       string
	SessionID   *string // set if it's saved already
	Readers     []string
	Team        bool
	Tries       int
}

// NextSession returns a job and puts it off for a while, so that no other server takes it and a
// failure is tried again later. Returns ErrNotFound if there's none.
func (s *Store) NextSession(ctx context.Context) (j SessionJob, err error) {
	err = s.db.QueryRow(ctx, `UPDATE agent_tasks t SET session_tries = t.session_tries + 1,
			session_next = now() + least(power(2, t.session_tries), 60) * interval '1 minute'
		FROM agents a, bots b WHERE a.bot_id = t.bot_id AND b.user_id = t.bot_id AND t.id = (
			SELECT q.id FROM agent_tasks q JOIN bots qb ON qb.user_id = q.bot_id JOIN openknow o ON o.workspace_id = qb.workspace_id
			WHERE q.session_next <= now() AND (q.session_state = 'waiting'
				OR q.session_id IS NOT NULL AND (q.session_readers <> o.readers OR q.session_team <> o.team))
			ORDER BY q.session_next LIMIT 1 FOR UPDATE OF q SKIP LOCKED)
		RETURNING t.id, b.workspace_id, a.agent, a.model, t.session_id, t.session_readers, t.session_team, t.session_tries`).
		Scan(&j.TaskID, &j.WorkspaceID, &j.Agent, &j.Model, &j.SessionID, &j.Readers, &j.Team, &j.Tries)
	if errors.Is(err, pgx.ErrNoRows) {
		err = ErrNotFound
	}
	return j, err
}

// RetrySessions makes changed readers apply now, even after earlier failures.
func (s *Store) RetrySessions(ctx context.Context, wsID int64) error {
	_, err := s.db.Exec(ctx, `UPDATE agent_tasks t SET session_tries = 0, session_next = now() FROM bots b
		WHERE b.user_id = t.bot_id AND b.workspace_id = $1 AND (t.session_state = 'waiting' OR t.session_id IS NOT NULL)`, wsID)
	return err
}

// SessionSaved records where a task's session is and who can read it.
func (s *Store) SessionSaved(ctx context.Context, taskID int64, id, url string, readers []string, team bool) error {
	_, err := s.db.Exec(ctx, `UPDATE agent_tasks SET session_state = 'saved', session_id = $2, session_url = $3, session_readers = $4, session_team = $5,
		session_error = '', session_tries = 0, session_next = now() WHERE id = $1`, taskID, id, url, readers, team)
	return err
}

// SessionReaders records who can read a saved session now.
func (s *Store) SessionReaders(ctx context.Context, taskID int64, readers []string, team bool) error {
	_, err := s.db.Exec(ctx, `UPDATE agent_tasks SET session_readers = $2, session_team = $3, session_tries = 0, session_next = now() WHERE id = $1`,
		taskID, readers, team)
	return err
}

// SessionGone forgets a session that was unshared on OpenKnow: nobody can read it any more.
func (s *Store) SessionGone(ctx context.Context, taskID int64) error {
	_, err := s.db.Exec(ctx, `UPDATE agent_tasks SET session_id = NULL, session_url = '', session_state = '' WHERE id = $1`, taskID)
	return err
}

// SessionFailed gives up on saving a session. why is shown to people; if it's empty, there was
// nothing to save.
func (s *Store) SessionFailed(ctx context.Context, taskID int64, why string) error {
	_, err := s.db.Exec(ctx, `UPDATE agent_tasks SET session_state = CASE WHEN $2 = '' THEN '' ELSE 'failed' END, session_error = $2 WHERE id = $1`, taskID, why)
	return err
}

// UnsyncedSessions counts saved sessions whose readers aren't up to date yet.
func (s *Store) UnsyncedSessions(ctx context.Context, wsID int64) (n int, err error) {
	err = s.db.QueryRow(ctx, `SELECT count(*) FROM agent_tasks t JOIN bots b ON b.user_id = t.bot_id JOIN openknow o ON o.workspace_id = b.workspace_id
		WHERE b.workspace_id = $1 AND t.session_id IS NOT NULL AND (t.session_readers <> o.readers OR t.session_team <> o.team)`, wsID).Scan(&n)
	return n, err
}

// SessionPart is a message given to an agent (From is set), or a step it took.
type SessionPart struct {
	At   time.Time
	From string
	AgentStep
}

// SessionParts returns what people asked in a task and what the agent did, in order. It's empty
// if the message that shows the task was deleted.
func (s *Store) SessionParts(ctx context.Context, taskID int64) ([]SessionPart, error) {
	rows, err := s.db.Query(ctx, `SELECT p.* FROM (
			SELECT m.created_at AS at, u.username AS who, 0 AS seq, '' AS kind, '' AS title, '' AS input, m.body AS output, '' AS status
			FROM agent_inputs i JOIN messages m ON m.id = i.message_id JOIN users u ON u.id = m.author_id
			WHERE i.task_id = $1 AND m.deleted_at IS NULL
			UNION ALL SELECT created_at, '', seq, kind, title, input, output, status FROM agent_steps WHERE task_id = $1) p
		WHERE NOT EXISTS (SELECT 1 FROM agent_tasks t JOIN messages m ON m.id = t.status_message_id WHERE t.id = $1 AND m.deleted_at IS NOT NULL)
		ORDER BY p.at, p.seq`, taskID)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, func(r pgx.CollectableRow) (p SessionPart, err error) {
		err = r.Scan(&p.At, &p.From, &p.Seq, &p.Kind, &p.Title, &p.Input, &p.Output, &p.Status)
		return p, err
	})
}
