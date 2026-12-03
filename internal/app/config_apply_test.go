package app_test

import (
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

const (
	validTriggerDoc = `{"version":1,"items":[{"key":"cfg-trigger","name":"Config trigger","spec":{"type":"manual","enabled":true,"target":{"kind":"session","session":"cfg-session"}}}]}`
	validAgentsDoc  = `{"version":1,"items":[{"key":"agent-one","spec":{}}]}`
	validSenderDoc  = `{"version":1,"items":[{"key":"mail","spec":{"type":"email","from_email":"bot@acme.test"}}]}`
)

func configFileNames(t *testing.T, srv string) map[string]bool {
	t.Helper()
	inv := callJSON(t, authReq(t, "GET", srv+"/v1/config", nil), http.StatusOK)
	raw, _ := inv["files"].([]any)
	out := map[string]bool{}
	for _, item := range raw {
		if m, ok := item.(map[string]any); ok {
			if name, _ := m["path"].(string); name != "" {
				out[name] = true
			}
		}
	}
	return out
}

func configGeneration(t *testing.T, srv string) float64 {
	t.Helper()
	inv := callJSON(t, authReq(t, "GET", srv+"/v1/config", nil), http.StatusOK)
	gen, _ := inv["generation"].(float64)
	return gen
}

func problemFields(out map[string]any) []string {
	raw, _ := out["errors"].([]any)
	var fields []string
	for _, item := range raw {
		if m, ok := item.(map[string]any); ok {
			if f, _ := m["field"].(string); f != "" {
				fields = append(fields, f)
			}
		}
	}
	return fields
}

func mustReadFile(t *testing.T, path string) string {
	t.Helper()
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read %s: %v", path, err)
	}
	return string(raw)
}

// TestConfigValidateAndApply proves the dry-run/validate surface never writes
// and a real apply writes the document, projects it through ApplyConfig, and
// increments the generation exactly once.
func TestConfigValidateAndApply(t *testing.T) {
	cfgDir := t.TempDir()
	_, _, srv := startA3RuntimeFull(t, filepath.Join(t.TempDir(), "apply.db"), helperArgv("resume=1"), nil, cfgDir)

	body := map[string]any{"files": map[string]any{"triggers.json": validTriggerDoc}}

	validated := callJSON(t, authReq(t, "POST", srv.URL+"/v1/config/validate", body), http.StatusOK)
	if validated["valid"] != true || validated["would_change"] != true {
		t.Fatalf("validate=%v want valid+would_change", validated)
	}
	if got, _ := validated["generation"].(float64); got != 0 {
		t.Fatalf("validate generation=%v want 0", validated["generation"])
	}
	if files, _ := validated["files"].([]any); len(files) != 1 || files[0] != "triggers.json" {
		t.Fatalf("validate files=%v", validated["files"])
	}
	if _, err := os.Stat(filepath.Join(cfgDir, "triggers.json")); !os.IsNotExist(err) {
		t.Fatalf("validate wrote triggers.json (err=%v)", err)
	}

	preview := callJSON(t, authReq(t, "POST", srv.URL+"/v1/config/apply", map[string]any{
		"files": map[string]any{"triggers.json": validTriggerDoc}, "dry_run": true,
	}), http.StatusOK)
	if preview["dry_run"] != true || preview["applied"] != false || preview["would_change"] != true {
		t.Fatalf("dry-run preview=%v", preview)
	}
	if _, err := os.Stat(filepath.Join(cfgDir, "triggers.json")); !os.IsNotExist(err) {
		t.Fatalf("dry-run wrote triggers.json (err=%v)", err)
	}
	if got := configGeneration(t, srv.URL); got != 0 {
		t.Fatalf("dry-run generation=%v want 0", got)
	}

	applied := callJSON(t, authReq(t, "POST", srv.URL+"/v1/config/apply", map[string]any{
		"files": map[string]any{"triggers.json": validTriggerDoc},
	}), http.StatusOK)
	if applied["applied"] != true || applied["changed"] != true {
		t.Fatalf("apply=%v", applied)
	}
	if got, _ := applied["generation"].(float64); got != 1 {
		t.Fatalf("apply generation=%v want 1", applied["generation"])
	}
	if hash, _ := applied["hash"].(string); hash == "" {
		t.Fatalf("apply hash missing: %v", applied)
	}
	if got := mustReadFile(t, filepath.Join(cfgDir, "triggers.json")); got != validTriggerDoc {
		t.Fatalf("triggers.json=%q want supplied document", got)
	}
	if got := configGeneration(t, srv.URL); got != 1 {
		t.Fatalf("inventory generation=%v want 1", got)
	}
	if hits := itemsWithKey(t, srv, "/v1/triggers", "triggers", "cfg-trigger"); len(hits) != 1 {
		t.Fatalf("trigger not projected by apply: %v", hits)
	}

	// Same bundle again is idempotent: no new generation, still applied.
	again := callJSON(t, authReq(t, "POST", srv.URL+"/v1/config/apply", map[string]any{
		"files": map[string]any{"triggers.json": validTriggerDoc},
	}), http.StatusOK)
	if again["changed"] != false {
		t.Fatalf("idempotent apply changed=%v want false", again["changed"])
	}
	if got, _ := again["generation"].(float64); got != 1 {
		t.Fatalf("idempotent apply generation=%v want 1", again["generation"])
	}
}

// TestConfigValidateRejectsInvalidDocuments proves schema, reference and
// semantic (schedule) validation all reject before any media write.
func TestConfigValidateRejectsInvalidDocuments(t *testing.T) {
	cfgDir := t.TempDir()
	_, _, srv := startA3RuntimeFull(t, filepath.Join(t.TempDir(), "invalid.db"), helperArgv("resume=1"), nil, cfgDir)

	cases := []struct {
		name string
		doc  string
	}{
		{"missing-key.json", `{"kind":"trigger","spec":{}}`},
		{"dangling.json", `{"kind":"trigger","key":"t1","spec":{"session":"missing"}}`},
		{"bad-schedule.json", `{"version":1,"items":[{"key":"bad","spec":{"type":"schedule","schedule":{"cron":"not-a-cron"},"prompt_template":"x"}}]}`},
	}
	for _, tc := range cases {
		body := map[string]any{"files": map[string]any{tc.name: tc.doc}}
		out := callJSON(t, authReq(t, "POST", srv.URL+"/v1/config/validate", body), http.StatusUnprocessableEntity)
		if out["code"] != "config_invalid" {
			t.Fatalf("%s: code=%v want config_invalid (%v)", tc.name, out["code"], out)
		}
		out = callJSON(t, authReq(t, "POST", srv.URL+"/v1/config/apply", body), http.StatusUnprocessableEntity)
		if out["code"] != "config_invalid" {
			t.Fatalf("%s apply: code=%v want config_invalid (%v)", tc.name, out["code"], out)
		}
		if _, err := os.Stat(filepath.Join(cfgDir, tc.name)); !os.IsNotExist(err) {
			t.Fatalf("%s was written despite rejection (err=%v)", tc.name, err)
		}
	}
	if got := configGeneration(t, srv.URL); got != 0 {
		t.Fatalf("generation=%v want 0 after rejected bundles", got)
	}
}

// TestConfigApplyMergeAndReplace exercises both modes: merge overlays the
// supplied files onto the snapshot, replace makes the supplied set the whole
// snapshot (removing documents not supplied).
func TestConfigApplyMergeAndReplace(t *testing.T) {
	cfgDir := t.TempDir()
	_, _, srv := startA3RuntimeFull(t, filepath.Join(t.TempDir(), "modes.db"), helperArgv("resume=1"), nil, cfgDir)

	first := callJSON(t, authReq(t, "POST", srv.URL+"/v1/config/apply", map[string]any{
		"files": map[string]any{"agents.json": validAgentsDoc},
	}), http.StatusOK)
	if got, _ := first["generation"].(float64); got != 1 {
		t.Fatalf("merge #1 generation=%v want 1", first["generation"])
	}

	second := callJSON(t, authReq(t, "POST", srv.URL+"/v1/config/apply", map[string]any{
		"files": map[string]any{"triggers.json": validTriggerDoc}, "mode": "merge",
	}), http.StatusOK)
	if got, _ := second["generation"].(float64); got != 2 {
		t.Fatalf("merge #2 generation=%v want 2", second["generation"])
	}
	if names := configFileNames(t, srv.URL); !names["agents.json"] || !names["triggers.json"] {
		t.Fatalf("merge lost a file: %v", names)
	}

	third := callJSON(t, authReq(t, "POST", srv.URL+"/v1/config/apply", map[string]any{
		"files": map[string]any{"senders.json": validSenderDoc}, "mode": "replace",
	}), http.StatusOK)
	if got, _ := third["generation"].(float64); got != 3 {
		t.Fatalf("replace generation=%v want 3", third["generation"])
	}
	files, _ := third["files"].([]any)
	if len(files) != 1 || files[0] != "senders.json" {
		t.Fatalf("replace files=%v want [senders.json]", third["files"])
	}
	if names := configFileNames(t, srv.URL); names["agents.json"] || names["triggers.json"] || !names["senders.json"] {
		t.Fatalf("replace did not make the supplied set the snapshot: %v", names)
	}
	if _, err := os.Stat(filepath.Join(cfgDir, "agents.json")); !os.IsNotExist(err) {
		t.Fatalf("replace left agents.json (err=%v)", err)
	}
	if hits := itemsWithKey(t, srv, "/v1/senders", "senders", "mail"); len(hits) != 1 {
		t.Fatalf("replace sender not projected: %v", hits)
	}
}

// TestConfigApplyRejectsBadRequestShape covers mode, path and value validation
// at the HTTP boundary, including traversal attempts that must never escape the
// config root.
func TestConfigApplyRejectsBadRequestShape(t *testing.T) {
	root := t.TempDir()
	cfgDir := filepath.Join(root, "config")
	if err := os.MkdirAll(cfgDir, 0o750); err != nil {
		t.Fatalf("mkdir: %v", err)
	}
	_, _, srv := startA3RuntimeFull(t, filepath.Join(t.TempDir(), "shape.db"), helperArgv("resume=1"), nil, cfgDir)

	cases := []struct {
		name    string
		body    map[string]any
		pointer string
	}{
		{"relative-escape", map[string]any{"files": map[string]any{"../escape.json": "{}"}}, "/files/..~1escape.json"},
		{"absolute", map[string]any{"files": map[string]any{"/abs.json": "{}"}}, "/files/~1abs.json"},
		{"nested-traversal", map[string]any{"files": map[string]any{"a/../b.json": "{}"}}, "/files/a~1..~1b.json"},
		{"wrong-suffix", map[string]any{"files": map[string]any{"notes.txt": "{}"}}, "/files/notes.txt"},
		{"empty-path", map[string]any{"files": map[string]any{"": "{}"}}, "/files/"},
		{"non-string", map[string]any{"files": map[string]any{"x.json": 123}}, "/files/x.json"},
		{"empty-files", map[string]any{"files": map[string]any{}}, "/files"},
		{"bad-mode", map[string]any{"files": map[string]any{"x.json": "{}"}, "mode": "overwrite"}, "/mode"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			out := callJSON(t, authReq(t, "POST", srv.URL+"/v1/config/validate", tc.body), http.StatusUnprocessableEntity)
			if out["code"] != "validation_failed" {
				t.Fatalf("code=%v want validation_failed (%v)", out["code"], out)
			}
			fields := problemFields(out)
			if len(fields) != 1 || fields[0] != tc.pointer {
				t.Fatalf("pointers=%v want [%s] (%v)", fields, tc.pointer, out)
			}
			out = callJSON(t, authReq(t, "POST", srv.URL+"/v1/config/apply", tc.body), http.StatusUnprocessableEntity)
			if out["code"] != "validation_failed" {
				t.Fatalf("apply code=%v want validation_failed (%v)", out["code"], out)
			}
		})
	}
	if _, err := os.Stat(filepath.Join(root, "escape.json")); !os.IsNotExist(err) {
		t.Fatalf("path traversal wrote outside the config dir (err=%v)", err)
	}
	if entries, err := os.ReadDir(cfgDir); err != nil || len(entries) != 0 {
		t.Fatalf("rejected requests wrote %d config entries (err=%v)", len(entries), err)
	}

	// A non-boolean dry_run is a contract violation, not a silent false.
	badDry := map[string]any{"files": map[string]any{"x.json": "{}"}, "dry_run": "yes"}
	out := callJSON(t, authReq(t, "POST", srv.URL+"/v1/config/apply", badDry), http.StatusUnprocessableEntity)
	if fields := problemFields(out); len(fields) != 1 || fields[0] != "/dry_run" {
		t.Fatalf("dry_run pointers=%v (%v)", fields, out)
	}

	// Malformed JSON is a 400 invalid_request, matching the other write routes.
	req, err := http.NewRequest("POST", srv.URL+"/v1/config/apply", strings.NewReader("{"))
	if err != nil {
		t.Fatalf("request: %v", err)
	}
	req.Header.Set("Authorization", "Bearer "+apiToken)
	req.Header.Set("Content-Type", "application/json")
	out = callJSON(t, req, http.StatusBadRequest)
	if out["code"] != "invalid_request" {
		t.Fatalf("malformed body code=%v want invalid_request (%v)", out["code"], out)
	}
}

// TestConfigValidateUnconfigured proves a runtime without ConfigDir refuses
// validate/apply with a stable 501 instead of fabricating success.
func TestConfigValidateUnconfigured(t *testing.T) {
	_, _, srv := startA3Runtime(t, filepath.Join(t.TempDir(), "unconfigured.db"), helperArgv("resume=1"), nil)

	body := map[string]any{"files": map[string]any{"triggers.json": validTriggerDoc}}
	out := callJSON(t, authReq(t, "POST", srv.URL+"/v1/config/validate", body), http.StatusNotImplemented)
	if out["code"] != "service_unavailable" {
		t.Fatalf("validate code=%v (%v)", out["code"], out)
	}
	out = callJSON(t, authReq(t, "POST", srv.URL+"/v1/config/apply", body), http.StatusNotImplemented)
	if out["code"] != "service_unavailable" {
		t.Fatalf("apply code=%v (%v)", out["code"], out)
	}
}

// TestConfigApplyRestoresOnProjectionFailure proves a bundle that validates but
// fails operational projection leaves neither the new document nor a new
// generation behind: the previous file snapshot is restored and re-projected.
func TestConfigApplyRestoresOnProjectionFailure(t *testing.T) {
	cfgDir := t.TempDir()
	_, _, srv := startA3RuntimeFull(t, filepath.Join(t.TempDir(), "projection.db"), helperArgv("resume=1"), nil, cfgDir)

	first := callJSON(t, authReq(t, "POST", srv.URL+"/v1/config/apply", map[string]any{
		"files": map[string]any{"agents.json": validAgentsDoc},
	}), http.StatusOK)
	if got, _ := first["generation"].(float64); got != 1 {
		t.Fatalf("baseline generation=%v want 1", first["generation"])
	}

	// A builtin plugin key with no registered module passes document-shape
	// validation but fails pluginHost.Install during projection.
	badPlugins := `{"version":1,"plugins":[{"key":"no-such-module","kind":"channel","integration":"builtin","version":"1.0.0"}]}`
	out := callJSON(t, authReq(t, "POST", srv.URL+"/v1/config/apply", map[string]any{
		"files": map[string]any{"plugins.json": badPlugins},
	}), http.StatusUnprocessableEntity)
	if out["code"] != "config_apply_failed" {
		t.Fatalf("projection failure code=%v want config_apply_failed (%v)", out["code"], out)
	}
	if _, err := os.Stat(filepath.Join(cfgDir, "plugins.json")); !os.IsNotExist(err) {
		t.Fatalf("failed projection left plugins.json on disk (err=%v)", err)
	}
	if got := mustReadFile(t, filepath.Join(cfgDir, "agents.json")); got != validAgentsDoc {
		t.Fatalf("agents.json=%q want previous bytes", got)
	}
	if got := configGeneration(t, srv.URL); got != 1 {
		t.Fatalf("generation=%v want 1 after failed projection (no minted generation)", got)
	}
	if names := configFileNames(t, srv.URL); names["plugins.json"] || !names["agents.json"] {
		t.Fatalf("inventory after failed projection=%v", names)
	}
}

// TestConfigApplyFilesAreAtomicallyWritten guards the on-disk contract: a
// successful apply leaves exactly the supplied UTF-8 documents and no temp file
// debris.
func TestConfigApplyLeavesNoTempFiles(t *testing.T) {
	cfgDir := t.TempDir()
	_, _, srv := startA3RuntimeFull(t, filepath.Join(t.TempDir(), "temp.db"), helperArgv("resume=1"), nil, cfgDir)

	callJSON(t, authReq(t, "POST", srv.URL+"/v1/config/apply", map[string]any{
		"files": map[string]any{"agents.json": validAgentsDoc, "triggers.json": validTriggerDoc},
	}), http.StatusOK)

	entries, err := os.ReadDir(cfgDir)
	if err != nil {
		t.Fatalf("read config dir: %v", err)
	}
	var names []string
	for _, e := range entries {
		names = append(names, e.Name())
		if strings.Contains(e.Name(), ".tmp") {
			t.Fatalf("temporary file left behind: %s", e.Name())
		}
	}
	if len(names) != 2 {
		t.Fatalf("config dir entries=%v want exactly two documents", names)
	}
	var parsed map[string]any
	if err := json.Unmarshal([]byte(mustReadFile(t, filepath.Join(cfgDir, "agents.json"))), &parsed); err != nil {
		t.Fatalf("applied document is not JSON: %v", err)
	}
}
