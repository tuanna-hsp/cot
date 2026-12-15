package pool

import (
	"context"
	"testing"

	"github.com/tuanna-hsp/cot/internal/harness"
	"github.com/tuanna-hsp/cot/internal/runner"
	"github.com/tuanna-hsp/cot/internal/runner/fake"
)

func TestRoutesAndCarriesCredentials(t *testing.T) {
	ctx := context.Background()
	local, far := fake.New(), fake.New()
	where := map[string]string{"env-a": LocalID, "env-b": "box", "sbx-b": "box"}
	p := &Pool{Local: local, Locate: func(_ context.Context, ref string) (string, error) { return where[ref], nil }}
	p.Set("box", far)

	if err := p.CreateEnvironment(ctx, runner.CreateEnvironmentReq{Runner: "box", Ref: "env-b"}); err != nil {
		t.Fatal(err)
	}
	if far.Instances["env-b"] == nil || local.Instances["env-b"] != nil {
		t.Fatal("the environment is not on the runner asked for")
	}
	if err := p.CreateEnvironment(ctx, runner.CreateEnvironmentReq{Runner: "gone", Ref: "env-c"}); err == nil {
		t.Fatal("made an environment on an unknown runner")
	}

	if _, err := p.Snapshot(ctx, runner.SnapshotReq{EnvironmentRef: "env-b", Label: "v1"}); err != nil {
		t.Fatal(err)
	}
	codex, _ := harness.Builtin().Get("codex")
	creds := []harness.Harness{codex}
	_ = local.ImportVault(ctx, "alice", "codex", map[string][]byte{"auth.json": []byte("v1")})
	if _, err := p.Clone(ctx, runner.CloneReq{Ref: "sbx-b", SnapshotRef: "env-b/v1", Owner: "alice", Creds: creds}); err != nil {
		t.Fatal(err)
	}
	if got, _ := far.ExportVault(ctx, "alice", "codex", []string{"auth.json"}); string(got["auth.json"]) != "v1" {
		t.Fatalf("remote vault: %v", got)
	}

	// Unchanged there: the local copy, changed meanwhile, stays.
	_ = local.ImportVault(ctx, "alice", "codex", map[string][]byte{"auth.json": []byte("v2-local")})
	if err := p.StopSandbox(ctx, "sbx-b", "alice", creds); err != nil {
		t.Fatal(err)
	}
	if got, _ := local.ExportVault(ctx, "alice", "codex", []string{"auth.json"}); string(got["auth.json"]) != "v2-local" {
		t.Fatalf("local vault after an unchanged stop: %v", got)
	}

	// A refresh there comes back.
	if err := p.StartSandbox(ctx, "sbx-b", "alice", creds); err != nil {
		t.Fatal(err)
	}
	_ = far.ImportVault(ctx, "alice", "codex", map[string][]byte{"auth.json": []byte("v3-refreshed")})
	if err := p.StopSandbox(ctx, "sbx-b", "alice", creds); err != nil {
		t.Fatal(err)
	}
	if got, _ := local.ExportVault(ctx, "alice", "codex", []string{"auth.json"}); string(got["auth.json"]) != "v3-refreshed" {
		t.Fatalf("local vault after a refresh there: %v", got)
	}

	// Offboarding reaches every runner.
	if err := p.WipeUserVault(ctx, "alice"); err != nil {
		t.Fatal(err)
	}
	if got, _ := far.ExportVault(ctx, "alice", "codex", []string{"auth.json"}); len(got) != 0 {
		t.Fatalf("remote vault after wipe: %v", got)
	}

	xs, err := p.ListInstances(ctx)
	if err != nil || len(xs) != 2 {
		t.Fatalf("instances: %v %v", xs, err)
	}
	p.Remove("box")
	if err := p.Start(ctx, "sbx-b"); err == nil {
		t.Fatal("started a sandbox on a removed runner")
	}
}
