package sender

import (
	"context"
	"sync"
	"testing"
	"time"

	"acpprod/internal/ports"
)

// countingLimiter allows a fixed budget then denies, recording the keys it sees
// so the test can prove the sender dimension is keyed per sender.
type countingLimiter struct {
	mu        sync.Mutex
	remaining int
	seen      []ports.RateKey
}

func (l *countingLimiter) Allow(_ context.Context, k ports.RateKey) (ports.Decision, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.seen = append(l.seen, k)
	if l.remaining <= 0 {
		return ports.Decision{Allowed: false, RetryAfter: time.Second, Remaining: 0}, nil
	}
	l.remaining--
	return ports.Decision{Allowed: true, Remaining: l.remaining}, nil
}

// TestD2_SenderDimensionDefersDispatch proves the D2 sender layer runs on
// dispatch: once a sender's budget is spent, a further Process() is deferred
// (status retrying, error rate_limited, no transport call, no quota consumed)
// instead of being sent, and the layer is keyed per sender.
func TestD2_SenderDimensionDefersDispatch(t *testing.T) {
	database := openDB(t)
	ft := &fakeTransport{}
	lim := &countingLimiter{remaining: 1}
	events := &captureLog{}
	d := New(Options{
		DB: database, Events: events,
		Transports:  map[string]ports.SenderTransport{"email": ft},
		RateLimiter: lim,
		SenderRate:  ports.RateSpec{Limit: 1, Window: time.Hour},
		Backoff:     []time.Duration{time.Hour},
	})
	ctx := context.Background()
	sender, err := d.UpsertSender(ctx, env, map[string]any{
		"key": "mail", "type": "email", "spec": map[string]any{"from_email": "b@a.test"},
	})
	if err != nil {
		t.Fatalf("upsert sender: %v", err)
	}
	senderID := sender["id"].(string)

	// First message consumes the sole token and is sent.
	a1, err := d.Accept(ctx, env, SendRequest{SenderKey: "mail", To: []string{"x@a.test"}, Subject: "s", Body: "one", IdempotencyKey: "r1"})
	if err != nil {
		t.Fatalf("accept 1: %v", err)
	}
	if err := d.Process(ctx, a1["message_id"].(string)); err != nil {
		t.Fatalf("process 1: %v", err)
	}
	if got := ft.count(); got != 1 {
		t.Fatalf("transport sends=%d want 1 after first message", got)
	}

	// Second message is over budget: deferred, not sent.
	a2, err := d.Accept(ctx, env, SendRequest{SenderKey: "mail", To: []string{"x@a.test"}, Subject: "s", Body: "two", IdempotencyKey: "r2"})
	if err != nil {
		t.Fatalf("accept 2: %v", err)
	}
	if err := d.Process(ctx, a2["message_id"].(string)); err != nil {
		t.Fatalf("process 2: %v", err)
	}
	if got := ft.count(); got != 1 {
		t.Fatalf("transport sends=%d want 1 (second deferred, not dispatched)", got)
	}
	m, _ := d.GetMessage(ctx, env, a2["message_id"].(string))
	if m["status"] != "retrying" {
		t.Fatalf("deferred message status=%v want retrying", m["status"])
	}
	if m["error"] != "rate_limited" {
		t.Fatalf("deferred message error=%v want rate_limited", m["error"])
	}
	if !events.has("message.retrying") {
		t.Fatal("missing message.retrying for the deferred send")
	}
	// Quota is not consumed for a send that never happened: only the first
	// message reserved a slot.
	if s, _ := d.GetSender(ctx, env, senderID); s["used_today"] != int64(1) {
		t.Fatalf("used_today=%v want 1 (deferred send must not reserve quota)", s["used_today"])
	}

	// The layer is keyed per sender within the workspace.
	if len(lim.seen) != 2 {
		t.Fatalf("limiter consulted %d times want 2", len(lim.seen))
	}
	for i, k := range lim.seen {
		if k.Scope != "sender" || k.ID != senderID || k.WorkspaceID != "default" {
			t.Fatalf("limiter key[%d]=%+v want scope=sender id=%s ws=default", i, k, senderID)
		}
	}
}
