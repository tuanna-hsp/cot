package service

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/tuanna-hsp/cot/internal/proto"
	"github.com/tuanna-hsp/cot/internal/store"
)

var png = []byte("\x89PNG\r\n\x1a\n and the rest")

// userTexts returns the session's sent messages.
func userTexts(t *testing.T, e *env, id string) string {
	t.Helper()
	evs, err := e.svc.Store.ListSessionEvents(context.Background(), id, 0, 0)
	if err != nil {
		t.Fatal(err)
	}
	var out []string
	for _, ev := range evs {
		if ev.Kind == proto.KindUserMessage {
			var m userMessage
			_ = json.Unmarshal(ev.Payload, &m)
			out = append(out, m.Text)
		}
	}
	return strings.Join(out, ",")
}

func eventually(t *testing.T, what string, ok func() bool) {
	t.Helper()
	for end := time.Now().Add(10 * time.Second); time.Now().Before(end); time.Sleep(10 * time.Millisecond) {
		if ok() {
			return
		}
	}
	t.Fatalf("never: %s", what)
}

func (e *env) allow(t *testing.T, id string) {
	t.Helper()
	var req string
	eventually(t, "a pending approval", func() bool {
		evs, _ := e.svc.Store.ListSessionEvents(context.Background(), id, 0, 0)
		req = ""
		for _, ev := range evs {
			var p proto.PermissionRequestedPayload
			switch ev.Kind {
			case proto.KindPermissionReq:
				_ = json.Unmarshal(ev.Payload, &p)
				req = p.RequestID
			case proto.KindPermissionRes:
				req = ""
			}
		}
		return req != ""
	})
	if err := e.svc.ResolvePermission(context.Background(), e.alice, id, proto.PermissionReq{RequestID: req, OptionID: "allow"}); err != nil {
		t.Fatal(err)
	}
}

func TestQueue(t *testing.T) {
	e, _ := workEnv(t)
	ctx := context.Background()
	s := startEcho(t, e, e.alice, "one")
	waitStatus(t, e, s.ID, store.SessionWaiting)
	for _, m := range []string{"two", "three", "four"} {
		if err := e.svc.Prompt(ctx, e.alice, s.ID, m); err != nil {
			t.Fatal(err)
		}
	}
	q := waitStatus(t, e, s.ID, store.SessionWaiting).Queue
	if len(q) != 3 || userTexts(t, e, s.ID) != "one" {
		t.Fatalf("queue %+v, sent %s", q, userTexts(t, e, s.ID))
	}
	for what, err := range map[string]error{
		"send":   e.svc.SendQueued(ctx, e.bob, s.ID, q[0].ID),
		"remove": e.svc.RemoveQueued(ctx, e.bob, s.ID, q[0].ID),
		"rename": e.svc.RenameSession(ctx, e.bob, s.ID, "x"),
		"see":    e.svc.SeeSession(ctx, e.bob, s.ID),
	} {
		if !errors.Is(err, store.ErrNotFound) {
			t.Errorf("bob: %s: %v", what, err)
		}
	}
	if err := e.svc.RemoveQueued(ctx, e.alice, s.ID, q[1].ID); err != nil {
		t.Fatal(err)
	}
	if err := e.svc.RemoveQueued(ctx, e.alice, s.ID, q[1].ID); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("removed twice: %v", err)
	}

	// The end of a turn sends the next message.
	e.allow(t, s.ID)
	eventually(t, "the second message", func() bool { return userTexts(t, e, s.ID) == "one,two" })
	if got, _ := e.svc.GetSession(ctx, e.alice, s.ID); got.Unread {
		t.Fatal("unread while there is more to do")
	}

	// Stopping holds the rest back until it is sent by hand.
	waitStatus(t, e, s.ID, store.SessionWaiting)
	if err := e.svc.CancelTurn(ctx, e.alice, s.ID); err != nil {
		t.Fatal(err)
	}
	waitStatus(t, e, s.ID, store.SessionIdle)
	time.Sleep(100 * time.Millisecond)
	if got := waitStatus(t, e, s.ID, store.SessionIdle); len(got.Queue) != 1 || got.Unread {
		t.Fatalf("after a stop: %+v", got)
	}
	if err := e.svc.SendQueued(ctx, e.alice, s.ID, q[2].ID); err != nil {
		t.Fatal(err)
	}
	waitStatus(t, e, s.ID, store.SessionWaiting)

	// Sending now stops the turn that is running.
	_ = e.svc.Prompt(ctx, e.alice, s.ID, "five")
	_ = e.svc.Prompt(ctx, e.alice, s.ID, "six")
	q = waitStatus(t, e, s.ID, store.SessionWaiting).Queue
	if err := e.svc.SendQueued(ctx, e.alice, s.ID, q[1].ID); err != nil {
		t.Fatal(err)
	}
	eventually(t, "six before five", func() bool { return userTexts(t, e, s.ID) == "one,two,four,six" })
	e.allow(t, s.ID)
	eventually(t, "five last", func() bool { return userTexts(t, e, s.ID) == "one,two,four,six,five" })
	e.allow(t, s.ID)

	// Now it is done, until the user looks.
	eventually(t, "unread", func() bool { got, _ := e.svc.GetSession(ctx, e.alice, s.ID); return got.Unread })
	if err := e.svc.SeeSession(ctx, e.alice, s.ID); err != nil {
		t.Fatal(err)
	}
	if err := e.svc.RenameSession(ctx, e.alice, s.ID, "  A  name "); err != nil {
		t.Fatal(err)
	}
	if got, _ := e.svc.GetSession(ctx, e.alice, s.ID); got.Unread || got.Title != "A name" || len(got.Queue) != 0 {
		t.Fatalf("%+v", got)
	}
	if err := e.svc.RenameSession(ctx, e.alice, s.ID, " "); !errors.Is(err, ErrInvalid) {
		t.Fatalf("empty name: %v", err)
	}
}

func TestImages(t *testing.T) {
	e, _ := workEnv(t)
	ctx := context.Background()
	good := proto.Image{MimeType: "image/png", Data: png}
	s, err := e.svc.StartSession(ctx, e.alice, StartSessionReq{Environment: "myapp", Harness: "echo", ModeID: "yolo", Prompt: "look", Images: []proto.Image{good}})
	if err != nil {
		t.Fatal(err)
	}
	ev, _ := waitEvent(t, e.svc, e.alice, s.ID, 0, proto.KindUserMessage)
	var m userMessage
	_ = json.Unmarshal(ev.Payload, &m)
	if len(m.Images) != 1 || strings.Contains(string(ev.Payload), "PNG") {
		t.Fatalf("message: %s", ev.Payload)
	}
	if i, err := e.svc.SessionImage(ctx, e.alice, s.ID, m.Images[0]); err != nil || string(i.Data) != string(png) {
		t.Fatalf("image: %v", err)
	}
	if _, err := e.svc.SessionImage(ctx, e.bob, s.ID, m.Images[0]); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("bob sees alice's image: %v", err)
	}
	reply, _ := waitEvent(t, e.svc, e.alice, s.ID, ev.ID, proto.KindAgentMessage)
	if !strings.Contains(string(reply.Payload), "with 1 images") {
		t.Fatalf("the agent got: %s", reply.Payload)
	}
	for _, bad := range []proto.Image{
		{MimeType: "image/svg+xml", Data: []byte("<svg/>")},
		{MimeType: "image/png", Data: []byte("<html>")},
		{MimeType: "image/png", Data: append(append([]byte{}, png...), make([]byte, maxImageBytes)...)},
	} {
		if err := e.svc.Prompt(ctx, e.alice, s.ID, "x", bad); !errors.Is(err, ErrInvalid) {
			t.Errorf("%s accepted: %v", bad.MimeType, err)
		}
	}
}
