package app_test

import (
	"context"
	"database/sql"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"acpprod/internal/app"
	"acpprod/internal/ports"
)

// startA3Runtime builds an Access+Runtime with an injected classifier, serving it
// over httptest. The Sentinel tick loop is disabled; tests drive Tick directly so
// the assertions are deterministic.
func startA3Runtime(t *testing.T, dbPath string, argv []string, classify ports.ClassifyFn) (*app.Access, *app.Runtime, *httptest.Server) {
	t.Helper()
	return startA3RuntimeFull(t, dbPath, argv, classify, "")
}

func startA3RuntimeFull(t *testing.T, dbPath string, argv []string, classify ports.ClassifyFn, configDir string) (*app.Access, *app.Runtime, *httptest.Server) {
	t.Helper()
	return startA3RuntimeWith(t, dbPath, argv, classify, configDir, nil)
}

// startA3RuntimeWith is startA3RuntimeFull plus a construction-time hook for
// runtime config a test must set before source notifiers are bound and process
// notifiers are discovered.
func startA3RuntimeWith(t *testing.T, dbPath string, argv []string, classify ports.ClassifyFn, configDir string, mutate func(*app.RuntimeConfig)) (*app.Access, *app.Runtime, *httptest.Server) {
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
	cfg := app.RuntimeConfig{
		DBPath:              dbPath,
		AgentKey:            "fake",
		AgentArgv:           argv,
		SupervisionClassify: classify,
		ConfigDir:           configDir,
	}
	if mutate != nil {
		mutate(&cfg)
	}
	rt, err := app.NewRuntime(context.Background(), cfg)
	if err != nil {
		t.Fatalf("NewRuntime: %v", err)
	}
	access.AttachRuntime(rt)
	if _, err := access.Health.Check(context.Background()); err != nil {
		t.Fatalf("health check: %v", err)
	}
	srv := httptest.NewServer(access.Handler())
	t.Cleanup(func() {
		srv.Close()
		rt.Close()
		access.Close()
	})
	return access, rt, srv
}

func createSession(t *testing.T, srv *httptest.Server) string {
	t.Helper()
	created := callJSON(t, authReq(t, "POST", srv.URL+"/v1/sessions", map[string]any{"agent": "fake"}), http.StatusCreated)
	sid, _ := created["session_id"].(string)
	if sid == "" {
		t.Fatalf("no session_id in %v", created)
	}
	return sid
}

// park marks a session as waiting with the given wait_reason.
func park(t *testing.T, rt *app.Runtime, sid, waitReason string) {
	t.Helper()
	var wr any
	if waitReason != "" {
		wr = waitReason
	}
	if _, err := rt.DB.ExecContext(context.Background(),
		`UPDATE agent_session SET status='waiting', wait_reason=?, updated_at=? WHERE id=?`,
		wr, time.Now().UTC().Format(time.RFC3339), sid); err != nil {
		t.Fatalf("park: %v", err)
	}
}

func putPolicy(t *testing.T, srv *httptest.Server, sid string, body map[string]any) {
	t.Helper()
	callJSON(t, authReq(t, "PUT", srv.URL+"/v1/sessions/"+sid+"/supervision", body), http.StatusOK)
}

func listEscalations(t *testing.T, srv *httptest.Server) []map[string]any {
	t.Helper()
	out := callJSON(t, authReq(t, "GET", srv.URL+"/v1/escalations", nil), http.StatusOK)
	raw, _ := out["data"].([]any)
	items := make([]map[string]any, 0, len(raw))
	for _, r := range raw {
		if m, ok := r.(map[string]any); ok {
			items = append(items, m)
		}
	}
	return items
}

func tickCount(t *testing.T, rt *app.Runtime, sessionID string) int {
	t.Helper()
	var n int
	if err := rt.DB.QueryRowContext(context.Background(),
		`SELECT COALESCE(nudge_count,0) FROM supervision_state WHERE session_id=?`, sessionID).Scan(&n); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return 0
		}
		t.Fatalf("nudge_count: %v", err)
	}
	return n
}

// A3-1: park -> threshold -> escalation in inbox -> HTTP reply -> same session
// continues -> escalation resolved. Exercised through the real HTTP access plane.
func TestAppA31_ParkReply(t *testing.T) {
	_, rt, srv := startA3Runtime(t, filepath.Join(t.TempDir(), "a31.db"), helperArgv("resume=1"), nil)
	sid := createSession(t, srv)
	park(t, rt, sid, "ask_user")
	putPolicy(t, srv, sid, map[string]any{
		"enabled": true, "classify_after_seconds": 0, "max_nudges": 5, "escalate_on_hard_blocker": true,
	})

	if _, err := rt.Sentinel.Tick(context.Background(), time.Now().UTC()); err != nil {
		t.Fatalf("tick: %v", err)
	}
	escs := listEscalations(t, srv)
	if len(escs) != 1 {
		t.Fatalf("A3-1: escalations=%d want 1", len(escs))
	}
	esc := escs[0]
	if esc["session_id"] != sid || esc["kind"] != "question" {
		t.Fatalf("A3-1: escalation=%v", esc)
	}
	id, _ := esc["id"].(string)

	reply := callJSON(t, authReq(t, "POST", srv.URL+"/v1/escalations/"+id+"/reply", map[string]any{"text": "go ahead"}), http.StatusOK)
	if reply["status"] != "resolved" {
		t.Fatalf("A3-1: reply status=%v want resolved", reply["status"])
	}
	// The reply woke the same session: a supervision_reply-sourced turn was
	// persisted, distinct from a Kernel nudge (FR-SEN15).
	var turns int
	for i := 0; i < 50; i++ {
		_ = rt.DB.QueryRowContext(context.Background(),
			`SELECT COUNT(*) FROM turn WHERE session_id=? AND source='supervision_reply'`, sid).Scan(&turns)
		if turns > 0 {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	if turns == 0 {
		t.Fatal("A3-1: reply did not inject a supervision turn into the same session")
	}
}

// A3-2: a broken classifier is fail-safe (no nudge, no escalate) while the
// deterministic hard-blocker path still fires.
func TestAppA32_FailSafeClassifier(t *testing.T) {
	broken := func(context.Context, ports.ClassifyInput) (ports.ClassifyResult, error) {
		return ports.ClassifyResult{}, errors.New("broken json")
	}
	_, rt, srv := startA3Runtime(t, filepath.Join(t.TempDir(), "a32.db"), helperArgv("resume=1"), broken)
	sid := createSession(t, srv)
	park(t, rt, sid, "")
	putPolicy(t, srv, sid, map[string]any{"enabled": true, "classify_after_seconds": 0, "max_nudges": 5})

	if _, err := rt.Sentinel.Tick(context.Background(), time.Now().UTC()); err != nil {
		t.Fatalf("tick: %v", err)
	}
	if n := tickCount(t, rt, sid); n != 0 {
		t.Fatalf("A3-2: broken classifier nudged (count=%d), want no nudge", n)
	}
	if got := len(listEscalations(t, srv)); got != 0 {
		t.Fatalf("A3-2: broken classifier escalated (%d), want none", got)
	}

	// Deterministic path still fires: a hard blocker escalates.
	park(t, rt, sid, "error")
	if _, err := rt.Sentinel.Tick(context.Background(), time.Now().UTC()); err != nil {
		t.Fatalf("tick2: %v", err)
	}
	escs := listEscalations(t, srv)
	if len(escs) != 1 || escs[0]["kind"] != "blocker" {
		t.Fatalf("A3-2: hard blocker escalations=%v want one blocker", escs)
	}
}

// A3-4: completion is only explicit and idempotent; a new external turn opens a
// new episode (clears completion).
func TestAppA34_ExplicitCompletion(t *testing.T) {
	_, rt, srv := startA3Runtime(t, filepath.Join(t.TempDir(), "a34.db"), helperArgv("resume=1"), nil)
	sid := createSession(t, srv)
	park(t, rt, sid, "")
	putPolicy(t, srv, sid, map[string]any{"enabled": true, "classify_after_seconds": 0, "max_nudges": 5})

	// A tick does not complete the session.
	if _, err := rt.Sentinel.Tick(context.Background(), time.Now().UTC()); err != nil {
		t.Fatalf("tick: %v", err)
	}
	first := callJSON(t, authReq(t, "POST", srv.URL+"/v1/sessions/"+sid+"/complete", map[string]any{"summary": "done"}), http.StatusOK)
	if first["status"] != "completed" || first["completed_by"] != "human" {
		t.Fatalf("A3-4: completion=%v want completed/human", first)
	}
	second := callJSON(t, authReq(t, "POST", srv.URL+"/v1/sessions/"+sid+"/complete", map[string]any{"summary": "done"}), http.StatusOK)
	if second["status"] != "completed" {
		t.Fatalf("A3-4: repeat completion=%v want completed (idempotent)", second)
	}

	// A new external turn opens a new episode: completion is cleared.
	callJSON(t, authReq(t, "POST", srv.URL+"/v1/sessions/"+sid+"/turns", map[string]any{"text": "new work"}), http.StatusAccepted)
	var completedAt sql.NullString
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		err := rt.DB.QueryRowContext(context.Background(),
			`SELECT completed_at FROM supervision_state WHERE session_id=?`, sid).Scan(&completedAt)
		if err == nil && !completedAt.Valid {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	if completedAt.Valid {
		t.Fatalf("A3-4: new external input did not open a new episode (completed_at=%q)", completedAt.String)
	}
}

// A3-5: no MCPToolAdapter is attached to the A3 runtime (the standalone
// cmd/acp-mcp bridge is separate), and the privileged verbs are reachable only
// behind a human Bearer principal.
func TestAppA35_NoAgentSurface(t *testing.T) {
	access, _, srv := startA3Runtime(t, filepath.Join(t.TempDir(), "a35.db"), helperArgv("resume=1"), nil)

	if access.Components().MCPToolAdapter != nil {
		t.Fatal("A3-5: an MCP tool surface must not be wired in the A3 MVP")
	}
	// Unauthenticated access to reply/decide surfaces is rejected (an agent holds
	// no /v1 credential).
	for _, req := range []*http.Request{
		mustReq(t, "GET", srv.URL+"/v1/escalations"),
		mustReq(t, "POST", srv.URL+"/v1/escalations/esc_x/reply"),
		mustReq(t, "GET", srv.URL+"/v1/approvals"),
		mustReq(t, "POST", srv.URL+"/v1/approvals/apr_x/decide"),
	} {
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatalf("A3-5: %s %s: %v", req.Method, req.URL, err)
		}
		resp.Body.Close()
		if resp.StatusCode != http.StatusUnauthorized {
			t.Fatalf("A3-5: %s %s status=%d want 401", req.Method, req.URL, resp.StatusCode)
		}
	}
}

// The supervision.json file face projects per-session policy over the file
// defaults, and is ignored by the generic resource reconciler.
func TestAppA3FilePolicy(t *testing.T) {
	configDir := t.TempDir()
	_, rt, srv := startA3RuntimeFull(t, filepath.Join(t.TempDir(), "a3f.db"), helperArgv("resume=1"), nil, configDir)
	sid := createSession(t, srv)

	doc := `{"version":1,` +
		`"defaults":{"enabled":true,"classify_after_seconds":0,"escalate_on_hard_blocker":true},` +
		`"sessions":{"` + sid + `":{"max_nudges":2}}}`
	if err := os.WriteFile(filepath.Join(configDir, "supervision.json"), []byte(doc), 0o644); err != nil {
		t.Fatalf("write supervision.json: %v", err)
	}
	if err := rt.ApplyConfig(context.Background()); err != nil {
		t.Fatalf("apply config: %v", err)
	}

	got := callJSON(t, authReq(t, "GET", srv.URL+"/v1/sessions/"+sid+"/supervision", nil), http.StatusOK)
	if got["enabled"] != true {
		t.Fatalf("file policy: enabled=%v want true (from defaults)", got["enabled"])
	}
	if c, _ := got["classify_after_seconds"].(float64); int(c) != 0 {
		t.Fatalf("file policy: classify_after_seconds=%v want 0", got["classify_after_seconds"])
	}
	if n, _ := got["max_nudges"].(float64); int(n) != 2 {
		t.Fatalf("file policy: max_nudges=%v want 2 (from session override)", got["max_nudges"])
	}
}

// The supervision PUT and the supervision.json file face both reject unknown
// modules and an unbounded/unknown-variable nudge_append with 422, leaving the
// last valid policy untouched (FR-SEN12/FR-SEN16).
func TestAppSupervisionPolicyValidation(t *testing.T) {
	configDir := t.TempDir()
	_, rt, srv := startA3RuntimeFull(t, filepath.Join(t.TempDir(), "a3v.db"), helperArgv("resume=1"), nil, configDir)
	sid := createSession(t, srv)

	put := func(body map[string]any) map[string]any {
		return callJSON(t, authReq(t, "PUT", srv.URL+"/v1/sessions/"+sid+"/supervision", body), http.StatusUnprocessableEntity)
	}
	cases := []struct {
		name    string
		body    map[string]any
		pointer string
	}{
		{"unknown detector", map[string]any{"modules": map[string]any{"detectors": []any{"made_up"}}}, "/modules/detectors/0"},
		{"plugin classifier", map[string]any{"modules": map[string]any{"classifier": "acme.model"}}, "/modules/classifier"},
		{"approval decide", map[string]any{"modules": map[string]any{"actions": []any{"approval.decide"}}}, "/modules/actions/0"},
		{"unknown notifier", map[string]any{"modules": map[string]any{"notifiers": []any{"acme.ghost"}}}, "/modules/notifiers/0"},
		{"unknown variable", map[string]any{"nudge_append": "continue {{goal}}"}, "/nudge_append"},
		{"too long", map[string]any{"nudge_append": strings.Repeat("a", 2049)}, "/nudge_append"},
	}
	for _, tc := range cases {
		out := put(tc.body)
		if out["code"] != "validation_failed" {
			t.Fatalf("%s: code=%v body=%v", tc.name, out["code"], out)
		}
		fields := problemFields(out)
		if len(fields) != 1 || fields[0] != tc.pointer {
			t.Fatalf("%s: pointers=%v want [%s]", tc.name, fields, tc.pointer)
		}
	}
	// The rejected writes did not create a policy row.
	got := callJSON(t, authReq(t, "GET", srv.URL+"/v1/sessions/"+sid+"/supervision", nil), http.StatusOK)
	if got["enabled"] != false {
		t.Fatalf("rejected PUT created policy: %v", got)
	}

	valid := map[string]any{
		"enabled":      true,
		"nudge_append": "continue {{wait_reason}}",
		"modules": map[string]any{
			"detectors":  []any{"response_timeout", "response_duplicate"},
			"classifier": "builtin",
			"notifiers":  []any{"inbox", "callback", "email", "channel"},
			"actions":    []any{"nudge", "cancel", "escalate", "resolve"},
		},
	}
	ok := callJSON(t, authReq(t, "PUT", srv.URL+"/v1/sessions/"+sid+"/supervision", valid), http.StatusOK)
	if ok["nudge_append"] != "continue {{wait_reason}}" {
		t.Fatalf("valid PUT projection=%v", ok)
	}

	// The file face is pre-write validated: a bad policy is config_invalid/422
	// with a pointer under /files/supervision.json, and the stored policy is
	// unchanged.
	doc := `{"version":1,"sessions":{"` + sid + `":{"modules":{"detectors":["made_up"]}}}}`
	_, err := rt.ConfigApply(context.Background(), map[string][]byte{"supervision.json": []byte(doc)}, "merge", false)
	var pe *ports.Error
	if !errors.As(err, &pe) || pe.Code != "config_invalid" || pe.HTTPStatus != 422 {
		t.Fatalf("file apply err=%v want config_invalid/422", err)
	}
	wantPtr := "/files/supervision.json/sessions/" + sid + "/modules/detectors/0"
	if len(pe.Pointers) != 1 || pe.Pointers[0] != wantPtr {
		t.Fatalf("file apply pointers=%v want [%s]", pe.Pointers, wantPtr)
	}
	after := callJSON(t, authReq(t, "GET", srv.URL+"/v1/sessions/"+sid+"/supervision", nil), http.StatusOK)
	if after["nudge_append"] != "continue {{wait_reason}}" || after["enabled"] != true {
		t.Fatalf("failed file apply changed policy: %v", after)
	}

	// A defaults-only document has no session row to project, but ApplyConfig
	// must still fail closed instead of accepting the invalid module silently.
	badDefaults := `{"version":1,"defaults":{"modules":{"detectors":["made_up"]}},"sessions":{}}`
	if err := os.WriteFile(filepath.Join(configDir, "supervision.json"), []byte(badDefaults), 0o644); err != nil {
		t.Fatalf("write bad defaults: %v", err)
	}
	err = rt.ApplyConfig(context.Background())
	if err == nil || !strings.Contains(err.Error(), "supervision defaults") {
		t.Fatalf("defaults-only invalid module: err=%v want supervision defaults rejection", err)
	}
}

// mustReq builds an unauthenticated request (the A3-5 negative case).
func mustReq(t *testing.T, method, url string) *http.Request {
	t.Helper()
	req, err := http.NewRequest(method, url, nil)
	if err != nil {
		t.Fatalf("request: %v", err)
	}
	return req
}

// A3 "超时 deny": a pending approval past its deadline is denied by the
// runtime's expiry sweep without anyone calling Expire by hand. Regression for
// the gap where Expire was unit-tested but had no production caller.
func TestAppA3_ApprovalExpiryDriver(t *testing.T) {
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
	rt, err := app.NewRuntime(context.Background(), app.RuntimeConfig{
		DBPath:                 filepath.Join(t.TempDir(), "a3exp.db"),
		AgentKey:               "fake",
		AgentArgv:              helperArgv("resume=1"),
		ApprovalExpireInterval: 20 * time.Millisecond,
	})
	if err != nil {
		t.Fatalf("NewRuntime: %v", err)
	}
	access.AttachRuntime(rt)
	if _, err := access.Health.Check(context.Background()); err != nil {
		t.Fatalf("health check: %v", err)
	}
	srv := httptest.NewServer(access.Handler())
	t.Cleanup(func() {
		srv.Close()
		rt.Close()
		access.Close()
	})

	sid := createSession(t, srv)
	if _, err := rt.Approval.Request(context.Background(), ports.ApprovalRequest{
		SessionID: sid,
		Kind:      "permission",
		ExpiresAt: time.Now().UTC().Add(-time.Minute),
	}); err != nil {
		t.Fatalf("request approval: %v", err)
	}

	deadline := time.Now().Add(2 * time.Second)
	for {
		var status string
		err := rt.DB.QueryRowContext(context.Background(),
			`SELECT status FROM approval WHERE session_id = ?`, sid).Scan(&status)
		if err == nil && status == "expired" {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("approval not expired by sweep: status=%q err=%v", status, err)
		}
		time.Sleep(20 * time.Millisecond)
	}
}
