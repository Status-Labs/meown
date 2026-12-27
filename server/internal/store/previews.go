package store

import (
	"context"
	"errors"

	"github.com/jackc/pgx/v5"
)

// LinkPreview shows what a message's first link leads to. The API fills in ImageURL.
type LinkPreview struct {
	URL         string `json:"url"`
	Site        string `json:"site"`
	Title       string `json:"title"`
	Description string `json:"description"`
	// ImageOnly means only the image is worth showing, such as for a GIF.
	ImageOnly bool `json:"image_only"`
	// Width, Height and ImageURL are set together, if there is an image.
	Width    *int    `json:"width"`
	Height   *int    `json:"height"`
	ImageURL *string `json:"image_url"`
}

// AddPreview saves a message's preview. It returns false if the message has since been deleted,
// lost that link, or got a preview.
func (s *Store) AddPreview(ctx context.Context, msgID int64, p LinkPreview, imageKey *string) (bool, error) {
	tag, err := s.db.Exec(ctx, `INSERT INTO link_previews
			(message_id, url, site, title, description, image_only, image_key, width, height)
		SELECT m.id, $2, $3, $4, $5, $6, $7, $8, $9 FROM messages m
		WHERE m.id = $1 AND m.deleted_at IS NULL AND strpos(m.body, $2) > 0
		ON CONFLICT (message_id) DO NOTHING`,
		msgID, p.URL, p.Site, p.Title, p.Description, p.ImageOnly, imageKey, p.Width, p.Height)
	return tag.RowsAffected() == 1, err
}

// RemovePreview returns the blob key of the preview's image to delete, if it had one.
func (s *Store) RemovePreview(ctx context.Context, msgID int64) (imageKey *string, err error) {
	err = s.db.QueryRow(ctx, `DELETE FROM link_previews WHERE message_id = $1 RETURNING image_key`, msgID).Scan(&imageKey)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	return imageKey, err
}

// PreviewImage returns the blob key of a message's preview image.
func (s *Store) PreviewImage(ctx context.Context, msgID int64) (string, error) {
	var key *string
	err := s.db.QueryRow(ctx, `SELECT image_key FROM link_previews WHERE message_id = $1`, msgID).Scan(&key)
	if errors.Is(err, pgx.ErrNoRows) || err == nil && key == nil {
		return "", ErrNotFound
	}
	if err != nil {
		return "", err
	}
	return *key, nil
}
