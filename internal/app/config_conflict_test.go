package app_test

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"acpprod/internal/app"
	"acpprod/internal/ports"
)

const (
	conflictBaselineAgents = `{"version":1,"items":[{"key":"agent-one","spec":{}}]}`
	conflictLosingAgents   = `{"version":1,"items":[{"key":"agent-one","spec":{"file":"winner"}}]}`
	conflictWinnerDocument = `{"kind":"agent","key":"agent-one","spec":{"api":"winner"}}`
)

func conflictRef() ports.ResourceRef {
	return ports.ResourceRef{WorkspaceID: "default", EnvironmentID: "dev", Kind: "agent", Key: "agent-one"}
}

// applyAgents commits the baseline through the public apply surface so the
// resource row exists at generation 1, exactly as a real file apply would.
func applyAgents(t *testing.T, srvURL string) map[string]any {
	t.Helper()
	return callJSON(t, authReq(t, "POST", srvURL+"/v1/config/apply", map[string]any{
		"files": map[string]any{"agents.json": conflictBaselineAgents},
	}), http.StatusOK)
}

// commitAPIWinner simulates an API-side write that moved the resource past the
// file apply's expected generation: the store row is now the committed winner.
func commitAPIWinner(t *testing.T, rt *app.Runtime) uint64 {
	t.Helper()
	ctx := context.Background()
	cur, err := rt.ResourceStore.Get(ctx, conflictRef())
	if err != nil {
		t.Fatalf("get baseline resource: %v", err)
	}
	if cur.Generation != 1 {
		t.Fatalf("baseline generation=%d want 1", cur.Generation)
	}
	gen, err := rt.ResourceStore.Put(ctx, ports.Resource{
		Ref:        conflictRef(),
		Generation: cur.Generation,
		Spec: map[string]any{
			"kind": "agent", "key": "agent-one",
			"spec": map[string]any{"api": "winner"},
		},
	}, cur.Generation)
	if err != nil {
		t.Fatalf("commit api winner: %v", err)
	}
	return gen
}

// seedConflict records the losing file snapshot and the committed winner the
// same way the reconciler does on a failed CAS.
func seedConflict(t *testing.T, rt *app.Runtime, currentGen uint64) {
	t.Helper()
	sum := sha256.Sum256([]byte(conflictLosingAgents))
	err := rt.RecordConfigConflict(context.Background(), ports.ConfigConflict{
		Key: "agent-one", Kind: "agent", FilePath: "agents.json",
		FileHash:           hex.EncodeToString(sum[:]),
		ExpectedGeneration: 1,
		CurrentGeneration:  currentGen,
		ProviderGeneration: 1,
		LosingFiles:        map[string][]byte{"agents.json": []byte(conflictLosingAgents)},
		CurrentDocument:    []byte(conflictWinnerDocument),
	})
	if err != nil {
		t.Fatalf("record conflict: %v", err)
	}
}

func conflictList(t *testing.T, srvURL string) []any {
	t.Helper()
	status := callJSON(t, authReq(t, "GET", srvURL+"/v1/config/status", nil), http.StatusOK)
	raw, _ := status["conflicts"].([]any)
	return raw
}

func storeSpec(t *testing.T, rt *app.Runtime) (uint64, map[string]any) {
	t.Helper()
	rec, err := rt.ResourceStore.Get(context.Background(), conflictRef())
	if err != nil {
		t.Fatalf("get resource: %v", err)
	}
	spec, _ := rec.Spec["spec"].(map[string]any)
	return rec.Generation, spec
}

// FR-CFG7 take_file: the preserved file-side version is reapplied through the
// normal apply path and wins the store, while status stops reporting the
// conflict.
func TestConfigResolveTakeFileReappliesFileVersion(t *testing.T) {
	cfgDir := t.TempDir()
	_, rt, srv := startA3RuntimeFull(t, filepath.Join(t.TempDir(), "resolve-file.db"), helperArgv("resume=1"), nil, cfgDir)
	applyAgents(t, srv.URL)
	winnerGen := commitAPIWinner(t, rt)
	seedConflict(t, rt, winnerGen)

	conflicts := conflictList(t, srv.URL)
	if len(conflicts) != 1 {
		t.Fatalf("status conflicts=%v want exactly one", conflicts)
	}
	first, _ := conflicts[0].(map[string]any)
	if first["key"] != "agent-one" || first["file_path"] != "agents.json" {
		t.Fatalf("conflict metadata=%v", first)
	}
	if first["expected_generation"] != float64(1) || first["current_generation"] != float64(winnerGen) {
		t.Fatalf("conflict generations=%v want 1/%d", first, winnerGen)
	}
	if hash, _ := first["file_hash"].(string); hash == "" {
		t.Fatalf("conflict file_hash missing: %v", first)
	}

	out := callJSON(t, authReq(t, "POST", srv.URL+"/v1/config/resolve", map[string]any{
		"key": "agent-one", "strategy": "take_file",
	}), http.StatusOK)
	if out["resolved"] != true || out["strategy"] != "take_file" {
		t.Fatalf("resolve response=%v", out)
	}
	if got, _ := out["generation"].(float64); got != 2 {
		t.Fatalf("take_file generation=%v want 2", out["generation"])
	}
	onDisk := mustReadFile(t, filepath.Join(cfgDir, "agents.json"))
	if onDisk != conflictLosingAgents {
		t.Fatalf("agents.json=%q want the preserved file version", onDisk)
	}
	gen, spec := storeSpec(t, rt)
	if gen != 3 || spec["file"] != "winner" {
		t.Fatalf("store after take_file: generation=%d spec=%v want 3 + file winner", gen, spec)
	}
	if got := conflictList(t, srv.URL); len(got) != 0 {
		t.Fatalf("conflict still open after resolve: %v", got)
	}
	again := callJSON(t, authReq(t, "POST", srv.URL+"/v1/config/resolve", map[string]any{
		"key": "agent-one", "strategy": "take_file",
	}), http.StatusNotFound)
	if again["code"] != "not_found" {
		t.Fatalf("second resolve code=%v want not_found (%v)", again["code"], again)
	}
}

// FR-CFG7 take_api: the committed store row is kept and the provider's
// writeback converges the file onto that winner; no store content changes.
func TestConfigResolveTakeAPIKeepsCommittedStoreState(t *testing.T) {
	cfgDir := t.TempDir()
	_, rt, srv := startA3RuntimeFull(t, filepath.Join(t.TempDir(), "resolve-api.db"), helperArgv("resume=1"), nil, cfgDir)
	applyAgents(t, srv.URL)
	winnerGen := commitAPIWinner(t, rt)
	seedConflict(t, rt, winnerGen)

	out := callJSON(t, authReq(t, "POST", srv.URL+"/v1/config/resolve", map[string]any{
		"key": "agent-one", "strategy": "take_api",
	}), http.StatusOK)
	if out["resolved"] != true || out["strategy"] != "take_api" || out["writeback"] != true {
		t.Fatalf("take_api response=%v", out)
	}
	var doc struct {
		Items []struct {
			Key  string         `json:"key"`
			Spec map[string]any `json:"spec"`
		} `json:"items"`
	}
	if err := json.Unmarshal([]byte(mustReadFile(t, filepath.Join(cfgDir, "agents.json"))), &doc); err != nil {
		t.Fatalf("agents.json after take_api: %v", err)
	}
	if len(doc.Items) != 1 || doc.Items[0].Key != "agent-one" || doc.Items[0].Spec["api"] != "winner" {
		t.Fatalf("writeback did not converge the file to the committed winner: %+v", doc.Items)
	}
	if _, ok := doc.Items[0].Spec["file"]; ok {
		t.Fatalf("losing file spec survived take_api: %+v", doc.Items[0].Spec)
	}
	gen, spec := storeSpec(t, rt)
	if gen != winnerGen || spec["api"] != "winner" {
		t.Fatalf("store after take_api: generation=%d spec=%v want %d + api winner", gen, spec, winnerGen)
	}
	if got := conflictList(t, srv.URL); len(got) != 0 {
		t.Fatalf("conflict still open after take_api: %v", got)
	}
}

// Unknown keys, invalid strategies and a clean runtime are all explicit
// outcomes, never a fabricated resolution.
func TestConfigResolveRejectsUnknownAndMalformedRequests(t *testing.T) {
	_, _, srv := startA3RuntimeFull(t, filepath.Join(t.TempDir(), "resolve-none.db"), helperArgv("resume=1"), nil, t.TempDir())
	if got := conflictList(t, srv.URL); len(got) != 0 {
		t.Fatalf("fresh runtime reports conflicts: %v", got)
	}

	unknown := callJSON(t, authReq(t, "POST", srv.URL+"/v1/config/resolve", map[string]any{
		"key": "missing", "strategy": "take_file",
	}), http.StatusNotFound)
	if unknown["code"] != "not_found" {
		t.Fatalf("unknown key code=%v want not_found (%v)", unknown["code"], unknown)
	}

	badStrategy := callJSON(t, authReq(t, "POST", srv.URL+"/v1/config/resolve", map[string]any{
		"key": "agent-one", "strategy": "take_both",
	}), http.StatusUnprocessableEntity)
	if badStrategy["code"] != "validation_failed" || problemFields(badStrategy)[0] != "/strategy" {
		t.Fatalf("bad strategy=%v", badStrategy)
	}

	missingKey := callJSON(t, authReq(t, "POST", srv.URL+"/v1/config/resolve", map[string]any{
		"strategy": "take_file",
	}), http.StatusUnprocessableEntity)
	if missingKey["code"] != "validation_failed" || problemFields(missingKey)[0] != "/key" {
		t.Fatalf("missing key=%v", missingKey)
	}
}

// A conflict whose recorded winner has moved on cannot be resolved: 409 keeps
// the operator from clobbering a newer generation, and the record stays open.
// The same guard applies when the file media advanced past the recorded
// provider generation.
func TestConfigResolveStaleConflictIs409(t *testing.T) {
	cfgDir := t.TempDir()
	_, rt, srv := startA3RuntimeFull(t, filepath.Join(t.TempDir(), "resolve-stale.db"), helperArgv("resume=1"), nil, cfgDir)
	applyAgents(t, srv.URL)
	winnerGen := commitAPIWinner(t, rt)
	// Record a conflict that already lags the committed generation.
	seedConflict(t, rt, 1)

	out := callJSON(t, authReq(t, "POST", srv.URL+"/v1/config/resolve", map[string]any{
		"key": "agent-one", "strategy": "take_file",
	}), http.StatusConflict)
	if out["code"] != "config_conflict" {
		t.Fatalf("stale resolve code=%v want config_conflict (%v)", out["code"], out)
	}
	if gen, _ := storeSpec(t, rt); gen != winnerGen {
		t.Fatalf("stale resolve changed the store to generation %d", gen)
	}
	if got := conflictList(t, srv.URL); len(got) != 1 {
		t.Fatalf("stale resolve removed the conflict: %v", got)
	}

	// Re-record with a matching resource generation but a stale provider
	// generation, then advance the media through a replace apply that does not
	// include the conflicted file.
	seedConflict(t, rt, winnerGen)
	callJSON(t, authReq(t, "POST", srv.URL+"/v1/config/apply", map[string]any{
		"files": map[string]any{"senders.json": validSenderDoc}, "mode": "replace",
	}), http.StatusOK)
	out = callJSON(t, authReq(t, "POST", srv.URL+"/v1/config/resolve", map[string]any{
		"key": "agent-one", "strategy": "take_api",
	}), http.StatusConflict)
	if out["code"] != "config_conflict" {
		t.Fatalf("media-stale resolve code=%v want config_conflict (%v)", out["code"], out)
	}
	if msg, _ := out["detail"].(string); !strings.Contains(msg, "config media") {
		t.Fatalf("media-stale detail=%q want provider generation staleness", msg)
	}
	if got := conflictList(t, srv.URL); len(got) != 1 {
		t.Fatalf("media-stale resolve removed the conflict: %v", got)
	}
}

// The conflict store is outside the config document tree, so its files never
// become part of the config snapshot (the provider skips .acp-prod).
func TestConfigConflictStoreIsNotAConfigDocument(t *testing.T) {
	cfgDir := t.TempDir()
	_, rt, srv := startA3RuntimeFull(t, filepath.Join(t.TempDir(), "resolve-hidden.db"), helperArgv("resume=1"), nil, cfgDir)
	applyAgents(t, srv.URL)
	winnerGen := commitAPIWinner(t, rt)
	seedConflict(t, rt, winnerGen)

	inv := callJSON(t, authReq(t, "GET", srv.URL+"/v1/config", nil), http.StatusOK)
	raw, _ := inv["files"].([]any)
	for _, item := range raw {
		m, _ := item.(map[string]any)
		if name, _ := m["path"].(string); name == "" || name[0] == '.' {
			t.Fatalf("conflict store leaked into config inventory: %v", item)
		}
	}
	if _, err := os.Stat(filepath.Join(cfgDir, ".acp-prod", "conflicts")); err != nil {
		t.Fatalf("conflict dir not written: %v", err)
	}
}
