package app

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"

	"acpprod/internal/ports"
)

// SessionGet returns the caller-visible session resource (GET
// /v1/sessions/{id}). The query is scoped by workspace and environment, so a
// session in another env is indistinguishable from a missing one (404).
func (r *Runtime) SessionGet(ctx context.Context, env ports.EnvScope, id string) (map[string]any, error) {
	if r.DB == nil {
		return nil, ports.ErrUnsupported
	}
	var (
		key, agentID, name, status, mode, waitReason, workdir, perm string
		metadata, usage, created, updated, closed                   string
		supervision                                                 int
	)
	err := r.DB.QueryRowContext(ctx, `SELECT key, agent_id, COALESCE(name,''), status, mode,
	        COALESCE(wait_reason,''), COALESCE(workdir,''), COALESCE(permission_policy,''),
	        supervision_enabled, COALESCE(metadata,''), COALESCE(usage,''),
	        COALESCE(created_at,''), COALESCE(updated_at,''), COALESCE(closed_at,'')
	   FROM agent_session
	  WHERE id = ? AND workspace_id = ? AND environment_id = ?`,
		id, env.WorkspaceID, env.EnvironmentID).
		Scan(&key, &agentID, &name, &status, &mode, &waitReason, &workdir, &perm,
			&supervision, &metadata, &usage, &created, &updated, &closed)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ports.ErrNotFound
	}
	if err != nil {
		return nil, err
	}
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
	return out, nil
}
