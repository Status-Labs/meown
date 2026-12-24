package store

import (
	"context"
	"encoding/json"
	"errors"
	"time"

	"github.com/jackc/pgx/v5"
)

// Attachment is a file as shown on a message. The API fills in URL and ThumbURL.
type Attachment struct {
	ID          int64   `json:"id"`
	Name        string  `json:"name"`
	ContentType string  `json:"content_type"`
	Size        int64   `json:"size"`
	Width       *int    `json:"width"`
	Height      *int    `json:"height"`
	HasThumb    bool    `json:"-"`
	URL         string  `json:"url"`
	ThumbURL    *string `json:"thumb_url"`
}

// UnmarshalJSON reads has_thumb from SQL-built JSON, which the API never sends.
func (a *Attachment) UnmarshalJSON(b []byte) error {
	type plain Attachment
	var v struct {
		plain
		HasThumb bool `json:"has_thumb"`
	}
	if err := json.Unmarshal(b, &v); err != nil {
		return err
	}
	*a = Attachment(v.plain)
	a.HasThumb = v.HasThumb
	return nil
}

// File is an uploaded file's full record.
type File struct {
	Attachment
	BlobKey        string
	ThumbKey       *string
	UploaderID     int64
	ConversationID int64
	MessageID      *int64
}

func (s *Store) CreateFile(ctx context.Context, f File) (File, error) {
	err := s.db.QueryRow(ctx, `INSERT INTO files
		(blob_key, thumb_key, uploader_id, conversation_id, name, content_type, size, width, height)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9) RETURNING id`,
		f.BlobKey, f.ThumbKey, f.UploaderID, f.ConversationID, f.Name, f.ContentType, f.Size, f.Width, f.Height).Scan(&f.ID)
	f.HasThumb = f.ThumbKey != nil
	return f, err
}

func (s *Store) File(ctx context.Context, id int64) (File, error) {
	var f File
	err := s.db.QueryRow(ctx, `SELECT id, blob_key, thumb_key, uploader_id, conversation_id, message_id,
			name, content_type, size, width, height FROM files WHERE id = $1`, id).
		Scan(&f.ID, &f.BlobKey, &f.ThumbKey, &f.UploaderID, &f.ConversationID, &f.MessageID,
			&f.Name, &f.ContentType, &f.Size, &f.Width, &f.Height)
	if errors.Is(err, pgx.ErrNoRows) {
		return f, ErrNotFound
	}
	f.HasThumb = f.ThumbKey != nil
	return f, err
}

// DeleteStaleUploads removes uploads never attached to a message and created before cutoff.
// It returns their blob keys (files and thumbnails) so the caller can delete the contents.
func (s *Store) DeleteStaleUploads(ctx context.Context, cutoff time.Time) ([]string, error) {
	rows, err := s.db.Query(ctx, `DELETE FROM files WHERE message_id IS NULL AND created_at < $1
		RETURNING blob_key, thumb_key`, cutoff)
	if err != nil {
		return nil, err
	}
	var keys []string
	var key string
	var thumb *string
	_, err = pgx.ForEachRow(rows, []any{&key, &thumb}, func() error {
		keys = append(keys, key)
		if thumb != nil {
			keys = append(keys, *thumb)
		}
		return nil
	})
	return keys, err
}

// SetAvatar sets (or with nil clears) the user's avatar and returns the previous blob key.
func (s *Store) SetAvatar(ctx context.Context, userID int64, key *string) (old *string, err error) {
	err = s.db.QueryRow(ctx, `UPDATE users u SET avatar = $2 FROM users prev
		WHERE u.id = $1 AND prev.id = u.id RETURNING prev.avatar`, userID, key).Scan(&old)
	return old, err
}

// SetDisplayName updates the user's display name and returns the user.
func (s *Store) SetDisplayName(ctx context.Context, userID int64, name string) (User, error) {
	return scanUser(s.db.QueryRow(ctx, `UPDATE users u SET display_name = $2 WHERE u.id = $1 RETURNING `+userCols, userID, name))
}

// AvatarExists reports whether key is some user's current avatar.
func (s *Store) AvatarExists(ctx context.Context, key string) (bool, error) {
	var ok bool
	err := s.db.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM users WHERE avatar = $1)`, key).Scan(&ok)
	return ok, err
}

// Contacts returns the ids of users who share at least one conversation with userID.
func (s *Store) Contacts(ctx context.Context, userID int64) ([]int64, error) {
	rows, err := s.db.Query(ctx, `SELECT DISTINCT o.user_id FROM conversation_members me
		JOIN conversation_members o ON o.conversation_id = me.conversation_id
		WHERE me.user_id = $1 AND o.user_id <> $1`, userID)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, pgx.RowTo[int64])
}

func jsonUnmarshal(b []byte, v any) error { return json.Unmarshal(b, v) }
