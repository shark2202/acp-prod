package app_test

import (
	"net/http"
	"path/filepath"
	"testing"
	"time"
)

// GET /v1/sessions/{id}/snapshot is a struct projection (ports.SessionSnapshot)
// and must expose the full snake_case usage block, matching /v1/usage.
func TestSnapshotExposesSnakeCaseUsage(t *testing.T) {
	t.Setenv("ACP_PROD_PRICING_JSON", `{"prices":{"*":{"input_per_mtok":1.0,"output_per_mtok":2.0,"currency":"USD","source":"https://example.test/pricing","fetched_at":"2026-12-18"}}}`)
	dbPath := filepath.Join(t.TempDir(), "snapshot-usage.db")
	_, rt, srv := startRuntime(t, dbPath, helperArgv())
	sid := createSession(t, srv)
	callJSON(t, authReq(t, "POST", srv.URL+"/v1/sessions/"+sid+"/turns", map[string]any{"text": "work"}), http.StatusAccepted)
	waitTurnCompleted(t, rt, sid, 1)
	if !waitCond(t, 3*time.Second, func() bool {
		snap := callJSON(t, authReq(t, "GET", srv.URL+"/v1/sessions/"+sid+"/snapshot", nil), http.StatusOK)
		usage, _ := snap["usage"].(map[string]any)
		_, ok := usage["tokens_reported"]
		return ok
	}) {
		t.Fatal("snapshot never exposed usage")
	}
	snap := callJSON(t, authReq(t, "GET", srv.URL+"/v1/sessions/"+sid+"/snapshot", nil), http.StatusOK)
	if snap["session_id"] != sid {
		t.Fatalf("snapshot session_id=%v want %s", snap["session_id"], sid)
	}
	usage, ok := snap["usage"].(map[string]any)
	if !ok {
		t.Fatalf("snapshot missing usage object: %v", snap)
	}
	for _, key := range []string{"input_tokens", "output_tokens", "tokens_reported", "cost_status", "cost_usd", "currency"} {
		if _, ok := usage[key]; !ok {
			t.Fatalf("snapshot usage missing %q: %v", key, usage)
		}
	}
	if usage["tokens_reported"] != true {
		t.Fatalf("tokens_reported=%v want true for a reporting fake agent", usage["tokens_reported"])
	}
	if usage["cost_status"] != "ok" {
		t.Fatalf("cost_status=%v want ok", usage["cost_status"])
	}
	if _, leaked := snap["SessionID"]; leaked {
		t.Fatalf("snapshot leaks Go field name: %v", snap)
	}
}
