-- The latest plan limits each agent reported for a user's account (ACP quota
-- pools, as JSON).
CREATE TABLE agent_quotas (
  user_id    TEXT NOT NULL REFERENCES users(id),
  harness_id TEXT NOT NULL,
  pools_json TEXT NOT NULL,
  updated_at TEXT NOT NULL,
  PRIMARY KEY (user_id, harness_id)
);
