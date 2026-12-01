package event

import (
	"context"
	"testing"

	"acpprod/internal/ports"
)

func TestEventBusFanoutAndFilter(t *testing.T) {
	bus := NewBus(8)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	sub, err := bus.Subscribe(ctx, ports.Filter{TypePrefix: "turn."})
	if err != nil {
		t.Fatalf("Subscribe: %v", err)
	}
	if err := bus.Publish(ctx,
		ports.Event{Type: "turn.started", Seq: 1},
		ports.Event{Type: "session.created", Seq: 2}, // filtered out
		ports.Event{Type: "turn.completed", Seq: 3},
	); err != nil {
		t.Fatalf("Publish: %v", err)
	}

	if got := waitEvent(t, sub.Events()); got.Type != "turn.started" {
		t.Fatalf("first event=%q, want turn.started", got.Type)
	}
	if got := waitEvent(t, sub.Events()); got.Type != "turn.completed" {
		t.Fatalf("second event=%q, want turn.completed (session.created filtered)", got.Type)
	}
	if err := sub.Ack(ctx, 3); err != nil {
		t.Fatalf("Ack: %v", err)
	}
	if err := sub.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}
	if _, ok := <-sub.Events(); ok {
		t.Fatalf("subscription channel still open after Close")
	}
}
