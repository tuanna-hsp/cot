package api_test

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"testing"

	"github.com/tuanna-hsp/cot/internal/api"
	"github.com/tuanna-hsp/cot/internal/audit"
	"github.com/tuanna-hsp/cot/internal/auth"
	"github.com/tuanna-hsp/cot/internal/client"
	"github.com/tuanna-hsp/cot/internal/harness"
	"github.com/tuanna-hsp/cot/internal/runner/fake"
	"github.com/tuanna-hsp/cot/internal/service"
	"github.com/tuanna-hsp/cot/internal/store"
)

func serve(t *testing.T, bootstrapUID int) *client.Client {
	t.Helper()
	c, _, _ := serveStore(t, bootstrapUID)
	return c
}

// serveStore also returns the store and the socket, for tests that seed data
// or read a response as it streams.
func serveStore(t *testing.T, bootstrapUID int) (*client.Client, *store.Store, string) {
	t.Helper()
	dir := t.TempDir()
	st, err := store.Open(filepath.Join(dir, "t.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	svc := &service.Service{Store: st, Runner: fake.New(), RunnerID: "local", Harnesses: harness.Builtin(),
		Audit: &audit.Log{Store: st, Log: log}, Log: log}
	ctx := context.Background()
	if err := svc.RegisterRunner(ctx); err != nil {
		t.Fatal(err)
	}
	if err := svc.Bootstrap(ctx, "admin", bootstrapUID); err != nil {
		t.Fatal(err)
	}
	sock := filepath.Join(dir, "api.sock")
	ln, err := net.Listen("unix", sock)
	if err != nil {
		t.Fatal(err)
	}
	srv := &http.Server{Handler: (&api.Server{Svc: svc, Log: log}).Handler(), ConnContext: auth.ConnContext}
	go srv.Serve(ln)
	t.Cleanup(func() { srv.Close() })
	return client.New(sock), st, sock
}

func TestPeerUIDIdentity(t *testing.T) {
	c := serve(t, os.Getuid())
	var u store.User
	if err := c.Do(context.Background(), "GET", "/api/v1/whoami", nil, &u); err != nil || u.ID != "admin" {
		t.Fatalf("whoami: %+v %v", u, err)
	}
}

func TestUnmappedUIDRejected(t *testing.T) {
	c := serve(t, os.Getuid()+12345)
	err := c.Do(context.Background(), "GET", "/api/v1/whoami", nil, nil)
	var ae *client.Error
	if !errors.As(err, &ae) || ae.Status != http.StatusUnauthorized {
		t.Fatalf("unmapped uid: %v", err)
	}
}

func TestEmptyListIsNotNull(t *testing.T) {
	c := serve(t, os.Getuid())
	for _, path := range []string{"environments", "sessions"} {
		var out json.RawMessage
		if err := c.Do(context.Background(), "GET", "/api/v1/"+path, nil, &out); err != nil || string(out) != "[]" {
			t.Errorf("%s: got %s %v, want []", path, out, err)
		}
	}
}

func TestErrorMapping(t *testing.T) {
	c := serve(t, os.Getuid())
	ctx := context.Background()
	cases := []struct {
		method, path string
		body         any
		status       int
	}{
		{"GET", "/api/v1/sandboxes/nope", nil, http.StatusNotFound},
		{"POST", "/api/v1/environments", map[string]string{"name": "Bad Name"}, http.StatusBadRequest},
		{"POST", "/api/v1/environments", map[string]string{"bogus": "x"}, http.StatusBadRequest},
		{"POST", "/api/v1/sandboxes/x/shell", nil, http.StatusNotFound},
		{"POST", "/api/v1/harness-options/nope", map[string]string{}, http.StatusBadRequest},
		{"POST", "/api/v1/harness-options/gh", map[string]string{}, http.StatusBadRequest},
		{"POST", "/api/v1/harness-options/echo", map[string]string{"environment": "missing"}, http.StatusNotFound},
	}
	for _, tc := range cases {
		err := c.Do(ctx, tc.method, tc.path, tc.body, nil)
		var ae *client.Error
		if !errors.As(err, &ae) || ae.Status != tc.status {
			t.Errorf("%s %s: got %v, want %d", tc.method, tc.path, err, tc.status)
		}
	}
}
