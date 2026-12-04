package app_test

import (
	"net/http"
	"os"
	"path/filepath"
	"testing"
)

// TestConfigApplyWithGlobalConfigFile proves acp_prod.json is a startup-only
// global document: it is not expanded as a resource bundle and does not block
// config validate/apply, while a trigger bundle in the same directory still
// commits and projects normally (FR-CFG12).
func TestConfigApplyWithGlobalConfigFile(t *testing.T) {
	cfgDir := t.TempDir()
	global := `{"version":1,"hot_reload":{"enabled":true,"debounce_ms":100,"poll_interval_seconds":1,"writeback":"atomic"}}`
	if err := os.WriteFile(filepath.Join(cfgDir, "acp_prod.json"), []byte(global), 0o644); err != nil {
		t.Fatalf("write acp_prod.json: %v", err)
	}
	_, _, srv := startA3RuntimeFull(t, filepath.Join(t.TempDir(), "global.db"), helperArgv("resume=1"), nil, cfgDir)

	body := map[string]any{"files": map[string]any{"triggers.json": validTriggerDoc}}
	validated := callJSON(t, authReq(t, "POST", srv.URL+"/v1/config/validate", body), http.StatusOK)
	if validated["valid"] != true {
		t.Fatalf("validate with acp_prod.json=%v", validated)
	}
	applied := callJSON(t, authReq(t, "POST", srv.URL+"/v1/config/apply", body), http.StatusOK)
	if applied["applied"] != true || applied["changed"] != true {
		t.Fatalf("apply with acp_prod.json=%v", applied)
	}
	if hits := itemsWithKey(t, srv, "/v1/triggers", "triggers", "cfg-trigger"); len(hits) != 1 {
		t.Fatalf("trigger not projected alongside global config: %v", hits)
	}
	// The global document must survive the apply writeback.
	if _, err := os.Stat(filepath.Join(cfgDir, "acp_prod.json")); err != nil {
		t.Fatalf("acp_prod.json lost after apply: %v", err)
	}
}
