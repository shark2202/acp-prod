package app_test

import (
	"context"
	"net/http"
	"path/filepath"
	"testing"
	"time"
)

// SEN16: a fast completed turn must persist its assistant text in turn.output.
// The durable turn row is inserted by the supervisor's OnTurnQueued hook before
// the worker is kicked; without that ordering the turn can complete (and its
// output update hit zero rows) before the row exists.
func TestAppTurnOutputPersistsBeforePark_SEN16(t *testing.T) {
	dbPath := filepath.Join(t.TempDir(), "sen16-output.db")
	_, rt, srv := startA3RuntimeFull(t, dbPath, helperArgv("resume=1"), nil, "")
	sid := createSession(t, srv)

	created := callJSON(t, authReq(t, "POST", srv.URL+"/v1/sessions/"+sid+"/turns", map[string]any{
		"text": "sen16 output probe",
	}), http.StatusAccepted)
	turnID, _ := created["turn_id"].(string)
	if turnID == "" {
		t.Fatalf("turn response missing turn_id: %v", created)
	}

	deadline := time.Now().Add(10 * time.Second)
	var output string
	for time.Now().Before(deadline) {
		_ = rt.DB.QueryRowContext(context.Background(),
			`SELECT COALESCE(output,'') FROM turn WHERE id=?`, turnID).Scan(&output)
		if output != "" {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	if output != "fake reply" {
		t.Fatalf("turn %s output=%q want %q", turnID, output, "fake reply")
	}
}

// SEN16: acp_supervision_set must reject nudge_append at the field level with a
// structured 422 + JSON Pointer (before Approval or any write), for both an
// operator token and a self token, while a direct human API write and the
// supervision.json file face remain allowed. The rejection must not open an
// approval or change the stored policy.
func TestAppMCPNudgeAppendFieldRejection_SEN16(t *testing.T) {
	configDir := t.TempDir()
	_, _, srv := startA3RuntimeFull(t, filepath.Join(t.TempDir(), "sen16.db"), helperArgv("resume=1"), nil, configDir)
	sid := createSession(t, srv)

	mint := func(scope string) (token, id string) {
		row := callJSON(t, authReq(t, "POST", srv.URL+"/v1/mcp-tokens", map[string]any{
			"session_id": sid,
			"scope":      scope,
		}), http.StatusCreated)
		token, _ = row["token"].(string)
		id, _ = row["id"].(string)
		if token == "" || id == "" {
			t.Fatalf("mint %s token: %v", scope, row)
		}
		return token, id
	}
	operator, operatorID := mint("operator")
	self, selfID := mint("self")
	defer func() {
		callJSON(t, authReq(t, "DELETE", srv.URL+"/v1/mcp-tokens/"+operatorID, nil), http.StatusNoContent)
		callJSON(t, authReq(t, "DELETE", srv.URL+"/v1/mcp-tokens/"+selfID, nil), http.StatusNoContent)
	}()

	put := func(token string, body map[string]any, want int) map[string]any {
		req := mcpBearerReq(t, "PUT", srv.URL+"/v1/sessions/"+sid+"/supervision", token, body)
		req.Header.Set("X-ACP-Surface", "mcp")
		return callJSON(t, req, want)
	}

	// Operator MCP: a top-level field and the catalog's nested `policy` wrapper
	// both fail closed with the field's JSON Pointer and never reach Approval.
	for _, tc := range []struct {
		name    string
		body    map[string]any
		pointer string
	}{
		{"top-level", map[string]any{"enabled": true, "nudge_append": "continue {{wait_reason}}"}, "/nudge_append"},
		{"nested policy", map[string]any{"policy": map[string]any{"nudge_append": "continue {{wait_reason}}"}}, "/policy/nudge_append"},
	} {
		out := put(operator, tc.body, http.StatusUnprocessableEntity)
		if out["code"] != "validation_failed" {
			t.Fatalf("%s: code=%v body=%v", tc.name, out["code"], out)
		}
		fields := problemFields(out)
		if len(fields) != 1 || fields[0] != tc.pointer {
			t.Fatalf("%s: pointers=%v want [%s]", tc.name, fields, tc.pointer)
		}
	}

	// A rejected MCP write opened no approval and changed no policy.
	approvals := callJSON(t, authReq(t, "GET", srv.URL+"/v1/approvals?session_id="+sid, nil), http.StatusOK)
	if items, _ := approvals["data"].([]any); len(items) != 0 {
		t.Fatalf("rejected MCP nudge_append opened an approval: %v", approvals)
	}
	policy := callJSON(t, authReq(t, "GET", srv.URL+"/v1/sessions/"+sid+"/supervision", nil), http.StatusOK)
	if policy["enabled"] != false {
		t.Fatalf("rejected MCP write changed policy: %v", policy)
	}
	if _, ok := policy["nudge_append"]; ok {
		t.Fatalf("rejected MCP write stored nudge_append: %v", policy)
	}

	// Self is refused the field with the same structured answer, even though a
	// self token is refused policy writes regardless.
	out := put(self, map[string]any{"enabled": true, "nudge_append": "x {{reason}}"}, http.StatusUnprocessableEntity)
	if out["code"] != "validation_failed" || len(problemFields(out)) != 1 || problemFields(out)[0] != "/nudge_append" {
		t.Fatalf("self field rejection=%v", out)
	}
	// Without nudge_append the existing self policy gate still answers 403.
	put(self, map[string]any{"enabled": true}, http.StatusForbidden)

	// The direct human API (and the file face) stay the administrator surface.
	ok := callJSON(t, authReq(t, "PUT", srv.URL+"/v1/sessions/"+sid+"/supervision", map[string]any{
		"enabled":      true,
		"nudge_append": "admin {{wait_reason}}",
	}), http.StatusOK)
	if ok["nudge_append"] != "admin {{wait_reason}}" {
		t.Fatalf("admin API write rejected: %v", ok)
	}
}
