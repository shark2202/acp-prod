// Package approvalservice implements the ACP ApprovalService port
// (detailed-design/approval-service.md).
//
// It owns the approval request -> decide -> expire state machine. Decisions are
// made only by a human or by policy: an agent has no decide path (FR-MCP4).
// Every state transition is a row-status CAS, so decide/expire/turn-end-revoke
// race safely; terminal states revoke nothing further.
package approvalservice

import (
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"time"

	"acpprod/internal/platform/db"
	"acpprod/internal/ports"
)

const defaultTTL = 5 * time.Minute

// Options configures the service.
type Options struct {
	// Events records approval.* timeline entries after each commit.
	Events ports.EventLog
	// Now overrides the clock in tests.
	Now func() time.Time
	// DefaultTTL applies when a request omits expires_at.
	DefaultTTL time.Duration
	// OnDecide, when set, runs after an approval is approved. It lets the
	// composition root apply the action an MCP high-risk tool requested. The
	// decision is already committed if the callback fails; the caller sees the
	// error and the audit trail remains.
	OnDecide func(ctx context.Context, a ports.Approval) error
}

// Service implements ports.ApprovalService and the access-plane admin surface.
type Service struct {
	db  *db.DB
	opt Options
}

var _ ports.ApprovalService = (*Service)(nil)

// New builds the service over the shared, already-migrated database handle.
func New(database *db.DB, opt Options) *Service {
	if opt.Now == nil {
		opt.Now = func() time.Time { return time.Now().UTC() }
	}
	if opt.DefaultTTL <= 0 {
		opt.DefaultTTL = defaultTTL
	}
	return &Service{db: database, opt: opt}
}

// SetOnDecide installs the approved-action callback after the service is built
// (the callback needs runtime components that are constructed later).
func (s *Service) SetOnDecide(fn func(ctx context.Context, a ports.Approval) error) {
	s.opt.OnDecide = fn
}

// Request opens an approval. The session must exist; its dual scope is
// taken from agent_session.
//
// FR-A5: before the row is inserted, a remembered rule for
// (workspace, environment, tool) decides it. An allow rule writes an approved
// row (decided_by=rule) and runs OnDecide exactly like a human approval; a deny
// rule writes a denied row. Only an unmatched request stays pending.
func (s *Service) Request(ctx context.Context, req ports.ApprovalRequest) (ports.ApprovalID, error) {
	if req.SessionID == "" {
		return "", &ports.Error{Code: "invalid_request", Message: "session_id is required", HTTPStatus: 400, Pointers: []string{"/session_id"}}
	}
	ws, eid, ok, err := s.sessionScope(ctx, req.SessionID)
	if err != nil {
		return "", err
	}
	if !ok {
		return "", ports.ErrNotFound
	}
	kind := req.Kind
	if kind == "" {
		kind = "permission"
	}
	expires := req.ExpiresAt
	if expires.IsZero() {
		expires = s.opt.Now().Add(s.opt.DefaultTTL)
	}
	raw, err := json.Marshal(nonNil(req.Request))
	if err != nil {
		return "", err
	}
	id := newID("apr_")
	now := nowRFC(s.opt.Now())
	tool := toolOf(req.Request)
	ruleDecision, ruleID, err := s.lookupRule(ctx, ws, eid, tool)
	if err != nil {
		return "", err
	}
	status := "pending"
	var decidedBy, decidedAt any
	if ruleDecision != "" {
		decidedBy = "rule"
		decidedAt = now
		status = "approved"
		if ruleDecision == "deny" {
			status = "denied"
		}
	}
	version := 0
	if ruleDecision != "" {
		version = 1
	}
	if _, err := s.db.ExecContext(ctx, `
		INSERT INTO approval (id, session_id, turn_id, workspace_id, environment_id, kind, request, status, decided_by, decided_at, expires_at, created_at, version)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		id, req.SessionID, nullable(req.TurnID), ws, eid, kind, string(raw), status,
		decidedBy, decidedAt, nowRFC(expires), now, version); err != nil {
		return "", err
	}
	events := []ports.Event{{
		WorkspaceID: ws, EnvironmentID: eid, SessionID: req.SessionID, TurnID: req.TurnID,
		Type: "approval.requested",
		Data: map[string]any{"approval_id": id, "tool": tool, "risk": riskOf(req.Request)},
	}}
	if ruleDecision != "" {
		events = append(events, ports.Event{
			WorkspaceID: ws, EnvironmentID: eid, SessionID: req.SessionID, TurnID: req.TurnID,
			Type: "approval.rule_applied",
			Data: map[string]any{"approval_id": id, "tool": tool, "decision": ruleDecision, "rule_id": ruleID},
		})
	}
	s.emit(ctx, events)
	if ruleDecision == "allow" && s.opt.OnDecide != nil {
		at := parseRFC(now)
		appr := ports.Approval{
			ID: id, SessionID: req.SessionID, Kind: kind, Status: status,
			Request: nonNil(req.Request), DecidedBy: "rule", DecidedAt: &at, ExpiresAt: expires,
		}
		if err := s.opt.OnDecide(ctx, appr); err != nil {
			return ports.ApprovalID(id), err
		}
	}
	return ports.ApprovalID(id), nil
}

// Decide applies a human/policy decision via a status CAS. An agent principal
// (By=agent) is rejected: agents have no decide tool. When d.Remember is set,
// the committed decision is also persisted as a per-tool rule (FR-A5); an
// approval without a tool cannot be remembered.
func (s *Service) Decide(ctx context.Context, id ports.ApprovalID, d ports.ApprovalDecision) error {
	if !decider(d.By) {
		return &ports.Error{Code: "forbidden", Message: "approval decisions are made by a human or policy", HTTPStatus: 403}
	}
	appr, err := s.load(ctx, string(id))
	if err != nil {
		return err
	}
	if appr == nil {
		return &ports.Error{Code: "approval_not_found", Message: "approval " + string(id), HTTPStatus: 404}
	}
	tool := toolOf(appr.projection().Request)
	if d.Remember && tool == "" {
		return &ports.Error{
			Code: "validation_failed", Message: "remember requires a non-empty request.tool",
			HTTPStatus: 422, Pointers: []string{"/remember"},
		}
	}
	status := "denied"
	if d.Approved {
		status = "approved"
	}
	if d.ExpectedVersion != nil && *d.ExpectedVersion != appr.Version {
		s.auditDecision(ctx, appr, "approval.decide", "rejected", map[string]any{
			"decision": status, "by": d.By, "expected_version": *d.ExpectedVersion, "current_status": appr.Status, "current_version": appr.Version,
		})
		return &ports.Error{Code: "precondition_failed", Message: fmt.Sprintf("stale_version: approval is at version %d", appr.Version), HTTPStatus: 412}
	}
	key := d.Key
	if key == "" {
		key = "legacy:" + status + ":" + d.By
	}
	query := `UPDATE approval SET status = ?, decided_by = ?, decided_at = ?, version = version + 1, decision_key = ?
		 WHERE id = ? AND status = 'pending'`
	args := []any{status, d.By, nowRFC(s.opt.Now()), key, string(id)}
	if d.ExpectedVersion != nil {
		query += ` AND version = ?`
		args = append(args, *d.ExpectedVersion)
	}
	res, err := s.db.ExecContext(ctx, query, args...)
	if err != nil {
		return err
	}
	affected, _ := res.RowsAffected()
	if affected == 0 {
		s.auditDecision(ctx, appr, "approval.decide", "rejected", map[string]any{
			"decision": status, "by": d.By, "decision_key": key, "current_status": appr.Status, "current_version": appr.Version,
		})
		// Idempotent: repeating the same decision on an already-decided row is a
		// no-op; a conflicting decision is a precondition failure. A remember
		// retry on the same decision still converges on the rule.
		if (appr.Status == "approved" && d.Approved) || (appr.Status == "denied" && !d.Approved) {
			if d.Remember {
				return s.rememberRule(ctx, appr.WorkspaceID, appr.EnvironmentID, tool, d.Approved)
			}
			return nil
		}
		return &ports.Error{Code: "precondition_failed", Message: fmt.Sprintf("approval is %s (version %d)", appr.Status, appr.Version), HTTPStatus: 412}
	}
	detail := map[string]any{"decision": status, "by": d.By, "decision_key": key}
	if d.ExpectedVersion != nil {
		detail["expected_version"] = *d.ExpectedVersion
	}
	s.auditDecision(ctx, appr, "approval.decide", status, detail)
	s.emit(ctx, []ports.Event{{
		WorkspaceID: appr.WorkspaceID, EnvironmentID: appr.EnvironmentID, SessionID: appr.SessionID, TurnID: appr.TurnID,
		Type: "approval.decided",
		Data: map[string]any{"approval_id": string(id), "decision": status, "by": d.By},
	}})
	// The decision is committed; remember it even if applying the action below
	// fails, so the audit trail and the effective rule agree.
	if d.Remember {
		if err := s.rememberRule(ctx, appr.WorkspaceID, appr.EnvironmentID, tool, d.Approved); err != nil {
			return err
		}
	}
	if d.Approved && s.opt.OnDecide != nil {
		if err := s.opt.OnDecide(ctx, appr.projection()); err != nil {
			return err
		}
	}
	return nil
}

// Get returns the approval projection.
func (s *Service) Get(ctx context.Context, id ports.ApprovalID) (ports.Approval, error) {
	appr, err := s.load(ctx, string(id))
	if err != nil {
		return ports.Approval{}, err
	}
	if appr == nil {
		return ports.Approval{}, &ports.Error{Code: "approval_not_found", Message: "approval " + string(id), HTTPStatus: 404}
	}
	return appr.projection(), nil
}

// Expire denies every pending approval past its deadline (fail-closed).
func (s *Service) Expire(ctx context.Context, now time.Time) error {
	rows, err := s.db.QueryContext(ctx,
		`SELECT id FROM approval WHERE status = 'pending' AND expires_at <= ?`, nowRFC(now))
	if err != nil {
		return err
	}
	var ids []string
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			rows.Close()
			return err
		}
		ids = append(ids, id)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return err
	}
	var events []ports.Event
	for _, id := range ids {
		res, uerr := s.db.ExecContext(ctx,
			`UPDATE approval SET status = 'expired', decided_by = 'system', decided_at = ?, version = version + 1 WHERE id = ? AND status = 'pending'`,
			nowRFC(now), id)
		if uerr != nil {
			return uerr
		}
		if n, _ := res.RowsAffected(); n == 0 {
			continue
		}
		appr, _ := s.load(ctx, id)
		if appr == nil {
			continue
		}
		events = append(events, ports.Event{
			WorkspaceID: appr.WorkspaceID, EnvironmentID: appr.EnvironmentID, SessionID: appr.SessionID, TurnID: appr.TurnID,
			Type: "approval.expired", Data: map[string]any{"approval_id": id},
		})
	}
	s.emit(ctx, events)
	return nil
}

// RevokeForTurn cancels the still-pending approvals of a turn when the turn ends
// (a terminal turn must not later be validated by a stale approval).
func (s *Service) RevokeForTurn(ctx context.Context, sessionID, turnID string) error {
	if sessionID == "" || turnID == "" {
		return nil
	}
	_, err := s.db.ExecContext(ctx, `
		UPDATE approval SET status = 'cancelled', decided_by = 'system', decided_at = ?
		 WHERE session_id = ? AND turn_id = ? AND status = 'pending'`,
		nowRFC(s.opt.Now()), sessionID, turnID)
	return err
}

// List is the access-plane read (GET /v1/approvals).
func (s *Service) List(ctx context.Context, env ports.EnvScope, status, sessionID string, limit int) ([]map[string]any, error) {
	if limit <= 0 {
		limit = 100
	}
	query := `SELECT id, session_id, COALESCE(turn_id, ''), workspace_id, environment_id, kind, request,
	                 status, COALESCE(decided_by, ''), decided_at, expires_at, created_at,
	                 COALESCE(version, 0), COALESCE(decision_key, '')
	            FROM approval WHERE workspace_id = ? AND environment_id = ?`
	args := []any{env.WorkspaceID, env.EnvironmentID}
	if status != "" {
		query += ` AND status = ?`
		args = append(args, status)
	}
	if sessionID != "" {
		query += ` AND session_id = ?`
		args = append(args, sessionID)
	}
	query += ` ORDER BY created_at DESC LIMIT ?`
	args = append(args, limit)
	rows, err := s.db.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make([]map[string]any, 0, limit)
	for rows.Next() {
		a, err := scanApproval(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, a.toMap())
	}
	return out, rows.Err()
}

// ListRules is the visible effective-rule surface (GET /v1/approval-rules).
// Only the caller's workspace+environment is returned, so a rule can never be
// observed or applied outside its scope.
func (s *Service) ListRules(ctx context.Context, env ports.EnvScope, limit int) ([]ports.ApprovalRule, error) {
	if limit <= 0 {
		limit = 100
	}
	rows, err := s.db.QueryContext(ctx, `
		SELECT id, workspace_id, environment_id, tool, decision, created_at
		  FROM approval_rule
		 WHERE workspace_id = ? AND environment_id = ?
		 ORDER BY tool LIMIT ?`,
		env.WorkspaceID, env.EnvironmentID, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make([]ports.ApprovalRule, 0, limit)
	for rows.Next() {
		var r ports.ApprovalRule
		var created string
		if err := rows.Scan(&r.ID, &r.WorkspaceID, &r.EnvironmentID, &r.Tool, &r.Decision, &created); err != nil {
			return nil, err
		}
		r.CreatedAt = parseRFC(created)
		out = append(out, r)
	}
	return out, rows.Err()
}

// DeleteRule revokes a remembered rule (DELETE /v1/approval-rules/{tool}).
// The delete is scoped by workspace+environment; an out-of-scope rule is
// indistinguishable from an absent one.
func (s *Service) DeleteRule(ctx context.Context, env ports.EnvScope, tool string) error {
	if tool == "" {
		return &ports.Error{Code: "validation_failed", Message: "tool is required", HTTPStatus: 422, Pointers: []string{"/tool"}}
	}
	res, err := s.db.ExecContext(ctx, `
		DELETE FROM approval_rule WHERE workspace_id = ? AND environment_id = ? AND tool = ?`,
		env.WorkspaceID, env.EnvironmentID, tool)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return &ports.Error{Code: "approval_rule_not_found", Message: "approval rule " + tool, HTTPStatus: 404}
	}
	return nil
}

// lookupRule returns the effective decision ("allow"/"deny") and id for one
// tool, or empty strings when no rule exists. An empty tool never matches.
func (s *Service) lookupRule(ctx context.Context, ws, eid, tool string) (string, string, error) {
	if tool == "" {
		return "", "", nil
	}
	var id, decision string
	err := s.db.QueryRowContext(ctx, `
		SELECT id, decision FROM approval_rule
		 WHERE workspace_id = ? AND environment_id = ? AND tool = ?`,
		ws, eid, tool).Scan(&id, &decision)
	if err == sql.ErrNoRows {
		return "", "", nil
	}
	if err != nil {
		return "", "", err
	}
	return decision, id, nil
}

// rememberRule upserts one per-tool rule. A later decision for the same tool
// replaces the decision (allow<->deny) without creating a duplicate row; the
// UNIQUE(workspace_id, environment_id, tool) key is the concurrency guard.
func (s *Service) rememberRule(ctx context.Context, ws, eid, tool string, approved bool) error {
	decision := "deny"
	if approved {
		decision = "allow"
	}
	_, err := s.db.ExecContext(ctx, `
		INSERT INTO approval_rule (id, workspace_id, environment_id, tool, decision, created_at)
		VALUES (?, ?, ?, ?, ?, ?)
		ON CONFLICT (workspace_id, environment_id, tool)
		DO UPDATE SET decision = excluded.decision`,
		newID("rul_"), ws, eid, tool, decision, nowRFC(s.opt.Now()))
	return err
}

// RequestAPI decodes the access-plane body and opens an approval.
func (s *Service) RequestAPI(ctx context.Context, env ports.EnvScope, body map[string]any) (map[string]any, error) {
	sessionID, _ := body["session_id"].(string)
	kind, _ := body["kind"].(string)
	turnID, _ := body["turn_id"].(string)
	request, _ := body["request"].(map[string]any)
	id, err := s.Request(ctx, ports.ApprovalRequest{SessionID: sessionID, TurnID: turnID, Kind: kind, Request: request})
	if err != nil {
		return nil, err
	}
	return s.approvalMap(ctx, string(id), env)
}

// GetAPI returns one approval in the caller's scope (GET /v1/approvals/{id}).
func (s *Service) GetAPI(ctx context.Context, env ports.EnvScope, id string) (map[string]any, error) {
	return s.approvalMap(ctx, id, env)
}

// DecideAPI applies a human decision from the access plane.
func (s *Service) DecideAPI(ctx context.Context, env ports.EnvScope, id string, body map[string]any) (map[string]any, error) {
	appr, err := s.load(ctx, id)
	if err != nil {
		return nil, err
	}
	if appr == nil || !scopeMatches(env, appr.WorkspaceID, appr.EnvironmentID) {
		return nil, ports.ErrNotFound
	}
	decision, _ := body["decision"].(string)
	var expectedVersion *int64
	if raw, ok := body["expected_version"]; ok {
		switch n := raw.(type) {
		case float64:
			v := int64(n)
			if float64(v) != n {
				return nil, &ports.Error{Code: "validation_failed", Message: "expected_version must be an integer", HTTPStatus: 422, Pointers: []string{"/expected_version"}}
			}
			expectedVersion = &v
		default:
			return nil, &ports.Error{Code: "validation_failed", Message: "expected_version must be an integer", HTTPStatus: 422, Pointers: []string{"/expected_version"}}
		}
	}
	decisionKey, _ := body["decision_key"].(string)
	remember := false
	if raw, ok := body["remember"]; ok {
		b, isBool := raw.(bool)
		if !isBool {
			return nil, &ports.Error{
				Code: "validation_failed", Message: "remember must be a boolean",
				HTTPStatus: 422, Pointers: []string{"/remember"},
			}
		}
		remember = b
	}
	switch decision {
	case "approve":
		if err := s.Decide(ctx, ports.ApprovalID(id), ports.ApprovalDecision{Approved: true, By: "human", Remember: remember, ExpectedVersion: expectedVersion, Key: decisionKey}); err != nil {
			return nil, err
		}
	case "deny":
		if err := s.Decide(ctx, ports.ApprovalID(id), ports.ApprovalDecision{Approved: false, By: "human", Remember: remember, ExpectedVersion: expectedVersion, Key: decisionKey}); err != nil {
			return nil, err
		}
	default:
		return nil, &ports.Error{Code: "invalid_request", Message: "decision must be approve or deny", HTTPStatus: 400, Pointers: []string{"/decision"}}
	}
	return s.approvalMap(ctx, id, env)
}

func (s *Service) approvalMap(ctx context.Context, id string, env ports.EnvScope) (map[string]any, error) {
	appr, err := s.load(ctx, id)
	if err != nil {
		return nil, err
	}
	if appr == nil || !scopeMatches(env, appr.WorkspaceID, appr.EnvironmentID) {
		return nil, ports.ErrNotFound
	}
	return appr.toMap(), nil
}

type approvalRow struct {
	ID            string
	SessionID     string
	TurnID        string
	WorkspaceID   string
	EnvironmentID string
	Kind          string
	RequestRaw    string
	Status        string
	DecidedBy     string
	DecidedAt     *time.Time
	ExpiresAt     time.Time
	CreatedAt     time.Time
	Version       int64
	DecisionKey   string
}

func (a approvalRow) projection() ports.Approval {
	req := map[string]any{}
	_ = json.Unmarshal([]byte(a.RequestRaw), &req)
	return ports.Approval{
		ID: a.ID, SessionID: a.SessionID, Kind: a.Kind, Status: a.Status,
		Request: req, DecidedBy: a.DecidedBy, DecidedAt: a.DecidedAt, ExpiresAt: a.ExpiresAt,
	}
}

func (a approvalRow) toMap() map[string]any {
	m := map[string]any{
		"id":         a.ID,
		"session_id": a.SessionID,
		"kind":       a.Kind,
		"status":     a.Status,
		"request":    a.projection().Request,
		"expires_at": a.ExpiresAt.UTC().Format(time.RFC3339),
		"created_at": a.CreatedAt.UTC().Format(time.RFC3339),
		"version":    a.Version,
	}
	if a.DecisionKey != "" {
		m["decision_key"] = a.DecisionKey
	}
	if a.TurnID != "" {
		m["turn_id"] = a.TurnID
	}
	if a.DecidedBy != "" {
		m["decided_by"] = a.DecidedBy
	}
	if a.DecidedAt != nil {
		m["decided_at"] = a.DecidedAt.UTC().Format(time.RFC3339)
	}
	return m
}

func (s *Service) load(ctx context.Context, id string) (*approvalRow, error) {
	row := s.db.QueryRowContext(ctx, `
		SELECT id, session_id, COALESCE(turn_id, ''), workspace_id, environment_id, kind, request,
		       status, COALESCE(decided_by, ''), decided_at, expires_at, created_at,
		       COALESCE(version, 0), COALESCE(decision_key, '')
		  FROM approval WHERE id = ?`, id)
	a, err := scanApproval(row)
	if err == sql.ErrNoRows {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &a, nil
}

type scanner interface {
	Scan(dest ...any) error
}

func scanApproval(sc scanner) (approvalRow, error) {
	var (
		a                approvalRow
		decidedAt        sql.NullString
		expires, created string
	)
	if err := sc.Scan(&a.ID, &a.SessionID, &a.TurnID, &a.WorkspaceID, &a.EnvironmentID, &a.Kind,
		&a.RequestRaw, &a.Status, &a.DecidedBy, &decidedAt, &expires, &created, &a.Version, &a.DecisionKey); err != nil {
		return approvalRow{}, err
	}
	a.DecidedAt = parseTimePtr(decidedAt)
	a.ExpiresAt = parseRFC(expires)
	a.CreatedAt = parseRFC(created)
	return a, nil
}

func (s *Service) sessionScope(ctx context.Context, sessionID string) (string, string, bool, error) {
	var ws, eid string
	err := s.db.QueryRowContext(ctx,
		`SELECT workspace_id, environment_id FROM agent_session WHERE id = ?`, sessionID).Scan(&ws, &eid)
	if err == sql.ErrNoRows {
		return "", "", false, nil
	}
	if err != nil {
		return "", "", false, err
	}
	return ws, eid, true, nil
}

// emit appends events after the business write, bounded and non-blocking.
func (s *Service) emit(ctx context.Context, events []ports.Event) {
	if s.opt.Events == nil || len(events) == 0 {
		return
	}
	cctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 2*time.Second)
	defer cancel()
	_, _ = s.opt.Events.Append(cctx, events)
}

func decider(by string) bool { return by == "human" || by == "policy" }

func scopeMatches(env ports.EnvScope, ws, eid string) bool {
	if env.WorkspaceID != "" && env.WorkspaceID != ws {
		return false
	}
	if env.EnvironmentID != "" && env.EnvironmentID != eid {
		return false
	}
	return true
}

func nonNil(m map[string]any) map[string]any {
	if m == nil {
		return map[string]any{}
	}
	return m
}

func toolOf(req map[string]any) string {
	t, _ := req["tool"].(string)
	return t
}

func riskOf(req map[string]any) string {
	r, _ := req["risk"].(string)
	return r
}

func newID(prefix string) string {
	var b [12]byte
	if _, err := rand.Read(b[:]); err != nil {
		panic("approval: entropy source failed: " + err.Error())
	}
	return prefix + hex.EncodeToString(b[:])
}

func nowRFC(t time.Time) string { return t.UTC().Format(time.RFC3339) }

func parseRFC(s string) time.Time {
	if t, err := time.Parse(time.RFC3339, s); err == nil {
		return t.UTC()
	}
	return time.Time{}
}

func parseTimePtr(v sql.NullString) *time.Time {
	if !v.Valid || v.String == "" {
		return nil
	}
	if t, err := time.Parse(time.RFC3339, v.String); err == nil {
		u := t.UTC()
		return &u
	}
	return nil
}

func nullable(s string) any {
	if s == "" {
		return nil
	}
	return s
}

// auditDecision appends a decision audit row carrying the actual outcome
// (approved/denied/rejected), the decision key and the expected version so
// approvals can be reconciled from the audit log alone.
func (s *Service) auditDecision(ctx context.Context, appr *approvalRow, action, result string, detail map[string]any) {
	if s.db == nil || appr == nil {
		return
	}
	raw, _ := json.Marshal(detail)
	var idb [8]byte
	_, _ = rand.Read(idb[:])
	_, _ = s.db.ExecContext(ctx, `
		INSERT INTO audit_log (id, workspace_id, environment_id, surface, actor, action, resource, result, detail, created_at)
		VALUES (?,?,?,?,?,?,?,?,?,?)`,
		"aud_"+hex.EncodeToString(idb[:]), appr.WorkspaceID, appr.EnvironmentID, "approval",
		fmt.Sprint(detail["by"]), action, appr.ID, result, string(raw), nowRFC(s.opt.Now()))
}
