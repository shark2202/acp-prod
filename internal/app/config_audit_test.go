package app_test

import (
	"encoding/json"
	"net/http"
	"net/url"
	"path/filepath"
	"strings"
	"testing"
)

// configAuditRows lists audit rows through the real API filtered by an action
// substring, then parses the JSON-object detail text.
func configAuditRows(t *testing.T, srvURL, action string) []map[string]any {
	t.Helper()
	body := callJSON(t, authReq(t, "GET", srvURL+"/v1/audit?action="+url.QueryEscape(action), nil), http.StatusOK)
	raw, _ := body["data"].([]any)
	rows := make([]map[string]any, 0, len(raw))
	for _, item := range raw {
		row, ok := item.(map[string]any)
		if !ok {
			continue
		}
		text, _ := row["detail"].(string)
		if text == "" {
			row["detail_parsed"] = map[string]any{}
		} else {
			var detail map[string]any
			if err := json.Unmarshal([]byte(text), &detail); err != nil {
				t.Fatalf("audit %v detail is not JSON: %q", row["id"], text)
			}
			row["detail_parsed"] = detail
		}
		rows = append(rows, row)
	}
	return rows
}

func detailOf(row map[string]any) map[string]any {
	detail, _ := row["detail_parsed"].(map[string]any)
	return detail
}

// TestConfigExportApplyAuditDetail proves FR-ENV4's audit tail: every export
// and apply leaves a config-specific row carrying operator, source/target
// environment and a diff summary, without copying document bodies, while the
// generic middleware row still exists for the apply.
func TestConfigExportApplyAuditDetail(t *testing.T) {
	cfgDir := t.TempDir()
	_, _, srv := startA3RuntimeFull(t, filepath.Join(t.TempDir(), "audit.db"), helperArgv("resume=1"), nil, cfgDir)

	// Empty export still leaves an event with a well-formed empty digest.
	callJSON(t, authReq(t, "GET", srv.URL+"/v1/config/export", nil), http.StatusOK)
	exports := configAuditRows(t, srv.URL, "config.export")
	if len(exports) != 1 {
		t.Fatalf("export audit rows=%d want 1", len(exports))
	}
	exportDetail := detailOf(exports[0])
	if exportDetail["operator"] == "" || exportDetail["operator"] == nil {
		t.Fatalf("export operator missing: %v", exportDetail)
	}
	if exportDetail["source_environment"] != "dev" || exportDetail["target_environment"] != "" {
		t.Fatalf("export source/target=%v/%v want dev/empty",
			exportDetail["source_environment"], exportDetail["target_environment"])
	}
	exportDiff, _ := exportDetail["diff"].(map[string]any)
	if exportDiff["file_count"] != float64(0) {
		t.Fatalf("empty export file_count=%v want 0", exportDiff["file_count"])
	}
	if digest, _ := exportDiff["sha256"].(string); len(digest) != 64 {
		t.Fatalf("export sha256=%q want 64 hex chars", digest)
	}

	// A malformed source environment is rejected before any audit row.
	badReq := authReq(t, "POST", srv.URL+"/v1/config/apply", map[string]any{
		"files": map[string]any{"triggers.json": validTriggerDoc}, "dry_run": true,
	})
	badReq.Header.Set("X-ACP-Source-Environment", "not a valid env")
	bad := callJSON(t, badReq, http.StatusUnprocessableEntity)
	if bad["code"] != "validation_failed" {
		t.Fatalf("invalid source header code=%v want validation_failed", bad["code"])
	}
	if rows := configAuditRows(t, srv.URL, "config.apply"); len(rows) != 0 {
		t.Fatalf("invalid header left %d config.apply rows", len(rows))
	}

	// Dry-run and a real apply both leave one structured event; source is the
	// explicit header, target is the caller's environment.
	for _, dryRun := range []bool{true, false} {
		req := authReq(t, "POST", srv.URL+"/v1/config/apply", map[string]any{
			"files": map[string]any{"triggers.json": validTriggerDoc}, "dry_run": dryRun,
		})
		req.Header.Set("X-ACP-Source-Environment", "staging")
		callJSON(t, req, http.StatusOK)
	}
	applies := configAuditRows(t, srv.URL, "config.apply")
	if len(applies) != 2 {
		t.Fatalf("config.apply rows=%d want 2 (dry-run + apply)", len(applies))
	}
	seenDry := false
	for _, row := range applies {
		detail := detailOf(row)
		if detail["operator"] == "" || detail["operator"] == nil {
			t.Fatalf("apply operator missing: %v", detail)
		}
		if detail["source_environment"] != "staging" || detail["target_environment"] != "dev" {
			t.Fatalf("apply source/target=%v/%v want staging/dev",
				detail["source_environment"], detail["target_environment"])
		}
		diff, _ := detail["diff"].(map[string]any)
		if diff == nil || diff["file_count"] != float64(1) {
			t.Fatalf("apply diff=%v want file_count 1", detail["diff"])
		}
		added, _ := diff["added"].([]any)
		if len(added) != 1 || added[0] != "triggers.json" {
			t.Fatalf("apply diff added=%v want [triggers.json]", diff["added"])
		}
		if _, ok := diff["generation"]; !ok {
			t.Fatalf("apply diff missing generation: %v", diff)
		}
		if diff["dry_run"] == true {
			seenDry = true
		}
		text, _ := row["detail"].(string)
		if strings.Contains(text, "Config trigger") {
			t.Fatalf("apply detail leaked document body: %s", text)
		}
	}
	if !seenDry {
		t.Fatalf("dry-run apply audit event missing")
	}

	// The generic middleware row is still present beside the config-specific row.
	generic := configAuditRows(t, srv.URL, "post /v1/config/apply")
	if len(generic) == 0 {
		t.Fatalf("generic apply middleware audit row missing")
	}

	// A populated export records the file count and a digest, not file text.
	callJSON(t, authReq(t, "GET", srv.URL+"/v1/config/export", nil), http.StatusOK)
	exports = configAuditRows(t, srv.URL, "config.export")
	var populated map[string]any
	for _, row := range exports {
		diff, _ := detailOf(row)["diff"].(map[string]any)
		if diff["file_count"] == float64(1) {
			populated = row
		}
	}
	if populated == nil {
		t.Fatalf("populated export audit row missing: %v", exports)
	}
	text, _ := populated["detail"].(string)
	if strings.Contains(text, "Config trigger") {
		t.Fatalf("export detail leaked document body: %s", text)
	}
}
