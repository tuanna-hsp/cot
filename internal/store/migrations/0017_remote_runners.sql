-- Remote runners (Milestone 5). cotd connects to a remote runner at addr, on
-- the tailnet, with the secret it gave the runner when it joined; the secret
-- is sealed with the secrets key.
ALTER TABLE runners ADD COLUMN addr TEXT NOT NULL DEFAULT '';
ALTER TABLE runners ADD COLUMN secret BLOB;
-- Who may start sessions on it, as a JSON list of user ids; [] is everyone.
ALTER TABLE runners ADD COLUMN users_json TEXT NOT NULL DEFAULT '[]';
ALTER TABLE runners ADD COLUMN error TEXT NOT NULL DEFAULT '';

-- One-time tokens that let a machine join as a runner.
CREATE TABLE runner_joins (
    token_hash TEXT PRIMARY KEY,
    name       TEXT NOT NULL UNIQUE,
    users_json TEXT NOT NULL DEFAULT '[]',
    created_by TEXT NOT NULL,
    expires_at TEXT NOT NULL
);
