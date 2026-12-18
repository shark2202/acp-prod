package app_test

import (
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"testing"
	"time"
)

func snapshotAndUsage(t *testing.T, srv *httptest.Server, sid string) (map[string]any, map[string]any) {
	t.Helper()
	snap := callJSON(t, authReq(t, "GET", srv.URL+"/v1/sessions/"+sid+"/snapshot", nil), http.StatusOK)
	usage, _ := snap["usage"].(map[string]any)
	return snap, usage
}

func usageBucketFor(t *testing.T, srv *httptest.Server, sid string) map[string]any {
	t.Helper()
	for _, m := range usageBuckets(t, srv, "session") {
		if m["key"] == sid {
			return m
		}
	}
	return nil
}

// snapshot and /v1/usage must agree on unreported semantics: cost_usd is null
// (never 0) and tokens are marked unreported, with identical context naming.
func TestSnapshotUsageMatchesUnreported(t *testing.T) {
	dbPath := filepath.Join(t.TempDir(), "snap-unreported.db")
	_, rt, srv := startRuntime(t, dbPath, helperArgv("omit-usage=1"))
	sid := createSession(t, srv)
	callJSON(t, authReq(t, "POST", srv.URL+"/v1/sessions/"+sid+"/turns", map[string]any{"text": "work"}), http.StatusAccepted)
	waitTurnCompleted(t, rt, sid, 1)
	if !waitCond(t, 5*time.Second, func() bool {
		_, usage := snapshotAndUsage(t, srv, sid)
		return usage["tokens_reported"] == false
	}) {
		t.Fatal("snapshot never exposed unreported usage")
	}
	_, snapUsage := snapshotAndUsage(t, srv, sid)
	var bucket map[string]any
	if !waitCond(t, 5*time.Second, func() bool {
		bucket = usageBucketFor(t, srv, sid)
		return bucket != nil
	}) {
		t.Fatal("usage bucket never appeared")
	}
	if snapUsage["tokens_reported"] != false {
		t.Fatalf("snapshot tokens_reported=%v want false", snapUsage["tokens_reported"])
	}
	if got, ok := snapUsage["cost_usd"]; !ok || got != nil {
		t.Fatalf("snapshot cost_usd=%v want null for unreported usage", got)
	}
	if snapUsage["cost_status"] != "unreported_tokens" || bucket["cost_status"] != "unreported_tokens" {
		t.Fatalf("cost_status mismatch snapshot=%v usage=%v", snapUsage["cost_status"], bucket["cost_status"])
	}
	if bucket["cost_usd"] != nil {
		t.Fatalf("/v1/usage cost_usd=%v want null", bucket["cost_usd"])
	}
	if snapUsage["input_tokens"] != float64(0) || snapUsage["output_tokens"] != float64(0) {
		t.Fatalf("unreported token counters should be 0 with tokens_reported=false: %v", snapUsage)
	}
	// context naming must be identical on both surfaces
	for _, k := range []string{"context_used", "context_size"} {
		if _, ok := snapUsage[k]; !ok {
			t.Fatalf("snapshot missing %q: %v", k, snapUsage)
		}
		if _, ok := bucket[k]; !ok {
			t.Fatalf("/v1/usage missing %q: %v", k, bucket)
		}
	}
	if _, old := bucket["context_tokens"]; old {
		t.Fatalf("/v1/usage still exposes legacy context_tokens: %v", bucket)
	}
}

// reported + priced usage: snapshot and /v1/usage carry the same amount and
// context numbers, and cost_usd is a real number only here.
func TestSnapshotUsageMatchesReportedPriced(t *testing.T) {
	t.Setenv("ACP_PROD_PRICING_JSON", `{"prices":{"*":{"input_per_mtok":1.0,"output_per_mtok":2.0,"currency":"USD","source":"https://example.test/pricing","fetched_at":"2026-12-18"}}}`)
	dbPath := filepath.Join(t.TempDir(), "snap-priced.db")
	_, rt, srv := startRuntime(t, dbPath, helperArgv())
	sid := createSession(t, srv)
	callJSON(t, authReq(t, "POST", srv.URL+"/v1/sessions/"+sid+"/turns", map[string]any{"text": "work"}), http.StatusAccepted)
	waitTurnCompleted(t, rt, sid, 1)
	if !waitCond(t, 5*time.Second, func() bool {
		_, usage := snapshotAndUsage(t, srv, sid)
		return usage["cost_status"] == "ok"
	}) {
		t.Fatal("snapshot never exposed priced usage")
	}
	_, snapUsage := snapshotAndUsage(t, srv, sid)
	var bucket map[string]any
	if !waitCond(t, 5*time.Second, func() bool {
		bucket = usageBucketFor(t, srv, sid)
		return bucket != nil && bucket["cost_status"] == "ok"
	}) {
		t.Fatal("usage bucket never became priced")
	}
	if snapUsage["cost_usd"] == nil || snapUsage["cost_usd"] == float64(0) {
		t.Fatalf("snapshot cost_usd=%v want a positive amount", snapUsage["cost_usd"])
	}
	if snapUsage["cost_usd"] != bucket["cost_usd"] {
		t.Fatalf("cost mismatch snapshot=%v usage=%v", snapUsage["cost_usd"], bucket["cost_usd"])
	}
	if snapUsage["cost_status"] != "ok" || bucket["cost_status"] != "ok" {
		t.Fatalf("cost_status mismatch: %v / %v", snapUsage["cost_status"], bucket["cost_status"])
	}
	for _, k := range []string{"input_tokens", "output_tokens", "tokens_reported", "context_used", "context_size"} {
		if snapUsage[k] != bucket[k] {
			t.Fatalf("%s mismatch snapshot=%v usage=%v", k, snapUsage[k], bucket[k])
		}
	}
}
