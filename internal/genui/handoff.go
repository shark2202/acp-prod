package genui

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"time"

	"acpprod/internal/ports"
)

const (
	handoffDefaultTTL = 2 * time.Minute
	handoffMaxTTL     = 5 * time.Minute
)

func (s *Service) trustedHost(host string) bool {
	for _, h := range s.hosts {
		if h == host {
			return true
		}
	}
	return false
}

func (s *Service) currentEpoch(ctx context.Context, tx *sql.Tx, ws, eid, principalKey, sessionID string) (int64, error) {
	var epoch int64
	err := tx.QueryRowContext(ctx, `
		SELECT epoch FROM genui_scope_epoch
		 WHERE workspace_id=? AND environment_id=? AND principal_key=? AND session_id=?`,
		ws, eid, principalKey, sessionID).Scan(&epoch)
	if errors.Is(err, sql.ErrNoRows) {
		return 0, nil
	}
	return epoch, err
}

// SwitchEpoch advances the scope epoch for one session, invalidating every
// outstanding handoff ticket issued in the previous epoch.
func (s *Service) SwitchEpoch(ctx context.Context, p ports.Principal, sessionID string) (map[string]any, error) {
	if sessionID == "" {
		sessionID = p.SessionID
	}
	if sessionID == "" {
		return nil, validationFailed("session_id is required", "/session_id")
	}
	var epoch int64
	err := s.db.Do(ctx, func(tx *sql.Tx) error {
		if _, err := tx.ExecContext(ctx, `
			INSERT INTO genui_scope_epoch(workspace_id, environment_id, principal_key, session_id, epoch)
			VALUES (?,?,?,?,1)
			ON CONFLICT(workspace_id, environment_id, principal_key, session_id) DO UPDATE SET epoch = epoch + 1`,
			p.WorkspaceID, p.EnvironmentID, PrincipalKey(p), sessionID); err != nil {
			return err
		}
		return tx.QueryRowContext(ctx, `
			SELECT epoch FROM genui_scope_epoch WHERE workspace_id=? AND environment_id=? AND principal_key=? AND session_id=?`,
			p.WorkspaceID, p.EnvironmentID, PrincipalKey(p), sessionID).Scan(&epoch)
	})
	if err != nil {
		return nil, err
	}
	return map[string]any{"session_id": sessionID, "epoch": epoch}, nil
}

// IssueHandoff records a one-time ticket bound to the scope, call id, result
// version, target host and a short expiry. Issuing never changes an approval
// or re-invokes a tool.
func (s *Service) IssueHandoff(ctx context.Context, p ports.Principal, body map[string]any) (map[string]any, error) {
	sessionID, _ := body["session_id"].(string)
	callID, _ := body["call_id"].(string)
	host, _ := body["host"].(string)
	resultVersion, _ := asInt(body["result_version"])
	if sessionID == "" || callID == "" {
		return nil, validationFailed("session_id and call_id are required", "/call_id")
	}
	if !s.trustedHost(host) {
		return nil, validationFailed("host "+host+" is not a configured trusted entry", "/host")
	}
	if s.authz != nil {
		if err := s.authz.Authorize(ctx, p, ports.Action{Name: "sessions:read"},
			ports.ResourceRef{WorkspaceID: p.WorkspaceID, EnvironmentID: p.EnvironmentID, Kind: "session", Key: sessionID}); err != nil {
			return nil, err
		}
	}
	var exists int
	if err := s.db.QueryRowContext(ctx, `
		SELECT COUNT(*) FROM agent_session WHERE id=? AND workspace_id=? AND environment_id=?`,
		sessionID, p.WorkspaceID, p.EnvironmentID).Scan(&exists); err != nil {
		return nil, err
	}
	if exists == 0 {
		return nil, ports.ErrNotFound
	}
	ttl := handoffDefaultTTL
	if n, ok := asInt(body["ttl_seconds"]); ok && n > 0 {
		ttl = time.Duration(n) * time.Second
	}
	if ttl > handoffMaxTTL {
		ttl = handoffMaxTTL
	}
	storedVersion, found, err := s.lookupResultVersion(ctx, p.WorkspaceID, p.EnvironmentID, callID)
	if err != nil {
		return nil, err
	}
	if !found {
		return nil, &ports.Error{Code: "not_found", Message: "result " + callID + " is not registered", HTTPStatus: 404}
	}
	if resultVersion == 0 {
		resultVersion = storedVersion
	}
	if resultVersion != storedVersion {
		return nil, &ports.Error{Code: "precondition_failed", Message: fmt.Sprintf("result %s is at version %d, not %d", callID, storedVersion, resultVersion), HTTPStatus: 412}
	}
	now := s.now()
	expires := now.Add(ttl)
	id := newID("ht_")
	var epoch int64
	err = s.db.Do(ctx, func(tx *sql.Tx) error {
		var err error
		epoch, err = s.currentEpoch(ctx, tx, p.WorkspaceID, p.EnvironmentID, PrincipalKey(p), sessionID)
		if err != nil {
			return err
		}
		_, err = tx.ExecContext(ctx, `
			INSERT INTO genui_handoff_ticket(id, workspace_id, environment_id, principal_key, session_id, epoch, call_id, result_version, host, expires_at, uses, issued_for, revoked, created_at)
			VALUES (?,?,?,?,?,?,?,?,?,?,0,?,0,?)`,
			id, p.WorkspaceID, p.EnvironmentID, PrincipalKey(p), sessionID, epoch, callID, resultVersion, host, nowRFC(expires), epoch, nowRFC(now))
		return err
	})
	if err != nil {
		return nil, err
	}
	s.audit(ctx, p.WorkspaceID, p.EnvironmentID, PrincipalKey(p), "genui.handoff.issue", callID, "issued",
		map[string]any{"ticket_id": id, "session_id": sessionID, "host": host, "result_version": resultVersion, "epoch": epoch})
	return map[string]any{
		"ticket_id":      id,
		"session_id":     sessionID,
		"call_id":        callID,
		"result_version": resultVersion,
		"host":           host,
		"epoch":          epoch,
		"expires_at":     nowRFC(expires),
		"redeem_path":    "/v1/genui/handoff/tickets/" + id + "/redeem",
	}, nil
}

type ticketRow struct {
	ID            string
	WorkspaceID   string
	EnvironmentID string
	PrincipalKey  string
	SessionID     string
	Epoch         int64
	CallID        string
	ResultVersion int64
	Host          string
	ExpiresAt     time.Time
	Uses          int
	IssuedFor     int64
	Revoked       int
}

func scanTicket(row *sql.Row) (*ticketRow, error) {
	var (
		t       ticketRow
		expires string
	)
	err := row.Scan(&t.ID, &t.WorkspaceID, &t.EnvironmentID, &t.PrincipalKey, &t.SessionID, &t.Epoch,
		&t.CallID, &t.ResultVersion, &t.Host, &expires, &t.Uses, &t.IssuedFor, &t.Revoked)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	t.ExpiresAt, _ = time.Parse(time.RFC3339, expires)
	return &t, nil
}

// RedeemHandoff atomically validates and consumes a ticket. It only re-reads
// the already-authorized result reference: no business action, no approval, no
// tool re-invocation.
func (s *Service) RedeemHandoff(ctx context.Context, p ports.Principal, ticketID string, body map[string]any) (map[string]any, error) {
	if ticketID == "" {
		return nil, validationFailed("ticket id is required", "/id")
	}
	if s.authz != nil {
		if err := s.authz.Authorize(ctx, p, ports.Action{Name: "sessions:read"},
			ports.ResourceRef{WorkspaceID: p.WorkspaceID, EnvironmentID: p.EnvironmentID, Kind: "handoff_ticket", Key: ticketID}); err != nil {
			return nil, err
		}
	}
	now := s.now()
	var out map[string]any
	err := s.db.Do(ctx, func(tx *sql.Tx) error {
		t, err := scanTicket(tx.QueryRowContext(ctx, `
			SELECT id, workspace_id, environment_id, principal_key, session_id, epoch, call_id, result_version, host, expires_at, uses, issued_for, revoked
			  FROM genui_handoff_ticket WHERE id=?`, ticketID))
		if err != nil {
			return err
		}
		if t == nil || t.WorkspaceID != p.WorkspaceID || t.EnvironmentID != p.EnvironmentID {
			return &ports.Error{Code: "not_found", Message: "ticket " + ticketID, HTTPStatus: 404}
		}
		if t.PrincipalKey != PrincipalKey(p) {
			return &ports.Error{Code: "forbidden", Message: "ticket belongs to a different account scope", HTTPStatus: 403}
		}
		if t.Revoked != 0 {
			return &ports.Error{Code: "precondition_failed", Message: "ticket was cancelled", HTTPStatus: 412}
		}
		if t.Uses != 0 {
			return &ports.Error{Code: "precondition_failed", Message: "ticket was already redeemed", HTTPStatus: 412}
		}
		if !now.Before(t.ExpiresAt) {
			return &ports.Error{Code: "precondition_failed", Message: "ticket expired", HTTPStatus: 412}
		}
		if curSession, _ := body["session_id"].(string); curSession != "" && curSession != t.SessionID {
			return &ports.Error{Code: "precondition_failed", Message: "session switched; ticket is bound to another session", HTTPStatus: 412}
		}
		if host, _ := body["host"].(string); host != "" && host != t.Host {
			return &ports.Error{Code: "precondition_failed", Message: "host mismatch; ticket is bound to " + t.Host, HTTPStatus: 412}
		}
		current, err := s.currentEpoch(ctx, tx, p.WorkspaceID, p.EnvironmentID, t.PrincipalKey, t.SessionID)
		if err != nil {
			return err
		}
		if t.IssuedFor != current || t.Epoch != current {
			return &ports.Error{Code: "precondition_failed", Message: fmt.Sprintf("ticket epoch %d is stale (current %d)", t.IssuedFor, current), HTTPStatus: 412}
		}
		result, rerr := s.readResultTx(ctx, tx, p.WorkspaceID, p.EnvironmentID, t.CallID)
		if rerr != nil {
			return rerr
		}
		if cur, _ := asInt(result["result_version"]); cur != t.ResultVersion {
			return &ports.Error{Code: "precondition_failed", Message: fmt.Sprintf("result version changed: ticket is bound to v%d, current v%d", t.ResultVersion, cur), HTTPStatus: 412}
		}
		res, err := tx.ExecContext(ctx, `UPDATE genui_handoff_ticket SET uses=1 WHERE id=? AND uses=0 AND revoked=0`, ticketID)
		if err != nil {
			return err
		}
		if n, _ := res.RowsAffected(); n != 1 {
			return &ports.Error{Code: "precondition_failed", Message: "ticket was already consumed", HTTPStatus: 412}
		}
		out = map[string]any{
			"ticket_id":      t.ID,
			"session_id":     t.SessionID,
			"call_id":        t.CallID,
			"result_version": t.ResultVersion,
			"host":           t.Host,
			"redeemed_at":    nowRFC(now),
			"mount": map[string]any{
				"mode":           "result_only",
				"call_id":        t.CallID,
				"result_version": t.ResultVersion,
			},
			"result":            result,
			"read_only":         true,
			"implicit_approval": false,
			"tool_reinvoked":    false,
		}
		s.auditTx(ctx, tx, p.WorkspaceID, p.EnvironmentID, PrincipalKey(p), "genui.handoff.redeem", t.CallID, "redeemed",
			map[string]any{"ticket_id": t.ID, "session_id": t.SessionID, "host": t.Host, "result_version": t.ResultVersion})
		return nil
	})
	if err != nil {
		s.auditReject(ctx, p, "genui.handoff.redeem", ticketID, err)
		return nil, err
	}
	return out, nil
}

// RevokeHandoff cancels a ticket before redemption.
func (s *Service) RevokeHandoff(ctx context.Context, p ports.Principal, ticketID string) (map[string]any, error) {
	if ticketID == "" {
		return nil, validationFailed("ticket id is required", "/id")
	}
	res, err := s.db.ExecContext(ctx, `
		UPDATE genui_handoff_ticket SET revoked=1
		 WHERE id=? AND workspace_id=? AND environment_id=? AND principal_key=? AND uses=0`,
		ticketID, p.WorkspaceID, p.EnvironmentID, PrincipalKey(p))
	if err != nil {
		return nil, err
	}
	if n, _ := res.RowsAffected(); n != 1 {
		err := &ports.Error{Code: "precondition_failed", Message: "ticket cannot be cancelled (unknown, foreign or already redeemed)", HTTPStatus: 412}
		s.auditReject(ctx, p, "genui.handoff.revoke", ticketID, err)
		return nil, err
	}
	s.audit(ctx, p.WorkspaceID, p.EnvironmentID, PrincipalKey(p), "genui.handoff.revoke", ticketID, "revoked", nil)
	return map[string]any{"ticket_id": ticketID, "revoked": true}, nil
}
