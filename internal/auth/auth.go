// Package auth resolves the identity of API callers.
//
// Local callers are identified by the kernel-verified uid behind their
// connection, mapped to users.unix_uid. Callers in the tailnet are identified
// by Tailscale (package tailnet), mapped to users.tailscale_login. Identity
// headers are never trusted, except X-Cot-Dev-User from local callers of
// binaries built with the "dev" tag.
package auth

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/http"
	"strings"

	"golang.org/x/sys/unix"

	"github.com/tuanna-hsp/cot/internal/store"
)

type ctxKey int

const (
	peerKey ctxKey = iota
	tailnetKey
)

// tailnetCaller is what Tailscale knows about the caller.
type tailnetCaller struct {
	login string
	err   error // why there is no login
}

// WithTailnet marks a request as one from the tailnet, sent by login.
func WithTailnet(ctx context.Context, login string, err error) context.Context {
	return context.WithValue(ctx, tailnetKey, tailnetCaller{login, err})
}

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
const DevUserHeader = "X-Cot-Dev-User"

// DevUserQuery is the query-parameter form of DevUserHeader (dev builds).
const DevUserQuery = "dev_user"

// DevBuild reports whether this binary honors dev identities.
func DevBuild() bool { return devBuild }

// Resolve maps a request to an active user.
func Resolve(r *http.Request, s *store.Store) (*store.User, error) {
	ctx := r.Context()
	// Before anything else: no header or socket may stand in for the login.
	if t, ok := ctx.Value(tailnetKey).(tailnetCaller); ok {
		if t.err != nil {
			return nil, fmt.Errorf("%w: %v", ErrUnauthenticated, t.err)
		}
		u, err := s.UserByTailscaleLogin(ctx, strings.ToLower(t.login))
		if errors.Is(err, store.ErrNotFound) {
			return nil, fmt.Errorf("%w: the Tailscale login %s belongs to no active Cot user (ask an admin: cot user set-tailscale <id> %s)", ErrUnauthenticated, t.login, t.login)
		}
		return u, err
	}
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
		return nil, fmt.Errorf("%w: unix uid %d is not mapped to an active cot user (ask an admin: cot user add <id> --unix-uid %d)", ErrUnauthenticated, p.UID, p.UID)
	}
	return u, err
}
