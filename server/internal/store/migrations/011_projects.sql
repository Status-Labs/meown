-- Projects and their tasks. A task's discussion is a conversation of kind 'task', so comments,
-- files, mentions and AI agents work there as they do in channels. Its members are the people
-- who follow the task; every owner and member of the workspace can read it.
ALTER TABLE conversations DROP CONSTRAINT conversations_kind_check;
ALTER TABLE conversations ADD CONSTRAINT conversations_kind_check CHECK (kind IN ('dm', 'channel', 'task'));

CREATE TABLE projects (
    id           BIGINT GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    workspace_id BIGINT NOT NULL REFERENCES workspaces (id) ON DELETE CASCADE,
    key          TEXT NOT NULL, -- starts its tasks' refs, like WEM-12
    name         TEXT NOT NULL,
    next_number  BIGINT NOT NULL DEFAULT 1,
    created_by   BIGINT NOT NULL REFERENCES users (id),
    created_at   TIMESTAMPTZ NOT NULL DEFAULT now(),
    archived_at  TIMESTAMPTZ,
    UNIQUE (workspace_id, key)
);

-- Bots, AI agents included, only see the projects they're added to.
CREATE TABLE project_bots (
    project_id BIGINT NOT NULL REFERENCES projects (id) ON DELETE CASCADE,
    bot_id     BIGINT NOT NULL REFERENCES bots (user_id) ON DELETE CASCADE,
    PRIMARY KEY (project_id, bot_id)
);
CREATE INDEX project_bots_bot ON project_bots (bot_id);

CREATE TABLE tasks (
    id                BIGINT GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    project_id        BIGINT NOT NULL REFERENCES projects (id) ON DELETE CASCADE,
    number            BIGINT NOT NULL,
    conversation_id   BIGINT NOT NULL UNIQUE REFERENCES conversations (id),
    title             TEXT NOT NULL,
    body              TEXT NOT NULL DEFAULT '',
    status            TEXT NOT NULL CHECK (status IN ('todo', 'doing', 'blocked', 'done', 'dropped')),
    priority          TEXT NOT NULL CHECK (priority IN ('high', 'normal', 'low')),
    assignee_id       BIGINT REFERENCES users (id),
    source_message_id BIGINT REFERENCES messages (id), -- the message it was made from
    created_by        BIGINT NOT NULL REFERENCES users (id),
    created_at        TIMESTAMPTZ NOT NULL DEFAULT now(),
    updated_at        TIMESTAMPTZ NOT NULL DEFAULT now(),
    closed_at         TIMESTAMPTZ,
    UNIQUE (project_id, number)
);
CREATE INDEX tasks_assignee ON tasks (assignee_id) WHERE closed_at IS NULL;

-- One row per change: {"status": ["todo", "doing"]}. Descriptions are noted without their text.
CREATE TABLE task_events (
    id         BIGINT GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    task_id    BIGINT NOT NULL REFERENCES tasks (id) ON DELETE CASCADE,
    actor_id   BIGINT NOT NULL REFERENCES users (id),
    change     JSONB NOT NULL,
    created_at TIMESTAMPTZ NOT NULL DEFAULT now()
);
CREATE INDEX task_events_task ON task_events (task_id);
