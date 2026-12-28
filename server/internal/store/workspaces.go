package store

import (
	"context"
	"errors"
	"time"

	"github.com/jackc/pgx/v5"
)

var (
	ErrInviteInvalid = errors.New("invite expired or revoked")
	ErrLastOwner     = errors.New("workspace must keep an owner")
)

const (
	RoleOwner  = "owner"
	RoleMember = "member"
	RoleGuest  = "guest"
	RoleBot    = "bot"
)

type Workspace struct {
	ID   int64  `json:"id"`
	Name string `json:"name"`
	Role string `json:"role"` // the current user's role
}

type Member struct {
	User
	Role string `json:"role"`
}

type Invite struct {
	Code          string    `json:"code"`
	WorkspaceID   int64     `json:"workspace_id"`
	WorkspaceName string    `json:"workspace_name"`
	Role          string    `json:"role"`
	ChannelIDs    []int64   `json:"channel_ids"`
	InvitedBy     User      `json:"invited_by"`
	ExpiresAt     time.Time `json:"expires_at"`
}

// CreateWorkspace creates a workspace owned by userID, with a public #general channel.
func (s *Store) CreateWorkspace(ctx context.Context, userID int64, name string) (Workspace, int64, error) {
	ws := Workspace{Name: name, Role: RoleOwner}
	var general int64
	err := pgx.BeginFunc(ctx, s.db, func(tx pgx.Tx) error {
		if err := tx.QueryRow(ctx, `INSERT INTO workspaces (name, created_by) VALUES ($1, $2) RETURNING id`,
			name, userID).Scan(&ws.ID); err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `INSERT INTO workspace_members (workspace_id, user_id, role) VALUES ($1, $2, 'owner')`,
			ws.ID, userID); err != nil {
			return err
		}
		var err error
		general, err = createChannel(ctx, tx, ws.ID, userID, "general", false)
		return err
	})
	return ws, general, err
}

func (s *Store) Workspaces(ctx context.Context, userID int64) ([]Workspace, error) {
	rows, err := s.db.Query(ctx, `SELECT w.id, w.name, m.role FROM workspaces w
		JOIN workspace_members m ON m.workspace_id = w.id AND m.user_id = $1 ORDER BY w.name, w.id`, userID)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, func(r pgx.CollectableRow) (Workspace, error) {
		var w Workspace
		return w, r.Scan(&w.ID, &w.Name, &w.Role)
	})
}

func (s *Store) Workspace(ctx context.Context, wsID, userID int64) (Workspace, error) {
	var w Workspace
	err := s.db.QueryRow(ctx, `SELECT w.id, w.name, m.role FROM workspaces w
		JOIN workspace_members m ON m.workspace_id = w.id AND m.user_id = $2 WHERE w.id = $1`, wsID, userID).
		Scan(&w.ID, &w.Name, &w.Role)
	if errors.Is(err, pgx.ErrNoRows) {
		return w, ErrNotFound
	}
	return w, err
}

// Role returns the user's role in the workspace, or ErrNotFound if they aren't in it.
func (s *Store) Role(ctx context.Context, wsID, userID int64) (string, error) {
	w, err := s.Workspace(ctx, wsID, userID)
	return w.Role, err
}

func (s *Store) WorkspaceMembers(ctx context.Context, wsID int64) ([]Member, error) {
	rows, err := s.db.Query(ctx, `SELECT `+userCols+`, m.role FROM workspace_members m
		JOIN users u ON u.id = m.user_id WHERE m.workspace_id = $1
		ORDER BY CASE m.role WHEN 'owner' THEN 0 WHEN 'member' THEN 1 ELSE 2 END, u.username`, wsID)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, func(r pgx.CollectableRow) (Member, error) {
		var m Member
		var err error
		m.User, err = scanUser(r, &m.Role)
		return m, err
	})
}

// createChannel adds a channel. Public channels include every non-guest member;
// private channels start with just the creator.
func createChannel(ctx context.Context, tx pgx.Tx, wsID, creatorID int64, name string, private bool) (int64, error) {
	var id int64
	err := tx.QueryRow(ctx, `INSERT INTO conversations (kind, workspace_id, name, private)
		VALUES ('channel', $1, $2, $3) RETURNING id`, wsID, name, private).Scan(&id)
	if isUniqueViolation(err) {
		return 0, ErrConflict
	}
	if err != nil {
		return 0, err
	}
	if private {
		_, err = tx.Exec(ctx, `INSERT INTO conversation_members (conversation_id, user_id) VALUES ($1, $2)`, id, creatorID)
	} else {
		_, err = tx.Exec(ctx, `INSERT INTO conversation_members (conversation_id, user_id)
			SELECT $1, user_id FROM workspace_members WHERE workspace_id = $2 AND role IN ('owner', 'member')`, id, wsID)
	}
	return id, err
}

// CreateChannel returns ErrConflict if the name is taken in the workspace.
func (s *Store) CreateChannel(ctx context.Context, wsID, creatorID int64, name string, private bool) (int64, error) {
	var id int64
	err := pgx.BeginFunc(ctx, s.db, func(tx pgx.Tx) error {
		var err error
		id, err = createChannel(ctx, tx, wsID, creatorID, name, private)
		return err
	})
	return id, err
}

// AddChannelMember adds a workspace user to a channel. added is false if they were already in it.
func (s *Store) AddChannelMember(ctx context.Context, convID, userID int64) (added bool, err error) {
	tag, err := s.db.Exec(ctx, `INSERT INTO conversation_members (conversation_id, user_id) VALUES ($1, $2)
		ON CONFLICT DO NOTHING`, convID, userID)
	return tag.RowsAffected() == 1, err
}

func (s *Store) CreateInvite(ctx context.Context, code string, wsID, createdBy int64, role string, channelIDs []int64, ttl time.Duration) error {
	if channelIDs == nil {
		channelIDs = []int64{}
	}
	_, err := s.db.Exec(ctx, `INSERT INTO invites (code, workspace_id, role, channel_ids, created_by, expires_at)
		VALUES ($1, $2, $3, $4, $5, $6)`, code, wsID, role, channelIDs, createdBy, time.Now().Add(ttl))
	return err
}

// Invite returns a usable invite, or ErrNotFound / ErrInviteInvalid.
func (s *Store) Invite(ctx context.Context, code string) (Invite, error) {
	var inv Invite
	var expired bool
	err := s.db.QueryRow(ctx, `SELECT i.code, i.workspace_id, w.name, i.role, i.channel_ids,
			u.id, u.username, u.display_name, u.avatar, u.is_bot, i.expires_at,
			i.revoked_at IS NOT NULL OR i.expires_at < now()
		FROM invites i JOIN workspaces w ON w.id = i.workspace_id JOIN users u ON u.id = i.created_by
		WHERE i.code = $1`, code).Scan(&inv.Code, &inv.WorkspaceID, &inv.WorkspaceName, &inv.Role, &inv.ChannelIDs,
		&inv.InvitedBy.ID, &inv.InvitedBy.Username, &inv.InvitedBy.DisplayName, &inv.InvitedBy.Avatar, &inv.InvitedBy.Bot, &inv.ExpiresAt, &expired)
	if errors.Is(err, pgx.ErrNoRows) {
		return inv, ErrNotFound
	}
	if err == nil && expired {
		return inv, ErrInviteInvalid
	}
	inv.ExpiresAt = inv.ExpiresAt.UTC()
	return inv, err
}

func (s *Store) RevokeInvite(ctx context.Context, wsID int64, code string) error {
	tag, err := s.db.Exec(ctx, `UPDATE invites SET revoked_at = now()
		WHERE code = $1 AND workspace_id = $2 AND revoked_at IS NULL`, code, wsID)
	if err == nil && tag.RowsAffected() == 0 {
		return ErrNotFound
	}
	return err
}

// AcceptInvite adds the user to the workspace (never downgrading an existing role)
// and to the invite's channels. It returns the channels the user was newly added to.
func (s *Store) AcceptInvite(ctx context.Context, inv Invite, userID int64) (joined []int64, err error) {
	err = pgx.BeginFunc(ctx, s.db, func(tx pgx.Tx) error {
		var role string
		err := tx.QueryRow(ctx, `SELECT role FROM workspace_members WHERE workspace_id = $1 AND user_id = $2 FOR UPDATE`,
			inv.WorkspaceID, userID).Scan(&role)
		switch {
		case errors.Is(err, pgx.ErrNoRows):
			role = inv.Role
			_, err = tx.Exec(ctx, `INSERT INTO workspace_members (workspace_id, user_id, role) VALUES ($1, $2, $3)`,
				inv.WorkspaceID, userID, role)
		case err == nil && role == RoleGuest && inv.Role == RoleMember:
			role = RoleMember
			_, err = tx.Exec(ctx, `UPDATE workspace_members SET role = 'member' WHERE workspace_id = $1 AND user_id = $2`,
				inv.WorkspaceID, userID)
		}
		if err != nil {
			return err
		}
		var rows pgx.Rows
		if role == RoleGuest {
			rows, err = tx.Query(ctx, `INSERT INTO conversation_members (conversation_id, user_id)
				SELECT id, $2 FROM conversations WHERE workspace_id = $1 AND kind = 'channel' AND id = ANY($3)
				ON CONFLICT DO NOTHING RETURNING conversation_id`, inv.WorkspaceID, userID, inv.ChannelIDs)
		} else {
			rows, err = tx.Query(ctx, `INSERT INTO conversation_members (conversation_id, user_id)
				SELECT id, $2 FROM conversations WHERE workspace_id = $1 AND kind = 'channel' AND NOT private
				ON CONFLICT DO NOTHING RETURNING conversation_id`, inv.WorkspaceID, userID)
		}
		if err != nil {
			return err
		}
		joined, err = pgx.CollectRows(rows, pgx.RowTo[int64])
		return err
	})
	return joined, err
}

// addFormerMember records that a user left conversations, so their messages keep a name.
func addFormerMember(ctx context.Context, tx pgx.Tx, userID int64, convs []int64) error {
	_, err := tx.Exec(ctx, `INSERT INTO former_members (conversation_id, user_id, left_at) SELECT unnest($2::bigint[]), $1, now()
		ON CONFLICT (conversation_id, user_id) DO UPDATE SET left_at = now()`, userID, convs)
	return err
}

// RemoveMember takes a user out of the workspace and all its channels, returning those channels.
func (s *Store) RemoveMember(ctx context.Context, wsID, userID int64) (left []int64, err error) {
	err = pgx.BeginFunc(ctx, s.db, func(tx pgx.Tx) error {
		var role string
		var owners int
		err := tx.QueryRow(ctx, `SELECT role, (SELECT count(*) FROM workspace_members WHERE workspace_id = $1 AND role = 'owner')
			FROM workspace_members WHERE workspace_id = $1 AND user_id = $2 FOR UPDATE`, wsID, userID).Scan(&role, &owners)
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrNotFound
		}
		if err != nil {
			return err
		}
		if role == RoleOwner && owners <= 1 {
			return ErrLastOwner
		}
		rows, err := tx.Query(ctx, `DELETE FROM conversation_members cm USING conversations c
			WHERE cm.conversation_id = c.id AND c.workspace_id = $1 AND cm.user_id = $2
			RETURNING cm.conversation_id`, wsID, userID)
		if err != nil {
			return err
		}
		if left, err = pgx.CollectRows(rows, pgx.RowTo[int64]); err != nil {
			return err
		}
		if err := addFormerMember(ctx, tx, userID, left); err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `UPDATE tasks t SET assignee_id = NULL FROM projects p WHERE p.id = t.project_id AND p.workspace_id = $1
			AND t.assignee_id = $2 AND t.closed_at IS NULL`, wsID, userID); err != nil {
			return err
		}
		_, err = tx.Exec(ctx, `DELETE FROM workspace_members WHERE workspace_id = $1 AND user_id = $2`, wsID, userID)
		return err
	})
	return left, err
}
