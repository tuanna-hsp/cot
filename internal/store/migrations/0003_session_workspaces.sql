-- Session-first: a session owns a private sandbox that twinboxd creates,
-- pauses, resumes and deletes with it. managed=1 marks those sandboxes.
ALTER TABLE sandboxes ADD COLUMN managed INTEGER NOT NULL DEFAULT 0;

-- Git work found when the sandbox was last stopped ('' = not known), so that
-- deleting a paused session can warn about it without starting the sandbox.
ALTER TABLE sandboxes ADD COLUMN work_json TEXT NOT NULL DEFAULT '';

-- Sandboxes that already hold exactly one session become that session's own.
UPDATE sandboxes SET managed=1 WHERE (SELECT count(*) FROM sessions e WHERE e.sandbox_id = sandboxes.id) = 1;
