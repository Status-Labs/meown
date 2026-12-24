-- Uploaded files. A file is uploaded into a conversation first and attached to a
-- message when the message is sent; unattached uploads are cleaned up after a day.
CREATE TABLE files (
    id              BIGINT GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    blob_key        TEXT NOT NULL UNIQUE,
    -- Downscaled preview for large images, if one was made.
    thumb_key       TEXT,
    uploader_id     BIGINT NOT NULL REFERENCES users (id) ON DELETE CASCADE,
    conversation_id BIGINT NOT NULL REFERENCES conversations (id) ON DELETE CASCADE,
    message_id      BIGINT REFERENCES messages (id) ON DELETE CASCADE,
    name            TEXT NOT NULL,
    content_type    TEXT NOT NULL,
    size            BIGINT NOT NULL,
    -- Display size for images (after EXIF rotation), so clients can reserve space.
    width           INT,
    height          INT,
    created_at      TIMESTAMPTZ NOT NULL DEFAULT now()
);
CREATE INDEX files_message ON files (message_id) WHERE message_id IS NOT NULL;
CREATE INDEX files_unattached ON files (created_at) WHERE message_id IS NULL;

-- Blob key of the user's 256px avatar, if they set one.
ALTER TABLE users ADD COLUMN avatar TEXT;
