package app_test

import (
	"context"
	"net/http"
	"path/filepath"
	"testing"
	"time"
)

func usageBucketByKey(t *testing.T, srv interface{ URL() string }, _ string) {}

// unreported usage must never be accounted as zero consumption.
func TestUsageUnreportedIsNotZero(t *testing.T) {
	dbPath := filepath.Join(t.TempDir(), "usage-unreported.db")
	_, rt, srv := startRuntime(t, dbPath, helperArgv("omit-usage=1"))
	sid := createSession(t, srv)
	callJSON(t, authReq(t, "POST", srv.URL+"/v1/sessions/"+sid+"/turns", map[string]any{"text": "work"}), http.StatusAccepted)
	waitTurnCompleted(t, rt, sid, 1)
	if !waitCond(t, 5*time.Second, func() bool {
		for _, m := range usageBuckets(t, srv, "session") {
			if m["key"] == sid {
				return true
			}
		}
		return false
	}) {
		t.Fatal("usage bucket never appeared")
	}
	var found map[string]any
	for _, m := range usageBuckets(t, srv, "session") {
		if m["key"] == sid {
			found = m
		}
	}
	if found == nil {
		t.Fatal("missing session bucket")
	}
	if found["tokens_reported"] != false {
		t.Fatalf("unreported usage must expose tokens_reported=false, got %v", found["tokens_reported"])
	}
	if found["cost_usd"] != nil {
		t.Fatalf("unreported usage must not report a cost, got %v", found["cost_usd"])
	}
	if found["cost_status"] != "unreported_tokens" {
		t.Fatalf("cost_status=%v want unreported_tokens", found["cost_status"])
	}
	var reported int64
	var tokens int64
	if err := rt.DB.QueryRowContext(context.Background(),
		`SELECT tokens_reported, input_tokens+output_tokens FROM usage_record WHERE session_id = ?`, sid).Scan(&reported, &tokens); err != nil {
		t.Fatal(err)
	}
	if reported != 0 {
		t.Fatalf("DB tokens_reported=%d want 0 for an agent that omits usage", reported)
	}
	// "unreported" is semantically different from a reported zero: the API says so.
	if found["input_tokens"] != float64(0) || found["output_tokens"] != float64(0) {
		t.Fatalf("token counters should stay 0 while unreported: %v", found)
	}
}

// reported usage is priced from the configured table and reconciles with the
// stored tokens (no invented numbers).
func TestUsageReportedCostIsComputed(t *testing.T) {
	t.Setenv("ACP_PROD_PRICING_JSON", `{"prices":{"*":{"input_per_mtok":1.0,"output_per_mtok":2.0,"currency":"USD","source":"https://example.test/pricing","fetched_at":"2026-12-18"}}}`)
	dbPath := filepath.Join(t.TempDir(), "usage-priced.db")
	_, rt, srv := startRuntime(t, dbPath, helperArgv())
	sid := createSession(t, srv)
	callJSON(t, authReq(t, "POST", srv.URL+"/v1/sessions/"+sid+"/turns", map[string]any{"text": "work"}), http.StatusAccepted)
	waitTurnCompleted(t, rt, sid, 1)
	if !waitCond(t, 5*time.Second, func() bool {
		for _, m := range usageBuckets(t, srv, "session") {
			if m["key"] == sid && m["tokens_reported"] == true {
				return true
			}
		}
		return false
	}) {
		t.Fatal("reported usage bucket never appeared")
	}
	var found map[string]any
	for _, m := range usageBuckets(t, srv, "session") {
		if m["key"] == sid {
			found = m
		}
	}
	if found["cost_status"] != "ok" {
		t.Fatalf("cost_status=%v want ok (%v)", found["cost_status"], found)
	}
	in, _ := found["input_tokens"].(float64)
	out, _ := found["output_tokens"].(float64)
	want := (in*1.0 + out*2.0) / 1_000_000
	got, _ := found["cost_usd"].(float64)
	if got != want || got <= 0 {
		t.Fatalf("cost_usd=%v want %v (tokens %v/%v)", got, want, in, out)
	}
	if found["currency"] != "USD" || found["pricing_source"] == "" {
		t.Fatalf("cost must carry currency+source: %v", found)
	}
	var dbIn, dbOut int64
	if err := rt.DB.QueryRowContext(context.Background(),
		`SELECT input_tokens, output_tokens FROM usage_record WHERE session_id = ?`, sid).Scan(&dbIn, &dbOut); err != nil {
		t.Fatal(err)
	}
	if float64(dbIn) != in || float64(dbOut) != out {
		t.Fatalf("cost tokens (%v/%v) do not reconcile with DB (%d/%d)", in, out, dbIn, dbOut)
	}
}

// a broken pricing table degrades to "not computable" with a visible error; it
// never crashes the usage read and never fabricates an amount.
func TestUsageBadPricingDegrades(t *testing.T) {
	t.Setenv("ACP_PROD_PRICING_JSON", `{"prices":`)
	dbPath := filepath.Join(t.TempDir(), "usage-badpricing.db")
	_, rt, srv := startRuntime(t, dbPath, helperArgv())
	sid := createSession(t, srv)
	callJSON(t, authReq(t, "POST", srv.URL+"/v1/sessions/"+sid+"/turns", map[string]any{"text": "work"}), http.StatusAccepted)
	waitTurnCompleted(t, rt, sid, 1)
	if !waitCond(t, 5*time.Second, func() bool {
		for _, m := range usageBuckets(t, srv, "session") {
			if m["key"] == sid {
				return true
			}
		}
		return false
	}) {
		t.Fatal("usage bucket never appeared")
	}
	var found map[string]any
	for _, m := range usageBuckets(t, srv, "session") {
		if m["key"] == sid {
			found = m
		}
	}
	if found["cost_usd"] != nil {
		t.Fatalf("invalid pricing must not produce a cost: %v", found["cost_usd"])
	}
	if found["cost_status"] != "invalid_pricing" {
		t.Fatalf("cost_status=%v want invalid_pricing", found["cost_status"])
	}
	if found["pricing_error"] == nil {
		t.Fatalf("invalid pricing must expose pricing_error: %v", found)
	}
}
