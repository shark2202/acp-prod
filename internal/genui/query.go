package genui

import (
	"context"
	"database/sql"
	"hash/fnv"

	"acpprod/internal/ports"
)

// Query executes one registered read-only binding and returns a versioned
// snapshot. It never writes and never calls a model. Callers on the access
// plane must use QueryFor so the binding's required scope is enforced.
func (s *Service) Query(ctx context.Context, env ports.EnvScope, body map[string]any) (map[string]any, error) {
	return s.queryEnv(ctx, env, body)
}

// QueryFor executes a registered query after checking the caller's scope
// against the query's required scope (e.g. escalations.* needs
// supervision:read). A missing scope is rejected with 403 insufficient_scope;
// a raw query name can never bypass the per-symbol scope enforced at import.
func (s *Service) QueryFor(ctx context.Context, p ports.Principal, body map[string]any) (map[string]any, error) {
	name, _ := body["query"].(string)
	spec, ok := s.reg.Query(name)
	if !ok {
		return nil, invalidRequest("unknown query "+name, "/query")
	}
	if spec.Scope != "" && !hasScope(p.Scopes, spec.Scope) {
		return nil, &ports.Error{Code: "insufficient_scope", Message: "missing scope " + spec.Scope + " for query " + name, HTTPStatus: 403}
	}
	return s.queryEnv(ctx, ports.EnvScope{WorkspaceID: p.WorkspaceID, EnvironmentID: p.EnvironmentID}, body)
}

func (s *Service) queryEnv(ctx context.Context, env ports.EnvScope, body map[string]any) (map[string]any, error) {
	name, _ := body["query"].(string)
	spec, ok := s.reg.Query(name)
	if !ok {
		return nil, invalidRequest("unknown query "+name, "/query")
	}
	args, _ := body["args"].(map[string]any)
	if args == nil {
		args = map[string]any{}
	}
	if errs := validateFields(args, spec.Args, "/args"); len(errs) > 0 {
		return nil, fieldErrorsToPortError(errs)
	}
	limit := 50
	if n, ok := asInt(args["limit"]); ok && n > 0 {
		limit = int(n)
	}
	var (
		structured map[string]any
		err        error
	)
	switch name {
	case "sessions.page":
		structured, err = s.querySessions(ctx, env, limit)
	case "approvals.pendingCount":
		structured, err = s.queryCount(ctx, env, `SELECT COUNT(*) FROM approval WHERE workspace_id=? AND environment_id=? AND status='pending'`, spec.Unit)
	case "approvals.pending":
		structured, err = s.queryApprovals(ctx, env, limit)
	case "escalations.open":
		structured, err = s.queryEscalations(ctx, env, limit)
	case "escalations.openCount":
		structured, err = s.queryCount(ctx, env, `SELECT COUNT(*) FROM escalation WHERE workspace_id=? AND environment_id=? AND status='open'`, spec.Unit)
	case "turns.failedCount":
		structured, err = s.queryCount(ctx, env, `SELECT COUNT(*) FROM turn WHERE workspace_id=? AND environment_id=? AND status='failed'`, spec.Unit)
	case "turns.failed":
		structured, err = s.queryFailedTurns(ctx, env, limit)
	case "turns.recent":
		sid, _ := args["session_id"].(string)
		structured, err = s.queryRecentTurns(ctx, env, sid, limit)
	case "agents.list":
		structured, err = s.queryAgents(ctx, env, limit)
	default:
		return nil, validationFailed("query "+name+" has no executor", "/query")
	}
	if err != nil {
		return nil, err
	}
	canon := CanonicalJSON(structured)
	h := fnv.New64a()
	_, _ = h.Write([]byte(name + "|" + canon))
	version := int64(h.Sum64() & 0x7fffffffffffffff)
	out := map[string]any{
		"query":          name,
		"result_version": version,
		"cursor":         version,
		"structured":     structured,
		"fields":         spec.Fields,
	}
	if gen, ok := body["generation"]; ok {
		out["generation"] = gen
	}
	return out, nil
}

func (s *Service) queryCount(ctx context.Context, env ports.EnvScope, q, unit string) (map[string]any, error) {
	var n int64
	if err := s.db.QueryRowContext(ctx, q, env.WorkspaceID, env.EnvironmentID).Scan(&n); err != nil {
		return nil, err
	}
	return map[string]any{"value": n, "unit": unit}, nil
}

func rowsToMaps(rows *sql.Rows) ([]map[string]any, error) {
	defer rows.Close()
	cols, err := rows.Columns()
	if err != nil {
		return nil, err
	}
	out := []map[string]any{}
	for rows.Next() {
		vals := make([]any, len(cols))
		ptrs := make([]any, len(cols))
		for i := range vals {
			ptrs[i] = &vals[i]
		}
		if err := rows.Scan(ptrs...); err != nil {
			return nil, err
		}
		m := map[string]any{}
		for i, c := range cols {
			if b, ok := vals[i].([]byte); ok {
				m[c] = string(b)
			} else {
				m[c] = vals[i]
			}
		}
		out = append(out, m)
	}
	return out, rows.Err()
}

func (s *Service) querySessions(ctx context.Context, env ports.EnvScope, limit int) (map[string]any, error) {
	rows, err := s.db.QueryContext(ctx, `
		SELECT id, status, COALESCE(agent_id,''), COALESCE(name,''), updated_at
		  FROM agent_session WHERE workspace_id=? AND environment_id=?
		 ORDER BY updated_at DESC, id ASC LIMIT ?`, env.WorkspaceID, env.EnvironmentID, limit)
	if err != nil {
		return nil, err
	}
	items, err := rowsToMaps(rows)
	if err != nil {
		return nil, err
	}
	return map[string]any{"items": items, "count": len(items)}, nil
}

func (s *Service) queryApprovals(ctx context.Context, env ports.EnvScope, limit int) (map[string]any, error) {
	rows, err := s.db.QueryContext(ctx, `
		SELECT id, session_id, kind, status, COALESCE(version,0) AS version, expires_at, created_at
		  FROM approval WHERE workspace_id=? AND environment_id=? AND status='pending'
		 ORDER BY created_at DESC, id ASC LIMIT ?`, env.WorkspaceID, env.EnvironmentID, limit)
	if err != nil {
		return nil, err
	}
	items, err := rowsToMaps(rows)
	if err != nil {
		return nil, err
	}
	return map[string]any{"items": items, "count": len(items)}, nil
}

func (s *Service) queryEscalations(ctx context.Context, env ports.EnvScope, limit int) (map[string]any, error) {
	rows, err := s.db.QueryContext(ctx, `
		SELECT id, session_id, kind, status, COALESCE(reason,'') AS reason, created_at
		  FROM escalation WHERE workspace_id=? AND environment_id=? AND status='open'
		 ORDER BY created_at DESC, id ASC LIMIT ?`, env.WorkspaceID, env.EnvironmentID, limit)
	if err != nil {
		return nil, err
	}
	items, err := rowsToMaps(rows)
	if err != nil {
		return nil, err
	}
	return map[string]any{"items": items, "count": len(items)}, nil
}

func (s *Service) queryFailedTurns(ctx context.Context, env ports.EnvScope, limit int) (map[string]any, error) {
	rows, err := s.db.QueryContext(ctx, `
		SELECT id, session_id, status, COALESCE(error,'') AS error, COALESCE(ended_at, queued_at) AS updated_at
		  FROM turn WHERE workspace_id=? AND environment_id=? AND status='failed'
		 ORDER BY queued_at DESC, id ASC LIMIT ?`, env.WorkspaceID, env.EnvironmentID, limit)
	if err != nil {
		return nil, err
	}
	items, err := rowsToMaps(rows)
	if err != nil {
		return nil, err
	}
	return map[string]any{"items": items, "count": len(items)}, nil
}

func (s *Service) queryRecentTurns(ctx context.Context, env ports.EnvScope, sessionID string, limit int) (map[string]any, error) {
	rows, err := s.db.QueryContext(ctx, `
		SELECT id, session_id, status, COALESCE(ended_at, started_at, queued_at) AS updated_at
		  FROM turn WHERE workspace_id=? AND environment_id=? AND session_id=?
		 ORDER BY queued_at DESC, id ASC LIMIT ?`, env.WorkspaceID, env.EnvironmentID, sessionID, limit)
	if err != nil {
		return nil, err
	}
	items, err := rowsToMaps(rows)
	if err != nil {
		return nil, err
	}
	return map[string]any{"items": items, "count": len(items)}, nil
}

func (s *Service) queryAgents(ctx context.Context, env ports.EnvScope, limit int) (map[string]any, error) {
	rows, err := s.db.QueryContext(ctx, `
		SELECT id, key, status FROM agent WHERE workspace_id=? AND environment_id=?
		 ORDER BY key ASC, id ASC LIMIT ?`, env.WorkspaceID, env.EnvironmentID, limit)
	if err != nil {
		return nil, err
	}
	items, err := rowsToMaps(rows)
	if err != nil {
		return nil, err
	}
	return map[string]any{"items": items, "count": len(items)}, nil
}
