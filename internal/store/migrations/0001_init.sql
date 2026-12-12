-- Milestone 1 schema (architecture §4.1). Sessions, session events and secret
-- sets arrive with Milestone 2.

CREATE TABLE users (
    id                    TEXT PRIMARY KEY,
    tailscale_login       TEXT UNIQUE,
    unix_uid              INTEGER UNIQUE,
    display_name          TEXT NOT NULL DEFAULT '',
    git_name              TEXT NOT NULL DEFAULT '',
    git_email             TEXT NOT NULL DEFAULT '',
    role                  TEXT NOT NULL CHECK (role IN ('admin', 'member')),
    status                TEXT NOT NULL CHECK (status IN ('active', 'offboarding', 'removed')),
    max_running_sandboxes INTEGER NOT NULL DEFAULT 4,
    created_at            TEXT NOT NULL
);

CREATE TABLE runners (
    id            TEXT PRIMARY KEY,
    name          TEXT NOT NULL UNIQUE,
    mode          TEXT NOT NULL CHECK (mode IN ('embedded', 'remote')),
    driver        TEXT NOT NULL,
    os            TEXT NOT NULL,
    arch          TEXT NOT NULL,
    labels_json   TEXT NOT NULL DEFAULT '[]',
    status        TEXT NOT NULL CHECK (status IN ('online', 'draining', 'offline')),
    capacity_json TEXT NOT NULL DEFAULT '{}',
    last_seen_at  TEXT NOT NULL,
    created_at    TEXT NOT NULL
);

CREATE TABLE templates (
    id                 TEXT PRIMARY KEY,
    name               TEXT NOT NULL UNIQUE,
    origin_runner_id   TEXT NOT NULL REFERENCES runners(id),
    instance_type      TEXT NOT NULL CHECK (instance_type IN ('container', 'vm')),
    image              TEXT NOT NULL,
    status             TEXT NOT NULL,
    driver_ref         TEXT NOT NULL UNIQUE,
    created_by_user_id TEXT NOT NULL REFERENCES users(id),
    created_at         TEXT NOT NULL
);

CREATE TABLE template_maintainers (
    template_id TEXT NOT NULL REFERENCES templates(id) ON DELETE CASCADE,
    user_id     TEXT NOT NULL REFERENCES users(id),
    PRIMARY KEY (template_id, user_id)
);

-- At most one edit lock per template.
CREATE TABLE template_locks (
    template_id    TEXT PRIMARY KEY REFERENCES templates(id) ON DELETE CASCADE,
    holder_user_id TEXT NOT NULL REFERENCES users(id),
    acquired_at    TEXT NOT NULL
);

CREATE TABLE snapshots (
    id                  TEXT PRIMARY KEY,
    template_id         TEXT NOT NULL REFERENCES templates(id) ON DELETE CASCADE,
    origin_runner_id    TEXT NOT NULL REFERENCES runners(id),
    label               TEXT NOT NULL,
    driver_snapshot_ref TEXT NOT NULL,
    scan_result_json    TEXT NOT NULL DEFAULT '{}',
    notes               TEXT NOT NULL DEFAULT '',
    created_by_user_id  TEXT NOT NULL REFERENCES users(id),
    created_at          TEXT NOT NULL,
    UNIQUE (template_id, label)
);

-- Clones are independent copies, so a sandbox outlives its snapshot.
CREATE TABLE sandboxes (
    id            TEXT PRIMARY KEY,
    snapshot_id   TEXT REFERENCES snapshots(id) ON DELETE SET NULL,
    runner_id     TEXT NOT NULL REFERENCES runners(id),
    owner_user_id TEXT NOT NULL REFERENCES users(id),
    name          TEXT NOT NULL,
    driver_ref    TEXT NOT NULL UNIQUE,
    status        TEXT NOT NULL CHECK (status IN ('provisioning', 'running', 'stopping', 'stopped', 'unreachable', 'error', 'destroyed')),
    error         TEXT NOT NULL DEFAULT '',
    limits_json   TEXT NOT NULL DEFAULT '{}',
    created_at    TEXT NOT NULL,
    UNIQUE (owner_user_id, name)
);

CREATE TABLE auth_connections (
    user_id          TEXT NOT NULL REFERENCES users(id),
    harness_id       TEXT NOT NULL,
    strategy         TEXT NOT NULL,
    status           TEXT NOT NULL CHECK (status IN ('ok', 'expired', 'error', 'unverified')),
    account_label    TEXT NOT NULL DEFAULT '',
    last_verified_at TEXT NOT NULL DEFAULT '',
    updated_at       TEXT NOT NULL,
    PRIMARY KEY (user_id, harness_id)
);

CREATE TABLE audit_events (
    id            INTEGER PRIMARY KEY AUTOINCREMENT,
    ts            TEXT NOT NULL,
    actor_user_id TEXT NOT NULL,
    action        TEXT NOT NULL,
    resource_type TEXT NOT NULL,
    resource_id   TEXT NOT NULL,
    details_json  TEXT NOT NULL DEFAULT ''
);

CREATE TRIGGER audit_events_no_update BEFORE UPDATE ON audit_events
BEGIN SELECT RAISE(ABORT, 'audit_events is append-only'); END;
CREATE TRIGGER audit_events_no_delete BEFORE DELETE ON audit_events
BEGIN SELECT RAISE(ABORT, 'audit_events is append-only'); END;
