-- Edits, deletes (soft, so retries and replies stay consistent), replies,
-- reactions, read state and full-text search.
ALTER TABLE messages
    ADD COLUMN edited_at   TIMESTAMPTZ,
    ADD COLUMN deleted_at  TIMESTAMPTZ,
    ADD COLUMN reply_to_id BIGINT REFERENCES messages (id) ON DELETE SET NULL,
    -- 'simple' (no stemming) works for any language; queries use prefix matching.
    ADD COLUMN search      TSVECTOR GENERATED ALWAYS AS (to_tsvector('simple', body)) STORED;
CREATE INDEX messages_search ON messages USING GIN (search);

CREATE TABLE reactions (
    message_id BIGINT NOT NULL REFERENCES messages (id) ON DELETE CASCADE,
    user_id    BIGINT NOT NULL REFERENCES users (id) ON DELETE CASCADE,
    emoji      TEXT NOT NULL,
    created_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    PRIMARY KEY (message_id, emoji, user_id)
);

-- The newest message the member has read, shared by all their devices.
ALTER TABLE conversation_members ADD COLUMN last_read_id BIGINT NOT NULL DEFAULT 0;
-- Existing history counts as read.
UPDATE conversation_members cm SET last_read_id =
    COALESCE((SELECT max(id) FROM messages m WHERE m.conversation_id = cm.conversation_id), 0);
