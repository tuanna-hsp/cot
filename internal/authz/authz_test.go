package authz

import (
	"errors"
	"fmt"
	"testing"

	"github.com/tuanna-hsp/cot/internal/store"
)

// TestMatrix enumerates every (role, status, relationship, action) cell.
func TestMatrix(t *testing.T) {
	type rel string
	const (
		relNone       rel = "unrelated"
		relOwner      rel = "owner"
		relMaintainer rel = "maintainer"
	)
	allow := func(role, status string, r rel, a Action) bool {
		if status != store.UserActive {
			return false
		}
		admin := role == store.RoleAdmin
		switch a {
		case ReadShared, SelfRead, EnvironmentCreate, SnapshotClone, SandboxCreate:
			return true
		case EnvironmentEdit:
			return admin || r == relMaintainer
		case SandboxControl, CredentialsManage:
			return r == relOwner // never admin override
		case EnvironmentBreak, ScanOverride, SecretsShared, SkillsShared, MCPShared, UserManage, RunnerManage, AuditRead:
			return admin
		}
		return false
	}
	actions := []Action{ReadShared, SelfRead, EnvironmentCreate, EnvironmentEdit, EnvironmentBreak, ScanOverride, SnapshotClone,
		SandboxCreate, SandboxControl, CredentialsManage, SecretsShared, SkillsShared, MCPShared, UserManage, RunnerManage, AuditRead}
	n := 0
	for _, role := range []string{store.RoleAdmin, store.RoleMember} {
		for _, status := range []string{store.UserActive, "offboarding", store.UserRemoved} {
			for _, r := range []rel{relNone, relOwner, relMaintainer} {
				for _, a := range actions {
					u := &store.User{ID: "u", Role: role, Status: status}
					res := Resource{Owner: "other", Maintainers: []string{"other"}}
					switch r {
					case relOwner:
						res.Owner = "u"
					case relMaintainer:
						res.Maintainers = []string{"other", "u"}
					}
					err := Can(u, a, res)
					want := allow(role, status, r, a)
					if (err == nil) != want {
						t.Errorf("%s/%s/%s %s: got %v, want allowed=%v", role, status, r, a, err, want)
					}
					if err != nil && !errors.Is(err, ErrDenied) {
						t.Errorf("denial not wrapping ErrDenied: %v", err)
					}
					n++
				}
			}
		}
	}
	t.Logf("%d cells checked", n)
}

func TestEdgeCases(t *testing.T) {
	if Can(nil, ReadShared, Resource{}) == nil {
		t.Error("nil user allowed")
	}
	u := &store.User{ID: "u", Role: store.RoleAdmin, Status: store.UserActive}
	if Can(u, SandboxControl, Resource{}) == nil {
		t.Error("empty owner must never match")
	}
	if Can(u, Action("bogus"), Resource{}) == nil {
		t.Error("unknown action allowed")
	}
	// Admins can't reach other users' sandboxes or credentials.
	for _, a := range []Action{SandboxControl, CredentialsManage} {
		if err := Can(u, a, Resource{Owner: "bob"}); err == nil {
			t.Error(fmt.Sprintf("admin break-glass on %s", a))
		}
	}
}
