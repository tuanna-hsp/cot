// Package preview shows the web apps that run in sessions.
//
// Every app gets a port of cotd, and with it an origin of its own: its code is
// not trusted, and must reach neither Cot's page nor its API. The app sits at
// the root of that origin, so its URLs work as they are.
//
// Browsers share cookies between the ports of a host. The proxy therefore
// keeps each session's cookies under names of their own, and Cot's and other
// sessions' cookies never reach an app. A small script (preview.js) does the
// same for document.cookie, and sends requests that the page makes to
// localhost, which means the sandbox there, through /__cot/port/<port>/.
package preview

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/tuanna-hsp/cot/internal/store"
)

// Backend is what previews need from the service. It checks on every call
// that the user may see the session.
type Backend interface {
	UsePreview(ctx context.Context, actor *store.User, id string) (done func(), err error)
	DialSession(ctx context.Context, actor *store.User, id string, port int) (net.Conn, error)
}

// Pool lends ports to apps.
type Pool struct {
	Backend Backend
	// Resolve says who sent a request.
	Resolve func(*http.Request) (*store.User, error)
	Log     *slog.Logger

	mu    sync.Mutex
	ports []int
	taken map[int]*lease
}

// lease is one app on one port.
type lease struct {
	owner, session string
	target         int // the port in the sandbox
	key            string
	transport      *http.Transport

	// Guarded by Pool.mu.
	active int
	used   time.Time
}

// keep is how long a port stays with an app that nobody looks at, when
// another app needs one.
const keep = time.Minute

// ErrFull is returned when every port shows an app that is in use.
var ErrFull = errors.New("every preview port is in use; close another preview first")

// Add puts a port at the pool's disposal.
func (p *Pool) Add(port int) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if !slices.Contains(p.ports, port) {
		p.ports = append(p.ports, port)
	}
}

// Ports lists the pool's ports.
func (p *Pool) Ports() []int {
	p.mu.Lock()
	defer p.mu.Unlock()
	return slices.Clone(p.ports)
}

// Lease returns the port that shows target of the session: the one it has, a
// free one, or the one that was unused for longest.
func (p *Pool) Lease(owner, session string, target int) (int, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	best := 0
	for _, port := range p.ports {
		l := p.taken[port]
		if l != nil && l.owner == owner && l.session == session && l.target == target {
			l.used = time.Now()
			return port, nil
		}
		if l != nil && (l.active > 0 || time.Since(l.used) < keep) {
			continue
		}
		if best == 0 || p.usedAt(port).Before(p.usedAt(best)) {
			best = port
		}
	}
	if best == 0 {
		return 0, ErrFull
	}
	if old := p.taken[best]; old != nil {
		old.transport.CloseIdleConnections()
	}
	if p.taken == nil {
		p.taken = map[int]*lease{}
	}
	l := &lease{owner: owner, session: session, target: target, key: cookieKey(session), used: time.Now()}
	l.transport = &http.Transport{
		// addr is "<port>:80": see target URLs in proxy.go.
		DialContext: func(ctx context.Context, _, addr string) (net.Conn, error) {
			host, _, _ := net.SplitHostPort(addr)
			n, err := strconv.Atoi(strings.TrimPrefix(host, "port-"))
			if err != nil {
				return nil, err
			}
			return p.Backend.DialSession(ctx, &store.User{ID: owner, Status: store.UserActive}, session, n)
		},
		MaxIdleConnsPerHost: 16,
		IdleConnTimeout:     30 * time.Second,
	}
	p.taken[best] = l
	return best, nil
}

func (p *Pool) usedAt(port int) time.Time {
	if l := p.taken[port]; l != nil {
		return l.used
	}
	return time.Time{}
}

// enter returns the lease of a port and counts a request to it.
func (p *Pool) enter(port int) (*lease, func()) {
	p.mu.Lock()
	defer p.mu.Unlock()
	l := p.taken[port]
	if l == nil {
		return nil, nil
	}
	l.active++
	l.used = time.Now()
	return l, func() {
		p.mu.Lock()
		l.active--
		l.used = time.Now()
		p.mu.Unlock()
	}
}

func cookieKey(session string) string {
	h := sha256.Sum256([]byte(session))
	return hex.EncodeToString(h[:4])
}

// ParsePorts reads a list such as "7801-7810" or "7801,7805-7807".
func ParsePorts(s string) ([]int, error) {
	var out []int
	for _, part := range strings.Split(s, ",") {
		if part = strings.TrimSpace(part); part == "" {
			continue
		}
		a, b, ranged := strings.Cut(part, "-")
		if !ranged {
			b = a
		}
		from, err1 := strconv.Atoi(strings.TrimSpace(a))
		to, err2 := strconv.Atoi(strings.TrimSpace(b))
		if err1 != nil || err2 != nil || from < 1 || to > 65535 || from > to || to-from >= 100 {
			return nil, fmt.Errorf("%q is not a list of ports such as 7801-7810", s)
		}
		for n := from; n <= to; n++ {
			if !slices.Contains(out, n) {
				out = append(out, n)
			}
		}
	}
	return out, nil
}
