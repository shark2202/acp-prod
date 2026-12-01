package webhookmatcher

import (
	"context"
	"net/http"
	"testing"
	"time"
)

// a1Implemented is true: the ingress is implemented, so this acceptance test
// asserts the real behaviour instead of skipping.
const a1Implemented = true

// TestAcceptance_W3 is the executable form of detailed-design/webhook-matcher.md
// W3: (endpoint_id, dedup_key) is unique; a repeated delivery returns the same
// delivery_id with status=duplicate and does not inject a second turn.
func TestAcceptance_W3(t *testing.T) {
	const criterion = "W3：(endpoint_id, dedup_key) 唯一；重复投递返回同一 delivery_id 且 status=duplicate。"
	if !a1Implemented {
		t.Skipf("A0-6 deferred: criterion %s", criterion)
	}
	now := time.Date(2026, 12, 1, 12, 0, 0, 0, time.UTC)
	d := openDB(t)
	inj := &fakeInjector{}
	ing := newIngress(t, d, inj, nil, now)
	_, key := createEndpoint(t, ing, "s3cr3t", 4096)
	insertWebhookTrigger(t, d, "ci", key, "POST", "run {{payload.run_id}}", "")

	body := []byte(`{"action":"completed","run_id":7}`)
	// Same timestamp+signature => same dedup_key.
	code1, out1, err := ing.ReceiveHook(context.Background(), key, signedRequest(key, "s3cr3t", now, body))
	if err != nil || code1 != http.StatusAccepted {
		t.Fatalf("first delivery: code=%d err=%v (%s)", code1, err, criterion)
	}
	code2, out2, err := ing.ReceiveHook(context.Background(), key, signedRequest(key, "s3cr3t", now, body))
	if err != nil || code2 != http.StatusAccepted {
		t.Fatalf("duplicate delivery: code=%d err=%v (%s)", code2, err, criterion)
	}
	if out2["status"] != "duplicate" {
		t.Fatalf("second status=%v want duplicate (%s)", out2["status"], criterion)
	}
	if out1["delivery_id"] != out2["delivery_id"] {
		t.Fatalf("duplicate delivery_id=%v want %v (%s)", out2["delivery_id"], out1["delivery_id"], criterion)
	}
	waitIdle(t, ing)
	if inj.count() != 1 {
		t.Fatalf("duplicate injected %d turns, want 1 (%s)", inj.count(), criterion)
	}

	// The uniqueness constraint holds at the storage layer too.
	_, err = d.ExecContext(context.Background(), `
		INSERT INTO webhook_delivery
		  (id, endpoint_id, workspace_id, environment_id, status, dedup_key, received_at)
		SELECT 'whd_dup', endpoint_id, workspace_id, environment_id, 'received', dedup_key, received_at
		  FROM webhook_delivery LIMIT 1`)
	if err == nil {
		t.Fatalf("duplicate (endpoint_id, dedup_key) insert succeeded, want UNIQUE violation (%s)", criterion)
	}
}
