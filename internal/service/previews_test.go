package service

import (
	"context"
	"errors"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"slices"
	"testing"
	"time"

	"github.com/tuanna-hsp/cot/internal/store"
)

type fakePorts struct{ leases []string }

func (f *fakePorts) Lease(owner, session string, target int) (int, error) {
	f.leases = append(f.leases, owner)
	return 7801, nil
}

func TestPreviewReachesTheOwnersSandboxOnly(t *testing.T) {
	e, _ := workEnv(t)
	ctx := context.Background()
	s := startEcho(t, e, e.alice, "")
	waitStatus(t, e, s.ID, store.SessionIdle)
	app := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { io.WriteString(w, "app") }))
	defer app.Close()
	port := app.Listener.Addr().(*net.TCPAddr).Port

	if _, err := e.svc.OpenPreview(ctx, e.alice, s.ID, port); !errors.Is(err, ErrInvalid) {
		t.Fatalf("previews are off: %v", err)
	}
	ports := &fakePorts{}
	e.svc.Previews = ports
	if p, err := e.svc.OpenPreview(ctx, e.alice, s.ID, port); err != nil || p.Port != 7801 {
		t.Fatalf("%+v %v", p, err)
	}
	c := http.Client{Transport: &http.Transport{DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
		return e.svc.DialSession(ctx, e.alice, s.ID, port)
	}}}
	res, err := c.Get("http://app/")
	if err != nil {
		t.Fatal(err)
	}
	b, _ := io.ReadAll(res.Body)
	res.Body.Close()
	if string(b) != "app" {
		t.Fatalf("body %q", b)
	}
	if got, err := e.svc.SessionPorts(ctx, e.alice, s.ID); err != nil || !slices.Contains(got, port) {
		t.Fatalf("ports %v %v", got, err)
	}

	// Others, admins too, do not learn that the session exists.
	for _, u := range []*store.User{e.bob, e.admin} {
		_, err1 := e.svc.OpenPreview(ctx, u, s.ID, port)
		_, err2 := e.svc.DialSession(ctx, u, s.ID, port)
		_, err3 := e.svc.UsePreview(ctx, u, s.ID)
		_, err4 := e.svc.SessionPorts(ctx, u, s.ID)
		for i, err := range []error{err1, err2, err3, err4} {
			if !errors.Is(err, store.ErrNotFound) {
				t.Errorf("%s, call %d: %v", u.ID, i+1, err)
			}
		}
	}
	if len(ports.leases) != 1 {
		t.Errorf("leases of %v", ports.leases)
	}

	// An open page keeps the session; afterwards it pauses, and looking at a
	// paused session's preview does not resume it.
	done, err := e.svc.UsePreview(ctx, e.alice, s.ID)
	if err != nil {
		t.Fatal(err)
	}
	e.svc.Defaults.IdleTimeout = time.Nanosecond
	e.svc.PauseIdle(ctx)
	if x, _ := e.svc.Store.GetSandboxByID(ctx, s.SandboxID); x.Status != store.SandboxRunning {
		t.Fatal("paused while the preview is open")
	}
	done()
	for end := time.Now().Add(5 * time.Second); time.Now().Before(end); time.Sleep(10 * time.Millisecond) {
		e.svc.PauseIdle(ctx)
		if x, _ := e.svc.Store.GetSandboxByID(ctx, s.SandboxID); x.Status == store.SandboxStopped {
			break
		}
	}
	if _, err := e.svc.UsePreview(ctx, e.alice, s.ID); !errors.Is(err, ErrPaused) {
		t.Fatalf("paused: %v", err)
	}
	app.Close()
	if _, err := e.svc.OpenPreview(ctx, e.alice, s.ID, port); err != nil {
		t.Fatal(err)
	}
	if _, err := e.svc.DialSession(ctx, e.alice, s.ID, port); !errors.Is(err, ErrNoAnswer) {
		t.Fatalf("no app: %v", err)
	}
}
