package store

import (
	"context"
	"errors"
	"time"

	"github.com/jackc/pgx/v5"
)

type BotCommand struct {
	Command     string `json:"command"`
	Description string `json:"description"`
}

// Bot is a bot account and its configuration (the webhook secret is never included).
type Bot struct {
	User
	WorkspaceID int64        `json:"workspace_id"`
	WebhookURL  *string      `json:"webhook_url"`
	Commands    []BotCommand `json:"commands"`
	CreatedAt   time.Time    `json:"created_at"`
}

// Hook is where and how to deliver an event to a bot.
type Hook struct {
	BotID  int64
	URL    string
	Secret string
}

// CommandInfo is a slash command available in a conversation.
type CommandInfo struct {
	BotCommand
	Bot User `json:"bot"`
}

// CreateBot makes the bot user, joins it to the workspace (role bot) and registers its commands.
// Returns ErrConflict if the username is taken.
func (s *Store) CreateBot(ctx context.Context, wsID, createdBy int64, username, displayName string, webhookURL *string, secret string, commands []BotCommand) (Bot, error) {
	var id int64
	err := pgx.BeginFunc(ctx, s.db, func(tx pgx.Tx) (err error) {
		id, err = createBot(ctx, tx, wsID, createdBy, username, displayName, webhookURL, secret, commands)
		return err
	})
	if err != nil {
		return Bot{}, err
	}
	return s.Bot(ctx, id)
}

func createBot(ctx context.Context, tx pgx.Tx, wsID, createdBy int64, username, displayName string, webhookURL *string, secret string, commands []BotCommand) (id int64, err error) {
	// '!' is never a valid bcrypt hash, so nobody can log in as a bot.
	err = tx.QueryRow(ctx, `INSERT INTO users (username, display_name, password_hash, is_bot) VALUES ($1, $2, '!', true)
		RETURNING id`, username, displayName).Scan(&id)
	if isUniqueViolation(err) {
		return 0, ErrConflict
	}
	if err != nil {
		return 0, err
	}
	if _, err := tx.Exec(ctx, `INSERT INTO bots (user_id, workspace_id, created_by, webhook_url, webhook_secret)
		VALUES ($1, $2, $3, $4, $5)`, id, wsID, createdBy, webhookURL, secret); err != nil {
		return 0, err
	}
	if _, err := tx.Exec(ctx, `INSERT INTO workspace_members (workspace_id, user_id, role) VALUES ($1, $2, 'bot')`, wsID, id); err != nil {
		return 0, err
	}
	return id, setCommands(ctx, tx, id, commands)
}

func setCommands(ctx context.Context, tx pgx.Tx, botID int64, commands []BotCommand) error {
	if _, err := tx.Exec(ctx, `DELETE FROM bot_commands WHERE bot_id = $1`, botID); err != nil {
		return err
	}
	for _, c := range commands {
		if _, err := tx.Exec(ctx, `INSERT INTO bot_commands (bot_id, command, description) VALUES ($1, $2, $3)
			ON CONFLICT DO NOTHING`, botID, c.Command, c.Description); err != nil {
			return err
		}
	}
	return nil
}

const botCols = userCols + `, b.workspace_id, b.webhook_url, b.created_at,
	(SELECT COALESCE(json_agg(json_build_object('command', c.command, 'description', c.description) ORDER BY c.command), '[]')
	   FROM bot_commands c WHERE c.bot_id = b.user_id)`

func scanBot(r pgx.Row) (Bot, error) {
	var b Bot
	var cmds []byte
	var err error
	b.User, err = scanUser(r, &b.WorkspaceID, &b.WebhookURL, &b.CreatedAt, &cmds)
	if err != nil {
		return b, err
	}
	b.CreatedAt = b.CreatedAt.UTC()
	return b, jsonUnmarshal(cmds, &b.Commands)
}

func (s *Store) Bot(ctx context.Context, id int64) (Bot, error) {
	b, err := scanBot(s.db.QueryRow(ctx, `SELECT `+botCols+` FROM bots b JOIN users u ON u.id = b.user_id WHERE b.user_id = $1 AND b.removed_at IS NULL`, id))
	if errors.Is(err, pgx.ErrNoRows) {
		return b, ErrNotFound
	}
	return b, err
}

func (s *Store) Bots(ctx context.Context, wsID int64) ([]Bot, error) {
	rows, err := s.db.Query(ctx, `SELECT `+botCols+` FROM bots b JOIN users u ON u.id = b.user_id
		WHERE b.workspace_id = $1 AND b.removed_at IS NULL ORDER BY u.username`, wsID)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, func(r pgx.CollectableRow) (Bot, error) { return scanBot(r) })
}

// UpdateBot changes whichever fields are non-nil. An empty webhook URL removes the webhook.
func (s *Store) UpdateBot(ctx context.Context, id int64, displayName, webhookURL *string, commands []BotCommand) (Bot, error) {
	err := pgx.BeginFunc(ctx, s.db, func(tx pgx.Tx) error {
		if displayName != nil {
			if _, err := tx.Exec(ctx, `UPDATE users SET display_name = $2 WHERE id = $1`, id, *displayName); err != nil {
				return err
			}
		}
		if webhookURL != nil {
			if _, err := tx.Exec(ctx, `UPDATE bots SET webhook_url = NULLIF($2, '') WHERE user_id = $1`, id, *webhookURL); err != nil {
				return err
			}
		}
		if commands != nil {
			return setCommands(ctx, tx, id, commands)
		}
		return nil
	})
	if err != nil {
		return Bot{}, err
	}
	return s.Bot(ctx, id)
}

// RemoveBot retires a bot: it leaves the workspace and its conversations, its tokens stop working,
// and its keys are erased. Its messages, settings and past tasks stay as a record. Returns the
// conversations it left and the tasks that were cut short.
func (s *Store) RemoveBot(ctx context.Context, id, by int64) (left []int64, stopped []AgentTask, err error) {
	err = pgx.BeginFunc(ctx, s.db, func(tx pgx.Tx) error {
		rows, err := tx.Query(ctx, `DELETE FROM conversation_members WHERE user_id = $1 RETURNING conversation_id`, id)
		if err != nil {
			return err
		}
		if left, err = pgx.CollectRows(rows, pgx.RowTo[int64]); err != nil {
			return err
		}
		if err := addFormerMember(ctx, tx, id, left); err != nil {
			return err
		}
		for _, q := range []string{
			`DELETE FROM workspace_members WHERE user_id = $1`,
			`DELETE FROM api_tokens WHERE user_id = $1`,
			`DELETE FROM project_bots WHERE bot_id = $1`,
			`UPDATE tasks SET assignee_id = NULL WHERE assignee_id = $1 AND closed_at IS NULL`,
			`UPDATE agents SET api_key = '', connections = (SELECT COALESCE(jsonb_agg(c - 'sealed'), '[]') FROM jsonb_array_elements(connections) c) WHERE bot_id = $1`,
		} {
			if _, err := tx.Exec(ctx, q, id); err != nil {
				return err
			}
		}
		if _, err := tx.Exec(ctx, `UPDATE bots SET removed_at = now(), removed_by = $2, webhook_secret = '' WHERE user_id = $1`, id, by); err != nil {
			return err
		}
		rows, err = tx.Query(ctx, `UPDATE agent_tasks t SET state = 'stopped', stop_requested = true, finished_at = now()
			WHERE bot_id = $1 AND state IN ('queued', 'running') RETURNING `+taskCols, id)
		if err != nil {
			return err
		}
		stopped, err = pgx.CollectRows(rows, func(r pgx.CollectableRow) (AgentTask, error) { return scanTask(r) })
		return err
	})
	return left, stopped, err
}

// WebhookTargets returns the bots in a conversation that have a webhook.
func (s *Store) WebhookTargets(ctx context.Context, convID int64) ([]Hook, error) {
	rows, err := s.db.Query(ctx, `SELECT b.user_id, b.webhook_url, b.webhook_secret FROM bots b
		JOIN conversation_members cm ON cm.user_id = b.user_id AND cm.conversation_id = $1
		WHERE b.webhook_url IS NOT NULL`, convID)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, func(r pgx.CollectableRow) (Hook, error) {
		var h Hook
		return h, r.Scan(&h.BotID, &h.URL, &h.Secret)
	})
}

// Commands lists the slash commands of the bots in a conversation.
func (s *Store) Commands(ctx context.Context, convID int64) ([]CommandInfo, error) {
	rows, err := s.db.Query(ctx, `SELECT c.command, c.description, `+userCols+` FROM bot_commands c
		JOIN conversation_members cm ON cm.user_id = c.bot_id AND cm.conversation_id = $1
		JOIN users u ON u.id = c.bot_id ORDER BY c.command, u.username`, convID)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, func(r pgx.CollectableRow) (CommandInfo, error) {
		var ci CommandInfo
		var err error
		var cmd, desc string
		ci.Bot, err = scanUserAfter(r, &cmd, &desc)
		ci.Command, ci.Description = cmd, desc
		return ci, err
	})
}

// CommandHook finds the webhook of the bot in the conversation that handles a command.
func (s *Store) CommandHook(ctx context.Context, convID int64, command string) (Hook, error) {
	var h Hook
	err := s.db.QueryRow(ctx, `SELECT b.user_id, COALESCE(b.webhook_url, ''), b.webhook_secret FROM bot_commands c
		JOIN bots b ON b.user_id = c.bot_id
		JOIN conversation_members cm ON cm.user_id = c.bot_id AND cm.conversation_id = $1
		WHERE c.command = $2 ORDER BY b.user_id LIMIT 1`, convID, command).Scan(&h.BotID, &h.URL, &h.Secret)
	if errors.Is(err, pgx.ErrNoRows) {
		return h, ErrNotFound
	}
	return h, err
}

// scanUserAfter scans leading columns into lead, then a user.
func scanUserAfter(r pgx.Row, lead ...any) (User, error) {
	var u User
	err := r.Scan(append(lead, &u.ID, &u.Username, &u.DisplayName, &u.Avatar, &u.Bot)...)
	return u, err
}

// ResetBotCredentials revokes the bot's API tokens and sets a new webhook secret.
func (s *Store) ResetBotCredentials(ctx context.Context, id int64, secret string) error {
	return pgx.BeginFunc(ctx, s.db, func(tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, `DELETE FROM api_tokens WHERE user_id = $1`, id); err != nil {
			return err
		}
		_, err := tx.Exec(ctx, `UPDATE bots SET webhook_secret = $2 WHERE user_id = $1`, id, secret)
		return err
	})
}

// BotDMAllowed reports whether a DM between a and b is allowed when one of them is a bot:
// only with owners and members of the bot's workspace (so bots can't message strangers).
func (s *Store) BotDMAllowed(ctx context.Context, a, b int64) (bool, error) {
	var ok bool
	err := s.db.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM bots bt
		JOIN workspace_members m ON m.workspace_id = bt.workspace_id AND m.role IN ('owner', 'member')
		WHERE bt.removed_at IS NULL AND ((bt.user_id = $1 AND m.user_id = $2) OR (bt.user_id = $2 AND m.user_id = $1)))`, a, b).Scan(&ok)
	return ok, err
}
