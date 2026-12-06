package app_test

import (
	"net/http"
	"strings"
	"testing"

	"acpprod/internal/app"
	"acpprod/internal/supervisor"
)

// TestProdGuardEndToEnd drives the FR-ENV5 runtime half over the real API with
// production-shaped wiring: the supervisor default is deny-all, the workspace
// scope is non-default, and both quota dimensions are enabled. A session created
// without permission_policy must come back deny-all, and the second session and
// second turn must be rejected by the hard quotas. The config-level guard that
// produces these values is covered in internal/appserver.
func TestProdGuardEndToEnd(t *testing.T) {
	_, _, srv := startD2Access(t, func(ac *app.AccessConfig, rc *app.RuntimeConfig) {
		ac.WorkspaceID = "prod-ws"
		ac.EnvironmentID = "prod"
		ac.MaxSessions = 1
		ac.DailyTurns = 1
		rc.Supervisor = supervisor.Options{DefaultPermissionPolicy: "deny-all"}
	})

	createReq := func() *http.Request {
		return authReq(t, "POST", srv.URL+"/v1/sessions", map[string]any{
			"agent":   "fake",
			"workdir": t.TempDir(),
		})
	}

	// Without an explicit permission_policy the session inherits deny-all and
	// the durable row reports it.
	created := callJSON(t, createReq(), http.StatusCreated)
	sid, _ := created["session_id"].(string)
	if sid == "" {
		t.Fatalf("create session response=%v want session_id", created)
	}
	got := callJSON(t, authReq(t, "GET", srv.URL+"/v1/sessions/"+sid, nil), http.StatusOK)
	if got["permission_policy"] != "deny-all" {
		t.Fatalf("permission_policy=%v want deny-all (prod default)", got["permission_policy"])
	}

	// The prod quota (max sessions = 1) rejects the second session.
	resp, body := d2Do(t, createReq())
	if resp.StatusCode != http.StatusTooManyRequests || !strings.Contains(body, `"code":"quota_exceeded"`) {
		t.Fatalf("second session status=%d body=%s want 429 quota_exceeded", resp.StatusCode, body)
	}

	// The prod quota (daily turns = 1) rejects the second turn.
	callJSON(t, authReq(t, "POST", srv.URL+"/v1/sessions/"+sid+"/turns",
		map[string]any{"text": "first"}), http.StatusAccepted)
	resp, body = d2Do(t, authReq(t, "POST", srv.URL+"/v1/sessions/"+sid+"/turns",
		map[string]any{"text": "second"}))
	if resp.StatusCode != http.StatusTooManyRequests || !strings.Contains(body, `"code":"quota_exceeded"`) {
		t.Fatalf("second turn status=%d body=%s want 429 quota_exceeded", resp.StatusCode, body)
	}
}
