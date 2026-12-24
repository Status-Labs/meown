-- Bots are users owned by a workspace. They act through an API token, can be told about
-- messages by an outgoing webhook, and can answer slash commands.
ALTER TABLE users ADD COLUMN is_bot BOOLEAN NOT NULL DEFAULT false;

ALTER TABLE workspace_members DROP CONSTRAINT workspace_members_role_check;
-- bot: like a guest, sees only the channels it is added to, but isn't shown as an outside guest.
ALTER TABLE workspace_members ADD CONSTRAINT workspace_members_role_check
    CHECK (role IN ('owner', 'member', 'guest', 'bot'));

CREATE TABLE bots (
    user_id        BIGINT PRIMARY KEY REFERENCES users (id) ON DELETE CASCADE,
    workspace_id   BIGINT NOT NULL REFERENCES workspaces (id) ON DELETE CASCADE,
    created_by     BIGINT NOT NULL REFERENCES users (id),
    -- Messages in the bot's conversations and its slash commands are POSTed here, signed with the secret.
    webhook_url    TEXT,
    webhook_secret TEXT NOT NULL,
    created_at     TIMESTAMPTZ NOT NULL DEFAULT now()
);
CREATE INDEX bots_workspace ON bots (workspace_id);

CREATE TABLE bot_commands (
    bot_id      BIGINT NOT NULL REFERENCES bots (user_id) ON DELETE CASCADE,
    command     TEXT NOT NULL,
    description TEXT NOT NULL DEFAULT '',
    PRIMARY KEY (bot_id, command)
);
