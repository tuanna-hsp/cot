-- Milestone 2: agent sessions.

-- Per-sandbox bearer token for twinbox-agent. Never placed in instance
-- config (readable by the guest through /dev/incus).
ALTER TABLE sandboxes ADD COLUMN agent_token TEXT NOT NULL DEFAULT '';

-- A session is a conversation thread with one harness in one sandbox. Each
-- (re)start inside the agent gets a new agent_ref; the provider session id
-- lets a restarted harness resume the conversation (ACP session/load).
CREATE TABLE sessions (
    id                  TEXT PRIMARY KEY,
    sandbox_id          TEXT NOT NULL REFERENCES sandboxes(id) ON DELETE CASCADE,
    owner_user_id       TEXT NOT NULL REFERENCES users(id),
    harness_id          TEXT NOT NULL,
    title               TEXT NOT NULL DEFAULT '',
    cwd                 TEXT NOT NULL DEFAULT '',
    status              TEXT NOT NULL CHECK (status IN ('starting', 'idle', 'running', 'waiting_permission', 'ended')),
    agent_ref           TEXT NOT NULL DEFAULT '',
    agent_acked_seq     INTEGER NOT NULL DEFAULT 0,
    provider_session_id TEXT NOT NULL DEFAULT '',
    modes_json          TEXT NOT NULL DEFAULT '',
    mode_id             TEXT NOT NULL DEFAULT '',
    created_at          TEXT NOT NULL,
    updated_at          TEXT NOT NULL
);
CREATE INDEX sessions_by_sandbox ON sessions (sandbox_id, updated_at);

-- Durable session events. id is the stream position clients resume from.
CREATE TABLE session_events (
    id           INTEGER PRIMARY KEY AUTOINCREMENT,
    session_id   TEXT NOT NULL REFERENCES sessions(id) ON DELETE CASCADE,
    agent_ref    TEXT NOT NULL DEFAULT '',
    agent_seq    INTEGER,
    ts           TEXT NOT NULL,
    kind         TEXT NOT NULL,
    payload_json TEXT NOT NULL DEFAULT '',
    UNIQUE (session_id, agent_ref, agent_seq)
);
CREATE INDEX session_events_by_session ON session_events (session_id, id);
