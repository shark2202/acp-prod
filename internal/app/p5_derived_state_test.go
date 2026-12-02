package app_test

import (
	"net/http"
	"path/filepath"
	"testing"
	"time"
)

// TestP5_TurnStatusProjectionAndUsageBackfill verifies the two P5 residuals:
// a turn's durable status follows its events (not always "queued"), and a
// restart reconstructs usage_record from the event log without double-counting.
func TestP5_TurnStatusProjectionAndUsageBackfill(t *testing.T) {
	dbPath := filepath.Join(t.TempDir(), "p5.db")
	_, rt, srv := startA3Runtime(t, dbPath, helperArgv("resume=1"), nil)
	sid := createSession(t, srv)

	created := callJSON(t, authReq(t, "POST", srv.URL+"/v1/sessions/"+sid+"/turns",
		map[string]any{"text": "do work"}), http.StatusAccepted)
	tid, _ := created["turn_id"].(string)
	if tid == "" {
		t.Fatalf("no turn_id in %v", created)
	}
	waitTurnCompleted(t, rt, sid, 1)

	turn := callJSON(t, authReq(t, "GET", srv.URL+"/v1/turns/"+tid, nil), http.StatusOK)
	if !waitCond(t, 5*time.Second, func() bool {
		turn = callJSON(t, authReq(t, "GET", srv.URL+"/v1/turns/"+tid, nil), http.StatusOK)
		return turn["status"] == "completed"
	}) {
		t.Fatalf("live turn status=%v want completed", turn["status"])
	}
	if turn["ended_at"] == nil || turn["ended_at"] == "" {
		t.Fatalf("live turn ended_at=%v want non-empty", turn["ended_at"])
	}
	if !waitCond(t, 5*time.Second, func() bool {
		return usageTurns(t, srv, "session", sid) == 1
	}) {
		t.Fatalf("live usage turns=%d want 1", usageTurns(t, srv, "session", sid))
	}

	// Simulate a crash after the event was durable but before the recorder
	// persisted the derived usage row: remove it, then restart on the same DB.
	if _, err := rt.DB.Exec(`DELETE FROM usage_record`); err != nil {
		t.Fatalf("delete usage: %v", err)
	}
	srv.Close()
	rt.Close()

	_, _, srv2 := startA3Runtime(t, dbPath, helperArgv("resume=1"), nil)
	if got := usageTurns(t, srv2, "session", sid); got != 1 {
		t.Fatalf("backfilled usage turns=%d want 1 (no loss, no double count)", got)
	}
	turn = callJSON(t, authReq(t, "GET", srv2.URL+"/v1/turns/"+tid, nil), http.StatusOK)
	if turn["status"] != "completed" {
		t.Fatalf("backfilled turn status=%v want completed", turn["status"])
	}
}
