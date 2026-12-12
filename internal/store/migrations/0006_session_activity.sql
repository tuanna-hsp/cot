-- When something last happened in the conversation, to sort and show sessions
-- by. updated_at also counts opened terminals, which keep a session running.
ALTER TABLE sessions ADD COLUMN active_at TEXT NOT NULL DEFAULT '';
UPDATE sessions SET active_at = updated_at;

-- What the agent does or asks for right now, such as a command.
ALTER TABLE sessions ADD COLUMN step TEXT NOT NULL DEFAULT '';
