package store

import (
	"context"
	"errors"
	"time"

	"github.com/jackc/pgx/v5"
)

// APIToken describes a token; the secret itself is only shown when created.
type APIToken struct {
	ID         int64      `json:"id"`
	Name       string     `json:"name"`
	Scopes     []string   `json:"scopes"`
	CreatedAt  time.Time  `json:"created_at"`
	LastUsedAt *time.Time `json:"last_used_at"`
}

func (s *Store) CreateToken(ctx context.Context, userID int64, name, token string, scopes []string) (APIToken, error) {
	t := APIToken{Name: name, Scopes: scopes}
	err := s.db.QueryRow(ctx, `INSERT INTO api_tokens (user_id, name, token_hash, scopes) VALUES ($1, $2, $3, $4)
		RETURNING id, created_at`, userID, name, hashToken(token), scopes).Scan(&t.ID, &t.CreatedAt)
	t.CreatedAt = t.CreatedAt.UTC()
	return t, err
}

func (s *Store) Tokens(ctx context.Context, userID int64) ([]APIToken, error) {
	rows, err := s.db.Query(ctx, `SELECT id, name, scopes, created_at, last_used_at FROM api_tokens
		WHERE user_id = $1 ORDER BY id`, userID)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, func(r pgx.CollectableRow) (APIToken, error) {
		var t APIToken
		err := r.Scan(&t.ID, &t.Name, &t.Scopes, &t.CreatedAt, &t.LastUsedAt)
		t.CreatedAt = t.CreatedAt.UTC()
		return t, err
	})
}

// RevokeToken deletes one of the user's tokens; ErrNotFound if it isn't theirs.
func (s *Store) RevokeToken(ctx context.Context, userID, id int64) error {
	tag, err := s.db.Exec(ctx, `DELETE FROM api_tokens WHERE id = $1 AND user_id = $2`, id, userID)
	if err == nil && tag.RowsAffected() == 0 {
		return ErrNotFound
	}
	return err
}

// UserByAPIToken returns the token's user and scopes, and notes when it was last used (at most once a minute).
func (s *Store) UserByAPIToken(ctx context.Context, token string) (User, []string, error) {
	var scopes []string
	u, err := scanUser(s.db.QueryRow(ctx, `WITH t AS (SELECT id, user_id, scopes, last_used_at FROM api_tokens WHERE token_hash = $1),
		touch AS (UPDATE api_tokens SET last_used_at = now() WHERE id = (SELECT id FROM t)
		          AND ((SELECT last_used_at FROM t) IS NULL OR (SELECT last_used_at FROM t) < now() - interval '1 minute'))
		SELECT `+userCols+`, t.scopes FROM t JOIN users u ON u.id = t.user_id`, hashToken(token)), &scopes)
	if errors.Is(err, pgx.ErrNoRows) {
		return User{}, nil, ErrNotFound
	}
	return u, scopes, err
}
