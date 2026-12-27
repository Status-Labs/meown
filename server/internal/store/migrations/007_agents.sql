-- An AI agent is a bot whose work is done by a coding agent (such as OpenCode) on an agent
-- runner, a separate server that asks for tasks. See agents/README.md.
CREATE TABLE agents (
    bot_id             BIGINT PRIMARY KEY REFERENCES bots (user_id) ON DELETE CASCADE,
    agent              TEXT NOT NULL,
    provider           TEXT NOT NULL,
    model              TEXT NOT NULL,
    instructions       TEXT NOT NULL DEFAULT '',
    -- The model provider's API key, encrypted with a key derived from the server's secret.
    api_key            BYTEA NOT NULL,
    -- Its last characters, to tell keys apart.
    key_hint           TEXT NOT NULL,
    time_limit_minutes INT NOT NULL
);

CREATE TABLE agent_tasks (
    id                BIGINT GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    bot_id            BIGINT NOT NULL REFERENCES agents (bot_id) ON DELETE CASCADE,
    conversation_id   BIGINT NOT NULL REFERENCES conversations (id) ON DELETE CASCADE,
    requested_by      BIGINT NOT NULL REFERENCES users (id),
    state             TEXT NOT NULL DEFAULT 'queued' CHECK (state IN ('queued', 'running', 'done', 'stopped', 'failed')),
    -- The runner working on it, and when it last checked in.
    runner            TEXT,
    seen_at           TIMESTAMPTZ,
    stop_requested    BOOLEAN NOT NULL DEFAULT false,
    -- The bot's message that shows progress.
    status_message_id BIGINT REFERENCES messages (id) ON DELETE SET NULL,
    created_at        TIMESTAMPTZ NOT NULL DEFAULT now(),
    started_at        TIMESTAMPTZ,
    finished_at       TIMESTAMPTZ
);
-- An agent does one task at a time in a conversation; more messages become follow-ups to it.
CREATE UNIQUE INDEX agent_tasks_active ON agent_tasks (bot_id, conversation_id) WHERE state IN ('queued', 'running');
CREATE INDEX agent_tasks_open ON agent_tasks (id) WHERE state IN ('queued', 'running');

-- The messages a task was given: the one that started it, then follow-ups.
CREATE TABLE agent_inputs (
    id         BIGINT GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    task_id    BIGINT NOT NULL REFERENCES agent_tasks (id) ON DELETE CASCADE,
    message_id BIGINT NOT NULL REFERENCES messages (id) ON DELETE CASCADE
);
CREATE INDEX agent_inputs_task ON agent_inputs (task_id, id);
