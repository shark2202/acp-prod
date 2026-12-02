package app_test

import (
	"net/http"
	"path/filepath"
	"testing"
)

// TestSessionDeleteClosesResource covers DELETE /v1/sessions/{id}: the
// supervisor closes the session (kill/cancel + durable closed status) and a
// second delete of a missing id is a 404.
func TestSessionDeleteClosesResource(t *testing.T) {
	_, _, srv := startA3Runtime(t, filepath.Join(t.TempDir(), "delete.db"), helperArgv("resume=1"), nil)
	sid := createSession(t, srv)

	req := authReq(t, "DELETE", srv.URL+"/v1/sessions/"+sid, nil)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("delete: %v", err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusNoContent {
		t.Fatalf("delete status=%d want 204", resp.StatusCode)
	}

	got := callJSON(t, authReq(t, "GET", srv.URL+"/v1/sessions/"+sid, nil), http.StatusOK)
	if got["status"] != "closed" {
		t.Fatalf("session status=%v want closed", got["status"])
	}

	req = authReq(t, "DELETE", srv.URL+"/v1/sessions/sess_missing", nil)
	resp, err = http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("delete missing: %v", err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusNotFound {
		t.Fatalf("delete missing status=%d want 404", resp.StatusCode)
	}
}
