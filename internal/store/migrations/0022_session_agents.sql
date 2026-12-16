-- The agents a session has used. Switching back to one resumes its own
-- conversation; seen_event is the last session event it knows about.
CREATE TABLE session_agents (
    session_id          TEXT NOT NULL REFERENCES sessions(id) ON DELETE CASCADE,
    harness_id          TEXT NOT NULL,
    provider_session_id TEXT NOT NULL DEFAULT '',
    mode_id             TEXT NOT NULL DEFAULT '',
    picks_json          TEXT NOT NULL DEFAULT '',
    seen_event          INTEGER NOT NULL DEFAULT 0,
    PRIMARY KEY (session_id, harness_id)
);

-- Set after a switch: the agent has not seen the events after this one and
-- gets a summary of them with the next message. NULL: it is up to date.
ALTER TABLE sessions ADD COLUMN brief_after INTEGER;
