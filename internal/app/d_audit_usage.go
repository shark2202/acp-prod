package app

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"net/http"
	"strconv"
	"strings"
	"time"

	"acpprod/internal/platform/db"
	"acpprod/internal/ports"
)

// AuditAppend writes one append-only audit row (D3). The access plane calls it
// after a successful state-changing request so every mutation is attributable.
func (r *Runtime) AuditAppend(ctx context.Context, rec ports.AuditRecord) error {
	if r.DB == nil {
		return nil
	}
	if rec.ID == "" {
		rec.ID = idOrRandom("aud_")
	}
	if rec.CreatedAt.IsZero() {
		rec.CreatedAt = time.Now().UTC()
	}
	_, err := r.DB.ExecContext(ctx, `
		INSERT INTO audit_log
		  (id, workspace_id, environment_id, surface, actor, action,
		   resource, result, ip, user_agent, request_id, created_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		rec.ID, rec.WorkspaceID, rec.EnvironmentID, rec.Surface, rec.Actor, rec.Action,
		nullableStr(rec.Resource), nullableStr(rec.Result), nullableStr(rec.IP),
		nullableStr(rec.UserAgent), nullableStr(rec.RequestID),
		rec.CreatedAt.UTC().Format(time.RFC3339))
	return err
}

// invalidCursor rejects a malformed next_cursor; it is a validation failure
// pointed at /before rather than a new error code.
func invalidCursor(_ string) error {
	return &ports.Error{
		Code:       "validation_failed",
		Message:    "invalid before cursor",
		HTTPStatus: http.StatusUnprocessableEntity,
		Pointers:   []string{"/before"},
	}
}

// AuditList returns the caller's audit rows newest-first, scoped to env, with
// optional actor/resource/time filters and a bounded limit (D3).
func (r *Runtime) AuditList(ctx context.Context, env ports.EnvScope, f ports.AuditFilter) ([]map[string]any, error) {
	limit := f.Limit
	if limit <= 0 || limit > 1000 {
		limit = 200
	}
	q := `SELECT id, surface, actor, action, COALESCE(resource,''), COALESCE(result,''),
	             COALESCE(request_id,''), created_at
	        FROM audit_log WHERE workspace_id = ? AND environment_id = ?`
	args := []any{env.WorkspaceID, env.EnvironmentID}
	if f.Actor != "" {
		q += ` AND actor = ?`
		args = append(args, f.Actor)
	}
	if f.Resource != "" {
		q += ` AND resource = ?`
		args = append(args, f.Resource)
	}
	if f.Action != "" {
		q += ` AND action LIKE ?`
		args = append(args, "%"+f.Action+"%")
	}
	if !f.From.IsZero() {
		q += ` AND created_at >= ?`
		args = append(args, f.From.UTC().Format(time.RFC3339))
	}
	if !f.To.IsZero() {
		q += ` AND created_at <= ?`
		args = append(args, f.To.UTC().Format(time.RFC3339))
	}
	if f.Before != "" {
		// A timestamp-only cursor is ambiguous: many audit rows share a
		// second. The cursor carries (created_at, id), and the predicate
		// matches the same total order as ORDER BY created_at DESC, id DESC.
		ts, id, ok := strings.Cut(f.Before, "|")
		if !ok || ts == "" || id == "" {
			return nil, invalidCursor(f.Before)
		}
		if _, err := time.Parse(time.RFC3339, ts); err != nil {
			return nil, invalidCursor(f.Before)
		}
		q += ` AND (created_at < ? OR (created_at = ? AND id < ?))`
		args = append(args, ts, ts, id)
	}
	q += ` ORDER BY created_at DESC, id DESC LIMIT ?`
	args = append(args, limit)

	rows, err := r.DB.QueryContext(ctx, q, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make([]map[string]any, 0)
	for rows.Next() {
		var id, surface, actor, action, resource, result, reqID, created string
		if err := rows.Scan(&id, &surface, &actor, &action, &resource, &result, &reqID, &created); err != nil {
			return nil, err
		}
		out = append(out, map[string]any{
			"id": id, "surface": surface, "actor": actor, "action": action,
			"resource": resource, "result": result, "request_id": reqID,
			"created_at": created,
		})
	}
	return out, rows.Err()
}

// UsageList aggregates usage_record for the caller's env by day|session|agent
// (D3). It is the billing/report read surface.
func (r *Runtime) UsageList(ctx context.Context, env ports.EnvScope, q ports.UsageQuery) ([]map[string]any, error) {
	group := q.GroupBy
	keyExpr, groupExpr := "u.day", "u.day"
	from := `usage_record u`
	joinedAgent := false
	switch group {
	case "", "day":
		group = "day"
	case "session":
		keyExpr = "COALESCE(u.session_id,'')"
		groupExpr = "u.session_id"
	case "agent":
		// usage_record is written per session; the durable agent attribution
		// lives on agent_session, so join it instead of proxying agent by
		// session (D3 requires a real agent dimension).
		from += ` LEFT JOIN agent_session ag ON ag.id = u.session_id`
		joinedAgent = true
		keyExpr = "COALESCE(ag.agent_id,'')"
		groupExpr = "ag.agent_id"
	default:
		group = "day"
	}
	limit := q.Limit
	if limit <= 0 || limit > 1000 {
		limit = 200
	}
	where := ` WHERE u.workspace_id = ? AND u.environment_id = ?`
	args := []any{env.WorkspaceID, env.EnvironmentID}
	if q.SessionID != "" {
		where += ` AND u.session_id = ?`
		args = append(args, q.SessionID)
	}
	if q.AgentID != "" {
		if !joinedAgent {
			from += ` LEFT JOIN agent_session ag ON ag.id = u.session_id`
			joinedAgent = true
		}
		where += ` AND ag.agent_id = ?`
		args = append(args, q.AgentID)
	}
	if !q.From.IsZero() {
		where += ` AND u.day >= ?`
		args = append(args, q.From.UTC().Format("2006-01-02"))
	}
	if !q.To.IsZero() {
		where += ` AND u.day <= ?`
		args = append(args, q.To.UTC().Format("2006-01-02"))
	}
	sql := `SELECT ` + keyExpr + ` AS k,
	               SUM(u.turns), SUM(u.input_tokens), SUM(u.output_tokens),
	               SUM(u.active_minutes), SUM(u.cost_usd)
	          FROM ` + from + where +
		` GROUP BY ` + groupExpr + ` ORDER BY k DESC LIMIT ?`
	args = append(args, limit)

	rows, err := r.DB.QueryContext(ctx, sql, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make([]map[string]any, 0)
	for rows.Next() {
		var key string
		var turns, in, outTok, active int64
		var cost float64
		if err := rows.Scan(&key, &turns, &in, &outTok, &active, &cost); err != nil {
			return nil, err
		}
		out = append(out, map[string]any{
			"group": group, "key": key, "turns": turns,
			"input_tokens": in, "output_tokens": outTok,
			"active_minutes": active, "cost_usd": cost,
		})
	}
	return out, rows.Err()
}

// recordTurnUsage upserts one completed turn into usage_record, incrementing the
// (workspace, environment, session, day) bucket. Called after COMMIT from the
// recorder goroutine, so it never blocks a turn's commit path.
func recordTurnUsage(ctx context.Context, database *db.DB, ws, env, session string, at time.Time, in, out int64) error {
	if database == nil || ws == "" {
		return nil
	}
	day := at.UTC().Format("2006-01-02")
	if day == "0001-01-01" {
		day = time.Now().UTC().Format("2006-01-02")
	}
	_, err := database.ExecContext(ctx, `
		INSERT INTO usage_record
		  (id, workspace_id, environment_id, session_id, day, turns,
		   input_tokens, output_tokens, active_minutes, cost_usd,
		   emails, webhooks, channel_messages)
		VALUES (?, ?, ?, ?, ?, 1, ?, ?, 0, 0, 0, 0, 0)
		ON CONFLICT(workspace_id, environment_id, session_id, day) DO UPDATE SET
		  turns = turns + 1,
		  input_tokens = input_tokens + excluded.input_tokens,
		  output_tokens = output_tokens + excluded.output_tokens`,
		idOrRandom("usg_"), ws, env, nullableStr(session), day, in, out)
	return err
}

// startUsageRecorder follows turn.completed and records durable usage per turn.
func startUsageRecorder(ctx context.Context, log ports.EventLog, database *db.DB) func() {
	subCtx, cancel := context.WithCancel(ctx)
	head, err := log.Head(subCtx)
	if err != nil {
		cancel()
		return func() {}
	}
	ch, err := log.Subscribe(subCtx, ports.Filter{TypePrefix: "turn."}, head+1)
	if err != nil {
		cancel()
		return func() {}
	}
	go func() {
		for {
			select {
			case <-subCtx.Done():
				return
			case ev, ok := <-ch:
				if !ok {
					return
				}
				if ev.Type != "turn.completed" {
					continue
				}
				in := int64FromData(ev.Data["input_tokens"])
				out := int64FromData(ev.Data["output_tokens"])
				cctx, c := context.WithTimeout(context.Background(), 2*time.Second)
				_ = recordTurnUsage(cctx, database, ev.WorkspaceID, ev.EnvironmentID, ev.SessionID, ev.OccurredAt, in, out)
				c()
			}
		}
	}()
	return cancel
}

func int64FromData(v any) int64 {
	switch n := v.(type) {
	case float64:
		return int64(n)
	case int64:
		return n
	case int:
		return int64(n)
	case string:
		if p, err := strconv.ParseInt(n, 10, 64); err == nil {
			return p
		}
	}
	return 0
}

func nullableStr(s string) any {
	if s == "" {
		return nil
	}
	return s
}

func idOrRandom(prefix string) string {
	var b [12]byte
	if _, err := rand.Read(b[:]); err != nil {
		return prefix + strconv.FormatInt(time.Now().UnixNano(), 10)
	}
	return prefix + hex.EncodeToString(b[:])
}
