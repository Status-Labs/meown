-- What an agent did in a task: what it thought and said, and the tools it used. Kept for 90 days.
CREATE TABLE agent_steps (
    task_id    BIGINT NOT NULL REFERENCES agent_tasks (id) ON DELETE CASCADE,
    seq        INT NOT NULL,
    kind       TEXT NOT NULL CHECK (kind IN ('thought', 'text', 'tool')),
    title      TEXT NOT NULL,
    input      TEXT NOT NULL,
    output     TEXT NOT NULL,
    status     TEXT NOT NULL,
    created_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    PRIMARY KEY (task_id, seq)
);
-- For finding the task that a message shows.
CREATE INDEX agent_tasks_status_message ON agent_tasks (status_message_id);
