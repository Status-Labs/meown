package store

import (
	"context"
	"errors"
	"strings"
	"unicode"

	"github.com/jackc/pgx/v5"
)

// MessageInfo is what permission checks need about a message.
type MessageInfo struct {
	ConversationID int64
	AuthorID       int64
	Deleted        bool
	HasAttachments bool
	Body           string
}

func (s *Store) MessageInfo(ctx context.Context, id int64) (MessageInfo, error) {
	var mi MessageInfo
	err := s.db.QueryRow(ctx, `SELECT conversation_id, author_id, deleted_at IS NOT NULL,
			EXISTS (SELECT 1 FROM files WHERE message_id = $1), body
		FROM messages WHERE id = $1`, id).Scan(&mi.ConversationID, &mi.AuthorID, &mi.Deleted, &mi.HasAttachments, &mi.Body)
	if errors.Is(err, pgx.ErrNoRows) {
		return mi, ErrNotFound
	}
	return mi, err
}

func (s *Store) Message(ctx context.Context, id int64) (Message, error) {
	m, err := scanMessage(s.db.QueryRow(ctx, `SELECT `+messageCols+` FROM messages m WHERE m.id = $1`, id))
	if errors.Is(err, pgx.ErrNoRows) {
		return m, ErrNotFound
	}
	return m, err
}

func (s *Store) EditMessage(ctx context.Context, id int64, body string) (Message, error) {
	if _, err := s.db.Exec(ctx, `UPDATE messages SET body = $2, edited_at = now() WHERE id = $1 AND deleted_at IS NULL`, id, body); err != nil {
		return Message{}, err
	}
	return s.Message(ctx, id)
}

// DeleteMessage clears a message's content and returns the blob keys of its files and
// preview to delete.
// The row stays (marked deleted) so client_id retries and reply quotes stay consistent.
func (s *Store) DeleteMessage(ctx context.Context, id int64) (keys []string, err error) {
	err = pgx.BeginFunc(ctx, s.db, func(tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, `UPDATE messages SET body = '', deleted_at = now() WHERE id = $1`, id); err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `DELETE FROM reactions WHERE message_id = $1`, id); err != nil {
			return err
		}
		rows, err := tx.Query(ctx, `DELETE FROM files WHERE message_id = $1 RETURNING blob_key, thumb_key`, id)
		if err != nil {
			return err
		}
		var key string
		var thumb *string
		_, err = pgx.ForEachRow(rows, []any{&key, &thumb}, func() error {
			keys = append(keys, key)
			if thumb != nil {
				keys = append(keys, *thumb)
			}
			return nil
		})
		if err != nil {
			return err
		}
		var image *string
		err = tx.QueryRow(ctx, `DELETE FROM link_previews WHERE message_id = $1 RETURNING image_key`, id).Scan(&image)
		if image != nil {
			keys = append(keys, *image)
		}
		if errors.Is(err, pgx.ErrNoRows) {
			return nil
		}
		return err
	})
	return keys, err
}

// SetReaction adds (on) or removes the user's emoji reaction and returns the updated message.
func (s *Store) SetReaction(ctx context.Context, msgID, userID int64, emoji string, on bool) (Message, error) {
	var err error
	if on {
		_, err = s.db.Exec(ctx, `INSERT INTO reactions (message_id, user_id, emoji) VALUES ($1, $2, $3)
			ON CONFLICT DO NOTHING`, msgID, userID, emoji)
	} else {
		_, err = s.db.Exec(ctx, `DELETE FROM reactions WHERE message_id = $1 AND user_id = $2 AND emoji = $3`, msgID, userID, emoji)
	}
	if err != nil {
		return Message{}, err
	}
	return s.Message(ctx, msgID)
}

// MarkRead moves the member's read position forward (never back) and returns it.
func (s *Store) MarkRead(ctx context.Context, convID, userID, msgID int64) (int64, error) {
	var last int64
	err := s.db.QueryRow(ctx, `UPDATE conversation_members SET last_read_id = GREATEST(last_read_id, $3)
		WHERE conversation_id = $1 AND user_id = $2 RETURNING last_read_id`, convID, userID, msgID).Scan(&last)
	if errors.Is(err, pgx.ErrNoRows) {
		return msgID, nil // reading a task without following it
	}
	return last, err
}

// searchQuery turns user input into a prefix-matching tsquery ("lau pla" -> "lau:* & pla:*").
// Only letters and digits survive, so the result is always valid tsquery syntax.
func searchQuery(q string) string {
	var terms []string
	for _, w := range strings.FieldsFunc(strings.ToLower(q), func(r rune) bool { return !unicode.IsLetter(r) && !unicode.IsDigit(r) }) {
		if len(terms) == 8 {
			break
		}
		terms = append(terms, w+":*")
	}
	return strings.Join(terms, " & ")
}

// Search finds messages the user can read, newest first. convID 0 searches everywhere.
func (s *Store) Search(ctx context.Context, userID int64, q string, convID int64, limit int) ([]Message, error) {
	tsq := searchQuery(q)
	if tsq == "" {
		return []Message{}, nil
	}
	rows, err := s.db.Query(ctx, `SELECT `+messageCols+` FROM messages m
		JOIN conversation_members cm ON cm.conversation_id = m.conversation_id AND cm.user_id = $1
		WHERE m.search @@ to_tsquery('simple', $2) AND m.deleted_at IS NULL AND ($3 = 0 OR m.conversation_id = $3)
		ORDER BY m.id DESC LIMIT $4`, userID, tsq, convID, limit)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, func(r pgx.CollectableRow) (Message, error) { return scanMessage(r) })
}

// MessagesAround returns up to limit messages centred on id (id and older first, then newer), ascending.
func (s *Store) MessagesAround(ctx context.Context, conversationID, id int64, limit int) ([]Message, error) {
	newer := limit / 2
	rows, err := s.db.Query(ctx, `SELECT * FROM (
		  (SELECT `+messageCols+` FROM messages m WHERE m.conversation_id = $1 AND m.id <= $2 AND m.deleted_at IS NULL ORDER BY m.id DESC LIMIT $3)
		  UNION ALL
		  (SELECT `+messageCols+` FROM messages m WHERE m.conversation_id = $1 AND m.id > $2 AND m.deleted_at IS NULL ORDER BY m.id LIMIT $4)
		) x ORDER BY id`, conversationID, id, limit-newer, newer)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, func(r pgx.CollectableRow) (Message, error) { return scanMessage(r) })
}
