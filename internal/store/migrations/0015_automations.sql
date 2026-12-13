-- Automations start a session on a schedule, as their owner, with a task as
-- its first message. Each run is a normal session that the owner can open.
CREATE TABLE automations (
  id          TEXT PRIMARY KEY,
  owner_id    TEXT NOT NULL,
  name        TEXT NOT NULL,
  schedule    TEXT NOT NULL,            -- a cron expression
  timezone    TEXT NOT NULL,            -- IANA name, such as Europe/Berlin
  enabled     INTEGER NOT NULL DEFAULT 1,
  spec        TEXT NOT NULL,            -- JSON: environment, harness, repos, mode, config, prompt
  next_run_at TEXT NOT NULL DEFAULT '', -- RFC 3339 UTC; '' when paused or never
  created_at  TEXT NOT NULL,
  updated_at  TEXT NOT NULL
);
CREATE INDEX automations_owner ON automations (owner_id);
CREATE INDEX automations_due ON automations (next_run_at) WHERE enabled = 1;

CREATE TABLE automation_runs (
  id            INTEGER PRIMARY KEY AUTOINCREMENT,
  automation_id TEXT NOT NULL REFERENCES automations (id) ON DELETE CASCADE,
  session_id    TEXT NOT NULL DEFAULT '', -- '' if it did not start
  trigger       TEXT NOT NULL,            -- schedule|manual
  error         TEXT NOT NULL DEFAULT '',
  started_at    TEXT NOT NULL
);
CREATE INDEX automation_runs_automation ON automation_runs (automation_id, id);
