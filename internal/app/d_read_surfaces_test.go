package app_test

import (
	"encoding/json"
	"net/http"
	"path/filepath"
	"testing"
	"time"
)

// TestReadSurfacesTurnsAgentsTriggerRuns covers the read-only resources added
// after the MCP route audit: turns list/get, agents list/get and trigger runs.
func TestReadSurfacesTurnsAgentsTriggerRuns(t *testing.T) {
	_, _, srv := startA3Runtime(t, filepath.Join(t.TempDir(), "reads.db"), helperArgv("resume=1"), nil)
	sid := createSession(t, srv)
	callJSON(t, authReq(t, "POST", srv.URL+"/v1/sessions/"+sid+"/turns",
		map[string]any{"text": "do work"}), http.StatusAccepted)

	// The turn row exists as soon as POST returns, but `output` is written when the
	// turn finishes. Wait for that state instead of racing the agent.
	var first map[string]any
	deadline := time.Now().Add(15 * time.Second)
	for {
		turns := callJSON(t, authReq(t, "GET", srv.URL+"/v1/sessions/"+sid+"/turns?limit=10", nil), http.StatusOK)
		data, _ := turns["data"].([]any)
		if len(data) > 0 {
			first, _ = data[0].(map[string]any)
			if out, _ := first["output"].(string); out != "" {
				break
			}
		}
		if time.Now().After(deadline) {
			t.Fatalf("turn list never exposed persisted output for %s: %v", sid, first)
		}
		time.Sleep(25 * time.Millisecond)
	}
	tid, _ := first["id"].(string)
	if tid == "" {
		t.Fatalf("turn row missing id: %v", first)
	}
	if out, _ := first["output"].(string); out == "" {
		t.Fatalf("turn list omitted persisted plain-text output: %v", first)
	}
	got := callJSON(t, authReq(t, "GET", srv.URL+"/v1/turns/"+tid, nil), http.StatusOK)
	if got["id"] != tid || got["session_id"] != sid {
		t.Fatalf("turn get=%v want id=%s session=%s", got, tid, sid)
	}
	if out, _ := got["output"].(string); out == "" {
		t.Fatalf("turn get omitted persisted plain-text output: %v", got)
	}
	callJSON(t, authReq(t, "GET", srv.URL+"/v1/turns/turn_missing", nil), http.StatusNotFound)
	bad := callJSON(t, authReq(t, "GET", srv.URL+"/v1/sessions/"+sid+"/turns?after=abc", nil), http.StatusUnprocessableEntity)
	if bad["code"] != "validation_failed" {
		t.Fatalf("bad turn cursor code=%v want validation_failed", bad["code"])
	}

	agents := callJSON(t, authReq(t, "GET", srv.URL+"/v1/agents", nil), http.StatusOK)
	adata, _ := agents["data"].([]any)
	if len(adata) == 0 {
		t.Fatal("no agents registered")
	}
	afirst, _ := adata[0].(map[string]any)
	aid, _ := afirst["id"].(string)
	if aid == "" {
		t.Fatalf("agent row missing id: %v", afirst)
	}
	agot := callJSON(t, authReq(t, "GET", srv.URL+"/v1/agents/"+aid, nil), http.StatusOK)
	if agot["id"] != aid || agot["key"] == "" {
		t.Fatalf("agent get=%v want id=%s", agot, aid)
	}
	callJSON(t, authReq(t, "GET", srv.URL+"/v1/agents/agent_missing", nil), http.StatusNotFound)

	at := time.Now().Add(time.Hour).UTC().Format(time.RFC3339)
	trg := callJSON(t, authReq(t, "POST", srv.URL+"/v1/triggers", map[string]any{
		"name": "runs", "type": "schedule",
		"target":          map[string]any{"kind": "session", "session": sid},
		"schedule":        map[string]any{"at": at},
		"prompt_template": "x",
	}), http.StatusCreated)
	trid, _ := trg["id"].(string)
	if trid == "" {
		t.Fatalf("trigger missing id: %v", trg)
	}
	callJSON(t, authReq(t, "POST", srv.URL+"/v1/triggers/"+trid+"/run", nil), http.StatusAccepted)

	req := authReq(t, "GET", srv.URL+"/v1/triggers/"+trid+"/runs", nil)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("trigger runs: %v", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("trigger runs status=%d", resp.StatusCode)
	}
	var runs []map[string]any
	if err := json.NewDecoder(resp.Body).Decode(&runs); err != nil {
		t.Fatalf("decode runs: %v", err)
	}
	if len(runs) == 0 || runs[0]["run_id"] == "" {
		t.Fatalf("trigger runs=%v want at least one run_id", runs)
	}
}
