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

// Request opens a pending approval. The session must exist; its dual scope is
// taken from agent_session.
func (s *Service) Request(ctx context.Context, req ports.ApprovalRequest) (ports.ApprovalID, error) {
	if req.SessionID == "" {
		return "", ports.New("validation_failed", "session_id is required")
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
	if _, err := s.db.ExecContext(ctx, `
		INSERT INTO approval (id, session_id, turn_id, workspace_id, environment_id, kind, request, status, expires_at, created_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, 'pending', ?, ?)`,
		id, req.SessionID, nullable(req.TurnID), ws, eid, kind, string(raw),
		nowRFC(expires), now); err != nil {
		return "", err
	}
	s.emit(ctx, []ports.Event{{
		WorkspaceID: ws, EnvironmentID: eid, SessionID: req.SessionID, TurnID: req.TurnID,
		Type: "approval.requested",
		Data: map[string]any{"approval_id": id, "tool": toolOf(req.Request), "risk": riskOf(req.Request)},
	}})
	return ports.ApprovalID(id), nil
}

// Decide applies a human/policy decision via a status CAS. An agent principal
// (By=agent) is rejected: agents have no decide tool.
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
	status := "denied"
	if d.Approved {
		status = "approved"
	}
	res, err := s.db.ExecContext(ctx, `
		UPDATE approval SET status = ?, decided_by = ?, decided_at = ?
		 WHERE id = ? AND status = 'pending'`,
		status, d.By, nowRFC(s.opt.Now()), string(id))
	if err != nil {
		return err
	}
	affected, _ := res.RowsAffected()
	if affected == 0 {
		// Idempotent: repeating the same decision on an already-decided row is a
		// no-op; a conflicting decision is a precondition failure.
		if (appr.Status == "approved" && d.Approved) || (appr.Status == "denied" && !d.Approved) {
			return nil
		}
		return &ports.Error{Code: "precondition_failed", Message: "approval is " + appr.Status, HTTPStatus: 412}
	}
	s.emit(ctx, []ports.Event{{
		WorkspaceID: appr.WorkspaceID, EnvironmentID: appr.EnvironmentID, SessionID: appr.SessionID, TurnID: appr.TurnID,
		Type: "approval.decided",
		Data: map[string]any{"approval_id": string(id), "decision": status, "by": d.By},
	}})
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
			`UPDATE approval SET status = 'expired', decided_by = 'system', decided_at = ? WHERE id = ? AND status = 'pending'`,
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
	                 status, COALESCE(decided_by, ''), decided_at, expires_at, created_at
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
	switch decision {
	case "approve":
		if err := s.Decide(ctx, ports.ApprovalID(id), ports.ApprovalDecision{Approved: true, By: "human"}); err != nil {
			return nil, err
		}
	case "deny":
		if err := s.Decide(ctx, ports.ApprovalID(id), ports.ApprovalDecision{Approved: false, By: "human"}); err != nil {
			return nil, err
		}
	default:
		return nil, ports.New("validation_failed", "decision must be approve or deny")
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
		       status, COALESCE(decided_by, ''), decided_at, expires_at, created_at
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
		&a.RequestRaw, &a.Status, &a.DecidedBy, &decidedAt, &expires, &created); err != nil {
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
