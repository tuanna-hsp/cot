package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"time"
)

// Automation starts a session on a schedule or on an event, as its owner.
type Automation struct {
	ID            string          `json:"id"`
	OwnerID       string          `json:"-"`
	Name          string          `json:"name"`
	Trigger       string          `json:"trigger"` // schedule|github|slack
	TriggerConfig json.RawMessage `json:"trigger_config"`
	Schedule      string          `json:"schedule"`
	Timezone      string          `json:"timezone"`
	Enabled       bool            `json:"enabled"`
	Spec          json.RawMessage `json:"spec"`
	NextRunAt     string          `json:"next_run_at,omitempty"`
	HookID        string          `json:"-"`
	HookSecrets   []byte          `json:"-"` // sealed
	CreatedAt     string          `json:"created_at"`
	UpdatedAt     string          `json:"updated_at"`
}

// AutomationRun is one start of an automation's session.
type AutomationRun struct {
	ID           int64  `json:"id"`
	AutomationID string `json:"automation_id"`
	SessionID    string `json:"session_id,omitempty"`
	Trigger      string `json:"trigger"` // schedule|manual|github|slack
	Detail       string `json:"detail,omitempty"`
	Error        string `json:"error,omitempty"`
	StartedAt    string `json:"started_at"`
}

const automationCols = `id, owner_id, name, schedule, timezone, enabled, spec, next_run_at, created_at, updated_at,
	trigger, trigger_config, hook_id, hook_secrets`

func scanAutomation(r interface{ Scan(...any) error }) (*Automation, error) {
	var a Automation
	var spec, tc string
	var hook sql.NullString
	if err := r.Scan(&a.ID, &a.OwnerID, &a.Name, &a.Schedule, &a.Timezone, &a.Enabled, &spec, &a.NextRunAt, &a.CreatedAt, &a.UpdatedAt,
		&a.Trigger, &tc, &hook, &a.HookSecrets); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, ErrNotFound
		}
		return nil, err
	}
	a.Spec, a.TriggerConfig, a.HookID = json.RawMessage(spec), json.RawMessage(tc), hook.String
	return &a, nil
}

// PutAutomation adds or replaces an automation.
func (s *Store) PutAutomation(ctx context.Context, a *Automation) error {
	a.UpdatedAt = now()
	if a.CreatedAt == "" {
		a.CreatedAt = a.UpdatedAt
	}
	if a.Trigger == "" {
		a.Trigger = "schedule"
	}
	if len(a.TriggerConfig) == 0 {
		a.TriggerConfig = json.RawMessage("{}")
	}
	hook := sql.NullString{String: a.HookID, Valid: a.HookID != ""}
	_, err := s.db.ExecContext(ctx, `INSERT INTO automations (`+automationCols+`) VALUES (?,?,?,?,?,?,?,?,?,?,?,?,?,?)
		ON CONFLICT (id) DO UPDATE SET name=excluded.name, schedule=excluded.schedule, timezone=excluded.timezone,
		enabled=excluded.enabled, spec=excluded.spec, next_run_at=excluded.next_run_at, updated_at=excluded.updated_at,
		trigger=excluded.trigger, trigger_config=excluded.trigger_config, hook_id=excluded.hook_id, hook_secrets=excluded.hook_secrets`,
		a.ID, a.OwnerID, a.Name, a.Schedule, a.Timezone, a.Enabled, string(a.Spec), a.NextRunAt, a.CreatedAt, a.UpdatedAt,
		a.Trigger, string(a.TriggerConfig), hook, a.HookSecrets)
	return mapErr(err)
}

// GetAutomation returns an automation.
func (s *Store) GetAutomation(ctx context.Context, id string) (*Automation, error) {
	return scanAutomation(s.db.QueryRowContext(ctx, `SELECT `+automationCols+` FROM automations WHERE id=?`, id))
}

// AutomationByHook returns the automation whose hook URL ends in hookID.
func (s *Store) AutomationByHook(ctx context.Context, hookID string) (*Automation, error) {
	if hookID == "" {
		return nil, ErrNotFound
	}
	return scanAutomation(s.db.QueryRowContext(ctx, `SELECT `+automationCols+` FROM automations WHERE hook_id=?`, hookID))
}

// TakeHookDelivery records a delivery and reports whether it is new. It
// forgets deliveries older than a week, which GitHub and Slack no longer
// retry.
func (s *Store) TakeHookDelivery(ctx context.Context, automationID, deliveryID string) (bool, error) {
	t := now()
	if _, err := s.db.ExecContext(ctx, `DELETE FROM hook_deliveries WHERE received_at < ?`,
		time.Now().UTC().Add(-7*24*time.Hour).Format(time.RFC3339Nano)); err != nil {
		return false, err
	}
	r, err := s.db.ExecContext(ctx, `INSERT INTO hook_deliveries (automation_id, delivery_id, received_at) VALUES (?,?,?)
		ON CONFLICT DO NOTHING`, automationID, deliveryID, t)
	if err != nil {
		return false, err
	}
	n, _ := r.RowsAffected()
	return n == 1, nil
}

// CountAutomationRuns counts an automation's runs since t (as now() writes it).
func (s *Store) CountAutomationRuns(ctx context.Context, automationID, since string) (int, error) {
	var n int
	err := s.db.QueryRowContext(ctx, `SELECT count(*) FROM automation_runs WHERE automation_id=? AND started_at >= ?`, automationID, since).Scan(&n)
	return n, err
}

func (s *Store) listAutomations(ctx context.Context, where string, args ...any) ([]*Automation, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT `+automationCols+` FROM automations WHERE `+where, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []*Automation{}
	for rows.Next() {
		a, err := scanAutomation(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, a)
	}
	return out, rows.Err()
}

// ListAutomations lists a user's automations by name.
func (s *Store) ListAutomations(ctx context.Context, ownerID string) ([]*Automation, error) {
	return s.listAutomations(ctx, `owner_id=? ORDER BY name, id`, ownerID)
}

// DueAutomations lists the enabled automations whose next run is at or
// before t (RFC 3339, UTC).
func (s *Store) DueAutomations(ctx context.Context, t string) ([]*Automation, error) {
	return s.listAutomations(ctx, `enabled=1 AND next_run_at != '' AND next_run_at <= ? ORDER BY next_run_at`, t)
}

// ClaimAutomationRun moves an automation's next run from old to next, and
// reports whether it did: false means that something else changed it first.
func (s *Store) ClaimAutomationRun(ctx context.Context, id, old, next string) (bool, error) {
	r, err := s.db.ExecContext(ctx, `UPDATE automations SET next_run_at=? WHERE id=? AND next_run_at=? AND enabled=1`, next, id, old)
	if err != nil {
		return false, err
	}
	n, _ := r.RowsAffected()
	return n == 1, nil
}

// DeleteAutomation removes an automation and its runs.
func (s *Store) DeleteAutomation(ctx context.Context, id string) error {
	r, err := s.db.ExecContext(ctx, `DELETE FROM automations WHERE id=?`, id)
	if err != nil {
		return err
	}
	if n, _ := r.RowsAffected(); n == 0 {
		return ErrNotFound
	}
	return nil
}

// DeleteUserAutomations removes all of a user's automations.
func (s *Store) DeleteUserAutomations(ctx context.Context, ownerID string) error {
	_, err := s.db.ExecContext(ctx, `DELETE FROM automations WHERE owner_id=?`, ownerID)
	return err
}

// AddAutomationRun records a run.
func (s *Store) AddAutomationRun(ctx context.Context, r *AutomationRun) error {
	r.StartedAt = now()
	res, err := s.db.ExecContext(ctx, `INSERT INTO automation_runs (automation_id, session_id, trigger, detail, error, started_at) VALUES (?,?,?,?,?,?)`,
		r.AutomationID, r.SessionID, r.Trigger, r.Detail, r.Error, r.StartedAt)
	if err != nil {
		return err
	}
	r.ID, _ = res.LastInsertId()
	return nil
}

// ListAutomationRuns lists an automation's latest runs, newest first.
func (s *Store) ListAutomationRuns(ctx context.Context, automationID string, limit int) ([]*AutomationRun, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT id, automation_id, session_id, trigger, detail, error, started_at FROM automation_runs
		WHERE automation_id=? ORDER BY id DESC LIMIT ?`, automationID, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []*AutomationRun{}
	for rows.Next() {
		var r AutomationRun
		if err := rows.Scan(&r.ID, &r.AutomationID, &r.SessionID, &r.Trigger, &r.Detail, &r.Error, &r.StartedAt); err != nil {
			return nil, err
		}
		out = append(out, &r)
	}
	return out, rows.Err()
}
