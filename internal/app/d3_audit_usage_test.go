package app_test

import (
	"context"
	"net/http"
	"net/http/httptest"
	"net/url"
	"path/filepath"
	"testing"
	"time"

	"acpprod/internal/ports"
)

// TestD3_AuditAndUsage drives real mutations through the API and checks the D3
// read surfaces: every successful write lands an attributed audit row with the
// right action/resource/result (actor + timestamp present), and a completed turn
// folds into a durable usage_record bucket readable via /v1/usage by session,
// day and agent.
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

	// Usage by agent: a second session under the same agent must fold into one
	// agent bucket (the real agent dimension read from agent_session), not one
	// bucket per session.
	sid2 := createSession(t, srv)
	callJSON(t, authReq(t, "POST", srv.URL+"/v1/sessions/"+sid2+"/turns",
		map[string]any{"text": "do more work"}), http.StatusAccepted)
	waitTurnCompleted(t, rt, sid2, 1)
	var wantAgent string
	if err := rt.DB.QueryRowContext(context.Background(),
		`SELECT agent_id FROM agent_session WHERE id = ?`, sid).Scan(&wantAgent); err != nil {
		t.Fatalf("read agent_id: %v", err)
	}
	if wantAgent == "" {
		t.Fatalf("agent_session has empty agent_id")
	}
	if !waitCond(t, 5*time.Second, func() bool {
		buckets := usageBuckets(t, srv, "agent")
		if len(buckets) != 1 {
			return false
		}
		b := buckets[0]
		// Two completed turns, each reporting 1 input / 2 output tokens from the
		// fixture agent: the aggregate must sum, not just count.
		return b["key"] == wantAgent && int64Of(b["turns"]) == 2 &&
			int64Of(b["input_tokens"]) == 2 && int64Of(b["output_tokens"]) == 4
	}) {
		t.Fatalf("usage group_by=agent want one bucket key=%s turns=2 tokens=2/4, got %+v",
			wantAgent, usageBuckets(t, srv, "agent"))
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

// usageBuckets returns the raw /v1/usage rows for one group dimension.
func usageBuckets(t *testing.T, srv *httptest.Server, groupBy string) []map[string]any {
	t.Helper()
	body := callJSON(t, authReq(t, "GET", srv.URL+"/v1/usage?group_by="+groupBy, nil), http.StatusOK)
	rows, _ := body["data"].([]any)
	out := make([]map[string]any, 0, len(rows))
	for _, raw := range rows {
		if m, ok := raw.(map[string]any); ok {
			out = append(out, m)
		}
	}
	return out
}

func int64Of(v any) int64 {
	f, _ := v.(float64)
	return int64(f)
}

// usageTurns sums the turns in /v1/usage for the given group. An empty key means
// "any bucket" (used for group_by=day).
func usageTurns(t *testing.T, srv *httptest.Server, groupBy, key string) int64 {
	t.Helper()
	var total int64
	for _, m := range usageBuckets(t, srv, groupBy) {
		if key != "" && m["key"] != key {
			continue
		}
		total += int64Of(m["turns"])
	}
	return total
}

// TestD3_AuditCursorPages walks /v1/audit with next_cursor and proves no row is
// skipped or repeated, including rows that share one created_at second (the
// cursor carries (created_at, id); a timestamp-only cursor loses ties). It also
// rejects a malformed cursor as a 422 validation failure on /before.
func TestD3_AuditCursorPages(t *testing.T) {
	_, rt, srv := startA3Runtime(t, filepath.Join(t.TempDir(), "d3cursor.db"), helperArgv("resume=1"), nil)
	for i := 0; i < 5; i++ {
		createSession(t, srv)
	}

	ctx := context.Background()
	var ws, env string
	if err := rt.DB.QueryRowContext(ctx,
		`SELECT workspace_id, environment_id FROM audit_log ORDER BY rowid LIMIT 1`).Scan(&ws, &env); err != nil {
		t.Fatalf("read scope: %v", err)
	}
	// Three rows on the same second: a page boundary inside the tie must still
	// deliver every row exactly once.
	same := time.Now().UTC().Truncate(time.Second)
	for _, id := range []string{"aud_cursor_a", "aud_cursor_b", "aud_cursor_c"} {
		if err := rt.AuditAppend(ctx, ports.AuditRecord{
			ID: id, WorkspaceID: ws, EnvironmentID: env, Surface: "test",
			Actor: "tester", Action: "test.cursor", Resource: "/cursor-test",
			Result: "200", CreatedAt: same,
		}); err != nil {
			t.Fatalf("append %s: %v", id, err)
		}
	}

	all := auditIDs(t, srv)
	if len(all) < 8 {
		t.Fatalf("expected at least 8 audit rows, got %d", len(all))
	}

	seen := map[string]bool{}
	ordered := make([][2]string, 0, len(all))
	cursor := ""
	for page := 0; page < 100; page++ {
		u := srv.URL + "/v1/audit?limit=3"
		if cursor != "" {
			u += "&before=" + url.QueryEscape(cursor)
		}
		body := callJSON(t, authReq(t, "GET", u, nil), http.StatusOK)
		rows, _ := body["data"].([]any)
		for _, raw := range rows {
			row, _ := raw.(map[string]any)
			id, _ := row["id"].(string)
			ts, _ := row["created_at"].(string)
			if id == "" || ts == "" {
				t.Fatalf("row missing id/created_at: %v", row)
			}
			if seen[id] {
				t.Fatalf("duplicate row %s across pages", id)
			}
			seen[id] = true
			ordered = append(ordered, [2]string{ts, id})
		}
		next, _ := body["next_cursor"].(string)
		if next == "" {
			break
		}
		if len(rows) == 0 {
			t.Fatalf("next_cursor set but page is empty")
		}
		cursor = next
	}
	if len(seen) != len(all) {
		t.Fatalf("paged %d rows, direct list has %d", len(seen), len(all))
	}
	for _, id := range all {
		if !seen[id] {
			t.Fatalf("row %s missing from the paged stream", id)
		}
	}
	for i := 1; i < len(ordered); i++ {
		prev, cur := ordered[i-1], ordered[i]
		if cur[0] > prev[0] || (cur[0] == prev[0] && cur[1] >= prev[1]) {
			t.Fatalf("paged order violated at %d: %v then %v", i, prev, cur)
		}
	}

	bad := callJSON(t, authReq(t, "GET", srv.URL+"/v1/audit?before=not-a-cursor", nil), http.StatusUnprocessableEntity)
	if bad["code"] != "validation_failed" {
		t.Fatalf("invalid cursor code = %v, want validation_failed", bad["code"])
	}
}

// auditIDs lists every visible audit id via the maximum page size.
func auditIDs(t *testing.T, srv *httptest.Server) []string {
	t.Helper()
	body := callJSON(t, authReq(t, "GET", srv.URL+"/v1/audit?limit=1000", nil), http.StatusOK)
	rows, _ := body["data"].([]any)
	out := make([]string, 0, len(rows))
	for _, raw := range rows {
		row, _ := raw.(map[string]any)
		if id, _ := row["id"].(string); id != "" {
			out = append(out, id)
		}
	}
	return out
}
