-- Signing in with Google on a cotd reached outside the tailnet. A Google
-- account is a user's when its verified email is the user's signin_email.
ALTER TABLE users ADD COLUMN signin_email TEXT;
CREATE UNIQUE INDEX users_signin_email ON users (signin_email) WHERE signin_email IS NOT NULL;

-- Browser sessions; the cookie holds the token, this table its hash.
CREATE TABLE web_sessions (
  token_hash TEXT PRIMARY KEY,
  user_id    TEXT NOT NULL REFERENCES users (id) ON DELETE CASCADE,
  created_at TEXT NOT NULL,
  expires_at TEXT NOT NULL,
  user_agent TEXT NOT NULL DEFAULT ''
);
CREATE INDEX web_sessions_user ON web_sessions (user_id);

-- A sign-in of the desktop app, finished in the system browser: the app
-- shows code and polls with its secret; the browser confirms the code once
-- Google said who the user is.
CREATE TABLE signin_handoffs (
  id            TEXT PRIMARY KEY,
  code          TEXT NOT NULL,
  secret_hash   TEXT NOT NULL,
  user_id       TEXT REFERENCES users (id) ON DELETE CASCADE, -- set once Google answered
  confirm_hash  TEXT NOT NULL DEFAULT '',                     -- what the confirming form must bring
  confirmed     INTEGER NOT NULL DEFAULT 0,
  expires_at    TEXT NOT NULL
);
