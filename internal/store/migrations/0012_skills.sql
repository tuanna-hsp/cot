-- Skills: playbooks that Cot writes into each session's sandbox, where the
-- agents load them when a task calls for one. Global ones are for everyone;
-- a personal one of the same name replaces it for its owner.
CREATE TABLE skills (
  scope       TEXT NOT NULL CHECK (scope IN ('global', 'personal')),
  owner_id    TEXT NOT NULL DEFAULT '', -- the user, for personal ones
  name        TEXT NOT NULL,
  description TEXT NOT NULL,
  body        TEXT NOT NULL,
  updated_by  TEXT NOT NULL,
  updated_at  TEXT NOT NULL,
  PRIMARY KEY (scope, owner_id, name)
);
