package app_test

import (
	"context"
	"database/sql"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"testing"
	"time"
)

// TestA2_3_RestartKeepsDeliveryAndDoesNotRerun verifies A2-3 end to end:
// a delivery accepted before a restart is still persisted afterwards, its
// duplicate is still de-duplicated (no second turn), and the trigger's run state
// is unchanged by the restart.
func TestA2_3_RestartKeepsDeliveryAndDoesNotRerun(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 40*time.Second)
	defer cancel()
	dbPath := filepath.Join(t.TempDir(), "acp.db")
	argv := helperArgv("resume=1")

	_, rt1, srv1 := startRuntime(t, dbPath, argv)

	sess := callJSON(t, authReq(t, "POST", srv1.URL+"/v1/sessions", map[string]any{"agent": "fake"}), http.StatusCreated)
	sid, _ := sess["session_id"].(string)
	ep := callJSON(t, authReq(t, "POST", srv1.URL+"/v1/webhooks", map[string]any{
		"name": "ci", "secret": "restart-secret",
	}), http.StatusCreated)
	epKey, _ := ep["endpoint_key"].(string)
	trg := callJSON(t, authReq(t, "POST", srv1.URL+"/v1/triggers", map[string]any{
		"name":            "ci",
		"type":            "webhook",
		"target":          map[string]any{"kind": "session", "session": sid},
		"webhook_filter":  map[string]any{"endpoint": epKey},
		"prompt_template": "go {{payload.seq}}",
	}), http.StatusCreated)
	trgID, _ := trg["id"].(string)

	body := []byte(`{"seq":1}`)
	code, out := a2Do(t, a2HookRequest(t, srv1.URL+"/hooks/"+epKey, "restart-secret", body, "restart-1"))
	if code != http.StatusAccepted || out["status"] != "accepted" {
		t.Fatalf("initial hook: status=%d body=%v", code, out)
	}
	deliveryID, _ := out["delivery_id"].(string)
	a2WaitFor(t, 5*time.Second, "initial turn", func() bool {
		return a2CountTurnCompleted(t, rt1, sid) == 1
	})
	before := callJSON(t, authReq(t, "GET", srv1.URL+"/v1/triggers/"+trgID, nil), http.StatusOK)
	runCountBefore := before["run_count"]
	lastRunBefore := before["last_run_at"]

	// Simulate a process restart: the runtime kills agents and closes the DB.
	rt1.Close()

	_, rt2, srv2 := startRuntime(t, dbPath, argv)

	var stored int
	if err := rt2.DB.QueryRowContext(ctx,
		`SELECT COUNT(*) FROM webhook_delivery WHERE id = ?`, deliveryID).Scan(&stored); err != nil {
		t.Fatalf("query delivery after restart: %v", err)
	}
	if stored != 1 {
		t.Fatalf("delivery %s lost across restart (count=%d)", deliveryID, stored)
	}

	after := callJSON(t, authReq(t, "GET", srv2.URL+"/v1/triggers/"+trgID, nil), http.StatusOK)
	if after["run_count"] != runCountBefore || after["last_run_at"] != lastRunBefore {
		t.Fatalf("restart changed trigger state: before=%v after=%v", before, after)
	}

	// The same dedup key is still recognised as a duplicate after restart and
	// injects nothing.
	queuedBefore := a2CountTurnCompleted(t, rt2, sid)
	code, dup := a2Do(t, a2HookRequest(t, srv2.URL+"/hooks/"+epKey, "restart-secret", body, "restart-1"))
	if code != http.StatusAccepted || dup["status"] != "duplicate" {
		t.Fatalf("duplicate after restart: status=%d body=%v", code, dup)
	}
	if dup["delivery_id"] != deliveryID {
		t.Fatalf("duplicate delivery_id=%v want %s", dup["delivery_id"], deliveryID)
	}
	time.Sleep(100 * time.Millisecond)
	if got := a2CountTurnCompleted(t, rt2, sid); got != queuedBefore {
		t.Fatalf("duplicate after restart injected a turn: %d -> %d", queuedBefore, got)
	}
}

// TestA2_5_TriggerProjectionMatchesDB verifies A2-5 at the state level: the API
// projection of a trigger is exactly the persisted row for the S7 state fields
// (next_run_at, scheduled_for, run_count, completed, enabled, last_error).
func TestA2_5_TriggerProjectionMatchesDB(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	_, rt, srv := startRuntime(t, filepath.Join(t.TempDir(), "acp.db"), helperArgv("resume=1"))

	sess := callJSON(t, authReq(t, "POST", srv.URL+"/v1/sessions", map[string]any{"agent": "fake"}), http.StatusCreated)
	sid, _ := sess["session_id"].(string)

	at := time.Now().Add(time.Hour).UTC().Format(time.RFC3339)
	trg := callJSON(t, authReq(t, "POST", srv.URL+"/v1/triggers", map[string]any{
		"name":            "later",
		"type":            "schedule",
		"target":          map[string]any{"kind": "session", "session": sid},
		"schedule":        map[string]any{"at": at},
		"prompt_template": "x",
	}), http.StatusCreated)
	trgID, _ := trg["id"].(string)

	got := callJSON(t, authReq(t, "GET", srv.URL+"/v1/triggers/"+trgID, nil), http.StatusOK)

	var (
		next, scheduled, lastRun, lastError sql.NullString
		runCount, completed, enabled        int
	)
	if err := rt.DB.QueryRowContext(ctx, `
		SELECT next_run_at, scheduled_for, last_run_at, last_error, run_count, completed, enabled
		  FROM trigger WHERE id = ?`, trgID).
		Scan(&next, &scheduled, &lastRun, &lastError, &runCount, &completed, &enabled); err != nil {
		t.Fatalf("query trigger row: %v", err)
	}
	checks := []struct {
		name string
		api  any
		row  any
	}{
		{"next_run_at", got["next_run_at"], nullToAny(next)},
		{"scheduled_for", got["scheduled_for"], nullToAny(scheduled)},
		{"last_run_at", got["last_run_at"], nullToAny(lastRun)},
		{"run_count", got["run_count"], float64(runCount)},
		{"completed", got["completed"], completed != 0},
		{"enabled", got["enabled"], enabled != 0},
	}
	// last_error is projected as "" when the column is NULL, so compare the
	// normalized string form rather than nil vs "".
	if apiErr, _ := got["last_error"].(string); apiErr != lastError.String {
		t.Fatalf("A2-5 projection mismatch last_error: api=%q db=%q", apiErr, lastError.String)
	}
	for _, c := range checks {
		if c.api != c.row {
			t.Fatalf("A2-5 projection mismatch %s: api=%v (type %T) db=%v (type %T)",
				c.name, c.api, c.api, c.row, c.row)
		}
	}

	// Cross-environment reads are still 404, never revealing existence.
	resp, err := http.DefaultClient.Do(authReq(t, "GET",
		srv.URL+"/v1/triggers/"+trgID+"?environment_id=prod", nil))
	if err != nil {
		t.Fatalf("cross-env request: %v", err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusNotFound {
		t.Fatalf("cross-env trigger status=%d want 404", resp.StatusCode)
	}
}

// TestA2_AdminHTTPSurface exercises the remaining admin routes through the real
// access plane: trigger PATCH, webhook PATCH/DELETE and delivery listing.
func TestA2_AdminHTTPSurface(t *testing.T) {
	_, rt, srv := startRuntime(t, filepath.Join(t.TempDir(), "acp.db"), helperArgv("resume=1"))

	sess := callJSON(t, authReq(t, "POST", srv.URL+"/v1/sessions", map[string]any{"agent": "fake"}), http.StatusCreated)
	sid, _ := sess["session_id"].(string)

	ep := callJSON(t, authReq(t, "POST", srv.URL+"/v1/webhooks", map[string]any{
		"name": "ci", "secret": "admin-secret",
	}), http.StatusCreated)
	epID, _ := ep["id"].(string)
	epKey, _ := ep["endpoint_key"].(string)
	hook := srv.URL + "/hooks/" + epKey
	trg := callJSON(t, authReq(t, "POST", srv.URL+"/v1/triggers", map[string]any{
		"name":            "ci",
		"type":            "webhook",
		"target":          map[string]any{"kind": "session", "session": sid},
		"webhook_filter":  map[string]any{"endpoint": epKey},
		"prompt_template": "go",
	}), http.StatusCreated)
	trgID, _ := trg["id"].(string)

	if code, out := a2Do(t, a2HookRequest(t, hook, "admin-secret", []byte(`{"seq":1}`), "admin-1")); code != http.StatusAccepted || out["status"] != "accepted" {
		t.Fatalf("hook: status=%d body=%v", code, out)
	}
	a2WaitFor(t, 5*time.Second, "turn completed", func() bool {
		return a2CountTurnCompleted(t, rt, sid) == 1
	})

	list := callJSON(t, authReq(t, "GET", srv.URL+"/v1/webhook-deliveries", nil), http.StatusOK)
	items, _ := list["deliveries"].([]any)
	if len(items) != 1 {
		t.Fatalf("deliveries=%d want 1: %v", len(items), list)
	}

	patched := callJSON(t, authReq(t, "PATCH", srv.URL+"/v1/webhooks/"+epID, map[string]any{"name": "renamed"}), http.StatusOK)
	if patched["name"] != "renamed" {
		t.Fatalf("webhook patch name=%v want renamed", patched["name"])
	}

	trgPatched := callJSON(t, authReq(t, "PATCH", srv.URL+"/v1/triggers/"+trgID, map[string]any{"enabled": false}), http.StatusOK)
	if trgPatched["enabled"] != false {
		t.Fatalf("trigger patch enabled=%v want false", trgPatched["enabled"])
	}

	resp, err := http.DefaultClient.Do(authReq(t, "DELETE", srv.URL+"/v1/webhooks/"+epID, nil))
	if err != nil {
		t.Fatalf("delete webhook: %v", err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusNoContent {
		t.Fatalf("delete webhook status=%d want 204", resp.StatusCode)
	}
	if code, _ := a2Do(t, authReq(t, "GET", srv.URL+"/v1/webhooks/"+epID, nil)); code != http.StatusNotFound {
		t.Fatalf("get deleted webhook status=%d want 404", code)
	}
}

// TestA2_5_FileConfigProjectsIntoTriggerTable verifies A2-5 convergence end to
// end: a trigger defined in the authoritative file config is projected into the
// same trigger row the API reads, re-applying is idempotent, and every state
// field the API projects — next_run_at/scheduled_for/last_run_at/run_count/
// last_error/completed — matches the DB row on both GET and LIST after a run.
func TestA2_5_FileConfigProjectsIntoTriggerTable(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 40*time.Second)
	defer cancel()
	configDir := t.TempDir()
	writeTriggers := func(sessionID string) {
		body := fmt.Sprintf(`{
  "version": 1,
  "items": [
    {"key": "nightly", "name": "Nightly",
     "spec": {
       "type": "schedule",
       "target": {"kind": "session", "session": %q},
       "schedule": {"interval_seconds": 3600, "concurrency": "queue", "misfire_policy": "skip"},
       "prompt_template": "nightly {{trigger.name}}"
     }}
  ]
}`, sessionID)
		if err := os.WriteFile(filepath.Join(configDir, "triggers.json"), []byte(body), 0o644); err != nil {
			t.Fatalf("write triggers.json: %v", err)
		}
	}
	writeTriggers("sess_seed")
	_, rt, srv := startRuntimeConfig(t, filepath.Join(t.TempDir(), "acp.db"), helperArgv("resume=1"), configDir)

	// Projected at startup: exactly one row, addressed by the file key.
	list := callJSON(t, authReq(t, "GET", srv.URL+"/v1/triggers", nil), http.StatusOK)
	items, _ := list["triggers"].([]any)
	if len(items) != 1 {
		t.Fatalf("projected triggers=%d want 1: %v", len(items), list)
	}
	first, _ := items[0].(map[string]any)
	trgID, _ := first["id"].(string)
	if first["key"] != "nightly" || trgID == "" {
		t.Fatalf("unexpected projected trigger: %v", first)
	}

	// Retarget the file at a real session and re-apply twice: the second apply is
	// a no-op for identity/state (one row, no duplicate, no re-materialization).
	sess := callJSON(t, authReq(t, "POST", srv.URL+"/v1/sessions", map[string]any{"agent": "fake"}), http.StatusCreated)
	sid, _ := sess["session_id"].(string)
	writeTriggers(sid)
	if err := rt.ApplyConfig(ctx); err != nil {
		t.Fatalf("ApplyConfig (retarget): %v", err)
	}
	if err := rt.ApplyConfig(ctx); err != nil {
		t.Fatalf("ApplyConfig (idempotent): %v", err)
	}
	again := callJSON(t, authReq(t, "GET", srv.URL+"/v1/triggers", nil), http.StatusOK)
	if n := len(again["triggers"].([]any)); n != 1 {
		t.Fatalf("re-apply duplicated the trigger: %d rows", n)
	}

	// Force one run so last_run_at/run_count become non-null on the same row.
	run := callJSON(t, authReq(t, "POST", srv.URL+"/v1/triggers/"+trgID+"/run", map[string]any{}), http.StatusAccepted)
	if run["run_id"] == "" {
		t.Fatalf("run endpoint returned no run_id: %v", run)
	}
	a2WaitFor(t, 5*time.Second, "projected trigger run", func() bool {
		var last sql.NullString
		var rc int
		if err := rt.DB.QueryRowContext(ctx,
			`SELECT last_run_at, run_count FROM trigger WHERE id = ?`, trgID).Scan(&last, &rc); err != nil {
			return false
		}
		return rc == 1 && last.Valid
	})
	// A post-run apply must preserve the run state it does not own.
	if err := rt.ApplyConfig(ctx); err != nil {
		t.Fatalf("ApplyConfig (post-run): %v", err)
	}

	detail := callJSON(t, authReq(t, "GET", srv.URL+"/v1/triggers/"+trgID, nil), http.StatusOK)
	listAfter := callJSON(t, authReq(t, "GET", srv.URL+"/v1/triggers", nil), http.StatusOK)
	var listItem map[string]any
	for _, raw := range listAfter["triggers"].([]any) {
		m, _ := raw.(map[string]any)
		if m["id"] == trgID {
			listItem = m
		}
	}
	if listItem == nil {
		t.Fatalf("projected trigger missing from LIST: %v", listAfter)
	}

	var next, scheduled, lastRun, lastErr sql.NullString
	var rc, completed int
	if err := rt.DB.QueryRowContext(ctx, `
		SELECT next_run_at, scheduled_for, last_run_at, last_error, run_count, completed
		  FROM trigger WHERE id = ?`, trgID).
		Scan(&next, &scheduled, &lastRun, &lastErr, &rc, &completed); err != nil {
		t.Fatalf("query trigger row: %v", err)
	}
	fields := []struct {
		name     string
		api, lis any
		db       any
	}{
		{"next_run_at", detail["next_run_at"], listItem["next_run_at"], nullToAny(next)},
		{"scheduled_for", detail["scheduled_for"], listItem["scheduled_for"], nullToAny(scheduled)},
		{"last_run_at", detail["last_run_at"], listItem["last_run_at"], nullToAny(lastRun)},
		{"run_count", detail["run_count"], listItem["run_count"], float64(rc)},
		{"completed", detail["completed"], listItem["completed"], completed != 0},
	}
	for _, f := range fields {
		if f.api != f.db {
			t.Fatalf("A2-5 file/DB mismatch %s: GET=%v DB=%v", f.name, f.api, f.db)
		}
		if f.lis != f.db {
			t.Fatalf("A2-5 file/DB mismatch %s: LIST=%v DB=%v", f.name, f.lis, f.db)
		}
	}
	// last_error projects as "" when the column is NULL; compare normalized forms.
	apiErrDetail, _ := detail["last_error"].(string)
	apiErrList, _ := listItem["last_error"].(string)
	if apiErrDetail != lastErr.String || apiErrList != lastErr.String {
		t.Fatalf("A2-5 last_error mismatch: GET=%q LIST=%q DB=%q", apiErrDetail, apiErrList, lastErr.String)
	}
	if detail["last_run_at"] == nil {
		t.Fatalf("last_run_at not projected after run: %v", detail)
	}
}

func nullToAny(n sql.NullString) any {
	if !n.Valid {
		return nil
	}
	return n.String
}
