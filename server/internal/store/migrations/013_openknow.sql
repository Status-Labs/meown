-- Where a workspace saves what its AI agents did: an OpenKnow server, and who can read it there.
CREATE TABLE openknow (
    workspace_id BIGINT PRIMARY KEY REFERENCES workspaces (id) ON DELETE CASCADE,
    url          TEXT NOT NULL,
    -- The bot's email address on OpenKnow. Only the account that saved a session can change its readers.
    account      TEXT NOT NULL,
    -- Encrypted like agents' API keys.
    token        BYTEA NOT NULL,
    token_hint   TEXT NOT NULL,
    readers      TEXT[] NOT NULL, -- sorted email addresses
    team         BOOLEAN NOT NULL, -- everyone on that OpenKnow server's team
    CHECK (team OR cardinality(readers) > 0)
);
ALTER TABLE agents ADD COLUMN openknow BOOLEAN NOT NULL DEFAULT false;
ALTER TABLE agent_tasks
    -- '' if it isn't to be saved, else waiting, saved or failed.
    ADD COLUMN session_state TEXT NOT NULL DEFAULT '' CHECK (session_state IN ('', 'waiting', 'saved', 'failed')),
    ADD COLUMN session_tries INT NOT NULL DEFAULT 0,
    ADD COLUMN session_next  TIMESTAMPTZ NOT NULL DEFAULT now(),
    ADD COLUMN session_error TEXT NOT NULL DEFAULT '',
    ADD COLUMN session_url   TEXT NOT NULL DEFAULT '',
    -- Its id on the connected OpenKnow server, and who can read it there now.
    ADD COLUMN session_id      TEXT,
    ADD COLUMN session_readers TEXT[] NOT NULL DEFAULT '{}',
    ADD COLUMN session_team    BOOLEAN NOT NULL DEFAULT false;
CREATE INDEX agent_tasks_session ON agent_tasks (session_next) WHERE session_state = 'waiting';
