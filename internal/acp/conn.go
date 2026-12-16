// Package acp implements the Agent Client Protocol transport: JSON-RPC 2.0
// messages, one per line, over a harness's stdin/stdout. Both sides can send
// requests and notifications; Conn is symmetric and used by the client
// (cot-agent driving a harness) and by the built-in echo agent.
package acp

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"sync"
	"sync/atomic"
)

// ProtocolVersion is the ACP major version spoken.
const ProtocolVersion = 1

// Error is a JSON-RPC error.
type Error struct {
	Code    int             `json:"code"`
	Message string          `json:"message"`
	Data    json.RawMessage `json:"data,omitempty"`
}

func (e *Error) Error() string {
	if len(e.Data) > 0 && string(e.Data) != "null" {
		return fmt.Sprintf("acp error %d: %s (%s)", e.Code, e.Message, e.Data)
	}
	return fmt.Sprintf("acp error %d: %s", e.Code, e.Message)
}

// Standard JSON-RPC error codes.
const (
	CodeMethodNotFound = -32601
	CodeInvalidParams  = -32602
	CodeInternal       = -32603
	// CodeAuthRequired is ACP's "authentication required".
	CodeAuthRequired = -32000
	// CodeQuotaExceeded: a plan limit ran out (the ACP quota extension).
	CodeQuotaExceeded = -32003
)

type message struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id,omitempty"`
	Method  string          `json:"method,omitempty"`
	Params  json.RawMessage `json:"params,omitempty"`
	Result  json.RawMessage `json:"result,omitempty"`
	Error   *Error          `json:"error,omitempty"`
}

// Handler serves incoming requests (return a result or error) and
// notifications (the result is ignored). It runs on its own goroutine per
// message, so it may block (e.g. waiting for a user's permission answer).
type Handler func(ctx context.Context, method string, params json.RawMessage) (any, error)

// Conn is a bidirectional JSON-RPC connection.
type Conn struct {
	w       io.Writer
	wmu     sync.Mutex
	next    atomic.Int64
	mu      sync.Mutex
	pending map[string]chan *message
	handler Handler
	done    chan struct{}
	err     error
	ctx     context.Context
	cancel  context.CancelFunc
}

// NewConn starts reading r. Call Close or let r reach EOF to stop.
func NewConn(r io.Reader, w io.Writer, h Handler) *Conn {
	ctx, cancel := context.WithCancel(context.Background())
	c := &Conn{w: w, pending: map[string]chan *message{}, handler: h, done: make(chan struct{}), ctx: ctx, cancel: cancel}
	go c.read(r)
	return c
}

// Done is closed when the peer's output ends.
func (c *Conn) Done() <-chan struct{} { return c.done }

// Err is the read error that ended the connection (nil for EOF).
func (c *Conn) Err() error {
	<-c.done
	return c.err
}

func (c *Conn) read(r io.Reader) {
	defer func() {
		c.cancel()
		c.mu.Lock()
		for id, ch := range c.pending {
			close(ch)
			delete(c.pending, id)
		}
		c.mu.Unlock()
		close(c.done)
	}()
	sc := bufio.NewScanner(r)
	sc.Buffer(make([]byte, 64*1024), 64<<20)
	for sc.Scan() {
		line := sc.Bytes()
		if len(line) == 0 {
			continue
		}
		var m message
		if err := json.Unmarshal(line, &m); err != nil {
			continue // harnesses sometimes log to stdout; skip non-JSON lines
		}
		switch {
		case m.Method != "" && len(m.ID) == 0:
			// Notifications are handled in order (session/update chunks must
			// not be reordered); handlers must return quickly.
			c.serve(&m)
		case m.Method != "":
			go c.serve(&m)
		case len(m.ID) > 0:
			c.mu.Lock()
			ch, ok := c.pending[string(m.ID)]
			delete(c.pending, string(m.ID))
			c.mu.Unlock()
			if ok {
				ch <- &m
			}
		}
	}
	if err := sc.Err(); err != nil && !errors.Is(err, io.EOF) {
		c.err = err
	}
}

func (c *Conn) serve(m *message) {
	var res any
	var err error
	if c.handler != nil {
		res, err = c.handler(c.ctx, m.Method, m.Params)
	} else {
		err = &Error{Code: CodeMethodNotFound, Message: "method not found: " + m.Method}
	}
	if len(m.ID) == 0 {
		return // notification
	}
	out := message{JSONRPC: "2.0", ID: m.ID}
	if err != nil {
		var e *Error
		if !errors.As(err, &e) {
			e = &Error{Code: CodeInternal, Message: err.Error()}
		}
		out.Error = e
	} else {
		b, merr := json.Marshal(res)
		if merr != nil {
			out.Error = &Error{Code: CodeInternal, Message: merr.Error()}
		} else {
			out.Result = b
		}
	}
	_ = c.send(&out)
}

func (c *Conn) send(m *message) error {
	b, err := json.Marshal(m)
	if err != nil {
		return err
	}
	c.wmu.Lock()
	defer c.wmu.Unlock()
	_, err = c.w.Write(append(b, '\n'))
	return err
}

// ErrClosed is returned for calls on a finished connection.
var ErrClosed = errors.New("acp: connection closed")

// Call sends a request and decodes the result into out (if non-nil).
func (c *Conn) Call(ctx context.Context, method string, params, out any) error {
	p, err := json.Marshal(params)
	if err != nil {
		return err
	}
	id := json.RawMessage(fmt.Sprint(c.next.Add(1)))
	ch := make(chan *message, 1)
	c.mu.Lock()
	select {
	case <-c.done:
		c.mu.Unlock()
		return ErrClosed
	default:
	}
	c.pending[string(id)] = ch
	c.mu.Unlock()
	if err := c.send(&message{JSONRPC: "2.0", ID: id, Method: method, Params: p}); err != nil {
		c.mu.Lock()
		delete(c.pending, string(id))
		c.mu.Unlock()
		return err
	}
	select {
	case <-ctx.Done():
		c.mu.Lock()
		delete(c.pending, string(id))
		c.mu.Unlock()
		return ctx.Err()
	case m, ok := <-ch:
		if !ok {
			return ErrClosed
		}
		if m.Error != nil {
			return m.Error
		}
		if out != nil && len(m.Result) > 0 {
			return json.Unmarshal(m.Result, out)
		}
		return nil
	}
}

// Notify sends a notification.
func (c *Conn) Notify(method string, params any) error {
	p, err := json.Marshal(params)
	if err != nil {
		return err
	}
	return c.send(&message{JSONRPC: "2.0", Method: method, Params: p})
}
