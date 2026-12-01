package app_test

import (
	"context"
	"net/http"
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

	// 1) The in-flight turn converged to an explicit terminal event.
	if n := countEvents(t, rt2, sid, "turn.cancelled") + countEvents(t, rt2, sid, "turn.failed"); n < 1 {
		t.Fatalf("in-flight turn left no terminal event after drain (convergence or loss failure)")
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
