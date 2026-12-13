-- Templates are now called environments.
ALTER TABLE templates RENAME TO environments;
ALTER TABLE template_maintainers RENAME TO environment_maintainers;
ALTER TABLE environment_maintainers RENAME COLUMN template_id TO environment_id;
ALTER TABLE template_locks RENAME TO environment_locks;
ALTER TABLE environment_locks RENAME COLUMN template_id TO environment_id;
ALTER TABLE snapshots RENAME COLUMN template_id TO environment_id;
ALTER TABLE sandboxes RENAME COLUMN template_id TO environment_id;

-- The scope is part of what encrypts a secret, so the secrets of a template
-- cannot be read under the new name and are dropped.
DROP TRIGGER secrets_of_deleted_template;
ALTER TABLE secrets RENAME TO old_secrets;
CREATE TABLE secrets (
    scope      TEXT NOT NULL CHECK (scope IN ('team', 'environment', 'personal')),
    scope_id   TEXT NOT NULL DEFAULT '', -- environment or user id
    name       TEXT NOT NULL,
    value      BLOB NOT NULL,
    updated_by TEXT NOT NULL,
    updated_at TEXT NOT NULL,
    PRIMARY KEY (scope, scope_id, name)
);
INSERT INTO secrets SELECT * FROM old_secrets WHERE scope <> 'template';
DROP TABLE old_secrets;
CREATE TRIGGER secrets_of_deleted_environment AFTER DELETE ON environments
BEGIN DELETE FROM secrets WHERE scope = 'environment' AND scope_id = OLD.id; END;
