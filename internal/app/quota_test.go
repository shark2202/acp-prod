package app_test

import (
	"context"
	"net/http"
	"strconv"
	"strings"
	"testing"

	"acpprod/internal/app"
)

// TestQuota_MaxSessionsRejectsAtLimit drives the real API + runtime: the first
// session is admitted, the request at the configured limit is rejected with the
// FR-OPS3 429 contract, and no second session row/process side effect happens.
func TestQuota_MaxSessionsRejectsAtLimit(t *testing.T) {
	_, rt, srv := startD2Access(t, func(ac *app.AccessConfig, rc *app.RuntimeConfig) {
		ac.MaxSessions = 1
	})
	createSession(t, srv)

	resp, body := d2Do(t, authReq(t, "POST", srv.URL+"/v1/sessions", map[string]any{"agent": "fake"}))
	if resp.StatusCode != http.StatusTooManyRequests {
		t.Fatalf("over-limit session status=%d want 429 body=%s", resp.StatusCode, body)
	}
	if ct := resp.Header.Get("Content-Type"); ct != "application/problem+json" {
		t.Fatalf("content-type=%q want application/problem+json", ct)
	}
	ra, err := strconv.Atoi(resp.Header.Get("Retry-After"))
	if err != nil || ra < 1 {
		t.Fatalf("Retry-After=%q want positive seconds", resp.Header.Get("Retry-After"))
	}
	if !strings.Contains(body, `"code":"quota_exceeded"`) {
		t.Fatalf("body missing quota_exceeded: %s", body)
	}
	if !strings.Contains(body, `"retry_after":`) {
		t.Fatalf("body missing retry_after: %s", body)
	}
	var sessions int
	if err := rt.DB.QueryRowContext(context.Background(), `SELECT COUNT(*) FROM agent_session`).Scan(&sessions); err != nil {
		t.Fatalf("count sessions: %v", err)
	}
	if sessions != 1 {
		t.Fatalf("agent_session rows=%d want 1 (rejection must precede the side effect)", sessions)
	}
}

// TestQuota_MaxSessionsIsolatedPerWorkspace proves the session limit is a
// per-tenant budget: one workspace at its cap does not block another.
func TestQuota_MaxSessionsIsolatedPerWorkspace(t *testing.T) {
	const tokenB = "quota-tenant-b"
	_, _, srv := startD2Access(t, func(ac *app.AccessConfig, rc *app.RuntimeConfig) {
		ac.MaxSessions = 1
		ac.Keys = []app.AccessKey{{
			Token: tokenB, WorkspaceID: "ws_b", EnvironmentID: "dev", Scopes: []string{"admin:*"},
		}}
	})
	create := func(token string) *http.Request {
		return tokReq(t, token, "POST", srv.URL+"/v1/sessions", map[string]any{"agent": "fake"})
	}
	callJSON(t, create(apiToken), http.StatusCreated)
	callJSON(t, create(tokenB), http.StatusCreated) // its own budget

	for _, token := range []string{apiToken, tokenB} {
		resp, body := d2Do(t, create(token))
		if resp.StatusCode != http.StatusTooManyRequests || !strings.Contains(body, `"code":"quota_exceeded"`) {
			t.Fatalf("workspace token %s over limit status=%d body=%s want 429 quota_exceeded", token, resp.StatusCode, body)
		}
	}
}

// TestQuota_DailyTurnsRejectsAtLimit proves the daily turn quota rejects the
// request at the limit before enqueue and leaves exactly the admitted turn.
func TestQuota_DailyTurnsRejectsAtLimit(t *testing.T) {
	_, rt, srv := startD2Access(t, func(ac *app.AccessConfig, rc *app.RuntimeConfig) {
		ac.DailyTurns = 1
	})
	sid := createSession(t, srv)

	first := callJSON(t, authReq(t, "POST", srv.URL+"/v1/sessions/"+sid+"/turns",
		map[string]any{"text": "first"}), http.StatusAccepted)
	if first["turn_id"] == nil {
		t.Fatalf("first turn response=%v want turn_id", first)
	}

	resp, body := d2Do(t, authReq(t, "POST", srv.URL+"/v1/sessions/"+sid+"/turns",
		map[string]any{"text": "second"}))
	if resp.StatusCode != http.StatusTooManyRequests {
		t.Fatalf("over-limit turn status=%d want 429 body=%s", resp.StatusCode, body)
	}
	ra, err := strconv.Atoi(resp.Header.Get("Retry-After"))
	if err != nil || ra < 1 || ra > 86400 {
		t.Fatalf("Retry-After=%q want 1..86400 (next UTC midnight)", resp.Header.Get("Retry-After"))
	}
	if !strings.Contains(body, `"code":"quota_exceeded"`) || !strings.Contains(body, `"retry_after":`) {
		t.Fatalf("body missing quota contract: %s", body)
	}
	var turns int
	if err := rt.DB.QueryRowContext(context.Background(), `SELECT COUNT(*) FROM turn`).Scan(&turns); err != nil {
		t.Fatalf("count turns: %v", err)
	}
	if turns != 1 {
		t.Fatalf("turn rows=%d want 1 (rejection must precede enqueue)", turns)
	}
}

// TestQuota_DisabledDoesNotLimit is the opt-out guard: with both dimensions at
// zero the same calls succeed past what a limit would allow.
func TestQuota_DisabledDoesNotLimit(t *testing.T) {
	_, _, srv := startD2Access(t, nil)
	sid1 := createSession(t, srv)
	sid2 := createSession(t, srv)
	for _, sid := range []string{sid1, sid2} {
		callJSON(t, authReq(t, "POST", srv.URL+"/v1/sessions/"+sid+"/turns",
			map[string]any{"text": "hello"}), http.StatusAccepted)
		callJSON(t, authReq(t, "POST", srv.URL+"/v1/sessions/"+sid+"/turns",
			map[string]any{"text": "again"}), http.StatusAccepted)
	}
}
