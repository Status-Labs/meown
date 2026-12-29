// Package store is the Postgres data layer.
package store

import (
	"context"
	"crypto/sha256"
	"embed"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"
)

var (
	ErrNotFound = errors.New("not found")
	ErrConflict = errors.New("conflict")
)

type User struct {
	ID          int64  `json:"id"`
	Username    string `json:"username"`
	DisplayName string `json:"display_name"`
	// Avatar is the blob key of the user's avatar image, if set; clients load /api/v1/avatars/{avatar}.
	Avatar *string `json:"avatar"`
	Bot    bool    `json:"bot"`
}

// userCols selects a User from a table aliased u.
const userCols = `u.id, u.username, u.display_name, u.avatar, u.is_bot`

// userJSON builds a User as JSON from a table aliased u.
const userJSON = `json_build_object('id', u.id, 'username', u.username, 'display_name', u.display_name, 'avatar', u.avatar, 'bot', u.is_bot)`

func scanUser(r pgx.Row, extra ...any) (User, error) {
	var u User
	err := r.Scan(append([]any{&u.ID, &u.Username, &u.DisplayName, &u.Avatar, &u.Bot}, extra...)...)
	return u, err
}

type Message struct {
	ID             int64        `json:"id"`
	ConversationID int64        `json:"conversation_id"`
	AuthorID       int64        `json:"author_id"`
	Body           string       `json:"body"`
	ClientID       *string      `json:"client_id"`
	CreatedAt      time.Time    `json:"created_at"`
	EditedAt       *time.Time   `json:"edited_at"`
	Attachments    []Attachment `json:"attachments"`
	ReplyTo        *ReplyRef    `json:"reply_to"`
	Reactions      []Reaction   `json:"reactions"`
	// Preview is added a moment after sending, if the message has a link.
	Preview *LinkPreview `json:"preview"`
	// Work is set on the message that shows an AI agent's progress.
	Work *AgentWork `json:"work"`
}

// ReplyRef is a short quote of the message being replied to.
type ReplyRef struct {
	ID       int64  `json:"id"`
	AuthorID int64  `json:"author_id"`
	Body     string `json:"body"` // first 200 characters; empty if deleted
	Deleted  bool   `json:"deleted"`
}

type Reaction struct {
	Emoji   string  `json:"emoji"`
	UserIDs []int64 `json:"user_ids"` // in reaction order
}

type Conversation struct {
	ID          int64   `json:"id"`
	Kind        string  `json:"kind"` // "dm", "channel", or "task" (named by its ref, like WEM-12)
	WorkspaceID *int64  `json:"workspace_id"`
	Name        *string `json:"name"`
	Private     bool    `json:"private"`
	// HasGuests is true when a workspace guest can read this channel.
	HasGuests bool   `json:"has_guests"`
	Members   []User `json:"members"`
	// FormerMembers used to be here: people who left, and removed bots. Their messages stay.
	FormerMembers []User   `json:"former_members"`
	LastMessage   *Message `json:"last_message"`
	// Only in the caller's conversation list: their read position and unread count (capped at 100).
	LastReadID  *int64 `json:"last_read_id,omitempty"`
	UnreadCount *int   `json:"unread_count,omitempty"`
}

type Store struct{ db *pgxpool.Pool }

//go:embed migrations/*.sql
var migrations embed.FS

func Open(ctx context.Context, url string) (*Store, error) {
	db, err := pgxpool.New(ctx, url)
	if err != nil {
		return nil, err
	}
	if err := db.Ping(ctx); err != nil {
		db.Close()
		return nil, err
	}
	s := &Store{db: db}
	if err := s.migrate(ctx); err != nil {
		db.Close()
		return nil, fmt.Errorf("migrate: %w", err)
	}
	return s, nil
}

func (s *Store) Close() { s.db.Close() }

// Ping checks that the database answers.
func (s *Store) Ping(ctx context.Context) error { return s.db.Ping(ctx) }

// migrate applies migrations/NNN_*.sql files in order, each in its own transaction.
func (s *Store) migrate(ctx context.Context) error {
	if _, err := s.db.Exec(ctx, `CREATE TABLE IF NOT EXISTS schema_migrations (version INT PRIMARY KEY)`); err != nil {
		return err
	}
	names, err := fs.Glob(migrations, "migrations/*.sql")
	if err != nil {
		return err
	}
	sort.Strings(names)
	for _, name := range names {
		base := strings.TrimPrefix(name, "migrations/")
		version, err := strconv.Atoi(strings.SplitN(base, "_", 2)[0])
		if err != nil {
			return fmt.Errorf("bad migration name %q", base)
		}
		sql, _ := migrations.ReadFile(name)
		err = pgx.BeginFunc(ctx, s.db, func(tx pgx.Tx) error {
			// Serialize concurrent server starts.
			if _, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock(7171)`); err != nil {
				return err
			}
			var done bool
			if err := tx.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM schema_migrations WHERE version = $1)`, version).Scan(&done); err != nil || done {
				return err
			}
			if _, err := tx.Exec(ctx, string(sql)); err != nil {
				return fmt.Errorf("%s: %w", base, err)
			}
			_, err := tx.Exec(ctx, `INSERT INTO schema_migrations (version) VALUES ($1)`, version)
			return err
		})
		if err != nil {
			return err
		}
	}
	return nil
}

func hashToken(token string) []byte {
	h := sha256.Sum256([]byte(token))
	return h[:]
}

func isUniqueViolation(err error) bool {
	var pgErr *pgconn.PgError
	return errors.As(err, &pgErr) && pgErr.Code == "23505"
}

// CreateUser returns ErrConflict if the username is taken.
func (s *Store) CreateUser(ctx context.Context, username, displayName, passwordHash string) (User, error) {
	u := User{Username: username, DisplayName: displayName}
	err := s.db.QueryRow(ctx,
		`INSERT INTO users (username, display_name, password_hash) VALUES ($1, $2, $3) RETURNING id`,
		username, displayName, passwordHash).Scan(&u.ID)
	if isUniqueViolation(err) {
		return User{}, ErrConflict
	}
	return u, err
}

// UserCredentials returns the user and their password hash.
func (s *Store) UserCredentials(ctx context.Context, username string) (User, string, error) {
	var hash string
	u, err := scanUser(s.db.QueryRow(ctx,
		`SELECT `+userCols+`, u.password_hash FROM users u WHERE u.username = $1`, username), &hash)
	if errors.Is(err, pgx.ErrNoRows) {
		return User{}, "", ErrNotFound
	}
	return u, hash, err
}

func (s *Store) UserByUsername(ctx context.Context, username string) (User, error) {
	u, _, err := s.UserCredentials(ctx, username)
	return u, err
}

// SearchUsers finds users whose username starts with prefix.
func (s *Store) SearchUsers(ctx context.Context, prefix string, exclude int64, limit int) ([]User, error) {
	rows, err := s.db.Query(ctx,
		`SELECT `+userCols+` FROM users u
		 WHERE u.username LIKE $1 || '%' AND u.id <> $2
		   AND (NOT u.is_bot OR EXISTS (SELECT 1 FROM bots b WHERE b.user_id = u.id AND b.removed_at IS NULL)) ORDER BY u.username LIMIT $3`,
		escapeLike(prefix), exclude, limit)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, func(r pgx.CollectableRow) (User, error) { return scanUser(r) })
}

func escapeLike(s string) string {
	return strings.NewReplacer(`\`, `\\`, `%`, `\%`, `_`, `\_`).Replace(s)
}

func (s *Store) CreateSession(ctx context.Context, token string, userID int64) error {
	_, err := s.db.Exec(ctx, `INSERT INTO sessions (token_hash, user_id) VALUES ($1, $2)`, hashToken(token), userID)
	return err
}

func (s *Store) DeleteSession(ctx context.Context, token string) error {
	_, err := s.db.Exec(ctx, `DELETE FROM sessions WHERE token_hash = $1`, hashToken(token))
	return err
}

func (s *Store) UserBySession(ctx context.Context, token string) (User, error) {
	u, err := scanUser(s.db.QueryRow(ctx,
		`SELECT `+userCols+` FROM sessions s JOIN users u ON u.id = s.user_id
		 WHERE s.token_hash = $1`, hashToken(token)))
	if errors.Is(err, pgx.ErrNoRows) {
		return User{}, ErrNotFound
	}
	return u, err
}

const conversationCols = `
	c.id, c.kind, c.workspace_id, c.name, c.private,
	EXISTS (SELECT 1 FROM conversation_members cm
	        JOIN workspace_members wm ON wm.user_id = cm.user_id AND wm.workspace_id = c.workspace_id
	        WHERE cm.conversation_id = c.id AND wm.role = 'guest'),
	(SELECT COALESCE(json_agg(` + userJSON + ` ORDER BY u.id), '[]')
	   FROM conversation_members cm JOIN users u ON u.id = cm.user_id WHERE cm.conversation_id = c.id),
	(SELECT COALESCE(json_agg(` + userJSON + ` ORDER BY u.id), '[]')
	   FROM former_members f JOIN users u ON u.id = f.user_id WHERE f.conversation_id = c.id AND NOT EXISTS
	     (SELECT 1 FROM conversation_members cm WHERE cm.conversation_id = c.id AND cm.user_id = f.user_id)),
	(SELECT row_to_json(x) FROM (
	   SELECT ` + messageCols + `
	   FROM messages m WHERE m.conversation_id = c.id AND m.deleted_at IS NULL ORDER BY m.id DESC LIMIT 1) x)`

func scanConversation(r pgx.Row) (Conversation, error) {
	var c Conversation
	err := scanConversationInto(r, &c)
	return c, err
}

func scanConversationInto(r pgx.Row, c *Conversation, extra ...any) error {
	var members, former, last []byte
	dest := append([]any{&c.ID, &c.Kind, &c.WorkspaceID, &c.Name, &c.Private, &c.HasGuests, &members, &former, &last}, extra...)
	if err := r.Scan(dest...); err != nil {
		return err
	}
	if err := errors.Join(json.Unmarshal(members, &c.Members), json.Unmarshal(former, &c.FormerMembers)); err != nil {
		return err
	}
	if last != nil {
		c.LastMessage = new(Message)
		if err := json.Unmarshal(last, c.LastMessage); err != nil {
			return err
		}
		c.LastMessage.CreatedAt = c.LastMessage.CreatedAt.UTC()
	}
	return nil
}

// Conversations lists the user's conversations, most recently active first. With tasks, it has the
// tasks they follow too, except ones that closed a while ago.
func (s *Store) Conversations(ctx context.Context, userID int64, tasks bool) ([]Conversation, error) {
	rows, err := s.db.Query(ctx, `SELECT `+conversationCols+`, me.last_read_id,
		(SELECT count(*) FROM (SELECT 1 FROM messages u WHERE u.conversation_id = c.id AND u.id > me.last_read_id
		   AND u.author_id <> $1 AND u.deleted_at IS NULL LIMIT 100) x)::int
		FROM conversations c JOIN conversation_members me ON me.conversation_id = c.id AND me.user_id = $1
		WHERE c.kind <> 'task' OR $2 AND (c.last_message_at > now() - interval '14 days'
			OR EXISTS (SELECT 1 FROM tasks t WHERE t.conversation_id = c.id AND t.closed_at IS NULL))
		ORDER BY COALESCE(c.last_message_at, c.created_at) DESC, c.id DESC`, userID, tasks)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, func(r pgx.CollectableRow) (Conversation, error) {
		c := Conversation{LastReadID: new(int64), UnreadCount: new(int)}
		err := scanConversationInto(r, &c, c.LastReadID, c.UnreadCount)
		return c, err
	})
}

func (s *Store) Conversation(ctx context.Context, id int64) (Conversation, error) {
	c, err := scanConversation(s.db.QueryRow(ctx, `SELECT `+conversationCols+` FROM conversations c WHERE c.id = $1`, id))
	if errors.Is(err, pgx.ErrNoRows) {
		return c, ErrNotFound
	}
	return c, err
}

// OpenDM returns the DM between two users, creating it if needed. created reports whether it is new.
func (s *Store) OpenDM(ctx context.Context, a, b int64) (conv Conversation, created bool, err error) {
	lo, hi := min(a, b), max(a, b)
	key := fmt.Sprintf("%d:%d", lo, hi)
	var id int64
	err = pgx.BeginFunc(ctx, s.db, func(tx pgx.Tx) error {
		err := tx.QueryRow(ctx,
			`INSERT INTO conversations (kind, dm_key) VALUES ('dm', $1) ON CONFLICT (dm_key) DO NOTHING RETURNING id`, key).Scan(&id)
		if errors.Is(err, pgx.ErrNoRows) {
			return tx.QueryRow(ctx, `SELECT id FROM conversations WHERE dm_key = $1`, key).Scan(&id)
		}
		if err != nil {
			return err
		}
		created = true
		_, err = tx.Exec(ctx, `INSERT INTO conversation_members (conversation_id, user_id) VALUES ($1, $2), ($1, $3)`, id, lo, hi)
		return err
	})
	if err != nil {
		return Conversation{}, false, err
	}
	conv, err = s.Conversation(ctx, id)
	return conv, created, err
}

// MemberIDs returns the user IDs in a conversation.
func (s *Store) MemberIDs(ctx context.Context, conversationID int64) ([]int64, error) {
	rows, err := s.db.Query(ctx, `SELECT user_id FROM conversation_members WHERE conversation_id = $1`, conversationID)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, pgx.RowTo[int64])
}

// IsMember reports whether the user can read a conversation: they're in it, or it's about a task they can use.
func (s *Store) IsMember(ctx context.Context, conversationID, userID int64) (bool, error) {
	var ok bool
	err := s.db.QueryRow(ctx,
		`SELECT EXISTS (SELECT 1 FROM conversation_members WHERE conversation_id = $1 AND user_id = $2)
			OR EXISTS (SELECT 1 FROM conversations c JOIN workspace_members wm ON wm.workspace_id = c.workspace_id AND wm.user_id = $2
				WHERE c.id = $1 AND `+taskAccess+`)`,
		conversationID, userID).Scan(&ok)
	return ok, err
}

// messageCols selects a Message, with attachments, reply quote and reactions as JSON, from a table aliased m.
const messageCols = `m.id, m.conversation_id, m.author_id, m.body, m.client_id, m.created_at, m.edited_at,
	(SELECT COALESCE(json_agg(json_build_object('id', f.id, 'name', f.name, 'content_type', f.content_type,
	        'size', f.size, 'width', f.width, 'height', f.height, 'has_thumb', f.thumb_key IS NOT NULL) ORDER BY f.id), '[]')
	   FROM files f WHERE f.message_id = m.id) AS attachments,
	(SELECT json_build_object('id', q.id, 'author_id', q.author_id, 'body', left(q.body, 200), 'deleted', q.deleted_at IS NOT NULL)
	   FROM messages q WHERE q.id = m.reply_to_id) AS reply_to,
	(SELECT COALESCE(json_agg(json_build_object('emoji', x.emoji, 'user_ids', x.users) ORDER BY x.first), '[]') FROM (
	   SELECT emoji, array_agg(user_id ORDER BY created_at) AS users, min(created_at) AS first
	   FROM reactions WHERE message_id = m.id GROUP BY emoji) x) AS reactions,
	(SELECT json_build_object('url', p.url, 'site', p.site, 'title', p.title, 'description', p.description,
	        'image_only', p.image_only, 'width', p.width, 'height', p.height)
	   FROM link_previews p WHERE p.message_id = m.id) AS preview,
	(SELECT json_build_object('task_id', w.id, 'state', w.state, 'stopping', w.stop_requested,
	        'session', w.session_state, 'session_url', w.session_url, 'session_error', w.session_error)
	   FROM agent_tasks w WHERE w.status_message_id = m.id LIMIT 1) AS work`

func scanMessage(r pgx.Row) (Message, error) {
	var m Message
	var att, reply, reactions, preview, work []byte
	if err := r.Scan(&m.ID, &m.ConversationID, &m.AuthorID, &m.Body, &m.ClientID, &m.CreatedAt, &m.EditedAt,
		&att, &reply, &reactions, &preview, &work); err != nil {
		return m, err
	}
	m.CreatedAt = m.CreatedAt.UTC()
	if m.EditedAt != nil {
		t := m.EditedAt.UTC()
		m.EditedAt = &t
	}
	if reply != nil {
		m.ReplyTo = new(ReplyRef)
		if err := json.Unmarshal(reply, m.ReplyTo); err != nil {
			return m, err
		}
	}
	if preview != nil {
		m.Preview = new(LinkPreview)
		if err := json.Unmarshal(preview, m.Preview); err != nil {
			return m, err
		}
	}
	if work != nil {
		m.Work = new(AgentWork)
		if err := json.Unmarshal(work, m.Work); err != nil {
			return m, err
		}
	}
	if err := json.Unmarshal(reactions, &m.Reactions); err != nil {
		return m, err
	}
	return m, json.Unmarshal(att, &m.Attachments)
}

// Messages returns up to limit messages in ascending id order.
// With after > 0 it returns the oldest messages after that id (catch-up);
// otherwise the newest messages before `before` (0 = latest).
func (s *Store) Messages(ctx context.Context, conversationID, before, after int64, limit int) ([]Message, error) {
	var rows pgx.Rows
	var err error
	if after > 0 {
		rows, err = s.db.Query(ctx, `SELECT `+messageCols+` FROM messages m
			WHERE m.conversation_id = $1 AND m.id > $2 AND m.deleted_at IS NULL ORDER BY m.id LIMIT $3`, conversationID, after, limit)
	} else {
		if before <= 0 {
			before = 1<<63 - 1
		}
		rows, err = s.db.Query(ctx, `SELECT * FROM (SELECT `+messageCols+` FROM messages m
			WHERE m.conversation_id = $1 AND m.id < $2 AND m.deleted_at IS NULL ORDER BY m.id DESC LIMIT $3) x ORDER BY id`, conversationID, before, limit)
	}
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, func(r pgx.CollectableRow) (Message, error) { return scanMessage(r) })
}

// ErrBadAttachments means an attachment id isn't an unattached upload by this user in this conversation.
var ErrBadAttachments = errors.New("attachments must be your own uploads to this conversation")

// ErrBadReply means the replied-to message isn't a live message in the same conversation.
var ErrBadReply = errors.New("can only reply to a message in the same conversation")

// CreateMessage inserts a message and attaches the given uploads to it. If the author
// already sent one with the same clientID, that message is returned with created=false.
func (s *Store) CreateMessage(ctx context.Context, conversationID, authorID int64, body string, clientID *string, attachmentIDs []int64, replyTo *int64) (m Message, created bool, err error) {
	err = pgx.BeginFunc(ctx, s.db, func(tx pgx.Tx) error {
		if replyTo != nil {
			var ok bool
			if err := tx.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM messages WHERE id = $1 AND conversation_id = $2
				AND deleted_at IS NULL)`, *replyTo, conversationID).Scan(&ok); err != nil {
				return err
			}
			if !ok {
				return ErrBadReply
			}
		}
		var id int64
		var at time.Time
		err := tx.QueryRow(ctx, `INSERT INTO messages (conversation_id, author_id, body, client_id, reply_to_id)
			VALUES ($1, $2, $3, $4, $5)
			ON CONFLICT (author_id, client_id) WHERE client_id IS NOT NULL DO NOTHING
			RETURNING id, created_at`, conversationID, authorID, body, clientID, replyTo).Scan(&id, &at)
		if errors.Is(err, pgx.ErrNoRows) {
			m, err = scanMessage(tx.QueryRow(ctx, `SELECT `+messageCols+` FROM messages m
				WHERE m.author_id = $1 AND m.client_id = $2`, authorID, clientID))
			return err
		}
		if err != nil {
			return err
		}
		created = true
		if len(attachmentIDs) > 0 {
			tag, err := tx.Exec(ctx, `UPDATE files SET message_id = $1
				WHERE id = ANY($2) AND uploader_id = $3 AND conversation_id = $4 AND message_id IS NULL`,
				id, attachmentIDs, authorID, conversationID)
			if err != nil {
				return err
			}
			if tag.RowsAffected() != int64(len(attachmentIDs)) {
				return ErrBadAttachments
			}
		}
		if _, err := tx.Exec(ctx, `UPDATE conversations SET last_message_at = $2 WHERE id = $1`, conversationID, at); err != nil {
			return err
		}
		m, err = scanMessage(tx.QueryRow(ctx, `SELECT `+messageCols+` FROM messages m WHERE m.id = $1`, id))
		return err
	})
	return m, created, err
}
