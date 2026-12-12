-- Messages that wait until the agent can take them: the first message while
-- the session is set up, and the ones sent while the agent works.
CREATE TABLE session_queue (
    id          TEXT PRIMARY KEY,
    session_id  TEXT NOT NULL REFERENCES sessions(id) ON DELETE CASCADE,
    position    INTEGER NOT NULL,
    text        TEXT NOT NULL,
    images_json TEXT NOT NULL DEFAULT '' -- ids in session_images
);
CREATE INDEX session_queue_by_session ON session_queue (session_id, position);

-- Images attached to messages. The event log only has their ids.
CREATE TABLE session_images (
    id         TEXT PRIMARY KEY,
    session_id TEXT NOT NULL REFERENCES sessions(id) ON DELETE CASCADE,
    mime_type  TEXT NOT NULL,
    data       BLOB NOT NULL
);
CREATE INDEX session_images_by_session ON session_images (session_id);

INSERT INTO session_queue (id, session_id, position, text)
    SELECT 'q' || id, id, 1, pending_prompt FROM sessions WHERE pending_prompt != '';
ALTER TABLE sessions DROP COLUMN pending_prompt;

ALTER TABLE sessions ADD COLUMN unread INTEGER NOT NULL DEFAULT 0; -- finished since the user last looked
