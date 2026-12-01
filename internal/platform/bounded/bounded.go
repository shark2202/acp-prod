// Package bounded provides the shared baseline enforcing §有界与超时 from
// OPCTEAM.md: every potentially-blocking path carries a context deadline and
// every queue/buffer has a hard capacity.
package bounded

import (
	"context"
	"sync"
	"time"
)

// WithTimeout applies a deadline only when d > 0; otherwise it returns a
// cancellable context so callers always receive a CancelFunc to defer.
func WithTimeout(ctx context.Context, d time.Duration) (context.Context, context.CancelFunc) {
	if d <= 0 {
		return context.WithCancel(ctx)
	}
	return context.WithTimeout(ctx, d)
}

// Queue is a fixed-capacity, goroutine-safe FIFO. Push never blocks: it
// returns false when the queue is full or closed.
type Queue[T any] struct {
	mu     sync.Mutex
	buf    []T
	cap    int
	closed bool
}

// NewQueue builds a queue with the given hard capacity (>=1).
func NewQueue[T any](capacity int) *Queue[T] {
	if capacity < 1 {
		capacity = 1
	}
	return &Queue[T]{buf: make([]T, 0, capacity), cap: capacity}
}

// Push enqueues v without blocking. Returns false if full or closed.
func (q *Queue[T]) Push(v T) bool {
	q.mu.Lock()
	defer q.mu.Unlock()
	if q.closed || len(q.buf) >= q.cap {
		return false
	}
	q.buf = append(q.buf, v)
	return true
}

// Pop dequeues the oldest element; ok is false when empty or closed.
func (q *Queue[T]) Pop() (v T, ok bool) {
	q.mu.Lock()
	defer q.mu.Unlock()
	if len(q.buf) == 0 {
		return v, false
	}
	v = q.buf[0]
	q.buf = q.buf[1:]
	return v, true
}

// Len reports the current depth.
func (q *Queue[T]) Len() int {
	q.mu.Lock()
	defer q.mu.Unlock()
	return len(q.buf)
}

// Close stops further pushes; buffered items remain drainable.
func (q *Queue[T]) Close() {
	q.mu.Lock()
	q.closed = true
	q.mu.Unlock()
}

// Closed reports whether Close was called.
func (q *Queue[T]) Closed() bool {
	q.mu.Lock()
	defer q.mu.Unlock()
	return q.closed
}
