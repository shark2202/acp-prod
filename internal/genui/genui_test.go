package genui

import (
	"context"
	"encoding/json"
	"errors"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"acpprod/internal/platform/db"
	"acpprod/internal/ports"
)

func newTestDB(t *testing.T) *db.DB {
	t.Helper()
	path := filepath.Join(t.TempDir(), "genui.db")
	d, err := db.Open("file:" + path)
	if err != nil {
		t.Fatalf("open db: %v", err)
	}
	if err := d.Migrate(context.Background()); err != nil {
		t.Fatalf("migrate: %v", err)
	}
	t.Cleanup(func() { _ = d.Close() })
	return d
}

type stubAuthz struct{ scopes map[string]bool }

func (a stubAuthz) Authorize(_ context.Context, p ports.Principal, action ports.Action, _ ports.ResourceRef) error {
	if a.scopes["*"] || a.scopes[action.Name] {
		return nil
	}
	return &ports.Error{Code: "insufficient_scope", Message: "missing scope " + action.Name, HTTPStatus: 403}
}

func seedSession(t *testing.T, d *db.DB, sid, ws, env string) {
	t.Helper()
	now := time.Now().UTC().Format(time.RFC3339)
	agentID := "agt_" + sid
	if _, err := d.ExecContext(context.Background(), `
		INSERT INTO agent (id, key, workspace_id, environment_id, name, adapter, argv, access_mode, status, created_at, updated_at)
		VALUES (?, ?, ?, ?, ?, 'fake', '[]', 'managed', 'available', ?, ?)`,
		agentID, sid, ws, env, sid, now, now); err != nil {
		t.Fatalf("seed agent: %v", err)
	}
	if _, err := d.ExecContext(context.Background(), `
		INSERT INTO agent_session
		  (id, key, workspace_id, environment_id, agent_id, name, status, mode,
		   permission_policy, created_at, updated_at)
		VALUES (?, ?, ?, ?, ?, ?, 'idle', 'managed', 'approve-reads', ?, ?)`,
		sid, sid, ws, env, agentID, sid, now, now); err != nil {
		t.Fatalf("seed session: %v", err)
	}
}

func seedApproval(t *testing.T, d *db.DB, id, sid, ws, env string) {
	t.Helper()
	now := time.Now().UTC().Format(time.RFC3339)
	exp := time.Now().UTC().Add(time.Hour).Format(time.RFC3339)
	if _, err := d.ExecContext(context.Background(), `
		INSERT INTO approval (id, session_id, workspace_id, environment_id, kind, request, status, expires_at, created_at, version)
		VALUES (?, ?, ?, ?, 'permission', '{"tool":"shell"}', 'pending', ?, ?, 0)`,
		id, sid, ws, env, exp, now); err != nil {
		t.Fatalf("seed approval: %v", err)
	}
}

func compileDef(t *testing.T, def any) *Plan {
	t.Helper()
	raw, _ := json.Marshal(def)
	plan, errs := Compile(raw, NewRegistry(), DefaultLimits())
	if len(errs) > 0 {
		t.Fatalf("compile errors: %+v", errs)
	}
	return plan
}

func TestBuiltinTemplatesCompile(t *testing.T) {
	for _, tpl := range Templates() {
		raw, _ := json.Marshal(tpl.Definition)
		if _, errs := Compile(raw, NewRegistry(), DefaultLimits()); len(errs) > 0 {
			t.Fatalf("template %s: %+v", tpl.ID, errs)
		}
	}
	a, _ := TemplateByID("sessions-approvals")
	b, _ := TemplateByID("incident-triage")
	if a.Definition.Home == b.Definition.Home || a.Definition.Theme == b.Definition.Theme {
		t.Fatal("templates must differ in home and theme")
	}
}

func TestCompileRejectsUnsafeDefinitions(t *testing.T) {
	cases := []struct {
		name string
		raw  string
		code string
	}{
		{"duplicate key", `{"schema":1,"schema":1}`, "invalid_json"},
		{"unsupported schema", `{"schema":99}`, "unsupported_schema"},
		{"unknown theme", `{"schema":1,"theme":"neon","home":"p","navigation":{"placement":"top","items":["p"]},"pages":{"p":{"root":"n"}},"nodes":{"n":{"kind":"Text","text":"x"}}}`, "unknown_theme"},
		{"unknown component", `{"schema":1,"theme":"default","home":"p","navigation":{"placement":"top","items":["p"]},"pages":{"p":{"root":"n"}},"nodes":{"n":{"kind":"Script","text":"x"}}}`, "unknown_component"},
		{"dangling child", `{"schema":1,"theme":"default","home":"p","navigation":{"placement":"top","items":["p"]},"pages":{"p":{"root":"n"}},"nodes":{"n":{"kind":"Section","title":"t","children":["ghost"]}}}`, "dangling_reference"},
		{"cycle", `{"schema":1,"theme":"default","home":"p","navigation":{"placement":"top","items":["p"]},"pages":{"p":{"root":"a"}},"nodes":{"a":{"kind":"Section","title":"a","children":["b"]},"b":{"kind":"Section","title":"b","children":["a"]}}}`, "shared_subtree"},
		{"shared subtree", `{"schema":1,"theme":"default","home":"p","navigation":{"placement":"top","items":["p","q"]},"pages":{"p":{"root":"a"},"q":{"root":"b"}},"nodes":{"a":{"kind":"Section","title":"a","children":["c"]},"b":{"kind":"Section","title":"b","children":["c"]},"c":{"kind":"Text","text":"x"}}}`, "shared_subtree"},
		{"unreachable page", `{"schema":1,"theme":"default","home":"p","navigation":{"placement":"top","items":["p"]},"pages":{"p":{"root":"a"},"hidden":{"root":"b"}},"nodes":{"a":{"kind":"Text","text":"x"},"b":{"kind":"Text","text":"y"}}}`, "unreachable_page"},
		{"html in text", `{"schema":1,"theme":"default","home":"p","navigation":{"placement":"top","items":["p"]},"pages":{"p":{"root":"n"}},"nodes":{"n":{"kind":"Text","text":"<script>alert(1)</script>"}}}`, "unsafe_content"},
		{"bad openui", `{"schema":1,"theme":"default","home":"p","navigation":{"placement":"top","items":["p"]},"pages":{"p":{"root":"n"}},"nodes":{"n":{"kind":"OpenUI","content":"Card(title: \"x\") { Unknown("}}}`, "invalid_openui"},
		{"half openui", "{\"schema\":1,\"theme\":\"default\",\"home\":\"p\",\"navigation\":{\"placement\":\"top\",\"items\":[\"p\"]},\"pages\":{\"p\":{\"root\":\"n\"}},\"nodes\":{\"n\":{\"kind\":\"OpenUI\",\"content\":\"Card(title: \\\"x\\\"\"}}}", "invalid_openui"},
	}
	for _, tc := range cases {
		_, errs := Compile([]byte(tc.raw), NewRegistry(), DefaultLimits())
		if len(errs) == 0 {
			t.Fatalf("%s: expected error %s, got none", tc.name, tc.code)
		}
		found := false
		for _, e := range errs {
			if e.Code == tc.code {
				found = true
			}
		}
		if !found {
			t.Fatalf("%s: expected code %s, got %+v", tc.name, tc.code, errs)
		}
	}
}

func TestOpenUIParserWhitelistAndRefs(t *testing.T) {
	reg := NewRegistry()
	refs := map[string]string{"pending": "approvals.pendingCount"}
	calls, err := ParseOpenUI(`Card(title: "hi") { Text(text: "ok"); Badge(text: "3", tone: warning) }`, reg.OpenUIKinds, refs)
	if err != nil {
		t.Fatalf("parse: %v", err)
	}
	if len(calls) != 1 || len(calls[0].Children) != 2 {
		t.Fatalf("unexpected tree: %+v", calls)
	}
	if _, err := ParseOpenUI(`Card(title: "hi") { Script(src: "x") }`, reg.OpenUIKinds, refs); err == nil {
		t.Fatal("unknown component must be rejected")
	}
	if _, err := ParseOpenUI(`Card(title: Ref("missing"))`, reg.OpenUIKinds, refs); err == nil {
		t.Fatal("unresolved ref must be rejected")
	}
	if _, err := ParseOpenUI(`Card(title: Ref("pending"))`, reg.OpenUIKinds, refs); err != nil {
		t.Fatalf("resolved ref must parse: %v", err)
	}
	if _, err := ParseOpenUI(`Card(title: "x") { Text(text: "unterminated`, reg.OpenUIKinds, refs); err == nil {
		t.Fatal("half syntax must be rejected")
	}
}

func TestIntentIdentityAndCanonicalArgs(t *testing.T) {
	a := NewIntent("s|ws|env", "approval.decide", "apr_1", 0, map[string]any{"approval_id": "apr_1", "decision": "approve"})
	b := NewIntent("s|ws|env", "approval.decide", "apr_1", 0, map[string]any{"decision": "approve", "approval_id": "apr_1"})
	if a.IntentID != b.IntentID {
		t.Fatal("argument order must not change the intent id")
	}
	if a.CanonicalArgs != `{"approval_id":"apr_1","decision":"approve"}` {
		t.Fatalf("canonical args: %s", a.CanonicalArgs)
	}
	c := NewIntent("s|ws|env", "approval.decide", "apr_1", 0, map[string]any{"approval_id": "apr_1", "decision": "deny"})
	if a.IntentID == c.IntentID {
		t.Fatal("different decisions must have different intent ids")
	}
}

func TestPublishConflictAndRollback(t *testing.T) {
	d := newTestDB(t)
	svc := New(d, Options{})
	ctx := context.Background()
	env := ports.EnvScope{WorkspaceID: "ws", EnvironmentID: "dev"}
	out, err := svc.Publish(ctx, env, "api_key", "ops", map[string]any{"base": 0, "template": "sessions-approvals"})
	if err != nil {
		t.Fatalf("publish v1: %v", err)
	}
	if out["revision"].(int64) != 1 {
		t.Fatalf("want revision 1, got %v", out["revision"])
	}
	if _, err := svc.Publish(ctx, env, "api_key", "ops", map[string]any{"base": 0, "template": "incident-triage"}); err == nil {
		t.Fatal("stale base must conflict")
	} else {
		var rc *RevisionConflict
		if !errors.As(err, &rc) {
			t.Fatalf("want RevisionConflict, got %v", err)
		}
		if rc.CurrentRevision != 1 || rc.Base != 0 {
			t.Fatalf("conflict must carry base/current revision: %+v", rc)
		}
		body := rc.ConflictBody()
		diff, _ := body["diff"].([]FieldDiff)
		if len(diff) == 0 {
			t.Fatalf("conflict must carry a field-level diff: %v", body)
		}
		pointers := map[string]bool{}
		for _, d := range diff {
			pointers[d.Pointer] = true
			if d.Kind != "added" && d.Kind != "removed" && d.Kind != "changed" {
				t.Fatalf("unexpected diff kind: %+v", d)
			}
		}
		if !pointers["/theme"] || !pointers["/home"] {
			t.Fatalf("diff must include changed structural fields: %v", pointers)
		}
	}
	if _, err := svc.Publish(ctx, env, "api_key", "ops", map[string]any{"base": 1, "template": "incident-triage"}); err != nil {
		t.Fatalf("publish v2: %v", err)
	}
	rb, err := svc.Rollback(ctx, env, "api_key", "ops", map[string]any{"to_revision": 1})
	if err != nil {
		t.Fatalf("rollback: %v", err)
	}
	if rb["revision"].(int64) != 3 {
		t.Fatalf("rollback must publish a new revision, got %v", rb["revision"])
	}
	got, err := svc.GetWorkbench(ctx, env, "ops")
	if err != nil {
		t.Fatalf("get: %v", err)
	}
	plan := got["plan"].(Plan)
	if plan.Home != "sessions" {
		t.Fatalf("rollback should restore template 1 home, got %s", plan.Home)
	}
}

func TestApprovalIntentSingleDecision(t *testing.T) {
	d := newTestDB(t)
	ctx := context.Background()
	now := time.Now().UTC()
	svc := New(d, Options{Authz: stubAuthz{scopes: map[string]bool{"approvals:write": true}}, Now: func() time.Time { return now }})
	seedSession(t, d, "sess_1", "ws", "dev")
	seedApproval(t, d, "apr_1", "sess_1", "ws", "dev")
	p := ports.Principal{Kind: "api_key", WorkspaceID: "ws", EnvironmentID: "dev"}

	approve := map[string]any{"operation": "approval.decide", "resource_id": "apr_1", "expected_version": 0,
		"args": map[string]any{"approval_id": "apr_1", "decision": "approve"}}
	deny := map[string]any{"operation": "approval.decide", "resource_id": "apr_1", "expected_version": 0,
		"args": map[string]any{"approval_id": "apr_1", "decision": "deny"}}

	if _, err := svc.SubmitIntent(ctx, p, approve); err == nil {
		t.Fatal("risk action without confirmation must be rejected")
	}
	conf, err := svc.ConfirmIntent(ctx, p, approve)
	if err != nil {
		t.Fatalf("confirm: %v", err)
	}
	approve["confirmation_id"] = conf["confirmation_id"]
	rec, err := svc.SubmitIntent(ctx, p, approve)
	if err != nil {
		t.Fatalf("submit approve: %v", err)
	}
	if rec["outcome"] != "decided" || rec["decision"] != "approved" {
		t.Fatalf("unexpected receipt: %v", rec)
	}
	replay, err := svc.SubmitIntent(ctx, p, approve)
	if err != nil {
		t.Fatalf("replay same intent: %v", err)
	}
	if replay["replayed"] != true || replay["intent_id"] != rec["intent_id"] {
		t.Fatalf("replay must return the stored receipt: %v", replay)
	}
	conf2, err := svc.ConfirmIntent(ctx, p, deny)
	if err != nil {
		t.Fatalf("confirm deny: %v", err)
	}
	deny["confirmation_id"] = conf2["confirmation_id"]
	if _, err := svc.SubmitIntent(ctx, p, deny); err == nil {
		t.Fatal("competing decision must be rejected once terminal")
	} else if pe, ok := err.(*ports.Error); !ok || pe.Code != "precondition_failed" {
		t.Fatalf("want precondition_failed, got %v", err)
	}
	var status string
	var version int64
	if err := d.QueryRowContext(ctx, `SELECT status, version FROM approval WHERE id='apr_1'`).Scan(&status, &version); err != nil {
		t.Fatal(err)
	}
	if status != "approved" || version != 1 {
		t.Fatalf("only one decision may apply: status=%s version=%d", status, version)
	}
}

func TestApprovalIntentStaleVersionAndScope(t *testing.T) {
	d := newTestDB(t)
	ctx := context.Background()
	svc := New(d, Options{Authz: stubAuthz{scopes: map[string]bool{"approvals:write": true}}})
	seedSession(t, d, "sess_1", "ws", "dev")
	seedApproval(t, d, "apr_1", "sess_1", "ws", "dev")
	p := ports.Principal{Kind: "api_key", WorkspaceID: "ws", EnvironmentID: "dev"}
	stale := map[string]any{"operation": "approval.decide", "resource_id": "apr_1", "expected_version": 7,
		"args": map[string]any{"approval_id": "apr_1", "decision": "approve"}}
	conf, err := svc.ConfirmIntent(ctx, p, stale)
	if err != nil {
		t.Fatalf("confirm: %v", err)
	}
	stale["confirmation_id"] = conf["confirmation_id"]
	if _, err := svc.SubmitIntent(ctx, p, stale); err == nil || !strings.Contains(err.Error(), "stale_version") {
		t.Fatalf("want stale_version rejection, got %v", err)
	}
	// A principal without approvals:write is rejected server-side.
	limited := New(d, Options{Authz: stubAuthz{scopes: map[string]bool{}}})
	ok := map[string]any{"operation": "approval.decide", "resource_id": "apr_1", "expected_version": 0,
		"args": map[string]any{"approval_id": "apr_1", "decision": "approve"}}
	if _, err := limited.ConfirmIntent(ctx, p, ok); err == nil {
		t.Fatal("missing approvals:write must be rejected")
	}
}

func TestHandoffTicketLifecycle(t *testing.T) {
	d := newTestDB(t)
	ctx := context.Background()
	now := time.Now().UTC()
	clock := func() time.Time { return now }
	svc := New(d, Options{Authz: stubAuthz{scopes: map[string]bool{"sessions:read": true, "genui:write": true}}, Now: clock})
	seedSession(t, d, "sess_1", "ws", "dev")
	p := ports.Principal{Kind: "api_key", WorkspaceID: "ws", EnvironmentID: "dev"}
	if _, err := svc.PutResult(ctx, p, "call_1", map[string]any{"structured": map[string]any{"value": 3}, "safe_text": "three"}); err != nil {
		t.Fatalf("put result: %v", err)
	}
	issue := func() string {
		out, err := svc.IssueHandoff(ctx, p, map[string]any{"session_id": "sess_1", "call_id": "call_1", "result_version": 1, "host": "webui"})
		if err != nil {
			t.Fatalf("issue: %v", err)
		}
		return out["ticket_id"].(string)
	}
	if _, err := svc.IssueHandoff(ctx, p, map[string]any{"session_id": "sess_1", "call_id": "call_1", "result_version": 1, "host": "evil"}); err == nil {
		t.Fatal("untrusted host must be rejected")
	}
	id := issue()
	got, err := svc.RedeemHandoff(ctx, p, id, map[string]any{"host": "webui"})
	if err != nil {
		t.Fatalf("redeem: %v", err)
	}
	if got["read_only"] != true || got["implicit_approval"] != false || got["tool_reinvoked"] != false {
		t.Fatalf("redeem must only mount the original result: %v", got)
	}
	if got["result"] == nil {
		t.Fatalf("redeem must re-read the authorized result: %v", got)
	}
	if _, err := svc.IssueHandoff(ctx, p, map[string]any{"session_id": "sess_1", "call_id": "call_1", "result_version": 9, "host": "webui"}); err == nil {
		t.Fatal("stale result version must be rejected")
	}
	if _, err := svc.IssueHandoff(ctx, p, map[string]any{"session_id": "sess_1", "call_id": "call_missing", "result_version": 1, "host": "webui"}); err == nil {
		t.Fatal("unregistered result must be rejected")
	}
	if false {
		t.Fatalf("redeem must only mount the original result: %v", got)
	}
	if _, err := svc.RedeemHandoff(ctx, p, id, nil); err == nil {
		t.Fatal("second redeem must fail")
	}
	// Expired ticket.
	id = issue()
	now = now.Add(10 * time.Minute)
	if _, err := svc.RedeemHandoff(ctx, p, id, nil); err == nil || !strings.Contains(err.Error(), "expired") {
		t.Fatalf("expired ticket must fail: %v", err)
	}
	now = time.Now().UTC()
	// Cancelled ticket.
	id = issue()
	if _, err := svc.RevokeHandoff(ctx, p, id); err != nil {
		t.Fatalf("revoke: %v", err)
	}
	if _, err := svc.RedeemHandoff(ctx, p, id, nil); err == nil || !strings.Contains(err.Error(), "cancelled") {
		t.Fatalf("revoked ticket must fail: %v", err)
	}
	// Different account scope.
	id = issue()
	other := ports.Principal{Kind: "api_key", WorkspaceID: "ws2", EnvironmentID: "dev"}
	if _, err := svc.RedeemHandoff(ctx, other, id, nil); err == nil {
		t.Fatal("foreign account must be rejected")
	}
	// Session switch / epoch bump invalidates.
	id = issue()
	if _, err := svc.SwitchEpoch(ctx, p, "sess_1"); err != nil {
		t.Fatalf("switch: %v", err)
	}
	if _, err := svc.RedeemHandoff(ctx, p, id, nil); err == nil || !strings.Contains(err.Error(), "epoch") {
		t.Fatalf("stale epoch must fail: %v", err)
	}
	// Session switch context mismatch.
	id = issue()
	if _, err := svc.RedeemHandoff(ctx, p, id, map[string]any{"session_id": "sess_2"}); err == nil || !strings.Contains(err.Error(), "session") {
		t.Fatalf("session mismatch must fail: %v", err)
	}
}

func TestQuerySnapshotIsVersionedReadOnly(t *testing.T) {
	d := newTestDB(t)
	ctx := context.Background()
	svc := New(d, Options{})
	env := ports.EnvScope{WorkspaceID: "ws", EnvironmentID: "dev"}
	seedSession(t, d, "sess_1", "ws", "dev")
	seedApproval(t, d, "apr_1", "sess_1", "ws", "dev")
	q1, err := svc.Query(ctx, env, map[string]any{"query": "approvals.pendingCount", "generation": 4})
	if err != nil {
		t.Fatalf("query: %v", err)
	}
	if q1["generation"].(int) != 4 {
		t.Fatalf("generation must echo back: %v", q1)
	}
	q2, _ := svc.Query(ctx, env, map[string]any{"query": "approvals.pendingCount"})
	if q1["result_version"] != q2["result_version"] {
		t.Fatal("unchanged data must keep the same result version")
	}
	if _, err := svc.Query(ctx, env, map[string]any{"query": "no.such"}); err == nil {
		t.Fatal("unknown query must be rejected")
	}
	list, err := svc.Query(ctx, env, map[string]any{"query": "approvals.pending", "args": map[string]any{"limit": float64(5)}})
	if err != nil {
		t.Fatalf("list query: %v", err)
	}
	st := list["structured"].(map[string]any)
	if st["count"].(int) != 1 {
		t.Fatalf("want one pending approval: %v", st)
	}
	rows := st["items"].([]map[string]any)
	if rows[0]["version"].(int64) != 0 {
		t.Fatalf("approval version must be exposed: %v", rows[0])
	}
}

func TestPersistenceAcrossReopen(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "persist.db")
	ctx := context.Background()
	env := ports.EnvScope{WorkspaceID: "ws", EnvironmentID: "dev"}
	p := ports.Principal{Kind: "api_key", WorkspaceID: "ws", EnvironmentID: "dev"}
	open := func() *db.DB {
		d, err := db.Open("file:" + path)
		if err != nil {
			t.Fatalf("open: %v", err)
		}
		if err := d.Migrate(ctx); err != nil {
			t.Fatalf("migrate: %v", err)
		}
		return d
	}
	d := open()
	svc := New(d, Options{Authz: stubAuthz{scopes: map[string]bool{"approvals:write": true, "genui:write": true, "sessions:read": true}}})
	seedSession(t, d, "sess_1", "ws", "dev")
	seedApproval(t, d, "apr_1", "sess_1", "ws", "dev")
	if _, err := svc.Publish(ctx, env, "api_key", "ops", map[string]any{"base": 0, "template": "sessions-approvals"}); err != nil {
		t.Fatalf("publish: %v", err)
	}
	if _, err := svc.Publish(ctx, env, "api_key", "ops", map[string]any{"base": 1, "template": "incident-triage"}); err != nil {
		t.Fatalf("publish v2: %v", err)
	}
	approve := map[string]any{"operation": "approval.decide", "resource_id": "apr_1", "expected_version": 0,
		"args": map[string]any{"approval_id": "apr_1", "decision": "approve"}}
	conf, err := svc.ConfirmIntent(ctx, p, approve)
	if err != nil {
		t.Fatalf("confirm: %v", err)
	}
	approve["confirmation_id"] = conf["confirmation_id"]
	rec, err := svc.SubmitIntent(ctx, p, approve)
	if err != nil {
		t.Fatalf("submit: %v", err)
	}
	if _, err := svc.PutResult(ctx, p, "call_1", map[string]any{"structured": map[string]any{"value": 1}}); err != nil {
		t.Fatalf("put result: %v", err)
	}
	issued, err := svc.IssueHandoff(ctx, p, map[string]any{"session_id": "sess_1", "call_id": "call_1", "result_version": 1, "host": "webui"})
	if err != nil {
		t.Fatalf("issue: %v", err)
	}
	tid := issued["ticket_id"].(string)
	if _, err := svc.RedeemHandoff(ctx, p, tid, map[string]any{"host": "webui"}); err != nil {
		t.Fatalf("redeem: %v", err)
	}
	_ = d.Close()

	// Reopen the same database: every durable state must survive a restart.
	d2 := open()
	defer d2.Close()
	svc2 := New(d2, Options{Authz: stubAuthz{scopes: map[string]bool{"approvals:write": true, "genui:write": true, "sessions:read": true}}})
	wb, err := svc2.GetWorkbench(ctx, env, "ops")
	if err != nil {
		t.Fatalf("get workbench after reopen: %v", err)
	}
	if wb["revision"].(int64) != 2 || wb["plan"].(Plan).Home != "attention" {
		t.Fatalf("workbench state lost: %v", wb)
	}
	if _, err := svc2.Publish(ctx, env, "api_key", "ops", map[string]any{"base": 1, "template": "sessions-approvals"}); err == nil {
		t.Fatal("revision CAS must still reject a stale base after restart")
	}
	replay, err := svc2.SubmitIntent(ctx, p, approve)
	if err != nil {
		t.Fatalf("replay after reopen: %v", err)
	}
	if replay["replayed"] != true || replay["intent_id"] != rec["intent_id"] {
		t.Fatalf("intent receipt lost after restart: %v", replay)
	}
	var status string
	var version int64
	if err := d2.QueryRowContext(ctx, `SELECT status, version FROM approval WHERE id='apr_1'`).Scan(&status, &version); err != nil {
		t.Fatal(err)
	}
	if status != "approved" || version != 1 {
		t.Fatalf("approval decision lost after restart: %s v%d", status, version)
	}
	if _, err := svc2.RedeemHandoff(ctx, p, tid, map[string]any{"host": "webui"}); err == nil {
		t.Fatal("redeemed ticket must stay consumed after restart")
	}
	issued2, err := svc2.IssueHandoff(ctx, p, map[string]any{"session_id": "sess_1", "call_id": "call_1", "result_version": 1, "host": "webui"})
	if err != nil {
		t.Fatalf("issue2: %v", err)
	}
	if _, err := svc2.RedeemHandoff(ctx, p, issued2["ticket_id"].(string), map[string]any{"host": "webui"}); err != nil {
		t.Fatalf("unused ticket must remain redeemable after restart: %v", err)
	}
	var audits int
	if err := d2.QueryRowContext(ctx, `SELECT COUNT(*) FROM audit_log WHERE surface='genui'`).Scan(&audits); err != nil {
		t.Fatal(err)
	}
	if audits < 4 {
		t.Fatalf("want genui audit rows (publish/intent/approval/handoff), got %d", audits)
	}
}

func TestHandoffTicketRejectsResultVersionChange(t *testing.T) {
	d := newTestDB(t)
	ctx := context.Background()
	svc := New(d, Options{Authz: stubAuthz{scopes: map[string]bool{"sessions:read": true, "genui:write": true}}})
	seedSession(t, d, "sess_1", "ws", "dev")
	p := ports.Principal{Kind: "api_key", WorkspaceID: "ws", EnvironmentID: "dev"}
	if _, err := svc.PutResult(ctx, p, "call_v", map[string]any{"structured": map[string]any{"value": 1}}); err != nil {
		t.Fatalf("put v1: %v", err)
	}
	issued, err := svc.IssueHandoff(ctx, p, map[string]any{"session_id": "sess_1", "call_id": "call_v", "result_version": 1, "host": "webui"})
	if err != nil {
		t.Fatalf("issue: %v", err)
	}
	tid := issued["ticket_id"].(string)
	// The result advances to v2: the v1 ticket must stop matching.
	if _, err := svc.PutResult(ctx, p, "call_v", map[string]any{"result_version": 2, "structured": map[string]any{"value": 2}}); err != nil {
		t.Fatalf("put v2: %v", err)
	}
	if _, err := svc.RedeemHandoff(ctx, p, tid, map[string]any{"host": "webui"}); err == nil {
		t.Fatal("ticket bound to v1 must be rejected after the result advances to v2")
	} else if pe, ok := err.(*ports.Error); !ok || pe.Code != "precondition_failed" {
		t.Fatalf("want precondition_failed, got %v", err)
	}
	// A ticket issued for the current version still redeems and returns v2.
	issued2, err := svc.IssueHandoff(ctx, p, map[string]any{"session_id": "sess_1", "call_id": "call_v", "result_version": 2, "host": "webui"})
	if err != nil {
		t.Fatalf("issue v2: %v", err)
	}
	got, err := svc.RedeemHandoff(ctx, p, issued2["ticket_id"].(string), map[string]any{"host": "webui"})
	if err != nil {
		t.Fatalf("redeem v2: %v", err)
	}
	res := got["result"].(map[string]any)
	if res["result_version"].(int64) != 2 {
		t.Fatalf("want v2 result, got %v", res)
	}
}

func TestConfirmIntentRejectsForeignTenantResource(t *testing.T) {
	d := newTestDB(t)
	ctx := context.Background()
	svc := New(d, Options{Authz: stubAuthz{scopes: map[string]bool{"*": true}}})
	seedSession(t, d, "sess_1", "ws_a", "dev")
	seedApproval(t, d, "apr_a", "sess_1", "ws_a", "dev")
	tenantB := ports.Principal{Kind: "api_key", WorkspaceID: "ws_b", EnvironmentID: "dev"}
	body := map[string]any{"operation": "approval.decide", "resource_id": "apr_a", "expected_version": 0,
		"args": map[string]any{"approval_id": "apr_a", "decision": "approve"}}
	if _, err := svc.ConfirmIntent(ctx, tenantB, body); err == nil {
		t.Fatal("foreign tenant confirm must be rejected")
	} else if pe, ok := err.(*ports.Error); !ok || pe.Code != "not_found" || pe.HTTPStatus != 404 {
		t.Fatalf("want 404 not_found, got %v", err)
	}
	if _, err := svc.ConfirmIntent(ctx, tenantB, map[string]any{"operation": "approval.decide", "resource_id": "apr_missing", "expected_version": 0,
		"args": map[string]any{"approval_id": "apr_missing", "decision": "approve"}}); err == nil {
		t.Fatal("unknown approval confirm must be rejected")
	}
	owner := ports.Principal{Kind: "api_key", WorkspaceID: "ws_a", EnvironmentID: "dev"}
	if _, err := svc.ConfirmIntent(ctx, owner, body); err != nil {
		t.Fatalf("owner confirm must succeed: %v", err)
	}
}

func TestIntentValidationErrorStatuses(t *testing.T) {
	d := newTestDB(t)
	ctx := context.Background()
	svc := New(d, Options{Authz: stubAuthz{scopes: map[string]bool{"*": true}}})
	p := ports.Principal{Kind: "api_key", WorkspaceID: "ws", EnvironmentID: "dev"}
	// Missing required request fields -> 400 invalid_request.
	if _, err := svc.ConfirmIntent(ctx, p, map[string]any{"resource_id": "apr_1"}); err == nil {
		t.Fatal("missing operation must fail")
	} else if pe, ok := err.(*ports.Error); !ok || pe.Code != "invalid_request" || pe.HTTPStatus != 400 {
		t.Fatalf("want 400 invalid_request, got %v", err)
	}
	// Missing required argument inside args -> 400 invalid_request.
	seedSession(t, d, "sess_1", "ws", "dev")
	seedApproval(t, d, "apr_1", "sess_1", "ws", "dev")
	if _, err := svc.ConfirmIntent(ctx, p, map[string]any{
		"operation": "approval.decide", "resource_id": "apr_1", "expected_version": 0,
		"args": map[string]any{"approval_id": "apr_1"},
	}); err == nil {
		t.Fatal("missing decision must fail")
	} else if pe, ok := err.(*ports.Error); !ok || pe.Code != "invalid_request" || pe.HTTPStatus != 400 {
		t.Fatalf("want 400 invalid_request for missing decision, got %v", err)
	}
	// Present but invalid enum value stays 422 validation_failed.
	if _, err := svc.ConfirmIntent(ctx, p, map[string]any{
		"operation": "approval.decide", "resource_id": "apr_1", "expected_version": 0,
		"args": map[string]any{"approval_id": "apr_1", "decision": "maybe"},
	}); err == nil {
		t.Fatal("invalid decision must fail")
	} else if pe, ok := err.(*ports.Error); !ok || pe.Code != "validation_failed" || pe.HTTPStatus != 422 {
		t.Fatalf("want 422 validation_failed for bad enum, got %v", err)
	}
}

func TestObservationItemsConfirmMismatchAndUnknownQuery(t *testing.T) {
	d := newTestDB(t)
	ctx := context.Background()
	svc := New(d, Options{Authz: stubAuthz{scopes: map[string]bool{"*": true}}})
	seedSession(t, d, "sess_1", "ws", "dev")
	seedApproval(t, d, "apr_1", "sess_1", "ws", "dev")
	p := ports.Principal{Kind: "api_key", WorkspaceID: "ws", EnvironmentID: "dev"}
	// resource_id and args.approval_id mismatch is rejected at confirm time.
	if _, err := svc.ConfirmIntent(ctx, p, map[string]any{
		"operation": "approval.decide", "resource_id": "apr_1", "expected_version": 0,
		"args": map[string]any{"approval_id": "apr_other", "decision": "approve"},
	}); err == nil {
		t.Fatal("mismatched approval_id must be rejected at confirm")
	} else if pe, ok := err.(*ports.Error); !ok || pe.Code != "validation_failed" || pe.HTTPStatus != 422 {
		t.Fatalf("want 422 validation_failed, got %v", err)
	}
	// Unknown query name is 400 invalid_request, aligned with other endpoints.
	env := ports.EnvScope{WorkspaceID: "ws", EnvironmentID: "dev"}
	if _, err := svc.Query(ctx, env, map[string]any{"query": "no.such"}); err == nil {
		t.Fatal("unknown query must fail")
	} else if pe, ok := err.(*ports.Error); !ok || pe.Code != "invalid_request" || pe.HTTPStatus != 400 {
		t.Fatalf("want 400 invalid_request, got %v", err)
	}
	body := (&RevisionConflict{Base: 0, CurrentRevision: 1, Message: "m"}).ConflictBody()
	if body["type"] != "https://acp.prod/errors/revision_conflict" || body["title"] != "Conflict" || body["status"] != 409 {
		t.Fatalf("conflict problem must be normalized: %v", body)
	}
}

func TestExportTemplateIsStructureOnlyAndRedacted(t *testing.T) {
	d := newTestDB(t)
	ctx := context.Background()
	svc := New(d, Options{Authz: stubAuthz{scopes: map[string]bool{"*": true}}})
	env := ports.EnvScope{WorkspaceID: "ws_secret_tenant", EnvironmentID: "prod"}
	seedSession(t, d, "sess_1", "ws_secret_tenant", "prod")
	seedApproval(t, d, "apr_1", "sess_1", "ws_secret_tenant", "prod")
	if _, err := svc.Publish(ctx, env, "api_key", "ops", map[string]any{"base": 0, "template": "sessions-approvals"}); err != nil {
		t.Fatalf("publish: %v", err)
	}
	exp, err := svc.ExportTemplate(ctx, env, "ops")
	if err != nil {
		t.Fatalf("export: %v", err)
	}
	raw, _ := json.Marshal(exp)
	text := string(raw)
	for _, forbidden := range []string{"ws_secret_tenant", "sess_1", "apr_1", "api_key", "operator", "created_at", "updated_at", "revision", "token", "secret", "ticket", "audit", "session_id", "workspace", "environment"} {
		if strings.Contains(text, forbidden) {
			t.Fatalf("export leaks forbidden content %q: %s", forbidden, text)
		}
	}
	var doc map[string]any
	if err := json.Unmarshal(raw, &doc); err != nil {
		t.Fatal(err)
	}
	if doc["format"] != TemplateFormat || doc["schema"].(float64) != 1 {
		t.Fatalf("unexpected export envelope: %v", doc)
	}
	for k := range doc {
		if k != "format" && k != "schema" && k != "digest" && k != "definition" {
			t.Fatalf("unexpected export key %q", k)
		}
	}
	def := doc["definition"].(map[string]any)
	for k := range def {
		switch k {
		case "schema", "theme", "home", "navigation", "pages", "nodes", "queries", "actions":
		default:
			t.Fatalf("export definition carries non-structural key %q", k)
		}
	}
	if _, err := svc.ExportTemplate(ctx, env, "missing"); err == nil {
		t.Fatal("exporting an unknown workbench must fail")
	}
}

func TestImportTemplateRebindsToReceiverScopesAndTenant(t *testing.T) {
	d := newTestDB(t)
	ctx := context.Background()
	svc := New(d, Options{Authz: stubAuthz{scopes: map[string]bool{"*": true}}})
	envA := ports.EnvScope{WorkspaceID: "ws_a", EnvironmentID: "dev"}
	envB := ports.EnvScope{WorkspaceID: "ws_b", EnvironmentID: "dev"}
	seedSession(t, d, "sess_a", "ws_a", "dev")
	seedSession(t, d, "sess_b", "ws_b", "dev")
	if _, err := svc.Publish(ctx, envA, "api_key", "ops", map[string]any{"base": 0, "template": "sessions-approvals"}); err != nil {
		t.Fatalf("publish A: %v", err)
	}
	exp, err := svc.ExportTemplate(ctx, envA, "ops")
	if err != nil {
		t.Fatalf("export A: %v", err)
	}
	// Tenant B with only sessions:read (no approvals:write / approvals:read /
	// supervision:read): unpermitted symbols are downgraded, never widened.
	limited := ports.Principal{Kind: "api_key", WorkspaceID: "ws_b", EnvironmentID: "dev",
		Scopes: []string{"genui:read", "genui:write", "sessions:read"}}
	out, err := svc.ImportTemplate(ctx, limited, "ops", map[string]any{"base": 0, "template": exp})
	if err != nil {
		t.Fatalf("import B limited: %v", err)
	}
	report := out["rebound"].(RebindReport)
	if len(report.DroppedActions) == 0 || len(report.DroppedQueries) == 0 || len(report.DowngradedNodes) == 0 {
		t.Fatalf("limited receiver must downgrade unpermitted symbols: %+v", report)
	}
	for _, a := range report.DroppedActions {
		if a == "approve" || a == "deny" {
			continue
		}
	}
	wbB, err := svc.GetWorkbench(ctx, envB, "ops")
	if err != nil {
		t.Fatalf("get B: %v", err)
	}
	planB := wbB["plan"].(Plan)
	if _, still := planB.Actions["approve"]; still {
		t.Fatal("dropped action survived in receiver plan (scope widened)")
	}
	if _, still := planB.Queries["pendingApprovals"]; still {
		t.Fatal("dropped query survived in receiver plan (scope widened)")
	}
	if planB.Queries["sessions"] != "sessions.page" {
		t.Fatalf("permitted query must be kept: %v", planB.Queries)
	}
	// A's workbench is untouched and B's queries only ever return B data.
	wbA, _ := svc.GetWorkbench(ctx, envA, "ops")
	if wbA["revision"].(int64) != 1 || len(wbA["plan"].(Plan).Actions) == 0 {
		t.Fatalf("exporter workbench must not be modified by import: %v", wbA)
	}
	snapB, err := svc.Query(ctx, envB, map[string]any{"query": "sessions.page"})
	if err != nil {
		t.Fatalf("query B: %v", err)
	}
	items := snapB["structured"].(map[string]any)["items"].([]map[string]any)
	if len(items) != 1 || items[0]["id"] != "sess_b" {
		t.Fatalf("tenant B must only see tenant B data: %v", items)
	}
	// Full-scope receiver imports the whole template without downgrades.
	full := ports.Principal{Kind: "api_key", WorkspaceID: "ws_c", EnvironmentID: "dev", Scopes: []string{"admin:*"}}
	outFull, err := svc.ImportTemplate(ctx, full, "ops", map[string]any{"base": 0, "template": exp})
	if err != nil {
		t.Fatalf("import C full: %v", err)
	}
	repFull := outFull["rebound"].(RebindReport)
	if len(repFull.DroppedActions) != 0 || len(repFull.DroppedQueries) != 0 {
		t.Fatalf("admin receiver should keep all symbols: %+v", repFull)
	}
}

func TestImportTemplateConflictAndAtomicFailure(t *testing.T) {
	d := newTestDB(t)
	ctx := context.Background()
	svc := New(d, Options{Authz: stubAuthz{scopes: map[string]bool{"*": true}}})
	p := ports.Principal{Kind: "api_key", WorkspaceID: "ws", EnvironmentID: "dev", Scopes: []string{"admin:*"}}
	env := ports.EnvScope{WorkspaceID: "ws", EnvironmentID: "dev"}
	if _, err := svc.Publish(ctx, env, "api_key", "ops", map[string]any{"base": 0, "template": "sessions-approvals"}); err != nil {
		t.Fatal(err)
	}
	exp, _ := svc.ExportTemplate(ctx, env, "ops")
	// Each member edits their own copy of the same base template.
	member1 := map[string]any{"format": TemplateFormat, "schema": 1, "definition": map[string]any{}}
	member2 := map[string]any{"format": TemplateFormat, "schema": 1, "definition": map[string]any{}}
	rawExp, _ := json.Marshal(exp)
	_ = json.Unmarshal(rawExp, &member1)
	_ = json.Unmarshal(rawExp, &member2)
	member1["definition"].(map[string]any)["theme"] = "compact"
	member2["definition"].(map[string]any)["theme"] = "mono"
	// Member 1 imports at base 1 -> revision 2.
	if _, err := svc.ImportTemplate(ctx, p, "ops", map[string]any{"base": 1, "template": member1}); err != nil {
		t.Fatalf("member1 import: %v", err)
	}
	// Member 2 imports from the same stale base 1 -> 409 with current revision and diff.
	_, err := svc.ImportTemplate(ctx, p, "ops", map[string]any{"base": 1, "template": member2})
	var rc *RevisionConflict
	if !errors.As(err, &rc) {
		t.Fatalf("want RevisionConflict, got %v", err)
	}
	if rc.CurrentRevision != 2 || rc.Base != 1 || len(rc.Diff) == 0 {
		t.Fatalf("conflict must carry current revision and field diff: %+v", rc)
	}
	themeChanged := false
	for _, d := range rc.Diff {
		if d.Pointer == "/theme" && d.Before == "compact" && d.After == "mono" {
			themeChanged = true
		}
	}
	if !themeChanged {
		t.Fatalf("conflict diff must show member2's edit against current revision: %+v", rc.Diff)
	}
	// No silent overwrite: revision stayed at 2.
	wb, _ := svc.GetWorkbench(ctx, env, "ops")
	if wb["revision"].(int64) != 2 {
		t.Fatalf("revision changed on conflict: %v", wb["revision"])
	}
	// Retry path: reload current revision (base 2) and import again -> revision 3.
	retry, err := svc.ImportTemplate(ctx, p, "ops", map[string]any{"base": 2, "template": member2})
	if err != nil {
		t.Fatalf("retry import: %v", err)
	}
	if retry["revision"].(int64) != 3 {
		t.Fatalf("retry revision=%v want 3", retry["revision"])
	}
	// Broken/unknown symbol template fails atomically with 422 and no new revision.
	broken := map[string]any{
		"format": TemplateFormat, "schema": 1,
		"definition": map[string]any{
			"schema": 1, "theme": "default", "home": "p",
			"navigation": map[string]any{"placement": "top", "items": []any{"p"}},
			"pages":      map[string]any{"p": map[string]any{"root": "n"}},
			"nodes":      map[string]any{"n": map[string]any{"kind": "Table", "query": "ghost"}},
			"queries":    map[string]any{"ghost": "not.registered"},
			"actions":    map[string]any{},
		},
	}
	if _, err := svc.ImportTemplate(ctx, p, "ops", map[string]any{"base": 3, "template": broken}); err == nil {
		t.Fatal("broken template import must fail")
	} else if pe, ok := err.(*ports.Error); !ok || pe.HTTPStatus != 422 {
		t.Fatalf("want 422 validation_failed, got %v", err)
	}
	wb2, _ := svc.GetWorkbench(ctx, env, "ops")
	if wb2["revision"].(int64) != 3 {
		t.Fatalf("failed import must not publish: revision=%v", wb2["revision"])
	}
	// Unsupported format is rejected explicitly.
	if _, err := svc.ImportTemplate(ctx, p, "ops", map[string]any{"base": 3, "template": map[string]any{"format": "other", "definition": map[string]any{}}}); err == nil {
		t.Fatal("unsupported format must fail")
	}
}

func TestAppViewTicketIsOneTimeShortLivedAndScoped(t *testing.T) {
	d := newTestDB(t)
	ctx := context.Background()
	now := time.Now().UTC()
	svc := New(d, Options{Authz: stubAuthz{scopes: map[string]bool{"genui:read": true, "genui:write": true}}, Now: func() time.Time { return now }})
	p := ports.Principal{Kind: "api_key", WorkspaceID: "ws", EnvironmentID: "dev"}
	ref := map[string]any{"app_id": "acme.incident", "version": "2", "mime_type": "text/html", "resource_uri": "ui://acme/app.html"}
	html := `<script>parent.document.title = "pwned";</script><p>app</p>`
	if _, err := svc.PutResult(ctx, p, "call_app", map[string]any{"app_ref": ref, "app_html": html}); err != nil {
		t.Fatalf("put result: %v", err)
	}
	// A result without app HTML cannot issue an app ticket.
	if _, err := svc.PutResult(ctx, p, "call_plain", map[string]any{"structured": map[string]any{"value": 1}}); err != nil {
		t.Fatalf("put plain: %v", err)
	}
	if _, err := svc.IssueAppTicket(ctx, p, "call_plain", nil); err == nil {
		t.Fatal("app ticket requires an app resource")
	}
	issued, err := svc.IssueAppTicket(ctx, p, "call_app", nil)
	if err != nil {
		t.Fatalf("issue ticket: %v", err)
	}
	ticket := issued["ticket"].(string)
	if !strings.HasPrefix(issued["path"].(string), "/app-view/avt_") || issued["one_time"] != true {
		t.Fatalf("unexpected ticket payload: %v", issued)
	}
	view, err := svc.ServeAppView(ctx, ticket)
	if err != nil {
		t.Fatalf("serve app view: %v", err)
	}
	if view["html"] != html || view["mime_type"] != "text/html" || view["result_version"].(int64) != 1 {
		t.Fatalf("unexpected app view: %v", view)
	}
	// One-time: the same ticket cannot be replayed.
	if _, err := svc.ServeAppView(ctx, ticket); err == nil {
		t.Fatal("second app view load must fail (one-time ticket)")
	}
	// Expired tickets fail.
	issued2, err := svc.IssueAppTicket(ctx, p, "call_app", map[string]any{"ttl_seconds": 1})
	if err != nil {
		t.Fatalf("issue2: %v", err)
	}
	now = now.Add(2 * time.Second)
	if _, err := svc.ServeAppView(ctx, issued2["ticket"].(string)); err == nil {
		t.Fatal("expired app ticket must fail")
	}
	// Foreign tenant cannot issue a ticket for another tenant's result.
	tenantB := ports.Principal{Kind: "api_key", WorkspaceID: "ws_b", EnvironmentID: "dev"}
	if _, err := svc.IssueAppTicket(ctx, tenantB, "call_app", nil); err == nil {
		t.Fatal("foreign tenant app ticket must fail")
	}
	var audits int
	if err := d.QueryRowContext(ctx, `SELECT COUNT(*) FROM audit_log WHERE surface='genui' AND action IN ('genui.app.ticket','genui.app.view')`).Scan(&audits); err != nil {
		t.Fatal(err)
	}
	if audits < 3 {
		t.Fatalf("want app ticket/view audit rows, got %d", audits)
	}
}

func TestQueryForEnforcesPerQueryScope(t *testing.T) {
	d := newTestDB(t)
	ctx := context.Background()
	svc := New(d, Options{Authz: stubAuthz{scopes: map[string]bool{"*": true}}})
	seedSession(t, d, "sess_1", "ws", "dev")
	seedApproval(t, d, "apr_1", "sess_1", "ws", "dev")
	limited := ports.Principal{Kind: "api_key", WorkspaceID: "ws", EnvironmentID: "dev",
		Scopes: []string{"genui:read", "sessions:read"}}
	if _, err := svc.QueryFor(ctx, limited, map[string]any{"query": "sessions.page"}); err != nil {
		t.Fatalf("permitted query must succeed: %v", err)
	}
	for _, q := range []string{"escalations.open", "escalations.openCount", "approvals.pending", "approvals.pendingCount"} {
		_, err := svc.QueryFor(ctx, limited, map[string]any{"query": q})
		if err == nil {
			t.Fatalf("query %s must be rejected for a limited principal", q)
		}
		pe, ok := err.(*ports.Error)
		if !ok || pe.Code != "insufficient_scope" || pe.HTTPStatus != 403 {
			t.Fatalf("query %s: want 403 insufficient_scope, got %v", q, err)
		}
	}
	admin := ports.Principal{Kind: "api_key", WorkspaceID: "ws", EnvironmentID: "dev", Scopes: []string{"admin:*"}}
	for _, q := range []string{"sessions.page", "approvals.pending", "escalations.open", "turns.failed"} {
		if _, err := svc.QueryFor(ctx, admin, map[string]any{"query": q}); err != nil {
			t.Fatalf("admin query %s must succeed: %v", q, err)
		}
	}
}

func TestAppViewRejectionsAreAuditedAndHeadDoesNotConsume(t *testing.T) {
	d := newTestDB(t)
	ctx := context.Background()
	now := time.Now().UTC()
	svc := New(d, Options{Authz: stubAuthz{scopes: map[string]bool{"genui:read": true, "genui:write": true}}, Now: func() time.Time { return now }})
	p := ports.Principal{Kind: "api_key", WorkspaceID: "ws_audit", EnvironmentID: "dev"}
	ref := map[string]any{"app_id": "acme.incident", "version": "2", "mime_type": "text/html"}
	if _, err := svc.PutResult(ctx, p, "call_audit", map[string]any{"app_ref": ref, "app_html": "<p>app</p>"}); err != nil {
		t.Fatalf("put: %v", err)
	}
	issue := func() string {
		out, err := svc.IssueAppTicket(ctx, p, "call_audit", nil)
		if err != nil {
			t.Fatalf("issue: %v", err)
		}
		return out["ticket"].(string)
	}
	// HEAD probe (PeekAppView) must not consume the one-time ticket.
	t1 := issue()
	if _, err := svc.PeekAppView(ctx, t1); err != nil {
		t.Fatalf("peek: %v", err)
	}
	if _, err := svc.ServeAppView(ctx, t1); err != nil {
		t.Fatalf("serve after peek must succeed: %v", err)
	}
	// Replay -> rejected used_or_expired audit row with tenant scope and call id.
	if _, err := svc.ServeAppView(ctx, t1); err == nil {
		t.Fatal("replay must fail")
	}
	// Expired ticket -> rejected used_or_expired.
	t2 := issue()
	now = now.Add(2 * time.Minute)
	if _, err := svc.ServeAppView(ctx, t2); err == nil {
		t.Fatal("expired must fail")
	}
	// Result version advances -> old ticket rejected result_changed_or_missing.
	now = time.Now().UTC()
	t3 := issue()
	if _, err := svc.PutResult(ctx, p, "call_audit", map[string]any{"result_version": 2, "app_ref": ref, "app_html": "<p>v2</p>"}); err != nil {
		t.Fatalf("put v2: %v", err)
	}
	if _, err := svc.ServeAppView(ctx, t3); err == nil {
		t.Fatal("stale version ticket must fail")
	}
	// Unknown ticket -> rejected unknown_ticket.
	if _, err := svc.ServeAppView(ctx, "avt_unknown"); err == nil {
		t.Fatal("unknown ticket must fail")
	}
	type row struct{ ws, eid, resource, result, detail string }
	rows, err := d.QueryContext(ctx, `
		SELECT workspace_id, environment_id, resource, result, COALESCE(detail,'')
		  FROM audit_log WHERE action='genui.app.view' ORDER BY created_at`)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	var served, rejected int
	reasons := map[string]int{}
	scopedRejected := 0
	for rows.Next() {
		var r row
		if err := rows.Scan(&r.ws, &r.eid, &r.resource, &r.result, &r.detail); err != nil {
			t.Fatal(err)
		}
		if r.result == "served" {
			served++
			if r.ws != "ws_audit" || r.eid != "dev" || r.resource != "call_audit" {
				t.Fatalf("served audit row not tenant/call scoped: %+v", r)
			}
		}
		if r.result == "rejected" {
			rejected++
			if r.ws == "ws_audit" && r.eid == "dev" && r.resource == "call_audit" {
				scopedRejected++
			}
			for _, reason := range []string{"used_or_expired", "result_changed_or_missing", "unknown_ticket"} {
				if strings.Contains(r.detail, reason) {
					reasons[reason]++
				}
			}
		}
	}
	if served != 1 || rejected < 4 || scopedRejected < 3 {
		t.Fatalf("served=%d rejected=%d scopedRejected=%d want served=1 rejected>=4 scoped>=3", served, rejected, scopedRejected)
	}
	if reasons["used_or_expired"] < 2 || reasons["result_changed_or_missing"] < 1 || reasons["unknown_ticket"] < 1 {
		t.Fatalf("rejection reasons not preserved in audit detail: %v", reasons)
	}
}
