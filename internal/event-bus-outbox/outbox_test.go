package event

import (
	"context"
	"testing"
	"time"

	"acpprod/internal/ports"
)

func TestOutboxClaimAckNackStateMachine(t *testing.T) {
	db := openMigrated(t)
	log := NewLog(db)
	ob := NewOutbox(db)
	ctx := context.Background()

	if _, err := log.Append(ctx, []ports.Event{{
		ID: "evt_fixed", WorkspaceID: "ws_test", EnvironmentID: "envA", Type: "turn.completed",
	}}); err != nil {
		t.Fatalf("seed event: %v", err)
	}

	base := ports.Delivery{
		Kind:           "event",
		SubscriptionID: "sub_1",
		Event:          ports.Event{ID: "evt_fixed", WorkspaceID: "ws_test", EnvironmentID: "envA"},
	}

	// enqueue -> claim -> ack (delivered)
	if err := ob.Enqueue(ctx, base); err != nil {
		t.Fatalf("Enqueue: %v", err)
	}
	claimed, err := ob.Claim(ctx, 30*time.Second, 10)
	if err != nil {
		t.Fatalf("Claim: %v", err)
	}
	if len(claimed) != 1 || claimed[0].Event.ID != "evt_fixed" || claimed[0].Attempts != 0 {
		t.Fatalf("claimed=%+v, want one delivery of evt_fixed attempts=0", claimed)
	}
	if again, _ := ob.Claim(ctx, 30*time.Second, 10); len(again) != 0 {
		t.Fatalf("re-claim while leased returned %d rows, want 0", len(again))
	}
	if err := ob.Ack(ctx, claimed[0].ID); err != nil {
		t.Fatalf("Ack: %v", err)
	}
	if n := countRows(t, db, `SELECT COUNT(*) FROM outbox WHERE status = 'delivered'`); n != 1 {
		t.Fatalf("delivered rows=%d, want 1", n)
	}

	// enqueue -> claim -> nack(dead=true) -> dead
	if err := ob.Enqueue(ctx, base); err != nil {
		t.Fatalf("Enqueue 2: %v", err)
	}
	claimed, err = ob.Claim(ctx, 30*time.Second, 10)
	if err != nil || len(claimed) != 1 {
		t.Fatalf("Claim 2: n=%d err=%v", len(claimed), err)
	}
	if err := ob.Nack(ctx, claimed[0].ID, time.Time{}, true); err != nil {
		t.Fatalf("Nack dead: %v", err)
	}
	if n := countRows(t, db, `SELECT COUNT(*) FROM outbox WHERE status = 'dead'`); n != 1 {
		t.Fatalf("dead rows=%d, want 1", n)
	}

	// enqueue -> claim -> nack(retry due) -> pending with attempts+1, re-claimable
	if err := ob.Enqueue(ctx, base); err != nil {
		t.Fatalf("Enqueue 3: %v", err)
	}
	claimed, err = ob.Claim(ctx, 30*time.Second, 10)
	if err != nil || len(claimed) != 1 {
		t.Fatalf("Claim 3: n=%d err=%v", len(claimed), err)
	}
	if err := ob.Nack(ctx, claimed[0].ID, time.Now().Add(-time.Second), false); err != nil {
		t.Fatalf("Nack retry: %v", err)
	}
	retried, err := ob.Claim(ctx, 30*time.Second, 10)
	if err != nil || len(retried) != 1 {
		t.Fatalf("Claim after retry: n=%d err=%v, want 1", len(retried), err)
	}
	if retried[0].Attempts != 1 {
		t.Fatalf("attempts=%d, want 1 after one retry", retried[0].Attempts)
	}
}
