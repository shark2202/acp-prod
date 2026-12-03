package app_test

import (
	"net/http"
	"path/filepath"
	"testing"
)

// TestConfigStatusSurface guards the P4 config read routes. With no ConfigDir
// the runtime must still answer with a stable "configured=false" projection,
// not a 404 or a fabricated generation.
func TestConfigStatusSurface(t *testing.T) {
	_, _, srv := startA3Runtime(t, filepath.Join(t.TempDir(), "config-status.db"), helperArgv("resume=1"), nil)

	inventory := callJSON(t, authReq(t, "GET", srv.URL+"/v1/config", nil), http.StatusOK)
	if inventory["configured"] != false || inventory["provider"] != "none" {
		t.Fatalf("unconfigured inventory=%v", inventory)
	}
	status := callJSON(t, authReq(t, "GET", srv.URL+"/v1/config/status", nil), http.StatusOK)
	if status["configured"] != false || status["file_count"] != float64(0) {
		t.Fatalf("unconfigured status=%v", status)
	}
	if _, ok := status["capabilities"].(map[string]any); !ok {
		t.Fatalf("status lacks capabilities: %v", status)
	}
	exported := callJSON(t, authReq(t, "GET", srv.URL+"/v1/config/export", nil), http.StatusOK)
	if exported["configured"] != false {
		t.Fatalf("unconfigured export=%v", exported)
	}
	if _, ok := exported["files"].(map[string]any); !ok {
		t.Fatalf("export lacks files map: %v", exported)
	}
}
