package store

import (
	"context"
	"errors"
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
	if err := s.CreateTemplate(ctx, &Template{ID: "t1", Name: "myapp", OriginRunnerID: "local", InstanceType: "container", Image: "debian/12",
		Status: TemplateRunning, DriverRef: "tpl-myapp", CreatedByUserID: "alice", Maintainers: []string{"alice"}}); err != nil {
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

func TestTemplateLock(t *testing.T) {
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
	tpl, err := s.GetTemplateByName(ctx, "myapp")
	if err != nil || tpl.LockHolder != "alice" || len(tpl.Maintainers) != 1 {
		t.Fatalf("template: %+v %v", tpl, err)
	}
	if err := s.ReleaseLock(ctx, "t1"); err != nil {
		t.Fatal(err)
	}
	if err := s.AcquireLock(ctx, "t1", "bob"); err != nil {
		t.Fatal(err)
	}
	sole, err := s.SoleMaintainedTemplates(ctx, "alice")
	if err != nil || len(sole) != 1 || sole[0] != "myapp" {
		t.Fatalf("sole: %v %v", sole, err)
	}
	_ = s.AddMaintainer(ctx, "t1", "bob")
	if sole, _ := s.SoleMaintainedTemplates(ctx, "alice"); len(sole) != 0 {
		t.Fatalf("sole after adding bob: %v", sole)
	}
}

func TestSandboxQuotaAndSnapshots(t *testing.T) {
	s := open(t)
	seed(t, s)
	ctx := context.Background()
	for _, l := range []string{"v1", "v2"} {
		if err := s.CreateSnapshot(ctx, &Snapshot{ID: "s-" + l, TemplateID: "t1", OriginRunnerID: "local", Label: l, DriverSnapshotRef: "tpl-myapp/" + l, CreatedByUserID: "alice"}); err != nil {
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
	// Deleting the template keeps sandboxes, detaching their snapshot.
	if err := s.DeleteTemplate(ctx, "t1"); err != nil {
		t.Fatal(err)
	}
	x, err := s.GetSandbox(ctx, "alice", "one")
	if err != nil || x.SnapshotID != "" {
		t.Fatalf("sandbox after template delete: %+v %v", x, err)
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
