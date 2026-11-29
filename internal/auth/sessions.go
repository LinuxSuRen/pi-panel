package auth

import (
	"crypto/rand"
	"encoding/base64"
	"sync"
	"time"
)

type session struct {
	username string
	expires  time.Time
}

// Sessions is an in-memory session store. Sessions do not survive a restart,
// which forces a fresh login after an upgrade or crash.
type Sessions struct {
	mu      sync.Mutex
	ttl     time.Duration
	entries map[string]session
	now     func() time.Time
}

// NewSessions creates a store whose sessions live for ttl.
func NewSessions(ttl time.Duration) *Sessions {
	return &Sessions{
		ttl:     ttl,
		entries: map[string]session{},
		now:     time.Now,
	}
}

// Create starts a session for username and returns its token.
func (s *Sessions) Create(username string) (string, error) {
	raw := make([]byte, 32)
	if _, err := rand.Read(raw); err != nil {
		return "", err
	}
	token := base64.RawURLEncoding.EncodeToString(raw)
	s.mu.Lock()
	defer s.mu.Unlock()
	s.entries[token] = session{username: username, expires: s.now().Add(s.ttl)}
	return token, nil
}

// Lookup returns the username for a live token.
func (s *Sessions) Lookup(token string) (string, bool) {
	if token == "" {
		return "", false
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	entry, ok := s.entries[token]
	if !ok {
		return "", false
	}
	if !s.now().Before(entry.expires) {
		delete(s.entries, token)
		return "", false
	}
	return entry.username, true
}

// Delete removes one session.
func (s *Sessions) Delete(token string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	delete(s.entries, token)
}

// DeleteAll removes every session, for example after a password change.
func (s *Sessions) DeleteAll() {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.entries = map[string]session{}
}
