package channelhost

import (
	"context"
	"errors"
	"testing"
	"time"

	"acpprod/internal/ports"
)

// eventsOf returns the captured events of one type in emission order.
func (c *capLog) eventsOf(typ string) []ports.Event {
	c.mu.Lock()
	defer c.mu.Unlock()
	var out []ports.Event
	for _, e := range c.evs {
		if e.Type == typ {
			out = append(out, e)
		}
	}
	return out
}

// TestLocalModuleManifestHelloAndFeed pins the builtin local channel's manifest
// and handshake plus the feedable inbound subscription tests use.
func TestLocalModuleManifestHelloAndFeed(t *testing.T) {
	ctx := context.Background()
	m := NewLocalModule()
	man := m.Manifest()
	if man.Key != "local" || man.Kind != "channel" || man.Integration != "builtin" ||
		man.Version != "1.0.0" || man.Protocol != "acp-channel/1" {
		t.Fatalf("manifest=%+v want local/channel/builtin/1.0.0/acp-channel/1", man)
	}
	caps, err := m.Hello(ctx)
	if err != nil || !caps.Inbound || !caps.Outbound {
		t.Fatalf("hello=%+v err=%v want inbound+outbound", caps, err)
	}
	if err := m.Start(ctx, ports.BindingConfig{}); err != nil {
		t.Fatalf("start: %v", err)
	}
	if h, err := m.Health(ctx); err != nil || h.Status != "healthy" {
		t.Fatalf("health=%+v err=%v", h, err)
	}

	ref := ports.BindingRef{BindingID: "cbd_1"}
	ch, err := m.Subscribe(ctx, ref)
	if err != nil {
		t.Fatalf("subscribe: %v", err)
	}
	if !m.Push("cbd_1", ports.Inbound{PlatformMessageID: "p1", Text: "hi"}) {
		t.Fatal("push to an active subscription failed")
	}
	select {
	case got := <-ch:
		if got.Text != "hi" || got.PlatformMessageID != "p1" {
			t.Fatalf("fed inbound=%+v", got)
		}
	case <-time.After(time.Second):
		t.Fatal("fed inbound did not arrive")
	}
	if m.Push("missing", ports.Inbound{Text: "x"}) {
		t.Fatal("push to an unknown binding reported success")
	}
	if err := m.Unsubscribe(ctx, ref); err != nil {
		t.Fatalf("unsubscribe: %v", err)
	}
	if _, ok := <-ch; ok {
		t.Fatal("unsubscribe did not close the subscription")
	}
	if m.Push("cbd_1", ports.Inbound{Text: "after-close"}) {
		t.Fatal("push after unsubscribe reported success")
	}
	if err := m.Stop(ctx, "test"); err != nil {
		t.Fatalf("stop: %v", err)
	}
}

// TestC3_BoundedQueueLocalModuleDelay exercises the real local module's
// send_delay_ms knob: one warm-up send holds the per-binding worker while five
// more outbounds are accepted. QueueSize=2 drops the three oldest (seq 2-4) and
// keeps 5-6; Deliver never blocks on the slow worker.
func TestC3_BoundedQueueLocalModuleDelay(t *testing.T) {
	database := openDB(t)
	events := &capLog{}
	mod := NewLocalModule()
	h := New(Options{DB: database, Events: events, QueueSize: 2})
	t.Cleanup(h.Close)
	if err := h.Register(context.Background(), mod); err != nil {
		t.Fatalf("register: %v", err)
	}
	seedSession(t, database, testEnv.WorkspaceID, testEnv.EnvironmentID, "sess_1")
	chID := mustChannel(t, h, testEnv, map[string]any{
		"key": "local-room", "kind": "chat", "plugin": "local",
		"config": map[string]any{"send_delay_ms": 250},
	})
	bID := mustBinding(t, h, testEnv, map[string]any{
		"channel": chID, "session": "sess_1", "target": map[string]any{"room": "r1"}, "direction": "both",
	})
	if err := h.Start(context.Background(), chID); err != nil {
		t.Fatalf("start: %v", err)
	}

	deliver := func(text string) {
		t.Helper()
		if err := h.Deliver(context.Background(), ports.Outbound{
			BindingRef: ports.BindingRef{BindingID: bID, ChannelID: chID}, Kind: "message", Text: text,
		}); err != nil {
			t.Fatalf("deliver %s: %v", text, err)
		}
	}
	// Warm-up takes the worker; while it sleeps the queue is empty.
	deliver("warmup")
	if !waitFor(t, 2*time.Second, func() bool { return mod.InFlight() == 1 }) {
		t.Fatal("worker did not enter the local module Send")
	}

	started := time.Now()
	for _, text := range []string{"m1", "m2", "m3", "m4", "m5"} {
		deliver(text)
	}
	elapsed := time.Since(started)
	if elapsed > 150*time.Millisecond {
		t.Fatalf("Deliver blocked on the slow worker: 5 enqueues took %s", elapsed)
	}

	if !waitFor(t, 2*time.Second, func() bool { return events.count("channel.dropped") == 3 }) {
		t.Fatalf("channel.dropped=%d want exactly 3", events.count("channel.dropped"))
	}
	drops := events.eventsOf("channel.dropped")
	var droppedSeqs []uint64
	for _, e := range drops {
		from, _ := e.Data["gap_from"].(uint64)
		to, _ := e.Data["gap_to"].(uint64)
		if from == 0 || from != to {
			t.Fatalf("drop event gap=%v..%v want a single dropped seq", e.Data["gap_from"], e.Data["gap_to"])
		}
		droppedSeqs = append(droppedSeqs, from)
	}
	if want := []uint64{2, 3, 4}; !equalSeqs(droppedSeqs, want) {
		t.Fatalf("dropped seqs=%v want %v (drop-oldest)", droppedSeqs, want)
	}

	if !waitFor(t, 3*time.Second, func() bool { return mod.SentCount() == 3 }) {
		t.Fatalf("local module sends=%d want 3 (warmup + two survivors)", mod.SentCount())
	}
	// SentCount increments inside Send before the worker persists the receipt
	// and emits channel.outbound, so wait for the event rather than racing it.
	if !waitFor(t, 3*time.Second, func() bool { return len(events.eventsOf("channel.outbound")) == 3 }) {
		t.Fatalf("channel.outbound events=%d want 3", len(events.eventsOf("channel.outbound")))
	}
	outs := events.eventsOf("channel.outbound")
	var sentSeqs []uint64
	for _, e := range outs {
		seq, _ := e.Data["seq"].(uint64)
		sentSeqs = append(sentSeqs, seq)
	}
	if want := []uint64{1, 5, 6}; !equalSeqs(sentSeqs, want) {
		t.Fatalf("outbound seqs=%v want %v", sentSeqs, want)
	}
	// The five submitted outbounds got strictly increasing seqs: three were
	// dropped (2-4) and two survived (5-6).
	all := append(append([]uint64{}, droppedSeqs...), sentSeqs[1:]...)
	for i := 1; i < len(all); i++ {
		if all[i] <= all[i-1] {
			t.Fatalf("submission seqs=%v not strictly increasing", all)
		}
	}
	if len(all) != 5 {
		t.Fatalf("submission seqs=%v want five", all)
	}
	if got := mod.Sent()[0].Text; got != "warmup" {
		t.Fatalf("first recorded outbound=%q want warmup", got)
	}
}

func equalSeqs(got, want []uint64) bool {
	if len(got) != len(want) {
		return false
	}
	for i := range want {
		if got[i] != want[i] {
			return false
		}
	}
	return true
}

// TestStartUnknownPluginStill503 proves a channel whose plugin has no registered
// module fails closed as channel_module_missing.
func TestStartUnknownPluginStill503(t *testing.T) {
	database := openDB(t)
	h := New(Options{DB: database})
	t.Cleanup(h.Close)
	if err := h.Register(context.Background(), NewLocalModule()); err != nil {
		t.Fatalf("register local: %v", err)
	}
	seedSession(t, database, testEnv.WorkspaceID, testEnv.EnvironmentID, "sess_1")
	chID := mustChannel(t, h, testEnv, map[string]any{
		"key": "mystery", "kind": "chat", "plugin": "not-registered",
	})
	err := h.Start(context.Background(), chID)
	var pe *ports.Error
	if !errors.As(err, &pe) || pe.Code != "channel_module_missing" || pe.HTTPStatus != 503 {
		t.Fatalf("start unknown plugin err=%v want 503 channel_module_missing", err)
	}
}
