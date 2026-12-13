package store

import (
	"context"
	"database/sql"
	"errors"
	"io/fs"
	"path/filepath"
	"testing"
)

func open(t *testing.T) *Store {
	t.Helper()
	s, err := Open(filepath.Join(t.TempDir(), "t.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.Close() })
	return s
}

func seed(t *testing.T, s *Store) {
	t.Helper()
	ctx := context.Background()
	uid := 1001
	for _, u := range []*User{
		{ID: "alice", Role: RoleAdmin, UnixUID: &uid, MaxRunningSandboxes: 1},
		{ID: "bob", Role: RoleMember, MaxRunningSandboxes: 2},
	} {
		if err := s.CreateUser(ctx, u); err != nil {
			t.Fatal(err)
		}
	}
	if err := s.UpsertRunner(ctx, &Runner{ID: "local", Name: "local", Mode: "embedded", Driver: "incus", OS: "linux", Arch: "amd64", LabelsJSON: "[]", Status: "online", Capacity: "{}"}); err != nil {
		t.Fatal(err)
	}
	if err := s.CreateEnvironment(ctx, &Environment{ID: "t1", Name: "myapp", OriginRunnerID: "local", InstanceType: "container", Image: "debian/12",
		Status: EnvironmentRunning, DriverRef: "env-myapp", CreatedByUserID: "alice", Maintainers: []string{"alice"}}); err != nil {
		t.Fatal(err)
	}
}

func TestMigrateTwice(t *testing.T) {
	p := filepath.Join(t.TempDir(), "t.db")
	for i := 0; i < 2; i++ {
		s, err := Open(p)
		if err != nil {
			t.Fatal(err)
		}
		s.Close()
	}
}

// Databases from before templates were called environments keep their data.
func TestMigrateTemplates(t *testing.T) {
	ctx := context.Background()
	p := filepath.Join(t.TempDir(), "t.db")
	db, err := sql.Open("sqlite", "file:"+p+"?_pragma=foreign_keys(1)")
	if err != nil {
		t.Fatal(err)
	}
	exec := func(q string, args ...any) {
		t.Helper()
		if _, err := db.Exec(q, args...); err != nil {
			t.Fatal(err)
		}
	}
	exec(`CREATE TABLE schema_migrations (version TEXT PRIMARY KEY, applied_at TEXT NOT NULL)`)
	names, _ := fs.Glob(migrations, "migrations/*.sql")
	for _, n := range names {
		if n < "migrations/0009" {
			body, _ := migrations.ReadFile(n)
			exec(string(body))
			exec(`INSERT INTO schema_migrations VALUES (?, '')`, n)
		}
	}
	exec(`INSERT INTO users (id, role, status, created_at) VALUES ('alice', 'admin', 'active', '')`)
	exec(`INSERT INTO runners (id, name, mode, driver, os, arch, labels_json, status, capacity_json, last_seen_at, created_at) VALUES ('local', 'local', 'embedded', 'incus', 'linux', 'amd64', '[]', 'online', '{}', '', '')`)
	exec(`INSERT INTO templates (id, name, origin_runner_id, instance_type, image, status, driver_ref, created_by_user_id, created_at) VALUES ('t1', 'myapp', 'local', 'container', 'debian/12', 'running', 'tpl-myapp', 'alice', '')`)
	exec(`INSERT INTO template_maintainers VALUES ('t1', 'alice')`)
	exec(`INSERT INTO template_locks VALUES ('t1', 'alice', '')`)
	exec(`INSERT INTO snapshots (id, template_id, origin_runner_id, label, driver_snapshot_ref, created_by_user_id, created_at) VALUES ('s1', 't1', 'local', 'v1', 'tpl-myapp/v1', 'alice', '')`)
	exec(`INSERT INTO secrets VALUES ('team', '', 'A', x'00', 'alice', ''), ('template', 't1', 'B', x'00', 'alice', '')`)
	db.Close()

	s, err := Open(p)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	e, err := s.GetEnvironmentByName(ctx, "myapp")
	if err != nil || e.DriverRef != "tpl-myapp" || e.LockHolder != "alice" || len(e.Maintainers) != 1 {
		t.Fatalf("environment: %+v %v", e, err)
	}
	if sn, err := s.GetSnapshot(ctx, "t1", ""); err != nil || sn.EnvironmentName != "myapp" {
		t.Fatalf("snapshot: %+v %v", sn, err)
	}
	if x, err := s.ListSecrets(ctx, "alice"); err != nil || len(x) != 1 || x[0].Name != "A" {
		t.Fatalf("secrets: %+v %v", x, err)
	}
	if err := s.DeleteEnvironment(ctx, "t1"); err != nil {
		t.Fatal(err)
	}
	if sn, _ := s.ListSnapshots(ctx, ""); len(sn) != 0 {
		t.Fatalf("snapshots outlive their environment: %+v", sn)
	}
}

func TestUsers(t *testing.T) {
	s := open(t)
	seed(t, s)
	ctx := context.Background()
	u, err := s.UserByUnixUID(ctx, 1001)
	if err != nil || u.ID != "alice" || !u.IsAdmin() {
		t.Fatalf("UserByUnixUID: %+v %v", u, err)
	}
	if err := s.CreateUser(ctx, &User{ID: "alice", Role: RoleMember}); !errors.Is(err, ErrConflict) {
		t.Fatalf("duplicate user: %v", err)
	}
	u.Status = UserRemoved
	if err := s.UpdateUser(ctx, u); err != nil {
		t.Fatal(err)
	}
	if _, err := s.UserByUnixUID(ctx, 1001); !errors.Is(err, ErrNotFound) {
		t.Fatalf("removed user still resolves: %v", err)
	}
}

func TestEnvironmentLock(t *testing.T) {
	s := open(t)
	seed(t, s)
	ctx := context.Background()
	if err := s.AcquireLock(ctx, "t1", "alice"); err != nil {
		t.Fatal(err)
	}
	if err := s.AcquireLock(ctx, "t1", "alice"); err != nil {
		t.Fatalf("re-acquire own lock: %v", err)
	}
	if err := s.AcquireLock(ctx, "t1", "bob"); !errors.Is(err, ErrLocked) {
		t.Fatalf("bob took alice's lock: %v", err)
	}
	env, err := s.GetEnvironmentByName(ctx, "myapp")
	if err != nil || env.LockHolder != "alice" || len(env.Maintainers) != 1 {
		t.Fatalf("environment: %+v %v", env, err)
	}
	if err := s.ReleaseLock(ctx, "t1"); err != nil {
		t.Fatal(err)
	}
	if err := s.AcquireLock(ctx, "t1", "bob"); err != nil {
		t.Fatal(err)
	}
	sole, err := s.SoleMaintainedEnvironments(ctx, "alice")
	if err != nil || len(sole) != 1 || sole[0] != "myapp" {
		t.Fatalf("sole: %v %v", sole, err)
	}
	_ = s.AddMaintainer(ctx, "t1", "bob")
	if sole, _ := s.SoleMaintainedEnvironments(ctx, "alice"); len(sole) != 0 {
		t.Fatalf("sole after adding bob: %v", sole)
	}
}

func TestSandboxQuotaAndSnapshots(t *testing.T) {
	s := open(t)
	seed(t, s)
	ctx := context.Background()
	for _, l := range []string{"v1", "v2"} {
		if err := s.CreateSnapshot(ctx, &Snapshot{ID: "s-" + l, EnvironmentID: "t1", OriginRunnerID: "local", Label: l, DriverSnapshotRef: "env-myapp/" + l, CreatedByUserID: "alice"}); err != nil {
			t.Fatal(err)
		}
	}
	latest, err := s.GetSnapshot(ctx, "t1", "")
	if err != nil || latest.Label != "v2" {
		t.Fatalf("latest: %+v %v", latest, err)
	}
	mk := func(id, name string) error {
		return s.CreateSandbox(ctx, &Sandbox{ID: id, SnapshotID: "s-v2", RunnerID: "local", OwnerUserID: "alice", Name: name, DriverRef: "sbx-" + id, Status: SandboxProvisioning, LimitsJSON: "{}"}, 1)
	}
	if err := mk("a", "one"); err != nil {
		t.Fatal(err)
	}
	if err := mk("b", "two"); !errors.Is(err, ErrQuota) {
		t.Fatalf("quota not enforced: %v", err)
	}
	_ = s.SetSandboxStatus(ctx, "a", SandboxStopped, "")
	if err := mk("b", "two"); err != nil {
		t.Fatalf("stopped sandboxes should not count: %v", err)
	}
	if err := mk("c", "two"); err == nil {
		t.Fatal("duplicate sandbox name allowed")
	}
	// Deleting the environment keeps sandboxes, detaching their snapshot.
	if err := s.DeleteEnvironment(ctx, "t1"); err != nil {
		t.Fatal(err)
	}
	x, err := s.GetSandbox(ctx, "alice", "one")
	if err != nil || x.SnapshotID != "" {
		t.Fatalf("sandbox after environment delete: %+v %v", x, err)
	}
}

func TestAuditAppendOnly(t *testing.T) {
	s := open(t)
	ctx := context.Background()
	if err := s.AppendAudit(ctx, &AuditEvent{ActorUserID: "alice", Action: "user.add", ResourceType: "user", ResourceID: "bob"}); err != nil {
		t.Fatal(err)
	}
	if _, err := s.db.ExecContext(ctx, `UPDATE audit_events SET action='x'`); err == nil {
		t.Fatal("audit update allowed")
	}
	if _, err := s.db.ExecContext(ctx, `DELETE FROM audit_events`); err == nil {
		t.Fatal("audit delete allowed")
	}
	evs, err := s.ListAudit(ctx, 10)
	if err != nil || len(evs) != 1 {
		t.Fatalf("audit: %v %v", evs, err)
	}
}
