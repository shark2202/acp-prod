package app_test

import (
	"context"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"testing"
	"time"

	"acpprod/internal/app"
)

// TestD7_GracefulDrainConvergesInFlight is the D7 drain drill (STATUS §3.8 D7).
// A slow turn is genuinely in flight when the process tears down. The shutdown
// path (HTTP listener closed first by cmd/server, then Runtime.Close ->
// Supervisor.Shutdown) must let that turn reach a durable terminal event before
// the database is closed: in-flight convergence, accepted events not lost, and a
// gap-free append-only event log. "Stop accepting new" is the HTTP listener
// shutdown plus Supervisor.closed; "abandoners marked failed" is the bounded
// force-fail path in Supervisor.Shutdown (exercised when a turn outlives
// DrainTimeout).
func TestD7_GracefulDrainConvergesInFlight(t *testing.T) {
	path := filepath.Join(t.TempDir(), "drain.db")
	access, rt, srv := startD5(t, path, helperArgv("resume=1", "delay=2s"))
	sid := createSession(t, srv)

	// Start a turn that will still be running when we shut down.
	callJSON(t, authReq(t, "POST", srv.URL+"/v1/sessions/"+sid+"/turns",
		map[string]any{"text": "slow work"}), http.StatusAccepted)
	if !waitCond(t, 5*time.Second, func() bool {
		return countEvents(t, rt, sid, "turn.started") >= 1
	}) {
		t.Fatalf("turn did not start before drain")
	}
	headBefore := maxEventSeq(t, rt)

	// Drain. closeD5 closes the HTTP listener (stop accepting) then Runtime.Close,
	// which now waits (bounded) for the in-flight turn to reach a terminal state
	// before it closes the DB.
	closeD5(srv, rt, access)

	// Reopen the same file to inspect what drain persisted durably.
	access2, rt2, srv2 := startD5(t, path, helperArgv("resume=1"))
	defer closeD5(srv2, rt2, access2)

	// 1) The in-flight turn converged to an explicit cancelled terminal event
	// (the drain-cancel path, not a forced abandoned failure).
	if n := countEvents(t, rt2, sid, "turn.cancelled"); n < 1 {
		t.Fatalf("in-flight turn did not converge to turn.cancelled after drain")
	}

	// 2) Accepted events are not lost: the durable head did not regress and the
	// append-only seq sequence has no gaps.
	if headAfter := maxEventSeq(t, rt2); headAfter < headBefore {
		t.Fatalf("durable event head regressed across drain: before=%d after=%d", headBefore, headAfter)
	}
	var gaps int
	if err := rt2.DB.QueryRowContext(context.Background(), `
		SELECT COUNT(*) FROM (
			SELECT seq, LAG(seq) OVER (ORDER BY seq) AS prev FROM event
		) WHERE prev IS NOT NULL AND seq <> prev + 1`).Scan(&gaps); err != nil {
		t.Fatalf("gap query: %v", err)
	}
	if gaps != 0 {
		t.Fatalf("event log has %d seq gaps after drain (lost events)", gaps)
	}
}

func maxEventSeq(t *testing.T, rt *app.Runtime) int64 {
	t.Helper()
	var n int64
	if err := rt.DB.QueryRowContext(context.Background(), `SELECT COALESCE(MAX(seq),0) FROM event`).Scan(&n); err != nil {
		t.Fatalf("max event seq: %v", err)
	}
	return n
}

// TestD7_GracefulDrainForceFailsAbandoner exercises the bounded-drain abandoner
// path (STATUS §3.8 D7: "放弃者标记显式失败"). With a DrainTimeout that expires
// immediately, a still-running turn must be force-failed explicitly — a durable
// turn.failed event carrying code=drain_timeout and a failed session state —
// rather than silently lost when the database closes.
func TestD7_GracefulDrainForceFailsAbandoner(t *testing.T) {
	path := filepath.Join(t.TempDir(), "drain-abandon.db")
	access, rt, srv := startD5c(t, path, helperArgv("resume=1", "delay=10s"), func(rc *app.RuntimeConfig) {
		rc.Supervisor.DrainTimeout = time.Nanosecond
	})
	sid := createSession(t, srv)
	callJSON(t, authReq(t, "POST", srv.URL+"/v1/sessions/"+sid+"/turns",
		map[string]any{"text": "slow work"}), http.StatusAccepted)
	if !waitCond(t, 5*time.Second, func() bool {
		return countEvents(t, rt, sid, "turn.started") >= 1
	}) {
		t.Fatalf("turn did not start before drain")
	}

	// The drain bound expires immediately, so Shutdown must force-fail the turn.
	closeD5(srv, rt, access)

	// Reopen the same file (retry briefly: the drained runtime's last writer can
	// still hold the single SQLite connection while it converges).
	var access2 *app.Access
	var rt2 *app.Runtime
	var srv2 *httptest.Server
	deadline := time.Now().Add(5 * time.Second)
	for {
		var err error
		access2, rt2, srv2, err = tryStartD5(t, path, helperArgv("resume=1"), nil)
		if err == nil {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("reopen after drained abandoner: %v", err)
		}
		time.Sleep(50 * time.Millisecond)
	}
	defer closeD5(srv2, rt2, access2)

	var forced int
	if err := rt2.DB.QueryRowContext(context.Background(),
		`SELECT COUNT(*) FROM event
		  WHERE session_id = ? AND type = 'turn.failed' AND data LIKE '%drain_timeout%'`,
		sid).Scan(&forced); err != nil {
		t.Fatalf("drain_timeout event query: %v", err)
	}
	if forced < 1 {
		t.Fatalf("abandoned turn has no durable turn.failed{drain_timeout} event")
	}
	var status string
	if err := rt2.DB.QueryRowContext(context.Background(),
		`SELECT status FROM agent_session WHERE id = ?`, sid).Scan(&status); err != nil {
		t.Fatalf("agent_session status: %v", err)
	}
	if status != "failed" {
		t.Fatalf("abandoned session status=%q want failed", status)
	}
}
