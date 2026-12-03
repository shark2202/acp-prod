package app_test

import (
	"database/sql"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// firstProblemField returns the first field pointer from a problem document.
func firstProblemField(t *testing.T, body map[string]any) string {
	t.Helper()
	errs, _ := body["errors"].([]any)
	if len(errs) == 0 {
		t.Fatalf("problem has no errors: %v", body)
	}
	first, _ := errs[0].(map[string]any)
	field, _ := first["field"].(string)
	return field
}

// TestEventSubscriptionReplayDeadDelivery exercises the dead-delivery replay
// endpoint against a real SQLite database and the real HTTP access plane.
func TestEventSubscriptionReplayDeadDelivery(t *testing.T) {
	t.Setenv("ACP_EVENT_SECRET", "whsec_test")
	cb := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
	}))
	defer cb.Close()
	_, rt, srv := startEventRuntime(t, filepath.Join(t.TempDir(), "event-sub-replay.db"), cb)

	createSub := func() string {
		t.Helper()
		created := callJSON(t, authReq(t, "POST", srv.URL+"/v1/event-subscriptions", map[string]any{
			"url": cb.URL, "event_types": []string{"turn.completed"}, "secret": "env:ACP_EVENT_SECRET",
		}), http.StatusCreated)
		id, _ := created["id"].(string)
		if id == "" {
			t.Fatalf("created subscription has no id: %v", created)
		}
		return id
	}
	subID := createSub()
	otherSubID := createSub()

	now := time.Now().UTC().Format(time.RFC3339)
	// The seeded deliveries intentionally reference an event id with no event
	// row: Claim joins event, so the background dispatcher cannot race the
	// assertions below. Replay itself only inspects the outbox row.
	seedOutbox := func(id, sub, status, environment string, attempts int) {
		t.Helper()
		if _, err := rt.DB.Exec(`INSERT INTO outbox
			(id, workspace_id, environment_id, kind, subscription_id, event_id,
			 attempts, status, next_attempt, created_at)
			VALUES (?, 'default', ?, 'event_subscription', ?, 'evt_missing', ?, ?, 0, ?)`,
			id, environment, sub, attempts, status, now); err != nil {
			t.Fatalf("seed outbox %s: %v", id, err)
		}
	}
	const deadID, pendingID, deliveredID = "dlv_dead", "dlv_pending", "dlv_delivered"
	seedOutbox(deadID, subID, "dead", "dev", 6)
	seedOutbox(pendingID, subID, "pending", "dev", 0)
	seedOutbox(deliveredID, subID, "delivered", "dev", 2)
	seedOutbox("dlv_otherenv", subID, "dead", "prod", 6)
	seedOutbox("dlv_othersub", otherSubID, "dead", "dev", 6)

	// Match the state eventSubFailed leaves behind when retries are exhausted.
	if _, err := rt.DB.Exec(
		`UPDATE event_subscription SET status = 'paused', failure_count = 6, last_error = ? WHERE id = ?`,
		"callback returned non-2xx", subID); err != nil {
		t.Fatalf("mark subscription dead: %v", err)
	}

	replayed := callJSON(t, authReq(t, "POST", srv.URL+"/v1/event-subscriptions/"+subID+"/replay",
		map[string]any{"delivery_id": deadID}), http.StatusOK)
	if replayed["replayed"] != true || replayed["subscription_id"] != subID ||
		replayed["delivery_id"] != deadID || replayed["status"] != "pending" {
		t.Fatalf("replay response=%v", replayed)
	}

	var (
		status    string
		attempts  int
		next      int64
		owner     sql.NullString
		expires   sql.NullInt64
		delivered sql.NullString
	)
	if err := rt.DB.QueryRow(`SELECT status, attempts, next_attempt,
			lease_owner, lease_expires_at, delivered_at FROM outbox WHERE id = ?`, deadID).
		Scan(&status, &attempts, &next, &owner, &expires, &delivered); err != nil {
		t.Fatalf("read replayed outbox row: %v", err)
	}
	if status != "pending" || attempts != 0 {
		t.Fatalf("replayed row status=%q attempts=%d want pending/0", status, attempts)
	}
	if next <= 0 || next > time.Now().Unix()+1 {
		t.Fatalf("replayed row next_attempt=%d want now", next)
	}
	if owner.Valid || expires.Valid || delivered.Valid {
		t.Fatalf("replayed row lease/delivered not cleared: owner=%v expires=%v delivered=%v",
			owner, expires, delivered)
	}

	var (
		subStatus string
		failures  int
		lastErr   sql.NullString
	)
	if err := rt.DB.QueryRow(`SELECT status, failure_count, last_error
			FROM event_subscription WHERE id = ?`, subID).Scan(&subStatus, &failures, &lastErr); err != nil {
		t.Fatalf("read replayed subscription: %v", err)
	}
	if subStatus != "active" || failures != 0 || lastErr.Valid {
		t.Fatalf("subscription status=%q failures=%d last_error=%v want active/0/null",
			subStatus, failures, lastErr)
	}
	got := callJSON(t, authReq(t, "GET", srv.URL+"/v1/event-subscriptions/"+subID, nil), http.StatusOK)
	if got["status"] != "active" {
		t.Fatalf("subscription API status=%v want active", got["status"])
	}

	// Non-dead rows (pending, delivered) must be refused, including a second
	// replay of the row that is now pending.
	for _, deliveryID := range []string{pendingID, deliveredID, deadID} {
		body := callJSON(t, authReq(t, "POST", srv.URL+"/v1/event-subscriptions/"+subID+"/replay",
			map[string]any{"delivery_id": deliveryID}), http.StatusUnprocessableEntity)
		if body["code"] != "delivery_not_dead" {
			t.Fatalf("replay %s code=%v want delivery_not_dead body=%v", deliveryID, body["code"], body)
		}
		if field := firstProblemField(t, body); field != "/delivery_id" {
			t.Fatalf("replay %s field=%q want /delivery_id", deliveryID, field)
		}
	}
	// The failed second replay must not have reset the pending row again.
	if err := rt.DB.QueryRow(`SELECT status, attempts FROM outbox WHERE id = ?`, deadID).
		Scan(&status, &attempts); err != nil {
		t.Fatalf("read pending row: %v", err)
	}
	if status != "pending" || attempts != 0 {
		t.Fatalf("pending row after rejected replay status=%q attempts=%d", status, attempts)
	}

	// Missing, blank, and non-string delivery_id are validation failures.
	for _, body := range []map[string]any{{}, {"delivery_id": ""}, {"delivery_id": "   "}, {"delivery_id": 42}} {
		out := callJSON(t, authReq(t, "POST", srv.URL+"/v1/event-subscriptions/"+subID+"/replay", body),
			http.StatusUnprocessableEntity)
		if out["code"] != "validation_failed" {
			t.Fatalf("body=%v code=%v want validation_failed", body, out["code"])
		}
		if field := firstProblemField(t, out); field != "/delivery_id" {
			t.Fatalf("body=%v field=%q want /delivery_id", body, field)
		}
	}

	// Unknown delivery, unknown subscription, cross-env delivery, cross-env
	// subscription, and a delivery owned by another subscription are all 404.
	notFound := []struct {
		name, path string
		body       map[string]any
	}{
		{"unknown delivery", subID, map[string]any{"delivery_id": "dlv_missing"}},
		{"unknown subscription", "sub_missing", map[string]any{"delivery_id": deadID}},
		{"cross-env delivery", subID, map[string]any{"delivery_id": "dlv_otherenv"}},
		{"other subscription delivery", subID, map[string]any{"delivery_id": "dlv_othersub"}},
	}
	for _, tc := range notFound {
		callJSON(t, authReq(t, "POST", srv.URL+"/v1/event-subscriptions/"+tc.path+"/replay", tc.body),
			http.StatusNotFound)
	}
	// A subscription that exists only in another environment is invisible here.
	if _, err := rt.DB.Exec(`INSERT INTO event_subscription
		(id, workspace_id, environment_id, url, event_types, secret_ref, status,
		 failure_count, created_at)
		VALUES ('sub_otherenv', 'default', 'prod', ?, '["turn.completed"]',
		        'env:ACP_EVENT_SECRET', 'active', 0, ?)`, cb.URL, now); err != nil {
		t.Fatalf("seed cross-env subscription: %v", err)
	}
	callJSON(t, authReq(t, "POST", srv.URL+"/v1/event-subscriptions/sub_otherenv/replay",
		map[string]any{"delivery_id": deadID}), http.StatusNotFound)

	// Malformed JSON follows the existing invalid_request style.
	req, err := http.NewRequest(http.MethodPost, srv.URL+"/v1/event-subscriptions/"+subID+"/replay",
		strings.NewReader("{"))
	if err != nil {
		t.Fatalf("build malformed request: %v", err)
	}
	req.Header.Set("Authorization", "Bearer "+apiToken)
	req.Header.Set("Content-Type", "application/json")
	bad := callJSON(t, req, http.StatusBadRequest)
	if bad["code"] != "invalid_request" {
		t.Fatalf("malformed JSON code=%v want invalid_request", bad["code"])
	}
}
