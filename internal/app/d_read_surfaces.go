package app

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"net/http"
	"strconv"

	"acpprod/internal/ports"
)

// attachTurnUsage adds the terminal turn.completed usage payload (snake_case,
// including cost_status/cost_usd/currency for reported usage) to a turn map so
// a cold page load shows turn-level cost instead of waiting for live events.
func (r *Runtime) attachTurnUsage(ctx context.Context, env ports.EnvScope, m map[string]any) {
	id, _ := m["id"].(string)
	if id == "" {
		return
	}
	var data string
	if err := r.DB.QueryRowContext(ctx, `
		SELECT COALESCE(data,'{}') FROM event
		 WHERE workspace_id=? AND environment_id=? AND turn_id=? AND type='turn.completed'
		 ORDER BY seq DESC LIMIT 1`, env.WorkspaceID, env.EnvironmentID, id).Scan(&data); err != nil {
		return
	}
	var usage map[string]any
	if json.Unmarshal([]byte(data), &usage) != nil || len(usage) == 0 {
		return
	}
	m["usage"] = usage
}

// TurnList returns a session's turns newest-first (GET
// /v1/sessions/{id}/turns), paginated by rowid.
func (r *Runtime) TurnList(ctx context.Context, env ports.EnvScope, sessionID, after string, limit int) ([]map[string]any, string, bool, error) {
	if r.DB == nil {
		return nil, "", false, ports.ErrUnsupported
	}
	limit = clampLimit(limit)
	n, err := parseAfter(after)
	if err != nil {
		return nil, "", false, err
	}
	q := `SELECT rowid, id, session_id, status, source, COALESCE(input,''), COALESCE(output,''),
	             COALESCE(error,''), COALESCE(idempotency_key,''), queued_at,
	             COALESCE(started_at,''), COALESCE(ended_at,'')
	        FROM turn WHERE workspace_id = ? AND environment_id = ? AND session_id = ?`
	args := []any{env.WorkspaceID, env.EnvironmentID, sessionID}
	if n > 0 {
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
			rowid                                                             int64
			id, session, status, source, input, output, errText, idem, queued string
			started, ended                                                    string
		)
		if err := rows.Scan(&rowid, &id, &session, &status, &source, &input, &output,
			&errText, &idem, &queued, &started, &ended); err != nil {
			return nil, "", false, err
		}
		out = append(out, turnMap(id, session, status, source, input, output, errText, idem, queued, started, ended))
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
	for _, m := range out {
		r.attachTurnUsage(ctx, env, m)
	}
	return out, next, hasMore, nil
}

// TurnGet returns one turn (GET /v1/turns/{id}), scoped by env.
func (r *Runtime) TurnGet(ctx context.Context, env ports.EnvScope, id string) (map[string]any, error) {
	if r.DB == nil {
		return nil, ports.ErrUnsupported
	}
	var id2, session, status, source, input, output, errText, idem, queued, started, ended string
	err := r.DB.QueryRowContext(ctx, `SELECT id, session_id, status, source, COALESCE(input,''),
	        COALESCE(output,''), COALESCE(error,''), COALESCE(idempotency_key,''), queued_at,
	        COALESCE(started_at,''), COALESCE(ended_at,'')
	   FROM turn WHERE id = ? AND workspace_id = ? AND environment_id = ?`,
		id, env.WorkspaceID, env.EnvironmentID).
		Scan(&id2, &session, &status, &source, &input, &output, &errText, &idem, &queued, &started, &ended)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ports.ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	m := turnMap(id2, session, status, source, input, output, errText, idem, queued, started, ended)
	r.attachTurnUsage(ctx, env, m)
	return m, nil
}

// TriggerRunList returns a trigger's run records (GET
// /v1/triggers/{id}/runs), newest-first, as the bare array the contract defines.
func (r *Runtime) TriggerRunList(ctx context.Context, env ports.EnvScope, triggerID string, limit int) ([]map[string]any, error) {
	if r.DB == nil {
		return nil, ports.ErrUnsupported
	}
	limit = clampLimit(limit)
	rows, err := r.DB.QueryContext(ctx, `SELECT id, COALESCE(session_id,''), status,
	        COALESCE(error,''), created_at, COALESCE(finished_at,'')
	   FROM trigger_run
	  WHERE workspace_id = ? AND environment_id = ? AND trigger_id = ?
	  ORDER BY rowid DESC LIMIT ?`,
		env.WorkspaceID, env.EnvironmentID, triggerID, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make([]map[string]any, 0, limit)
	for rows.Next() {
		var id, session, status, errText, created, finished string
		if err := rows.Scan(&id, &session, &status, &errText, &created, &finished); err != nil {
			return nil, err
		}
		if status == "claimed" {
			status = "queued"
		}
		item := map[string]any{
			"run_id": id, "session_id": session, "status": status,
			"started_at": created,
		}
		if finished != "" {
			item["finished_at"] = finished
		}
		if errText != "" {
			item["error"] = errText
		}
		out = append(out, item)
	}
	return out, rows.Err()
}

// AgentList returns registered agents (GET /v1/agents), newest-first with a
// rowid cursor. auth_ref is never returned.
func (r *Runtime) AgentList(ctx context.Context, env ports.EnvScope, after string, limit int) ([]map[string]any, string, bool, error) {
	if r.DB == nil {
		return nil, "", false, ports.ErrUnsupported
	}
	limit = clampLimit(limit)
	n, err := parseAfter(after)
	if err != nil {
		return nil, "", false, err
	}
	q := `SELECT rowid, id, key, name, adapter, argv, COALESCE(cwd,''),
	             COALESCE(env_allow,''), COALESCE(env_block,''), COALESCE(capabilities,''),
	             access_mode, status, COALESCE(last_error,''), created_at, updated_at
	        FROM agent WHERE workspace_id = ? AND environment_id = ? AND deleted_at IS NULL`
	args := []any{env.WorkspaceID, env.EnvironmentID}
	if n > 0 {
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
			rowid                                                       int64
			id, key, name, adapter, argv, cwd, allow, block, caps, mode string
			status, lastErr, created, updated                           string
		)
		if err := rows.Scan(&rowid, &id, &key, &name, &adapter, &argv, &cwd, &allow, &block,
			&caps, &mode, &status, &lastErr, &created, &updated); err != nil {
			return nil, "", false, err
		}
		out = append(out, agentMap(id, key, name, adapter, argv, cwd, allow, block, caps, mode, status, lastErr, created, updated))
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
	for _, m := range out {
		r.attachTurnUsage(ctx, env, m)
	}
	return out, next, hasMore, nil
}

// AgentGet returns one registered agent (GET /v1/agents/{id}).
func (r *Runtime) AgentGet(ctx context.Context, env ports.EnvScope, id string) (map[string]any, error) {
	if r.DB == nil {
		return nil, ports.ErrUnsupported
	}
	var id2, key, name, adapter, argv, cwd, allow, block, caps, mode, status, lastErr, created, updated string
	err := r.DB.QueryRowContext(ctx, `SELECT id, key, name, adapter, argv, COALESCE(cwd,''),
	        COALESCE(env_allow,''), COALESCE(env_block,''), COALESCE(capabilities,''),
	        access_mode, status, COALESCE(last_error,''), created_at, updated_at
	   FROM agent WHERE id = ? AND workspace_id = ? AND environment_id = ?
	    AND deleted_at IS NULL`,
		id, env.WorkspaceID, env.EnvironmentID).
		Scan(&id2, &key, &name, &adapter, &argv, &cwd, &allow, &block, &caps, &mode, &status, &lastErr, &created, &updated)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ports.ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	return agentMap(id2, key, name, adapter, argv, cwd, allow, block, caps, mode, status, lastErr, created, updated), nil
}

func turnMap(id, session, status, source, input, output, errText, idem, queued, started, ended string) map[string]any {
	out := map[string]any{
		"id": id, "session_id": session, "status": status, "source": source, "queued_at": queued,
	}
	if v := jsonAny(input); v != nil {
		out["input"] = v
	}
	if v := jsonAnyOrText(output); v != nil {
		out["output"] = v
	}
	if v := jsonAny(errText); v != nil {
		out["error"] = v
	} else if errText != "" {
		out["error"] = errText
	}
	if idem != "" {
		out["idempotency_key"] = idem
	}
	if started != "" {
		out["started_at"] = started
	}
	if ended != "" {
		out["ended_at"] = ended
	}
	return out
}

func agentMap(id, key, name, adapter, argv, cwd, allow, block, caps, mode, status, lastErr, created, updated string) map[string]any {
	out := map[string]any{
		"id": id, "key": key, "name": name, "adapter": adapter,
		"argv": jsonList(argv), "access_mode": mode, "status": status,
		"created_at": created, "updated_at": updated,
	}
	if cwd != "" {
		out["cwd"] = cwd
	}
	if v := jsonList(allow); len(v) > 0 {
		out["env_allow"] = v
	}
	if v := jsonList(block); len(v) > 0 {
		out["env_block"] = v
	}
	if v := jsonAny(caps); v != nil {
		out["capabilities"] = v
	}
	if lastErr != "" {
		out["last_error"] = lastErr
	}
	return out
}

func jsonAny(raw string) any {
	if raw == "" {
		return nil
	}
	var v any
	if json.Unmarshal([]byte(raw), &v) != nil {
		return nil
	}
	return v
}

// jsonAnyOrText keeps a plain-text value visible when it is not JSON. Turn
// output is persisted as assistant text, not a JSON document; dropping it
// through jsonAny made completed turns look empty in the API and WebUI.
func jsonAnyOrText(raw string) any {
	if raw == "" {
		return nil
	}
	var v any
	if json.Unmarshal([]byte(raw), &v) == nil {
		return v
	}
	return raw
}

func jsonList(raw string) []any {
	if v, ok := jsonAny(raw).([]any); ok {
		return v
	}
	return []any{}
}

func clampLimit(limit int) int {
	if limit <= 0 || limit > 500 {
		return 50
	}
	return limit
}

func parseAfter(after string) (int64, error) {
	if after == "" {
		return 0, nil
	}
	n, err := strconv.ParseInt(after, 10, 64)
	if err != nil || n <= 0 {
		return 0, &ports.Error{
			Code:       "validation_failed",
			Message:    "invalid after cursor",
			HTTPStatus: http.StatusUnprocessableEntity,
			Pointers:   []string{"/after"},
		}
	}
	return n, nil
}
