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

	"acpprod/internal/authn-authz"
	"acpprod/internal/ports"
	sentinolevaluator "acpprod/internal/sentinel-evaluator"
	"acpprod/internal/supervisor"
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

// SessionUpdate applies a PATCH /v1/sessions/{id} update. name/metadata are the
// projection fields; permission_policy and supervision are runtime policy fields
// and are applied to the supervisor's in-memory record (so the next permission
// decision and turn-end park use them) as well as to durable storage.
//
// Supervision changes also rewrite the evaluator's per-session policy through
// the same PutSupervisionPolicy path as PUT /v1/sessions/{id}/supervision,
// because Sentinel reads supervision_policy rather than agent_session. The
// three stores are written in the order evaluator → supervisor → SQLite; a
// later failure compensates the earlier writes, so a request that returns an
// error leaves the prior policy in place.
func (r *Runtime) SessionUpdate(ctx context.Context, env ports.EnvScope, id string, patch ports.SessionPatch) (map[string]any, error) {
	if r.DB == nil {
		return nil, ports.ErrUnsupported
	}
	if patch.Name == nil && patch.Metadata == nil && patch.PermissionPolicy == nil && patch.SupervisionEnabled == nil {
		return nil, sessionPatchProblem("empty update", "")
	}
	if patch.PermissionPolicy != nil && !validPermissionPolicy(*patch.PermissionPolicy) {
		return nil, sessionPatchProblem("permission_policy must be one of approve-all, approve-reads, deny-all", "/permission_policy")
	}
	// A policy that cannot reach the decision path must fail rather than
	// silently update only the durable projection.
	if patch.PermissionPolicy != nil && r.Core == nil {
		return nil, ports.ErrUnsupported
	}
	if patch.SupervisionEnabled != nil && (r.Core == nil || r.Sentinel == nil) {
		return nil, ports.ErrUnsupported
	}

	// Resolve existence/scope first so a cross-env id is a bare 404 with no
	// writes (D1), matching GET.
	var exists int
	err := r.DB.QueryRowContext(ctx,
		`SELECT 1 FROM agent_session WHERE id = ? AND workspace_id = ? AND environment_id = ?`,
		id, env.WorkspaceID, env.EnvironmentID).Scan(&exists)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ports.ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	var (
		store *supervisor.Store
		prior *supervisor.Session
	)
	if r.Core != nil {
		store = r.Core.Store()
		var ok bool
		prior, ok = store.Get(id)
		if !ok {
			return nil, ports.ErrNotFound
		}
	}

	var (
		priorPolicy map[string]any
		hadPolicy   bool
	)
	if patch.SupervisionEnabled != nil {
		priorPolicy, hadPolicy, err = r.Sentinel.GetSupervisionPolicy(ctx, env, id)
		if err != nil {
			return nil, err
		}
	}

	// restorePolicy undoes the evaluator write; a policy row that did not exist
	// before must not be left behind.
	restorePolicy := func() {
		if patch.SupervisionEnabled == nil {
			return
		}
		rctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 2*time.Second)
		defer cancel()
		if hadPolicy {
			_ = r.Sentinel.UpsertPolicy(rctx, env, id, sentinolevaluator.ParsePolicy(priorPolicy))
			return
		}
		_ = r.Sentinel.DeletePolicy(rctx, env, id)
	}
	restoreMemory := func() {
		if patch.PermissionPolicy == nil && patch.SupervisionEnabled == nil {
			return
		}
		store.Update(id, func(rec *supervisor.Session) {
			if patch.PermissionPolicy != nil {
				rec.PermissionPolicy = prior.PermissionPolicy
			}
			if patch.SupervisionEnabled != nil {
				rec.SupervisionEnabled = prior.SupervisionEnabled
			}
			rec.UpdatedAt = prior.UpdatedAt
		})
	}

	// Evaluator first: Sentinel must see the same flag the session projection
	// reports, and a failure here has not touched the session yet.
	if patch.SupervisionEnabled != nil {
		body := make(map[string]any, len(priorPolicy)+1)
		for k, v := range priorPolicy {
			body[k] = v
		}
		body["enabled"] = *patch.SupervisionEnabled
		if _, err := r.Sentinel.PutSupervisionPolicy(ctx, env, id, body); err != nil {
			return nil, err
		}
	}

	// The supervisor reads these fields per decision/turn-end, so the in-memory
	// record is the runtime effect of the patch.
	if patch.PermissionPolicy != nil || patch.SupervisionEnabled != nil {
		if !store.Update(id, func(rec *supervisor.Session) {
			if patch.PermissionPolicy != nil {
				rec.PermissionPolicy = *patch.PermissionPolicy
			}
			if patch.SupervisionEnabled != nil {
				rec.SupervisionEnabled = *patch.SupervisionEnabled
			}
			rec.UpdatedAt = time.Now()
		}) {
			restorePolicy()
			return nil, ports.ErrNotFound
		}
	}

	sets := make([]string, 0, 5)
	args := make([]any, 0, 9)
	if patch.Name != nil {
		sets = append(sets, "name = ?")
		args = append(args, *patch.Name)
	}
	if patch.Metadata != nil {
		raw, err := json.Marshal(patch.Metadata)
		if err != nil {
			restoreMemory()
			restorePolicy()
			return nil, err
		}
		sets = append(sets, "metadata = ?")
		args = append(args, string(raw))
	}
	if patch.PermissionPolicy != nil {
		sets = append(sets, "permission_policy = ?")
		args = append(args, *patch.PermissionPolicy)
	}
	if patch.SupervisionEnabled != nil {
		supervision := 0
		if *patch.SupervisionEnabled {
			supervision = 1
		}
		sets = append(sets, "supervision_enabled = ?")
		args = append(args, supervision)
	}
	sets = append(sets, "updated_at = ?")
	args = append(args, time.Now().UTC().Format(time.RFC3339), id, env.WorkspaceID, env.EnvironmentID)
	res, err := r.DB.ExecContext(ctx,
		"UPDATE agent_session SET "+strings.Join(sets, ", ")+
			" WHERE id = ? AND workspace_id = ? AND environment_id = ?", args...)
	if err != nil {
		restoreMemory()
		restorePolicy()
		return nil, err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		restoreMemory()
		restorePolicy()
		return nil, ports.ErrNotFound
	}
	return r.SessionGet(ctx, env, id)
}

func validPermissionPolicy(policy string) bool {
	switch policy {
	case authn.PolicyApproveAll, authn.PolicyApproveReads, authn.PolicyDenyAll:
		return true
	}
	return false
}

func sessionPatchProblem(message, pointer string) error {
	return &ports.Error{
		Code:       "validation_failed",
		Message:    message,
		HTTPStatus: http.StatusUnprocessableEntity,
		Pointers:   []string{pointer},
	}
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
