-- Automations can also start from a GitHub or Slack event, which reaches cotd
-- at /hooks/<hook_id>. Schedules stay in schedule; it is '' for event
-- triggers.
ALTER TABLE automations ADD COLUMN trigger TEXT NOT NULL DEFAULT 'schedule'; -- schedule|github|slack
ALTER TABLE automations ADD COLUMN trigger_config TEXT NOT NULL DEFAULT '{}'; -- JSON: event filters
ALTER TABLE automations ADD COLUMN hook_id TEXT;                              -- random; in the hook URL
ALTER TABLE automations ADD COLUMN hook_secrets BLOB;                         -- sealed JSON: signing secret, Slack bot token
CREATE UNIQUE INDEX automations_hook ON automations (hook_id) WHERE hook_id IS NOT NULL;

-- What started a run, such as "Pull request #12 opened by octocat".
ALTER TABLE automation_runs ADD COLUMN detail TEXT NOT NULL DEFAULT '';

-- Deliveries already taken, so that a retried delivery starts nothing.
CREATE TABLE hook_deliveries (
  automation_id TEXT NOT NULL REFERENCES automations (id) ON DELETE CASCADE,
  delivery_id   TEXT NOT NULL,
  received_at   TEXT NOT NULL,
  PRIMARY KEY (automation_id, delivery_id)
);
