// Package auth resolves the identity of API callers.
//
// Milestone 1 authenticates local callers on twinboxd's Unix socket by the
// peer's kernel-verified uid (SO_PEERCRED), mapped to users.unix_uid. Remote
// callers over tsnet (WhoIs → users.tailscale_login) are added next; identity
// headers are never trusted, except X-Twinbox-Dev-User in binaries built with
// the "dev" tag.
package auth

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/http"

	"golang.org/x/sys/unix"

	"github.com/sugetek/twinbox/internal/store"
)

type ctxKey int

const peerKey ctxKey = 0

// Peer is what the transport knows about the caller.
type Peer struct {
	UID int
	PID int
	OK  bool
}

// ConnContext is an http.Server.ConnContext hook capturing Unix peer
// credentials for every connection.
func ConnContext(ctx context.Context, c net.Conn) context.Context {
	uc, ok := c.(*net.UnixConn)
	if !ok {
		return ctx
	}
	raw, err := uc.SyscallConn()
	if err != nil {
		return ctx
	}
	var cred *unix.Ucred
	var cerr error
	err = raw.Control(func(fd uintptr) {
		cred, cerr = unix.GetsockoptUcred(int(fd), unix.SOL_SOCKET, unix.SO_PEERCRED)
	})
	if err != nil || cerr != nil || cred == nil {
		return ctx
	}
	return context.WithValue(ctx, peerKey, Peer{UID: int(cred.Uid), PID: int(cred.Pid), OK: true})
}

// PeerFrom returns the caller's peer credentials.
func PeerFrom(ctx context.Context) Peer {
	p, _ := ctx.Value(peerKey).(Peer)
	return p
}

// ErrUnauthenticated is returned when the caller maps to no active user.
var ErrUnauthenticated = errors.New("unauthenticated")

// DevUserHeader selects a user in dev builds only.
const DevUserHeader = "X-Twinbox-Dev-User"

// DevUserQuery is the query-parameter form of DevUserHeader (dev builds).
const DevUserQuery = "dev_user"

// DevBuild reports whether this binary honors dev identities.
func DevBuild() bool { return devBuild }

// Resolve maps a request to an active user.
func Resolve(r *http.Request, s *store.Store) (*store.User, error) {
	ctx := r.Context()
	name := r.Header.Get(DevUserHeader)
	if name == "" && devBuild {
		// Browsers cannot set headers on WebSocket requests.
		name = r.URL.Query().Get(DevUserQuery)
	}
	if name != "" {
		if !devBuild {
			return nil, fmt.Errorf("%w: %s is only accepted by dev builds", ErrUnauthenticated, DevUserHeader)
		}
		u, err := s.GetUser(ctx, name)
		if err != nil || u.Status != store.UserActive {
			return nil, fmt.Errorf("%w: unknown dev user %q", ErrUnauthenticated, name)
		}
		return u, nil
	}
	p := PeerFrom(ctx)
	if !p.OK {
		return nil, fmt.Errorf("%w: no peer credentials", ErrUnauthenticated)
	}
	u, err := s.UserByUnixUID(ctx, p.UID)
	if errors.Is(err, store.ErrNotFound) {
		return nil, fmt.Errorf("%w: unix uid %d is not mapped to an active twinbox user (ask an admin: twinbox user add <id> --unix-uid %d)", ErrUnauthenticated, p.UID, p.UID)
	}
	return u, err
}
