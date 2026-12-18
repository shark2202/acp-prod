package genui

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"acpprod/internal/ports"
)

const confirmationTTL = 2 * time.Minute

func (s *Service) authorize(ctx context.Context, p ports.Principal, spec ActionSpec, resourceID string) error {
	if s.authz == nil {
		return &ports.Error{Code: "forbidden", Message: "no authorizer configured", HTTPStatus: 403}
	}
	return s.authz.Authorize(ctx, p, ports.Action{Name: spec.Scope},
		ports.ResourceRef{WorkspaceID: p.WorkspaceID, EnvironmentID: p.EnvironmentID, Kind: spec.ResourceKind, Key: resourceID})
}

// resourceInScope rejects a foreign or unknown target before a confirmation is
// issued, so cross-tenant ids behave exactly like missing ids (404).
func (s *Service) resourceInScope(ctx context.Context, p ports.Principal, spec ActionSpec, resourceID string) error {
	switch spec.ResourceKind {
	case "approval":
		var n int
		if err := s.db.QueryRowContext(ctx, `
			SELECT COUNT(*) FROM approval WHERE id=? AND workspace_id=? AND environment_id=?`,
			resourceID, p.WorkspaceID, p.EnvironmentID).Scan(&n); err != nil {
			return err
		}
		if n == 0 {
			return ports.ErrNotFound
		}
	}
	return nil
}

func (s *Service) scopeKey(p ports.Principal) string {
	return ScopeKey(PrincipalKey(p), p.WorkspaceID, p.EnvironmentID)
}

func invalidRequest(msg, ptr string) *ports.Error {
	var ptrs []string
	if ptr != "" {
		ptrs = []string{ptr}
	}
	return &ports.Error{Code: "invalid_request", Message: msg, HTTPStatus: 400, Pointers: ptrs}
}

// fieldErrorsToPortError maps field diagnostics to the error catalog: a missing
// required field is 400 invalid_request, while a present but invalid value is
// 422 validation_failed.
func fieldErrorsToPortError(errs []FieldError) *ports.Error {
	code := "validation_failed"
	status := 422
	for _, e := range errs {
		if e.Code == "missing_field" {
			code = "invalid_request"
			status = 400
			break
		}
	}
	return &ports.Error{Code: code, HTTPStatus: status,
		Message: errs[0].Pointer + " " + errs[0].Message, Pointers: pointers(errs)}
}

func parseIntentRequest(body map[string]any) (operation, resourceID string, expectedVersion int64, args map[string]any, err error) {
	operation, _ = body["operation"].(string)
	resourceID, _ = body["resource_id"].(string)
	if operation == "" {
		return "", "", 0, nil, invalidRequest("operation is required", "/operation")
	}
	if resourceID == "" {
		return "", "", 0, nil, invalidRequest("resource_id is required", "/resource_id")
	}
	if v, ok := asInt(body["expected_version"]); ok {
		expectedVersion = v
	}
	args, _ = body["args"].(map[string]any)
	if args == nil {
		args = map[string]any{}
	}
	return operation, resourceID, expectedVersion, args, nil
}

// ConfirmIntent issues a one-time confirmation bound to the principal, scope,
// intent digest, expected version and a short expiry. The summary carries the
// normalized target, arguments and consequence shown to the user.
func (s *Service) ConfirmIntent(ctx context.Context, p ports.Principal, body map[string]any) (map[string]any, error) {
	op, resourceID, expectedVersion, args, err := parseIntentRequest(body)
	if err != nil {
		return nil, err
	}
	spec, ok := s.reg.Action(op)
	if !ok {
		return nil, invalidRequest("unknown operation "+op, "/operation")
	}
	if spec.Local {
		return nil, validationFailed("operation "+op+" is local and needs no confirmation", "/operation")
	}
	if errs := validateFields(args, spec.SubmitArgs, "/args"); len(errs) > 0 {
		return nil, fieldErrorsToPortError(errs)
	}
	if spec.ResourceKind == "approval" {
		if aid, _ := args["approval_id"].(string); aid != resourceID {
			return nil, &ports.Error{Code: "validation_failed", HTTPStatus: 422,
				Message: "args.approval_id must match resource_id", Pointers: []string{"/args/approval_id"}}
		}
	}
	if err := s.authorize(ctx, p, spec, resourceID); err != nil {
		return nil, err
	}
	if err := s.resourceInScope(ctx, p, spec, resourceID); err != nil {
		s.auditReject(ctx, p, "genui.intent.confirm", resourceID, err)
		return nil, err
	}
	intent := NewIntent(s.scopeKey(p), op, resourceID, expectedVersion, args)
	now := s.now()
	expires := now.Add(confirmationTTL)
	id := newID("cnf_")
	summary := map[string]any{
		"operation":        intent.Operation,
		"resource_id":      intent.ResourceID,
		"resource_kind":    spec.ResourceKind,
		"expected_version": intent.ExpectedVersion,
		"canonical_args":   intent.CanonicalArgs,
		"risky":            spec.Risky,
		"consequence":      spec.Description,
		"expires_at":       nowRFC(expires),
	}
	summaryJSON, _ := json.Marshal(summary)
	if _, err := s.db.ExecContext(ctx, `
		INSERT INTO genui_confirmation(id, workspace_id, environment_id, principal_key, intent_id, summary_json, expires_at, used, created_at)
		VALUES (?,?,?,?,?,?,?,0,?)`,
		id, p.WorkspaceID, p.EnvironmentID, PrincipalKey(p), intent.IntentID, string(summaryJSON), nowRFC(expires), nowRFC(now)); err != nil {
		return nil, err
	}
	s.audit(ctx, p.WorkspaceID, p.EnvironmentID, PrincipalKey(p), "genui.intent.confirm", intent.ResourceID, "confirmed",
		map[string]any{"operation": intent.Operation, "intent_id": intent.IntentID})
	return map[string]any{
		"confirmation_id": id,
		"intent_id":       intent.IntentID,
		"expires_at":      nowRFC(expires),
		"summary":         summary,
	}, nil
}

// SubmitIntent authorizes and applies one business intent exactly once. The
// idempotency claim, confirmation consumption and business write commit in a
// single transaction; a replayed intent returns the stored receipt.
func (s *Service) SubmitIntent(ctx context.Context, p ports.Principal, body map[string]any) (map[string]any, error) {
	op, resourceID, expectedVersion, args, err := parseIntentRequest(body)
	if err != nil {
		return nil, err
	}
	spec, ok := s.reg.Action(op)
	if !ok {
		return nil, invalidRequest("unknown operation "+op, "/operation")
	}
	if spec.Local {
		return nil, validationFailed("operation "+op+" is local and never reaches the business service", "/operation")
	}
	if errs := validateFields(args, spec.SubmitArgs, "/args"); len(errs) > 0 {
		return nil, fieldErrorsToPortError(errs)
	}
	if err := s.authorize(ctx, p, spec, resourceID); err != nil {
		return nil, err
	}
	intent := NewIntent(s.scopeKey(p), op, resourceID, expectedVersion, args)
	confirmationID, _ := body["confirmation_id"].(string)
	var receipt map[string]any
	err = s.db.Do(ctx, func(tx *sql.Tx) error {
		var stored string
		err := tx.QueryRowContext(ctx, `
			SELECT receipt_json FROM genui_intent WHERE workspace_id=? AND environment_id=? AND intent_id=?`,
			p.WorkspaceID, p.EnvironmentID, intent.IntentID).Scan(&stored)
		if err == nil {
			var prior map[string]any
			if uerr := json.Unmarshal([]byte(stored), &prior); uerr != nil {
				return uerr
			}
			prior["replayed"] = true
			receipt = prior
			s.auditTx(ctx, tx, p.WorkspaceID, p.EnvironmentID, PrincipalKey(p), "genui.intent.submit", intent.ResourceID, "replayed",
				map[string]any{"operation": intent.Operation, "intent_id": intent.IntentID})
			return nil
		}
		if !errors.Is(err, sql.ErrNoRows) {
			return err
		}
		now := s.now()
		if spec.Risky {
			if confirmationID == "" {
				return &ports.Error{Code: "precondition_failed", HTTPStatus: 412,
					Message: "risk action requires an explicit confirmation bound to this intent"}
			}
			var (
				ckey     string
				cintent  string
				cexpires string
				cused    int
			)
			err := tx.QueryRowContext(ctx, `
				SELECT principal_key, intent_id, expires_at, used FROM genui_confirmation
				 WHERE id=? AND workspace_id=? AND environment_id=?`,
				confirmationID, p.WorkspaceID, p.EnvironmentID).Scan(&ckey, &cintent, &cexpires, &cused)
			if errors.Is(err, sql.ErrNoRows) {
				return &ports.Error{Code: "precondition_failed", HTTPStatus: 412, Message: "confirmation not found"}
			}
			if err != nil {
				return err
			}
			if ckey != PrincipalKey(p) || cintent != intent.IntentID {
				return &ports.Error{Code: "precondition_failed", HTTPStatus: 412, Message: "confirmation is bound to a different principal or intent"}
			}
			if cused != 0 {
				return &ports.Error{Code: "precondition_failed", HTTPStatus: 412, Message: "confirmation was already consumed"}
			}
			exp, perr := time.Parse(time.RFC3339, cexpires)
			if perr != nil || !now.Before(exp) {
				return &ports.Error{Code: "precondition_failed", HTTPStatus: 412, Message: "confirmation has expired"}
			}
			res, err := tx.ExecContext(ctx, `UPDATE genui_confirmation SET used=1 WHERE id=? AND used=0`, confirmationID)
			if err != nil {
				return err
			}
			if n, _ := res.RowsAffected(); n != 1 {
				return &ports.Error{Code: "precondition_failed", HTTPStatus: 412, Message: "confirmation was already consumed"}
			}
		}
		rec, err := s.applyOperation(ctx, tx, p, spec, intent, args, now)
		if err != nil {
			return err
		}
		raw, err := json.Marshal(rec)
		if err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `
			INSERT INTO genui_intent(workspace_id, environment_id, intent_id, operation, resource_id, expected_version, canonical_args, principal_key, receipt_json, created_at)
			VALUES (?,?,?,?,?,?,?,?,?,?)`,
			p.WorkspaceID, p.EnvironmentID, intent.IntentID, intent.Operation, intent.ResourceID, intent.ExpectedVersion,
			intent.CanonicalArgs, PrincipalKey(p), string(raw), nowRFC(now)); err != nil {
			return err
		}
		receipt = rec
		detail := map[string]any{"operation": intent.Operation, "intent_id": intent.IntentID, "outcome": rec["outcome"]}
		if d, ok := rec["decision"].(string); ok {
			detail["decision"] = d
		}
		s.auditTx(ctx, tx, p.WorkspaceID, p.EnvironmentID, PrincipalKey(p), "genui.intent.submit", intent.ResourceID, fmt.Sprint(rec["outcome"]), detail)
		if intent.Operation == "approval.decide" {
			decision, _ := rec["decision"].(string)
			s.auditTx(ctx, tx, p.WorkspaceID, p.EnvironmentID, PrincipalKey(p), "approval.decide", intent.ResourceID, decision,
				map[string]any{"intent_id": intent.IntentID, "by": "human", "version": rec["resource"]})
		}
		return nil
	})
	if err != nil {
		s.auditReject(ctx, p, "genui.intent.submit", resourceID, err)
		return nil, err
	}
	return receipt, nil
}

func (s *Service) applyOperation(ctx context.Context, tx *sql.Tx, p ports.Principal, spec ActionSpec, intent Intent, args map[string]any, now time.Time) (map[string]any, error) {
	switch intent.Operation {
	case "approval.decide":
		return s.applyApprovalDecide(ctx, tx, p, intent, args, now)
	default:
		return nil, validationFailed("operation "+intent.Operation+" has no executor", "/operation")
	}
}

func (s *Service) applyApprovalDecide(ctx context.Context, tx *sql.Tx, p ports.Principal, intent Intent, args map[string]any, now time.Time) (map[string]any, error) {
	approvalID, _ := args["approval_id"].(string)
	decision, _ := args["decision"].(string)
	if approvalID != intent.ResourceID {
		return nil, validationFailed("args.approval_id must match resource_id", "/args/approval_id")
	}
	var (
		ws, eid, status, decidedBy string
		version                    int64
		decidedAt                  sql.NullString
		expiresAt, createdAt       string
	)
	err := tx.QueryRowContext(ctx, `
		SELECT workspace_id, environment_id, status, COALESCE(version,0), COALESCE(decided_by,''), decided_at, expires_at, created_at
		  FROM approval WHERE id=?`, approvalID).Scan(&ws, &eid, &status, &version, &decidedBy, &decidedAt, &expiresAt, &createdAt)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ports.ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	if ws != p.WorkspaceID || eid != p.EnvironmentID {
		return nil, ports.ErrNotFound
	}
	if status != "pending" {
		return nil, &ports.Error{Code: "precondition_failed", HTTPStatus: 412,
			Message: fmt.Sprintf("approval %s is already %s (version %d)", approvalID, status, version)}
	}
	if intent.ExpectedVersion != version {
		return nil, &ports.Error{Code: "precondition_failed", HTTPStatus: 412,
			Message: fmt.Sprintf("stale_version: approval %s is at version %d", approvalID, version)}
	}
	next := "approved"
	if decision == "deny" {
		next = "denied"
	}
	decidedAtRFC := nowRFC(now)
	res, err := tx.ExecContext(ctx, `
		UPDATE approval SET status=?, decided_by='human', decided_at=?, version=version+1, decision_key=?
		 WHERE id=? AND status='pending' AND version=?`,
		next, decidedAtRFC, intent.IntentID, approvalID, version)
	if err != nil {
		return nil, err
	}
	if n, _ := res.RowsAffected(); n != 1 {
		return nil, &ports.Error{Code: "precondition_failed", HTTPStatus: 412,
			Message: fmt.Sprintf("approval %s changed concurrently", approvalID)}
	}
	return map[string]any{
		"intent_id":    intent.IntentID,
		"operation":    intent.Operation,
		"resource_id":  approvalID,
		"outcome":      "decided",
		"decision":     next,
		"decision_key": intent.IntentID,
		"resource": map[string]any{
			"id":         approvalID,
			"status":     next,
			"version":    version + 1,
			"decided_by": "human",
			"decided_at": decidedAtRFC,
		},
		"replayed": false,
	}, nil
}
