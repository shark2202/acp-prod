package app_test

import (
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"testing"
	"time"
)

// TestD3_AuditAndUsage drives real mutations through the API and checks the D3
// read surfaces: every successful write lands an attributed audit row with the
// right action/resource/result (actor + timestamp present), and a completed turn
// folds into a durable usage_record bucket readable via /v1/usage both by session
// and by day.
func TestD3_AuditAndUsage(t *testing.T) {
	_, rt, srv := startA3Runtime(t, filepath.Join(t.TempDir(), "d3.db"), helperArgv("resume=1"), nil)
	sid := createSession(t, srv) // audit: POST /v1/sessions -> 201
	callJSON(t, authReq(t, "POST", srv.URL+"/v1/sessions/"+sid+"/turns",
		map[string]any{"text": "do work"}), http.StatusAccepted) // audit: POST .../turns -> 202
	waitTurnCompleted(t, rt, sid, 1)

	// Audit: session create and turn create are attributable with correct fields.
	assertAudit(t, srv, "/v1/sessions", "post /v1/sessions", "201")
	assertAudit(t, srv, "/v1/sessions/"+sid+"/turns", "post /v1/sessions/"+sid+"/turns", "202")

	// Usage: a finished turn aggregates into a non-zero bucket, by session and day.
	if !waitCond(t, 5*time.Second, func() bool {
		return usageTurns(t, srv, "session", sid) >= 1
	}) {
		t.Fatalf("usage group_by=session missing a >=1-turn bucket for %s", sid)
	}
	if !waitCond(t, 5*time.Second, func() bool {
		return usageTurns(t, srv, "day", "") >= 1
	}) {
		t.Fatalf("usage group_by=day missing a >=1-turn bucket")
	}
}

// assertAudit polls /v1/audit for a row with the given action/result/resource and
// non-empty actor + created_at (the D3 attribution invariant).
func assertAudit(t *testing.T, srv *httptest.Server, resource, wantAction, wantResult string) {
	t.Helper()
	ok := waitCond(t, 3*time.Second, func() bool {
		body := callJSON(t, authReq(t, "GET", srv.URL+"/v1/audit?resource="+resource, nil), http.StatusOK)
		rows, _ := body["data"].([]any)
		for _, raw := range rows {
			m, _ := raw.(map[string]any)
			if m == nil {
				continue
			}
			if m["action"] == wantAction && m["result"] == wantResult &&
				m["actor"] != "" && m["created_at"] != "" {
				return true
			}
		}
		return false
	})
	if !ok {
		t.Fatalf("audit missing action=%q result=%q resource=%q (with actor+created_at)", wantAction, wantResult, resource)
	}
}

// usageTurns sums the turns in /v1/usage for the given group. An empty key means
// "any bucket" (used for group_by=day).
func usageTurns(t *testing.T, srv *httptest.Server, groupBy, key string) int64 {
	t.Helper()
	body := callJSON(t, authReq(t, "GET", srv.URL+"/v1/usage?group_by="+groupBy, nil), http.StatusOK)
	rows, _ := body["data"].([]any)
	var total int64
	for _, raw := range rows {
		m, _ := raw.(map[string]any)
		if m == nil {
			continue
		}
		if key != "" && m["key"] != key {
			continue
		}
		turns, _ := m["turns"].(float64)
		total += int64(turns)
	}
	return total
}
