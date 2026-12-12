-- Repositories of a session: the ones picked when it started and the ones its
-- environment already had. base_sha is where the session's changes begin.
CREATE TABLE session_repos (
    session_id  TEXT NOT NULL REFERENCES sessions(id) ON DELETE CASCADE,
    path        TEXT NOT NULL DEFAULT '', -- '' until cloned
    position    INTEGER NOT NULL,         -- pick order; the first is the working directory
    picked      INTEGER NOT NULL DEFAULT 0,
    url         TEXT NOT NULL DEFAULT '', -- clone URL; '' = only in the environment
    base_branch TEXT NOT NULL DEFAULT '',
    base_sha    TEXT NOT NULL DEFAULT '',
    ready       INTEGER NOT NULL DEFAULT 0,
    PRIMARY KEY (session_id, position)
);

ALTER TABLE sessions ADD COLUMN branch TEXT NOT NULL DEFAULT '';         -- name for new work branches
ALTER TABLE sessions ADD COLUMN config_json TEXT NOT NULL DEFAULT '';    -- current ACP config options
ALTER TABLE sessions ADD COLUMN picks_json TEXT NOT NULL DEFAULT '';     -- the user's choices: option id -> value
ALTER TABLE sessions ADD COLUMN usage_json TEXT NOT NULL DEFAULT '';     -- last context usage
ALTER TABLE sessions ADD COLUMN changes_json TEXT NOT NULL DEFAULT '';   -- last change totals
ALTER TABLE sessions ADD COLUMN pending_prompt TEXT NOT NULL DEFAULT ''; -- first message, until it is sent

-- What each harness offered a user last time, to choose from before a session
-- exists.
CREATE TABLE harness_options (
    user_id     TEXT NOT NULL REFERENCES users(id),
    harness_id  TEXT NOT NULL,
    config_json TEXT NOT NULL DEFAULT '',
    modes_json  TEXT NOT NULL DEFAULT '',
    PRIMARY KEY (user_id, harness_id)
);

-- Repositories found in a template when the snapshot was taken.
ALTER TABLE snapshots ADD COLUMN repos_json TEXT NOT NULL DEFAULT '';
