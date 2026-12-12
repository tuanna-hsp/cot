package store

import (
	"context"
	"database/sql"
	"encoding/json"
)

// Session states.
const (
	SessionStarting = "starting"
	SessionIdle     = "idle"
	SessionRunning  = "running"
	SessionWaiting  = "waiting_permission"
	SessionEnded    = "ended"
)

// Session is a conversation with one harness in one sandbox.
type Session struct {
	ID                string          `json:"id"`
	SandboxID         string          `json:"sandbox_id"`
	Sandbox           string          `json:"sandbox"`          // sandbox name
	Environment       string          `json:"environment"`      // "<template>@<label>"
	WorkspaceStatus   string          `json:"workspace_status"` // the sandbox's status
	OwnerUserID       string          `json:"owner_user_id"`
	HarnessID         string          `json:"harness"`
	Title             string          `json:"title"`
	Cwd               string          `json:"cwd"`
	Status            string          `json:"status"`
	AgentRef          string          `json:"-"`
	AgentAckedSeq     int64           `json:"-"`
	ProviderSessionID string          `json:"provider_session_id,omitempty"`
	Modes             json.RawMessage `json:"modes,omitempty"`
	ModeID            string          `json:"mode_id,omitempty"`
	// Config is the harness's ACP config options (model, effort, ...).
	Config json.RawMessage `json:"config,omitempty"`
	// Picks are the config values the user chose, kept across restarts.
	Picks map[string]string `json:"-"`
	// Usage is the last reported context usage ({used, size} in tokens).
	Usage json.RawMessage `json:"usage,omitempty"`
	// Changes are the last known totals ({files, additions, deletions}).
	Changes json.RawMessage `json:"changes,omitempty"`
	// PendingPrompt is the first message while it has not been sent.
	PendingPrompt string `json:"pending_prompt,omitempty"`
	// Branch is the name for branches Twinbox creates for this session.
	Branch    string `json:"-"`
	CreatedAt string `json:"created_at"`
	UpdatedAt string `json:"updated_at"`
}

const sessCols = `e.id, e.sandbox_id, x.name, coalesce(t.name || '@' || s.label, ''), x.status, e.owner_user_id, e.harness_id, e.title, e.cwd, e.status, e.agent_ref, e.agent_acked_seq, e.provider_session_id, e.modes_json, e.mode_id, e.config_json, e.picks_json, e.usage_json, e.changes_json, e.pending_prompt, e.branch, e.created_at, e.updated_at`
const sessFrom = ` FROM sessions e JOIN sandboxes x ON x.id = e.sandbox_id
	LEFT JOIN snapshots s ON s.id = x.snapshot_id LEFT JOIN templates t ON t.id = s.template_id`

func scanSessions(rows *sql.Rows) ([]*Session, error) {
	defer rows.Close()
	var out []*Session
	for rows.Next() {
		var e Session
		var modes, config, picks, usage, changes string
		if err := rows.Scan(&e.ID, &e.SandboxID, &e.Sandbox, &e.Environment, &e.WorkspaceStatus, &e.OwnerUserID, &e.HarnessID, &e.Title, &e.Cwd, &e.Status, &e.AgentRef, &e.AgentAckedSeq,
			&e.ProviderSessionID, &modes, &e.ModeID, &config, &picks, &usage, &changes, &e.PendingPrompt, &e.Branch, &e.CreatedAt, &e.UpdatedAt); err != nil {
			return nil, err
		}
		if modes != "" {
			e.Modes = json.RawMessage(modes)
		}
		raw := func(s string) json.RawMessage {
			if s == "" {
				return nil
			}
			return json.RawMessage(s)
		}
		e.Config, e.Usage, e.Changes = raw(config), raw(usage), raw(changes)
		if picks != "" {
			_ = json.Unmarshal([]byte(picks), &e.Picks)
		}
		out = append(out, &e)
	}
	return out, rows.Err()
}

// CreateSession inserts a session.
func (s *Store) CreateSession(ctx context.Context, e *Session) error {
	e.CreatedAt = now()
	e.UpdatedAt = e.CreatedAt
	picks := ""
	if len(e.Picks) > 0 {
		b, _ := json.Marshal(e.Picks)
		picks = string(b)
	}
	_, err := s.db.ExecContext(ctx, `INSERT INTO sessions (id, sandbox_id, owner_user_id, harness_id, title, cwd, status, agent_ref, created_at, updated_at, mode_id, picks_json, pending_prompt, branch)
		VALUES (?,?,?,?,?,?,?,?,?,?,?,?,?,?)`, e.ID, e.SandboxID, e.OwnerUserID, e.HarnessID, e.Title, e.Cwd, e.Status, e.AgentRef, e.CreatedAt, e.UpdatedAt, e.ModeID, picks, e.PendingPrompt, e.Branch)
	return mapErr(err)
}

// GetSession loads a session by id.
func (s *Store) GetSession(ctx context.Context, id string) (*Session, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT `+sessCols+sessFrom+` WHERE e.id=?`, id)
	if err != nil {
		return nil, err
	}
	out, err := scanSessions(rows)
	if err != nil {
		return nil, err
	}
	if len(out) == 0 {
		return nil, ErrNotFound
	}
	return out[0], nil
}

// ListSessions lists the sessions of a sandbox ("" = all), newest first.
func (s *Store) ListSessions(ctx context.Context, sandboxID string) ([]*Session, error) {
	q := `SELECT ` + sessCols + sessFrom
	var args []any
	if sandboxID != "" {
		q += ` WHERE e.sandbox_id=?`
		args = append(args, sandboxID)
	}
	rows, err := s.db.QueryContext(ctx, q+` ORDER BY e.updated_at DESC`, args...)
	if err != nil {
		return nil, err
	}
	return scanSessions(rows)
}

// ListSessionsOfOwner lists a user's sessions in all sandboxes, newest first.
func (s *Store) ListSessionsOfOwner(ctx context.Context, owner string) ([]*Session, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT `+sessCols+sessFrom+` WHERE e.owner_user_id=? ORDER BY e.updated_at DESC`, owner)
	if err != nil {
		return nil, err
	}
	return scanSessions(rows)
}

// SessionUpdate changes selected session columns; nil fields are kept.
type SessionUpdate struct {
	Status            *string
	Title             *string
	AgentRef          *string
	ProviderSessionID *string
	Modes             json.RawMessage
	ModeID            *string
	Cwd               *string
	Config            json.RawMessage
	Picks             map[string]string
	Usage             json.RawMessage
	PendingPrompt     *string
}

// UpdateSession applies u. Setting AgentRef resets the acked seq.
func (s *Store) UpdateSession(ctx context.Context, id string, u SessionUpdate) error {
	q := `UPDATE sessions SET updated_at=?`
	args := []any{now()}
	set := func(col string, v any) {
		q += `, ` + col + `=?`
		args = append(args, v)
	}
	if u.Status != nil {
		set("status", *u.Status)
	}
	if u.Title != nil {
		set("title", *u.Title)
	}
	if u.AgentRef != nil {
		set("agent_ref", *u.AgentRef)
		set("agent_acked_seq", 0)
	}
	if u.ProviderSessionID != nil {
		set("provider_session_id", *u.ProviderSessionID)
	}
	if u.Modes != nil {
		set("modes_json", string(u.Modes))
	}
	if u.ModeID != nil {
		set("mode_id", *u.ModeID)
	}
	if u.Cwd != nil {
		set("cwd", *u.Cwd)
	}
	if u.Config != nil {
		set("config_json", string(u.Config))
	}
	if u.Picks != nil {
		b, _ := json.Marshal(u.Picks)
		set("picks_json", string(b))
	}
	if u.Usage != nil {
		set("usage_json", string(u.Usage))
	}
	if u.PendingPrompt != nil {
		set("pending_prompt", *u.PendingPrompt)
	}
	_, err := s.db.ExecContext(ctx, q+` WHERE id=?`, append(args, id)...)
	return err
}

// EndSessionsOfSandbox marks a sandbox's live sessions ended and returns
// their ids.
func (s *Store) EndSessionsOfSandbox(ctx context.Context, sandboxID string) ([]string, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT id FROM sessions WHERE sandbox_id=? AND status != 'ended'`, sandboxID)
	if err != nil {
		return nil, err
	}
	var ids []string
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			rows.Close()
			return nil, err
		}
		ids = append(ids, id)
	}
	rows.Close()
	_, err = s.db.ExecContext(ctx, `UPDATE sessions SET status='ended', updated_at=? WHERE sandbox_id=? AND status != 'ended'`, now(), sandboxID)
	return ids, err
}

// DeleteSession deletes a session and its events.
func (s *Store) DeleteSession(ctx context.Context, id string) error {
	_, err := s.db.ExecContext(ctx, `DELETE FROM sessions WHERE id=?`, id)
	return err
}

// SessionEvent is a stored session event.
type SessionEvent struct {
	ID       int64           `json:"id"`
	AgentRef string          `json:"-"`
	AgentSeq int64           `json:"-"`
	TS       string          `json:"ts"`
	Kind     string          `json:"kind"`
	Payload  json.RawMessage `json:"payload,omitempty"`
}

// AppendSessionEvent stores an event. Agent events (agentSeq > 0) are
// deduplicated by (agent_ref, agent_seq) and advance the session's acked seq
// in the same transaction; a duplicate returns id 0 and no error.
func (s *Store) AppendSessionEvent(ctx context.Context, sessionID string, ev *SessionEvent) error {
	return s.Tx(ctx, func(tx *sql.Tx) error {
		var seq any
		if ev.AgentSeq > 0 {
			seq = ev.AgentSeq
		}
		if ev.TS == "" {
			ev.TS = now()
		}
		res, err := tx.ExecContext(ctx, `INSERT INTO session_events (session_id, agent_ref, agent_seq, ts, kind, payload_json) VALUES (?,?,?,?,?,?)
			ON CONFLICT (session_id, agent_ref, agent_seq) DO NOTHING`, sessionID, ev.AgentRef, seq, ev.TS, ev.Kind, string(ev.Payload))
		if err != nil {
			return err
		}
		if n, _ := res.RowsAffected(); n == 0 {
			ev.ID = 0
		} else if ev.ID, err = res.LastInsertId(); err != nil {
			return err
		}
		if ev.AgentSeq > 0 {
			_, err = tx.ExecContext(ctx, `UPDATE sessions SET agent_acked_seq=max(agent_acked_seq, ?), updated_at=? WHERE id=? AND agent_ref=?`, ev.AgentSeq, now(), sessionID, ev.AgentRef)
			return err
		}
		_, err = tx.ExecContext(ctx, `UPDATE sessions SET updated_at=? WHERE id=?`, now(), sessionID)
		return err
	})
}

// ListSessionEvents returns events with id > after, oldest first.
func (s *Store) ListSessionEvents(ctx context.Context, sessionID string, after int64, limit int) ([]*SessionEvent, error) {
	if limit <= 0 {
		limit = 100000
	}
	rows, err := s.db.QueryContext(ctx, `SELECT id, agent_ref, coalesce(agent_seq, 0), ts, kind, payload_json FROM session_events
		WHERE session_id=? AND id>? ORDER BY id LIMIT ?`, sessionID, after, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []*SessionEvent
	for rows.Next() {
		var e SessionEvent
		var p string
		if err := rows.Scan(&e.ID, &e.AgentRef, &e.AgentSeq, &e.TS, &e.Kind, &p); err != nil {
			return nil, err
		}
		if p != "" {
			e.Payload = json.RawMessage(p)
		}
		out = append(out, &e)
	}
	return out, rows.Err()
}

// SetSandboxAgentToken stores a sandbox's agent token.
func (s *Store) SetSandboxAgentToken(ctx context.Context, id, token string) error {
	_, err := s.db.ExecContext(ctx, `UPDATE sandboxes SET agent_token=? WHERE id=?`, token, id)
	return err
}

// SandboxAgentToken returns a sandbox's agent token.
func (s *Store) SandboxAgentToken(ctx context.Context, id string) (string, error) {
	var tok string
	err := s.db.QueryRowContext(ctx, `SELECT agent_token FROM sandboxes WHERE id=?`, id).Scan(&tok)
	return tok, mapErr(err)
}

// GetSandboxByID loads a sandbox by id.
func (s *Store) GetSandboxByID(ctx context.Context, id string) (*Sandbox, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT `+sbxCols+sbxFrom+` WHERE x.id=?`, id)
	if err != nil {
		return nil, err
	}
	out, err := scanSandboxes(rows)
	if err != nil {
		return nil, err
	}
	if len(out) == 0 {
		return nil, ErrNotFound
	}
	return out[0], nil
}
