package genui

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"

	"acpprod/internal/ports"
)

func auditDetail(detail map[string]any) any {
	if len(detail) == 0 {
		return nil
	}
	raw, err := json.Marshal(detail)
	if err != nil {
		return nil
	}
	return string(raw)
}

// auditTx appends one GenUI audit row inside the caller's transaction so the
// business write and its audit record commit atomically.
func (s *Service) auditTx(ctx context.Context, tx *sql.Tx, ws, eid, actor, action, resource, result string, detail map[string]any) {
	_, _ = tx.ExecContext(ctx, `
		INSERT INTO audit_log (id, workspace_id, environment_id, surface, actor, action, resource, result, detail, created_at)
		VALUES (?,?,?,?,?,?,?,?,?,?)`,
		newID("aud_"), ws, eid, "genui", actor, action, resource, result, auditDetail(detail), nowRFC(s.now()))
}

// audit appends one GenUI audit row outside a transaction (best effort: a
// failed audit insert must not hide the original outcome).
func (s *Service) audit(ctx context.Context, ws, eid, actor, action, resource, result string, detail map[string]any) {
	_, _ = s.db.ExecContext(ctx, `
		INSERT INTO audit_log (id, workspace_id, environment_id, surface, actor, action, resource, result, detail, created_at)
		VALUES (?,?,?,?,?,?,?,?,?,?)`,
		newID("aud_"), ws, eid, "genui", actor, action, resource, result, auditDetail(detail), nowRFC(s.now()))
}

func (s *Service) auditReject(ctx context.Context, p ports.Principal, action, resource string, err error) {
	if err == nil {
		return
	}
	result := "rejected"
	detail := map[string]any{}
	var pe *ports.Error
	if errors.As(err, &pe) {
		result = pe.Code
		detail["message"] = pe.Message
	} else {
		detail["message"] = err.Error()
	}
	s.audit(ctx, p.WorkspaceID, p.EnvironmentID, PrincipalKey(p), action, resource, result, detail)
}
