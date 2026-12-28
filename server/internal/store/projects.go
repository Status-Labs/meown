package store

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/jackc/pgx/v5"
)

var (
	Statuses   = []string{"todo", "doing", "blocked", "done", "dropped"}
	Priorities = []string{"high", "normal", "low"}
)

// InputError is a mistake in what the caller asked for. Its text is for them.
type InputError string

func (e InputError) Error() string { return string(e) }

func inputErrorf(format string, args ...any) error { return InputError(fmt.Sprintf(format, args...)) }

// Project is a board of tasks in a workspace. Its owners and members can all use it.
type Project struct {
	ID          int64  `json:"id"`
	WorkspaceID int64  `json:"workspace_id"`
	Key         string `json:"key"` // starts its tasks' refs, like WEM-12
	Name        string `json:"name"`
	Archived    bool   `json:"archived"`
	Bots        []User `json:"bots"` // the bots and AI agents that can use it
}

type Task struct {
	ID        int64  `json:"id"`
	ProjectID int64  `json:"project_id"`
	Number    int64  `json:"number"`
	Ref       string `json:"ref"` // like WEM-12
	// ConversationID is the task's discussion. Its members follow the task.
	ConversationID int64       `json:"conversation_id"`
	Title          string      `json:"title"`
	Body           string      `json:"body"`
	Status         string      `json:"status"`   // todo, doing, blocked, done or dropped
	Priority       string      `json:"priority"` // high, normal or low
	Assignee       *User       `json:"assignee"`
	CreatedBy      User        `json:"created_by"`
	Source         *TaskSource `json:"source"`
	CreatedAt      time.Time   `json:"created_at"`
	UpdatedAt      time.Time   `json:"updated_at"`
	ClosedAt       *time.Time  `json:"closed_at"`
}

// TaskSource is the message a task was made from.
type TaskSource struct {
	ConversationID int64 `json:"conversation_id"`
	MessageID      int64 `json:"message_id"`
}

// TaskEvent is one change to a task: each field with its old and new value.
type TaskEvent struct {
	Actor     User                  `json:"actor"`
	Change    map[string][2]*string `json:"change"`
	CreatedAt time.Time             `json:"created_at"`
}

// TaskInput has the fields to set. Leave a field out to keep it, or to use its default.
type TaskInput struct {
	Title    *string `json:"title,omitempty"`
	Body     *string `json:"body,omitempty"`
	Status   *string `json:"status,omitempty"`
	Priority *string `json:"priority,omitempty"`
	// Assignee is a username. Empty for nobody.
	Assignee *string `json:"assignee,omitempty"`
}

func (in *TaskInput) check() error {
	for _, s := range []*string{in.Title, in.Body, in.Assignee} {
		if s != nil {
			if *s = strings.TrimSpace(*s); !utf8.ValidString(*s) || strings.ContainsRune(*s, 0) {
				return inputErrorf("that text has characters that can't be saved")
			}
		}
	}
	if in.Title != nil && (*in.Title == "" || utf8.RuneCountInString(*in.Title) > 200) {
		return inputErrorf("a task's title must be 1-200 characters")
	}
	if in.Body != nil && utf8.RuneCountInString(*in.Body) > 20000 {
		return inputErrorf("a task's description can be at most 20000 characters")
	}
	if in.Status != nil && !slices.Contains(Statuses, *in.Status) {
		return inputErrorf("status must be one of: %s", strings.Join(Statuses, ", "))
	}
	if in.Priority != nil && !slices.Contains(Priorities, *in.Priority) {
		return inputErrorf("priority must be one of: %s", strings.Join(Priorities, ", "))
	}
	return nil
}

func closed(status string) bool { return status == "done" || status == "dropped" }

var projectKeyRE = regexp.MustCompile(`^[A-Z][A-Z0-9]{1,9}$`)

// ---- projects ----

// projectFrom selects the projects a user ($1) can use: owners and members have all of their
// workspace's, bots only the ones they were added to, and guests none.
const projectFrom = ` FROM projects p JOIN workspace_members wm ON wm.workspace_id = p.workspace_id AND wm.user_id = $1
	AND (wm.role IN ('owner', 'member') OR wm.role = 'bot' AND EXISTS
		(SELECT 1 FROM project_bots pb WHERE pb.project_id = p.id AND pb.bot_id = $1)) `

const projectCols = `p.id, p.workspace_id, p.key, p.name, p.archived_at IS NOT NULL,
	(SELECT COALESCE(json_agg(` + userJSON + ` ORDER BY u.username), '[]') FROM project_bots pb JOIN users u ON u.id = pb.bot_id WHERE pb.project_id = p.id)`

func scanProject(r pgx.CollectableRow) (Project, error) {
	var p Project
	var bots []byte
	if err := r.Scan(&p.ID, &p.WorkspaceID, &p.Key, &p.Name, &p.Archived, &bots); err != nil {
		return p, err
	}
	return p, json.Unmarshal(bots, &p.Bots)
}

// Projects lists the projects a user can use.
func (s *Store) Projects(ctx context.Context, userID int64) ([]Project, error) {
	rows, err := s.db.Query(ctx, `SELECT `+projectCols+projectFrom+`ORDER BY p.name, p.id`, userID)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, scanProject)
}

// Project returns ErrNotFound if the user can't use it.
func (s *Store) Project(ctx context.Context, userID, id int64) (Project, error) {
	rows, err := s.db.Query(ctx, `SELECT `+projectCols+projectFrom+`WHERE p.id = $2`, userID, id)
	if err != nil {
		return Project{}, err
	}
	p, err := pgx.CollectExactlyOneRow(rows, scanProject)
	if errors.Is(err, pgx.ErrNoRows) {
		return p, ErrNotFound
	}
	return p, err
}

func projectName(name string) (string, error) {
	name = strings.TrimSpace(name)
	if n := utf8.RuneCountInString(name); n < 1 || n > 64 || !utf8.ValidString(name) || strings.ContainsRune(name, 0) {
		return "", inputErrorf("a project's name must be 1-64 characters")
	}
	return name, nil
}

func setProjectBots(ctx context.Context, tx pgx.Tx, id int64, bots []int64) error {
	if bots == nil {
		bots = []int64{}
	}
	if _, err := tx.Exec(ctx, `DELETE FROM project_bots WHERE project_id = $1 AND bot_id <> ALL($2)`, id, bots); err != nil {
		return err
	}
	_, err := tx.Exec(ctx, `INSERT INTO project_bots (project_id, bot_id) SELECT p.id, b.user_id FROM projects p
		JOIN bots b ON b.workspace_id = p.workspace_id AND b.removed_at IS NULL WHERE p.id = $1 AND b.user_id = ANY($2)
		ON CONFLICT DO NOTHING`, id, bots)
	if err != nil {
		return err
	}
	// Bots that lost the project leave its tasks, which also ends what agents were doing there. Their
	// comments keep a name.
	_, err = tx.Exec(ctx, `WITH gone AS (DELETE FROM conversation_members cm USING tasks t, users u
		WHERE t.project_id = $1 AND cm.conversation_id = t.conversation_id AND u.id = cm.user_id AND u.is_bot AND u.id <> ALL($2)
		RETURNING cm.conversation_id, cm.user_id)
		INSERT INTO former_members (conversation_id, user_id, left_at) SELECT conversation_id, user_id, now() FROM gone
		ON CONFLICT (conversation_id, user_id) DO UPDATE SET left_at = now()`, id, bots)
	if err != nil {
		return err
	}
	_, err = tx.Exec(ctx, `UPDATE tasks t SET assignee_id = NULL FROM users u
		WHERE t.project_id = $1 AND t.closed_at IS NULL AND u.id = t.assignee_id AND u.is_bot AND u.id <> ALL($2)`, id, bots)
	return err
}

func (s *Store) CreateProject(ctx context.Context, userID, wsID int64, key, name string, bots []int64) (Project, error) {
	key = strings.ToUpper(strings.TrimSpace(key))
	if !projectKeyRE.MatchString(key) {
		return Project{}, inputErrorf("a project's key must be 2-10 letters or digits, starting with a letter, like WEM")
	}
	name, err := projectName(name)
	if err != nil {
		return Project{}, err
	}
	var id int64
	err = pgx.BeginFunc(ctx, s.db, func(tx pgx.Tx) error {
		if err := tx.QueryRow(ctx, `INSERT INTO projects (workspace_id, key, name, created_by) VALUES ($1, $2, $3, $4) RETURNING id`,
			wsID, key, name, userID).Scan(&id); err != nil {
			return err
		}
		return setProjectBots(ctx, tx, id, bots)
	})
	if isUniqueViolation(err) {
		return Project{}, inputErrorf("this workspace already has a project with the key %s", key)
	}
	if err != nil {
		return Project{}, err
	}
	return s.Project(ctx, userID, id)
}

// UpdateProject changes the given fields. Its key stays, since refs to tasks are written down.
func (s *Store) UpdateProject(ctx context.Context, userID, id int64, name *string, bots *[]int64, archived *bool) (Project, error) {
	err := pgx.BeginFunc(ctx, s.db, func(tx pgx.Tx) error {
		if name != nil {
			n, err := projectName(*name)
			if err != nil {
				return err
			}
			if _, err := tx.Exec(ctx, `UPDATE projects SET name = $2 WHERE id = $1`, id, n); err != nil {
				return err
			}
		}
		if archived != nil {
			if _, err := tx.Exec(ctx, `UPDATE projects SET archived_at = CASE WHEN $2 THEN COALESCE(archived_at, now()) END WHERE id = $1`, id, *archived); err != nil {
				return err
			}
		}
		if bots != nil {
			return setProjectBots(ctx, tx, id, *bots)
		}
		return nil
	})
	if err != nil {
		return Project{}, err
	}
	return s.Project(ctx, userID, id)
}

// ProjectPeople returns who hears about changes to a workspace's projects: its owners and members.
func (s *Store) ProjectPeople(ctx context.Context, wsID int64) ([]int64, error) {
	rows, err := s.db.Query(ctx, `SELECT user_id FROM workspace_members WHERE workspace_id = $1 AND role IN ('owner', 'member')`, wsID)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, pgx.RowTo[int64])
}

// ---- tasks ----

const taskSelect = `SELECT t.id, t.project_id, t.number, p.key || '-' || t.number, t.conversation_id, t.title, t.body, t.status, t.priority,
	(SELECT ` + userJSON + ` FROM users u WHERE u.id = t.assignee_id), (SELECT ` + userJSON + ` FROM users u WHERE u.id = t.created_by),
	(SELECT json_build_object('conversation_id', m.conversation_id, 'message_id', m.id) FROM messages m WHERE m.id = t.source_message_id AND m.deleted_at IS NULL),
	t.created_at, t.updated_at, t.closed_at FROM tasks t JOIN projects p ON p.id = t.project_id `

func scanProjectTask(r pgx.CollectableRow) (Task, error) {
	var t Task
	var assignee, creator, source []byte
	if err := r.Scan(&t.ID, &t.ProjectID, &t.Number, &t.Ref, &t.ConversationID, &t.Title, &t.Body, &t.Status, &t.Priority,
		&assignee, &creator, &source, &t.CreatedAt, &t.UpdatedAt, &t.ClosedAt); err != nil {
		return t, err
	}
	t.CreatedAt, t.UpdatedAt = t.CreatedAt.UTC(), t.UpdatedAt.UTC()
	if t.ClosedAt != nil {
		c := t.ClosedAt.UTC()
		t.ClosedAt = &c
	}
	if assignee != nil {
		t.Assignee = new(User)
		if err := json.Unmarshal(assignee, t.Assignee); err != nil {
			return t, err
		}
	}
	if source != nil {
		t.Source = new(TaskSource)
		if err := json.Unmarshal(source, t.Source); err != nil {
			return t, err
		}
	}
	return t, json.Unmarshal(creator, &t.CreatedBy)
}

type querier interface {
	Query(ctx context.Context, sql string, args ...any) (pgx.Rows, error)
}

func oneTask(ctx context.Context, q querier, where string, args ...any) (Task, error) {
	rows, err := q.Query(ctx, taskSelect+where, args...)
	if err != nil {
		return Task{}, err
	}
	t, err := pgx.CollectExactlyOneRow(rows, scanProjectTask)
	if errors.Is(err, pgx.ErrNoRows) {
		return t, ErrNotFound
	}
	return t, err
}

func (s *Store) Task(ctx context.Context, projectID, number int64) (Task, error) {
	return oneTask(ctx, s.db, `WHERE t.project_id = $1 AND t.number = $2`, projectID, number)
}

// TaskOf returns the task that a conversation is the discussion of, or ErrNotFound.
func (s *Store) TaskOf(ctx context.Context, convID int64) (Task, error) {
	return oneTask(ctx, s.db, `WHERE t.conversation_id = $1`, convID)
}

// ParseRef splits a ref like WEM-12.
func ParseRef(ref string) (key string, number int64, ok bool) {
	key, num, _ := strings.Cut(strings.ToUpper(strings.TrimSpace(ref)), "-")
	number, err := strconv.ParseInt(num, 10, 64)
	return key, number, err == nil && number > 0 && projectKeyRE.MatchString(key)
}

// TaskFilter narrows Tasks. Empty fields don't filter.
type TaskFilter struct {
	Status   string // one of Statuses, or "open" for not done or dropped
	Assignee string // username
	Query    string // text in the title or description, ignoring case
	Limit    int    // closed tasks to include, at most; the default is 100
}

// Tasks lists projects' tasks: open ones by priority, then closed ones with the latest first.
func (s *Store) Tasks(ctx context.Context, projects []int64, f TaskFilter) ([]Task, error) {
	if f.Status != "" && f.Status != "open" && !slices.Contains(Statuses, f.Status) {
		return nil, inputErrorf("status must be one of: %s, open", strings.Join(Statuses, ", "))
	}
	if f.Limit <= 0 || f.Limit > 500 {
		f.Limit = 100
	}
	const where = `WHERE t.project_id = ANY($1) AND ($2 = '' OR t.status = $2 OR $2 = 'open' AND t.closed_at IS NULL)
		AND ($3 = '' OR t.assignee_id = (SELECT id FROM users WHERE username = $3))
		AND ($4 = '' OR strpos(lower(t.title || ' ' || t.body), lower($4)) > 0) `
	args := []any{projects, f.Status, strings.ToLower(strings.TrimPrefix(f.Assignee, "@")), strings.ToValidUTF8(strings.ReplaceAll(f.Query, "\x00", ""), "")}
	out := []Task{}
	for _, q := range []string{
		`AND t.closed_at IS NULL ORDER BY CASE t.priority WHEN 'high' THEN 0 WHEN 'normal' THEN 1 ELSE 2 END, t.id LIMIT 500`,
		fmt.Sprintf(`AND t.closed_at IS NOT NULL ORDER BY t.closed_at DESC, t.id DESC LIMIT %d`, f.Limit),
	} {
		rows, err := s.db.Query(ctx, taskSelect+where+q, args...)
		if err != nil {
			return nil, err
		}
		if out, err = pgx.AppendRows(out, rows, scanProjectTask); err != nil {
			return nil, err
		}
	}
	return out, nil
}

func (s *Store) TaskEvents(ctx context.Context, taskID int64) ([]TaskEvent, error) {
	rows, err := s.db.Query(ctx, `SELECT e.change, e.created_at, `+userCols+` FROM task_events e JOIN users u ON u.id = e.actor_id
		WHERE e.task_id = $1 ORDER BY e.id`, taskID)
	if err != nil {
		return nil, err
	}
	return pgx.AppendRows([]TaskEvent{}, rows, func(r pgx.CollectableRow) (e TaskEvent, err error) {
		e.Actor, err = scanUserAfter(r, &e.Change, &e.CreatedAt)
		e.CreatedAt = e.CreatedAt.UTC()
		return e, err
	})
}

// assignee finds who a task can be assigned to: owners, members, and the project's bots.
func assignee(ctx context.Context, tx pgx.Tx, projectID int64, username string) (id *int64, err error) {
	username = strings.ToLower(strings.TrimPrefix(username, "@"))
	if username == "" {
		return nil, nil
	}
	err = tx.QueryRow(ctx, `SELECT u.id FROM projects p JOIN workspace_members wm ON wm.workspace_id = p.workspace_id
		JOIN users u ON u.id = wm.user_id AND u.username = $2
		WHERE p.id = $1 AND (wm.role IN ('owner', 'member') OR EXISTS (SELECT 1 FROM project_bots pb WHERE pb.project_id = p.id AND pb.bot_id = u.id))`,
		projectID, username).Scan(&id)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, inputErrorf("@%s can't be given tasks in this project", username)
	}
	return id, err
}

func or[T any](p *T, def T) T {
	if p == nil {
		return def
	}
	return *p
}

// CreateTask adds a task, followed by its author. source is the message it was made from, or 0.
func (s *Store) CreateTask(ctx context.Context, userID, projectID int64, in TaskInput, source int64) (t Task, err error) {
	if in.Title == nil {
		return t, inputErrorf("a task needs a title")
	}
	if err := in.check(); err != nil {
		return t, err
	}
	err = pgx.BeginFunc(ctx, s.db, func(tx pgx.Tx) error {
		who, err := assignee(ctx, tx, projectID, or(in.Assignee, ""))
		if err != nil {
			return err
		}
		var number, conv int64
		// Updating the project also makes tasks created at once take turns, so numbers never clash.
		if err := tx.QueryRow(ctx, `UPDATE projects SET next_number = next_number + 1 WHERE id = $1 RETURNING next_number - 1`, projectID).Scan(&number); err != nil {
			return err
		}
		if err := tx.QueryRow(ctx, `INSERT INTO conversations (kind, workspace_id, name) SELECT 'task', workspace_id, key || '-' || $2::bigint
			FROM projects WHERE id = $1 RETURNING id`, projectID, number).Scan(&conv); err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `INSERT INTO conversation_members (conversation_id, user_id) VALUES ($1, $2)`, conv, userID); err != nil {
			return err
		}
		status := or(in.Status, "todo")
		if _, err := tx.Exec(ctx, `INSERT INTO tasks (project_id, number, conversation_id, title, body, status, priority, assignee_id, source_message_id, created_by, closed_at)
			VALUES ($1, $2, $3, $4, $5, $6, $7, $8, NULLIF($9::bigint, 0), $10, CASE WHEN $11 THEN now() END)`,
			projectID, number, conv, *in.Title, or(in.Body, ""), status, or(in.Priority, "normal"), who, source, userID, closed(status)); err != nil {
			return err
		}
		t, err = oneTask(ctx, tx, `WHERE t.conversation_id = $1`, conv)
		return err
	})
	return t, err
}

// UpdateTask changes the given fields and records who changed what. It returns the task as it was too.
func (s *Store) UpdateTask(ctx context.Context, userID, projectID, number int64, in TaskInput) (t, old Task, err error) {
	if err := in.check(); err != nil {
		return t, old, err
	}
	err = pgx.BeginFunc(ctx, s.db, func(tx pgx.Tx) error {
		if old, err = oneTask(ctx, tx, `WHERE t.project_id = $1 AND t.number = $2 FOR UPDATE OF t`, projectID, number); err != nil {
			return err
		}
		t = old
		change := map[string][2]*string{}
		for _, f := range []struct {
			name    string
			current *string
			value   *string
		}{{"title", &t.Title, in.Title}, {"body", &t.Body, in.Body}, {"status", &t.Status, in.Status}, {"priority", &t.Priority, in.Priority}} {
			if f.value != nil && *f.value != *f.current {
				before := *f.current
				change[f.name] = [2]*string{&before, f.value}
				*f.current = *f.value
			}
		}
		if _, ok := change["body"]; ok {
			change["body"] = [2]*string{}
		}
		var who, before *int64
		if old.Assignee != nil {
			who, before = &old.Assignee.ID, &old.Assignee.ID
		}
		if in.Assignee != nil {
			if who, err = assignee(ctx, tx, projectID, *in.Assignee); err != nil {
				return err
			}
			if or(who, 0) != or(before, 0) {
				var from, to *string
				if old.Assignee != nil {
					from = &old.Assignee.Username
				}
				if who != nil {
					name := strings.ToLower(strings.TrimPrefix(*in.Assignee, "@"))
					to = &name
				}
				change["assignee"] = [2]*string{from, to}
			}
		}
		if len(change) == 0 {
			return nil
		}
		// Moving between done and dropped keeps the time it was closed.
		if _, err := tx.Exec(ctx, `UPDATE tasks SET title = $2, body = $3, status = $4, priority = $5, assignee_id = $6, updated_at = now(),
			closed_at = CASE WHEN $7 THEN COALESCE(closed_at, now()) END WHERE id = $1`,
			t.ID, t.Title, t.Body, t.Status, t.Priority, who, closed(t.Status)); err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `INSERT INTO task_events (task_id, actor_id, change) VALUES ($1, $2, $3)`, t.ID, userID, change); err != nil {
			return err
		}
		t, err = oneTask(ctx, tx, `WHERE t.id = $1`, t.ID)
		return err
	})
	return t, old, err
}

// taskAccess is true for a row of conversations c and workspace_members wm when that person or bot
// can use the task that c is about.
const taskAccess = `c.kind = 'task' AND (wm.role IN ('owner', 'member') OR wm.role = 'bot' AND EXISTS (SELECT 1 FROM tasks t
	JOIN project_bots pb ON pb.project_id = t.project_id WHERE t.conversation_id = c.id AND pb.bot_id = wm.user_id))`

// FollowTask makes a user, and anyone they mention, follow the task a conversation is about, from
// its next message on. It does nothing in other conversations.
func (s *Store) FollowTask(ctx context.Context, convID, userID int64, mentioned []string) error {
	if mentioned == nil {
		mentioned = []string{}
	}
	_, err := s.db.Exec(ctx, `INSERT INTO conversation_members (conversation_id, user_id, last_read_id)
		SELECT c.id, u.id, COALESCE((SELECT max(m.id) FROM messages m WHERE m.conversation_id = c.id), 0)
		FROM conversations c JOIN workspace_members wm ON wm.workspace_id = c.workspace_id JOIN users u ON u.id = wm.user_id
		WHERE c.id = $1 AND (u.id = $2 OR u.username = ANY($3)) AND `+taskAccess+` ON CONFLICT DO NOTHING`, convID, userID, mentioned)
	return err
}

// Audience returns who hears about a conversation's messages: its members and, for a task, the
// others in the workspace, who may have it open without following it.
func (s *Store) Audience(ctx context.Context, convID int64) (members, others []int64, err error) {
	rows, err := s.db.Query(ctx, `SELECT user_id, true FROM conversation_members WHERE conversation_id = $1
		UNION ALL SELECT wm.user_id, false FROM conversations c JOIN workspace_members wm ON wm.workspace_id = c.workspace_id
			AND wm.role IN ('owner', 'member') WHERE c.id = $1 AND c.kind = 'task' AND NOT EXISTS
			(SELECT 1 FROM conversation_members cm WHERE cm.conversation_id = $1 AND cm.user_id = wm.user_id)`, convID)
	if err != nil {
		return nil, nil, err
	}
	var id int64
	var member bool
	_, err = pgx.ForEachRow(rows, []any{&id, &member}, func() error {
		if member {
			members = append(members, id)
		} else {
			others = append(others, id)
		}
		return nil
	})
	return members, others, err
}

// WorkingAgent returns the bot whose agent is working on an agent task right now, or ErrNotFound.
func (s *Store) WorkingAgent(ctx context.Context, agentTaskID int64) (User, error) {
	u, err := scanUser(s.db.QueryRow(ctx, `SELECT `+userCols+` FROM agent_tasks t JOIN bots b ON b.user_id = t.bot_id AND b.removed_at IS NULL
		JOIN users u ON u.id = t.bot_id WHERE t.id = $1 AND t.state = 'running'`, agentTaskID))
	if errors.Is(err, pgx.ErrNoRows) {
		return u, ErrNotFound
	}
	return u, err
}
