package service

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
)

func TestUpdate(t *testing.T) {
	e := setup(t)
	ctx := context.Background()
	latest := "v0.3.0"
	var asked atomic.Int32
	gh := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		asked.Add(1)
		if r.URL.Path != "/repos/"+ReleaseRepo+"/releases/latest" {
			http.NotFound(w, r)
			return
		}
		_, _ = w.Write([]byte(`{"tag_name":"` + latest + `","html_url":"https://github.com/x/releases/tag/` + latest + `"}`))
	}))
	defer gh.Close()
	e.svc.ReleasesAPI = gh.URL

	// Built from source: nothing to offer, and GitHub is not asked.
	e.svc.Version = "f59f3a6-dirty"
	if st, err := e.svc.GetUpdate(ctx, e.admin, true); err != nil || st.Available || asked.Load() != 0 {
		t.Fatalf("source build: %+v %v", st, err)
	}
	e.svc.Version = "v0.2.0"
	if _, err := e.svc.GetUpdate(ctx, e.alice, false); err == nil {
		t.Fatal("a member saw updates")
	}
	if _, err := e.svc.StartUpdate(ctx, e.alice); err == nil {
		t.Fatal("a member updated Cot")
	}

	// Without a way to update itself, it says what to run.
	st, err := e.svc.GetUpdate(ctx, e.admin, false)
	if err != nil || !st.Available || st.Latest != "v0.3.0" || st.CanUpdate || st.Command != UpdateCommand("v0.3.0") {
		t.Fatalf("status: %+v %v", st, err)
	}
	if _, err := e.svc.StartUpdate(ctx, e.admin); !errors.Is(err, ErrInvalid) {
		t.Fatalf("updated without an updater: %v", err)
	}

	// The answer is kept for a while.
	n := asked.Load()
	if _, err := e.svc.GetUpdate(ctx, e.admin, false); err != nil || asked.Load() != n {
		t.Fatal("asked GitHub again")
	}

	var installed string
	e.svc.Updater = func(_ context.Context, v string) error { installed = v; return nil }
	if st, err := e.svc.StartUpdate(ctx, e.admin); err != nil || installed != "v0.3.0" || st.Updating != "v0.3.0" {
		t.Fatalf("update: %+v %v %q", st, err, installed)
	}
	if st, _ := e.svc.GetUpdate(ctx, e.admin, false); st.Updating != "v0.3.0" {
		t.Fatalf("not shown as updating: %+v", st)
	}

	// Up to date, and older or odd releases are never offered.
	for _, v := range []string{"v0.2.0", "v0.1.9", "nightly"} {
		latest = v
		if st, _ := e.svc.GetUpdate(ctx, e.admin, true); st.Available {
			t.Errorf("%s offered over v0.2.0: %+v", v, st)
		}
	}
}

func TestNewer(t *testing.T) {
	for _, c := range []struct {
		a, b string
		want bool
	}{{"v0.10.0", "v0.9.9", true}, {"v1.0.0", "v0.99.0", true}, {"v0.2.0", "v0.2.0", false}, {"v0.2.0", "v0.2.1", false}} {
		if got := newer(c.a, c.b); got != c.want {
			t.Errorf("newer(%s, %s) = %v", c.a, c.b, got)
		}
	}
}
