package genui

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"errors"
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

func appViewNotFound() *ports.Error {
	return &ports.Error{Code: "not_found", Message: "app view not available", HTTPStatus: 404}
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

type appViewTicket struct {
	RowID         string
	WorkspaceID   string
	EnvironmentID string
	PrincipalKey  string
	CallID        string
	ResultVersion int64
	ExpiresAt     string
	Uses          int
}

func (s *Service) loadAppTicket(ctx context.Context, hash string) (*appViewTicket, error) {
	t := &appViewTicket{}
	err := s.db.QueryRowContext(ctx, `
		SELECT id, workspace_id, environment_id, principal_key, call_id, result_version, expires_at, uses
		  FROM genui_app_ticket WHERE ticket_hash=?`, hash).Scan(
		&t.RowID, &t.WorkspaceID, &t.EnvironmentID, &t.PrincipalKey, &t.CallID, &t.ResultVersion, &t.ExpiresAt, &t.Uses)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return t, nil
}

// auditAppReject writes a tenant-scoped rejection row outside any transaction
// (so it is never rolled back) with the ticket/call id and the rejection
// reason preserved for reconciliation.
func (s *Service) auditAppReject(ctx context.Context, t *appViewTicket, reason string) {
	ws, eid, pk, resource := "", "", "", "unknown"
	detail := map[string]any{"reason": reason}
	if t != nil {
		ws, eid, pk, resource = t.WorkspaceID, t.EnvironmentID, t.PrincipalKey, t.CallID
		detail["ticket_id"] = t.RowID
		detail["result_version"] = t.ResultVersion
	}
	s.audit(ctx, ws, eid, pk, "genui.app.view", resource, "rejected", detail)
}

// inspectAppView validates a ticket and loads the bound result without
// consuming the ticket. On rejection it returns the reason for auditing.
func (s *Service) inspectAppView(ctx context.Context, ticket string) (t *appViewTicket, html, mime, reason string, err error) {
	if ticket == "" {
		return nil, "", "", "unknown_ticket", appViewNotFound()
	}
	t, err = s.loadAppTicket(ctx, hashTicket(ticket))
	if err != nil {
		return nil, "", "", "", err
	}
	if t == nil {
		return nil, "", "", "unknown_ticket", appViewNotFound()
	}
	exp, perr := time.Parse(time.RFC3339, t.ExpiresAt)
	if t.Uses != 0 || perr != nil || !s.now().Before(exp) {
		return t, "", "", "used_or_expired", appViewNotFound()
	}
	var (
		htmlRaw    sql.NullString
		appRef     sql.NullString
		curVersion int64
	)
	qerr := s.db.QueryRowContext(ctx, `
		SELECT result_version, app_ref_json, app_html FROM genui_result
		 WHERE workspace_id=? AND environment_id=? AND call_id=?`,
		t.WorkspaceID, t.EnvironmentID, t.CallID).Scan(&curVersion, &appRef, &htmlRaw)
	if errors.Is(qerr, sql.ErrNoRows) || !htmlRaw.Valid || htmlRaw.String == "" || !appRef.Valid || curVersion != t.ResultVersion {
		return t, "", "", "result_changed_or_missing", appViewNotFound()
	}
	if qerr != nil {
		return t, "", "", "", qerr
	}
	var ref AppRef
	_ = jsonUnmarshal(appRef.String, &ref)
	mime = ref.MimeType
	if mime == "" {
		mime = "text/html"
	}
	return t, htmlRaw.String, mime, "", nil
}

// PeekAppView validates a ticket and returns the app view metadata without
// consuming it (used for HEAD probes so they never burn a one-time ticket).
func (s *Service) PeekAppView(ctx context.Context, ticket string) (map[string]any, error) {
	t, html, mime, reason, err := s.inspectAppView(ctx, ticket)
	if err != nil {
		s.auditAppReject(ctx, t, reason)
		return nil, err
	}
	return map[string]any{"html": html, "mime_type": mime, "call_id": t.CallID, "result_version": t.ResultVersion}, nil
}

// ServeAppView consumes a one-time app ticket and returns the stored HTML
// resource. Unknown, used, expired, cross-scope or version-mismatched tickets
// all fail closed with 404 and each rejection is written to the tenant-scoped
// audit log outside the transaction (so rollback can never drop it).
func (s *Service) ServeAppView(ctx context.Context, ticket string) (map[string]any, error) {
	t, html, mime, reason, err := s.inspectAppView(ctx, ticket)
	if err != nil {
		s.auditAppReject(ctx, t, reason)
		return nil, err
	}
	consumed := false
	err = s.db.Do(ctx, func(tx *sql.Tx) error {
		res, uerr := tx.ExecContext(ctx, `UPDATE genui_app_ticket SET uses=1 WHERE id=? AND uses=0`, t.RowID)
		if uerr != nil {
			return uerr
		}
		if n, _ := res.RowsAffected(); n != 1 {
			return appViewNotFound()
		}
		consumed = true
		s.auditTx(ctx, tx, t.WorkspaceID, t.EnvironmentID, t.PrincipalKey, "genui.app.view", t.CallID, "served",
			map[string]any{"result_version": t.ResultVersion, "ticket_id": t.RowID, "mime_type": mime})
		return nil
	})
	if err != nil {
		if !consumed {
			s.auditAppReject(ctx, t, "used_or_expired")
		}
		return nil, err
	}
	return map[string]any{
		"html":           html,
		"mime_type":      mime,
		"call_id":        t.CallID,
		"result_version": t.ResultVersion,
	}, nil
}
