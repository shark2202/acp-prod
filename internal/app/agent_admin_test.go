package app_test

import (
	"net/http"
	"path/filepath"
	"testing"
)

// TestAgentCRUDAndSessionUsesRegisteredAdapter covers P3: an API-created agent
// is durably registered, a session launched under its key uses that agent's
// adapter/argv, and delete is blocked while a session is live.
func TestAgentCRUDAndSessionUsesRegisteredAdapter(t *testing.T) {
	_, rt, srv := startA3Runtime(t, filepath.Join(t.TempDir(), "agents.db"), helperArgv("resume=1"), nil)

	created := callJSON(t, authReq(t, "POST", srv.URL+"/v1/agents", map[string]any{
		"name": "Custom Agent", "adapter": "fake", "argv": helperArgv("resume=1"),
	}), http.StatusCreated)
	agentID, _ := created["id"].(string)
	if agentID == "" || created["key"] != "custom-agent" {
		t.Fatalf("created agent=%v", created)
	}
	callJSON(t, authReq(t, "POST", srv.URL+"/v1/agents", map[string]any{
		"name": "Bad Auth", "adapter": "fake", "auth_ref": "plaintext-secret",
	}), http.StatusUnprocessableEntity)

	list := callJSON(t, authReq(t, "GET", srv.URL+"/v1/agents", nil), http.StatusOK)
	if rows, _ := list["data"].([]any); len(rows) < 1 {
		t.Fatalf("agent list=%v", list)
	}
	got := callJSON(t, authReq(t, "GET", srv.URL+"/v1/agents/"+agentID, nil), http.StatusOK)
	if got["adapter"] != "fake" {
		t.Fatalf("agent get=%v", got)
	}
	catalog := callJSON(t, authReq(t, "GET", srv.URL+"/v1/agent-catalog", nil), http.StatusOK)
	entries, _ := catalog["data"].([]any)
	if len(entries) < 5 {
		t.Fatalf("agent catalog=%v", catalog)
	}
	probe := callJSON(t, authReq(t, "POST", srv.URL+"/v1/agents/"+agentID+"/probe", nil), http.StatusOK)
	if probe["available"] != true || probe["resolved_path"] == "" {
		t.Fatalf("agent probe=%v", probe)
	}

	patched := callJSON(t, authReq(t, "PATCH", srv.URL+"/v1/agents/"+agentID,
		map[string]any{"name": "Renamed Agent"}), http.StatusOK)
	if patched["name"] != "Renamed Agent" {
		t.Fatalf("agent patch=%v", patched)
	}

	sess := callJSON(t, authReq(t, "POST", srv.URL+"/v1/sessions",
		map[string]any{"agent": "custom-agent"}), http.StatusCreated)
	sid, _ := sess["session_id"].(string)
	if sid == "" {
		t.Fatalf("session=%v", sess)
	}
	callJSON(t, authReq(t, "POST", srv.URL+"/v1/sessions/"+sid+"/turns",
		map[string]any{"text": "run under the registered agent"}), http.StatusAccepted)
	waitTurnCompleted(t, rt, sid, 1)

	conflict := callJSON(t, authReq(t, "DELETE", srv.URL+"/v1/agents/"+agentID, nil), http.StatusConflict)
	if conflict["code"] != "conflict" {
		t.Fatalf("active delete=%v", conflict)
	}

	callJSON(t, authReq(t, "DELETE", srv.URL+"/v1/sessions/"+sid, nil), http.StatusNoContent)
	callJSON(t, authReq(t, "DELETE", srv.URL+"/v1/agents/"+agentID, nil), http.StatusNoContent)
	callJSON(t, authReq(t, "GET", srv.URL+"/v1/agents/"+agentID, nil), http.StatusNotFound)
}
