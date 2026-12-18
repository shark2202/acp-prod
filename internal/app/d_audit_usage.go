package app

import (
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"os"
	"strconv"
	"strings"
	"time"

	"acpprod/internal/platform/db"
	"acpprod/internal/platform/pricing"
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
		   resource, result, ip, user_agent, request_id, detail, created_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		rec.ID, rec.WorkspaceID, rec.EnvironmentID, rec.Surface, rec.Actor, rec.Action,
		nullableStr(rec.Resource), nullableStr(rec.Result), nullableStr(rec.IP),
		nullableStr(rec.UserAgent), nullableStr(rec.RequestID), nullableStr(rec.Detail),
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
	             COALESCE(request_id,''), COALESCE(detail,''), created_at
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
		var id, surface, actor, action, resource, result, reqID, detail, created string
		if err := rows.Scan(&id, &surface, &actor, &action, &resource, &result, &reqID, &detail, &created); err != nil {
			return nil, err
		}
		out = append(out, map[string]any{
			"id": id, "surface": surface, "actor": actor, "action": action,
			"resource": resource, "result": result, "request_id": reqID,
			"detail": detail, "created_at": created,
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
	stmt := `SELECT ` + keyExpr + ` AS k,
	               SUM(u.turns), SUM(u.input_tokens), SUM(u.output_tokens),
	               SUM(u.active_minutes), SUM(u.cost_usd),
	               SUM(u.cached_input_tokens), MAX(u.tokens_reported),
	               MAX(u.context_reported), MAX(u.context_tokens), MAX(u.context_used),
	               COALESCE(MAX(u.model), ''), COALESCE(MAX(u.provider), '')
	          FROM ` + from + where +
		` GROUP BY ` + groupExpr + ` ORDER BY k DESC LIMIT ?`
	args = append(args, limit)

	table, pricingErr := pricing.LoadPricing(os.Getenv)
	rows, err := r.DB.QueryContext(ctx, stmt, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make([]map[string]any, 0)
	for rows.Next() {
		var key string
		var turns, in, outTok, active, cached, reported, contextReported int64
		var contextTokens, contextUsed sql.NullInt64
		var cost float64
		var model, provider string
		if err := rows.Scan(&key, &turns, &in, &outTok, &active, &cost,
			&cached, &reported, &contextReported, &contextTokens, &contextUsed, &model, &provider); err != nil {
			return nil, err
		}
		item := map[string]any{
			"group": group, "key": key, "turns": turns,
			"input_tokens": in, "output_tokens": outTok, "cached_input_tokens": cached,
			"tokens_reported":  reported == 1,
			"context_reported": contextReported == 1,
			"active_minutes":   active,
			"model":            model, "provider": provider,
		}
		// Unified naming with the session snapshot: context_used (used) and
		// context_size (limit). Legacy rows may carry the numbers without the
		// context_reported flag, so surface non-null values regardless of it.
		if contextReported == 1 || contextUsed.Valid || contextTokens.Valid {
			item["context_reported"] = true
			item["context_used"] = nullInt64(contextUsed)
			item["context_size"] = nullInt64(contextTokens)
		} else {
			item["context_used"] = nil
			item["context_size"] = nil
		}
		// Money is only produced from reported tokens + a configured price row.
		switch {
		case reported != 1:
			item["cost_usd"] = nil
			item["cost_status"] = "unreported_tokens"
		case pricingErr != nil:
			item["cost_usd"] = nil
			item["cost_status"] = "invalid_pricing"
		case table == nil:
			item["cost_usd"] = nil
			item["cost_status"] = "no_pricing"
		default:
			entry, ok := table.Lookup(provider, model)
			if !ok {
				item["cost_usd"] = nil
				item["cost_status"] = "no_pricing"
			} else {
				item["cost_usd"] = entry.Cost(in, outTok, cached)
				item["cost_status"] = "ok"
				item["currency"] = entry.Currency
				item["pricing_source"] = entry.Source
				item["pricing_fetched_at"] = entry.FetchedAt
			}
		}
		if pricingErr != nil {
			item["pricing_error"] = pricingErr.Error()
		}
		out = append(out, item)
	}
	return out, rows.Err()
}

// usageSnapshot is one completed turn's usage provenance. Reported=false means
// the agent did not supply usage: the row must stay "unreported", not zero.
type usageSnapshot struct {
	Input, Output, Cached int64
	Reported              bool
	Model, Provider       string
	ContextUsed           int64
	ContextSize           int64
}

// recordTurnUsage upserts one completed turn into usage_record, incrementing the
// (workspace, environment, session, day) bucket. Called after COMMIT from the
// recorder goroutine, so it never blocks a turn's commit path.
func recordTurnUsage(ctx context.Context, database *db.DB, ws, env, session string, at time.Time, snap usageSnapshot) error {
	if database == nil || ws == "" {
		return nil
	}
	day := at.UTC().Format("2006-01-02")
	if day == "0001-01-01" {
		day = time.Now().UTC().Format("2006-01-02")
	}
	reported := 0
	if snap.Reported {
		reported = 1
	}
	contextReported := 0
	if snap.ContextSize > 0 {
		contextReported = 1
	}
	var contextTokens, contextUsed any
	if contextReported == 1 {
		contextTokens = snap.ContextSize
		contextUsed = snap.ContextUsed
	}
	_, err := database.ExecContext(ctx, `
		INSERT INTO usage_record
		  (id, workspace_id, environment_id, session_id, day, turns,
		   input_tokens, output_tokens, active_minutes, cost_usd,
		   emails, webhooks, channel_messages,
		   tokens_reported, cached_input_tokens, context_tokens, context_used, context_reported, model, provider)
		VALUES (?, ?, ?, ?, ?, 1, ?, ?, 0, 0, 0, 0, 0, ?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT(workspace_id, environment_id, session_id, day) DO UPDATE SET
		  turns = turns + 1,
		  input_tokens = input_tokens + excluded.input_tokens,
		  output_tokens = output_tokens + excluded.output_tokens,
		  cached_input_tokens = cached_input_tokens + excluded.cached_input_tokens,
		  tokens_reported = MAX(tokens_reported, excluded.tokens_reported),
		  context_reported = MAX(context_reported, excluded.context_reported),
		  context_tokens = COALESCE(excluded.context_tokens, context_tokens),
		  context_used = COALESCE(excluded.context_used, context_used),
		  model = COALESCE(NULLIF(excluded.model, ''), model),
		  provider = COALESCE(NULLIF(excluded.provider, ''), provider)`,
		idOrRandom("usg_"), ws, env, nullableStr(session), day, snap.Input, snap.Output,
		reported, snap.Cached, contextTokens, contextUsed, contextReported, snap.Model, snap.Provider)
	return err
}

// startUsageRecorder backfills derived usage/turn state from the durable event
// log, then follows turn events. Backfill runs before the live cursor so a
// restart neither loses pre-restart completions nor double-counts them.
func startUsageRecorder(ctx context.Context, log ports.EventLog, database *db.DB) (func(), error) {
	if database != nil {
		if err := backfillUsage(ctx, database); err != nil {
			return nil, err
		}
		if err := backfillTurnStatus(ctx, database); err != nil {
			return nil, err
		}
	}
	subCtx, cancel := context.WithCancel(ctx)
	head, err := log.Head(subCtx)
	if err != nil {
		cancel()
		return nil, err
	}
	ch, err := log.Subscribe(subCtx, ports.Filter{TypePrefix: "turn."}, head+1)
	if err != nil {
		cancel()
		return nil, err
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
				cctx, c := context.WithTimeout(context.Background(), 2*time.Second)
				projectTurnStatus(cctx, database, ev)
				if ev.Type == "turn.completed" {
					snap := usageSnapshot{
						Input:       int64FromData(ev.Data["input_tokens"]),
						Output:      int64FromData(ev.Data["output_tokens"]),
						Cached:      int64FromData(ev.Data["cached_input_tokens"]),
						Reported:    boolFromData(ev.Data["tokens_reported"]),
						Model:       stringFromData(ev.Data["model"]),
						Provider:    stringFromData(ev.Data["provider"]),
						ContextUsed: int64FromData(ev.Data["context_used"]),
						ContextSize: int64FromData(ev.Data["context_size"]),
					}
					_ = recordTurnUsage(cctx, database, ev.WorkspaceID, ev.EnvironmentID, ev.SessionID, ev.OccurredAt, snap)
				}
				c()
			}
		}
	}()
	return cancel, nil
}

// backfillUsage recomputes the turn-derived columns of usage_record from the
// durable turn.completed events. It is idempotent: the aggregate is absolute,
// not an increment, so repeated restarts cannot double-count.
func backfillUsage(ctx context.Context, database *db.DB) error {
	tx, err := database.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	if _, err := tx.ExecContext(ctx, `UPDATE usage_record SET turns = 0, input_tokens = 0, output_tokens = 0`); err != nil {
		return err
	}
	rows, err := tx.QueryContext(ctx, `
		SELECT workspace_id, environment_id, COALESCE(session_id,''), occurred_at, COALESCE(data,'{}')
		  FROM event WHERE type = 'turn.completed' ORDER BY workspace_id, seq`)
	if err != nil {
		return err
	}
	type key struct{ ws, env, session, day string }
	type agg struct {
		turns, in, out, cached     int64
		reported, contextReported  int64
		model, provider            string
		contextTokens, contextUsed int64
	}
	sums := map[key]agg{}
	for rows.Next() {
		var ws, env, session, at, data string
		if err := rows.Scan(&ws, &env, &session, &at, &data); err != nil {
			rows.Close()
			return err
		}
		if session == "" {
			continue
		}
		t, err := time.Parse(time.RFC3339, at)
		if err != nil {
			t = time.Now().UTC()
		}
		var payload struct {
			InputTokens     int64  `json:"input_tokens"`
			OutputTokens    int64  `json:"output_tokens"`
			Cached          int64  `json:"cached_input_tokens"`
			Reported        bool   `json:"tokens_reported"`
			Model           string `json:"model"`
			Provider        string `json:"provider"`
			ContextUsed     int64  `json:"context_used"`
			ContextSize     int64  `json:"context_size"`
			ContextReported bool   `json:"context_reported"`
		}
		_ = json.Unmarshal([]byte(data), &payload)
		k := key{ws: ws, env: env, session: session, day: t.UTC().Format("2006-01-02")}
		a := sums[k]
		a.turns++
		a.in += payload.InputTokens
		a.out += payload.OutputTokens
		a.cached += payload.Cached
		if payload.Reported {
			a.reported = 1
		}
		if payload.Model != "" {
			a.model = payload.Model
		}
		if payload.Provider != "" {
			a.provider = payload.Provider
		}
		if payload.ContextReported && payload.ContextSize > 0 {
			a.contextReported = 1
			a.contextTokens = payload.ContextSize
			a.contextUsed = payload.ContextUsed
		}
		sums[k] = a
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return err
	}
	rows.Close()
	for k, a := range sums {
		var contextTokens, contextUsed any
		if a.contextReported == 1 {
			contextTokens = a.contextTokens
			contextUsed = a.contextUsed
		}
		if _, err := tx.ExecContext(ctx, `
			INSERT INTO usage_record
			  (id, workspace_id, environment_id, session_id, day, turns,
			   input_tokens, output_tokens, active_minutes, cost_usd,
			   emails, webhooks, channel_messages,
			   tokens_reported, cached_input_tokens, context_tokens, context_used, context_reported, model, provider)
			VALUES (?, ?, ?, ?, ?, ?, ?, ?, 0, 0, 0, 0, 0, ?, ?, ?, ?, ?, ?, ?)
			ON CONFLICT(workspace_id, environment_id, session_id, day) DO UPDATE SET
			  turns = excluded.turns,
			  input_tokens = excluded.input_tokens,
			  output_tokens = excluded.output_tokens,
			  cached_input_tokens = excluded.cached_input_tokens,
			  tokens_reported = excluded.tokens_reported,
			  context_reported = excluded.context_reported,
			  context_tokens = excluded.context_tokens,
			  context_used = excluded.context_used,
			  model = excluded.model,
			  provider = excluded.provider`,
			idOrRandom("usg_"), k.ws, k.env, k.session, k.day, a.turns, a.in, a.out,
			a.reported, a.cached, contextTokens, contextUsed, a.contextReported, a.model, a.provider); err != nil {
			return err
		}
	}
	return tx.Commit()
}

// backfillTurnStatus projects the latest terminal/started event per turn onto
// the turn row, so a restart repairs rows left queued before the process died.
func backfillTurnStatus(ctx context.Context, database *db.DB) error {
	rows, err := database.QueryContext(ctx, `
		SELECT turn_id, type, occurred_at, COALESCE(data,'{}')
		  FROM event
		 WHERE type IN ('turn.started','turn.completed','turn.failed','turn.cancelled')
		 ORDER BY seq ASC`)
	if err != nil {
		return err
	}
	defer rows.Close()
	type state struct {
		status   string
		at       string
		errCode  string
		started  bool
		terminal bool
	}
	latest := map[string]state{}
	for rows.Next() {
		var turnID, typ, at, data string
		if err := rows.Scan(&turnID, &typ, &at, &data); err != nil {
			return err
		}
		if turnID == "" {
			continue
		}
		st := latest[turnID]
		st.at = at
		switch typ {
		case "turn.started":
			st.status = "running"
			st.started = true
		case "turn.completed":
			st.status = "succeeded"
			st.terminal = true
			st.errCode = ""
		case "turn.failed":
			st.status = "failed"
			st.terminal = true
			var payload map[string]any
			_ = json.Unmarshal([]byte(data), &payload)
			st.errCode, _ = payload["code"].(string)
		case "turn.cancelled":
			st.status = "cancelled"
			st.terminal = true
			st.errCode = ""
		}
		latest[turnID] = st
	}
	if err := rows.Err(); err != nil {
		return err
	}
	rows.Close()
	for turnID, st := range latest {
		var started, ended, errText any
		if st.started {
			started = st.at
		}
		if st.terminal {
			ended = st.at
		}
		if st.status == "failed" && st.errCode != "" {
			errText = st.errCode
		}
		if _, err := database.ExecContext(ctx, `
			UPDATE turn SET status = ?, started_at = COALESCE(?, started_at),
			                ended_at = ?, error = ?
			 WHERE id = ?`, st.status, started, ended, errText, turnID); err != nil {
			return err
		}
	}
	return nil
}

// projectTurnStatus applies one live turn event to the durable turn row.
func projectTurnStatus(ctx context.Context, database *db.DB, ev ports.Event) {
	if database == nil || ev.TurnID == "" {
		return
	}
	var status string
	var started, ended, errText any
	at := ev.OccurredAt.UTC().Format(time.RFC3339)
	switch ev.Type {
	case "turn.started":
		status, started = "running", at
	case "turn.completed":
		status, ended = "succeeded", at
	case "turn.failed":
		status, ended = "failed", at
		if code, _ := ev.Data["code"].(string); code != "" {
			errText = code
		}
	case "turn.cancelled":
		status, ended = "cancelled", at
	default:
		return
	}
	_, _ = database.ExecContext(ctx, `
		UPDATE turn SET status = ?, started_at = COALESCE(?, started_at),
		                ended_at = ?, error = ?
		 WHERE id = ? AND workspace_id = ? AND environment_id = ?`,
		status, started, ended, errText, ev.TurnID, ev.WorkspaceID, ev.EnvironmentID)
}

func nullInt64(v sql.NullInt64) any {
	if !v.Valid {
		return nil
	}
	return v.Int64
}

func boolFromData(v any) bool {
	if b, ok := v.(bool); ok {
		return b
	}
	return false
}

func stringFromData(v any) string {
	if s, ok := v.(string); ok {
		return s
	}
	return ""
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
