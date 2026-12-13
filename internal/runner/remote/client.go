package remote

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"sync"
	"syscall"
	"time"

	"github.com/tuanna-hsp/cot/internal/egress"
	"github.com/tuanna-hsp/cot/internal/harness"
	"github.com/tuanna-hsp/cot/internal/runner"
)

// Client is a runner on another machine.
type Client struct {
	Name   string // for errors
	Addr   string // host:port on the tailnet
	Secret string
	dial   Dialer
	hc     *http.Client
}

var _ runner.Runner = (*Client)(nil)

// NewClient connects to the runner at addr.
// Dialer connects to a runner; cotd passes one that goes through its own
// tailnet node.
type Dialer func(ctx context.Context, network, addr string) (net.Conn, error)

// NewClient calls the runner at addr. A nil dial uses the host's network.
func NewClient(name, addr, secret string, dial Dialer) *Client {
	if dial == nil {
		dial = (&net.Dialer{Timeout: 10 * time.Second, KeepAlive: 30 * time.Second}).DialContext
	}
	return &Client{Name: name, Addr: addr, Secret: secret, dial: dial, hc: &http.Client{
		Transport: &http.Transport{
			DialContext:         dial,
			MaxIdleConnsPerHost: 8,
			IdleConnTimeout:     90 * time.Second,
		},
	}}
}

func (c *Client) url(path string) string { return "http://" + c.Addr + path }

func (c *Client) unreachable(err error) error {
	why := "check that the machine is on, in the tailnet, and running cot-runner (systemctl status cot-runner)"
	var ue *url.Error
	if errors.As(err, &ue) {
		err = ue.Err // the URL says nothing to the reader
	}
	if errors.Is(err, syscall.ECONNREFUSED) {
		why = "nothing listens at " + c.Addr + "; start cot-runner there (systemctl start cot-runner)"
	}
	return fmt.Errorf("cannot reach runner %s: %s: %w", c.Name, why, err)
}

// call runs method with args and decodes its results into outs.
func (c *Client) call(ctx context.Context, method string, outs []any, args ...any) error {
	for i, a := range args {
		if hs, ok := a.([]harness.Harness); ok {
			ids := make([]map[string]string, 0, len(hs))
			for _, h := range hs {
				ids = append(ids, map[string]string{"id": h.ID})
			}
			args[i] = ids
		}
	}
	if args == nil {
		args = []any{}
	}
	body, err := json.Marshal(args)
	if err != nil {
		return err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.url("/v1/call/"+method), bytes.NewReader(body))
	if err != nil {
		return err
	}
	req.Header.Set("Authorization", "Bearer "+c.Secret)
	req.Header.Set("Content-Type", "application/json")
	resp, err := c.hc.Do(req)
	if err != nil {
		return c.unreachable(err)
	}
	defer resp.Body.Close()
	return c.decode(resp, outs)
}

func (c *Client) decode(resp *http.Response, outs []any) error {
	switch resp.StatusCode {
	case http.StatusOK:
	case http.StatusConflict:
		var e errorBody
		if err := json.NewDecoder(resp.Body).Decode(&e); err != nil {
			return fmt.Errorf("runner %s: %w", c.Name, err)
		}
		switch e.Kind {
		case "scan":
			if e.Scan != nil {
				return e.Scan
			}
		case "not_found":
			return fmt.Errorf("%w: %s", runner.ErrNotFound, e.Error)
		case "not_exist":
			return fmt.Errorf("%w: %s", os.ErrNotExist, e.Error)
		}
		return errors.New(e.Error)
	case http.StatusUnauthorized:
		return fmt.Errorf("runner %s refused cotd's secret: remove it and join it again", c.Name)
	default:
		b, _ := io.ReadAll(io.LimitReader(resp.Body, 4096))
		return fmt.Errorf("runner %s: %s: %s", c.Name, resp.Status, bytes.TrimSpace(b))
	}
	var raw []json.RawMessage
	if err := json.NewDecoder(resp.Body).Decode(&raw); err != nil {
		return fmt.Errorf("runner %s: %w", c.Name, err)
	}
	if len(raw) != len(outs) {
		return fmt.Errorf("runner %s: %d results, want %d", c.Name, len(raw), len(outs))
	}
	for i, o := range outs {
		if err := json.Unmarshal(raw[i], o); err != nil {
			return fmt.Errorf("runner %s: %w", c.Name, err)
		}
	}
	return nil
}

func (c *Client) Preflight(ctx context.Context) (runner.PreflightReport, error) {
	var r runner.PreflightReport
	return r, c.call(ctx, "Preflight", []any{&r})
}

func (c *Client) Capabilities(ctx context.Context) (runner.Info, error) {
	var r runner.Info
	return r, c.call(ctx, "Capabilities", []any{&r})
}

func (c *Client) EnsureNetworkPolicy(ctx context.Context) error {
	return c.call(ctx, "EnsureNetworkPolicy", nil)
}

func (c *Client) ListInstances(ctx context.Context) ([]runner.InstanceState, error) {
	var r []runner.InstanceState
	return r, c.call(ctx, "ListInstances", []any{&r})
}

func (c *Client) CreateEnvironment(ctx context.Context, req runner.CreateEnvironmentReq) error {
	return c.call(ctx, "CreateEnvironment", nil, req)
}

func (c *Client) Start(ctx context.Context, ref string) error {
	return c.call(ctx, "Start", nil, ref)
}

func (c *Client) Stop(ctx context.Context, ref string) error {
	return c.call(ctx, "Stop", nil, ref)
}

func (c *Client) Delete(ctx context.Context, ref string) error {
	return c.call(ctx, "Delete", nil, ref)
}

func (c *Client) Snapshot(ctx context.Context, req runner.SnapshotReq) (runner.SnapshotResult, error) {
	var r runner.SnapshotResult
	return r, c.call(ctx, "Snapshot", []any{&r}, req)
}

func (c *Client) DeleteSnapshot(ctx context.Context, environmentRef, label string) error {
	return c.call(ctx, "DeleteSnapshot", nil, environmentRef, label)
}

func (c *Client) Clone(ctx context.Context, req runner.CloneReq) (runner.CloneResult, error) {
	var r runner.CloneResult
	return r, c.call(ctx, "Clone", []any{&r}, req)
}

func (c *Client) StartSandbox(ctx context.Context, ref, owner string, creds []harness.Harness) error {
	return c.call(ctx, "StartSandbox", nil, ref, owner, creds)
}

func (c *Client) SetSecrets(ctx context.Context, ref string, secrets []egress.Secret) error {
	return c.call(ctx, "SetSecrets", nil, ref, secrets)
}

func (c *Client) SetEgress(ctx context.Context, ref string, p egress.Policy) error {
	return c.call(ctx, "SetEgress", nil, ref, p)
}

func (c *Client) StopSandbox(ctx context.Context, ref, owner string, creds []harness.Harness) error {
	return c.call(ctx, "StopSandbox", nil, ref, owner, creds)
}

func (c *Client) AttachCredentials(ctx context.Context, ref, owner string, creds []harness.Harness) error {
	return c.call(ctx, "AttachCredentials", nil, ref, owner, creds)
}

func (c *Client) DetachCredentials(ctx context.Context, ref string) error {
	return c.call(ctx, "DetachCredentials", nil, ref)
}

func (c *Client) WriteVaultFile(ctx context.Context, owner, harnessID, name string, data []byte) error {
	return c.call(ctx, "WriteVaultFile", nil, owner, harnessID, name, data)
}

func (c *Client) ReadVaultFile(ctx context.Context, owner, harnessID, name string) ([]byte, error) {
	var r []byte
	return r, c.call(ctx, "ReadVaultFile", []any{&r}, owner, harnessID, name)
}

func (c *Client) HasVaultFile(ctx context.Context, owner, harnessID, name string) bool {
	var r bool
	return c.call(ctx, "HasVaultFile", []any{&r}, owner, harnessID, name) == nil && r
}

func (c *Client) RemoveVaultHarness(ctx context.Context, owner, harnessID string) error {
	return c.call(ctx, "RemoveVaultHarness", nil, owner, harnessID)
}

func (c *Client) ExportVault(ctx context.Context, owner, harnessID string, names []string) (map[string][]byte, error) {
	var r map[string][]byte
	return r, c.call(ctx, "ExportVault", []any{&r}, owner, harnessID, names)
}

func (c *Client) ImportVault(ctx context.Context, owner, harnessID string, files map[string][]byte) error {
	return c.call(ctx, "ImportVault", nil, owner, harnessID, files)
}

func (c *Client) WipeUserVault(ctx context.Context, owner string) error {
	return c.call(ctx, "WipeUserVault", nil, owner)
}

func (c *Client) Exec(ctx context.Context, ref string, req runner.ExecReq) (runner.ExecResult, error) {
	var r runner.ExecResult
	return r, c.call(ctx, "Exec", []any{&r}, ref, req)
}

// dialUpgrade sends an upgrade request and returns the stream after it.
func (c *Client) dialUpgrade(ctx context.Context, path string, header http.Header) (net.Conn, *bufio.Reader, error) {
	dctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	conn, err := c.dial(dctx, "tcp", c.Addr)
	cancel()
	if err != nil {
		return nil, nil, c.unreachable(err)
	}
	req, _ := http.NewRequest(http.MethodPost, c.url(path), nil)
	for k, v := range header {
		req.Header[k] = v
	}
	req.Header.Set("Authorization", "Bearer "+c.Secret)
	req.Header.Set("Connection", "Upgrade")
	req.Header.Set("Upgrade", "cot-stream")
	if err := req.Write(conn); err != nil {
		conn.Close()
		return nil, nil, c.unreachable(err)
	}
	br := bufio.NewReader(conn)
	resp, err := http.ReadResponse(br, req)
	if err != nil {
		conn.Close()
		return nil, nil, c.unreachable(err)
	}
	if resp.StatusCode != http.StatusSwitchingProtocols {
		defer conn.Close()
		defer resp.Body.Close()
		return nil, nil, c.decode(resp, nil)
	}
	return conn, br, nil
}

func (c *Client) Attach(ctx context.Context, ref string, req runner.AttachReq, stream io.ReadWriter) (int, error) {
	h, err := json.Marshal(attachHeader{Ref: ref, Req: req})
	if err != nil {
		return -1, err
	}
	conn, br, err := c.dialUpgrade(ctx, "/v1/attach", http.Header{"X-Cot-Attach": {string(h)}})
	if err != nil {
		return -1, err
	}
	defer conn.Close()
	stop := context.AfterFunc(ctx, func() { conn.Close() })
	defer stop()

	var wmu sync.Mutex
	send := func(typ byte, p []byte) error {
		wmu.Lock()
		defer wmu.Unlock()
		return writeFrame(conn, typ, p)
	}
	done := make(chan struct{})
	defer close(done)
	go func() {
		buf := make([]byte, 32<<10)
		for {
			n, err := stream.Read(buf)
			if n > 0 && send(frameData, buf[:n]) != nil {
				return
			}
			if err != nil {
				return
			}
		}
	}()
	if req.Resize != nil {
		go func() {
			for {
				select {
				case <-done:
					return
				case ws, ok := <-req.Resize:
					if !ok {
						return
					}
					b, _ := json.Marshal(ws)
					if send(frameResize, b) != nil {
						return
					}
				}
			}
		}()
	}
	for {
		typ, p, err := readFrame(br)
		if err != nil {
			if ctx.Err() != nil {
				return -1, ctx.Err()
			}
			return -1, fmt.Errorf("runner %s: the terminal connection ended: %w", c.Name, err)
		}
		switch typ {
		case frameData:
			if _, err := stream.Write(p); err != nil {
				return -1, err
			}
		case frameExit:
			var ex exitFrame
			if err := json.Unmarshal(p, &ex); err != nil {
				return -1, err
			}
			if ex.Error != "" {
				return ex.Code, errors.New(ex.Error)
			}
			return ex.Code, nil
		}
	}
}

func (c *Client) DialAgent(ctx context.Context, ref string) (net.Conn, error) {
	conn, br, err := c.dialUpgrade(ctx, "/v1/agent?ref="+ref, nil)
	if err != nil {
		return nil, err
	}
	return &bufferedConn{Conn: conn, r: br}, nil
}

// bufferedConn reads what the upgrade response left in its reader first.
type bufferedConn struct {
	net.Conn
	r *bufio.Reader
}

func (b *bufferedConn) Read(p []byte) (int, error) { return b.r.Read(p) }

// Events calls fn with each event the runner reports until ctx ends or the
// connection breaks.
func (c *Client) Events(ctx context.Context, fn func(Event)) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, c.url("/v1/events"), nil)
	if err != nil {
		return err
	}
	req.Header.Set("Authorization", "Bearer "+c.Secret)
	resp, err := c.hc.Do(req)
	if err != nil {
		return c.unreachable(err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return c.decode(resp, nil)
	}
	dec := json.NewDecoder(resp.Body)
	for {
		var ev Event
		if err := dec.Decode(&ev); err != nil {
			return err
		}
		if ev.Type != "ping" {
			fn(ev)
		}
	}
}
