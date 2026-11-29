package server

import (
	"sync"
	"time"
)

const (
	maxLoginFailures = 5
	loginWindow      = 5 * time.Minute
	loginBlock       = 2 * time.Minute
)

type loginAttempt struct {
	failures     int
	windowStart  time.Time
	blockedUntil time.Time
}

type loginLimiter struct {
	mu      sync.Mutex
	entries map[string]*loginAttempt
	now     func() time.Time
}

func newLoginLimiter() *loginLimiter {
	return &loginLimiter{
		entries: map[string]*loginAttempt{},
		now:     time.Now,
	}
}

func (l *loginLimiter) blocked(key string) bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	entry, ok := l.entries[key]
	if !ok {
		return false
	}
	now := l.now()
	if now.Before(entry.blockedUntil) {
		return true
	}
	if !entry.blockedUntil.IsZero() {
		delete(l.entries, key)
		return false
	}
	if now.Sub(entry.windowStart) > loginWindow {
		delete(l.entries, key)
	}
	return false
}

func (l *loginLimiter) failure(key string) {
	l.mu.Lock()
	defer l.mu.Unlock()
	now := l.now()
	entry, ok := l.entries[key]
	if !ok || now.Sub(entry.windowStart) > loginWindow {
		entry = &loginAttempt{windowStart: now}
		l.entries[key] = entry
	}
	entry.failures++
	if entry.failures >= maxLoginFailures {
		entry.blockedUntil = now.Add(loginBlock)
	}
}

func (l *loginLimiter) success(key string) {
	l.mu.Lock()
	defer l.mu.Unlock()
	delete(l.entries, key)
}
