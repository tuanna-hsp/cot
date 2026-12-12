-- Environment variables for sessions (FR-4.3). Values are encrypted with a key
-- that is kept outside of the database.
CREATE TABLE secrets (
    scope      TEXT NOT NULL CHECK (scope IN ('team', 'template', 'personal')),
    scope_id   TEXT NOT NULL DEFAULT '', -- template or user id
    name       TEXT NOT NULL,
    value      BLOB NOT NULL,
    updated_by TEXT NOT NULL,
    updated_at TEXT NOT NULL,
    PRIMARY KEY (scope, scope_id, name)
);
CREATE TRIGGER secrets_of_deleted_template AFTER DELETE ON templates
BEGIN DELETE FROM secrets WHERE scope = 'template' AND scope_id = OLD.id; END;
