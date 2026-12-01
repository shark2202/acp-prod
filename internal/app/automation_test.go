package app_test

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"io"
	"net/http"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"acpprod/internal/app"
	"acpprod/internal/ports"
)

func a2Signature(secret, ts string, body []byte) string {
	mac := hmac.New(sha256.New, []byte(secret))
	mac.Write([]byte(ts))
	mac.Write([]byte("."))
	mac.Write(body)
	return hex.EncodeToString(mac.Sum(nil))
}

func a2HookRequest(t *testing.T, url, secret string, body []byte, dedup string) *http.Request {
	t.Helper()
	ts := strconv.FormatInt(time.Now().Unix(), 10)
	req, err := http.NewRequest(http.MethodPost, url, bytes.NewReader(body))
	if err != nil {
		t.Fatalf("hook request: %v", err)
	}
	req.Header.Set("X-ACP-Timestamp", ts)
	req.Header.Set("X-ACP-Signature", a2Signature(secret, ts, body))
	req.Header.Set("Content-Type", "application/json")
	if dedup != "" {
		req.Header.Set("X-ACP-Dedup-Key", dedup)
	}
	return req
}

func a2Do(t *testing.T, req *http.Request) (int, map[string]any) {
	t.Helper()
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("%s %s: %v", req.Method, req.URL, err)
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(resp.Body)
	out := map[string]any{}
	if len(raw) > 0 {
		_ = json.Unmarshal(raw, &out)
	}
	return resp.StatusCode, out
}

func a2WaitFor(t *testing.T, d time.Duration, what string, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(d)
	for time.Now().Before(deadline) {
		if cond() {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("timed out waiting for %s", what)
}

// a2CountTurnCompleted counts turns that actually finished on the agent, not
// merely enqueued. Asserting on completion (A2-5 test strength) catches an
// ingress that returns 202 without ever running the turn.
func a2CountTurnCompleted(t *testing.T, rt *app.Runtime, sessionID string) int {
	t.Helper()
	ctx := context.Background()
	from := uint64(0)
	count := 0
	for {
		evs, next, err := rt.EventLog.Read(ctx, from, 500, ports.Filter{
			SessionID: sessionID, TypePrefix: "turn.",
		})
		if err != nil {
			t.Fatalf("read events: %v", err)
		}
		for _, e := range evs {
			if e.Type == "turn.completed" {
				count++
			}
		}
		if len(evs) == 0 || next < from {
			break
		}
		from = next + 1
	}
	return count
}

// a2DeliveryStatus polls the delivery projection until status equals want.
func a2DeliveryStatus(t *testing.T, rt *app.Runtime, deliveryID, want string) {
	t.Helper()
	a2WaitFor(t, 5*time.Second, "delivery status "+want, func() bool {
		items, err := rt.Webhook.ListDeliveries(context.Background(),
			ports.EnvScope{WorkspaceID: "default", EnvironmentID: "dev"}, 100)
		if err != nil {
			return false
		}
		for _, m := range items {
			if m["delivery_id"] == deliveryID {
				return m["status"] == want
			}
		}
		return false
	})
}

func a2HasEvent(t *testing.T, rt *app.Runtime, typ string) bool {
	t.Helper()
	ctx := context.Background()
	from := uint64(0)
	for {
		evs, next, err := rt.EventLog.Read(ctx, from, 1000, ports.Filter{})
		if err != nil {
			t.Fatalf("read events: %v", err)
		}
		for _, e := range evs {
			if e.Type == typ {
				return true
			}
		}
		if len(evs) == 0 || next < from {
			return false
		}
		from = next + 1
	}
}

// a2HasEventField reports whether an event of typ exists whose Data[key] equals
// value. Used to wait for a specific projection commit signal (e.g. trigger.fired
// for one trigger id) instead of racing a fast turn completion.
func a2HasEventField(t *testing.T, rt *app.Runtime, typ, key, value string) bool {
	t.Helper()
	ctx := context.Background()
	from := uint64(0)
	for {
		evs, next, err := rt.EventLog.Read(ctx, from, 1000, ports.Filter{})
		if err != nil {
			t.Fatalf("read events: %v", err)
		}
		for _, e := range evs {
			if e.Type != typ {
				continue
			}
			if s, _ := e.Data[key].(string); s == value {
				return true
			}
		}
		if len(evs) == 0 || next < from {
			return false
		}
		from = next + 1
	}
}

// TestA2_WebhookAndTriggerEndToEnd drives A2-1/A2-2/A2-5 over the real access
// plane, real supervisor and real scheduler loop:
//   - signed POST /hooks/{key} (no Bearer) -> 202 -> a turn is injected;
//   - bad signature -> 401; duplicate dedup_key -> same delivery, no second turn;
//   - non-matching payload -> no_match; replay -> injects without re-verifying;
//   - trigger CRUD via /v1 and manual run stay consistent with scheduler state.
func TestA2_WebhookAndTriggerEndToEnd(t *testing.T) {
	_, rt, srv := startRuntime(t, filepath.Join(t.TempDir(), "acp.db"), helperArgv("resume=1"))
	ctx, cancel := context.WithTimeout(context.Background(), 40*time.Second)
	defer cancel()

	sess := callJSON(t, authReq(t, "POST", srv.URL+"/v1/sessions", map[string]any{"agent": "fake"}), http.StatusCreated)
	sid, _ := sess["session_id"].(string)
	if sid == "" {
		t.Fatalf("no session id: %v", sess)
	}

	// /v1 still requires Bearer; /hooks must not.
	resp, err := http.Post(srv.URL+"/v1/triggers", "application/json", strings.NewReader(`{}`))
	if err != nil {
		t.Fatalf("unauthenticated /v1: %v", err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("unauth /v1/triggers status=%d want 401", resp.StatusCode)
	}
	code, _ := a2Do(t, a2HookRequest(t, srv.URL+"/hooks/whk_missing", "s", []byte(`{}`), ""))
	if code != http.StatusNotFound {
		t.Fatalf("unknown hook status=%d want 404", code)
	}

	ep := callJSON(t, authReq(t, "POST", srv.URL+"/v1/webhooks", map[string]any{
		"name": "ci", "secret": "hook-secret",
	}), http.StatusCreated)
	epKey, _ := ep["endpoint_key"].(string)
	if epKey == "" {
		t.Fatalf("no endpoint_key: %v", ep)
	}
	hookURL := srv.URL + "/hooks/" + epKey

	trg := callJSON(t, authReq(t, "POST", srv.URL+"/v1/triggers", map[string]any{
		"name": "ci-fix", "type": "webhook",
		"target": map[string]any{"kind": "session", "session": sid},
		"webhook_filter": map[string]any{
			"endpoint": epKey,
			"method":   "POST",
			"conditions": []any{
				map[string]any{"path": "$.conclusion", "equals": "failure"},
			},
		},
		"prompt_template": "fix run {{payload.run_id}}",
		"payload_mode":    "json_block",
	}), http.StatusCreated)
	trgID, _ := trg["id"].(string)

	body := []byte(`{"conclusion":"failure","run_id":42}`)
	code, out := a2Do(t, a2HookRequest(t, hookURL, "hook-secret", body, "ci-42"))
	if code != http.StatusAccepted || out["status"] != "accepted" {
		t.Fatalf("signed hook: status=%d body=%v", code, out)
	}
	deliveryID, _ := out["delivery_id"].(string)
	if deliveryID == "" {
		t.Fatalf("hook response has no delivery_id: %v", out)
	}
	a2WaitFor(t, 5*time.Second, "first completed turn", func() bool {
		return a2CountTurnCompleted(t, rt, sid) == 1
	})
	// The delivery records which trigger matched (endpoint+method+JSONPath).
	deliveries, err := rt.Webhook.ListDeliveries(ctx, ports.EnvScope{WorkspaceID: "default", EnvironmentID: "dev"}, 10)
	if err != nil {
		t.Fatalf("list deliveries: %v", err)
	}
	var recorded map[string]any
	for _, m := range deliveries {
		if m["delivery_id"] == deliveryID {
			recorded = m
		}
	}
	if recorded == nil || recorded["status"] != "injected" {
		t.Fatalf("delivery not injected: %v", recorded)
	}
	trigs, _ := recorded["matched_triggers"].([]string)
	if len(trigs) != 1 || trigs[0] != trgID {
		t.Fatalf("matched_triggers=%v want [%s]", trigs, trgID)
	}

	// Bad signature is rejected and injects nothing.
	code, _ = a2Do(t, a2HookRequest(t, hookURL, "wrong-secret", body, "ci-bad"))
	if code != http.StatusUnauthorized {
		t.Fatalf("bad signature status=%d want 401", code)
	}

	// Duplicate dedup_key returns the same delivery and does not re-run the turn.
	code, dup := a2Do(t, a2HookRequest(t, hookURL, "hook-secret", body, "ci-42"))
	if code != http.StatusAccepted || dup["status"] != "duplicate" {
		t.Fatalf("duplicate: status=%d body=%v", code, dup)
	}
	if dup["delivery_id"] != deliveryID {
		t.Fatalf("duplicate delivery_id=%v want %s", dup["delivery_id"], deliveryID)
	}
	time.Sleep(100 * time.Millisecond)
	if n := a2CountTurnCompleted(t, rt, sid); n != 1 {
		t.Fatalf("duplicate injected another turn: %d completed", n)
	}

	// Non-matching payload is accepted (durable) then classified no_match by the
	// async worker without injecting.
	code, noMatch := a2Do(t, a2HookRequest(t, hookURL, "hook-secret",
		[]byte(`{"conclusion":"success"}`), "ci-43"))
	if code != http.StatusAccepted || noMatch["status"] != "accepted" {
		t.Fatalf("no_match enqueue: status=%d body=%v", code, noMatch)
	}
	noMatchID, _ := noMatch["delivery_id"].(string)
	if noMatchID == "" {
		t.Fatalf("no_match delivery has no delivery_id: %v", noMatch)
	}
	a2DeliveryStatus(t, rt, noMatchID, "no_match")
	if n := a2CountTurnCompleted(t, rt, sid); n != 1 {
		t.Fatalf("no_match injected a turn: %d completed", n)
	}

	// Replay re-injects without re-verifying the signature (W7). Rotate the
	// secret first (through the HTTP PATCH surface) so a re-verification would
	// fail.
	rotated := callJSON(t, authReq(t, "PATCH", srv.URL+"/v1/webhooks/"+ep["id"].(string),
		map[string]any{"secret": "rotated"}), http.StatusOK)
	if _, leaked := rotated["secret"]; leaked {
		t.Fatalf("webhook detail leaked secret: %v", rotated)
	}
	code, replayed := a2Do(t, authReq(t, "POST",
		srv.URL+"/v1/webhook-deliveries/"+deliveryID+"/replay", map[string]any{}))
	if code != http.StatusAccepted {
		t.Fatalf("replay status=%d body=%v", code, replayed)
	}
	a2WaitFor(t, 5*time.Second, "replayed turn", func() bool {
		return a2CountTurnCompleted(t, rt, sid) == 2
	})
	if !a2HasEvent(t, rt, "webhook.matched") || !a2HasEvent(t, rt, "webhook.replay") {
		t.Fatalf("expected webhook.matched and webhook.replay events")
	}

	// Manual trigger run keeps the API projection consistent with the scheduler
	// (A2-5/S6/S7).
	manual := callJSON(t, authReq(t, "POST", srv.URL+"/v1/triggers", map[string]any{
		"name": "adhoc", "type": "manual",
		"target":          map[string]any{"kind": "session", "session": sid},
		"prompt_template": "manual run",
	}), http.StatusCreated)
	manualID, _ := manual["id"].(string)
	before := a2CountTurnCompleted(t, rt, sid)
	run := callJSON(t, authReq(t, "POST", srv.URL+"/v1/triggers/"+manualID+"/run",
		map[string]any{"payload": map[string]any{"repo": "acme/app"}}), http.StatusAccepted)
	if run["run_id"] == "" {
		t.Fatalf("run endpoint returned no run_id: %v", run)
	}
	a2WaitFor(t, 5*time.Second, "manual run injection", func() bool {
		return a2CountTurnCompleted(t, rt, sid) == before+1
	})
	// The run_count/last_run_at projection is committed by markInjected, which
	// emits trigger.fired only after COMMIT. A fast fake agent can finish the
	// turn before that commit lands, so order the read on the projection signal
	// instead of racing turn.completed (A2-5 deterministic regression).
	a2WaitFor(t, 5*time.Second, "manual run projection (trigger.fired)", func() bool {
		return a2HasEventField(t, rt, "trigger.fired", "trigger_id", manualID)
	})

	got := callJSON(t, authReq(t, "GET", srv.URL+"/v1/triggers/"+manualID, nil), http.StatusOK)
	if got["run_count"] != float64(1) {
		t.Fatalf("run_count=%v want 1", got["run_count"])
	}
	if got["last_run_at"] == nil {
		t.Fatalf("last_run_at not set: %v", got)
	}
	list := callJSON(t, authReq(t, "GET", srv.URL+"/v1/triggers", nil), http.StatusOK)
	items, _ := list["triggers"].([]any)
	var listed map[string]any
	for _, raw := range items {
		m, _ := raw.(map[string]any)
		if m["id"] == manualID {
			listed = m
		}
	}
	if listed == nil || listed["run_count"] != got["run_count"] || listed["last_run_at"] != got["last_run_at"] {
		t.Fatalf("list/detail disagree: list=%v detail=%v", listed, got)
	}

	// Delete is reflected immediately (404 after).
	resp, err = http.DefaultClient.Do(authReq(t, "DELETE", srv.URL+"/v1/triggers/"+manualID, nil))
	if err != nil {
		t.Fatalf("delete: %v", err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusNoContent {
		t.Fatalf("delete status=%d want 204", resp.StatusCode)
	}
	code, _ = a2Do(t, authReq(t, "GET", srv.URL+"/v1/triggers/"+manualID, nil))
	if code != http.StatusNotFound {
		t.Fatalf("get after delete status=%d want 404", code)
	}

	// Webhook endpoint DELETE through the access plane is reflected immediately.
	resp, err = http.DefaultClient.Do(authReq(t, "DELETE", srv.URL+"/v1/webhooks/"+ep["id"].(string), nil))
	if err != nil {
		t.Fatalf("delete webhook: %v", err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusNoContent {
		t.Fatalf("delete webhook status=%d want 204", resp.StatusCode)
	}
	code, _ = a2Do(t, authReq(t, "GET", srv.URL+"/v1/webhooks/"+ep["id"].(string), nil))
	if code != http.StatusNotFound {
		t.Fatalf("get webhook after delete status=%d want 404", code)
	}
}
