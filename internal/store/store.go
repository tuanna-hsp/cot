// Package store persists cotd state in SQLite (WAL mode).
package store

import (
	"context"
	"database/sql"
	"embed"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"slices"
	"sort"
	"strings"
	"time"

	_ "modernc.org/sqlite"
)

//go:embed migrations/*.sql
var migrations embed.FS

// ErrNotFound is returned when a row does not exist.
var ErrNotFound = errors.New("not found")

// ErrConflict is returned when a unique constraint is violated.
var ErrConflict = errors.New("already exists")

// Store wraps the database.
type Store struct{ db *sql.DB }

// Open opens (and migrates) the database at path. Use ":memory:" in tests.
func Open(path string) (*Store, error) {
	// Transactions take the write lock at once: one that reads first and then
	// writes fails with SQLITE_BUSY, without waiting, if another wrote between.
	dsn := "file:" + path + "?_txlock=immediate&_pragma=foreign_keys(1)&_pragma=busy_timeout(5000)&_pragma=journal_mode(WAL)&_pragma=synchronous(NORMAL)"
	if path == ":memory:" {
		dsn = "file::memory:?_pragma=foreign_keys(1)"
	}
	db, err := sql.Open("sqlite", dsn)
	if err != nil {
		return nil, err
	}
	if path == ":memory:" {
		db.SetMaxOpenConns(1)
	}
	s := &Store{db: db}
	if err := s.migrate(context.Background()); err != nil {
		db.Close()
		return nil, err
	}
	return s, nil
}

// Close closes the database.
func (s *Store) Close() error { return s.db.Close() }

func (s *Store) migrate(ctx context.Context) error {
	if _, err := s.db.ExecContext(ctx, `CREATE TABLE IF NOT EXISTS schema_migrations (version TEXT PRIMARY KEY, applied_at TEXT NOT NULL)`); err != nil {
		return err
	}
	names, err := fs.Glob(migrations, "migrations/*.sql")
	if err != nil {
		return err
	}
	sort.Strings(names)
	for _, n := range names {
		var x string
		err := s.db.QueryRowContext(ctx, `SELECT version FROM schema_migrations WHERE version = ?`, n).Scan(&x)
		if err == nil {
			continue
		}
		if !errors.Is(err, sql.ErrNoRows) {
			return err
		}
		body, err := migrations.ReadFile(n)
		if err != nil {
			return err
		}
		if err := s.migrateOne(ctx, n, string(body)); err != nil {
			return err
		}
	}
	return nil
}

// fkOff marks a migration that rebuilds tables: SQLite can only drop a table
// that others refer to, without cascading, while foreign keys are off. The
// keys are checked before it commits.
const fkOff = "-- foreign_keys: off\n"

func (s *Store) migrateOne(ctx context.Context, n, body string) error {
	conn, err := s.db.Conn(ctx)
	if err != nil {
		return err
	}
	defer conn.Close()
	off := strings.HasPrefix(body, fkOff)
	if off {
		if _, err := conn.ExecContext(ctx, `PRAGMA foreign_keys=OFF`); err != nil {
			return err
		}
		defer conn.ExecContext(context.WithoutCancel(ctx), `PRAGMA foreign_keys=ON`)
	}
	tx, err := conn.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if _, err := tx.ExecContext(ctx, body); err != nil {
		return fmt.Errorf("migration %s: %w", n, err)
	}
	if off {
		var table string
		err := tx.QueryRowContext(ctx, `SELECT "table" FROM pragma_foreign_key_check LIMIT 1`).Scan(&table)
		if err == nil {
			return fmt.Errorf("migration %s: broken foreign keys in %s", n, table)
		}
		if !errors.Is(err, sql.ErrNoRows) {
			return err
		}
	}
	if _, err := tx.ExecContext(ctx, `INSERT INTO schema_migrations VALUES (?, ?)`, n, now()); err != nil {
		return err
	}
	return tx.Commit()
}

func now() string { return time.Now().UTC().Format(time.RFC3339Nano) }

func mapErr(err error) error {
	switch {
	case err == nil:
		return nil
	case errors.Is(err, sql.ErrNoRows):
		return ErrNotFound
	case strings.Contains(err.Error(), "UNIQUE constraint failed"), strings.Contains(err.Error(), "PRIMARY KEY"):
		return fmt.Errorf("%w: %v", ErrConflict, err)
	}
	return err
}

// Tx runs fn in a transaction.
func (s *Store) Tx(ctx context.Context, fn func(*sql.Tx) error) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	if err := fn(tx); err != nil {
		tx.Rollback()
		return err
	}
	return tx.Commit()
}

// ---------------------------------------------------------------------------
// Users

// Roles.
const (
	RoleAdmin  = "admin"
	RoleMember = "member"
)

// User statuses.
const (
	UserActive  = "active"
	UserRemoved = "removed"
)

// User is an allowlisted teammate.
type User struct {
	ID                  string `json:"id"`
	TailscaleLogin      string `json:"tailscale_login,omitempty"`
	SignInEmail         string `json:"signin_email,omitempty"` // for Google sign-in
	UnixUID             *int   `json:"unix_uid,omitempty"`
	DisplayName         string `json:"display_name,omitempty"`
	GitName             string `json:"git_name,omitempty"`
	GitEmail            string `json:"git_email,omitempty"`
	Role                string `json:"role"`
	Status              string `json:"status"`
	MaxRunningSandboxes int    `json:"max_running_sandboxes"`
	CreatedAt           string `json:"created_at"`
}

// IsAdmin reports whether u is an active admin.
func (u *User) IsAdmin() bool { return u != nil && u.Role == RoleAdmin && u.Status == UserActive }

const userCols = `id, tailscale_login, unix_uid, display_name, git_name, git_email, role, status, max_running_sandboxes, created_at, signin_email`

func scanUser(sc interface{ Scan(...any) error }) (*User, error) {
	var u User
	var login, email sql.NullString
	var uid sql.NullInt64
	if err := sc.Scan(&u.ID, &login, &uid, &u.DisplayName, &u.GitName, &u.GitEmail, &u.Role, &u.Status, &u.MaxRunningSandboxes, &u.CreatedAt, &email); err != nil {
		return nil, mapErr(err)
	}
	u.TailscaleLogin, u.SignInEmail = login.String, email.String
	if uid.Valid {
		v := int(uid.Int64)
		u.UnixUID = &v
	}
	return &u, nil
}

func nullStr(s string) any {
	if s == "" {
		return nil
	}
	return s
}

func nullInt(p *int) any {
	if p == nil {
		return nil
	}
	return *p
}

// CreateUser inserts a user.
func (s *Store) CreateUser(ctx context.Context, u *User) error {
	if u.Status == "" {
		u.Status = UserActive
	}
	u.CreatedAt = now()
	_, err := s.db.ExecContext(ctx, `INSERT INTO users (`+userCols+`) VALUES (?,?,?,?,?,?,?,?,?,?,?)`,
		u.ID, nullStr(u.TailscaleLogin), nullInt(u.UnixUID), u.DisplayName, u.GitName, u.GitEmail, u.Role, u.Status, u.MaxRunningSandboxes, u.CreatedAt, nullStr(u.SignInEmail))
	return mapErr(err)
}

// UpdateUser updates mutable fields.
func (s *Store) UpdateUser(ctx context.Context, u *User) error {
	res, err := s.db.ExecContext(ctx, `UPDATE users SET tailscale_login=?, unix_uid=?, display_name=?, git_name=?, git_email=?, role=?, status=?, max_running_sandboxes=?, signin_email=? WHERE id=?`,
		nullStr(u.TailscaleLogin), nullInt(u.UnixUID), u.DisplayName, u.GitName, u.GitEmail, u.Role, u.Status, u.MaxRunningSandboxes, nullStr(u.SignInEmail), u.ID)
	if err != nil {
		return mapErr(err)
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrNotFound
	}
	return nil
}

// GetUser loads a user by ID.
func (s *Store) GetUser(ctx context.Context, id string) (*User, error) {
	return scanUser(s.db.QueryRowContext(ctx, `SELECT `+userCols+` FROM users WHERE id=?`, id))
}

// UserByUnixUID resolves a local Unix peer to an active user.
func (s *Store) UserByUnixUID(ctx context.Context, uid int) (*User, error) {
	return scanUser(s.db.QueryRowContext(ctx, `SELECT `+userCols+` FROM users WHERE unix_uid=? AND status='active'`, uid))
}

// UserByTailscaleLogin resolves a tsnet WhoIs login to an active user.
func (s *Store) UserByTailscaleLogin(ctx context.Context, login string) (*User, error) {
	return scanUser(s.db.QueryRowContext(ctx, `SELECT `+userCols+` FROM users WHERE tailscale_login=? AND status='active'`, login))
}

// UserBySignInEmail resolves a verified sign-in email to an active user.
func (s *Store) UserBySignInEmail(ctx context.Context, email string) (*User, error) {
	return scanUser(s.db.QueryRowContext(ctx, `SELECT `+userCols+` FROM users WHERE signin_email=? AND status='active'`, email))
}

// ListUsers lists all users.
func (s *Store) ListUsers(ctx context.Context) ([]*User, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT `+userCols+` FROM users ORDER BY id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []*User
	for rows.Next() {
		u, err := scanUser(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, u)
	}
	return out, rows.Err()
}

// CountUsers counts users.
func (s *Store) CountUsers(ctx context.Context) (int, error) {
	var n int
	err := s.db.QueryRowContext(ctx, `SELECT count(*) FROM users`).Scan(&n)
	return n, err
}

// CountActiveAdmins counts active admins.
func (s *Store) CountActiveAdmins(ctx context.Context) (int, error) {
	var n int
	err := s.db.QueryRowContext(ctx, `SELECT count(*) FROM users WHERE role='admin' AND status='active'`).Scan(&n)
	return n, err
}

// ---------------------------------------------------------------------------
// Runners

// Runner is a compute node record.
type Runner struct {
	ID         string `json:"id"`
	Name       string `json:"name"`
	Mode       string `json:"mode"`
	Driver     string `json:"driver"`
	OS         string `json:"os"`
	Arch       string `json:"arch"`
	LabelsJSON string `json:"labels_json"`
	Status     string `json:"status"`
	Capacity   string `json:"capacity_json"`
	LastSeenAt string `json:"last_seen_at"`
	// Addr is where cotd reaches a remote runner; Secret proves cotd to it,
	// sealed.
	Addr   string `json:"addr,omitempty"`
	Secret []byte `json:"-"`
	// Users may start sessions on it; empty is everyone.
	Users []string `json:"users"`
	Error string   `json:"error,omitempty"` // why it is offline
}

// Runner modes and statuses.
const (
	RunnerEmbedded = "embedded"
	RunnerRemote   = "remote"
	RunnerOnline   = "online"
	RunnerOffline  = "offline"
)

// Allows reports whether user may use the runner.
func (r *Runner) Allows(user string) bool {
	return len(r.Users) == 0 || slices.Contains(r.Users, user)
}

// UpsertRunner records a runner heartbeat.
func (s *Store) UpsertRunner(ctx context.Context, r *Runner) error {
	r.LastSeenAt = now()
	_, err := s.db.ExecContext(ctx, `INSERT INTO runners (id, name, mode, driver, os, arch, labels_json, status, capacity_json, last_seen_at, created_at)
		VALUES (?,?,?,?,?,?,?,?,?,?,?)
		ON CONFLICT(id) DO UPDATE SET name=excluded.name, mode=excluded.mode, driver=excluded.driver, os=excluded.os, arch=excluded.arch,
		labels_json=excluded.labels_json, status=excluded.status, capacity_json=excluded.capacity_json, last_seen_at=excluded.last_seen_at`,
		r.ID, r.Name, r.Mode, r.Driver, r.OS, r.Arch, r.LabelsJSON, r.Status, r.Capacity, r.LastSeenAt, r.LastSeenAt)
	return mapErr(err)
}

const runnerCols = `id, name, mode, driver, os, arch, labels_json, status, capacity_json, last_seen_at, addr, secret, users_json, error`

func scanRunners(rows *sql.Rows) ([]*Runner, error) {
	defer rows.Close()
	var out []*Runner
	for rows.Next() {
		var r Runner
		var users string
		if err := rows.Scan(&r.ID, &r.Name, &r.Mode, &r.Driver, &r.OS, &r.Arch, &r.LabelsJSON, &r.Status, &r.Capacity, &r.LastSeenAt, &r.Addr, &r.Secret, &users, &r.Error); err != nil {
			return nil, err
		}
		r.Users = []string{}
		_ = json.Unmarshal([]byte(users), &r.Users)
		out = append(out, &r)
	}
	return out, rows.Err()
}

// ListRunners lists runners.
func (s *Store) ListRunners(ctx context.Context) ([]*Runner, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT `+runnerCols+` FROM runners ORDER BY mode, name`)
	if err != nil {
		return nil, err
	}
	return scanRunners(rows)
}

// GetRunner returns a runner by ID or name.
func (s *Store) GetRunner(ctx context.Context, idOrName string) (*Runner, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT `+runnerCols+` FROM runners WHERE id=? OR name=?`, idOrName, idOrName)
	if err != nil {
		return nil, err
	}
	out, err := scanRunners(rows)
	if err != nil {
		return nil, err
	}
	if len(out) == 0 {
		return nil, ErrNotFound
	}
	return out[0], nil
}

// AddRemoteRunner records a runner that joined.
func (s *Store) AddRemoteRunner(ctx context.Context, r *Runner) error {
	r.LastSeenAt = now()
	users, _ := json.Marshal(r.Users)
	_, err := s.db.ExecContext(ctx, `INSERT INTO runners (id, name, mode, driver, os, arch, labels_json, status, capacity_json, last_seen_at, created_at, addr, secret, users_json)
		VALUES (?,?,'remote',?,?,?,?,?,?,?,?,?,?,?)`,
		r.ID, r.Name, r.Driver, r.OS, r.Arch, r.LabelsJSON, r.Status, r.Capacity, r.LastSeenAt, r.LastSeenAt, r.Addr, r.Secret, string(users))
	return mapErr(err)
}

// SetRunnerHealth records whether a remote runner answered.
func (s *Store) SetRunnerHealth(ctx context.Context, r *Runner) error {
	q := `UPDATE runners SET status=?, error=? WHERE id=?`
	args := []any{r.Status, r.Error, r.ID}
	if r.Status == RunnerOnline {
		r.LastSeenAt = now()
		q = `UPDATE runners SET status=?, error=?, driver=?, os=?, arch=?, labels_json=?, capacity_json=?, last_seen_at=? WHERE id=?`
		args = []any{r.Status, r.Error, r.Driver, r.OS, r.Arch, r.LabelsJSON, r.Capacity, r.LastSeenAt, r.ID}
	}
	_, err := s.db.ExecContext(ctx, q, args...)
	return err
}

// SetRunnerUsers changes who may use a runner.
func (s *Store) SetRunnerUsers(ctx context.Context, id string, users []string) error {
	b, _ := json.Marshal(users)
	_, err := s.db.ExecContext(ctx, `UPDATE runners SET users_json=? WHERE id=?`, string(b), id)
	return err
}

// DeleteRunner removes a remote runner and forgets what is on it: its
// builds, sandboxes and their sessions.
func (s *Store) DeleteRunner(ctx context.Context, id string) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	for _, q := range []string{`DELETE FROM sandboxes WHERE runner_id=?`,
		`DELETE FROM environment_builds WHERE runner_id=?`, `DELETE FROM runners WHERE id=? AND mode='remote'`} {
		if _, err := tx.ExecContext(ctx, q, id); err != nil {
			return err
		}
	}
	return tx.Commit()
}

// RunnerJoin is a pending invitation for a runner.
type RunnerJoin struct {
	TokenHash string
	Name      string
	Users     []string
	CreatedBy string
	ExpiresAt string
}

// AddRunnerJoin stores an invitation, replacing one for the same name.
func (s *Store) AddRunnerJoin(ctx context.Context, j *RunnerJoin) error {
	users, _ := json.Marshal(j.Users)
	_, err := s.db.ExecContext(ctx, `INSERT INTO runner_joins (token_hash, name, users_json, created_by, expires_at) VALUES (?,?,?,?,?)
		ON CONFLICT(name) DO UPDATE SET token_hash=excluded.token_hash, users_json=excluded.users_json, created_by=excluded.created_by, expires_at=excluded.expires_at`,
		j.TokenHash, j.Name, string(users), j.CreatedBy, j.ExpiresAt)
	return mapErr(err)
}

// ListRunnerJoins returns the invitations that have not expired, by name.
func (s *Store) ListRunnerJoins(ctx context.Context) ([]RunnerJoin, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT name, users_json, created_by, expires_at FROM runner_joins WHERE expires_at >= ? ORDER BY name`, now())
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []RunnerJoin{}
	for rows.Next() {
		var j RunnerJoin
		var users string
		if err := rows.Scan(&j.Name, &users, &j.CreatedBy, &j.ExpiresAt); err != nil {
			return nil, err
		}
		_ = json.Unmarshal([]byte(users), &j.Users)
		out = append(out, j)
	}
	return out, rows.Err()
}

// DeleteRunnerJoin cancels the invitation for a name.
func (s *Store) DeleteRunnerJoin(ctx context.Context, name string) error {
	res, err := s.db.ExecContext(ctx, `DELETE FROM runner_joins WHERE name=?`, name)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrNotFound
	}
	return nil
}

// TakeRunnerJoin returns and deletes the invitation for a token hash, if it
// has not expired.
func (s *Store) TakeRunnerJoin(ctx context.Context, tokenHash string) (*RunnerJoin, error) {
	var j RunnerJoin
	var users string
	err := s.db.QueryRowContext(ctx, `DELETE FROM runner_joins WHERE token_hash=? RETURNING token_hash, name, users_json, created_by, expires_at`, tokenHash).
		Scan(&j.TokenHash, &j.Name, &users, &j.CreatedBy, &j.ExpiresAt)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	if j.ExpiresAt < now() {
		return nil, ErrNotFound
	}
	_ = json.Unmarshal([]byte(users), &j.Users)
	return &j, nil
}

// ---------------------------------------------------------------------------
// Environments

// Environment is a recipe that the team shares and sessions start from: each
// runner builds its setup script once and caches the result.
type Environment struct {
	ID   string `json:"id"`
	Name string `json:"name"`
	// SetupScript runs as root in a new build ("" = none); its output is cached.
	SetupScript  string `json:"setup_script"`
	SetupTimeout int    `json:"setup_timeout"` // seconds
	// StartupScript runs in every session before its agent ("" = none).
	StartupScript  string `json:"startup_script"`
	StartupTimeout int    `json:"startup_timeout"` // seconds
	// EgressMode is "open" or "allowlist"; EgressAllow is the allowlist.
	EgressMode  string   `json:"egress_mode"`
	EgressAllow []string `json:"egress_allow"`
	CreatedBy   string   `json:"created_by"`
	CreatedAt   string   `json:"created_at"`
	UpdatedBy   string   `json:"updated_by,omitempty"`
	UpdatedAt   string   `json:"updated_at,omitempty"`
	Maintainers []string `json:"maintainers"`
}

// Egress modes.
const (
	EgressOpen      = "open"
	EgressAllowlist = "allowlist"
)

const envCols = `t.id, t.name, t.setup_script, t.setup_timeout, t.startup_script, t.startup_timeout, t.egress_mode, t.egress_allow, t.created_by, t.created_at, t.updated_by, t.updated_at`

func (s *Store) scanEnvironments(ctx context.Context, rows *sql.Rows) ([]*Environment, error) {
	defer rows.Close()
	var out []*Environment
	for rows.Next() {
		var t Environment
		var allow string
		if err := rows.Scan(&t.ID, &t.Name, &t.SetupScript, &t.SetupTimeout, &t.StartupScript, &t.StartupTimeout, &t.EgressMode, &allow, &t.CreatedBy, &t.CreatedAt, &t.UpdatedBy, &t.UpdatedAt); err != nil {
			return nil, err
		}
		t.EgressAllow = []string{}
		if allow != "" {
			t.EgressAllow = strings.Split(allow, "\n")
		}
		out = append(out, &t)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	rows.Close()
	for _, t := range out {
		m, err := s.Maintainers(ctx, t.ID)
		if err != nil {
			return nil, err
		}
		t.Maintainers = m
	}
	return out, nil
}

// CreateEnvironment inserts an environment and its maintainers.
func (s *Store) CreateEnvironment(ctx context.Context, t *Environment) error {
	t.CreatedAt = now()
	if t.EgressMode == "" {
		t.EgressMode = EgressOpen
	}
	if t.SetupTimeout == 0 {
		t.SetupTimeout = 1800
	}
	if t.StartupTimeout == 0 {
		t.StartupTimeout = 300
	}
	return s.Tx(ctx, func(tx *sql.Tx) error {
		if _, err := tx.ExecContext(ctx, `INSERT INTO environments (id, name, setup_script, setup_timeout, startup_script, startup_timeout, egress_mode, egress_allow, created_by, created_at)
			VALUES (?,?,?,?,?,?,?,?,?,?)`, t.ID, t.Name, t.SetupScript, t.SetupTimeout, t.StartupScript, t.StartupTimeout, t.EgressMode, strings.Join(t.EgressAllow, "\n"), t.CreatedBy, t.CreatedAt); err != nil {
			return mapErr(err)
		}
		for _, m := range t.Maintainers {
			if _, err := tx.ExecContext(ctx, `INSERT INTO environment_maintainers (environment_id, user_id) VALUES (?,?)`, t.ID, m); err != nil {
				return mapErr(err)
			}
		}
		return nil
	})
}

func (s *Store) oneEnvironment(ctx context.Context, where string, arg any) (*Environment, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT `+envCols+` FROM environments t WHERE `+where, arg)
	if err != nil {
		return nil, err
	}
	ts, err := s.scanEnvironments(ctx, rows)
	if err != nil {
		return nil, err
	}
	if len(ts) == 0 {
		return nil, ErrNotFound
	}
	return ts[0], nil
}

// GetEnvironmentByName loads an environment.
func (s *Store) GetEnvironmentByName(ctx context.Context, name string) (*Environment, error) {
	return s.oneEnvironment(ctx, `t.name=?`, name)
}

// GetEnvironment loads an environment by ID.
func (s *Store) GetEnvironment(ctx context.Context, id string) (*Environment, error) {
	return s.oneEnvironment(ctx, `t.id=?`, id)
}

// ListEnvironments lists environments.
func (s *Store) ListEnvironments(ctx context.Context) ([]*Environment, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT `+envCols+` FROM environments t ORDER BY t.name`)
	if err != nil {
		return nil, err
	}
	return s.scanEnvironments(ctx, rows)
}

// EnvironmentUpdate changes the fields that are set.
type EnvironmentUpdate struct {
	SetupScript    *string
	SetupTimeout   *int
	StartupScript  *string
	StartupTimeout *int
	EgressMode     *string
	EgressAllow    []string // with EgressMode
}

// UpdateEnvironment changes an environment and records who did.
func (s *Store) UpdateEnvironment(ctx context.Context, id, by string, u EnvironmentUpdate) error {
	sets, args := []string{"updated_by=?", "updated_at=?"}, []any{by, now()}
	add := func(col string, v any) { sets, args = append(sets, col+"=?"), append(args, v) }
	if u.SetupScript != nil {
		add("setup_script", *u.SetupScript)
	}
	if u.SetupTimeout != nil {
		add("setup_timeout", *u.SetupTimeout)
	}
	if u.StartupScript != nil {
		add("startup_script", *u.StartupScript)
	}
	if u.StartupTimeout != nil {
		add("startup_timeout", *u.StartupTimeout)
	}
	if u.EgressMode != nil {
		add("egress_mode", *u.EgressMode)
		add("egress_allow", strings.Join(u.EgressAllow, "\n"))
	}
	args = append(args, id)
	_, err := s.db.ExecContext(ctx, `UPDATE environments SET `+strings.Join(sets, ", ")+` WHERE id=?`, args...)
	return mapErr(err)
}

// DeleteEnvironment deletes an environment (cascading maintainers and builds).
func (s *Store) DeleteEnvironment(ctx context.Context, id string) error {
	_, err := s.db.ExecContext(ctx, `DELETE FROM environments WHERE id=?`, id)
	return err
}

// Maintainers lists an environment's maintainers.
func (s *Store) Maintainers(ctx context.Context, environmentID string) ([]string, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT user_id FROM environment_maintainers WHERE environment_id=? ORDER BY user_id`, environmentID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []string{}
	for rows.Next() {
		var u string
		if err := rows.Scan(&u); err != nil {
			return nil, err
		}
		out = append(out, u)
	}
	return out, rows.Err()
}

// AddMaintainer adds a maintainer (idempotent).
func (s *Store) AddMaintainer(ctx context.Context, environmentID, userID string) error {
	_, err := s.db.ExecContext(ctx, `INSERT OR IGNORE INTO environment_maintainers (environment_id, user_id) VALUES (?,?)`, environmentID, userID)
	return mapErr(err)
}

// RemoveMaintainer removes a maintainer.
func (s *Store) RemoveMaintainer(ctx context.Context, environmentID, userID string) error {
	_, err := s.db.ExecContext(ctx, `DELETE FROM environment_maintainers WHERE environment_id=? AND user_id=?`, environmentID, userID)
	return err
}

// SoleMaintainedEnvironments lists environments whose only maintainer is userID.
func (s *Store) SoleMaintainedEnvironments(ctx context.Context, userID string) ([]string, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT t.name FROM environments t
		JOIN environment_maintainers m ON m.environment_id = t.id
		GROUP BY t.id HAVING count(*) = 1 AND max(m.user_id) = ? ORDER BY t.name`, userID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var n string
		if err := rows.Scan(&n); err != nil {
			return nil, err
		}
		out = append(out, n)
	}
	return out, rows.Err()
}

// ---------------------------------------------------------------------------
// Builds

// Build statuses. A failed build is deleted, not kept.
const (
	BuildBuilding = "building"
	BuildReady    = "ready"
)

// Build is an environment built on one runner: an instance whose snapshot
// sessions are cloned from.
type Build struct {
	ID            string `json:"id"`
	EnvironmentID string `json:"environment_id"`
	RunnerID      string `json:"runner_id"`
	Key           string `json:"key"`
	Status        string `json:"status"`
	DriverRef     string `json:"driver_ref"`
	// Snapshot is the label of the instance's snapshot to clone ("" while
	// building).
	Snapshot string `json:"snapshot"`
	// Agents maps each agent installed in the snapshot to when (RFC 3339).
	Agents     map[string]string `json:"agents"`
	CreatedAt  string            `json:"created_at"`
	LastUsedAt string            `json:"last_used_at"`
}

const buildCols = `id, environment_id, runner_id, key, status, driver_ref, snapshot, agents_json, created_at, last_used_at`

func scanBuilds(rows *sql.Rows) ([]*Build, error) {
	defer rows.Close()
	var out []*Build
	for rows.Next() {
		var b Build
		var agents string
		if err := rows.Scan(&b.ID, &b.EnvironmentID, &b.RunnerID, &b.Key, &b.Status, &b.DriverRef, &b.Snapshot, &agents, &b.CreatedAt, &b.LastUsedAt); err != nil {
			return nil, err
		}
		b.Agents = map[string]string{}
		_ = json.Unmarshal([]byte(agents), &b.Agents)
		out = append(out, &b)
	}
	return out, rows.Err()
}

// CreateBuild inserts a build.
func (s *Store) CreateBuild(ctx context.Context, b *Build) error {
	b.CreatedAt = now()
	b.LastUsedAt = b.CreatedAt
	if b.Agents == nil {
		b.Agents = map[string]string{}
	}
	agents, _ := json.Marshal(b.Agents)
	_, err := s.db.ExecContext(ctx, `INSERT INTO environment_builds (`+buildCols+`) VALUES (?,?,?,?,?,?,?,?,?,?)`,
		b.ID, b.EnvironmentID, b.RunnerID, b.Key, b.Status, b.DriverRef, b.Snapshot, string(agents), b.CreatedAt, b.LastUsedAt)
	return mapErr(err)
}

// SaveBuild stores a build's status, snapshot and agents.
func (s *Store) SaveBuild(ctx context.Context, b *Build) error {
	agents, _ := json.Marshal(b.Agents)
	_, err := s.db.ExecContext(ctx, `UPDATE environment_builds SET status=?, snapshot=?, agents_json=? WHERE id=?`, b.Status, b.Snapshot, string(agents), b.ID)
	return err
}

// TouchBuild records that a session used a build.
func (s *Store) TouchBuild(ctx context.Context, id string) error {
	_, err := s.db.ExecContext(ctx, `UPDATE environment_builds SET last_used_at=? WHERE id=?`, now(), id)
	return err
}

// ListBuilds lists builds, optionally of one environment and runner.
func (s *Store) ListBuilds(ctx context.Context, environmentID, runnerID string) ([]*Build, error) {
	q, args := `SELECT `+buildCols+` FROM environment_builds WHERE 1=1`, []any{}
	if environmentID != "" {
		q, args = q+` AND environment_id=?`, append(args, environmentID)
	}
	if runnerID != "" {
		q, args = q+` AND runner_id=?`, append(args, runnerID)
	}
	rows, err := s.db.QueryContext(ctx, q+` ORDER BY created_at DESC, rowid DESC`, args...)
	if err != nil {
		return nil, err
	}
	return scanBuilds(rows)
}

// DeleteBuild deletes a build row.
func (s *Store) DeleteBuild(ctx context.Context, id string) error {
	_, err := s.db.ExecContext(ctx, `DELETE FROM environment_builds WHERE id=?`, id)
	return err
}

// ---------------------------------------------------------------------------
// Sandboxes

// Sandbox statuses (FR-2.2).
const (
	SandboxProvisioning = "provisioning"
	SandboxRunning      = "running"
	SandboxStopped      = "stopped"
	SandboxUnreachable  = "unreachable"
	SandboxError        = "error"
)

// Sandbox is a user-owned clone of an environment's build.
type Sandbox struct {
	ID            string `json:"id"`
	EnvironmentID string `json:"environment_id"` // "" if it was deleted
	Environment   string `json:"environment"`    // its name, for display
	BuildID       string `json:"build_id"`
	RunnerID      string `json:"runner_id"`
	OwnerUserID   string `json:"owner_user_id"`
	Name          string `json:"name"`
	DriverRef     string `json:"driver_ref"`
	Status        string `json:"status"`
	Error         string `json:"error,omitempty"`
	LimitsJSON    string `json:"limits_json"`
	CreatedAt     string `json:"created_at"`
	// Managed sandboxes belong to one session and live and die with it.
	Managed bool `json:"managed"`
	// WorkJSON is the git work found at the last stop ("" = not known).
	WorkJSON string `json:"-"`
	// Egress is the egress.Policy it last started with, as JSON ("" = open).
	Egress string `json:"-"`
}

const sbxCols = `x.id, coalesce(x.environment_id, ''), coalesce(t.name, ''), coalesce(x.build_id, ''), x.runner_id, x.owner_user_id, x.name, x.driver_ref, x.status, x.error, x.limits_json, x.created_at, x.managed, x.work_json, x.egress`
const sbxFrom = ` FROM sandboxes x LEFT JOIN environments t ON t.id = x.environment_id`

func scanSandboxes(rows *sql.Rows) ([]*Sandbox, error) {
	defer rows.Close()
	var out []*Sandbox
	for rows.Next() {
		var x Sandbox
		if err := rows.Scan(&x.ID, &x.EnvironmentID, &x.Environment, &x.BuildID, &x.RunnerID, &x.OwnerUserID, &x.Name, &x.DriverRef, &x.Status, &x.Error, &x.LimitsJSON, &x.CreatedAt, &x.Managed, &x.WorkJSON, &x.Egress); err != nil {
			return nil, err
		}
		out = append(out, &x)
	}
	return out, rows.Err()
}

// CreateSandbox inserts a sandbox, enforcing the owner's running cap
// atomically: it fails with ErrQuota if the owner already has max sandboxes
// that are provisioning or running.
func (s *Store) CreateSandbox(ctx context.Context, x *Sandbox, maxRunning int) error {
	x.CreatedAt = now()
	return s.Tx(ctx, func(tx *sql.Tx) error {
		var n int
		if err := tx.QueryRowContext(ctx, `SELECT count(*) FROM sandboxes WHERE owner_user_id=? AND status IN ('provisioning','running')`, x.OwnerUserID).Scan(&n); err != nil {
			return err
		}
		if maxRunning > 0 && n >= maxRunning {
			return fmt.Errorf("%w: %d of %d running sandboxes in use", ErrQuota, n, maxRunning)
		}
		_, err := tx.ExecContext(ctx, `INSERT INTO sandboxes (id, build_id, runner_id, owner_user_id, name, driver_ref, status, error, limits_json, created_at, managed, environment_id)
			VALUES (?,nullif(?, ''),?,?,?,?,?,?,?,?,?,nullif(?, ''))`, x.ID, x.BuildID, x.RunnerID, x.OwnerUserID, x.Name, x.DriverRef, x.Status, x.Error, x.LimitsJSON, x.CreatedAt, x.Managed, x.EnvironmentID)
		return mapErr(err)
	})
}

// SetSandboxBuild records the build and runner a sandbox is cloned from.
func (s *Store) SetSandboxBuild(ctx context.Context, id, buildID, runnerID string) error {
	_, err := s.db.ExecContext(ctx, `UPDATE sandboxes SET build_id=?, runner_id=? WHERE id=?`, buildID, runnerID, id)
	return err
}

// ErrQuota is returned when a user is at their running-sandbox cap.
var ErrQuota = errors.New("running sandbox quota exceeded")

// CountRunning counts a user's provisioning or running sandboxes.
func (s *Store) CountRunning(ctx context.Context, owner string) (int, error) {
	var n int
	err := s.db.QueryRowContext(ctx, `SELECT count(*) FROM sandboxes WHERE owner_user_id=? AND status IN ('provisioning','running')`, owner).Scan(&n)
	return n, err
}

// GetSandbox loads an owner's sandbox by name.
func (s *Store) GetSandbox(ctx context.Context, owner, name string) (*Sandbox, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT `+sbxCols+sbxFrom+` WHERE x.owner_user_id=? AND x.name=?`, owner, name)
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

// ListSandboxes lists sandboxes, optionally of one owner.
func (s *Store) ListSandboxes(ctx context.Context, owner string) ([]*Sandbox, error) {
	q := `SELECT ` + sbxCols + sbxFrom
	var args []any
	if owner != "" {
		q += ` WHERE x.owner_user_id=?`
		args = append(args, owner)
	}
	rows, err := s.db.QueryContext(ctx, q+` ORDER BY x.owner_user_id, x.name`, args...)
	if err != nil {
		return nil, err
	}
	return scanSandboxes(rows)
}

// SetSandboxStatus updates a sandbox's status and error text.
func (s *Store) SetSandboxStatus(ctx context.Context, id, status, errText string) error {
	_, err := s.db.ExecContext(ctx, `UPDATE sandboxes SET status=?, error=? WHERE id=?`, status, errText, id)
	return err
}

// SetSandboxWork stores the git work found in a sandbox ("" = not known).
func (s *Store) SetSandboxWork(ctx context.Context, id, workJSON string) error {
	_, err := s.db.ExecContext(ctx, `UPDATE sandboxes SET work_json=? WHERE id=?`, workJSON, id)
	return err
}

// SetSandboxEgress records the egress policy a sandbox started with.
func (s *Store) SetSandboxEgress(ctx context.Context, id, policyJSON string) error {
	_, err := s.db.ExecContext(ctx, `UPDATE sandboxes SET egress=? WHERE id=?`, policyJSON, id)
	return err
}

// RunnerOfRef returns the ID of the runner that holds the sandbox or build
// with driver reference ref.
func (s *Store) RunnerOfRef(ctx context.Context, ref string) (string, error) {
	var id string
	err := s.db.QueryRowContext(ctx, `SELECT runner_id FROM sandboxes WHERE driver_ref=?
		UNION ALL SELECT runner_id FROM environment_builds WHERE driver_ref=? LIMIT 1`, ref, ref).Scan(&id)
	if errors.Is(err, sql.ErrNoRows) {
		return "", ErrNotFound
	}
	return id, err
}

// SandboxByRef finds a sandbox by its driver reference.
func (s *Store) SandboxByRef(ctx context.Context, ref string) (*Sandbox, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT `+sbxCols+sbxFrom+` WHERE x.driver_ref=?`, ref)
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

// DeleteSandbox deletes a sandbox row.
func (s *Store) DeleteSandbox(ctx context.Context, id string) error {
	_, err := s.db.ExecContext(ctx, `DELETE FROM sandboxes WHERE id=?`, id)
	return err
}

// ---------------------------------------------------------------------------
// Auth connections

// AuthConnection records that a user connected a harness.
type AuthConnection struct {
	UserID         string `json:"user_id"`
	HarnessID      string `json:"harness_id"`
	Strategy       string `json:"strategy"`
	Status         string `json:"status"`
	AccountLabel   string `json:"account_label,omitempty"`
	LastVerifiedAt string `json:"last_verified_at,omitempty"`
	UpdatedAt      string `json:"updated_at"`
}

// UpsertAuthConnection records a connection.
func (s *Store) UpsertAuthConnection(ctx context.Context, a *AuthConnection) error {
	a.UpdatedAt = now()
	_, err := s.db.ExecContext(ctx, `INSERT INTO auth_connections (user_id, harness_id, strategy, status, account_label, last_verified_at, updated_at)
		VALUES (?,?,?,?,?,?,?)
		ON CONFLICT(user_id, harness_id) DO UPDATE SET strategy=excluded.strategy, status=excluded.status, account_label=excluded.account_label,
		last_verified_at=excluded.last_verified_at, updated_at=excluded.updated_at`,
		a.UserID, a.HarnessID, a.Strategy, a.Status, a.AccountLabel, a.LastVerifiedAt, a.UpdatedAt)
	return mapErr(err)
}

// SetAuthStatus records whether a credential worked. It keeps updated_at,
// which is when the user last changed the credential.
func (s *Store) SetAuthStatus(ctx context.Context, userID, harnessID, status string) error {
	_, err := s.db.ExecContext(ctx, `UPDATE auth_connections SET status=?, last_verified_at=? WHERE user_id=? AND harness_id=?`, status, now(), userID, harnessID)
	return err
}

// ListAuthConnections lists a user's connections.
func (s *Store) ListAuthConnections(ctx context.Context, userID string) ([]*AuthConnection, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT user_id, harness_id, strategy, status, account_label, last_verified_at, updated_at FROM auth_connections WHERE user_id=? ORDER BY harness_id`, userID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []*AuthConnection
	for rows.Next() {
		var a AuthConnection
		if err := rows.Scan(&a.UserID, &a.HarnessID, &a.Strategy, &a.Status, &a.AccountLabel, &a.LastVerifiedAt, &a.UpdatedAt); err != nil {
			return nil, err
		}
		out = append(out, &a)
	}
	return out, rows.Err()
}

// DeleteAuthConnection removes one connection and its agent's limits.
func (s *Store) DeleteAuthConnection(ctx context.Context, userID, harnessID string) error {
	if _, err := s.db.ExecContext(ctx, `DELETE FROM agent_quotas WHERE user_id=? AND harness_id=?`, userID, harnessID); err != nil {
		return err
	}
	_, err := s.db.ExecContext(ctx, `DELETE FROM auth_connections WHERE user_id=? AND harness_id=?`, userID, harnessID)
	return err
}

// DeleteAuthConnections removes all of a user's connections and limits.
func (s *Store) DeleteAuthConnections(ctx context.Context, userID string) error {
	if _, err := s.db.ExecContext(ctx, `DELETE FROM agent_quotas WHERE user_id=?`, userID); err != nil {
		return err
	}
	_, err := s.db.ExecContext(ctx, `DELETE FROM auth_connections WHERE user_id=?`, userID)
	return err
}

// AgentQuota is the latest plan limits an agent reported for a user.
type AgentQuota struct {
	Pools     json.RawMessage `json:"pools"`
	UpdatedAt string          `json:"updated_at"`
}

// FallbackAgent is an agent that continues a user's sessions when a limit
// runs out, with the option values it starts with, such as its model.
type FallbackAgent struct {
	ID     string            `json:"id"`
	Config map[string]string `json:"config,omitempty"`
}

// Fallback is what a user's sessions do when a limit runs out: continue with
// Agents, in order, when On, or else wait. The list stays while they wait.
type Fallback struct {
	On     bool            `json:"on"`
	Agents []FallbackAgent `json:"agents"`
}

// GetFallback returns a user's fallback setting.
func (s *Store) GetFallback(ctx context.Context, userID string) (Fallback, error) {
	var raw string
	var f Fallback
	if err := s.db.QueryRowContext(ctx, `SELECT fallback_agents, fallback_on FROM users WHERE id=?`, userID).Scan(&raw, &f.On); err != nil {
		return f, mapErr(err)
	}
	f.Agents = parseFallback(raw)
	return f, nil
}

func parseFallback(raw string) []FallbackAgent {
	var list []FallbackAgent
	if raw != "" && json.Unmarshal([]byte(raw), &list) != nil {
		// Saved before agents had options: a list of ids.
		var ids []string
		_ = json.Unmarshal([]byte(raw), &ids)
		list = nil
		for _, id := range ids {
			list = append(list, FallbackAgent{ID: id})
		}
	}
	return list
}

// SetFallback replaces a user's fallback setting.
func (s *Store) SetFallback(ctx context.Context, userID string, f Fallback) error {
	raw := ""
	if len(f.Agents) > 0 {
		b, _ := json.Marshal(f.Agents)
		raw = string(b)
	}
	_, err := s.db.ExecContext(ctx, `UPDATE users SET fallback_agents=?, fallback_on=? WHERE id=?`, raw, f.On, userID)
	return err
}

// SetAgentQuota replaces an agent's limits for a user.
func (s *Store) SetAgentQuota(ctx context.Context, userID, harnessID string, pools json.RawMessage) error {
	_, err := s.db.ExecContext(ctx, `INSERT INTO agent_quotas (user_id, harness_id, pools_json, updated_at) VALUES (?,?,?,?)
		ON CONFLICT (user_id, harness_id) DO UPDATE SET pools_json=excluded.pools_json, updated_at=excluded.updated_at`, userID, harnessID, string(pools), now())
	return err
}

// ListAgentQuotas returns a user's limits by harness.
func (s *Store) ListAgentQuotas(ctx context.Context, userID string) (map[string]*AgentQuota, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT harness_id, pools_json, updated_at FROM agent_quotas WHERE user_id=?`, userID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string]*AgentQuota{}
	for rows.Next() {
		var h, pools string
		q := &AgentQuota{}
		if err := rows.Scan(&h, &pools, &q.UpdatedAt); err != nil {
			return nil, err
		}
		q.Pools = json.RawMessage(pools)
		out[h] = q
	}
	return out, rows.Err()
}

// ---------------------------------------------------------------------------
// Audit

// AuditEvent is one append-only audit record.
type AuditEvent struct {
	ID           int64  `json:"id"`
	TS           string `json:"ts"`
	ActorUserID  string `json:"actor_user_id"`
	Action       string `json:"action"`
	ResourceType string `json:"resource_type"`
	ResourceID   string `json:"resource_id"`
	DetailsJSON  string `json:"details_json,omitempty"`
}

// AppendAudit appends an audit event.
func (s *Store) AppendAudit(ctx context.Context, e *AuditEvent) error {
	e.TS = now()
	res, err := s.db.ExecContext(ctx, `INSERT INTO audit_events (ts, actor_user_id, action, resource_type, resource_id, details_json) VALUES (?,?,?,?,?,?)`,
		e.TS, e.ActorUserID, e.Action, e.ResourceType, e.ResourceID, e.DetailsJSON)
	if err != nil {
		return err
	}
	e.ID, _ = res.LastInsertId()
	return nil
}

// ListAudit returns the most recent audit events, newest first.
func (s *Store) ListAudit(ctx context.Context, limit int) ([]*AuditEvent, error) {
	if limit <= 0 || limit > 1000 {
		limit = 100
	}
	rows, err := s.db.QueryContext(ctx, `SELECT id, ts, actor_user_id, action, resource_type, resource_id, details_json FROM audit_events ORDER BY id DESC LIMIT ?`, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []*AuditEvent
	for rows.Next() {
		var e AuditEvent
		if err := rows.Scan(&e.ID, &e.TS, &e.ActorUserID, &e.Action, &e.ResourceType, &e.ResourceID, &e.DetailsJSON); err != nil {
			return nil, err
		}
		out = append(out, &e)
	}
	return out, rows.Err()
}
