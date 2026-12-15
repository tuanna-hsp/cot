package service

import (
	"context"
	"errors"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/tuanna-hsp/cot/internal/harness"
	"github.com/tuanna-hsp/cot/internal/runner"
	"github.com/tuanna-hsp/cot/internal/store"
)

// buildRecorder counts setup scripts and agent installs run by builds.
type buildRecorder struct {
	mu      sync.Mutex
	setups  []string // scripts
	agents  []string // agent ids
	failSet bool
}

func (b *buildRecorder) hook(e *env) {
	e.fr.ExecHook = func(_ string, req runner.ExecReq) (runner.ExecResult, error) {
		b.mu.Lock()
		defer b.mu.Unlock()
		switch {
		case req.Stdin == harness.InstallScript:
			b.agents = append(b.agents, req.Command[len(req.Command)-1])
		case len(req.Command) > 2 && req.Command[2] == setupRun:
			b.setups = append(b.setups, req.Stdin)
			if b.failSet {
				return runner.ExecResult{Exit: 3, Stdout: "E: Unable to locate package nope"}, nil
			}
		}
		return runner.ExecResult{}, nil
	}
}

func (b *buildRecorder) counts() (int, int) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return len(b.setups), len(b.agents)
}

func TestBuildsAreCachedPerScript(t *testing.T) {
	e := setup(t)
	ctx := context.Background()
	rec := &buildRecorder{}
	rec.hook(e)
	script := "apt-get install -y jq"
	if _, err := e.svc.CreateEnvironment(ctx, e.alice, CreateEnvironmentReq{Name: "myapp", EnvironmentReq: EnvironmentReq{SetupScript: &script}}); err != nil {
		t.Fatal(err)
	}
	if len(e.fr.Created) != 0 {
		t.Fatal("creating an environment built it")
	}
	clone := func(name, agent string) *store.Sandbox {
		t.Helper()
		x, err := e.svc.CreateSandbox(ctx, e.alice, CloneReq{Environment: "myapp", Name: name, Agent: agent})
		if err != nil {
			t.Fatal(err)
		}
		if x.Status != store.SandboxRunning || x.BuildID == "" || x.Environment != "myapp" {
			t.Fatalf("sandbox: %+v", x)
		}
		_ = e.svc.Store.SetSandboxStatus(ctx, x.ID, store.SandboxStopped, "") // keep under the quota
		return x
	}
	a := clone("a", "")
	if setups, _ := rec.counts(); setups != 1 || len(e.fr.Created) != 1 {
		t.Fatalf("first sandbox: %d setups, %v", setups, e.fr.Created)
	}
	b := clone("b", "")
	if setups, _ := rec.counts(); setups != 1 || b.BuildID != a.BuildID {
		t.Fatalf("second sandbox built again: %d setups", setups)
	}

	// An agent is installed once, into the build.
	clone("c", "codex")
	clone("d", "codex")
	if _, agents := rec.counts(); agents != 1 {
		t.Fatalf("codex installed %d times", agents)
	}
	builds, _ := e.svc.Store.ListBuilds(ctx, "", "")
	if len(builds) != 1 || builds[0].Agents["codex"] == "" || builds[0].Snapshot != "s2" {
		t.Fatalf("builds: %+v", builds)
	}
	if snaps := e.fr.Instances[builds[0].DriverRef].Snapshots; len(snaps) != 1 || snaps[0] != "s2" {
		t.Fatalf("the old snapshot is kept: %v", snaps)
	}
	// After a week it is installed again, for new versions.
	builds[0].Agents["codex"] = time.Now().Add(-8 * 24 * time.Hour).UTC().Format(time.RFC3339)
	_ = e.svc.Store.SaveBuild(ctx, builds[0])
	clone("e", "codex")
	// Agents that Cot does not install need nothing.
	clone("f", "echo")
	if _, agents := rec.counts(); agents != 2 {
		t.Fatalf("codex installed %d times, want 2", agents)
	}

	// The startup script and allowlist are not part of builds.
	startup := "echo hi"
	if _, err := e.svc.UpdateEnvironment(ctx, e.alice, "myapp", EnvironmentReq{StartupScript: &startup}); err != nil {
		t.Fatal(err)
	}
	if _, err := e.svc.SetEgress(ctx, e.alice, "myapp", EgressReq{Mode: store.EgressAllowlist, Allow: []string{"example.com"}}); err != nil {
		t.Fatal(err)
	}
	clone("g", "")
	if setups, _ := rec.counts(); setups != 1 {
		t.Fatalf("rebuilt for a startup script or allowlist: %d setups", setups)
	}

	// A new setup script is built by the next sandbox, and the old build goes.
	script = "apt-get install -y jq ripgrep"
	if _, err := e.svc.UpdateEnvironment(ctx, e.alice, "myapp", EnvironmentReq{SetupScript: &script}); err != nil {
		t.Fatal(err)
	}
	if setups, _ := rec.counts(); setups != 1 {
		t.Fatal("changing the setup script built it")
	}
	h := clone("h", "codex")
	setups, agents := rec.counts()
	if setups != 2 || agents != 3 || rec.setups[1] != script+"\n" || h.BuildID == a.BuildID {
		t.Fatalf("after the change: %d setups, %d agent installs, %+v", setups, agents, h)
	}
	if _, ok := e.fr.Instances[builds[0].DriverRef]; ok {
		t.Fatal("the old build is still there")
	}
	if builds, _ := e.svc.Store.ListBuilds(ctx, "", ""); len(builds) != 1 {
		t.Fatalf("builds: %+v", builds)
	}
	// Sandboxes of the old build keep working.
	if x, err := e.svc.GetSandbox(ctx, e.alice, "a"); err != nil || x.BuildID != "" {
		t.Fatalf("old sandbox: %+v %v", x, err)
	}

	// Deleting the environment deletes its builds.
	if err := e.svc.DeleteEnvironment(ctx, e.alice, "myapp"); err != nil {
		t.Fatal(err)
	}
	for ref, i := range e.fr.Instances {
		if i.Kind == "environment" {
			t.Fatalf("build %s outlived its environment", ref)
		}
	}
}

func TestBuildsShareAndFail(t *testing.T) {
	e := setup(t)
	ctx := context.Background()
	rec := &buildRecorder{failSet: true}
	rec.hook(e)
	script := "apt-get install -y nope"
	if _, err := e.svc.CreateEnvironment(ctx, e.alice, CreateEnvironmentReq{Name: "myapp", EnvironmentReq: EnvironmentReq{SetupScript: &script}}); err != nil {
		t.Fatal(err)
	}
	// A failed build says why, and is not kept: the next sandbox tries again.
	for i := 1; i <= 2; i++ {
		_, err := e.svc.CreateSandbox(ctx, e.alice, CloneReq{Environment: "myapp"})
		var be *BuildError
		if !errors.As(err, &be) || !strings.Contains(err.Error(), "exit code 3") || !strings.Contains(err.Error(), "Unable to locate package") {
			t.Fatalf("failed build: %v", err)
		}
		if setups, _ := rec.counts(); setups != i {
			t.Fatalf("try %d: %d setups", i, setups)
		}
		if builds, _ := e.svc.Store.ListBuilds(ctx, "", ""); len(builds) != 0 || len(e.fr.Instances) != 0 {
			t.Fatalf("a failed build is left: %+v %v", builds, e.fr.Instances)
		}
	}
	// A sandbox of a failed build is marked so.
	xs, _ := e.svc.Store.ListSandboxes(ctx, "alice")
	if len(xs) != 2 || xs[0].Status != store.SandboxError {
		t.Fatalf("sandboxes: %+v", xs[0])
	}

	// Sandboxes that start together share one build.
	rec.failSet = false
	_ = e.svc.Store.UpdateUser(ctx, &store.User{ID: "alice", Role: store.RoleMember, Status: store.UserActive, MaxRunningSandboxes: 10, GitName: "Alice", GitEmail: "alice@example.com"})
	alice, _ := e.svc.Store.GetUser(ctx, "alice")
	var wg sync.WaitGroup
	errs := make(chan error, 4)
	for range 4 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			_, err := e.svc.CreateSandbox(ctx, alice, CloneReq{Environment: "myapp", Agent: "claude"})
			errs <- err
		}()
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		if err != nil {
			t.Fatal(err)
		}
	}
	if setups, agents := rec.counts(); setups != 3 || agents != 1 {
		t.Fatalf("4 sandboxes at once: %d setups, %d agent installs", setups, agents)
	}
}

func TestBuildWithCredentialsFails(t *testing.T) {
	e := setup(t)
	ctx := context.Background()
	e.environment(t, e.alice, "myapp")
	e.fr.EnvironmentFiles = []string{"/home/dev/.codex/auth.json"}
	_, err := e.svc.CreateSandbox(ctx, e.alice, CloneReq{Environment: "myapp"})
	var be *BuildError
	if !errors.As(err, &be) || !strings.Contains(err.Error(), "/home/dev/.codex/auth.json") {
		t.Fatalf("dirty build: %v", err)
	}
	if builds, _ := e.svc.Store.ListBuilds(ctx, "", ""); len(builds) != 0 {
		t.Fatalf("a dirty build is kept: %+v", builds)
	}
}
