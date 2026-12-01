package channelhost

import (
	"context"
	"testing"

	"acpprod/internal/ports"
)

// TestAcceptance_C2 asserts the C2 criterion directly: every accepted inbound is
// surfaced as one channel.inbound event and injected as a turn, and inbound is
// deduplicated by (binding_id, platform_message_id) — a repeat is not
// re-injected or re-emitted, and the same id with a different body is an
// explicit channel_conflict.
func TestAcceptance_C2(t *testing.T) {
	database := openDB(t)
	events := &capLog{}
	inj := &fakeInjector{}
	h := New(Options{DB: database, Events: events, Injector: inj, Idempotency: &fakeIdem{}})
	t.Cleanup(h.Close)
	if err := h.Register(context.Background(), &fakeChannelModule{key: "chat", integration: "builtin"}); err != nil {
		t.Fatalf("register: %v", err)
	}
	seedSession(t, database, testEnv.WorkspaceID, testEnv.EnvironmentID, "sess_1")
	chID := mustChannel(t, h, testEnv, map[string]any{"key": "chat-room", "kind": "chat", "plugin": "chat"})
	bID := mustBinding(t, h, testEnv, map[string]any{
		"channel": chID, "session": "sess_1", "target": map[string]any{"room": "r1"},
	})
	ref := ports.BindingRef{BindingID: bID, ChannelID: chID}
	ctx := context.Background()

	// A first inbound is unified into one channel.inbound event and one turn.
	if err := h.Ingest(ctx, ports.Inbound{BindingRef: ref, PlatformMessageID: "p1", Text: "hi"}); err != nil {
		t.Fatalf("ingest: %v", err)
	}
	if got := events.count("channel.inbound"); got != 1 {
		t.Fatalf("channel.inbound=%d want 1", got)
	}
	if sid, in, ok := inj.last(); !ok || sid != "sess_1" || in.Source != "channel" {
		t.Fatalf("injected sid=%q src=%q ok=%v want sess_1/channel", sid, in.Source, ok)
	}

	// Same (binding, platform_message_id) + same body: a dedup hit, so neither a
	// second turn nor a second channel.inbound event.
	if err := h.Ingest(ctx, ports.Inbound{BindingRef: ref, PlatformMessageID: "p1", Text: "hi"}); err != nil {
		t.Fatalf("ingest dedup: %v", err)
	}
	if got := inj.count(); got != 1 {
		t.Fatalf("duplicate re-injected: calls=%d want 1", got)
	}
	if got := events.count("channel.inbound"); got != 1 {
		t.Fatalf("channel.inbound after duplicate=%d want 1", got)
	}

	// Same id + different body: an explicit channel_conflict.
	err := h.Ingest(ctx, ports.Inbound{BindingRef: ref, PlatformMessageID: "p1", Text: "different"})
	if pe, ok := err.(*ports.Error); !ok || pe.Code != "channel_conflict" {
		t.Fatalf("conflict code=%v want channel_conflict", err)
	}
}
