// Package authz is the single authorization policy of cotd (FR-4.4).
//
// Every API handler calls Can before it touches the store or a runner. The
// policy is deliberately small and table-tested (authz_test.go enumerates
// every role × relationship × action cell):
//
//   - Shared with all active users: runners, environments, snapshots (list, read,
//     clone), the harness catalog.
//   - Environment maintainers and admins: shell, lock, start/stop, snapshot,
//     delete, manage maintainers.
//   - Strictly the owner: sandboxes (read, shell, start/stop, delete) and
//     their own credentials. No admin break-glass: an admin entering someone
//     else's sandbox would gain that user's live credentials.
//   - Admins only: shared secrets and skills, users, the audit log, breaking another user's edit lock,
//     credential-scan overrides.
package authz

import (
	"errors"
	"fmt"
	"slices"

	"github.com/tuanna-hsp/cot/internal/store"
)

// Action is something a user attempts.
type Action string

const (
	// Shared reads.
	ReadShared Action = "shared.read" // runners, environments, snapshots, harness catalog

	EnvironmentCreate Action = "environment.create"
	EnvironmentEdit   Action = "environment.edit" // shell, lock, start/stop, snapshot, delete, maintainers
	EnvironmentBreak  Action = "environment.break_lock"
	ScanOverride      Action = "snapshot.scan_override"

	SnapshotClone Action = "snapshot.clone"

	SandboxCreate  Action = "sandbox.create"
	SandboxControl Action = "sandbox.control" // read, shell, start/stop, delete

	CredentialsManage Action = "credentials.manage" // own auth vault, connections, secrets and skills

	SecretsShared Action = "secrets.shared" // set and delete secrets that others get
	SkillsShared  Action = "skills.shared"  // set and delete skills that everyone gets
	MCPShared     Action = "mcp.shared"     // set and delete MCP servers that everyone gets

	UserManage   Action = "user.manage"
	RunnerManage Action = "runner.manage" // invite, remove and open remote runners
	AuditRead    Action = "audit.read"
	SelfRead     Action = "self.read"
)

// Resource is what an action targets.
type Resource struct {
	// Owner is the owning user of a sandbox, or the subject of a credentials
	// action.
	Owner string
	// Maintainers of an environment.
	Maintainers []string
}

// ErrDenied wraps all denials.
var ErrDenied = errors.New("permission denied")

func deny(format string, a ...any) error {
	return fmt.Errorf("%w: %s", ErrDenied, fmt.Sprintf(format, a...))
}

// Can returns nil if u may perform a on r.
func Can(u *store.User, a Action, r Resource) error {
	if u == nil {
		return deny("not authenticated")
	}
	if u.Status != store.UserActive {
		return deny("user %s is not active", u.ID)
	}
	admin := u.Role == store.RoleAdmin
	switch a {
	case ReadShared, SelfRead, EnvironmentCreate, SnapshotClone, SandboxCreate:
		return nil
	case EnvironmentEdit:
		if admin || slices.Contains(r.Maintainers, u.ID) {
			return nil
		}
		return deny("only the environment's maintainers or an admin may do this")
	case SandboxControl, CredentialsManage:
		// No admin override.
		if r.Owner != "" && r.Owner == u.ID {
			return nil
		}
		return deny("only the owner may do this")
	case EnvironmentBreak, ScanOverride, SecretsShared, SkillsShared, MCPShared, UserManage, RunnerManage, AuditRead:
		if admin {
			return nil
		}
		return deny("admin only")
	}
	return deny("unknown action %q", a)
}
