-- Waiting for a limit to reset no longer forgets the fallback list: whether
-- sessions continue with it is kept apart.
ALTER TABLE users ADD COLUMN fallback_on INTEGER NOT NULL DEFAULT 0;
UPDATE users SET fallback_on = 1 WHERE fallback_agents NOT IN ('', '[]');
