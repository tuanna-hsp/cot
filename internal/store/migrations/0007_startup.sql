-- A script that runs in a session's sandbox before its agent starts.
ALTER TABLE templates ADD COLUMN startup_script TEXT NOT NULL DEFAULT '';
ALTER TABLE templates ADD COLUMN startup_timeout INTEGER NOT NULL DEFAULT 300; -- seconds

-- Which template a sandbox came from, also after its snapshot is deleted.
ALTER TABLE sandboxes ADD COLUMN template_id TEXT REFERENCES templates(id) ON DELETE SET NULL;
UPDATE sandboxes SET template_id = (SELECT template_id FROM snapshots s WHERE s.id = sandboxes.snapshot_id);
