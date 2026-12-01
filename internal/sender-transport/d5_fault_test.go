package sender

import (
	"context"
	"testing"
	"time"

	"acpprod/internal/ports"
)

// D5(e): a transport that is unavailable must be retried on its backoff
// schedule, then dead-lettered (status=failed) without losing or duplicating the
// message. Real SQLite + a transport that reports a retryable transport error.
func TestD5_SenderTransportUnavailableDeadLetterNoLoss(t *testing.T) {
	database := openDB(t)
	ft := &fakeTransport{err: &DeliverError{Code: "transport_unavailable", Retryable: true}}
	events := &captureLog{}
	const maxAttempts = 3
	d := New(Options{
		DB: database, Events: events,
		Transports:  map[string]ports.SenderTransport{"email": ft},
		MaxAttempts: maxAttempts,
		// A long backoff makes "not retried before the schedule" deterministic.
		Backoff: []time.Duration{time.Hour},
	})
	ctx := context.Background()
	sender, err := d.UpsertSender(ctx, env, map[string]any{
		"key": "mail", "type": "email", "spec": map[string]any{"from_email": "b@a.test"},
	})
	if err != nil {
		t.Fatalf("upsert sender: %v", err)
	}
	req := SendRequest{SenderKey: "mail", To: []string{"x@a.test"}, Subject: "s", Body: "b", IdempotencyKey: "dl1"}
	acc, err := d.Accept(ctx, env, req)
	if err != nil {
		t.Fatalf("accept: %v", err)
	}
	id := acc["message_id"].(string)

	// First attempt fails retryably and schedules a (long) backoff.
	if err := d.Process(ctx, id); err != nil {
		t.Fatalf("process1: %v", err)
	}
	if m, _ := d.GetMessage(ctx, env, id); m["status"] != "retrying" {
		t.Fatalf("after first failure status=%v want retrying", m["status"])
	}
	if !events.has("message.retrying") {
		t.Fatal("missing message.retrying")
	}
	// The scheduler must NOT redeliver before the backoff elapses.
	if n, err := d.ProcessDue(ctx, 10); err != nil || n != 0 {
		t.Fatalf("ProcessDue before backoff: n=%d err=%v (must not retry early)", n, err)
	}
	if got := ft.count(); got != 1 {
		t.Fatalf("transport sends=%d want 1 before backoff elapses", got)
	}

	// Drive to exhaustion (direct Process is the worker invocation; it is not
	// gated by the schedule). Attempts 2 and 3 hit the terminal boundary.
	for i := 0; i < maxAttempts-1; i++ {
		if err := d.Process(ctx, id); err != nil {
			t.Fatalf("process: %v", err)
		}
	}
	m, _ := d.GetMessage(ctx, env, id)
	if m["status"] != "failed" {
		t.Fatalf("after exhaustion status=%v want failed (dead letter)", m["status"])
	}
	// Not lost: the dead-letter row is retained and readable.
	if m["message_id"] != id && m["id"] != id {
		t.Fatalf("dead letter row missing/renamed: %v", m)
	}
	// Not duplicated: exactly maxAttempts dispatches, then terminal.
	if got := ft.count(); got != maxAttempts {
		t.Fatalf("transport sends=%d want %d", got, maxAttempts)
	}
	if err := d.Process(ctx, id); err != nil {
		t.Fatalf("process after dead letter: %v", err)
	}
	if got := ft.count(); got != maxAttempts {
		t.Fatalf("dead letter was retried: sends=%d want %d", got, maxAttempts)
	}
	// Exactly one terminal failure event; retries happened exactly maxAttempts-1 times.
	if n := events.count("message.failed"); n != 1 {
		t.Fatalf("message.failed=%d want exactly 1", n)
	}
	if n := events.count("message.retrying"); n != maxAttempts-1 {
		t.Fatalf("message.retrying=%d want %d", n, maxAttempts-1)
	}

	// Idempotent re-accept: the same key does not create a second message.
	dup, err := d.Accept(ctx, env, req)
	if err != nil {
		t.Fatalf("accept dup: %v", err)
	}
	if dup["status"] != "duplicate" || dup["message_id"] != id {
		t.Fatalf("duplicate mismatch: %v", dup)
	}
	var rows int
	if err := database.QueryRowContext(ctx, `SELECT COUNT(*) FROM message`).Scan(&rows); err != nil {
		t.Fatalf("count message: %v", err)
	}
	if rows != 1 {
		t.Fatalf("message rows=%d want 1", rows)
	}
	// Quota reservation was released on the terminal failure.
	if got, _ := d.GetSender(ctx, env, sender["id"].(string)); got["used_today"] != int64(0) {
		t.Fatalf("used_today=%v want 0 after dead letter", got["used_today"])
	}
}
