package authn

import (
	"context"
	"sync"
	"time"

	"acpprod/internal/ports"
)

type tokenBucket struct {
	tokens float64
	last   time.Time
}

// TokenBucketLimiter is the v1 single-node layered rate limiter
// (authn-authz.md §3): one in-process token bucket per RateKey dimension.
// A zero/negative Limit disables limiting for that key.
type TokenBucketLimiter struct {
	mu      sync.Mutex
	buckets map[string]*tokenBucket
	now     func() time.Time
}

func NewTokenBucketLimiter() *TokenBucketLimiter {
	return &TokenBucketLimiter{buckets: make(map[string]*tokenBucket), now: time.Now}
}

func NewTokenBucketLimiterWithClock(now func() time.Time) *TokenBucketLimiter {
	l := NewTokenBucketLimiter()
	if now != nil {
		l.now = now
	}
	return l
}

// Allow implements ports.RateLimiter. When the bucket is empty it reports
// Allowed=false with a positive RetryAfter, which the access plane maps to
// 429 rate_limited + Retry-After.
func (l *TokenBucketLimiter) Allow(ctx context.Context, key ports.RateKey) (ports.Decision, error) {
	if err := ctx.Err(); err != nil {
		// Fail closed: no decision means no allowance.
		return ports.Decision{}, err
	}
	if key.Limit <= 0 || key.Window <= 0 {
		return ports.Decision{Allowed: true, Remaining: -1}, nil
	}

	id := key.WorkspaceID + "\x00" + key.EnvironmentID + "\x00" + key.Scope + "\x00" + key.ID
	capacity := float64(key.Limit)
	rate := capacity / key.Window.Seconds()

	l.mu.Lock()
	defer l.mu.Unlock()

	now := l.now()
	b := l.buckets[id]
	if b == nil {
		b = &tokenBucket{tokens: capacity, last: now}
		l.buckets[id] = b
	}
	if elapsed := now.Sub(b.last).Seconds(); elapsed > 0 {
		b.tokens += elapsed * rate
		if b.tokens > capacity {
			b.tokens = capacity
		}
		b.last = now
	}
	if b.tokens >= 1 {
		b.tokens--
		return ports.Decision{Allowed: true, Remaining: int(b.tokens)}, nil
	}
	retry := time.Duration(((1 - b.tokens) / rate) * float64(time.Second))
	if retry <= 0 {
		retry = time.Millisecond
	}
	return ports.Decision{Allowed: false, RetryAfter: retry, Remaining: 0}, nil
}
