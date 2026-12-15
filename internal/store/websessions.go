package store

import (
	"context"
	"database/sql"
	"errors"
	"time"
)

// WebSession is a signed-in browser.
type WebSession struct {
	TokenHash string
	UserID    string
	CreatedAt string
	ExpiresAt string
	UserAgent string
}

// AddWebSession records a sign-in.
func (s *Store) AddWebSession(ctx context.Context, w *WebSession) error {
	w.CreatedAt = now()
	_, err := s.db.ExecContext(ctx, `INSERT INTO web_sessions (token_hash, user_id, created_at, expires_at, user_agent) VALUES (?,?,?,?,?)`,
		w.TokenHash, w.UserID, w.CreatedAt, w.ExpiresAt, w.UserAgent)
	return mapErr(err)
}

// WebSessionUser returns the user of a session that has not expired.
func (s *Store) WebSessionUser(ctx context.Context, tokenHash string) (string, error) {
	var id string
	err := s.db.QueryRowContext(ctx, `SELECT user_id FROM web_sessions WHERE token_hash=? AND expires_at > ?`,
		tokenHash, time.Now().UTC().Format(time.RFC3339)).Scan(&id)
	if errors.Is(err, sql.ErrNoRows) {
		return "", ErrNotFound
	}
	return id, err
}

// DeleteWebSession signs a browser out.
func (s *Store) DeleteWebSession(ctx context.Context, tokenHash string) error {
	_, err := s.db.ExecContext(ctx, `DELETE FROM web_sessions WHERE token_hash=?`, tokenHash)
	return err
}

// DeleteUserWebSessions signs a user out everywhere.
func (s *Store) DeleteUserWebSessions(ctx context.Context, userID string) error {
	_, err := s.db.ExecContext(ctx, `DELETE FROM web_sessions WHERE user_id=?`, userID)
	return err
}

// SignInHandoff is a desktop app's sign-in that a browser finishes.
type SignInHandoff struct {
	ID          string
	Code        string
	SecretHash  string
	UserID      string
	ConfirmHash string
	Confirmed   bool
	ExpiresAt   string
}

func (s *Store) pruneHandoffs(ctx context.Context) {
	_, _ = s.db.ExecContext(ctx, `DELETE FROM signin_handoffs WHERE expires_at <= ?`, time.Now().UTC().Format(time.RFC3339))
	_, _ = s.db.ExecContext(ctx, `DELETE FROM web_sessions WHERE expires_at <= ?`, time.Now().UTC().Format(time.RFC3339))
}

// AddHandoff starts a desktop sign-in.
func (s *Store) AddHandoff(ctx context.Context, h *SignInHandoff) error {
	s.pruneHandoffs(ctx)
	_, err := s.db.ExecContext(ctx, `INSERT INTO signin_handoffs (id, code, secret_hash, expires_at) VALUES (?,?,?,?)`,
		h.ID, h.Code, h.SecretHash, h.ExpiresAt)
	return mapErr(err)
}

// GetHandoff returns a desktop sign-in that has not expired.
func (s *Store) GetHandoff(ctx context.Context, id string) (*SignInHandoff, error) {
	var h SignInHandoff
	var user sql.NullString
	err := s.db.QueryRowContext(ctx, `SELECT id, code, secret_hash, user_id, confirm_hash, confirmed, expires_at FROM signin_handoffs
		WHERE id=? AND expires_at > ?`, id, time.Now().UTC().Format(time.RFC3339)).
		Scan(&h.ID, &h.Code, &h.SecretHash, &user, &h.ConfirmHash, &h.Confirmed, &h.ExpiresAt)
	if err != nil {
		return nil, mapErr(err)
	}
	h.UserID = user.String
	return &h, nil
}

// SetHandoffUser records whom Google named for a desktop sign-in, and what
// the confirming form must bring. It works once.
func (s *Store) SetHandoffUser(ctx context.Context, id, userID, confirmHash string) error {
	r, err := s.db.ExecContext(ctx, `UPDATE signin_handoffs SET user_id=?, confirm_hash=? WHERE id=? AND user_id IS NULL`, userID, confirmHash, id)
	if err != nil {
		return err
	}
	if n, _ := r.RowsAffected(); n == 0 {
		return ErrNotFound
	}
	return nil
}

// ConfirmHandoff marks a desktop sign-in as confirmed in the browser.
func (s *Store) ConfirmHandoff(ctx context.Context, id string) error {
	_, err := s.db.ExecContext(ctx, `UPDATE signin_handoffs SET confirmed=1 WHERE id=?`, id)
	return err
}

// DeleteHandoff ends a desktop sign-in.
func (s *Store) DeleteHandoff(ctx context.Context, id string) error {
	_, err := s.db.ExecContext(ctx, `DELETE FROM signin_handoffs WHERE id=?`, id)
	return err
}
