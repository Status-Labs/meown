-- People and bots who used to be in a conversation, so what they wrote keeps a name and picture.
CREATE TABLE former_members (
    conversation_id BIGINT NOT NULL REFERENCES conversations (id) ON DELETE CASCADE,
    user_id         BIGINT NOT NULL REFERENCES users (id) ON DELETE CASCADE,
    left_at         TIMESTAMPTZ, -- unknown for those who left before this table existed
    PRIMARY KEY (conversation_id, user_id)
);
INSERT INTO former_members (conversation_id, user_id)
    SELECT DISTINCT m.conversation_id, m.author_id FROM messages m
    WHERE NOT EXISTS (SELECT 1 FROM conversation_members cm WHERE cm.conversation_id = m.conversation_id AND cm.user_id = m.author_id);
INSERT INTO former_members (conversation_id, user_id)
    SELECT c.id, u.id FROM conversations c JOIN users u ON u.id::text IN (split_part(c.dm_key, ':', 1), split_part(c.dm_key, ':', 2))
    WHERE c.kind = 'dm' AND NOT EXISTS (SELECT 1 FROM conversation_members cm WHERE cm.conversation_id = c.id AND cm.user_id = u.id)
    ON CONFLICT DO NOTHING;

-- Removed bots and agents keep their settings and tasks, as a record. Their keys are erased.
ALTER TABLE bots ADD COLUMN removed_at TIMESTAMPTZ, ADD COLUMN removed_by BIGINT REFERENCES users (id);
