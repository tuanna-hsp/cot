package store

import (
	"context"
	"encoding/json"
)

// SessionRepo is a repository of a session.
type SessionRepo struct {
	Path       string // "" until cloned
	Position   int
	Picked     bool   // chosen by the user (otherwise it came with the environment)
	URL        string // clone URL, "" if it only exists in the environment
	BaseBranch string
	BaseSHA    string
	Ready      bool
}

// PutSessionRepo inserts or replaces a session's repository at r.Position.
func (s *Store) PutSessionRepo(ctx context.Context, sessionID string, r SessionRepo) error {
	_, err := s.db.ExecContext(ctx, `INSERT INTO session_repos (session_id, path, position, picked, url, base_branch, base_sha, ready) VALUES (?,?,?,?,?,?,?,?)
		ON CONFLICT (session_id, position) DO UPDATE SET path=excluded.path, picked=excluded.picked, url=excluded.url,
			base_branch=excluded.base_branch, base_sha=excluded.base_sha, ready=excluded.ready`,
		sessionID, r.Path, r.Position, r.Picked, r.URL, r.BaseBranch, r.BaseSHA, r.Ready)
	return mapErr(err)
}

// ListSessionRepos lists a session's repositories in pick order.
func (s *Store) ListSessionRepos(ctx context.Context, sessionID string) ([]SessionRepo, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT path, position, picked, url, base_branch, base_sha, ready FROM session_repos WHERE session_id=? ORDER BY position`, sessionID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []SessionRepo
	for rows.Next() {
		var r SessionRepo
		if err := rows.Scan(&r.Path, &r.Position, &r.Picked, &r.URL, &r.BaseBranch, &r.BaseSHA, &r.Ready); err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

// SetSessionChanges stores change totals. It does not count as activity.
func (s *Store) SetSessionChanges(ctx context.Context, sessionID string, changes json.RawMessage) error {
	_, err := s.db.ExecContext(ctx, `UPDATE sessions SET changes_json=? WHERE id=?`, string(changes), sessionID)
	return err
}

// HarnessOptions is what a harness last offered a user.
type HarnessOptions struct {
	Config json.RawMessage `json:"config,omitempty"`
	Modes  json.RawMessage `json:"modes,omitempty"`
}

// SetHarnessOptions remembers what a harness offers a user.
func (s *Store) SetHarnessOptions(ctx context.Context, user, harness string, o HarnessOptions) error {
	_, err := s.db.ExecContext(ctx, `INSERT INTO harness_options (user_id, harness_id, config_json, modes_json) VALUES (?,?,?,?)
		ON CONFLICT (user_id, harness_id) DO UPDATE SET config_json=excluded.config_json, modes_json=excluded.modes_json`,
		user, harness, string(o.Config), string(o.Modes))
	return err
}

// ListHarnessOptions returns a user's remembered options by harness id.
func (s *Store) ListHarnessOptions(ctx context.Context, user string) (map[string]HarnessOptions, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT harness_id, config_json, modes_json FROM harness_options WHERE user_id=?`, user)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string]HarnessOptions{}
	for rows.Next() {
		var id, config, modes string
		if err := rows.Scan(&id, &config, &modes); err != nil {
			return nil, err
		}
		var o HarnessOptions
		if config != "" {
			o.Config = json.RawMessage(config)
		}
		if modes != "" {
			o.Modes = json.RawMessage(modes)
		}
		out[id] = o
	}
	return out, rows.Err()
}
