CREATE TABLE workspaces (
    id         BIGINT GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    name       TEXT NOT NULL,
    created_by BIGINT NOT NULL REFERENCES users (id),
    created_at TIMESTAMPTZ NOT NULL DEFAULT now()
);

-- owner: manages the workspace; member: sees all public channels; guest: only channels shared with them.
CREATE TABLE workspace_members (
    workspace_id BIGINT NOT NULL REFERENCES workspaces (id) ON DELETE CASCADE,
    user_id      BIGINT NOT NULL REFERENCES users (id) ON DELETE CASCADE,
    role         TEXT NOT NULL CHECK (role IN ('owner', 'member', 'guest')),
    created_at   TIMESTAMPTZ NOT NULL DEFAULT now(),
    PRIMARY KEY (workspace_id, user_id)
);
CREATE INDEX workspace_members_user ON workspace_members (user_id);

-- Channels are conversations in a workspace. Membership is always explicit in
-- conversation_members: public channels include every non-guest member.
ALTER TABLE conversations DROP CONSTRAINT conversations_kind_check;
ALTER TABLE conversations ADD CONSTRAINT conversations_kind_check CHECK (kind IN ('dm', 'channel'));
ALTER TABLE conversations
    ADD COLUMN workspace_id BIGINT REFERENCES workspaces (id) ON DELETE CASCADE,
    ADD COLUMN name         TEXT,
    ADD COLUMN private      BOOLEAN NOT NULL DEFAULT false;
CREATE UNIQUE INDEX conversations_channel_name ON conversations (workspace_id, name) WHERE kind = 'channel';

CREATE TABLE invites (
    code         TEXT PRIMARY KEY,
    workspace_id BIGINT NOT NULL REFERENCES workspaces (id) ON DELETE CASCADE,
    role         TEXT NOT NULL CHECK (role IN ('member', 'guest')),
    -- For guest invites: the channels the guest can see.
    channel_ids  BIGINT[] NOT NULL DEFAULT '{}',
    created_by   BIGINT NOT NULL REFERENCES users (id),
    created_at   TIMESTAMPTZ NOT NULL DEFAULT now(),
    expires_at   TIMESTAMPTZ NOT NULL,
    revoked_at   TIMESTAMPTZ
);
