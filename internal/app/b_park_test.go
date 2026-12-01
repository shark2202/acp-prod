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

// createSupervisedSessionHTTP creates a session with supervision enabled through
// the real /v1 API, so the supervisor's turn-end park applies. The non-supervised
// default preserves the A1 idle<-running behavior.
func createSupervisedSessionHTTP(t *testing.T, srv *httptest.Server) string {
	t.Helper()
	created := callJSON(t, authReq(t, "POST", srv.URL+"/v1/sessions",
		map[string]any{"agent": "fake", "supervision_enabled": true}), http.StatusCreated)
	sid, _ := created["session_id"].(string)
	if sid == "" {
		t.Fatalf("no session_id in %v", created)
	}
	return sid
}

// waitAgentSessionStatus polls the durable agent_session row (read-only) until it
// reports wantStatus/wantReason. This is exactly what the Sentinel sees: the park
// must be in the DB, not merely in the supervisor's in-memory store.
func waitAgentSessionStatus(t *testing.T, rt *app.Runtime, sid, wantStatus, wantReason string) {
	t.Helper()
	deadline := time.Now().Add(3 * time.Second)
	var status, reason string
	for {
		err := rt.DB.QueryRowContext(context.Background(),
			`SELECT status, COALESCE(wait_reason,'') FROM agent_session WHERE id = ?`, sid).
			Scan(&status, &reason)
		if err == nil && status == wantStatus && reason == wantReason {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("agent_session status=%q reason=%q, want %q/%q (err=%v)",
				status, reason, wantStatus, wantReason, err)
		}
		time.Sleep(20 * time.Millisecond)
	}
}

// waitTurnCompleted waits until at least n turn.completed events exist for the
// session, proving an agent turn actually executed (not just enqueued).
func waitTurnCompleted(t *testing.T, rt *app.Runtime, sid string, n int) {
	t.Helper()
	deadline := time.Now().Add(3 * time.Second)
	for {
		var got int
		_ = rt.DB.QueryRowContext(context.Background(),
			`SELECT COUNT(*) FROM event WHERE session_id = ? AND type = 'turn.completed'`, sid).Scan(&got)
		if got >= n {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("turn.completed=%d want >=%d", got, n)
		}
		time.Sleep(20 * time.Millisecond)
	}
}

// B-park-1: the explicit park API drives a Sentinel candidate end to end with no
// direct DB writes: POST park (ask_user) -> tick -> question escalation -> reply
// -> the same session executes a supervision turn.
func TestAppB_ParkAPIResumes(t *testing.T) {
	_, rt, srv := startA3Runtime(t, filepath.Join(t.TempDir(), "bpark.db"), helperArgv("resume=1"), nil)
	sid := createSupervisedSessionHTTP(t, srv)
	putPolicy(t, srv, sid, map[string]any{
		"enabled": true, "classify_after_seconds": 0, "max_nudges": 5, "escalate_on_hard_blocker": true,
	})

	// Park through the real API — never a direct DB write.
	pr := callJSON(t, authReq(t, "POST", srv.URL+"/v1/sessions/"+sid+"/park",
		map[string]any{"wait_reason": "ask_user"}), http.StatusOK)
	if pr["status"] != "waiting" || pr["wait_reason"] != "ask_user" {
		t.Fatalf("park response=%v want waiting/ask_user", pr)
	}
	waitAgentSessionStatus(t, rt, sid, "waiting", "ask_user")

	if _, err := rt.Sentinel.Tick(context.Background(), time.Now().UTC()); err != nil {
		t.Fatalf("tick: %v", err)
	}
	escs := listEscalations(t, srv)
	if len(escs) != 1 || escs[0]["kind"] != "question" || escs[0]["session_id"] != sid {
		t.Fatalf("escalations=%v want one question for %s", escs, sid)
	}
	id, _ := escs[0]["id"].(string)

	reply := callJSON(t, authReq(t, "POST", srv.URL+"/v1/escalations/"+id+"/reply",
		map[string]any{"text": "go ahead"}), http.StatusOK)
	if reply["status"] != "resolved" {
		t.Fatalf("reply=%v want resolved", reply)
	}
	// The reply resumed the SAME session: a supervision turn executed.
	waitTurnCompleted(t, rt, sid, 1)
}

// B-park-2: the production turn-end park source. A supervised session whose
// agent returns `refusal` parks at turn end (wait_reason=blocker) inside the
// supervisor (wired to the DB via OnStateChange) — no test writes the DB. A nil
// classifier still escalates the deterministic hard blocker.
func TestAppB_TurnEndParkRefusal(t *testing.T) {
	_, rt, srv := startA3Runtime(t, filepath.Join(t.TempDir(), "brefuse.db"),
		helperArgv("resume=1", "stop=refusal"), nil)
	sid := createSupervisedSessionHTTP(t, srv)
	putPolicy(t, srv, sid, map[string]any{
		"enabled": true, "classify_after_seconds": 0, "max_nudges": 5, "escalate_on_hard_blocker": true,
	})

	callJSON(t, authReq(t, "POST", srv.URL+"/v1/sessions/"+sid+"/turns",
		map[string]any{"text": "do the work"}), http.StatusAccepted)
	// The supervisor parks the supervised session at turn end and mirrors it to
	// agent_session; a refusal is a hard blocker per docs/15 §6.
	waitAgentSessionStatus(t, rt, sid, "waiting", "blocker")

	if _, err := rt.Sentinel.Tick(context.Background(), time.Now().UTC()); err != nil {
		t.Fatalf("tick: %v", err)
	}
	escs := listEscalations(t, srv)
	if len(escs) != 1 || escs[0]["kind"] != "blocker" {
		t.Fatalf("escalations=%v want one blocker", escs)
	}
	id, _ := escs[0]["id"].(string)

	reply := callJSON(t, authReq(t, "POST", srv.URL+"/v1/escalations/"+id+"/reply",
		map[string]any{"text": "continue"}), http.StatusOK)
	if reply["status"] != "resolved" {
		t.Fatalf("reply=%v want resolved", reply)
	}
	// The first (refusal) turn plus the reply turn both executed.
	waitTurnCompleted(t, rt, sid, 2)
}

// B-park-3: a non-supervised session keeps the A1 idle<-running behavior. It must
// NOT be parked at turn end (otherwise A1 no-regression breaks and every plain
// session would become a Sentinel candidate).
func TestAppB_NonSupervisedStaysIdle(t *testing.T) {
	_, rt, srv := startA3Runtime(t, filepath.Join(t.TempDir(), "bidle.db"), helperArgv("resume=1"), nil)
	sid := createSession(t, srv) // supervision_enabled defaults false

	callJSON(t, authReq(t, "POST", srv.URL+"/v1/sessions/"+sid+"/turns",
		map[string]any{"text": "hi"}), http.StatusAccepted)
	waitTurnCompleted(t, rt, sid, 1)

	snap := callJSON(t, authReq(t, "GET", srv.URL+"/v1/sessions/"+sid+"/snapshot", nil), http.StatusOK)
	if snap["status"] != "idle" {
		t.Fatalf("A1 regression: non-supervised session status=%v want idle", snap["status"])
	}
}

// TestAppB_ParkRejectsUnknownReason is the park endpoint's input boundary: an
// unrecognized wait_reason is a validation error, not a silent park.
func TestAppB_ParkRejectsUnknownReason(t *testing.T) {
	_, _, srv := startA3Runtime(t, filepath.Join(t.TempDir(), "bbad.db"), helperArgv("resume=1"), nil)
	sid := createSupervisedSessionHTTP(t, srv)
	callJSON(t, authReq(t, "POST", srv.URL+"/v1/sessions/"+sid+"/park",
		map[string]any{"wait_reason": "bogus"}), http.StatusUnprocessableEntity)
}
