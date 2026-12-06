package channelhost

import (
	"context"
	"errors"
	"testing"
	"time"

	"acpprod/internal/ports"
)

// c4Events returns a snapshot of captured events, optionally filtered by type.
func c4Events(c *capLog, typ string) []ports.Event {
	c.mu.Lock()
	defer c.mu.Unlock()
	var out []ports.Event
	for _, e := range c.evs {
		if typ == "" || e.Type == typ {
			out = append(out, e)
		}
	}
	return out
}

func c4ActiveBindings(t *testing.T, h *Host, env ports.EnvScope) []map[string]any {
	t.Helper()
	list, err := h.ListBindings(context.Background(), env, 0)
	if err != nil {
		t.Fatalf("list bindings: %v", err)
	}
	var active []map[string]any
	for _, b := range list {
		if b["status"] == "active" {
			active = append(active, b)
		}
	}
	return active
}

// TestC4_DuplicateTargetReplacesAndAudits pins FR-C4:
//
//	一个平台目标同一时刻只绑定一个会话 | P0 | 重复绑定替换旧绑定并审计
//
// A second binding for the same (channel, target) with a different session must
// succeed, take over the target, remove the old row, and record exactly one
// channel.binding_replaced audit event carrying both sides. Re-posting the same
// target+session must be an idempotent no-op.
func TestC4_DuplicateTargetReplacesAndAudits(t *testing.T) {
	database := openDB(t)
	events := &capLog{}
	mod := &fakeChannelModule{key: "chat", integration: "builtin"}
	h := New(Options{DB: database, Events: events})
	t.Cleanup(h.Close)
	if err := h.Register(context.Background(), mod); err != nil {
		t.Fatalf("register: %v", err)
	}
	seedSession(t, database, testEnv.WorkspaceID, testEnv.EnvironmentID, "sess_1")
	seedSession(t, database, testEnv.WorkspaceID, testEnv.EnvironmentID, "sess_2")

	chID := mustChannel(t, h, testEnv, map[string]any{"key": "chat-room", "kind": "chat", "plugin": "chat"})
	firstID := mustBinding(t, h, testEnv, map[string]any{
		"channel": chID, "session": "sess_1", "target": map[string]any{"room": "r1"}, "direction": "both",
	})

	// (a) A second binding to the same target with a different session succeeds
	// (replace semantics), rather than returning 409.
	second, err := h.CreateBinding(context.Background(), testEnv, map[string]any{
		"channel": chID, "session": "sess_2", "target": map[string]any{"room": "r1"}, "direction": "both",
	})
	if err != nil {
		t.Fatalf("duplicate target binding: %v, want successful replacement", err)
	}

	// (b) The returned binding carries the new session and a new id.
	secondID, _ := second["id"].(string)
	if secondID == "" || secondID == firstID {
		t.Fatalf("replacement binding id = %q, want a new id distinct from %q", secondID, firstID)
	}
	if got := second["session_id"]; got != "sess_2" {
		t.Fatalf("replacement session = %v, want sess_2", got)
	}

	// (c) The old binding is no longer readable.
	if _, err := h.getBinding(context.Background(), testEnv, firstID); !errors.Is(err, ports.ErrNotFound) {
		t.Fatalf("old binding still readable after replacement: err=%v, want ErrNotFound", err)
	}

	// (d) Exactly one active binding remains for the target.
	active := c4ActiveBindings(t, h, testEnv)
	if len(active) != 1 {
		t.Fatalf("active bindings = %d, want exactly 1", len(active))
	}
	if active[0]["id"] != secondID {
		t.Fatalf("active binding id = %v, want %s", active[0]["id"], secondID)
	}
	if tgt, _ := active[0]["target"].(map[string]any); tgt["room"] != "r1" {
		t.Fatalf("active binding target = %v, want room r1", active[0]["target"])
	}

	// (e) Exactly one replacement audit event records both sides.
	evs := c4Events(events, "channel.binding_replaced")
	if len(evs) != 1 {
		t.Fatalf("channel.binding_replaced events = %d, want 1", len(evs))
	}
	data := evs[0].Data
	for key, want := range map[string]any{
		"channel_id":     chID,
		"old_binding_id": firstID,
		"new_binding_id": secondID,
		"old_session_id": "sess_1",
		"new_session_id": "sess_2",
		"direction":      "both",
	} {
		if got := data[key]; got != want {
			t.Fatalf("channel.binding_replaced[%s] = %v, want %v", key, got, want)
		}
	}
	if tgt, _ := data["target"].(map[string]any); tgt["room"] != "r1" {
		t.Fatalf("channel.binding_replaced target = %v, want room r1", data["target"])
	}

	// (f) Re-posting the same target with the same session is idempotent: same
	// binding id, no new row, no second audit event.
	beforeEvents := len(c4Events(events, ""))
	again, err := h.CreateBinding(context.Background(), testEnv, map[string]any{
		"channel": chID, "session": "sess_2", "target": map[string]any{"room": "r1"}, "direction": "both",
	})
	if err != nil {
		t.Fatalf("idempotent re-bind: %v", err)
	}
	if got := again["id"]; got != secondID {
		t.Fatalf("idempotent re-bind id = %v, want %s", got, secondID)
	}
	if afterEvents := len(c4Events(events, "")); afterEvents != beforeEvents {
		t.Fatalf("idempotent re-bind emitted %d event(s), want 0", afterEvents-beforeEvents)
	}
	if active := c4ActiveBindings(t, h, testEnv); len(active) != 1 || active[0]["id"] != secondID {
		t.Fatalf("active bindings after idempotent re-bind = %v, want only %s", active, secondID)
	}
}

// TestC4_ReplacementStopsOldBindingRuntime verifies the in-memory half of the
// replacement: the old binding's subscription and outbound worker are retired,
// the new binding is subscribed while the channel runs, and a stale Deliver to
// the old binding id fails with not_found.
func TestC4_ReplacementStopsOldBindingRuntime(t *testing.T) {
	database := openDB(t)
	events := &capLog{}
	mod := &fakeChannelModule{key: "chat", integration: "builtin"}
	h := New(Options{DB: database, Events: events})
	t.Cleanup(h.Close)
	if err := h.Register(context.Background(), mod); err != nil {
		t.Fatalf("register: %v", err)
	}
	seedSession(t, database, testEnv.WorkspaceID, testEnv.EnvironmentID, "sess_1")
	seedSession(t, database, testEnv.WorkspaceID, testEnv.EnvironmentID, "sess_2")

	chID := mustChannel(t, h, testEnv, map[string]any{"key": "chat-room", "kind": "chat", "plugin": "chat"})
	firstID := mustBinding(t, h, testEnv, map[string]any{
		"channel": chID, "session": "sess_1", "target": map[string]any{"room": "r1"}, "direction": "both",
	})
	if err := h.Start(context.Background(), chID); err != nil {
		t.Fatalf("start channel: %v", err)
	}
	// Exercise the old binding once so its outbound worker exists.
	if err := h.Deliver(context.Background(), ports.Outbound{
		BindingRef: ports.BindingRef{BindingID: firstID, ChannelID: chID},
		Kind:       "message",
		Text:       "before replacement",
	}); err != nil {
		t.Fatalf("deliver to old binding: %v", err)
	}
	if !waitFor(t, 2*time.Second, func() bool { return mod.sendCount() == 1 }) {
		t.Fatalf("old binding never sent (sent=%d)", mod.sendCount())
	}

	second, err := h.CreateBinding(context.Background(), testEnv, map[string]any{
		"channel": chID, "session": "sess_2", "target": map[string]any{"room": "r1"}, "direction": "both",
	})
	if err != nil {
		t.Fatalf("replace binding: %v", err)
	}
	newID := second["id"].(string)

	h.mu.Lock()
	_, oldWorker := h.workers[firstID]
	_, oldSub := h.subs[firstID]
	_, newSub := h.subs[newID]
	h.mu.Unlock()
	if oldWorker {
		t.Fatalf("old binding %s still has an outbound worker after replacement", firstID)
	}
	if oldSub {
		t.Fatalf("old binding %s still has a subscription after replacement", firstID)
	}
	if !newSub {
		t.Fatalf("new binding %s was not subscribed on a running channel", newID)
	}

	// Deliver to the removed binding id must fail not_found.
	err = h.Deliver(context.Background(), ports.Outbound{
		BindingRef: ports.BindingRef{BindingID: firstID, ChannelID: chID},
		Kind:       "message",
		Text:       "stale",
	})
	if err == nil {
		t.Fatalf("Deliver to replaced binding id succeeded, want not_found")
	}
	var pe *ports.Error
	if !errors.As(err, &pe) || pe.Code != "binding_not_found" || pe.HTTPStatus != 404 {
		t.Fatalf("Deliver to replaced binding id = %v, want binding_not_found/404", err)
	}

	// The replacement binding is fully deliverable.
	if err := h.Deliver(context.Background(), ports.Outbound{
		BindingRef: ports.BindingRef{BindingID: newID, ChannelID: chID},
		Kind:       "message",
		Text:       "after replacement",
	}); err != nil {
		t.Fatalf("deliver to new binding: %v", err)
	}
	if !waitFor(t, 2*time.Second, func() bool { return mod.sendCount() == 2 }) {
		t.Fatalf("new binding never sent (sent=%d)", mod.sendCount())
	}
}
