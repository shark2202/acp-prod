package app_test

import (
	"net/http"
	"path/filepath"
	"testing"
)

// TestSessionPatchProjectionFields covers PATCH /v1/sessions/{id}: name and
// metadata are mutable; runtime policy fields are rejected explicitly rather
// than silently ignored.
func TestSessionPatchProjectionFields(t *testing.T) {
	_, _, srv := startA3Runtime(t, filepath.Join(t.TempDir(), "patch.db"), helperArgv("resume=1"), nil)
	sid := createSession(t, srv)

	got := callJSON(t, authReq(t, "PATCH", srv.URL+"/v1/sessions/"+sid,
		map[string]any{"name": "renamed", "metadata": map[string]any{"team": "x"}}), http.StatusOK)
	if got["name"] != "renamed" {
		t.Fatalf("name=%v want renamed", got["name"])
	}
	meta, _ := got["metadata"].(map[string]any)
	if meta["team"] != "x" {
		t.Fatalf("metadata=%v want team=x", got["metadata"])
	}

	bad := callJSON(t, authReq(t, "PATCH", srv.URL+"/v1/sessions/"+sid,
		map[string]any{"permission_policy": "deny-all"}), http.StatusUnprocessableEntity)
	if bad["code"] != "validation_failed" {
		t.Fatalf("policy patch code=%v want validation_failed", bad["code"])
	}

	callJSON(t, authReq(t, "PATCH", srv.URL+"/v1/sessions/sess_missing",
		map[string]any{"name": "x"}), http.StatusNotFound)
}
