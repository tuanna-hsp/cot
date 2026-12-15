package service

import (
	"context"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/netip"
	"slices"
	"sync"
	"time"

	"github.com/hashicorp/yamux"

	"github.com/tuanna-hsp/cot/internal/authz"
	"github.com/tuanna-hsp/cot/internal/ident"
	"github.com/tuanna-hsp/cot/internal/runner"
	"github.com/tuanna-hsp/cot/internal/runner/pool"
	"github.com/tuanna-hsp/cot/internal/runner/remote"
	"github.com/tuanna-hsp/cot/internal/store"
)

// Remote runners (Milestone 5) are other Linux machines on the tailnet that
// run sandboxes. An admin invites one by name; the machine joins with the
// one-time token and gets a secret, with which cotd then calls it. An
// environment stays on the runner it was made on, with its snapshots and the
// sandboxes of its sessions.

// joinTTL is how long an invitation lasts.
const joinTTL = time.Hour

// RunnerInvite lets a machine join as a runner.
type RunnerInvite struct {
	Name string `json:"name"`
	// Server is where the runner reaches cotd, if cotd knows its tailnet
	// address.
	Server    string `json:"server,omitempty"`
	Token     string `json:"token"`
	ExpiresAt string `json:"expires_at"`
}

// AddRunnerReq invites a runner.
type AddRunnerReq struct {
	Name  string   `json:"name"`
	Users []string `json:"users"` // who may use it; empty is everyone
}

func tokenHash(token string) string {
	h := sha256.Sum256([]byte(token))
	return hex.EncodeToString(h[:])
}

// AddRunner invites a runner. The token is shown once.
func (s *Service) AddRunner(ctx context.Context, actor *store.User, req AddRunnerReq) (*RunnerInvite, error) {
	if err := authz.Can(actor, authz.RunnerManage, authz.Resource{}); err != nil {
		return nil, err
	}
	if err := ident.Check("runner name", req.Name); err != nil {
		return nil, invalid("%v", err)
	}
	if req.Name == pool.LocalID {
		return nil, invalid("%q is the name of this machine's own runner", req.Name)
	}
	if _, err := s.Store.GetRunner(ctx, req.Name); err == nil {
		return nil, invalid("there is already a runner named %s", req.Name)
	}
	users, err := s.checkUsers(ctx, req.Users)
	if err != nil {
		return nil, err
	}
	token := randomToken()
	exp := time.Now().Add(joinTTL).UTC().Format(time.RFC3339Nano)
	if err := s.Store.AddRunnerJoin(ctx, &store.RunnerJoin{TokenHash: tokenHash(token), Name: req.Name, Users: users, CreatedBy: actor.ID, ExpiresAt: exp}); err != nil {
		return nil, err
	}
	s.Audit.Record(ctx, actor.ID, "runner.invite", "runner", req.Name, map[string]any{"users": users})
	inv := &RunnerInvite{Name: req.Name, Token: token, ExpiresAt: exp}
	if s.PublicURL != nil {
		inv.Server = s.PublicURL()
	}
	return inv, nil
}

// PendingRunner is an invitation that no machine has used yet.
type PendingRunner struct {
	Name      string   `json:"name"`
	Users     []string `json:"users"`
	CreatedBy string   `json:"created_by"`
	ExpiresAt string   `json:"expires_at"`
}

// ListRunnerInvites lists the invitations that can still be used.
func (s *Service) ListRunnerInvites(ctx context.Context, actor *store.User) ([]PendingRunner, error) {
	if err := authz.Can(actor, authz.RunnerManage, authz.Resource{}); err != nil {
		return nil, err
	}
	js, err := s.Store.ListRunnerJoins(ctx)
	if err != nil {
		return nil, err
	}
	out := make([]PendingRunner, 0, len(js))
	for _, j := range js {
		out = append(out, PendingRunner{Name: j.Name, Users: j.Users, CreatedBy: j.CreatedBy, ExpiresAt: j.ExpiresAt})
	}
	return out, nil
}

// CancelRunnerInvite makes an invitation's join command stop working.
func (s *Service) CancelRunnerInvite(ctx context.Context, actor *store.User, name string) error {
	if err := authz.Can(actor, authz.RunnerManage, authz.Resource{}); err != nil {
		return err
	}
	if err := s.Store.DeleteRunnerJoin(ctx, name); err != nil {
		return err
	}
	s.Audit.Record(ctx, actor.ID, "runner.invite_cancel", "runner", name, nil)
	return nil
}

func (s *Service) checkUsers(ctx context.Context, users []string) ([]string, error) {
	out := []string{}
	for _, u := range users {
		if u == "" || slices.Contains(out, u) {
			continue
		}
		if _, err := s.Store.GetUser(ctx, u); err != nil {
			return nil, invalid("there is no user %s", u)
		}
		out = append(out, u)
	}
	slices.Sort(out)
	return out, nil
}

// JoinReq is what a machine sends to join as a runner.
type JoinReq struct {
	Token string `json:"token"`
	// Addr is where cotd reaches it: a tailnet or loopback address and
	// port. Empty: the runner connects to cotd instead (remote.TunnelPath).
	Addr string      `json:"addr"`
	Info runner.Info `json:"info"`
}

// JoinResult is what a joined runner keeps.
type JoinResult struct {
	ID     string `json:"id"`
	Name   string `json:"name"`
	Secret string `json:"secret"`
}

var tailnetPrefixes = []netip.Prefix{netip.MustParsePrefix("100.64.0.0/10"), netip.MustParsePrefix("fd7a:115c:a1e0::/48")}

// checkRunnerAddr accepts only addresses where the secret travels inside
// WireGuard or stays on this machine.
func checkRunnerAddr(addr string) error {
	host, port, err := net.SplitHostPort(addr)
	if err != nil || port == "" {
		return invalid("the runner's address must be an IP address and port, such as 100.101.102.103:7790")
	}
	ip, err := netip.ParseAddr(host)
	if err != nil {
		return invalid("the runner's address must be an IP address, not %q: use its Tailscale address (tailscale ip -4)", host)
	}
	if ip.IsLoopback() {
		return nil
	}
	for _, p := range tailnetPrefixes {
		if p.Contains(ip.Unmap()) {
			return nil
		}
	}
	return invalid("%s is not a Tailscale address: cotd talks to runners only over the tailnet (tailscale ip -4)", host)
}

// JoinRunner turns an invitation into a runner. It needs no user: the token
// is the proof.
func (s *Service) JoinRunner(ctx context.Context, req JoinReq) (*JoinResult, error) {
	if req.Addr != "" {
		if err := checkRunnerAddr(req.Addr); err != nil {
			return nil, err
		}
	}
	j, err := s.Store.TakeRunnerJoin(ctx, tokenHash(req.Token))
	if errors.Is(err, store.ErrNotFound) {
		return nil, fmt.Errorf("%w: the join token is wrong, used or expired; an admin can make a new one with Add runner", authz.ErrDenied)
	}
	if err != nil {
		return nil, err
	}
	id := ident.Random(6)
	secret := randomToken()
	sealed, err := s.Secrets.Seal(runnerLabel(id), secret)
	if err != nil {
		return nil, fmt.Errorf("cotd cannot keep the runner's secret: %w", err)
	}
	labels, _ := json.Marshal(req.Info.Labels)
	r := &store.Runner{ID: id, Name: j.Name, Driver: req.Info.Driver, OS: req.Info.OS, Arch: req.Info.Arch, LabelsJSON: string(labels),
		Status: store.RunnerOffline, Capacity: "{}", Addr: req.Addr, Secret: sealed, Users: j.Users}
	if err := s.Store.AddRemoteRunner(ctx, r); err != nil {
		return nil, err
	}
	s.connectRunner(r, secret)
	s.Audit.Record(ctx, j.CreatedBy, "runner.join", "runner", j.Name, map[string]any{"addr": req.Addr, "id": id})
	return &JoinResult{ID: id, Name: j.Name, Secret: secret}, nil
}

func runnerLabel(id string) string { return "runner:" + id }

// RemoveRunner forgets a remote runner. While it is online its environments
// must be deleted first, so that nothing is left on the machine; once it is
// offline, for a machine that is gone, Cot forgets them with it.
func (s *Service) RemoveRunner(ctx context.Context, actor *store.User, name string) error {
	if err := authz.Can(actor, authz.RunnerManage, authz.Resource{}); err != nil {
		return err
	}
	r, err := s.Store.GetRunner(ctx, name)
	if err != nil {
		return err
	}
	if r.Mode != store.RunnerRemote {
		return invalid("%s is this machine's own runner", r.Name)
	}
	envs, err := s.Store.ListEnvironments(ctx)
	if err != nil {
		return err
	}
	var on []string
	for _, t := range envs {
		if t.OriginRunnerID == r.ID {
			on = append(on, t.Name)
		}
	}
	if len(on) > 0 && r.Status == store.RunnerOnline {
		return invalid("environments %v are on %s; delete them first", on, r.Name)
	}
	if err := s.Store.DeleteRunner(ctx, r.ID); err != nil {
		return err
	}
	s.disconnectRunner(r.ID)
	s.Audit.Record(ctx, actor.ID, "runner.remove", "runner", r.Name, map[string]any{"forgotten_environments": on})
	return nil
}

// SetRunnerUsers changes who may use a runner; nobody listed is everyone.
func (s *Service) SetRunnerUsers(ctx context.Context, actor *store.User, name string, users []string) (*store.Runner, error) {
	if err := authz.Can(actor, authz.RunnerManage, authz.Resource{}); err != nil {
		return nil, err
	}
	r, err := s.Store.GetRunner(ctx, name)
	if err != nil {
		return nil, err
	}
	if users, err = s.checkUsers(ctx, users); err != nil {
		return nil, err
	}
	if err := s.Store.SetRunnerUsers(ctx, r.ID, users); err != nil {
		return nil, err
	}
	s.Audit.Record(ctx, actor.ID, "runner.users", "runner", r.Name, map[string]any{"users": users})
	return s.Store.GetRunner(ctx, r.ID)
}

// defaultRunner is where an environment goes when its maker picks no runner:
// this machine, or without sandboxes here, the first runner open to them.
func (s *Service) defaultRunner(ctx context.Context, actor *store.User) (string, error) {
	if !s.NoSandboxes {
		return s.RunnerID, nil
	}
	rs, err := s.Store.ListRunners(ctx)
	if err != nil {
		return "", err
	}
	for _, r := range rs {
		if r.Mode == store.RunnerRemote && r.Status == store.RunnerOnline && r.Allows(actor.ID) {
			return r.ID, nil
		}
	}
	return "", invalid("this Cot server runs no sandboxes itself, and no runner open to you is online; an admin adds one under Settings → Runners")
}

// usableRunner checks that actor may start sandboxes on runner id now.
func (s *Service) usableRunner(ctx context.Context, actor *store.User, id string) (*store.Runner, error) {
	if id == "" {
		id = pool.LocalID
	}
	r, err := s.Store.GetRunner(ctx, id)
	if err != nil {
		return nil, fmt.Errorf("runner %s: %w", id, err)
	}
	if r.Mode != store.RunnerRemote && s.NoSandboxes {
		return nil, invalid("this Cot server runs no sandboxes itself; pick a runner")
	}
	if !r.Allows(actor.ID) {
		return nil, fmt.Errorf("%w: runner %s is not open to you; ask an admin", authz.ErrDenied, r.Name)
	}
	if r.Mode == store.RunnerRemote && r.Status != store.RunnerOnline {
		return nil, invalid("runner %s is offline (%s); try again when it is back", r.Name, r.Error)
	}
	return r, nil
}

// LocateRef tells the pool which runner holds an instance.
func (s *Service) LocateRef(ctx context.Context, ref string) (string, error) {
	id, err := s.Store.RunnerOfRef(ctx, ref)
	if errors.Is(err, store.ErrNotFound) {
		return pool.LocalID, nil
	}
	return id, err
}

// ---------------------------------------------------------------------------
// Connections

type runnerConns struct {
	mu     sync.Mutex
	cancel map[string]context.CancelFunc
	// tunnels of the runners that connect out, by ID
	tunnels map[string]*yamux.Session
}

func (s *Service) conns() *runnerConns {
	s.runnersOnce.Do(func() {
		s.runners = &runnerConns{cancel: map[string]context.CancelFunc{}, tunnels: map[string]*yamux.Session{}}
	})
	return s.runners
}

// TunnelRunner checks a runner that connects out to cotd. Any failure looks
// the same to the caller.
func (s *Service) TunnelRunner(ctx context.Context, id, secret string) (*store.Runner, error) {
	denied := fmt.Errorf("%w: this runner is unknown or its secret is wrong; join it again", authz.ErrDenied)
	r, err := s.Store.GetRunner(ctx, id)
	if err != nil || r.ID != id || r.Mode != store.RunnerRemote || r.Addr != "" {
		return nil, denied
	}
	want, err := s.Secrets.Open(runnerLabel(r.ID), r.Secret)
	if err != nil || subtle.ConstantTimeCompare([]byte(want), []byte(secret)) != 1 {
		return nil, denied
	}
	return r, nil
}

// UseTunnel makes sess the way to reach runner id, replacing an older one,
// until it closes.
func (s *Service) UseTunnel(r *store.Runner, sess *yamux.Session) {
	cs := s.conns()
	cs.mu.Lock()
	old := cs.tunnels[r.ID]
	cs.tunnels[r.ID] = sess
	cs.mu.Unlock()
	if old != nil {
		_ = old.Close()
	}
	s.Log.Info("runner connected", "runner", r.Name, "from", sess.RemoteAddr())
	go func() {
		ctx := context.Background()
		s.CheckRunners(ctx)
		<-sess.CloseChan()
		cs.mu.Lock()
		if cs.tunnels[r.ID] == sess {
			delete(cs.tunnels, r.ID)
		}
		cs.mu.Unlock()
		s.Log.Info("runner disconnected", "runner", r.Name)
		s.CheckRunners(ctx)
	}()
}

// tunnelDial opens a stream to a runner that connects out.
func (s *Service) tunnelDial(id, name string) remote.Dialer {
	return func(ctx context.Context, _, _ string) (net.Conn, error) {
		cs := s.conns()
		cs.mu.Lock()
		sess := cs.tunnels[id]
		cs.mu.Unlock()
		if sess == nil {
			return nil, fmt.Errorf("runner %s is not connected: check that cot-runner runs there (systemctl status cot-runner) and reaches this server", name)
		}
		return sess.Open()
	}
}

// ConnectRunners connects to every remote runner; call it at startup.
func (s *Service) ConnectRunners(ctx context.Context) error {
	if s.Pool == nil {
		return nil
	}
	rs, err := s.Store.ListRunners(ctx)
	if err != nil {
		return err
	}
	for _, r := range rs {
		if r.Mode != store.RunnerRemote {
			continue
		}
		secret, err := s.Secrets.Open(runnerLabel(r.ID), r.Secret)
		if err != nil {
			r.Status, r.Error = store.RunnerOffline, "cotd cannot read its secret: "+err.Error()
			_ = s.Store.SetRunnerHealth(ctx, r)
			continue
		}
		s.connectRunner(r, secret)
	}
	s.CheckRunners(ctx)
	return nil
}

func (s *Service) connectRunner(r *store.Runner, secret string) {
	if s.Pool == nil {
		return
	}
	addr, dial := r.Addr, s.RunnerDial
	if addr == "" {
		// The host name is only for HTTP; streams go through the tunnel.
		addr, dial = "runner", s.tunnelDial(r.ID, r.Name)
	}
	c := remote.NewClient(r.Name, addr, secret, dial)
	s.Pool.Set(r.ID, c)
	cs := s.conns()
	cs.mu.Lock()
	if stop := cs.cancel[r.ID]; stop != nil {
		stop()
	}
	ctx, cancel := context.WithCancel(context.Background())
	cs.cancel[r.ID] = cancel
	cs.mu.Unlock()
	// What the runner reports on its own, such as blocked hosts.
	go func() {
		lastBoot := ""
		for ctx.Err() == nil {
			err := c.Events(ctx, func(ev remote.Event) {
				switch ev.Type {
				case "egress_denied":
					s.EgressDenied(ev.Ref, ev.Host)
				case "hello":
					// A runner that restarted forgot its sandboxes' secrets.
					if lastBoot != "" && ev.Boot != lastBoot {
						s.RestoreSecrets(context.WithoutCancel(ctx), r.ID)
					}
					lastBoot = ev.Boot
				}
			})
			if ctx.Err() == nil {
				s.Log.Debug("runner events", "runner", r.Name, "err", err)
				select {
				case <-ctx.Done():
				case <-time.After(10 * time.Second):
				}
			}
		}
	}()
}

func (s *Service) disconnectRunner(id string) {
	if s.Pool != nil {
		s.Pool.Remove(id)
	}
	cs := s.conns()
	cs.mu.Lock()
	defer cs.mu.Unlock()
	if t := cs.tunnels[id]; t != nil {
		_ = t.Close()
		delete(cs.tunnels, id)
	}
	if stop := cs.cancel[id]; stop != nil {
		stop()
		delete(cs.cancel, id)
	}
}

// CheckRunners asks every remote runner how it is and records the answer.
func (s *Service) CheckRunners(ctx context.Context) {
	if s.Pool == nil {
		return
	}
	rs, err := s.Store.ListRunners(ctx)
	if err != nil {
		return
	}
	for _, r := range rs {
		if r.Mode != store.RunnerRemote {
			continue
		}
		was := r.Status
		r.Status, r.Error = store.RunnerOffline, ""
		if c, err := s.Pool.Get(r.ID); err != nil {
			r.Error = "not connected"
		} else {
			cctx, cancel := context.WithTimeout(ctx, 10*time.Second)
			info, err := c.Capabilities(cctx)
			cancel()
			if err != nil {
				r.Error = err.Error()
			} else {
				labels, _ := json.Marshal(info.Labels)
				capacity, _ := json.Marshal(map[string]any{"pool_used": info.PoolUsed, "pool_total": info.PoolTotal, "preflight": info.Preflight})
				r.Status, r.Driver, r.OS, r.Arch, r.LabelsJSON, r.Capacity = store.RunnerOnline, info.Driver, info.OS, info.Arch, string(labels), string(capacity)
			}
		}
		if err := s.Store.SetRunnerHealth(ctx, r); err != nil {
			s.Log.Warn("runner health", "runner", r.Name, "err", err)
		}
		if was != r.Status {
			s.Log.Info("runner "+r.Status, "runner", r.Name, "err", r.Error)
			if r.Status == store.RunnerOnline {
				s.RestoreSecrets(ctx, r.ID)
			}
		}
	}
}
