package app_test

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"acpprod/internal/app"
)

type callbackHit struct {
	event, delivery, timestamp, signature string
	body                                  []byte
}

func startEventRuntime(t *testing.T, dbPath string, callback *httptest.Server) (*app.Access, *app.Runtime, *httptest.Server) {
	t.Helper()
	access, err := app.NewAccess(app.AccessConfig{
		ObjectRoot:    t.TempDir(),
		APIBaseURL:    "http://127.0.0.1",
		Token:         apiToken,
		WorkspaceID:   "default",
		EnvironmentID: "dev",
		Scopes:        []string{"admin:*"},
		LogWriter:     io.Discard,
	})
	if err != nil {
		t.Fatalf("NewAccess: %v", err)
	}
	rt, err := app.NewRuntime(context.Background(), app.RuntimeConfig{
		DBPath:                    dbPath,
		AgentKey:                  "fake",
		AgentArgv:                 helperArgv("resume=1"),
		EventCallbackAllowPrivate: true,
		EventCallbackClient:       callback.Client(),
	})
	if err != nil {
		t.Fatalf("NewRuntime: %v", err)
	}
	access.AttachRuntime(rt)
	if _, err := access.Health.Check(context.Background()); err != nil {
		t.Fatalf("health check: %v", err)
	}
	srv := httptest.NewServer(access.Handler())
	t.Cleanup(func() {
		srv.Close()
		rt.Close()
		access.Close()
	})
	return access, rt, srv
}

func verifySignature(t *testing.T, hit callbackHit, secret string) {
	t.Helper()
	mac := hmac.New(sha256.New, []byte(secret))
	mac.Write([]byte(hit.timestamp + "."))
	mac.Write(hit.body)
	want := "v1=" + hex.EncodeToString(mac.Sum(nil))
	if hit.signature != want {
		t.Fatalf("signature=%q want %q", hit.signature, want)
	}
}

// TestEventSubscriptionCRUDAndDelivery covers P2 end to end: HTTPS-only
// validation, secret references (not plaintext), CRUD, test delivery, live
// turn.completed delivery with HMAC, delivery history, and restart without
// replaying already-enqueued events.
func TestEventSubscriptionCRUDAndDelivery(t *testing.T) {
	t.Setenv("ACP_EVENT_SECRET", "whsec_test")
	var mu sync.Mutex
	var hits []callbackHit
	cb := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		mu.Lock()
		hits = append(hits, callbackHit{
			event: r.Header.Get("X-ACP-Event"), delivery: r.Header.Get("X-ACP-Delivery"),
			timestamp: r.Header.Get("X-ACP-Timestamp"), signature: r.Header.Get("X-ACP-Signature"),
			body: body,
		})
		mu.Unlock()
		w.WriteHeader(http.StatusOK)
	}))
	defer cb.Close()

	dbPath := filepath.Join(t.TempDir(), "event-sub.db")
	_, rt, srv := startEventRuntime(t, dbPath, cb)

	created := callJSON(t, authReq(t, "POST", srv.URL+"/v1/event-subscriptions", map[string]any{
		"url": cb.URL, "event_types": []string{"turn.completed"}, "secret": "env:ACP_EVENT_SECRET",
	}), http.StatusCreated)
	subID, _ := created["id"].(string)
	if subID == "" || created["status"] != "active" {
		t.Fatalf("created=%v", created)
	}
	if created["secret"] != "env:ACP_EVENT_SECRET" {
		t.Fatalf("secret=%v want reference", created["secret"])
	}

	list := callJSON(t, authReq(t, "GET", srv.URL+"/v1/event-subscriptions", nil), http.StatusOK)
	if rows, _ := list["data"].([]any); len(rows) != 1 {
		t.Fatalf("list=%v", list)
	}
	got := callJSON(t, authReq(t, "GET", srv.URL+"/v1/event-subscriptions/"+subID, nil), http.StatusOK)
	if got["id"] != subID {
		t.Fatalf("get=%v", got)
	}
	patched := callJSON(t, authReq(t, "PATCH", srv.URL+"/v1/event-subscriptions/"+subID,
		map[string]any{"status": "paused"}), http.StatusOK)
	if patched["status"] != "paused" {
		t.Fatalf("patch=%v", patched)
	}
	callJSON(t, authReq(t, "PATCH", srv.URL+"/v1/event-subscriptions/"+subID,
		map[string]any{"status": "active"}), http.StatusOK)

	// Test delivery: one synthetic event, signed with the resolved secret.
	callJSON(t, authReq(t, "POST", srv.URL+"/v1/event-subscriptions/"+subID+"/test", nil), http.StatusAccepted)
	if !waitCond(t, 5*time.Second, func() bool {
		mu.Lock()
		defer mu.Unlock()
		return len(hits) == 1
	}) {
		t.Fatalf("test delivery hits=%d want 1", len(hits))
	}

	// Live turn.completed: fan-out must enqueue and deliver it.
	sid := createSession(t, srv)
	callJSON(t, authReq(t, "POST", srv.URL+"/v1/sessions/"+sid+"/turns",
		map[string]any{"text": "do work"}), http.StatusAccepted)
	waitTurnCompleted(t, rt, sid, 1)
	if !waitCond(t, 5*time.Second, func() bool {
		mu.Lock()
		defer mu.Unlock()
		return len(hits) == 2
	}) {
		t.Fatalf("live delivery hits=%d want 2", len(hits))
	}

	mu.Lock()
	testHit, liveHit := hits[0], hits[1]
	mu.Unlock()
	if testHit.event != "subscription.test" {
		t.Fatalf("test event=%q", testHit.event)
	}
	if liveHit.event != "turn.completed" {
		t.Fatalf("live event=%q", liveHit.event)
	}
	verifySignature(t, testHit, "whsec_test")
	verifySignature(t, liveHit, "whsec_test")
	if testHit.delivery == "" || testHit.delivery == liveHit.delivery {
		t.Fatalf("delivery ids not unique: %q %q", testHit.delivery, liveHit.delivery)
	}

	deliveries := callJSON(t, authReq(t, "GET", srv.URL+"/v1/event-subscriptions/"+subID+"/deliveries", nil), http.StatusOK)
	rows, _ := deliveries["data"].([]any)
	if len(rows) != 2 {
		t.Fatalf("deliveries=%v", deliveries)
	}
	for _, raw := range rows {
		row, _ := raw.(map[string]any)
		if row["status"] != "delivered" {
			t.Fatalf("delivery row=%v", row)
		}
	}

	// Restart on the same DB must not replay already-enqueued deliveries.
	srv.Close()
	rt.Close()
	_, _, srv2 := startEventRuntime(t, dbPath, cb)
	time.Sleep(500 * time.Millisecond)
	mu.Lock()
	if len(hits) != 2 {
		t.Fatalf("restart replayed: hits=%d want 2", len(hits))
	}
	mu.Unlock()

	callJSON(t, authReq(t, "DELETE", srv2.URL+"/v1/event-subscriptions/"+subID, nil), http.StatusNoContent)
	callJSON(t, authReq(t, "GET", srv2.URL+"/v1/event-subscriptions/"+subID, nil), http.StatusNotFound)
	callJSON(t, authReq(t, "GET", srv2.URL+"/v1/event-subscriptions/"+subID+"/deliveries", nil), http.StatusNotFound)
}

func TestEventSubscriptionRejectsInsecureAndMissingSecret(t *testing.T) {
	t.Setenv("ACP_EVENT_SECRET", "whsec_test")
	cb := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {}))
	defer cb.Close()
	_, rt, srv := startEventRuntime(t, filepath.Join(t.TempDir(), "event-sub-bad.db"), cb)

	callJSON(t, authReq(t, "POST", srv.URL+"/v1/event-subscriptions", map[string]any{
		"url": "http://example.com/cb", "event_types": []string{"turn.completed"}, "secret": "env:ACP_EVENT_SECRET",
	}), http.StatusUnprocessableEntity)
	callJSON(t, authReq(t, "POST", srv.URL+"/v1/event-subscriptions", map[string]any{
		"url": cb.URL, "event_types": []string{"turn.completed"}, "secret": "env:DOES_NOT_EXIST",
	}), http.StatusUnprocessableEntity)
	// A raw/inline secret would be stored and echoed as plaintext; only
	// env:/file: references are accepted.
	callJSON(t, authReq(t, "POST", srv.URL+"/v1/event-subscriptions", map[string]any{
		"url": cb.URL, "event_types": []string{"turn.completed"}, "secret": "plaintext-secret",
	}), http.StatusUnprocessableEntity)
	callJSON(t, authReq(t, "POST", srv.URL+"/v1/event-subscriptions", map[string]any{
		"url": cb.URL, "event_types": []string{"turn.completed"}, "secret": "inline:plaintext-secret",
	}), http.StatusUnprocessableEntity)
	callJSON(t, authReq(t, "POST", srv.URL+"/v1/event-subscriptions", map[string]any{
		"url": cb.URL, "event_types": []string{}, "secret": "env:ACP_EVENT_SECRET",
	}), http.StatusUnprocessableEntity)

	var plaintext int
	if err := rt.DB.QueryRow(`SELECT COUNT(*) FROM event_subscription WHERE secret_ref LIKE 'plaintext%' OR secret_ref LIKE 'inline:%'`).Scan(&plaintext); err != nil {
		t.Fatalf("count secret: %v", err)
	}
	if plaintext != 0 {
		t.Fatalf("plaintext secret rows=%d want 0", plaintext)
	}
}
