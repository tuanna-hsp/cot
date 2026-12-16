package service

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/tuanna-hsp/cot/internal/ident"
	"github.com/tuanna-hsp/cot/internal/proto"
	"github.com/tuanna-hsp/cot/internal/store"
)

// Messages from the user. An idle agent gets them at once; while it works they
// wait in the session's queue, one turn each.

// KindQueue is an ephemeral hub event: a session's queue changed.
const KindQueue = "session.queue"

const (
	maxPrompt      = 1 << 20
	maxQueue       = 20
	maxImages      = 8
	maxImageBytes  = 5 << 20
	maxImagesBytes = 20 << 20
)

// userMessage is the payload of proto.KindUserMessage.
type userMessage struct {
	Text   string   `json:"text"`
	Images []string `json:"images,omitempty"` // image ids
}

func titleFrom(text string) string {
	t := strings.Join(strings.Fields(text), " ")
	if r := []rune(t); len(r) > 60 {
		t = string(r[:60]) + "…"
	}
	return t
}

func checkMessage(text string, images []proto.Image) (string, error) {
	text = strings.TrimSpace(text)
	if len(text) > maxPrompt {
		return "", invalid("prompt too long")
	}
	if len(images) > maxImages {
		return "", invalid("at most %d images fit in one message", maxImages)
	}
	total := 0
	for _, i := range images {
		switch i.MimeType {
		case "image/png", "image/jpeg", "image/gif", "image/webp":
		default:
			return "", invalid("only PNG, JPEG, GIF and WebP images can be attached")
		}
		// They are served again later: never store anything else as an image.
		if http.DetectContentType(i.Data) != i.MimeType {
			return "", invalid("an attached file is not a valid %s image", strings.TrimPrefix(i.MimeType, "image/"))
		}
		if total += len(i.Data); len(i.Data) > maxImageBytes || total > maxImagesBytes {
			return "", invalid("images can be up to %d MB each and %d MB together", maxImageBytes>>20, maxImagesBytes>>20)
		}
	}
	return text, nil
}

// newMessage stores the images of a checked message.
func (s *Service) newMessage(ctx context.Context, sessionID, text string, images []proto.Image) (store.QueuedMessage, error) {
	m := store.QueuedMessage{ID: "q" + ident.Random(8), Text: text}
	for _, i := range images {
		id := "i" + ident.Random(8)
		if err := s.Store.PutImage(ctx, sessionID, store.Image{ID: id, MimeType: i.MimeType, Data: i.Data}); err != nil {
			s.dropMessage(ctx, sessionID, m)
			return m, err
		}
		m.Images = append(m.Images, id)
	}
	return m, nil
}

// dropMessage forgets the images of a message that will not be sent.
func (s *Service) dropMessage(ctx context.Context, sessionID string, m store.QueuedMessage) {
	for _, id := range m.Images {
		_ = s.Store.DeleteImage(context.WithoutCancel(ctx), sessionID, id)
	}
}

func (s *Service) publishQueue(sessionID string) {
	s.publish(sessionID, &store.SessionEvent{TS: time.Now().UTC().Format(time.RFC3339Nano), Kind: KindQueue, Payload: json.RawMessage(`{}`)})
}

func working(status string) bool {
	return status == store.SessionRunning || status == store.SessionWaiting
}

// Prompt sends a user message. If the agent is working, the message waits for
// the end of the turn. A paused sandbox is resumed and an ended session is
// restarted first, resuming the conversation when the harness supports it.
func (s *Service) Prompt(ctx context.Context, actor *store.User, id, text string, images ...proto.Image) error {
	_, x, err := s.ownSession(ctx, actor, id)
	if err != nil {
		return err
	}
	if text, err = checkMessage(text, images); err != nil {
		return err
	}
	if text == "" && len(images) == 0 {
		return invalid("empty prompt")
	}
	defer s.lockWorkspace(x.ID)()
	e, err := s.Store.GetSession(ctx, id)
	if err != nil {
		return err
	}
	if len(e.Queue) >= maxQueue {
		return invalid("%d messages are waiting already; remove one or wait for the agent", maxQueue)
	}
	m, err := s.newMessage(ctx, id, text, images)
	if err != nil {
		return err
	}
	if working(e.Status) {
		if err := s.Store.Enqueue(ctx, id, m); err != nil {
			s.dropMessage(ctx, id, m)
			return err
		}
		s.publishQueue(id)
		return nil
	}
	ready, err := s.sendNow(ctx, actor, x, e, m)
	if !ready {
		s.dropMessage(ctx, id, m) // the client still has it
	}
	return err
}

// sendNow gets a session's agent ready and gives it a message. It reports
// whether the agent was ready. The caller holds the workspace lock.
func (s *Service) sendNow(ctx context.Context, owner *store.User, x *store.Sandbox, e *store.Session, m store.QueuedMessage) (bool, error) {
	e = s.avoidLimit(ctx, owner, x, e)
	if err := s.ensureRunning(ctx, owner, x); err != nil {
		return false, err
	}
	switch e.Status {
	case store.SessionEnded:
		s.setSessionStatus(ctx, e.ID, store.SessionStarting)
		if err := s.launch(ctx, owner, x, e); err != nil {
			return false, err
		}
	case store.SessionStarting:
		if err := s.waitStarted(ctx, e.ID, 90*time.Second); err != nil {
			return false, err
		}
	}
	return true, s.deliver(ctx, x, e, m)
}

// deliver sends a message to a ready agent. The caller holds the workspace
// lock.
func (s *Service) deliver(ctx context.Context, x *store.Sandbox, e *store.Session, m store.QueuedMessage) error {
	return s.send(ctx, x, e, m, true)
}

// send gives a ready agent a message. A message sent again after a failed
// turn is already in the thread: record is false then.
func (s *Service) send(ctx context.Context, x *store.Sandbox, e *store.Session, m store.QueuedMessage, record bool) error {
	req := proto.PromptReq{Text: m.Text}
	for _, id := range m.Images {
		i, err := s.Store.GetImage(ctx, e.ID, id)
		if err != nil {
			return err
		}
		req.Images = append(req.Images, proto.Image{MimeType: i.MimeType, Data: i.Data})
	}
	if record && e.Title == "" && !strings.HasPrefix(m.Text, "/") {
		_ = s.Store.SetSessionTitle(ctx, e.ID, titleFrom(m.Text))
	}
	// The summary is made before the message is recorded, which the agent gets
	// anyway. A command goes as it is: the summary waits for a message.
	briefed := e.BriefAfter != nil && !strings.HasPrefix(m.Text, "/")
	if briefed {
		if b := s.brief(ctx, e); b != "" {
			req.Text = b + "\n\n" + req.Text
		}
	}
	if record {
		s.record(ctx, e.ID, proto.KindUserMessage, userMessage{Text: m.Text, Images: m.Images})
	}
	// Before the agent says so: the next message has to wait already.
	s.setSessionStatus(ctx, e.ID, store.SessionRunning)
	err := s.agentDo(ctx, x, "POST", "/v1/sessions/"+e.AgentRef+"/prompt", req, nil)
	if err == nil {
		if briefed {
			_ = s.Store.BriefSent(ctx, e.ID)
		}
		return nil
	}
	ctx = context.WithoutCancel(ctx)
	status, msg := store.SessionIdle, err.Error()
	var ae *agentError
	if errors.As(err, &ae) {
		msg = ae.Msg
		switch {
		case ae.Code == http.StatusNotFound, ae.Code == http.StatusConflict && strings.Contains(ae.Msg, "ended"):
			status = store.SessionEnded
		case ae.Code == http.StatusConflict:
			status = store.SessionRunning
		}
		err = fmt.Errorf("%w: %s", store.ErrConflict, ae.Msg)
	}
	s.record(ctx, e.ID, proto.KindSystemNotice, proto.TextPayload{Text: "Message not sent: " + msg, Level: "warn"})
	s.setSessionStatus(ctx, e.ID, status)
	return err
}

// turnEnded sends the next queued message. After a turn that was stopped or
// failed the queue waits for the user, except for a message they asked to
// send now. If nothing is sent, the session is marked as finished.
func (s *Service) turnEnded(sessionID string, stopped bool, failure *proto.TurnPayload) {
	failed := failure != nil
	ctx := context.Background()
	l := s.state()
	l.mu.Lock()
	next := l.sendNext[sessionID]
	delete(l.sendNext, sessionID)
	l.mu.Unlock()
	e, err := s.Store.GetSession(ctx, sessionID)
	if err != nil {
		return
	}
	defer s.lockWorkspace(e.SandboxID)()
	if e, err = s.Store.GetSession(ctx, sessionID); err != nil || e.Status != store.SessionIdle {
		return // a new message was faster, or it is paused
	}
	if failed && s.retryElsewhere(ctx, e, *failure) {
		return
	}
	if next != "" || !stopped && !failed {
		m, err := s.Store.TakeQueued(ctx, sessionID, next)
		if err == nil {
			s.publishQueue(sessionID)
			x, err := s.Store.GetSandboxByID(ctx, e.SandboxID)
			var owner *store.User
			if err == nil {
				owner, err = s.Store.GetUser(ctx, e.OwnerUserID)
			}
			if err == nil {
				_, err = s.sendNow(ctx, owner, x, e, m)
			}
			if err != nil {
				s.Log.Warn("send queued message", "session", sessionID, "err", err)
			}
			return
		}
		if !errors.Is(err, store.ErrNotFound) {
			s.Log.Warn("take queued message", "session", sessionID, "err", err)
		}
	}
	if !stopped {
		s.markUnread(ctx, sessionID)
	}
}

func (s *Service) markUnread(ctx context.Context, sessionID string) {
	_ = s.Store.SetSessionUnread(ctx, sessionID, true)
	s.publishQueue(sessionID) // clients load the session again
}

// SendQueued sends a waiting message now: it stops the current turn first.
func (s *Service) SendQueued(ctx context.Context, actor *store.User, id, messageID string) error {
	_, x, err := s.ownSession(ctx, actor, id)
	if err != nil {
		return err
	}
	defer s.lockWorkspace(x.ID)()
	e, err := s.Store.GetSession(ctx, id)
	if err != nil {
		return err
	}
	if working(e.Status) {
		found := false
		for _, m := range e.Queue {
			found = found || m.ID == messageID
		}
		if !found {
			return store.ErrNotFound
		}
		l := s.state()
		l.mu.Lock()
		l.sendNext[id] = messageID
		l.mu.Unlock()
		return s.agentDo(ctx, x, "POST", "/v1/sessions/"+e.AgentRef+"/cancel", nil, nil)
	}
	m, err := s.Store.TakeQueued(ctx, id, messageID)
	if err != nil {
		return err
	}
	ready, err := s.sendNow(ctx, actor, x, e, m)
	if !ready {
		_ = s.Store.Enqueue(context.WithoutCancel(ctx), id, m) // back to its place
	}
	s.publishQueue(id)
	return err
}

// RemoveQueued removes a waiting message. It fails with ErrNotFound if the
// message was sent already.
func (s *Service) RemoveQueued(ctx context.Context, actor *store.User, id, messageID string) error {
	if _, _, err := s.ownSession(ctx, actor, id); err != nil {
		return err
	}
	if messageID == "" {
		return store.ErrNotFound
	}
	m, err := s.Store.TakeQueued(ctx, id, messageID)
	if err != nil {
		return err
	}
	s.dropMessage(ctx, id, m)
	s.publishQueue(id)
	return nil
}

// SessionImage returns an image of one of the actor's sessions.
func (s *Service) SessionImage(ctx context.Context, actor *store.User, id, imageID string) (store.Image, error) {
	if _, _, err := s.ownSession(ctx, actor, id); err != nil {
		return store.Image{}, err
	}
	return s.Store.GetImage(ctx, id, imageID)
}

// RenameSession changes a session's title.
func (s *Service) RenameSession(ctx context.Context, actor *store.User, id, title string) error {
	if _, _, err := s.ownSession(ctx, actor, id); err != nil {
		return err
	}
	title = strings.Join(strings.Fields(title), " ")
	if title == "" || len([]rune(title)) > 200 {
		return invalid("a name needs 1 to 200 characters")
	}
	return s.Store.SetSessionTitle(ctx, id, title)
}

// SeeSession records that the user has seen how the session finished.
func (s *Service) SeeSession(ctx context.Context, actor *store.User, id string) error {
	if _, _, err := s.ownSession(ctx, actor, id); err != nil {
		return err
	}
	return s.Store.SetSessionUnread(ctx, id, false)
}
