package server

import (
	"testing"
	"time"
)

func TestLoginLimiterBlocksAfterFailures(t *testing.T) {
	limiter := newLoginLimiter()
	now := time.Now()
	limiter.now = func() time.Time { return now }

	for i := 0; i < maxLoginFailures; i++ {
		if limiter.blocked("192.0.2.1") {
			t.Fatalf("blocked after %d failures", i)
		}
		limiter.failure("192.0.2.1")
	}
	if !limiter.blocked("192.0.2.1") {
		t.Fatal("not blocked after max failures")
	}
	if limiter.blocked("192.0.2.2") {
		t.Fatal("a different client was blocked")
	}
	now = now.Add(loginBlock + time.Second)
	if limiter.blocked("192.0.2.1") {
		t.Fatal("still blocked after the block window")
	}
	limiter.success("192.0.2.1")
}

func TestLoginLimiterWindowExpires(t *testing.T) {
	limiter := newLoginLimiter()
	now := time.Now()
	limiter.now = func() time.Time { return now }
	limiter.failure("192.0.2.1")
	now = now.Add(loginWindow + time.Second)
	limiter.failure("192.0.2.1")
	if limiter.blocked("192.0.2.1") {
		t.Fatal("failures from an old window should not accumulate")
	}
}
