package auth

import (
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"time"
)

// RedeemInvite consumes a browser invite and creates its session in one commit.
// A failed session insert must leave the invite available and issue no session.
func (a *Authenticator) RedeemInvite(token string) (*Session, error) {
	if len(token) < 6 {
		return nil, ErrInvalidToken
	}
	bytes := make([]byte, sessionTokenBytes)
	if _, err := rand.Read(bytes); err != nil {
		return nil, fmt.Errorf("session token: %w", err)
	}
	now := time.Now()
	s := &Session{Token: hex.EncodeToString(bytes), UserLabel: "guest-" + token[:6], CreatedAt: now, ExpiresAt: now.Add(24 * time.Hour)}
	tx, err := a.db.Begin()
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	result, err := tx.Exec("UPDATE invites SET used=1 WHERE token=? AND used=0 AND expires_at > ?", token, now.Format("2006-01-02 15:04:05"))
	if err != nil {
		return nil, err
	}
	n, err := result.RowsAffected()
	if err != nil {
		return nil, err
	}
	if n != 1 {
		return nil, ErrInvalidToken
	}
	if _, err := tx.Exec("INSERT INTO sessions (token, user_label, expires_at) VALUES (?, ?, ?)", s.Token, s.UserLabel, s.ExpiresAt.Format("2006-01-02 15:04:05")); err != nil {
		return nil, fmt.Errorf("save invite session: %w", err)
	}
	if err := tx.Commit(); err != nil {
		return nil, err
	}
	a.mu.Lock()
	cached := *s
	a.sessions[s.Token] = &cached
	a.mu.Unlock()
	return s, nil
}
