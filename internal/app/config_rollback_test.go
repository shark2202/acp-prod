package app_test

import (
	"context"
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"acpprod/internal/app"
	config "acpprod/internal/config-reconciler"
)

// TestConfigRollbackGenerations drives the full HTTP path over a real temp
// ConfigDir and real SQLite: apply A, apply B, roll back to the previous
// generation, then to an explicit generation, and prove files, projections and
// generation history all agree.
func TestConfigRollbackGenerations(t *testing.T) {
	cfgDir := t.TempDir()
	_, rt, srv := startA3RuntimeFull(t, filepath.Join(t.TempDir(), "rollback.db"), helperArgv("resume=1"), nil, cfgDir)

	aFiles := map[string]any{"agents.json": validAgentsDoc, "triggers.json": validTriggerDoc}
	first := callJSON(t, authReq(t, "POST", srv.URL+"/v1/config/apply", map[string]any{
		"files": aFiles,
	}), http.StatusOK)
	if got, _ := first["generation"].(float64); got != 1 {
		t.Fatalf("apply A generation=%v want 1", first["generation"])
	}

	second := callJSON(t, authReq(t, "POST", srv.URL+"/v1/config/apply", map[string]any{
		"files": map[string]any{"senders.json": validSenderDoc}, "mode": "replace",
	}), http.StatusOK)
	if got, _ := second["generation"].(float64); got != 2 {
		t.Fatalf("apply B generation=%v want 2", second["generation"])
	}
	if _, err := os.Stat(filepath.Join(cfgDir, "agents.json")); !os.IsNotExist(err) {
		t.Fatalf("replace B left agents.json (err=%v)", err)
	}

	// Default target: newest recorded generation older than the live one.
	rolled := callJSON(t, authReq(t, "POST", srv.URL+"/v1/config/rollback", map[string]any{}), http.StatusOK)
	if rolled["rollback"] != true || rolled["applied"] != true || rolled["changed"] != true {
		t.Fatalf("rollback result=%v", rolled)
	}
	if got, _ := rolled["generation"].(float64); got != 3 {
		t.Fatalf("rollback generation=%v want 3", rolled["generation"])
	}
	if got, _ := rolled["source_generation"].(float64); got != 1 {
		t.Fatalf("source_generation=%v want 1", rolled["source_generation"])
	}
	if got, _ := rolled["previous_generation"].(float64); got != 2 {
		t.Fatalf("previous_generation=%v want 2", rolled["previous_generation"])
	}
	if got := mustReadFile(t, filepath.Join(cfgDir, "agents.json")); got != validAgentsDoc {
		t.Fatalf("agents.json=%q want previous bytes", got)
	}
	if got := mustReadFile(t, filepath.Join(cfgDir, "triggers.json")); got != validTriggerDoc {
		t.Fatalf("triggers.json=%q want previous bytes", got)
	}
	if _, err := os.Stat(filepath.Join(cfgDir, "senders.json")); !os.IsNotExist(err) {
		t.Fatalf("rollback left senders.json (err=%v)", err)
	}
	if names := configFileNames(t, srv.URL); !names["agents.json"] || !names["triggers.json"] || names["senders.json"] {
		t.Fatalf("rollback inventory=%v", names)
	}
	if got := configGeneration(t, srv.URL); got != 3 {
		t.Fatalf("inventory generation=%v want 3", got)
	}
	if hits := itemsWithKey(t, srv, "/v1/triggers", "triggers", "cfg-trigger"); len(hits) != 1 {
		t.Fatalf("rollback did not re-project trigger: %v", hits)
	}

	// An explicit target restores that generation's documents, even though it
	// is no longer the immediate predecessor.
	explicit := callJSON(t, authReq(t, "POST", srv.URL+"/v1/config/rollback", map[string]any{
		"to_generation": 2,
	}), http.StatusOK)
	if got, _ := explicit["generation"].(float64); got != 4 {
		t.Fatalf("explicit rollback generation=%v want 4", explicit["generation"])
	}
	if got, _ := explicit["source_generation"].(float64); got != 2 {
		t.Fatalf("explicit source_generation=%v want 2", explicit["source_generation"])
	}
	if got := mustReadFile(t, filepath.Join(cfgDir, "senders.json")); got != validSenderDoc {
		t.Fatalf("senders.json=%q want B bytes", got)
	}
	if _, err := os.Stat(filepath.Join(cfgDir, "agents.json")); !os.IsNotExist(err) {
		t.Fatalf("explicit rollback left agents.json (err=%v)", err)
	}

	// Rolling back to the live generation is an honest no-op: no new generation
	// and no duplicate history row.
	noop := callJSON(t, authReq(t, "POST", srv.URL+"/v1/config/rollback", map[string]any{
		"to_generation": 4,
	}), http.StatusOK)
	if noop["changed"] != false {
		t.Fatalf("no-op rollback changed=%v want false", noop["changed"])
	}
	if got, _ := noop["generation"].(float64); got != 4 {
		t.Fatalf("no-op generation=%v want 4", noop["generation"])
	}

	var rows, withFiles int
	if err := rt.DB.QueryRowContext(context.Background(),
		`SELECT COUNT(*), SUM(CASE WHEN files <> '{}' THEN 1 ELSE 0 END)
		   FROM config_snapshot WHERE workspace_id='default' AND environment_id='dev'`).
		Scan(&rows, &withFiles); err != nil {
		t.Fatalf("count snapshots: %v", err)
	}
	if rows != 4 || withFiles != 4 {
		t.Fatalf("snapshot rows=%d with files=%d want 4/4", rows, withFiles)
	}
}

// TestConfigRollbackErrors proves the stable failure surface: 501 without a
// ConfigDir, 409 with no previous generation, 404 for an unknown or cross-env
// generation, request validation, and that a failed rollback leaves the live
// config and generation untouched.
func TestConfigRollbackErrors(t *testing.T) {
	// Unconfigured ConfigDir degrades closed.
	_, _, unconfigured := startA3Runtime(t, filepath.Join(t.TempDir(), "unconfigured.db"), helperArgv("resume=1"), nil)
	out := callJSON(t, authReq(t, "POST", unconfigured.URL+"/v1/config/rollback", nil), http.StatusNotImplemented)
	if out["code"] != "service_unavailable" {
		t.Fatalf("unconfigured rollback code=%v (%v)", out["code"], out)
	}

	cfgDir := t.TempDir()
	_, rt, srv := startA3RuntimeFull(t, filepath.Join(t.TempDir(), "rollback-errors.db"), helperArgv("resume=1"), nil, cfgDir)

	// Nothing has been applied: no previous generation, and generation 1 has no
	// snapshot.
	out = callJSON(t, authReq(t, "POST", srv.URL+"/v1/config/rollback", nil), http.StatusConflict)
	if out["code"] != "config_rollback_unavailable" {
		t.Fatalf("empty history code=%v (%v)", out["code"], out)
	}
	out = callJSON(t, authReq(t, "POST", srv.URL+"/v1/config/rollback", map[string]any{
		"to_generation": 1,
	}), http.StatusNotFound)
	if out["code"] != "config_snapshot_not_found" {
		t.Fatalf("unknown generation code=%v (%v)", out["code"], out)
	}

	// Bad body shapes are rejected before any media write.
	out = callJSON(t, authReq(t, "POST", srv.URL+"/v1/config/rollback", map[string]any{
		"to_generation": "first",
	}), http.StatusUnprocessableEntity)
	if out["code"] != "validation_failed" {
		t.Fatalf("bad generation code=%v (%v)", out["code"], out)
	}
	if fields := problemFields(out); len(fields) != 1 || fields[0] != "/to_generation" {
		t.Fatalf("bad generation pointers=%v (%v)", fields, out)
	}
	req, err := http.NewRequest("POST", srv.URL+"/v1/config/rollback", strings.NewReader("{"))
	if err != nil {
		t.Fatalf("request: %v", err)
	}
	req.Header.Set("Authorization", "Bearer "+apiToken)
	req.Header.Set("Content-Type", "application/json")
	out = callJSON(t, req, http.StatusBadRequest)
	if out["code"] != "invalid_request" {
		t.Fatalf("malformed body code=%v (%v)", out["code"], out)
	}

	applied := callJSON(t, authReq(t, "POST", srv.URL+"/v1/config/apply", map[string]any{
		"files": map[string]any{"agents.json": validAgentsDoc},
	}), http.StatusOK)
	if got, _ := applied["generation"].(float64); got != 1 {
		t.Fatalf("baseline generation=%v want 1", applied["generation"])
	}

	// Unknown generation after history exists is a stable 404 and writes nothing.
	out = callJSON(t, authReq(t, "POST", srv.URL+"/v1/config/rollback", map[string]any{
		"to_generation": 99,
	}), http.StatusNotFound)
	if out["code"] != "config_snapshot_not_found" {
		t.Fatalf("missing generation code=%v (%v)", out["code"], out)
	}
	if got := mustReadFile(t, filepath.Join(cfgDir, "agents.json")); got != validAgentsDoc {
		t.Fatalf("unknown target changed agents.json: %q", got)
	}
	if got := configGeneration(t, srv.URL); got != 1 {
		t.Fatalf("unknown target changed generation: %v", got)
	}

	// The same generation recorded only in another environment is not visible:
	// history is workspace/environment scoped.
	if _, err := rt.DB.ExecContext(context.Background(),
		`INSERT INTO config_snapshot
		   (id, workspace_id, environment_id, generation, hash, actor, surface, applied_at, files)
		 VALUES ('snap_other_env', 'default', 'prod', 77, 'other', '', 'api',
		         '2026-01-01T00:00:00Z', '{}')`); err != nil {
		t.Fatalf("insert foreign env snapshot: %v", err)
	}
	out = callJSON(t, authReq(t, "POST", srv.URL+"/v1/config/rollback", map[string]any{
		"to_generation": 77,
	}), http.StatusNotFound)
	if out["code"] != "config_snapshot_not_found" {
		t.Fatalf("cross-env generation code=%v (%v)", out["code"], out)
	}

	// A recorded snapshot that validates but fails projection must leave the
	// current media and generation intact (ConfigApply's existing compensation).
	badPlugins := `{"version":1,"plugins":[{"key":"no-such-module","kind":"channel","integration":"builtin","version":"1.0.0"}]}`
	badFiles := map[string][]byte{"plugins.json": []byte(badPlugins)}
	badBlob, _ := json.Marshal(map[string]string{"plugins.json": badPlugins})
	if _, err := rt.DB.ExecContext(context.Background(),
		`INSERT INTO config_snapshot
		   (id, workspace_id, environment_id, generation, hash, actor, surface, applied_at, files)
		 VALUES ('snap_bad_projection', 'default', 'dev', 88, ?, '', 'api',
		         '2026-01-01T00:00:00Z', ?)`,
		config.HashSnapshot(badFiles), string(badBlob)); err != nil {
		t.Fatalf("insert bad projection snapshot: %v", err)
	}
	out = callJSON(t, authReq(t, "POST", srv.URL+"/v1/config/rollback", map[string]any{
		"to_generation": 88,
	}), http.StatusUnprocessableEntity)
	if out["code"] != "config_apply_failed" {
		t.Fatalf("failed projection code=%v want config_apply_failed (%v)", out["code"], out)
	}
	if _, err := os.Stat(filepath.Join(cfgDir, "plugins.json")); !os.IsNotExist(err) {
		t.Fatalf("failed rollback left plugins.json (err=%v)", err)
	}
	if got := mustReadFile(t, filepath.Join(cfgDir, "agents.json")); got != validAgentsDoc {
		t.Fatalf("failed rollback changed agents.json: %q", got)
	}
	if got := configGeneration(t, srv.URL); got != 1 {
		t.Fatalf("failed rollback minted generation: %v", got)
	}
}

// TestConfigRollbackHistorySurvivesRestart proves the history row and the
// generation floor are durable: after the runtime is closed and reopened on the
// same DB, the live generation is restored and the previous snapshot can still
// be rolled back.
func TestConfigRollbackHistorySurvivesRestart(t *testing.T) {
	cfgDir := t.TempDir()
	dbPath := filepath.Join(t.TempDir(), "restart.db")
	ctx := context.Background()

	rt1, err := app.NewRuntime(ctx, app.RuntimeConfig{
		DBPath: dbPath, AgentKey: "fake", AgentArgv: helperArgv("resume=1"), ConfigDir: cfgDir,
	})
	if err != nil {
		t.Fatalf("NewRuntime: %v", err)
	}
	first, err := rt1.ConfigApply(ctx, map[string][]byte{"agents.json": []byte(validAgentsDoc)}, "merge", false)
	if err != nil {
		t.Fatalf("apply A: %v", err)
	}
	if first["generation"] != uint64(1) {
		t.Fatalf("apply A generation=%v want 1", first["generation"])
	}
	second, err := rt1.ConfigApply(ctx, map[string][]byte{"senders.json": []byte(validSenderDoc)}, "replace", false)
	if err != nil {
		t.Fatalf("apply B: %v", err)
	}
	if second["generation"] != uint64(2) {
		t.Fatalf("apply B generation=%v want 2", second["generation"])
	}
	rt1.Close()

	rt2, err := app.NewRuntime(ctx, app.RuntimeConfig{
		DBPath: dbPath, AgentKey: "fake", AgentArgv: helperArgv("resume=1"), ConfigDir: cfgDir,
	})
	if err != nil {
		t.Fatalf("reopen NewRuntime: %v", err)
	}
	defer rt2.Close()
	inventory, err := rt2.ConfigInventory(ctx)
	if err != nil {
		t.Fatalf("inventory: %v", err)
	}
	if inventory["generation"] != uint64(2) {
		t.Fatalf("restored generation=%v want 2", inventory["generation"])
	}
	rolled, err := rt2.ConfigRollback(ctx, nil)
	if err != nil {
		t.Fatalf("rollback after restart: %v", err)
	}
	if rolled["generation"] != uint64(3) || rolled["source_generation"] != uint64(1) {
		t.Fatalf("rollback after restart=%v want generation 3 from 1", rolled)
	}
	if got := mustReadFile(t, filepath.Join(cfgDir, "agents.json")); got != validAgentsDoc {
		t.Fatalf("agents.json=%q want A bytes", got)
	}
}
