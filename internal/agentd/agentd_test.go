package agentd

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/tuanna-hsp/cot/internal/acp"
	"github.com/tuanna-hsp/cot/internal/acp/echo"
	"github.com/tuanna-hsp/cot/internal/proto"
)

// The test binary doubles as the echo harness.
func TestMain(m *testing.M) {
	if os.Getenv("COT_TEST_ECHO") == "1" {
		if err := echo.Serve(os.Stdin, os.Stdout, time.Millisecond); err != nil {
			os.Exit(1)
		}
		os.Exit(0)
	}
	if os.Getenv("COT_TEST_KEY_AGENT") == "1" {
		keyAgent()
	}
	os.Exit(m.Run())
}

// keyAgent is an agent that opens sessions only after it was told to use its key.
func keyAgent() {
	authed := false
	conn := acp.NewConn(os.Stdin, os.Stdout, func(_ context.Context, method string, params json.RawMessage) (any, error) {
		switch method {
		case "initialize":
			return map[string]any{"protocolVersion": acp.ProtocolVersion, "agentCapabilities": map[string]any{"loadSession": true}}, nil
		case "authenticate":
			authed = strings.Contains(string(params), `"methodId":"the-key"`)
			return map[string]any{}, nil
		}
		if !authed {
			return nil, &acp.Error{Code: acp.CodeAuthRequired, Message: "Authentication required"}
		}
		return map[string]any{"sessionId": "new"}, nil
	})
	<-conn.Done()
	os.Exit(0)
}

func TestKeyIsUsedWhenAskedFor(t *testing.T) {
	mgr, err := NewManager(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	ts := httptest.NewServer((&Server{Manager: mgr, Token: token}).Handler())
	defer ts.Close()
	c := client{t, ts.URL}
	exe, _ := os.Executable()
	start := func(id, method, resume string) proto.Event {
		c.do("POST", "/v1/sessions", proto.StartSessionReq{
			ID: id, Harness: "x", Command: []string{exe}, Cwd: t.TempDir(), UID: uint32(os.Getuid()),
			Env: map[string]string{"COT_TEST_KEY_AGENT": "1"}, AuthMethod: method, ProviderSessionID: resume,
		}, 201)
		evs := stream(t, ts.URL, id, 0, func(e proto.Event) bool {
			return e.Kind == proto.KindSessionStarted || e.Kind == proto.KindSystemNotice
		})
		return evs[len(evs)-1]
	}
	if ev := start("without", "", ""); ev.Kind != proto.KindSystemNotice || !strings.Contains(string(ev.Payload), "needs credentials") {
		t.Fatalf("without a key: %s %s", ev.Kind, ev.Payload)
	}
	if ev := start("with", "the-key", ""); ev.Kind != proto.KindSessionStarted {
		t.Fatalf("with a key: %s %s", ev.Kind, ev.Payload)
	}
	if ev := start("resumed", "the-key", "old"); !strings.Contains(string(ev.Payload), `"old"`) {
		t.Fatalf("the conversation was not resumed: %s %s", ev.Kind, ev.Payload)
	}
}

const token = "secret-token"

type client struct {
	t   *testing.T
	url string
}

func (c client) do(method, path string, body any, wantCode int) []byte {
	c.t.Helper()
	var buf bytes.Buffer
	if body != nil {
		_ = json.NewEncoder(&buf).Encode(body)
	}
	req, _ := http.NewRequest(method, c.url+path, &buf)
	req.Header.Set("Authorization", "Bearer "+token)
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		c.t.Fatal(err)
	}
	defer res.Body.Close()
	var out bytes.Buffer
	_, _ = out.ReadFrom(res.Body)
	if res.StatusCode != wantCode {
		c.t.Fatalf("%s %s: got %d want %d: %s", method, path, res.StatusCode, wantCode, out.String())
	}
	return out.Bytes()
}

// stream reads events until pred returns true.
func stream(t *testing.T, url, id string, after int64, pred func(proto.Event) bool) []proto.Event {
	t.Helper()
	req, _ := http.NewRequest("GET", url+"/v1/sessions/"+id+"/events?after="+itoa(after), nil)
	req.Header.Set("Authorization", "Bearer "+token)
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	done := make(chan []proto.Event, 1)
	go func() {
		var evs []proto.Event
		sc := bufio.NewScanner(res.Body)
		for sc.Scan() {
			if len(bytes.TrimSpace(sc.Bytes())) == 0 {
				continue
			}
			var ev proto.Event
			if err := json.Unmarshal(sc.Bytes(), &ev); err != nil {
				t.Errorf("bad event: %v", err)
				break
			}
			evs = append(evs, ev)
			if pred(ev) {
				break
			}
		}
		done <- evs
	}()
	select {
	case evs := <-done:
		return evs
	case <-time.After(15 * time.Second):
		t.Fatal("timed out waiting for events")
		return nil
	}
}

func itoa(n int64) string { b, _ := json.Marshal(n); return string(b) }

func kinds(evs []proto.Event) string {
	var k []string
	for _, e := range evs {
		k = append(k, e.Kind)
	}
	return strings.Join(k, " ")
}

func TestEchoSession(t *testing.T) {
	dir := t.TempDir()
	cwd := t.TempDir()
	mgr, err := NewManager(dir)
	if err != nil {
		t.Fatal(err)
	}
	ts := httptest.NewServer((&Server{Manager: mgr, Token: token}).Handler())
	defer ts.Close()
	c := client{t, ts.URL}

	// Token is enforced.
	res, _ := http.Get(ts.URL + "/v1/sessions")
	if res.StatusCode != 401 {
		t.Fatalf("no token: %d", res.StatusCode)
	}

	exe, _ := os.Executable()
	c.do("POST", "/v1/sessions", proto.StartSessionReq{
		ID: "s1", Harness: "echo", Command: []string{exe}, Cwd: cwd, UID: uint32(os.Getuid()),
		Env: map[string]string{"COT_TEST_ECHO": "1"},
	}, 201)
	evs := stream(t, ts.URL, "s1", 0, func(e proto.Event) bool { return e.Kind == proto.KindSessionStarted })
	var started proto.SessionStartedPayload
	_ = json.Unmarshal(evs[len(evs)-1].Payload, &started)
	if started.ProviderSessionID == "" || len(started.Modes) == 0 {
		t.Fatalf("session.started: %+v", started)
	}
	last := evs[len(evs)-1].Seq

	// Turn 1: permission request, allow it.
	c.do("POST", "/v1/sessions/s1/prompt", proto.PromptReq{Text: "hello"}, 204)
	c.do("POST", "/v1/sessions/s1/prompt", proto.PromptReq{Text: "again"}, 409) // busy
	evs = stream(t, ts.URL, "s1", last, func(e proto.Event) bool { return e.Kind == proto.KindPermissionReq })
	var perm proto.PermissionRequestedPayload
	_ = json.Unmarshal(evs[len(evs)-1].Payload, &perm)
	if len(perm.Options) == 0 || perm.Tool.Kind != "edit" {
		t.Fatalf("permission: %+v", perm)
	}
	last = evs[len(evs)-1].Seq
	// Answer once the stream is open: deltas sent before that are not repeated.
	evs = stream(t, ts.URL, "s1", last-1, func(e proto.Event) bool {
		if e.Kind == proto.KindPermissionReq {
			c.do("POST", "/v1/sessions/s1/permission", proto.PermissionReq{RequestID: perm.RequestID, OptionID: perm.Options[0].OptionID}, 204)
		}
		return e.Kind == proto.KindTurnCompleted
	})
	k := kinds(evs)
	for _, want := range []string{proto.KindPermissionRes, proto.KindToolUpdate, proto.KindAgentDelta, proto.KindAgentMessage, proto.KindTurnCompleted} {
		if !strings.Contains(k, want) {
			t.Fatalf("turn 1 events missing %s: %s", want, k)
		}
	}
	// Deltas concatenate to the durable message, in order.
	var deltas, msg strings.Builder
	for _, e := range evs {
		var p proto.TextPayload
		_ = json.Unmarshal(e.Payload, &p)
		switch e.Kind {
		case proto.KindAgentDelta:
			deltas.WriteString(p.Text)
		case proto.KindAgentMessage:
			msg.WriteString(p.Text)
		}
	}
	if deltas.String() != msg.String() || msg.Len() == 0 {
		t.Fatalf("deltas %q != message %q", deltas.String(), msg.String())
	}
	if _, err := os.Stat(cwd + "/echo-1.txt"); err != nil {
		t.Fatalf("echo edit not applied: %v", err)
	}
	last = evs[len(evs)-1].Seq

	// Ack compacts; a reconnect from 0 only sees unacked events.
	c.do("POST", "/v1/sessions/s1/ack", proto.AckReq{Seq: last}, 204)

	// Turn 2: cancel while waiting for permission.
	c.do("POST", "/v1/sessions/s1/prompt", proto.PromptReq{Text: "two"}, 204)
	evs = stream(t, ts.URL, "s1", 0, func(e proto.Event) bool { return e.Kind == proto.KindPermissionReq })
	if evs[0].Seq != last+1 {
		t.Fatalf("after ack, first event seq %d want %d", evs[0].Seq, last+1)
	}
	c.do("POST", "/v1/sessions/s1/cancel", nil, 204)
	evs = stream(t, ts.URL, "s1", evs[len(evs)-1].Seq, func(e proto.Event) bool {
		return e.Kind == proto.KindTurnCompleted || e.Kind == proto.KindTurnFailed
	})
	var turn proto.TurnPayload
	_ = json.Unmarshal(evs[len(evs)-1].Payload, &turn)
	if turn.StopReason != "cancelled" {
		t.Fatalf("cancel: %s %+v", kinds(evs), turn)
	}

	// Mode switch to yolo: no permission request.
	c.do("POST", "/v1/sessions/s1/mode", proto.ModeReq{ModeID: "yolo"}, 204)
	last = evs[len(evs)-1].Seq
	c.do("POST", "/v1/sessions/s1/prompt", proto.PromptReq{Text: "please run"}, 204)
	evs = stream(t, ts.URL, "s1", last, func(e proto.Event) bool { return e.Kind == proto.KindTurnCompleted })
	if strings.Contains(kinds(evs), proto.KindPermissionReq) {
		t.Fatalf("yolo asked for permission: %s", kinds(evs))
	}

	// Stop; a new manager on the same dir recovers the unacked outbox.
	c.do("POST", "/v1/sessions/s1/stop", nil, 204)
	evs = stream(t, ts.URL, "s1", 0, func(e proto.Event) bool { return e.Kind == proto.KindSessionEnded })
	end := evs[len(evs)-1].Seq
	mgr2, err := NewManager(dir)
	if err != nil {
		t.Fatal(err)
	}
	s, err := mgr2.Get("s1")
	if err != nil {
		t.Fatal(err)
	}
	if info := s.Info(); info.LastSeq != end || info.State != StateEnded {
		t.Fatalf("recovered: %+v want last %d", info, end)
	}
	if err := mgr2.Ack("s1", end); err != nil {
		t.Fatal(err)
	}
	if _, err := mgr2.Get("s1"); err != ErrNotFound {
		t.Fatalf("drained session kept: %v", err)
	}
	if files, _ := os.ReadDir(dir); len(files) != 0 {
		t.Fatalf("outbox files left: %v", files)
	}
}

func TestBadCommand(t *testing.T) {
	mgr, _ := NewManager("")
	s, err := mgr.Start(proto.StartSessionReq{ID: "x", Command: []string{"/nonexistent"}, UID: uint32(os.Getuid())})
	if err != nil {
		t.Fatal(err)
	}
	if s.Info().State != StateEnded {
		t.Fatalf("state %s", s.Info().State)
	}
}

// The agent may end the turn as soon as it hears of the cancel. The session must
// not go back to running after that: it would refuse every later message.
func TestCancelWhileWaitingLeavesSessionIdle(t *testing.T) {
	mgr, err := NewManager(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	ts := httptest.NewServer((&Server{Manager: mgr, Token: token}).Handler())
	defer ts.Close()
	c := client{t, ts.URL}
	exe, _ := os.Executable()
	c.do("POST", "/v1/sessions", proto.StartSessionReq{
		ID: "s1", Harness: "echo", Command: []string{exe}, Cwd: t.TempDir(), UID: uint32(os.Getuid()),
		Env: map[string]string{"COT_TEST_ECHO": "1"},
	}, 201)
	evs := stream(t, ts.URL, "s1", 0, func(e proto.Event) bool { return e.Kind == proto.KindSessionStarted })
	last := evs[len(evs)-1].Seq
	for range 200 {
		c.do("POST", "/v1/sessions/s1/prompt", proto.PromptReq{Text: "go"}, 204)
		evs = stream(t, ts.URL, "s1", last, func(e proto.Event) bool { return e.Kind == proto.KindPermissionReq })
		last = evs[len(evs)-1].Seq
		c.do("POST", "/v1/sessions/s1/cancel", nil, 204)
		evs = stream(t, ts.URL, "s1", last, func(e proto.Event) bool { return e.Kind == proto.KindTurnCompleted })
		last = evs[len(evs)-1].Seq
		if !strings.Contains(kinds(evs), proto.KindPermissionRes) {
			t.Fatalf("the turn ended before its permission request: %s", kinds(evs))
		}
	}
}
