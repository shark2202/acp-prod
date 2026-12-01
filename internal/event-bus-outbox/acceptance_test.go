package event

import (
	"context"
	"strings"
	"testing"
	"time"

	"acpprod/internal/ports"
)

// Criteria trace to detailed-design/event-bus-outbox.md §8 and
// implementation-plan A1-S1. These tests are the executable PASS form.

const (
	critE1 = "E1（FR-E1）：(workspace_id, seq) 唯一；会话内子序列连续；id 为 evt_ 前缀。"
	critE3 = "E3（FR-E3）：断线以 resume_from/Last-Event-ID 续传，不重不漏；按 event.id 去重。"
	critE5 = "E5（FR-E5）：类型前缀/会话过滤生效。"
)

func TestAcceptance_E1_SeqMonotonicAndUnique(t *testing.T) {
	const criterion = critE1
	db := openMigrated(t)
	log := NewLog(db)
	ctx := context.Background()

	for i := 0; i < 3; i++ {
		seqs, err := log.Append(ctx, []ports.Event{{
			WorkspaceID:   "ws_test",
			EnvironmentID: "envA",
			Type:          "turn.started",
			Data:          map[string]any{"i": i},
		}})
		if err != nil {
			t.Fatalf("append %d: %v", i, err)
		}
		if len(seqs) != 1 || seqs[0] != uint64(i+1) {
			t.Fatalf("append %d seqs=%v, want [%d]", i, seqs, i+1)
		}
	}

	head, err := log.Head(ctx)
	if err != nil {
		t.Fatalf("Head: %v", err)
	}
	if head != 3 {
		t.Fatalf("Head=%d, want 3", head)
	}

	evs, _, err := log.Read(ctx, 0, 10, ports.Filter{})
	if err != nil {
		t.Fatalf("Read: %v", err)
	}
	if len(evs) != 3 {
		t.Fatalf("Read returned %d events, want 3", len(evs))
	}
	prev := uint64(0)
	for _, e := range evs {
		if e.Seq <= prev {
			t.Fatalf("seq not strictly increasing: %d after %d (%s)", e.Seq, prev, criterion)
		}
		prev = e.Seq
		if !strings.HasPrefix(e.ID, "evt_") {
			t.Fatalf("event id %q, want evt_ prefix (%s)", e.ID, criterion)
		}
	}

	// (workspace_id, seq) must be unique at the storage layer.
	_, err = db.ExecContext(ctx,
		`INSERT INTO event (id, seq, workspace_id, environment_id, type, occurred_at)
		 VALUES ('evt_dup', 1, 'ws_test', 'envA', 'turn.started', ?)`,
		time.Now().UTC().Format(time.RFC3339))
	if err == nil {
		t.Fatalf("duplicate (workspace_id, seq) insert succeeded, want UNIQUE violation (%s)", criterion)
	}
}

func TestAcceptance_E5_FilterByTypePrefix(t *testing.T) {
	const criterion = critE5
	db := openMigrated(t)
	log := NewLog(db)
	ctx := context.Background()

	_, err := log.Append(ctx, []ports.Event{
		{WorkspaceID: "ws_test", EnvironmentID: "envA", Type: "turn.started"},
		{WorkspaceID: "ws_test", EnvironmentID: "envA", Type: "session.created"},
		{WorkspaceID: "ws_test", EnvironmentID: "envA", Type: "turn.completed"},
	})
	if err != nil {
		t.Fatalf("Append: %v", err)
	}

	evs, next, err := log.Read(ctx, 0, 10, ports.Filter{TypePrefix: "turn."})
	if err != nil {
		t.Fatalf("Read: %v", err)
	}
	if len(evs) != 2 {
		t.Fatalf("turn.* events=%d, want 2 (%s)", len(evs), criterion)
	}
	for _, e := range evs {
		if !strings.HasPrefix(e.Type, "turn.") {
			t.Fatalf("filter leaked type %q", e.Type)
		}
	}
	if next != 3 {
		t.Fatalf("cursor=%d, want 3 (last matched seq)", next)
	}
}

func TestAcceptance_SubscribeReplayAndLive(t *testing.T) {
	db := openMigrated(t)
	log := NewLog(db)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	if _, err := log.Append(ctx, []ports.Event{
		{WorkspaceID: "ws_test", EnvironmentID: "envA", Type: "session.created"},
		{WorkspaceID: "ws_test", EnvironmentID: "envA", Type: "turn.started"},
	}); err != nil {
		t.Fatalf("seed Append: %v", err)
	}

	ch, err := log.Subscribe(ctx, ports.Filter{}, 0)
	if err != nil {
		t.Fatalf("Subscribe: %v", err)
	}
	// Replay: the two historical events arrive first.
	first := waitEvent(t, ch)
	second := waitEvent(t, ch)
	if first.Seq != 1 || second.Seq != 2 {
		t.Fatalf("replay seqs=%d,%d want 1,2", first.Seq, second.Seq)
	}

	// Live: a new append is fanned out to the subscriber.
	if _, err := log.Append(ctx, []ports.Event{
		{WorkspaceID: "ws_test", EnvironmentID: "envA", Type: "turn.completed"},
	}); err != nil {
		t.Fatalf("live Append: %v", err)
	}
	live := waitEvent(t, ch)
	if live.Seq != 3 || live.Type != "turn.completed" {
		t.Fatalf("live event seq=%d type=%q, want 3/turn.completed", live.Seq, live.Type)
	}
}

func waitEvent(t *testing.T, ch <-chan ports.Event) ports.Event {
	t.Helper()
	select {
	case e := <-ch:
		return e
	case <-time.After(2 * time.Second):
		t.Fatalf("timed out waiting for event")
		return ports.Event{}
	}
}
