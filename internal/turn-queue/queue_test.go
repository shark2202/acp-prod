package turn

import (
	"context"
	"errors"
	"sync"
	"testing"
	"time"

	"acpprod/internal/ports"
)

func ctxT(t *testing.T) context.Context {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	t.Cleanup(cancel)
	return ctx
}

// Q1: default depth 32; the 33rd queued turn returns queue_full(429)+retry_after.
func TestQ1_DepthLimitAndQueueFull(t *testing.T) {
	ctx := ctxT(t)
	q := New(Options{RetryAfter: 3 * time.Second})

	for i := 0; i < DefaultMaxDepth; i++ {
		if _, err := q.Enqueue(ctx, "s1", ports.TurnInput{Text: "t"}); err != nil {
			t.Fatalf("enqueue %d: %v", i, err)
		}
	}
	_, err := q.Enqueue(ctx, "s1", ports.TurnInput{Text: "overflow"})
	if err == nil {
		t.Fatal("33rd enqueue: want queue_full, got nil")
	}
	var full *QueueFullError
	if !errors.As(err, &full) {
		t.Fatalf("33rd enqueue: want *QueueFullError, got %T %v", err, err)
	}
	if full.Port.Code != "queue_full" {
		t.Fatalf("code=%q want queue_full", full.Port.Code)
	}
	if full.Port.HTTPStatus != 429 {
		t.Fatalf("http=%d want 429", full.Port.HTTPStatus)
	}
	if full.RetryAfter <= 0 {
		t.Fatalf("retry_after=%v want >0", full.RetryAfter)
	}

	depth, _ := q.Depth(ctx, "s1")
	if depth != DefaultMaxDepth {
		t.Fatalf("depth=%d want %d", depth, DefaultMaxDepth)
	}
}

// Q1: a session never runs two turns at once; Claim refuses while one is active,
// and FIFO order is preserved across terminals.
func TestQ1_SingleActiveAndFIFO(t *testing.T) {
	ctx := ctxT(t)
	q := New(Options{})

	first, _ := q.Enqueue(ctx, "s1", ports.TurnInput{Text: "one"})
	second, _ := q.Enqueue(ctx, "s1", ports.TurnInput{Text: "two"})

	t1, err := q.Claim(ctx, "s1", time.Minute)
	if err != nil {
		t.Fatalf("claim 1: %v", err)
	}
	if t1.ID != string(first) {
		t.Fatalf("claim order: got %s want %s", t1.ID, first)
	}
	if n := q.RunningCount("s1"); n != 1 {
		t.Fatalf("running=%d want 1", n)
	}

	if _, err := q.Claim(ctx, "s1", time.Minute); !isCode(err, "no_turn") {
		t.Fatalf("second claim while active: want no_turn, got %v", err)
	}

	if err := q.Ack(ctx, t1.ID, ports.TurnResult{StopReason: "end_turn"}); err != nil {
		t.Fatalf("ack 1: %v", err)
	}
	if n := q.RunningCount("s1"); n != 0 {
		t.Fatalf("running after ack=%d want 0", n)
	}
	t2, err := q.Claim(ctx, "s1", time.Minute)
	if err != nil {
		t.Fatalf("claim 2: %v", err)
	}
	if t2.ID != string(second) {
		t.Fatalf("claim order: got %s want %s", t2.ID, second)
	}
}

// Q4: (session, idempotency_key) same body returns the original turn; a
// different body is idempotency_conflict(409).
func TestQ4_Idempotency(t *testing.T) {
	ctx := ctxT(t)
	q := New(Options{})

	in := ports.TurnInput{Text: "hello", IdempotencyKey: "key-1", Source: "api"}
	id1, err := q.Enqueue(ctx, "s1", in)
	if err != nil {
		t.Fatalf("enqueue: %v", err)
	}
	id2, err := q.Enqueue(ctx, "s1", in)
	if err != nil {
		t.Fatalf("idempotent enqueue: %v", err)
	}
	if id1 != id2 {
		t.Fatalf("same key/body: ids differ %s vs %s", id1, id2)
	}

	in.Text = "different"
	if _, err := q.Enqueue(ctx, "s1", in); !isCode(err, "idempotency_conflict") {
		t.Fatalf("same key/diff body: want idempotency_conflict, got %v", err)
	}
}

// Q3: cancelling the active turn terminates only it; queued turns remain.
func TestQ3_CancelPreservesQueue(t *testing.T) {
	ctx := ctxT(t)
	q := New(Options{})

	ids := make([]string, 3)
	for i := range ids {
		id, _ := q.Enqueue(ctx, "s1", ports.TurnInput{Text: "t"})
		ids[i] = string(id)
	}
	run, err := q.Claim(ctx, "s1", time.Minute)
	if err != nil {
		t.Fatalf("claim: %v", err)
	}
	if err := q.Ack(ctx, run.ID, ports.TurnResult{StopReason: "cancelled"}); err != nil {
		t.Fatalf("ack cancelled: %v", err)
	}
	if st, _ := q.Status(run.ID); st != StatusCancelled {
		t.Fatalf("status=%q want cancelled", st)
	}
	if depth, _ := q.Depth(ctx, "s1"); depth != 2 {
		t.Fatalf("depth=%d want 2 (queue preserved)", depth)
	}
	// The remaining turns are still claimable in order.
	next, err := q.Claim(ctx, "s1", time.Minute)
	if err != nil || next.ID != ids[1] {
		t.Fatalf("next claim: got %v %v want %s", next.ID, err, ids[1])
	}
}

// Q6: an expired lease on a running turn is recovered and requeued.
func TestQ6_ReapExpired(t *testing.T) {
	ctx := ctxT(t)
	now := time.Unix(1_000, 0)
	q := New(Options{Now: func() time.Time { return now }})

	id, _ := q.Enqueue(ctx, "s1", ports.TurnInput{Text: "t"})
	if _, err := q.Claim(ctx, "s1", time.Second); err != nil {
		t.Fatalf("claim: %v", err)
	}

	reaped, err := q.ReapExpired(ctx, now.Add(2*time.Second))
	if err != nil {
		t.Fatalf("reap: %v", err)
	}
	if len(reaped) != 1 || string(reaped[0]) != string(id) {
		t.Fatalf("reaped=%v want [%s]", reaped, id)
	}
	if st, _ := q.Status(string(id)); st != StatusQueued {
		t.Fatalf("status=%q want queued", st)
	}
	if _, err := q.Claim(ctx, "s1", time.Minute); err != nil {
		t.Fatalf("re-claim after reap: %v", err)
	}
}

type fakeGate struct {
	exists bool
	closed bool
}

func (g fakeGate) SessionState(context.Context, string) (bool, bool, error) {
	return g.exists, g.closed, nil
}

func TestGate_SessionNotFoundAndClosed(t *testing.T) {
	ctx := ctxT(t)

	missing := New(Options{Gate: fakeGate{exists: false}})
	if _, err := missing.Enqueue(ctx, "s", ports.TurnInput{Text: "x"}); !isCode(err, "session_not_found") {
		t.Fatalf("missing session: want session_not_found, got %v", err)
	}

	closed := New(Options{Gate: fakeGate{exists: true, closed: true}})
	if _, err := closed.Enqueue(ctx, "s", ports.TurnInput{Text: "x"}); !isCode(err, "session_closed") {
		t.Fatalf("closed session: want session_closed, got %v", err)
	}
}

func TestNackRetryRequeuesAtHead(t *testing.T) {
	ctx := ctxT(t)
	q := New(Options{})
	a, _ := q.Enqueue(ctx, "s1", ports.TurnInput{Text: "a"})
	b, _ := q.Enqueue(ctx, "s1", ports.TurnInput{Text: "b"})

	run, _ := q.Claim(ctx, "s1", time.Minute)
	if err := q.Nack(ctx, run.ID, true); err != nil {
		t.Fatalf("nack retry: %v", err)
	}
	again, err := q.Claim(ctx, "s1", time.Minute)
	if err != nil {
		t.Fatalf("re-claim: %v", err)
	}
	if again.ID != string(a) {
		t.Fatalf("retry order: got %s want %s (then %s)", again.ID, a, b)
	}
}

func isCode(err error, code string) bool {
	var pe *ports.Error
	return errors.As(err, &pe) && pe.Code == code
}

// Concurrency smoke: many enqueuers never corrupt the FIFO counter.
func TestEnqueueConcurrent(t *testing.T) {
	ctx := ctxT(t)
	q := New(Options{MaxDepth: 1000})
	var wg sync.WaitGroup
	for i := 0; i < 100; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			_, _ = q.Enqueue(ctx, "s1", ports.TurnInput{Text: "x"})
		}()
	}
	wg.Wait()
	if depth, _ := q.Depth(ctx, "s1"); depth != 100 {
		t.Fatalf("depth=%d want 100", depth)
	}
}
