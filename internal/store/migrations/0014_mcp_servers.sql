-- MCP servers that agents connect to in each session: a program the agent
-- starts in the sandbox, or a URL. Global ones are for everyone; a personal
-- one of the same name replaces it for its owner. Secrets are not stored here:
-- values name them as ${NAME}, filled in inside the sandbox.
CREATE TABLE mcp_servers (
  scope      TEXT NOT NULL CHECK (scope IN ('global', 'personal')),
  owner_id   TEXT NOT NULL DEFAULT '', -- the user, for personal ones
  name       TEXT NOT NULL,
  spec       TEXT NOT NULL,            -- JSON: type, command, args, env, url, headers
  updated_by TEXT NOT NULL,
  updated_at TEXT NOT NULL,
  PRIMARY KEY (scope, owner_id, name)
);
