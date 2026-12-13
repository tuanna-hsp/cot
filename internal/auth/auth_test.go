package auth

import (
	"context"
	"errors"
	"net/http/httptest"
	"path/filepath"
	"testing"

	"github.com/tuanna-hsp/cot/internal/store"
)

// A request from the tailnet has the identity Tailscale gives it, whatever
// else it carries. This also runs with the dev tag, where headers count.
func TestTailnetIdentityWins(t *testing.T) {
	st, err := store.Open(filepath.Join(t.TempDir(), "cot.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	uid := 7
	for _, u := range []*store.User{
		{ID: "admin", Role: store.RoleAdmin, UnixUID: &uid, MaxRunningSandboxes: 1},
		{ID: "alice", Role: store.RoleMember, TailscaleLogin: "alice@example.com", MaxRunningSandboxes: 1},
	} {
		if err := st.CreateUser(context.Background(), u); err != nil {
			t.Fatal(err)
		}
	}
	resolve := func(login string, why error) (*store.User, error) {
		r := httptest.NewRequest("GET", "/?dev_user=admin", nil)
		r.Header.Set(DevUserHeader, "admin")
		ctx := context.WithValue(r.Context(), peerKey, Peer{UID: uid, OK: true})
		return Resolve(r.WithContext(WithTailnet(ctx, login, why)), st)
	}
	if u, err := resolve("Alice@example.com", nil); err != nil || u.ID != "alice" {
		t.Fatalf("%+v %v", u, err)
	}
	if u, err := resolve("mallory@example.com", nil); !errors.Is(err, ErrUnauthenticated) {
		t.Fatalf("unknown login: %+v %v", u, err)
	}
	if u, err := resolve("", errors.New("tagged")); !errors.Is(err, ErrUnauthenticated) {
		t.Fatalf("no login: %+v %v", u, err)
	}
}
