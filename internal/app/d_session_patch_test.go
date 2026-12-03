package app_test

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"testing"
	"time"

	"acpprod/internal/app"
	"acpprod/internal/ports"
	"acpprod/internal/supervisor"
)

// TestSessionPatchProjectionFields covers PATCH /v1/sessions/{id}: name,
// metadata and permission_policy are runtime-mutable, invalid policy values are
// rejected with a JSON pointer, and a rejected patch changes nothing.
func TestSessionPatchProjectionFields(t *testing.T) {
	_, rt, srv := startA3Runtime(t, filepath.Join(t.TempDir(), "patch.db"), helperArgv("resume=1"), nil)
	sid := createSession(t, srv)

	got := callJSON(t, authReq(t, "PATCH", srv.URL+"/v1/sessions/"+sid,
		map[string]any{
			"name":              "renamed",
			"metadata":          map[string]any{"team": "x"},
			"permission_policy": "approve-all",
		}), http.StatusOK)
	if got["name"] != "renamed" {
		t.Fatalf("name=%v want renamed", got["name"])
	}
	meta, _ := got["metadata"].(map[string]any)
	if meta["team"] != "x" {
		t.Fatalf("metadata=%v want team=x", got["metadata"])
	}
	if got["permission_policy"] != "approve-all" {
		t.Fatalf("permission_policy=%v want approve-all", got["permission_policy"])
	}
	// The runtime effect is the supervisor's in-memory record, not only the
	// projection: the next permission decision reads this field.
	rec, ok := rt.Core.Store().Get(sid)
	if !ok || rec.PermissionPolicy != "approve-all" {
		t.Fatalf("supervisor policy=%v ok=%v want approve-all", rec, ok)
	}
	var dbPolicy string
	if err := rt.DB.QueryRowContext(context.Background(),
		`SELECT permission_policy FROM agent_session WHERE id = ?`, sid).Scan(&dbPolicy); err != nil {
		t.Fatalf("read durable policy: %v", err)
	}
	if dbPolicy != "approve-all" {
		t.Fatalf("durable permission_policy=%q want approve-all", dbPolicy)
	}

	// An unknown enum value is a 422 pointing at the field, and the name in the
	// same body must not be applied (validation happens before any write).
	bad := callJSON(t, authReq(t, "PATCH", srv.URL+"/v1/sessions/"+sid,
		map[string]any{"name": "should-not-stick", "permission_policy": "deny-everything"}), http.StatusUnprocessableEntity)
	if bad["code"] != "validation_failed" {
		t.Fatalf("invalid policy code=%v want validation_failed", bad["code"])
	}
	if fields := problemFields(bad); len(fields) != 1 || fields[0] != "/permission_policy" {
		t.Fatalf("invalid policy pointers=%v want [/permission_policy]", fields)
	}
	after := callJSON(t, authReq(t, "GET", srv.URL+"/v1/sessions/"+sid, nil), http.StatusOK)
	if after["name"] != "renamed" || after["permission_policy"] != "approve-all" {
		t.Fatalf("rejected patch mutated session: %v", after)
	}

	callJSON(t, authReq(t, "PATCH", srv.URL+"/v1/sessions/sess_missing",
		map[string]any{"name": "x"}), http.StatusNotFound)
}

// TestSessionPatchPermissionPolicyChangesDecision proves the runtime policy
// update reaches a real permission decision: the same interactive read request
// is allowed under approve-reads, then denied after PATCH deny-all.
func TestSessionPatchPermissionPolicyChangesDecision(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	_, rt, srv := startRuntimeOpts(t, filepath.Join(t.TempDir(), "patch-perm.db"),
		helperArgv("resume=1", "perm=read", "perm2=read"),
		supervisor.Options{Interactive: func(string) bool { return true }})

	created := callJSON(t, authReq(t, "POST", srv.URL+"/v1/sessions", map[string]any{
		"agent": "fake", "permission_policy": "approve-reads",
	}), http.StatusCreated)
	sid, _ := created["session_id"].(string)
	if sid == "" {
		t.Fatalf("no session_id in %v", created)
	}

	callJSON(t, authReq(t, "POST", srv.URL+"/v1/sessions/"+sid+"/turns",
		map[string]any{"text": "read one"}), http.StatusAccepted)
	awaitIdle(t, ctx, rt, sid)
	if verdicts := awaitApprovalVerdicts(t, ctx, rt, sid, 1); verdicts[0] != "allow" {
		t.Fatalf("turn 1 verdict=%q want allow", verdicts[0])
	}

	patched := callJSON(t, authReq(t, "PATCH", srv.URL+"/v1/sessions/"+sid,
		map[string]any{"permission_policy": "deny-all"}), http.StatusOK)
	if patched["permission_policy"] != "deny-all" {
		t.Fatalf("patched policy=%v want deny-all", patched["permission_policy"])
	}

	callJSON(t, authReq(t, "POST", srv.URL+"/v1/sessions/"+sid+"/turns",
		map[string]any{"text": "read two"}), http.StatusAccepted)
	awaitIdle(t, ctx, rt, sid)
	verdicts := awaitApprovalVerdicts(t, ctx, rt, sid, 2)
	if len(verdicts) < 2 || verdicts[1] != "deny" {
		t.Fatalf("verdicts=%v want [allow deny]", verdicts)
	}
}

// TestSessionPatchSupervisionTogglesEvaluatorPolicy drives the evaluator, not
// just the projection: disabling supervision suppresses a park escalation and
// enabling it again makes Sentinel act. Non-enabled policy knobs must survive
// the partial PATCH.
func TestSessionPatchSupervisionTogglesEvaluatorPolicy(t *testing.T) {
	ctx := context.Background()
	_, rt, srv := startA3Runtime(t, filepath.Join(t.TempDir(), "patch-sup.db"), helperArgv("resume=1"), nil)
	sid := createSession(t, srv)
	putPolicy(t, srv, sid, map[string]any{
		"enabled":                  true,
		"classify_after_seconds":   0,
		"max_nudges":               3,
		"escalate_on_hard_blocker": true,
		"classifier_enabled":       false,
	})

	got := callJSON(t, authReq(t, "PATCH", srv.URL+"/v1/sessions/"+sid,
		map[string]any{"supervision": map[string]any{"enabled": false}}), http.StatusOK)
	if got["supervision_enabled"] != false {
		t.Fatalf("supervision_enabled=%v want false", got["supervision_enabled"])
	}
	pol := callJSON(t, authReq(t, "GET", srv.URL+"/v1/sessions/"+sid+"/supervision", nil), http.StatusOK)
	if pol["enabled"] != false {
		t.Fatalf("policy enabled=%v want false", pol["enabled"])
	}
	if jsonInt(t, pol["classify_after_seconds"]) != 0 || jsonInt(t, pol["max_nudges"]) != 3 {
		t.Fatalf("policy knobs not preserved: %v", pol)
	}
	if pol["classifier_enabled"] != false {
		t.Fatalf("classifier_enabled=%v want false", pol["classifier_enabled"])
	}
	if rec, ok := rt.Core.Store().Get(sid); !ok || rec.SupervisionEnabled {
		t.Fatalf("supervisor supervision flag=%v ok=%v want false", rec, ok)
	}
	if flag := supervisionColumn(t, rt, sid); flag != 0 {
		t.Fatalf("durable supervision_enabled=%d want 0", flag)
	}

	// Disabled policy: the parked session is not a Sentinel candidate.
	park(t, rt, sid, "ask_user")
	if _, err := rt.Sentinel.Tick(ctx, time.Now().UTC()); err != nil {
		t.Fatalf("tick disabled: %v", err)
	}
	if got := listEscalations(t, srv); len(got) != 0 {
		t.Fatalf("disabled supervision escalated: %v", got)
	}

	// The create-body alias is accepted too; enabling makes the same park
	// escalate on the next tick.
	got = callJSON(t, authReq(t, "PATCH", srv.URL+"/v1/sessions/"+sid,
		map[string]any{"supervision_enabled": true}), http.StatusOK)
	if got["supervision_enabled"] != true {
		t.Fatalf("supervision_enabled=%v want true", got["supervision_enabled"])
	}
	pol = callJSON(t, authReq(t, "GET", srv.URL+"/v1/sessions/"+sid+"/supervision", nil), http.StatusOK)
	if pol["enabled"] != true || jsonInt(t, pol["max_nudges"]) != 3 || jsonInt(t, pol["classify_after_seconds"]) != 0 {
		t.Fatalf("enabled policy lost knobs: %v", pol)
	}
	if rec, ok := rt.Core.Store().Get(sid); !ok || !rec.SupervisionEnabled {
		t.Fatalf("supervisor supervision flag=%v ok=%v want true", rec, ok)
	}
	if flag := supervisionColumn(t, rt, sid); flag != 1 {
		t.Fatalf("durable supervision_enabled=%d want 1", flag)
	}
	if _, err := rt.Sentinel.Tick(ctx, time.Now().UTC()); err != nil {
		t.Fatalf("tick enabled: %v", err)
	}
	if got := listEscalations(t, srv); len(got) != 1 {
		t.Fatalf("enabled supervision produced %d escalations, want 1: %v", len(got), got)
	}
}

// TestSessionPatchValidation rejects unknown fields, wrong types and an empty
// update with 422 pointers, leaving the session untouched.
func TestSessionPatchValidation(t *testing.T) {
	_, _, srv := startA3Runtime(t, filepath.Join(t.TempDir(), "patch-invalid.db"), helperArgv("resume=1"), nil)
	created := callJSON(t, authReq(t, "POST", srv.URL+"/v1/sessions", map[string]any{
		"agent": "fake", "permission_policy": "approve-reads",
	}), http.StatusCreated)
	sid, _ := created["session_id"].(string)
	if sid == "" {
		t.Fatalf("no session_id in %v", created)
	}

	cases := []struct {
		name    string
		body    map[string]any
		pointer string
	}{
		{"permission policy type", map[string]any{"permission_policy": 7}, "/permission_policy"},
		{"supervision type", map[string]any{"supervision": true}, "/supervision"},
		{"supervision missing enabled", map[string]any{"supervision": map[string]any{}}, "/supervision/enabled"},
		{"supervision enabled type", map[string]any{"supervision": map[string]any{"enabled": "yes"}}, "/supervision/enabled"},
		{"supervision unknown field", map[string]any{"supervision": map[string]any{"enabled": true, "classify_after_seconds": 1}}, "/supervision/classify_after_seconds"},
		{"supervision_enabled type", map[string]any{"supervision_enabled": "yes"}, "/supervision_enabled"},
		{"supervision forms conflict", map[string]any{"supervision": map[string]any{"enabled": true}, "supervision_enabled": true}, "/supervision"},
		{"unknown field", map[string]any{"bogus": 1}, "/bogus"},
		{"empty update", map[string]any{}, ""},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			bad := callJSON(t, authReq(t, "PATCH", srv.URL+"/v1/sessions/"+sid, tc.body), http.StatusUnprocessableEntity)
			if bad["code"] != "validation_failed" {
				t.Fatalf("code=%v want validation_failed", bad["code"])
			}
			if tc.pointer != "" {
				if fields := problemFields(bad); len(fields) != 1 || fields[0] != tc.pointer {
					t.Fatalf("pointers=%v want [%s]", fields, tc.pointer)
				}
			}
			after := callJSON(t, authReq(t, "GET", srv.URL+"/v1/sessions/"+sid, nil), http.StatusOK)
			if after["permission_policy"] != "approve-reads" || after["supervision_enabled"] != false {
				t.Fatalf("rejected patch mutated session: %v", after)
			}
		})
	}
}

// TestSessionPatchRollsBackOnStorageFailure makes the final durable write fail
// after the evaluator and supervisor were updated, proving the compensating
// rollback leaves the prior policy in place. The second half covers a session
// with no prior policy row: rollback must delete the newly created row.
func TestSessionPatchRollsBackOnStorageFailure(t *testing.T) {
	ctx := context.Background()
	_, rt, srv := startA3Runtime(t, filepath.Join(t.TempDir(), "patch-rollback.db"), helperArgv("resume=1"), nil)

	// Session with an existing policy: rollback restores it.
	created := callJSON(t, authReq(t, "POST", srv.URL+"/v1/sessions", map[string]any{
		"agent": "fake", "permission_policy": "approve-reads", "supervision_enabled": true,
	}), http.StatusCreated)
	sid, _ := created["session_id"].(string)
	if sid == "" {
		t.Fatalf("no session_id in %v", created)
	}
	baseline := callJSON(t, authReq(t, "GET", srv.URL+"/v1/sessions/"+sid, nil), http.StatusOK)
	putPolicy(t, srv, sid, map[string]any{
		"enabled": true, "classify_after_seconds": 0, "max_nudges": 4,
	})
	blockSessionUpdates(t, rt, sid)

	resp := callJSON(t, authReq(t, "PATCH", srv.URL+"/v1/sessions/"+sid, map[string]any{
		"name":              "blocked",
		"permission_policy": "deny-all",
		"supervision":       map[string]any{"enabled": false},
	}), http.StatusInternalServerError)
	if resp["code"] != "internal_error" {
		t.Fatalf("blocked patch code=%v want internal_error", resp["code"])
	}
	after := callJSON(t, authReq(t, "GET", srv.URL+"/v1/sessions/"+sid, nil), http.StatusOK)
	if after["name"] != baseline["name"] || after["permission_policy"] != "approve-reads" || after["supervision_enabled"] != true {
		t.Fatalf("rolled-back session=%v baseline=%v", after, baseline)
	}
	pol := callJSON(t, authReq(t, "GET", srv.URL+"/v1/sessions/"+sid+"/supervision", nil), http.StatusOK)
	if pol["enabled"] != true || jsonInt(t, pol["max_nudges"]) != 4 || jsonInt(t, pol["classify_after_seconds"]) != 0 {
		t.Fatalf("rolled-back policy=%v", pol)
	}
	if rec, ok := rt.Core.Store().Get(sid); !ok || rec.PermissionPolicy != "approve-reads" || !rec.SupervisionEnabled {
		t.Fatalf("rolled-back supervisor record=%v ok=%v", rec, ok)
	}

	// Session with no policy row: rollback deletes the row the patch created.
	createdNoPolicy := callJSON(t, authReq(t, "POST", srv.URL+"/v1/sessions", map[string]any{
		"agent": "fake", "permission_policy": "approve-reads",
	}), http.StatusCreated)
	sidNoPolicy, _ := createdNoPolicy["session_id"].(string)
	if sidNoPolicy == "" {
		t.Fatalf("no session_id in %v", createdNoPolicy)
	}
	blockSessionUpdates(t, rt, sidNoPolicy)
	callJSON(t, authReq(t, "PATCH", srv.URL+"/v1/sessions/"+sidNoPolicy,
		map[string]any{"supervision": map[string]any{"enabled": true}}), http.StatusInternalServerError)
	var rows int
	if err := rt.DB.QueryRowContext(ctx,
		`SELECT COUNT(*) FROM supervision_policy WHERE session_id = ?`, sidNoPolicy).Scan(&rows); err != nil {
		t.Fatalf("count policy rows: %v", err)
	}
	if rows != 0 {
		t.Fatalf("rollback left %d supervision_policy rows, want 0", rows)
	}
	pol = callJSON(t, authReq(t, "GET", srv.URL+"/v1/sessions/"+sidNoPolicy+"/supervision", nil), http.StatusOK)
	if pol["enabled"] != false {
		t.Fatalf("default supervision view=%v want enabled=false", pol)
	}
	if rec, ok := rt.Core.Store().Get(sidNoPolicy); !ok || rec.SupervisionEnabled {
		t.Fatalf("rolled-back supervisor record=%v ok=%v want supervision=false", rec, ok)
	}
}

// TestSessionPatchSupervisionRequiresSupervisionWrite proves a token that can
// write sessions (and therefore permission_policy) cannot change supervision
// without supervision:write.
func TestSessionPatchSupervisionRequiresSupervisionWrite(t *testing.T) {
	const scopedToken = "session-writer-only"
	access, err := app.NewAccess(app.AccessConfig{
		ObjectRoot:    t.TempDir(),
		APIBaseURL:    "http://127.0.0.1",
		Token:         apiToken,
		WorkspaceID:   "default",
		EnvironmentID: "dev",
		Scopes:        []string{"admin:*"},
		Keys: []app.AccessKey{{
			Token: scopedToken, WorkspaceID: "default", EnvironmentID: "dev",
			Scopes: []string{"sessions:read", "sessions:write"},
		}},
		LogWriter: io.Discard,
	})
	if err != nil {
		t.Fatalf("NewAccess: %v", err)
	}
	rt, err := app.NewRuntime(context.Background(), app.RuntimeConfig{
		DBPath:    filepath.Join(t.TempDir(), "patch-scope.db"),
		AgentKey:  "fake",
		AgentArgv: helperArgv("resume=1"),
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

	created := callJSON(t, authReqAs(t, "POST", srv.URL+"/v1/sessions",
		map[string]any{"agent": "fake"}, scopedToken), http.StatusCreated)
	sid, _ := created["session_id"].(string)
	if sid == "" {
		t.Fatalf("no session_id in %v", created)
	}

	// sessions:write is sufficient for the permission policy.
	callJSON(t, authReqAs(t, "PATCH", srv.URL+"/v1/sessions/"+sid,
		map[string]any{"permission_policy": "deny-all"}, scopedToken), http.StatusOK)

	bad := callJSON(t, authReqAs(t, "PATCH", srv.URL+"/v1/sessions/"+sid,
		map[string]any{"supervision": map[string]any{"enabled": true}}, scopedToken), http.StatusForbidden)
	if bad["code"] != "insufficient_scope" {
		t.Fatalf("supervision patch code=%v want insufficient_scope", bad["code"])
	}
	pol := callJSON(t, authReq(t, "GET", srv.URL+"/v1/sessions/"+sid+"/supervision", nil), http.StatusOK)
	if pol["enabled"] != false {
		t.Fatalf("denied supervision patch changed policy: %v", pol)
	}
}

func jsonInt(t *testing.T, v any) int {
	t.Helper()
	f, ok := v.(float64)
	if !ok {
		t.Fatalf("value %v (%T) is not a JSON number", v, v)
	}
	return int(f)
}

func supervisionColumn(t *testing.T, rt *app.Runtime, sid string) int {
	t.Helper()
	var flag int
	if err := rt.DB.QueryRowContext(context.Background(),
		`SELECT supervision_enabled FROM agent_session WHERE id = ?`, sid).Scan(&flag); err != nil {
		t.Fatalf("read supervision_enabled: %v", err)
	}
	return flag
}

// awaitApprovalVerdicts polls the event log until at least want
// approval.resolved events exist and returns their verdicts in order.
func awaitApprovalVerdicts(t *testing.T, ctx context.Context, rt *app.Runtime, sid string, want int) []string {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for {
		events, _, err := rt.EventLog.Read(ctx, 0, 1000, ports.Filter{SessionID: sid})
		if err != nil {
			t.Fatalf("read event log: %v", err)
		}
		verdicts := make([]string, 0, want)
		for _, ev := range events {
			if ev.Type != "approval.resolved" {
				continue
			}
			verdict, _ := ev.Data["verdict"].(string)
			verdicts = append(verdicts, verdict)
		}
		if len(verdicts) >= want {
			return verdicts
		}
		if time.Now().After(deadline) {
			t.Fatalf("got %d approval.resolved events, want %d", len(verdicts), want)
		}
		time.Sleep(10 * time.Millisecond)
	}
}

// blockSessionUpdates installs a SQLite trigger that aborts every UPDATE of one
// agent_session row, so the durable write in a cross-store patch fails after
// the evaluator and supervisor writes have succeeded.
func blockSessionUpdates(t *testing.T, rt *app.Runtime, sid string) {
	t.Helper()
	stmt := fmt.Sprintf(`CREATE TRIGGER block_patch_%s BEFORE UPDATE ON agent_session
		WHEN NEW.id = '%s' BEGIN SELECT RAISE(ABORT, 'blocked by test'); END;`, sid, sid)
	if _, err := rt.DB.ExecContext(context.Background(), stmt); err != nil {
		t.Fatalf("create blocking trigger: %v", err)
	}
}
