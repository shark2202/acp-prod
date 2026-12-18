package approvalservice

import (
	"context"
	"errors"
	"path/filepath"
	"testing"
	"time"

	"acpprod/internal/platform/db"
	"acpprod/internal/ports"
)

const (
	testWS  = "ws_test"
	testEnv = "dev"
)

var testScope = ports.EnvScope{WorkspaceID: testWS, EnvironmentID: testEnv}

func newApprovalDB(t *testing.T) *db.DB {
	t.Helper()
	path := filepath.Join(t.TempDir(), "approval.db")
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

func seedSession(t *testing.T, d *db.DB, sid string) {
	t.Helper()
	seedSessionIn(t, d, sid, testWS, testEnv)
}

func seedSessionIn(t *testing.T, d *db.DB, sid, ws, env string) {
	t.Helper()
	ctx := context.Background()
	now := time.Now().UTC().Format(time.RFC3339)
	agentID := "agt_" + ws + "_" + env + "_" + sid
	if _, err := d.ExecContext(ctx, `
		INSERT INTO agent (id, key, workspace_id, environment_id, name, adapter, argv, access_mode, status, created_at, updated_at)
		VALUES (?, ?, ?, ?, ?, 'fake', '[]', 'managed', 'available', ?, ?)`,
		agentID, sid, ws, env, sid, now, now); err != nil {
		t.Fatalf("seed agent: %v", err)
	}
	if _, err := d.ExecContext(ctx, `
		INSERT INTO agent_session
		  (id, key, workspace_id, environment_id, agent_id, name, status, mode,
		   permission_policy, created_at, updated_at)
		VALUES (?, ?, ?, ?, ?, ?, 'idle', 'managed', 'approve-reads', ?, ?)`,
		sid, sid, ws, env, agentID, sid, now, now); err != nil {
		t.Fatalf("seed session: %v", err)
	}
}

func mustRequest(t *testing.T, s *Service, sid, turnID string, ttl time.Duration) ports.ApprovalID {
	t.Helper()
	return mustRequestTool(t, s, sid, turnID, "write", ttl)
}

func mustRequestTool(t *testing.T, s *Service, sid, turnID, tool string, ttl time.Duration) ports.ApprovalID {
	t.Helper()
	req := ports.ApprovalRequest{SessionID: sid, TurnID: turnID, Kind: "permission", Request: map[string]any{"tool": tool}}
	if ttl > 0 {
		req.ExpiresAt = time.Now().UTC().Add(ttl)
	}
	id, err := s.Request(context.Background(), req)
	if err != nil {
		t.Fatalf("request: %v", err)
	}
	return id
}

func statusOf(t *testing.T, s *Service, id ports.ApprovalID) string {
	t.Helper()
	a, err := s.Get(context.Background(), id)
	if err != nil {
		t.Fatalf("get: %v", err)
	}
	return a.Status
}

// A3: 超时 deny；回合结束撤销未决；状态 CAS 防竞争。
func TestApprovalLifecycle_A3(t *testing.T) {
	d := newApprovalDB(t)
	s := New(d, Options{})
	seedSession(t, d, "s1")

	// Timeout -> expired (deny, fail-closed).
	expiredID := mustRequest(t, s, "s1", "t1", time.Hour)
	if statusOf(t, s, expiredID) != "pending" {
		t.Fatal("new approval must be pending")
	}
	if err := s.Expire(context.Background(), time.Now().UTC().Add(2*time.Hour)); err != nil {
		t.Fatalf("expire: %v", err)
	}
	a, _ := s.Get(context.Background(), expiredID)
	if a.Status != "expired" || a.DecidedBy != "system" {
		t.Fatalf("expired approval=%+v want expired/system", a)
	}

	// A decision on an expired row is a precondition failure.
	if err := s.Decide(context.Background(), expiredID, ports.ApprovalDecision{Approved: true, By: "human"}); err == nil {
		t.Fatal("decide on expired must fail")
	} else {
		var pe *ports.Error
		if !errors.As(err, &pe) || pe.Code != "precondition_failed" {
			t.Fatalf("decide expired err=%v want precondition_failed", err)
		}
	}

	// Turn end revokes a turn's still-pending approvals.
	pendingID := mustRequest(t, s, "s1", "t2", time.Hour)
	otherPending := mustRequest(t, s, "s1", "t3", time.Hour)
	if err := s.RevokeForTurn(context.Background(), "s1", "t2"); err != nil {
		t.Fatalf("revoke: %v", err)
	}
	if statusOf(t, s, pendingID) != "cancelled" {
		t.Fatalf("revoked approval status=%q want cancelled", statusOf(t, s, pendingID))
	}
	if statusOf(t, s, otherPending) != "pending" {
		t.Fatalf("unrelated turn approval status=%q want pending (must not be revoked)", statusOf(t, s, otherPending))
	}

	// CAS: same decision is idempotent; a conflicting decision is a 412 race.
	raceID := mustRequest(t, s, "s1", "t4", time.Hour)
	if err := s.Decide(context.Background(), raceID, ports.ApprovalDecision{Approved: true, By: "human"}); err != nil {
		t.Fatalf("decide approve: %v", err)
	}
	if err := s.Decide(context.Background(), raceID, ports.ApprovalDecision{Approved: true, By: "human"}); err != nil {
		t.Fatalf("idempotent decide: %v", err)
	}
	if err := s.Decide(context.Background(), raceID, ports.ApprovalDecision{Approved: false, By: "human"}); err == nil {
		t.Fatal("conflicting decide must fail")
	} else {
		var pe *ports.Error
		if !errors.As(err, &pe) || pe.Code != "precondition_failed" {
			t.Fatalf("conflict err=%v want precondition_failed", err)
		}
	}
	if statusOf(t, s, raceID) != "approved" {
		t.Fatalf("race row status=%q want approved", statusOf(t, s, raceID))
	}
}

// A3-5: an agent principal has no decide path.
func TestDecideRejectsAgent_A35(t *testing.T) {
	d := newApprovalDB(t)
	s := New(d, Options{})
	seedSession(t, d, "s1")
	id := mustRequest(t, s, "s1", "t1", time.Hour)

	err := s.Decide(context.Background(), id, ports.ApprovalDecision{Approved: true, By: "agent"})
	if err == nil {
		t.Fatal("agent decide must be rejected")
	}
	var pe *ports.Error
	if !errors.As(err, &pe) || pe.Code != "forbidden" {
		t.Fatalf("agent decide err=%v want forbidden", err)
	}
	if statusOf(t, s, id) != "pending" {
		t.Fatal("agent decide must not change status")
	}

	// policy and human may decide.
	if err := s.Decide(context.Background(), id, ports.ApprovalDecision{Approved: false, By: "policy"}); err != nil {
		t.Fatalf("policy decide: %v", err)
	}
	if statusOf(t, s, id) != "denied" {
		t.Fatalf("after policy decide status=%q want denied", statusOf(t, s, id))
	}
}

func TestRequestUnknownSession(t *testing.T) {
	d := newApprovalDB(t)
	s := New(d, Options{})
	_, err := s.Request(context.Background(), ports.ApprovalRequest{SessionID: "missing"})
	if !errors.Is(err, ports.ErrNotFound) {
		t.Fatalf("unknown session err=%v want not_found", err)
	}
	if _, err := s.Request(context.Background(), ports.ApprovalRequest{}); err == nil {
		t.Fatal("empty session_id must be rejected")
	}
}

func TestAccessPlaneRequestDecideList(t *testing.T) {
	d := newApprovalDB(t)
	s := New(d, Options{})
	seedSession(t, d, "s1")

	out, err := s.RequestAPI(context.Background(), testScope, map[string]any{
		"session_id": "s1", "kind": "permission", "request": map[string]any{"tool": "x"},
	})
	if err != nil {
		t.Fatalf("request api: %v", err)
	}
	id, _ := out["id"].(string)
	if id == "" || out["status"] != "pending" {
		t.Fatalf("request api out=%v", out)
	}

	decided, err := s.DecideAPI(context.Background(), testScope, id, map[string]any{"decision": "approve"})
	if err != nil {
		t.Fatalf("decide api: %v", err)
	}
	if decided["status"] != "approved" || decided["decided_by"] != "human" {
		t.Fatalf("decide api out=%v", decided)
	}

	items, err := s.List(context.Background(), testScope, "approved", "", 10)
	if err != nil {
		t.Fatalf("list: %v", err)
	}
	if len(items) != 1 {
		t.Fatalf("list approved=%d want 1", len(items))
	}

	// Cross-scope request is not_found.
	if _, err := s.DecideAPI(context.Background(), ports.EnvScope{WorkspaceID: "other", EnvironmentID: testEnv}, id, map[string]any{"decision": "deny"}); !errors.Is(err, ports.ErrNotFound) {
		t.Fatalf("cross-scope decide err=%v want not_found", err)
	}
}

// A5: a human decision remembered as a per-tool allow rule decides the next
// request without a pending row and runs the approved action; a deny rule
// denies; deleting the rule restores the pending path.
func TestRememberRules_A5(t *testing.T) {
	d := newApprovalDB(t)
	onDecide := 0
	s := New(d, Options{OnDecide: func(context.Context, ports.Approval) error {
		onDecide++
		return nil
	}})
	seedSession(t, d, "s1")

	first := mustRequest(t, s, "s1", "t1", time.Hour)
	if err := s.Decide(context.Background(), first, ports.ApprovalDecision{Approved: true, By: "human", Remember: true}); err != nil {
		t.Fatalf("decide approve remember: %v", err)
	}
	rules, err := s.ListRules(context.Background(), testScope, 10)
	if err != nil {
		t.Fatalf("list rules: %v", err)
	}
	if len(rules) != 1 || rules[0].Tool != "write" || rules[0].Decision != "allow" ||
		rules[0].WorkspaceID != testWS || rules[0].EnvironmentID != testEnv {
		t.Fatalf("rules=%+v want one scoped write/allow rule", rules)
	}

	second := mustRequest(t, s, "s1", "t2", time.Hour)
	got, err := s.Get(context.Background(), second)
	if err != nil {
		t.Fatalf("get auto approval: %v", err)
	}
	if got.Status != "approved" || got.DecidedBy != "rule" {
		t.Fatalf("auto approval=%+v want approved/rule", got)
	}
	if onDecide != 2 { // human approval + rule-applied auto approval
		t.Fatalf("OnDecide calls=%d want 2", onDecide)
	}

	// Cross-tool scope: the write rule must not decide another tool.
	other := mustRequestTool(t, s, "s1", "t3", "exec", time.Hour)
	if statusOf(t, s, other) != "pending" {
		t.Fatalf("cross-tool approval status=%q want pending", statusOf(t, s, other))
	}

	// Revocation restores the pending path.
	if err := s.DeleteRule(context.Background(), testScope, "write"); err != nil {
		t.Fatalf("delete rule: %v", err)
	}
	if rules, _ := s.ListRules(context.Background(), testScope, 10); len(rules) != 0 {
		t.Fatalf("rules after delete=%+v want empty", rules)
	}
	third := mustRequest(t, s, "s1", "t4", time.Hour)
	if statusOf(t, s, third) != "pending" {
		t.Fatalf("post-delete approval status=%q want pending", statusOf(t, s, third))
	}

	// Deny+remember persists a deny rule and auto-denies the next request.
	if err := s.Decide(context.Background(), third, ports.ApprovalDecision{Approved: false, By: "human", Remember: true}); err != nil {
		t.Fatalf("decide deny remember: %v", err)
	}
	rules, _ = s.ListRules(context.Background(), testScope, 10)
	if len(rules) != 1 || rules[0].Decision != "deny" {
		t.Fatalf("rules after deny remember=%+v want one deny", rules)
	}
	fourth := mustRequest(t, s, "s1", "t5", time.Hour)
	got, _ = s.Get(context.Background(), fourth)
	if got.Status != "denied" || got.DecidedBy != "rule" {
		t.Fatalf("auto deny=%+v want denied/rule", got)
	}
}

// A5: a rule is effective only in its own workspace+environment.
func TestRememberRuleScope_A5(t *testing.T) {
	d := newApprovalDB(t)
	s := New(d, Options{})
	seedSessionIn(t, d, "dev1", testWS, testEnv)
	seedSessionIn(t, d, "prod1", testWS, "prod")
	seedSessionIn(t, d, "other1", "ws_other", testEnv)

	first := mustRequest(t, s, "dev1", "t1", time.Hour)
	if err := s.Decide(context.Background(), first, ports.ApprovalDecision{Approved: true, By: "human", Remember: true}); err != nil {
		t.Fatalf("remember allow: %v", err)
	}
	if statusOf(t, s, mustRequest(t, s, "dev1", "t2", time.Hour)) != "approved" {
		t.Fatal("same-scope approval should be decided by the rule")
	}
	if statusOf(t, s, mustRequest(t, s, "prod1", "t3", time.Hour)) != "pending" {
		t.Fatal("rule leaked into another environment")
	}
	if statusOf(t, s, mustRequest(t, s, "other1", "t4", time.Hour)) != "pending" {
		t.Fatal("rule leaked into another workspace")
	}
	if rules, _ := s.ListRules(context.Background(), ports.EnvScope{WorkspaceID: testWS, EnvironmentID: "prod"}, 10); len(rules) != 0 {
		t.Fatalf("prod rules=%+v want empty", rules)
	}
	if err := s.DeleteRule(context.Background(), ports.EnvScope{WorkspaceID: testWS, EnvironmentID: "prod"}, "write"); err == nil {
		t.Fatal("cross-environment delete must not revoke the dev rule")
	}
	if statusOf(t, s, mustRequest(t, s, "dev1", "t5", time.Hour)) != "approved" {
		t.Fatal("dev rule was revoked by a cross-environment delete")
	}
}

// A5: remembering a tool-less approval is a validation error and stores
// nothing; the approval stays pending.
func TestRememberRequiresTool_A5(t *testing.T) {
	d := newApprovalDB(t)
	s := New(d, Options{})
	seedSession(t, d, "s1")

	out, err := s.RequestAPI(context.Background(), testScope, map[string]any{
		"session_id": "s1", "kind": "permission", "request": map[string]any{"risk": "high"},
	})
	if err != nil {
		t.Fatalf("request api: %v", err)
	}
	id, _ := out["id"].(string)
	_, err = s.DecideAPI(context.Background(), testScope, id, map[string]any{"decision": "approve", "remember": true})
	if err == nil {
		t.Fatal("remember without tool must fail")
	}
	var pe *ports.Error
	if !errors.As(err, &pe) || pe.Code != "validation_failed" || pe.HTTPStatus != 422 {
		t.Fatalf("err=%v want validation_failed/422", err)
	}
	if statusOf(t, s, ports.ApprovalID(id)) != "pending" {
		t.Fatal("failed remember must not decide the approval")
	}
	if rules, _ := s.ListRules(context.Background(), testScope, 10); len(rules) != 0 {
		t.Fatalf("rules=%+v want empty", rules)
	}
}
func TestDecideConcurrentCAS(t *testing.T) {
	d := newApprovalDB(t)
	s := New(d, Options{})
	seedSession(t, d, "s1")
	id := mustRequest(t, s, "s1", "t1", time.Hour)

	const n = 8
	errs := make(chan error, n)
	for i := 0; i < n; i++ {
		approve := i%2 == 0
		go func(approve bool) {
			errs <- s.Decide(context.Background(), id, ports.ApprovalDecision{Approved: approve, By: "human"})
		}(approve)
	}
	ok := 0
	for i := 0; i < n; i++ {
		if err := <-errs; err == nil {
			ok++
		}
	}
	if ok == 0 {
		t.Fatal("at least one concurrent decision must succeed")
	}
	final := statusOf(t, s, id)
	if final != "approved" && final != "denied" {
		t.Fatalf("final status=%q want a terminal decision", final)
	}
}

func TestRequestMissingSessionIDIsInvalidRequest400(t *testing.T) {
	d := newApprovalDB(t)
	s := New(d, Options{})
	_, err := s.RequestAPI(context.Background(), testScope, map[string]any{"kind": "permission", "request": map[string]any{"tool": "shell"}})
	var pe *ports.Error
	if !errors.As(err, &pe) || pe.Code != "invalid_request" || pe.HTTPStatus != 400 {
		t.Fatalf("err=%v want invalid_request/400", err)
	}
}
