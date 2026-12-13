package store

import (
	"context"
	"strings"
)

// Secret scopes. A later one wins over an earlier one with the same name.
const (
	SecretTeam        = "team"
	SecretEnvironment = "environment"
	SecretPersonal    = "personal"
)

// Secret is an environment variable for sessions. Its value is sealed and
// never leaves cotd except into a sandbox.
type Secret struct {
	Scope       string `json:"scope"`
	ScopeID     string `json:"-"`
	Environment string `json:"environment,omitempty"` // name, for SecretEnvironment
	Name        string `json:"name"`
	Sealed      []byte `json:"-"`
	// Hosts, if any, make it a network secret: sessions hold a placeholder,
	// and the egress proxy sends the value to these hosts only.
	Hosts     []string `json:"hosts,omitempty"`
	UpdatedBy string   `json:"updated_by"`
	UpdatedAt string   `json:"updated_at"`
}

// PutSecret adds or replaces a secret.
func (s *Store) PutSecret(ctx context.Context, x *Secret) error {
	x.UpdatedAt = now()
	_, err := s.db.ExecContext(ctx, `INSERT INTO secrets (scope, scope_id, name, value, updated_by, updated_at, hosts) VALUES (?,?,?,?,?,?,?)
		ON CONFLICT (scope, scope_id, name) DO UPDATE SET value=excluded.value, updated_by=excluded.updated_by, updated_at=excluded.updated_at, hosts=excluded.hosts`,
		x.Scope, x.ScopeID, x.Name, x.Sealed, x.UpdatedBy, x.UpdatedAt, strings.Join(x.Hosts, "\n"))
	return mapErr(err)
}

// DeleteSecret removes a secret.
func (s *Store) DeleteSecret(ctx context.Context, scope, scopeID, name string) error {
	r, err := s.db.ExecContext(ctx, `DELETE FROM secrets WHERE scope=? AND scope_id=? AND name=?`, scope, scopeID, name)
	if err != nil {
		return err
	}
	if n, _ := r.RowsAffected(); n == 0 {
		return ErrNotFound
	}
	return nil
}

// DeletePersonalSecrets removes all of a user's own secrets.
func (s *Store) DeletePersonalSecrets(ctx context.Context, userID string) error {
	_, err := s.db.ExecContext(ctx, `DELETE FROM secrets WHERE scope='personal' AND scope_id=?`, userID)
	return err
}

// CountSecrets counts all secrets.
func (s *Store) CountSecrets(ctx context.Context) (n int, err error) {
	err = s.db.QueryRowContext(ctx, `SELECT count(*) FROM secrets`).Scan(&n)
	return n, err
}

// ListSecrets lists the shared secrets and the user's own, in the order in
// which they apply.
func (s *Store) ListSecrets(ctx context.Context, userID string) ([]*Secret, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT x.scope, x.scope_id, coalesce(t.name, ''), x.name, x.value, x.updated_by, x.updated_at, x.hosts
		FROM secrets x LEFT JOIN environments t ON x.scope = 'environment' AND t.id = x.scope_id
		WHERE x.scope <> 'personal' OR x.scope_id = ?
		ORDER BY CASE x.scope WHEN 'team' THEN 0 WHEN 'environment' THEN 1 ELSE 2 END, t.name, x.name`, userID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []*Secret{}
	for rows.Next() {
		var x Secret
		var hosts string
		if err := rows.Scan(&x.Scope, &x.ScopeID, &x.Environment, &x.Name, &x.Sealed, &x.UpdatedBy, &x.UpdatedAt, &hosts); err != nil {
			return nil, err
		}
		if hosts != "" {
			x.Hosts = strings.Split(hosts, "\n")
		}
		out = append(out, &x)
	}
	return out, rows.Err()
}
