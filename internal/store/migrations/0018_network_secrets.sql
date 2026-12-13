-- A secret with hosts is a network secret: sandboxes get a placeholder, and
-- the egress proxy sends the value to these hosts only (newline-separated).
ALTER TABLE secrets ADD COLUMN hosts TEXT NOT NULL DEFAULT '';
