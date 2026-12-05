package event

import (
	"context"
	"testing"
	"time"

	"acpprod/internal/ports"
)

// FR-E4: a subscriber whose bounded channel is full must not stall the writer.
// Instead the subscription records a lag, skips to the durable head and emits a
// synthetic stream.lag marker whose dropped/from_seq/to_seq describe the gap;
// delivery resumes at head+1.
func TestFR_E4_SubscriptionLagMarksExplicitGap(t *testing.T) {
	db := openMigrated(t)
	log := NewLog(db, WithSubBuffer(4))
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	ch, err := log.Subscribe(ctx, ports.Filter{}, 0)
	if err != nil {
		t.Fatalf("Subscribe: %v", err)
	}

	const total = 40
	batch := make([]ports.Event, 0, total)
	for i := 0; i < total; i++ {
		batch = append(batch, ports.Event{
			WorkspaceID:   "ws_lag",
			EnvironmentID: "env_lag",
			SessionID:     "sess_lag",
			Type:          "turn.started",
		})
	}

	// The consumer below does not read until the overflow happened. If Append
	// waited on the subscriber channel it would never finish.
	start := time.Now()
	done := make(chan error, 1)
	go func() {
		_, err := log.Append(ctx, batch)
		done <- err
	}()
	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("Append: %v", err)
		}
	case <-time.After(3 * time.Second):
		t.Fatalf("writer blocked on a slow subscriber for %s", time.Since(start))
	}
	if elapsed := time.Since(start); elapsed > 2*time.Second {
		t.Fatalf("writer took %s with a full subscriber buffer", elapsed)
	}

	// Wait until the bounded channel is full, then leave a short grace period
	// for runSub to take the overflow path and queue the lag marker. Without
	// that pause this test would race its own reader and never overflow.
	waitFor(t, 3*time.Second, func() bool { return len(ch) == cap(ch) })
	time.Sleep(500 * time.Millisecond)

	// A pending lag marker must not make later appends wait either: the writer
	// only nudges the subscription goroutine.
	start = time.Now()
	go func() {
		_, err := log.Append(ctx, makeEvents(10, "turn.completed"))
		done <- err
	}()
	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("second Append: %v", err)
		}
	case <-time.After(3 * time.Second):
		t.Fatalf("writer blocked while a lag marker was pending for %s", time.Since(start))
	}
	if elapsed := time.Since(start); elapsed > 2*time.Second {
		t.Fatalf("second writer took %s with a full subscriber buffer", elapsed)
	}

	var delivered []ports.Event
	var lag ports.Event
	deadline := time.After(5 * time.Second)
readLag:
	for {
		select {
		case e := <-ch:
			if e.Type == ports.EventTypeStreamLag {
				lag = e
				break readLag
			}
			delivered = append(delivered, e)
		case <-deadline:
			t.Fatalf("no stream.lag marker after %d delivered events", len(delivered))
		}
	}

	if len(delivered) != 4 {
		t.Fatalf("delivered %d events before lag, want the 4 buffered events", len(delivered))
	}
	if got := delivered[len(delivered)-1].Seq; got != 4 {
		t.Fatalf("last delivered seq=%d, want 4", got)
	}
	from := lagUint(t, lag, "from_seq")
	to := lagUint(t, lag, "to_seq")
	dropped := lagUint(t, lag, "dropped")
	if from != 5 || to < total || dropped != to-4 {
		t.Fatalf("lag fields from=%d to=%d dropped=%d, want from=5 to>=%d dropped=to-4", from, to, dropped, total)
	}
	if lag.Seq != to {
		t.Fatalf("lag seq=%d, want the durable head %d", lag.Seq, to)
	}
	if lag.WorkspaceID != "ws_lag" || lag.EnvironmentID != "env_lag" || lag.SessionID != "sess_lag" {
		t.Fatalf("lag scope=%q/%q/%q, want the last real event scope", lag.WorkspaceID, lag.EnvironmentID, lag.SessionID)
	}

	// Delivery resumes at head+1: the skipped seqs never arrive.
	if _, err := log.Append(ctx, makeEvents(3, "turn.completed")); err != nil {
		t.Fatalf("post-lag Append: %v", err)
	}
	for i := 0; i < 3; i++ {
		got := waitEvent(t, ch)
		want := to + 1 + uint64(i)
		if got.Seq != want {
			t.Fatalf("post-lag event %d seq=%d, want %d (head skip)", i, got.Seq, want)
		}
	}
}

func TestFR_E4_FilteredLagCountsOnlyMatchingEvents(t *testing.T) {
	db := openMigrated(t)
	log := NewLog(db, WithSubBuffer(4))
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	ch, err := log.Subscribe(ctx, ports.Filter{SessionID: "sess_a"}, 0)
	if err != nil {
		t.Fatalf("Subscribe: %v", err)
	}
	// 20 interleaved events: 10 for sess_a (odd seqs), 10 for sess_b (even).
	batch := make([]ports.Event, 0, 20)
	for i := 0; i < 20; i++ {
		sid := "sess_a"
		if i%2 == 1 {
			sid = "sess_b"
		}
		batch = append(batch, ports.Event{
			WorkspaceID: "ws_lag", EnvironmentID: "env_lag", SessionID: sid, Type: "turn.started",
		})
	}
	if _, err := log.Append(ctx, batch); err != nil {
		t.Fatalf("Append: %v", err)
	}
	waitFor(t, 3*time.Second, func() bool { return len(ch) == cap(ch) })
	time.Sleep(500 * time.Millisecond)

	var lag ports.Event
	deadline := time.After(5 * time.Second)
	for lag.Type == "" {
		select {
		case e := <-ch:
			if e.Type == ports.EventTypeStreamLag {
				lag = e
			}
		case <-deadline:
			t.Fatal("no stream.lag marker for a filtered subscription")
		}
	}
	from := lagUint(t, lag, "from_seq")
	to := lagUint(t, lag, "to_seq")
	dropped := lagUint(t, lag, "dropped")
	// The four buffered matching events are seq 1,3,5,7; the next matching
	// event is 9. Matching seqs in [9,20] are 9,11,13,15,17,19 -> 6 events.
	if from != 9 || to != 20 || dropped != 6 {
		t.Fatalf("filtered lag from=%d to=%d dropped=%d, want 9/20/6", from, to, dropped)
	}
}

func makeEvents(n int, typ string) []ports.Event {
	out := make([]ports.Event, 0, n)
	for i := 0; i < n; i++ {
		out = append(out, ports.Event{
			WorkspaceID:   "ws_lag",
			EnvironmentID: "env_lag",
			SessionID:     "sess_lag",
			Type:          typ,
		})
	}
	return out
}

func waitFor(t *testing.T, timeout time.Duration, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		if cond() {
			return
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatalf("condition not met within %s", timeout)
}

func lagUint(t *testing.T, e ports.Event, key string) uint64 {
	t.Helper()
	v, ok := e.Data[key].(uint64)
	if !ok {
		t.Fatalf("lag data %q=%T, want uint64", key, e.Data[key])
	}
	return v
}
