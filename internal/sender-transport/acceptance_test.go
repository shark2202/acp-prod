package sender

import (
	"context"
	"testing"

	"acpprod/internal/ports"
)

// TestAcceptance_SND4 asserts the SND4 criterion directly: the reserve
// transaction enforces suppression, idempotency, quota and endpoint
// availability, surfacing each as an explicit terminal state (suppressed,
// duplicate, quota_exceeded, transport_unavailable) rather than a silent drop.
func TestAcceptance_SND4(t *testing.T) {
	database := openDB(t)
	ft := &fakeTransport{}
	d := New(Options{DB: database, Transports: map[string]ports.SenderTransport{"email": ft}})
	ctx := context.Background()
	if _, err := d.UpsertSender(ctx, env, map[string]any{
		"key": "mail", "type": "email", "daily_limit": 2,
		"spec": map[string]any{"from_email": "b@a.test"},
	}); err != nil {
		t.Fatalf("upsert sender: %v", err)
	}
	accept := func(key, to, body string) string {
		t.Helper()
		acc, err := d.Accept(ctx, env, SendRequest{
			SenderKey: "mail", To: []string{to}, Subject: "s", Body: body, IdempotencyKey: key,
		})
		if err != nil {
			t.Fatalf("accept %s: %v", key, err)
		}
		return acc["message_id"].(string)
	}
	proc := func(id string) map[string]any {
		t.Helper()
		if err := d.Process(ctx, id); err != nil {
			t.Fatalf("process %s: %v", id, err)
		}
		m, err := d.GetMessage(ctx, env, id)
		if err != nil {
			t.Fatalf("get %s: %v", id, err)
		}
		return m
	}

	// Suppression is an explicit terminal state, never a silent success.
	if _, err := d.AddSuppression(ctx, env, map[string]any{"address": "blocked@a.test"}); err != nil {
		t.Fatalf("suppress: %v", err)
	}
	if m := proc(accept("snd4-sup", "blocked@a.test", "blocked")); m["status"] != "suppressed" {
		t.Fatalf("suppressed status=%v want suppressed", m["status"])
	}

	// Idempotency: same key + body is an explicit duplicate with the same id.
	first := accept("snd4-dup", "ok@a.test", "dup")
	dup, err := d.Accept(ctx, env, SendRequest{
		SenderKey: "mail", To: []string{"ok@a.test"}, Subject: "s", Body: "dup", IdempotencyKey: "snd4-dup",
	})
	if err != nil {
		t.Fatalf("accept duplicate: %v", err)
	}
	if dup["status"] != "duplicate" || dup["message_id"] != first {
		t.Fatalf("duplicate=%v want status=duplicate id=%s", dup, first)
	}

	// Quota: consume daily_limit=2, then the third is explicit quota_exceeded.
	for _, q := range []struct{ key, body string }{{"snd4-q0", "q0"}, {"snd4-q1", "q1"}} {
		if m := proc(accept(q.key, "ok@a.test", q.body)); m["status"] != "sent" {
			t.Fatalf("quota send %s status=%v want sent", q.body, m["status"])
		}
	}
	if m := proc(accept("snd4-over", "ok@a.test", "over")); m["status"] != "failed" || m["error"] != "quota_exceeded" {
		t.Fatalf("over-quota=%v want failed/quota_exceeded", m)
	}

	// Endpoint availability: an unconfigured transport is explicit, not silent.
	noTransport := New(Options{DB: database})
	na, err := noTransport.Accept(ctx, env, SendRequest{
		SenderKey: "mail", To: []string{"ok@a.test"}, Subject: "s", Body: "na", IdempotencyKey: "snd4-na",
	})
	if err != nil {
		t.Fatalf("accept no-transport: %v", err)
	}
	if err := noTransport.Process(ctx, na["message_id"].(string)); err != nil {
		t.Fatalf("process no-transport: %v", err)
	}
	mna, _ := noTransport.GetMessage(ctx, env, na["message_id"].(string))
	if mna["status"] != "failed" || mna["error"] != "transport_unavailable" {
		t.Fatalf("no-transport=%v want failed/transport_unavailable", mna)
	}

	// Exactly the two in-quota sends reached the transport.
	if got := ft.count(); got != 2 {
		t.Fatalf("transport sends=%d want 2", got)
	}
}
