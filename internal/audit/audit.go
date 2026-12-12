// Package audit records security-relevant events (FR-4.8) in the append-only
// audit_events table.
package audit

import (
	"context"
	"encoding/json"
	"log/slog"

	"github.com/sugetek/twinbox/internal/store"
)

// Log writes audit events.
type Log struct {
	Store *store.Store
	Log   *slog.Logger
}

// Record appends an event. Details must never contain secrets. Failures are
// logged, not returned: the action already happened.
func (l *Log) Record(ctx context.Context, actor, action, resourceType, resourceID string, details map[string]any) {
	e := &store.AuditEvent{ActorUserID: actor, Action: action, ResourceType: resourceType, ResourceID: resourceID}
	if len(details) > 0 {
		b, _ := json.Marshal(details)
		e.DetailsJSON = string(b)
	}
	if err := l.Store.AppendAudit(ctx, e); err != nil && l.Log != nil {
		l.Log.Error("audit write failed", "action", action, "err", err)
	}
}
