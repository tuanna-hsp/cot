-- foreign_keys: off
-- Environments are recipes now: a setup script that each runner builds and
-- caches, a startup script and an allowlist. Snapshots and edit locks are
-- gone. An environment's old instance is left behind; cotd deletes it.

CREATE TABLE environments_new (
    id              TEXT PRIMARY KEY,
    name            TEXT NOT NULL UNIQUE,
    setup_script    TEXT NOT NULL DEFAULT '',
    setup_timeout   INTEGER NOT NULL DEFAULT 1800,
    startup_script  TEXT NOT NULL DEFAULT '',
    startup_timeout INTEGER NOT NULL DEFAULT 300,
    egress_mode     TEXT NOT NULL DEFAULT 'open' CHECK (egress_mode IN ('open', 'allowlist')),
    egress_allow    TEXT NOT NULL DEFAULT '',
    created_by      TEXT NOT NULL DEFAULT '', -- '' for the default environment
    created_at      TEXT NOT NULL,
    updated_by      TEXT NOT NULL DEFAULT '',
    updated_at      TEXT NOT NULL DEFAULT ''
);
INSERT INTO environments_new (id, name, startup_script, startup_timeout, egress_mode, egress_allow, created_by, created_at)
    SELECT id, name, startup_script, startup_timeout, egress_mode, egress_allow, created_by_user_id, created_at FROM environments;
DROP TABLE environment_locks;
DROP TABLE snapshots;
DROP TABLE environments;
ALTER TABLE environments_new RENAME TO environments;
CREATE TRIGGER secrets_of_deleted_environment AFTER DELETE ON environments
BEGIN DELETE FROM secrets WHERE scope = 'environment' AND scope_id = OLD.id; END;

-- A build is an instance on one runner made from the base image and the
-- setup script whose hash is key. Sessions clone its snapshot. agents_json
-- maps each agent installed in it to when.
CREATE TABLE environment_builds (
    id             TEXT PRIMARY KEY,
    environment_id TEXT NOT NULL REFERENCES environments(id) ON DELETE CASCADE,
    runner_id      TEXT NOT NULL REFERENCES runners(id) ON DELETE CASCADE,
    key            TEXT NOT NULL,
    status         TEXT NOT NULL CHECK (status IN ('building', 'ready')),
    driver_ref     TEXT NOT NULL UNIQUE,
    snapshot       TEXT NOT NULL DEFAULT '',
    agents_json    TEXT NOT NULL DEFAULT '{}',
    created_at     TEXT NOT NULL,
    last_used_at   TEXT NOT NULL
);
CREATE INDEX environment_builds_by_env ON environment_builds (environment_id, runner_id);

CREATE TABLE sandboxes_new (
    id             TEXT PRIMARY KEY,
    environment_id TEXT REFERENCES environments(id) ON DELETE SET NULL,
    build_id       TEXT REFERENCES environment_builds(id) ON DELETE SET NULL,
    runner_id      TEXT NOT NULL REFERENCES runners(id),
    owner_user_id  TEXT NOT NULL REFERENCES users(id),
    name           TEXT NOT NULL,
    driver_ref     TEXT NOT NULL UNIQUE,
    status         TEXT NOT NULL CHECK (status IN ('provisioning', 'running', 'stopping', 'stopped', 'unreachable', 'error', 'destroyed')),
    error          TEXT NOT NULL DEFAULT '',
    limits_json    TEXT NOT NULL DEFAULT '{}',
    created_at     TEXT NOT NULL,
    agent_token    TEXT NOT NULL DEFAULT '',
    managed        INTEGER NOT NULL DEFAULT 0,
    work_json      TEXT NOT NULL DEFAULT '',
    egress         TEXT NOT NULL DEFAULT '',
    UNIQUE (owner_user_id, name)
);
INSERT INTO sandboxes_new (id, environment_id, runner_id, owner_user_id, name, driver_ref, status, error, limits_json, created_at, agent_token, managed, work_json, egress)
    SELECT id, environment_id, runner_id, owner_user_id, name, driver_ref, status, error, limits_json, created_at, agent_token, managed, work_json, egress FROM sandboxes;
DROP TABLE sandboxes;
ALTER TABLE sandboxes_new RENAME TO sandboxes;
