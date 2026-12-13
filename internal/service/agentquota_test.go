package service

import (
	"context"
	"encoding/json"
	"testing"
	"time"

	"github.com/tuanna-hsp/cot/internal/store"
)

// The agent's plan limits reach the store under the session's owner.
func TestAgentQuotaIsKept(t *testing.T) {
	e := setup(t)
	ctx := context.Background()
	e.echoHarness(t)
	e.environment(t, e.alice, "myapp")
	t.Cleanup(e.svc.Shutdown)
	s := startEcho(t, e, e.alice, "hello")
	e.allow(t, s.ID)
	waitStatus(t, e, s.ID, store.SessionIdle)

	type meter struct {
		MeterID     string  `json:"meterId"`
		UsedPercent float64 `json:"usedPercent"`
	}
	var pools []struct {
		Meters []meter `json:"meters"`
	}
	for end := time.Now().Add(5 * time.Second); ; time.Sleep(20 * time.Millisecond) {
		qs, err := e.svc.Store.ListAgentQuotas(ctx, "alice")
		if err != nil {
			t.Fatal(err)
		}
		if q := qs["echo"]; q != nil && json.Unmarshal(q.Pools, &pools) == nil && len(pools) == 1 && pools[0].Meters[0].UsedPercent == 20 {
			break
		}
		if time.Now().After(end) {
			t.Fatalf("no limits after one prompt: %+v", qs)
		}
	}
	if pools[0].Meters[0].MeterID != "five_hour" {
		t.Fatalf("meters: %+v", pools)
	}
	if qs, _ := e.svc.Store.ListAgentQuotas(ctx, "bob"); len(qs) != 0 {
		t.Fatalf("bob has alice's limits: %+v", qs)
	}
	if err := e.svc.Store.DeleteAuthConnections(ctx, "alice"); err != nil {
		t.Fatal(err)
	}
	if qs, _ := e.svc.Store.ListAgentQuotas(ctx, "alice"); len(qs) != 0 {
		t.Fatalf("limits outlived the credentials: %+v", qs)
	}
}
