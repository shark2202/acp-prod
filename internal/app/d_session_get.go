package app

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"net/http"
	"strconv"
	"strings"
	"time"

	"acpprod/internal/ports"
)

const sessionColumns = `id, key, agent_id, COALESCE(name,''), status, mode,
        COALESCE(wait_reason,''), COALESCE(workdir,''), COALESCE(permission_policy,''),
        supervision_enabled, COALESCE(metadata,''), COALESCE(usage,''),
        COALESCE(created_at,''), COALESCE(updated_at,''), COALESCE(closed_at,'')`

// SessionGet returns the caller-visible session resource (GET
// /v1/sessions/{id}). The query is scoped by workspace and environment, so a
// session in another env is indistinguishable from a missing one (404).
func (r *Runtime) SessionGet(ctx context.Context, env ports.EnvScope, id string) (map[string]any, error) {
	if r.DB == nil {
		return nil, ports.ErrUnsupported
	}
	var (
		gotID, key, agentID, name, status, mode, waitReason, workdir, perm string
		metadata, usage, created, updated, closed                          string
		supervision                                                        int
	)
	err := r.DB.QueryRowContext(ctx, "SELECT "+sessionColumns+`
	   FROM agent_session
	  WHERE id = ? AND workspace_id = ? AND environment_id = ?`,
		id, env.WorkspaceID, env.EnvironmentID).
		Scan(&gotID, &key, &agentID, &name, &status, &mode, &waitReason, &workdir, &perm,
			&supervision, &metadata, &usage, &created, &updated, &closed)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ports.ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	return sessionMap(gotID, key, agentID, name, status, mode, waitReason, workdir, perm,
		supervision, metadata, usage, created, updated, closed), nil
}

// SessionList returns the env's sessions newest-first with a rowid cursor
// (GET /v1/sessions). The cursor is opaque to clients; an invalid cursor is a
// 422 on /after.
func (r *Runtime) SessionList(ctx context.Context, env ports.EnvScope, f ports.SessionFilter) ([]map[string]any, string, bool, error) {
	if r.DB == nil {
		return nil, "", false, ports.ErrUnsupported
	}
	limit := f.Limit
	if limit <= 0 || limit > 500 {
		limit = 50
	}
	q := `SELECT rowid, ` + sessionColumns + `
	        FROM agent_session WHERE workspace_id = ? AND environment_id = ?`
	args := []any{env.WorkspaceID, env.EnvironmentID}
	if f.Status != "" {
		q += ` AND status = ?`
		args = append(args, f.Status)
	}
	if f.AgentID != "" {
		q += ` AND agent_id = ?`
		args = append(args, f.AgentID)
	}
	if f.After != "" {
		n, err := strconv.ParseInt(f.After, 10, 64)
		if err != nil || n <= 0 {
			return nil, "", false, &ports.Error{
				Code:       "validation_failed",
				Message:    "invalid after cursor",
				HTTPStatus: http.StatusUnprocessableEntity,
				Pointers:   []string{"/after"},
			}
		}
		q += ` AND rowid < ?`
		args = append(args, n)
	}
	q += ` ORDER BY rowid DESC LIMIT ?`
	args = append(args, limit+1)

	rows, err := r.DB.QueryContext(ctx, q, args...)
	if err != nil {
		return nil, "", false, err
	}
	defer rows.Close()
	out := make([]map[string]any, 0, limit)
	rowids := make([]int64, 0, limit+1)
	for rows.Next() {
		var (
			rowid                                                           int64
			id, key, agentID, name, status, mode, waitReason, workdir, perm string
			metadata, usage, created, updated, closed                       string
			supervision                                                     int
		)
		if err := rows.Scan(&rowid, &id, &key, &agentID, &name, &status, &mode, &waitReason,
			&workdir, &perm, &supervision, &metadata, &usage, &created, &updated, &closed); err != nil {
			return nil, "", false, err
		}
		out = append(out, sessionMap(id, key, agentID, name, status, mode, waitReason, workdir, perm,
			supervision, metadata, usage, created, updated, closed))
		rowids = append(rowids, rowid)
	}
	if err := rows.Err(); err != nil {
		return nil, "", false, err
	}
	hasMore := len(out) > limit
	if hasMore {
		out = out[:limit]
	}
	next := ""
	if hasMore && len(out) > 0 {
		next = strconv.FormatInt(rowids[limit-1], 10)
	}
	return out, next, hasMore, nil
}

// SessionUpdate updates the mutable projection fields (name/metadata) and
// returns the refreshed resource. Runtime policy changes are rejected by the
// handler before reaching here (the supervisor caches them per session).
func (r *Runtime) SessionUpdate(ctx context.Context, env ports.EnvScope, id string, name *string, metadata map[string]any) (map[string]any, error) {
	if r.DB == nil {
		return nil, ports.ErrUnsupported
	}
	sets := make([]string, 0, 3)
	args := make([]any, 0, 5)
	if name != nil {
		sets = append(sets, "name = ?")
		args = append(args, *name)
	}
	if metadata != nil {
		raw, err := json.Marshal(metadata)
		if err != nil {
			return nil, err
		}
		sets = append(sets, "metadata = ?")
		args = append(args, string(raw))
	}
	sets = append(sets, "updated_at = ?")
	args = append(args, time.Now().UTC().Format(time.RFC3339))
	args = append(args, id, env.WorkspaceID, env.EnvironmentID)
	res, err := r.DB.ExecContext(ctx,
		"UPDATE agent_session SET "+strings.Join(sets, ", ")+
			" WHERE id = ? AND workspace_id = ? AND environment_id = ?", args...)
	if err != nil {
		return nil, err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return nil, ports.ErrNotFound
	}
	return r.SessionGet(ctx, env, id)
}

func sessionMap(id, key, agentID, name, status, mode, waitReason, workdir, perm string,
	supervision int, metadata, usage, created, updated, closed string) map[string]any {
	out := map[string]any{
		"id":                  id,
		"key":                 key,
		"agent_id":            agentID,
		"name":                name,
		"mode":                mode,
		"status":              status,
		"permission_policy":   perm,
		"supervision_enabled": supervision != 0,
		"created_at":          created,
		"updated_at":          updated,
	}
	if waitReason != "" {
		out["wait_reason"] = waitReason
	}
	if workdir != "" {
		out["workdir"] = workdir
	}
	if closed != "" {
		out["closed_at"] = closed
	}
	if metadata != "" {
		var v any
		if json.Unmarshal([]byte(metadata), &v) == nil {
			out["metadata"] = v
		}
	}
	if usage != "" {
		var v any
		if json.Unmarshal([]byte(usage), &v) == nil {
			out["usage"] = v
		}
	}
	return out
}
