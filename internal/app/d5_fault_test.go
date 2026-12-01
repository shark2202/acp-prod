package app_test

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"testing"
	"time"

	"acpprod/internal/app"
)

// D5 fault drills (STATUS.md §3.8): each test exercises a real failure against
// real SQLite + the fake agent subprocess (no mocks bypassing the runtime).

// startD5 launches an Access+Runtime over httptest WITHOUT auto-cleanup, so a
// test can close it explicitly (e.g. to simulate a DB outage / restart) and then
// start a replacement on the same database file.
func startD5(t *testing.T, dbPath string, argv []string) (*app.Access, *app.Runtime, *httptest.Server) {
	t.Helper()
	return startD5c(t, dbPath, argv, nil)
}

// startD5c is startD5 with a hook to mutate the RuntimeConfig (e.g. a tiny
// DrainTimeout to exercise the bounded-drain abandoner path).
func startD5c(t *testing.T, dbPath string, argv []string, mutate func(*app.RuntimeConfig)) (*app.Access, *app.Runtime, *httptest.Server) {
	t.Helper()
	access, rt, srv, err := tryStartD5(t, dbPath, argv, mutate)
	if err != nil {
		t.Fatalf("NewRuntime: %v", err)
	}
	return access, rt, srv
}

// tryStartD5 is the non-fatal form used when reopening a database that a drain
// just released: the previous runtime's last in-flight writer can still hold the
// single SQLite connection for a moment, so callers may retry on error.
func tryStartD5(t *testing.T, dbPath string, argv []string, mutate func(*app.RuntimeConfig)) (*app.Access, *app.Runtime, *httptest.Server, error) {
	t.Helper()
	access, err := app.NewAccess(app.AccessConfig{
		ObjectRoot:    t.TempDir(),
		APIBaseURL:    "http://127.0.0.1",
		Token:         apiToken,
		WorkspaceID:   "default",
		EnvironmentID: "dev",
		Scopes:        []string{"admin:*"},
		LogWriter:     io.Discard,
	})
	if err != nil {
		t.Fatalf("NewAccess: %v", err)
	}
	rc := app.RuntimeConfig{
		DBPath:    dbPath,
		AgentKey:  "fake",
		AgentArgv: argv,
	}
	if mutate != nil {
		mutate(&rc)
	}
	rt, err := app.NewRuntime(context.Background(), rc)
	if err != nil {
		access.Close()
		return nil, nil, nil, err
	}
	access.AttachRuntime(rt)
	if _, err := access.Health.Check(context.Background()); err != nil {
		rt.Close()
		access.Close()
		return nil, nil, nil, err
	}
	return access, rt, httptest.NewServer(access.Handler()), nil
}

func closeD5(srv *httptest.Server, rt *app.Runtime, access *app.Access) {
	srv.Close()
	rt.Close()
	access.Close()
}

func countTable(t *testing.T, rt *app.Runtime, table string) int {
	t.Helper()
	var n int
	if err := rt.DB.QueryRowContext(context.Background(), `SELECT COUNT(*) FROM `+table).Scan(&n); err != nil {
		t.Fatalf("count %s: %v", table, err)
	}
	return n
}

// D5(a): an agent process that dies mid-turn leaves the session errored (failed)
// and recoverable; the crash produces no spurious escalation, and the recovered
// session escalates exactly once even across repeated ticks (no duplicates).
func TestD5_AgentCrashRecoversNoDuplicateEscalation(t *testing.T) {
	_, rt, srv := startA3Runtime(t, filepath.Join(t.TempDir(), "d5a.db"),
		helperArgv("resume=1", "crash=1", "stop=refusal"), nil)
	sid := createSupervisedSessionHTTP(t, srv)
	putPolicy(t, srv, sid, map[string]any{
		"enabled": true, "classify_after_seconds": 0, "max_nudges": 5, "escalate_on_hard_blocker": true,
	})

	// The prompt carries the crash marker: the agent process exits without ever
	// writing the session/prompt response, so the turn cannot complete.
	callJSON(t, authReq(t, "POST", srv.URL+"/v1/sessions/"+sid+"/turns",
		map[string]any{"text": "CRASH: die mid-turn"}), http.StatusAccepted)
	waitAgentSessionStatus(t, rt, sid, "failed", "")

	// Exactly one durable turn.failed event proves the turn really executed and
	// failed (not just enqueued).
	var failed int
	if err := rt.DB.QueryRowContext(context.Background(),
		`SELECT COUNT(*) FROM event WHERE session_id=? AND type='turn.failed'`, sid).Scan(&failed); err != nil {
		t.Fatalf("count turn.failed: %v", err)
	}
	if failed != 1 {
		t.Fatalf("turn.failed=%d want exactly 1", failed)
	}

	// An errored session is not a park candidate: ticking must not escalate it.
	for i := 0; i < 2; i++ {
		if _, err := rt.Sentinel.Tick(context.Background(), time.Now().UTC()); err != nil {
			t.Fatalf("tick: %v", err)
		}
	}
	if escs := listEscalations(t, srv); len(escs) != 0 {
		t.Fatalf("crash produced %d escalations, want 0: %v", len(escs), escs)
	}

	// Recover: a normal turn relaunches a process and resumes the SAME ACP session
	// (the fake agent returns refusal, so the supervised session parks as a hard
	// blocker at turn end).
	callJSON(t, authReq(t, "POST", srv.URL+"/v1/sessions/"+sid+"/turns",
		map[string]any{"text": "hello again"}), http.StatusAccepted)
	waitTurnCompleted(t, rt, sid, 1)
	waitAgentSessionStatus(t, rt, sid, "waiting", "blocker")

	// Repeated ticks must yield exactly one open escalation (idempotent).
	for i := 0; i < 3; i++ {
		if _, err := rt.Sentinel.Tick(context.Background(), time.Now().UTC()); err != nil {
			t.Fatalf("tick: %v", err)
		}
	}
	escs := listEscalations(t, srv)
	if len(escs) != 1 || escs[0]["kind"] != "blocker" || escs[0]["session_id"] != sid {
		t.Fatalf("escalations=%v want exactly one blocker for %s", escs, sid)
	}
}

// D5(b): closing the database makes writes fail with 503 (not 500), /readyz goes
// down, and a fresh process on the same file recovers with prior data intact
// (no corruption).
func TestD5_DBDown503ThenRecovers(t *testing.T) {
	path := filepath.Join(t.TempDir(), "d5b.db")
	access, rt, srv := startD5(t, path, helperArgv("resume=1"))
	sid := createSession(t, srv) // durable state to survive the outage

	// Simulate a DB outage by closing the shared handle, reads included.
	if err := rt.DB.Close(); err != nil {
		t.Fatalf("close db: %v", err)
	}

	// A write now must be a 503 service_unavailable, not a 500 or a success.
	body := callJSON(t, authReq(t, "POST", srv.URL+"/v1/sessions",
		map[string]any{"agent": "fake"}), http.StatusServiceUnavailable)
	if body["code"] != "service_unavailable" {
		t.Fatalf("db-down problem code=%v want service_unavailable (%v)", body["code"], body)
	}
	// Liveness stays up; readiness reflects the live DB probe going down.
	if r := callJSON(t, authReq(t, "GET", srv.URL+"/readyz", nil), http.StatusServiceUnavailable); r["Status"] != "down" {
		t.Fatalf("readyz status=%v want down", r["Status"])
	}

	// Shut the dead runtime down and reopen on the same file: no corruption.
	closeD5(srv, rt, access)
	var ic string
	access2, rt2, srv2 := startD5(t, path, helperArgv("resume=1"))
	defer closeD5(srv2, rt2, access2)
	if err := rt2.DB.QueryRowContext(context.Background(), `PRAGMA integrity_check`).Scan(&ic); err != nil {
		t.Fatalf("integrity_check: %v", err)
	}
	if ic != "ok" {
		t.Fatalf("integrity_check=%q want ok", ic)
	}
	// The pre-outage session survived, and new writes succeed again.
	callJSON(t, authReq(t, "GET", srv2.URL+"/v1/sessions/"+sid+"/snapshot", nil), http.StatusOK)
	if got := createSession(t, srv2); got == "" {
		t.Fatal("session create after recovery returned empty id")
	}
}

// D5(f): a write that fails at the storage layer surfaces as 503 with clean
// durable state (no partial agent/agent_session rows), and recovers once writes
// are accepted again. Readiness stays up because reads (the DB probe) still work,
// so this exercises the storage-error mapping, not the readiness gate.
func TestD5_WriteFailure503CleanState(t *testing.T) {
	access, rt, srv := startD5(t, filepath.Join(t.TempDir(), "d5f.db"), helperArgv("resume=1"))
	defer closeD5(srv, rt, access)
	_ = createSession(t, srv) // baseline durable rows

	baseSessions := countTable(t, rt, "agent_session")
	baseAgents := countTable(t, rt, "agent")

	// Force every write on the single connection to fail as "readonly database"
	// while reads (SELECT 1) still succeed, so /readyz stays up.
	if _, err := rt.DB.ExecContext(context.Background(), `PRAGMA query_only=ON`); err != nil {
		t.Fatalf("query_only on: %v", err)
	}
	body := callJSON(t, authReq(t, "POST", srv.URL+"/v1/sessions",
		map[string]any{"agent": "fake"}), http.StatusServiceUnavailable)
	if body["code"] != "service_unavailable" {
		t.Fatalf("write-failure problem code=%v want service_unavailable (%v)", body["code"], body)
	}
	// Clean state: the failed create committed no partial rows.
	if got := countTable(t, rt, "agent_session"); got != baseSessions {
		t.Fatalf("agent_session rows=%d want %d (partial write leaked)", got, baseSessions)
	}
	if got := countTable(t, rt, "agent"); got != baseAgents {
		t.Fatalf("agent rows=%d want %d (partial write leaked)", got, baseAgents)
	}

	// Recovery: lift the fault and a fresh create succeeds and persists.
	if _, err := rt.DB.ExecContext(context.Background(), `PRAGMA query_only=OFF`); err != nil {
		t.Fatalf("query_only off: %v", err)
	}
	if got := createSession(t, srv); got == "" {
		t.Fatal("session create after recovery returned empty id")
	}
	if got := countTable(t, rt, "agent_session"); got != baseSessions+1 {
		t.Fatalf("agent_session rows=%d want %d after recovery", got, baseSessions+1)
	}
}
