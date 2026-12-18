package genui

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"errors"
	"fmt"
	"time"

	"acpprod/internal/ports"
)

const (
	appTicketDefaultTTL = 60 * time.Second
	appTicketMaxTTL     = 120 * time.Second
)

func hashTicket(ticket string) string {
	sum := sha256.Sum256([]byte(ticket))
	return hex.EncodeToString(sum[:])
}

// IssueAppTicket creates a one-time, short-lived load entry for a third-party
// MCP App view. The sandboxed iframe loads /app-view/<ticket> without the
// parent bearer token: the ticket only grants reading this single authorized
// result's HTML once, and it never widens any API authorization.
func (s *Service) IssueAppTicket(ctx context.Context, p ports.Principal, callID string, body map[string]any) (map[string]any, error) {
	if callID == "" {
		return nil, invalidRequest("call_id is required", "/call_id")
	}
	if s.authz != nil {
		if err := s.authz.Authorize(ctx, p, ports.Action{Name: "genui:read"},
			ports.ResourceRef{WorkspaceID: p.WorkspaceID, EnvironmentID: p.EnvironmentID, Kind: "result", Key: callID}); err != nil {
			return nil, err
		}
	}
	var (
		version int64
		appRef  sql.NullString
		appHTML sql.NullString
	)
	err := s.db.QueryRowContext(ctx, `
		SELECT result_version, app_ref_json, app_html FROM genui_result
		 WHERE workspace_id=? AND environment_id=? AND call_id=?`,
		p.WorkspaceID, p.EnvironmentID, callID).Scan(&version, &appRef, &appHTML)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, &ports.Error{Code: "not_found", Message: "result " + callID, HTTPStatus: 404}
	}
	if err != nil {
		return nil, err
	}
	if !appRef.Valid || !appHTML.Valid || appHTML.String == "" {
		return nil, &ports.Error{Code: "not_found", Message: "result " + callID + " has no app resource", HTTPStatus: 404}
	}
	ttl := appTicketDefaultTTL
	if n, ok := asInt(body["ttl_seconds"]); ok && n > 0 {
		ttl = time.Duration(n) * time.Second
	}
	if ttl > appTicketMaxTTL {
		ttl = appTicketMaxTTL
	}
	now := s.now()
	expires := now.Add(ttl)
	ticket := newID("avt_") + newID("")
	hash := hashTicket(ticket)
	if _, err := s.db.ExecContext(ctx, `
		INSERT INTO genui_app_ticket(id, ticket_hash, workspace_id, environment_id, principal_key, call_id, result_version, expires_at, uses, created_at)
		VALUES (?,?,?,?,?,?,?,?,0,?)`,
		newID("avs_"), hash, p.WorkspaceID, p.EnvironmentID, PrincipalKey(p), callID, version, nowRFC(expires), nowRFC(now)); err != nil {
		return nil, err
	}
	s.audit(ctx, p.WorkspaceID, p.EnvironmentID, PrincipalKey(p), "genui.app.ticket", callID, "issued",
		map[string]any{"result_version": version, "expires_at": nowRFC(expires)})
	return map[string]any{
		"ticket":         ticket,
		"path":           "/app-view/" + ticket,
		"call_id":        callID,
		"result_version": version,
		"expires_at":     nowRFC(expires),
		"one_time":       true,
	}, nil
}

// ServeAppView consumes a one-time app ticket and returns the stored HTML
// resource. Unknown, used, expired, cross-scope or version-mismatched tickets
// all fail closed with 404 and are audited for reconciliation.
func (s *Service) ServeAppView(ctx context.Context, ticket string) (map[string]any, error) {
	if ticket == "" {
		return nil, &ports.Error{Code: "not_found", Message: "app view not available", HTTPStatus: 404}
	}
	hash := hashTicket(ticket)
	now := s.now()
	var out map[string]any
	err := s.db.Do(ctx, func(tx *sql.Tx) error {
		var (
			ws, eid, principalKey, callID, expires string
			resultVersion                          int64
			uses                                   int
		)
		err := tx.QueryRowContext(ctx, `
			SELECT workspace_id, environment_id, principal_key, call_id, result_version, expires_at, uses
			  FROM genui_app_ticket WHERE ticket_hash=?`, hash).Scan(&ws, &eid, &principalKey, &callID, &resultVersion, &expires, &uses)
		if errors.Is(err, sql.ErrNoRows) {
			return &ports.Error{Code: "not_found", Message: "app view not available", HTTPStatus: 404}
		}
		if err != nil {
			return err
		}
		exp, perr := time.Parse(time.RFC3339, expires)
		if uses != 0 || perr != nil || !now.Before(exp) {
			s.auditTx(ctx, tx, ws, eid, principalKey, "genui.app.view", callID, "rejected",
				map[string]any{"reason": "used_or_expired"})
			return &ports.Error{Code: "not_found", Message: "app view not available", HTTPStatus: 404}
		}
		var (
			html       sql.NullString
			appRef     sql.NullString
			curVersion int64
		)
		err = tx.QueryRowContext(ctx, `
			SELECT result_version, app_ref_json, app_html FROM genui_result
			 WHERE workspace_id=? AND environment_id=? AND call_id=?`,
			ws, eid, callID).Scan(&curVersion, &appRef, &html)
		if errors.Is(err, sql.ErrNoRows) || !html.Valid || html.String == "" || !appRef.Valid || curVersion != resultVersion {
			s.auditTx(ctx, tx, ws, eid, principalKey, "genui.app.view", callID, "rejected",
				map[string]any{"reason": "result_changed_or_missing"})
			return &ports.Error{Code: "not_found", Message: "app view not available", HTTPStatus: 404}
		}
		if err != nil {
			return err
		}
		res, err := tx.ExecContext(ctx, `UPDATE genui_app_ticket SET uses=1 WHERE ticket_hash=? AND uses=0`, hash)
		if err != nil {
			return err
		}
		if n, _ := res.RowsAffected(); n != 1 {
			return &ports.Error{Code: "not_found", Message: "app view not available", HTTPStatus: 404}
		}
		var ref AppRef
		_ = jsonUnmarshal(appRef.String, &ref)
		mime := ref.MimeType
		if mime == "" {
			mime = "text/html"
		}
		s.auditTx(ctx, tx, ws, eid, principalKey, "genui.app.view", callID, "served",
			map[string]any{"result_version": curVersion, "app_id": ref.AppID, "app_version": ref.Version})
		out = map[string]any{
			"html":           html.String,
			"mime_type":      mime,
			"call_id":        callID,
			"result_version": curVersion,
		}
		return nil
	})
	if err != nil {
		s.audit(ctx, "", "", "", "genui.app.view", "unknown", "rejected", map[string]any{"reason": fmt.Sprint(err)})
		return nil, err
	}
	return out, nil
}
