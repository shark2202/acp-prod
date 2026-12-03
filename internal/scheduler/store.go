package scheduler

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"strings"
	"sync"
	"time"

	"acpprod/internal/ports"
)

// triggerRow is the stored form the run loop and projections read.
type triggerRow struct {
	ID             string
	Key            string
	WorkspaceID    string
	EnvironmentID  string
	Name           string
	Type           string
	Target         string
	Schedule       string
	WebhookFilter  string
	PromptTemplate string
	PayloadMode    string
	Enabled        bool
	Completed      bool
	MisfirePolicy  string
	MaxRuns        *int64
	ExpiresAt      *time.Time
	LastRunAt      *time.Time
	NextRunAt      *time.Time
	ScheduledFor   *time.Time
	RunCount       int64
	LastError      string
	Generation     int64
	CreatedAt      time.Time
	UpdatedAt      time.Time
}

const triggerColumns = `id, key, workspace_id, environment_id, name, type, target,
	schedule, webhook_filter, prompt_template, payload_mode, enabled, completed,
	misfire_policy, max_runs, expires_at, last_run_at, next_run_at, scheduled_for,
	run_count, last_error, generation, created_at, updated_at`

func scanTrigger(scanner interface{ Scan(...any) error }) (triggerRow, error) {
	var (
		r                                         triggerRow
		name, target, schedule, filter, tmpl, pm  sql.NullString
		enabled, completed                        int
		maxRuns                                   sql.NullInt64
		expires, lastRun, nextRun, scheduled, cre sql.NullString
		lastErr                                   sql.NullString
		generation                                int64
		upd                                       string
	)
	if err := scanner.Scan(&r.ID, &r.Key, &r.WorkspaceID, &r.EnvironmentID, &name,
		&r.Type, &target, &schedule, &filter, &tmpl, &pm, &enabled, &completed,
		&r.MisfirePolicy, &maxRuns, &expires, &lastRun, &nextRun, &scheduled,
		&r.RunCount, &lastErr, &generation, &cre, &upd); err != nil {
		return triggerRow{}, err
	}
	r.Name = name.String
	r.Target = target.String
	r.Schedule = schedule.String
	r.WebhookFilter = filter.String
	r.PromptTemplate = tmpl.String
	r.PayloadMode = pm.String
	r.Enabled = enabled != 0
	r.Completed = completed != 0
	if maxRuns.Valid {
		v := maxRuns.Int64
		r.MaxRuns = &v
	}
	r.ExpiresAt = parseTimePtr(expires)
	r.LastRunAt = parseTimePtr(lastRun)
	r.NextRunAt = parseTimePtr(nextRun)
	r.ScheduledFor = parseTimePtr(scheduled)
	r.LastError = lastErr.String
	r.Generation = generation
	r.CreatedAt = mustParse(cre.String)
	r.UpdatedAt = mustParse(upd)
	return r, nil
}

func loadTriggerConn(ctx context.Context, conn *sql.Conn, id string) (triggerRow, error) {
	row := conn.QueryRowContext(ctx, `SELECT `+triggerColumns+` FROM trigger WHERE id = ?`, id)
	r, err := scanTrigger(row)
	if err == sql.ErrNoRows {
		return triggerRow{}, ports.New("trigger_not_found", "trigger "+id+" not found")
	}
	return r, err
}

func loadTrigger(ctx context.Context, db interface {
	QueryRowContext(context.Context, string, ...any) *sql.Row
}, id string) (triggerRow, error) {
	row := db.QueryRowContext(ctx, `SELECT `+triggerColumns+` FROM trigger WHERE id = ?`, id)
	r, err := scanTrigger(row)
	if err == sql.ErrNoRows {
		return triggerRow{}, &ports.Error{Code: "trigger_not_found", Message: "trigger " + id + " not found", HTTPStatus: 404}
	}
	return r, err
}

func (s *Scheduler) loadTrigger(ctx context.Context, id string) (triggerRow, error) {
	return loadTrigger(ctx, s.db, id)
}

// --- CRUD -------------------------------------------------------------------

// CreateTrigger validates and stores a trigger, materializing next_run_at for
// schedule-type triggers. It is the API/file/MCP single write path (S1).
func (s *Scheduler) CreateTrigger(ctx context.Context, env ports.EnvScope, body map[string]any) (map[string]any, error) {
	now := s.opt.Now().UTC()
	in, err := parseTriggerInput(body, now, true)
	if err != nil {
		return nil, err
	}
	id := newID("trg_")
	key := in.Key
	if key == "" {
		key = in.Name
	}
	if key == "" {
		key = id
	}
	var next, scheduled any
	if in.Spec.Kind != "" {
		nextRun, schedFor, err := materialize(now, in.Spec)
		if err != nil {
			return nil, err
		}
		next = nextRun.Format(time.RFC3339)
		scheduled = schedFor.Format(time.RFC3339)
	}
	oneShot := oneShotKind(in.Spec)
	enabled := in.Enabled
	if oneShot {
		enabled = in.Enabled
	}
	err = s.immediate(ctx, func(conn *sql.Conn) error {
		var exists int
		if err := conn.QueryRowContext(ctx,
			`SELECT COUNT(1) FROM trigger WHERE workspace_id = ? AND environment_id = ? AND key = ?`,
			env.WorkspaceID, env.EnvironmentID, key).Scan(&exists); err != nil {
			return err
		}
		if exists > 0 {
			return ports.ErrConflict
		}
		_, err := conn.ExecContext(ctx, `
			INSERT INTO trigger
			  (id, key, workspace_id, environment_id, name, type, target, schedule,
			   webhook_filter, prompt_template, payload_mode, enabled, misfire_policy,
			   max_runs, expires_at, next_run_at, scheduled_for, run_count, completed,
			   generation, created_at, updated_at)
			VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, 0, 0, 1, ?, ?)`,
			id, key, env.WorkspaceID, env.EnvironmentID, nullable(in.Name), in.Type,
			nullable(in.Target), nullable(in.Schedule), nullable(in.WebhookFilter),
			nullable(in.PromptTemplate), in.PayloadMode, boolInt(enabled),
			in.MisfirePolicy, nullableInt(in.MaxRuns), nullableTime(in.ExpiresAt),
			next, scheduled, now.Format(time.RFC3339), now.Format(time.RFC3339))
		return err
	})
	if err != nil {
		return nil, err
	}
	s.emit(ctx, env.WorkspaceID, env.EnvironmentID, "trigger.activated",
		map[string]any{"trigger_id": id, "trigger_type": in.Type, "next_run_at": stringOf(next)})
	return s.GetTrigger(ctx, env, id)
}

// UpsertTrigger projects a file config trigger definition into the canonical
// trigger table, idempotent by (workspace, environment, key). It is the A2-5
// convergence point: the file face, the API and the DB all read the same row.
//
// Re-applying an unchanged definition preserves the runtime state
// (next_run_at/scheduled_for/last_run_at/run_count/completed/last_error); a
// changed schedule re-materializes the next instant (S4).
func (s *Scheduler) UpsertTrigger(ctx context.Context, env ports.EnvScope, body map[string]any) (map[string]any, error) {
	now := s.opt.Now().UTC()
	in, err := parseTriggerInput(body, now, false)
	if err != nil {
		return nil, err
	}
	key := in.Key
	if key == "" {
		key = in.Name
	}
	if key == "" {
		return nil, validation("key is required", "/key")
	}
	in.Key = key

	var id string
	err = s.immediate(ctx, func(conn *sql.Conn) error {
		cur, found, err := loadTriggerByKeyConn(ctx, conn, env, key)
		if err != nil {
			return err
		}
		if !found {
			id = newID("trg_")
			var next, scheduled any
			if in.Spec.Kind != "" {
				nextRun, schedFor, err := materialize(now, in.Spec)
				if err != nil {
					return err
				}
				next = nextRun.Format(time.RFC3339)
				scheduled = schedFor.Format(time.RFC3339)
			}
			_, err = conn.ExecContext(ctx, `
				INSERT INTO trigger
				  (id, key, workspace_id, environment_id, name, type, target, schedule,
				   webhook_filter, prompt_template, payload_mode, enabled, misfire_policy,
				   max_runs, expires_at, next_run_at, scheduled_for, run_count, completed,
				   generation, created_at, updated_at)
				VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, 0, 0, 1, ?, ?)`,
				id, key, env.WorkspaceID, env.EnvironmentID, nullable(in.Name), in.Type,
				nullable(in.Target), nullable(in.Schedule), nullable(in.WebhookFilter),
				nullable(in.PromptTemplate), in.PayloadMode, boolInt(in.Enabled),
				in.MisfirePolicy, nullableInt(in.MaxRuns), nullableTime(in.ExpiresAt),
				next, scheduled, now.Format(time.RFC3339), now.Format(time.RFC3339))
			return err
		}

		id = cur.ID
		scheduleChanged := cur.Schedule != in.Schedule
		completed := cur.Completed
		enabled := cur.Enabled
		var next, scheduled any = nullableTime(cur.NextRunAt), nullableTime(cur.ScheduledFor)
		if scheduleChanged {
			completed = false
			enabled = in.Enabled
			if in.Spec.Kind != "" {
				nextRun, schedFor, err := materialize(now, in.Spec)
				if err != nil {
					return err
				}
				next = nextRun.Format(time.RFC3339)
				scheduled = schedFor.Format(time.RFC3339)
			} else {
				next, scheduled = nil, nil
			}
		}
		_, err = conn.ExecContext(ctx, `
			UPDATE trigger
			   SET name = ?, type = ?, target = ?, schedule = ?, webhook_filter = ?,
			       prompt_template = ?, payload_mode = ?, enabled = ?, misfire_policy = ?,
			       max_runs = ?, expires_at = ?, next_run_at = ?, scheduled_for = ?,
			       completed = ?, generation = generation + 1, updated_at = ?
			 WHERE id = ?`,
			nullable(in.Name), in.Type, nullable(in.Target), nullable(in.Schedule),
			nullable(in.WebhookFilter), nullable(in.PromptTemplate), in.PayloadMode,
			boolInt(enabled), in.MisfirePolicy, nullableInt(in.MaxRuns),
			nullableTime(in.ExpiresAt), next, scheduled, boolInt(completed),
			now.Format(time.RFC3339), id)
		return err
	})
	if err != nil {
		return nil, err
	}
	return s.GetTrigger(ctx, env, id)
}

// ValidateTrigger parses a trigger definition under the same rules
// UpsertTrigger applies, without writing. Config apply uses it to reject an
// invalid bundle (e.g. a bad schedule) before touching the authoritative media
// or projecting any earlier item in the bundle.
func (s *Scheduler) ValidateTrigger(body map[string]any) error {
	_, err := parseTriggerInput(body, s.opt.Now().UTC(), false)
	return err
}

// loadTriggerByKeyConn reads the trigger with the given natural key inside an
// open transaction. found=false (nil error) means it does not exist yet.
func loadTriggerByKeyConn(ctx context.Context, conn *sql.Conn, env ports.EnvScope, key string) (triggerRow, bool, error) {
	row := conn.QueryRowContext(ctx, `SELECT `+triggerColumns+`
		FROM trigger WHERE workspace_id = ? AND environment_id = ? AND key = ?`,
		env.WorkspaceID, env.EnvironmentID, key)
	r, err := scanTrigger(row)
	if err == sql.ErrNoRows {
		return triggerRow{}, false, nil
	}
	if err != nil {
		return triggerRow{}, false, err
	}
	return r, true, nil
}

// GetTrigger returns one trigger projection scoped to env.
func (s *Scheduler) GetTrigger(ctx context.Context, env ports.EnvScope, id string) (map[string]any, error) {
	r, err := s.loadTrigger(ctx, id)
	if err != nil {
		return nil, err
	}
	if r.WorkspaceID != env.WorkspaceID || r.EnvironmentID != env.EnvironmentID {
		return nil, &ports.Error{Code: "trigger_not_found", Message: "trigger " + id + " not found", HTTPStatus: 404}
	}
	return triggerProjection(r), nil
}

// TriggerTargetSession returns the canonical session a stored trigger targets,
// scoped to env. It is the ownership primitive the access plane uses for
// session-bound (mcp:self) callers: ownership is derived from the stored target
// with the same parse the run loop uses, never from request input. A trigger
// whose target has no explicit session (e.g. an ephemeral target) yields "".
func (s *Scheduler) TriggerTargetSession(ctx context.Context, env ports.EnvScope, id string) (string, error) {
	r, err := s.loadTrigger(ctx, id)
	if err != nil {
		return "", err
	}
	if r.WorkspaceID != env.WorkspaceID || r.EnvironmentID != env.EnvironmentID {
		return "", &ports.Error{Code: "trigger_not_found", Message: "trigger " + id + " not found", HTTPStatus: 404}
	}
	return parseTarget(r.Target).Session, nil
}

// TriggerTargetSessionValue canonicalizes a submitted target using the same
// parser as the run loop. The access plane uses it for mcp:self ownership on
// create/patch/list; malformed or non-object targets yield an empty session.
func (s *Scheduler) TriggerTargetSessionValue(ctx context.Context, env ports.EnvScope, target any) (string, error) {
	var raw string
	if text, ok := target.(string); ok {
		raw = text
	} else {
		b, err := json.Marshal(target)
		if err != nil {
			return "", err
		}
		raw = string(b)
	}
	return parseTarget(raw).Session, nil
}

// ListTriggers returns triggers in creation order for the env.
func (s *Scheduler) ListTriggers(ctx context.Context, env ports.EnvScope, limit int) ([]map[string]any, error) {
	if limit <= 0 {
		limit = 100
	}
	if limit > 1000 {
		limit = 1000
	}
	rows, err := s.db.QueryContext(ctx,
		`SELECT `+triggerColumns+` FROM trigger
		  WHERE workspace_id = ? AND environment_id = ?
		  ORDER BY created_at ASC LIMIT ?`,
		env.WorkspaceID, env.EnvironmentID, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make([]map[string]any, 0)
	for rows.Next() {
		r, err := scanTrigger(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, triggerProjection(r))
	}
	return out, rows.Err()
}

// UpdateTrigger applies a partial update. A new at/delay re-materializes the
// trigger even after completion (S4 terminal reset).
func (s *Scheduler) UpdateTrigger(ctx context.Context, env ports.EnvScope, id string, body map[string]any) (map[string]any, error) {
	now := s.opt.Now().UTC()
	var updated triggerRow
	err := s.immediate(ctx, func(conn *sql.Conn) error {
		cur, err := loadTriggerConn(ctx, conn, id)
		if err != nil {
			return err
		}
		if cur.WorkspaceID != env.WorkspaceID || cur.EnvironmentID != env.EnvironmentID {
			return &ports.Error{Code: "trigger_not_found", Message: "trigger " + id + " not found", HTTPStatus: 404}
		}
		merged, err := mergeTrigger(cur, body)
		if err != nil {
			return err
		}
		in, err := parseTriggerInput(merged, now, false)
		if err != nil {
			return err
		}
		retimed := hasScheduleRetime(body)
		var next, scheduled, lastRun any
		var completed int
		enabled := in.Enabled
		if retimed {
			if in.Spec.Kind == "" {
				return invalidSchedule("retime requires a schedule")
			}
			nextRun, schedFor, err := materialize(now, in.Spec)
			if err != nil {
				return err
			}
			next = nextRun.Format(time.RFC3339)
			scheduled = schedFor.Format(time.RFC3339)
			completed = 0
		} else {
			next = nullableTime(cur.NextRunAt)
			scheduled = nullableTime(cur.ScheduledFor)
			lastRun = nullableTime(cur.LastRunAt)
			completed = boolInt(cur.Completed)
			if cur.Completed && in.Enabled && !retimed {
				return &ports.Error{Code: "trigger_completed", Message: "completed trigger must be retimed to run again", HTTPStatus: 409}
			}
		}
		_, err = conn.ExecContext(ctx, `
			UPDATE trigger
			   SET name = ?, target = ?, schedule = ?, webhook_filter = ?,
			       prompt_template = ?, payload_mode = ?, enabled = ?, misfire_policy = ?,
			       max_runs = ?, expires_at = ?, next_run_at = ?, scheduled_for = ?,
			       last_run_at = ?, completed = ?, generation = generation + 1, updated_at = ?
			 WHERE id = ?`,
			nullable(in.Name), nullable(in.Target), nullable(in.Schedule),
			nullable(in.WebhookFilter), nullable(in.PromptTemplate), in.PayloadMode,
			boolInt(enabled), in.MisfirePolicy, nullableInt(in.MaxRuns),
			nullableTime(in.ExpiresAt), next, scheduled, lastRun, completed,
			now.Format(time.RFC3339), id)
		if err != nil {
			return err
		}
		updated, err = loadTriggerConn(ctx, conn, id)
		return err
	})
	if err != nil {
		return nil, err
	}
	return triggerProjection(updated), nil
}

// DeleteTrigger removes a trigger and its run history.
func (s *Scheduler) DeleteTrigger(ctx context.Context, env ports.EnvScope, id string) error {
	return s.immediate(ctx, func(conn *sql.Conn) error {
		cur, err := loadTriggerConn(ctx, conn, id)
		if err != nil {
			return err
		}
		if cur.WorkspaceID != env.WorkspaceID || cur.EnvironmentID != env.EnvironmentID {
			return &ports.Error{Code: "trigger_not_found", Message: "trigger " + id + " not found", HTTPStatus: 404}
		}
		if _, err := conn.ExecContext(ctx, `DELETE FROM trigger_run WHERE trigger_id = ?`, id); err != nil {
			return err
		}
		_, err = conn.ExecContext(ctx, `DELETE FROM trigger WHERE id = ?`, id)
		return err
	})
}

// RunTrigger enqueues an out-of-schedule manual run with an optional one-off
// payload (S6). The run loop picks it up on its next tick (or Wake).
func (s *Scheduler) RunTrigger(ctx context.Context, env ports.EnvScope, id string, payload map[string]any) (string, error) {
	now := s.opt.Now().UTC()
	var runID string
	err := s.immediate(ctx, func(conn *sql.Conn) error {
		cur, err := loadTriggerConn(ctx, conn, id)
		if err != nil {
			return err
		}
		if cur.WorkspaceID != env.WorkspaceID || cur.EnvironmentID != env.EnvironmentID {
			return &ports.Error{Code: "trigger_not_found", Message: "trigger " + id + " not found", HTTPStatus: 404}
		}
		runID = newID("run_")
		_, err = conn.ExecContext(ctx, `
			INSERT INTO trigger_run
			  (id, trigger_id, workspace_id, environment_id, scheduled_for, catch_up,
			   status, lease_owner, lease_expires_at, created_at)
			VALUES (?, ?, ?, ?, ?, 0, 'claimed', ?, ?, ?)`,
			runID, id, env.WorkspaceID, env.EnvironmentID, now.Format(time.RFC3339),
			s.opt.Owner, now.Add(s.opt.LeaseTTL).Unix(), now.Format(time.RFC3339))
		return err
	})
	if err != nil {
		return "", err
	}
	if payload != nil {
		s.setManualPayload(runID, payload)
	}
	s.Wake()
	return runID, nil
}

// --- input parsing ----------------------------------------------------------

type triggerInput struct {
	Name           string
	Key            string
	Type           string
	Target         string
	Schedule       string
	WebhookFilter  string
	PromptTemplate string
	PayloadMode    string
	Enabled        bool
	MisfirePolicy  string
	MaxRuns        *int64
	ExpiresAt      *time.Time
	Spec           ports.TriggerSchedule
}

func parseTriggerInput(body map[string]any, now time.Time, create bool) (triggerInput, error) {
	in := triggerInput{Enabled: true, PayloadMode: "json_block", MisfirePolicy: "skip"}
	in.Name = str(body["name"])
	in.Key = str(body["key"])
	in.Type = str(body["type"])
	in.PromptTemplate = str(body["prompt_template"])
	if v, ok := body["enabled"].(bool); ok {
		in.Enabled = v
	}
	if pm := str(body["payload_mode"]); pm != "" {
		switch pm {
		case "json_block", "template_only", "raw":
			in.PayloadMode = pm
		default:
			return in, validation("payload_mode must be json_block, template_only or raw", "/payload_mode")
		}
	}
	target, err := jsonField(body["target"], "target")
	if err != nil {
		return in, err
	}
	in.Target = target

	if in.Type == "" {
		if create {
			return in, validation("type is required", "/type")
		}
		in.Type = "manual"
	}
	switch in.Type {
	case "schedule", "webhook", "manual":
	default:
		return in, validation("type must be schedule, webhook or manual", "/type")
	}

	// Schedule block.
	sched, _ := body["schedule"].(map[string]any)
	if in.Type == "schedule" || len(sched) > 0 {
		spec, raw, err := parseSchedule(sched, now)
		if err != nil {
			return in, err
		}
		in.Spec = spec
		in.Schedule = raw
		in.MisfirePolicy = spec.MisfirePolicy
	}
	if in.Type == "schedule" && in.Schedule == "" {
		return in, invalidSchedule("schedule-type trigger requires a schedule")
	}

	// Webhook filter.
	if filter, ok := body["webhook_filter"]; ok && filter != nil {
		raw, err := jsonField(filter, "webhook_filter")
		if err != nil {
			return in, err
		}
		if err := validateWebhookFilter(filter); err != nil {
			return in, err
		}
		in.WebhookFilter = raw
	}
	if in.Type == "webhook" && in.WebhookFilter == "" {
		return in, &ports.Error{Code: "webhook_filter_invalid", Message: "webhook trigger requires webhook_filter", HTTPStatus: 422}
	}
	if in.Type != "webhook" && in.WebhookFilter != "" {
		return in, &ports.Error{Code: "webhook_filter_invalid", Message: "webhook_filter is only valid for type=webhook", HTTPStatus: 422}
	}

	if in.PromptTemplate == "" && (in.Type == "schedule" || in.Type == "webhook") {
		return in, validation("prompt_template is required", "/prompt_template")
	}
	if strings.Contains(in.PromptTemplate, "{{") && !strings.Contains(in.PromptTemplate, "}}") {
		return in, &ports.Error{Code: "invalid_prompt_template", Message: "unterminated template variable", HTTPStatus: 422}
	}

	// Optional limits block.
	if limits, ok := body["limits"].(map[string]any); ok {
		if v, ok := num(limits["max_runs"]); ok {
			if v < 1 {
				return in, validation("limits.max_runs must be >= 1", "/limits/max_runs")
			}
			n := int64(v)
			in.MaxRuns = &n
		}
		if s := str(limits["expires_at"]); s != "" {
			t, err := time.Parse(time.RFC3339, s)
			if err != nil {
				return in, validation("limits.expires_at must be RFC3339", "/limits/expires_at")
			}
			t = t.UTC()
			in.ExpiresAt = &t
		}
	}
	return in, nil
}

func parseSchedule(doc map[string]any, now time.Time) (ports.TriggerSchedule, string, error) {
	spec := ports.TriggerSchedule{Concurrency: "queue", MisfirePolicy: "skip"}
	if doc == nil {
		return spec, "", nil
	}
	out := map[string]any{}
	kinds := 0
	if v := str(doc["cron"]); v != "" {
		if _, err := parseCron(v); err != nil {
			return spec, "", invalidSchedule(err.Error())
		}
		spec.Kind, spec.Cron = "cron", v
		out["cron"] = v
		kinds++
	}
	if v, ok := num(doc["interval_seconds"]); ok && v > 0 {
		spec.Kind, spec.IntervalSeconds = "interval", int64(v)
		out["interval_seconds"] = int64(v)
		kinds++
	}
	if v := str(doc["at"]); v != "" {
		t, err := time.Parse(time.RFC3339, v)
		if err != nil {
			return spec, "", invalidSchedule("at must be RFC3339")
		}
		spec.Kind, spec.At = "at", t.UTC()
		out["at"] = t.UTC().Format(time.RFC3339)
		kinds++
	}
	if v := str(doc["delay"]); v != "" {
		d, err := parseDelay(v)
		if err != nil {
			return spec, "", invalidSchedule(err.Error())
		}
		spec.Kind, spec.Delay = "delay", d
		out["delay"] = v
		kinds++
	}
	if kinds != 1 {
		return spec, "", invalidSchedule("schedule requires exactly one of cron, interval_seconds, at or delay")
	}
	if v, ok := doc["one_shot"].(bool); ok {
		spec.OneShot = v
	}
	if c := str(doc["concurrency"]); c != "" {
		switch c {
		case "queue", "skip", "replace":
			spec.Concurrency = c
		default:
			return spec, "", invalidSchedule("concurrency must be queue, skip or replace")
		}
	}
	if m := str(doc["misfire_policy"]); m != "" {
		switch m {
		case "skip", "run_once", "run_all":
			spec.MisfirePolicy = m
		default:
			return spec, "", invalidSchedule("misfire_policy must be skip, run_once or run_all")
		}
	}
	if (spec.Kind == "at" || spec.Kind == "delay") && spec.MisfirePolicy == "run_all" {
		return spec, "", invalidSchedule("misfire_policy run_all is not allowed for at/delay schedules")
	}
	if spec.Kind == "at" || spec.Kind == "delay" {
		if v, ok := doc["one_shot"].(bool); ok && !v {
			return spec, "", invalidSchedule("at/delay imply one_shot=true; explicit false is invalid")
		}
		spec.OneShot = true
	}
	// Validate at/delay are acceptable at submission time.
	if spec.Kind == "at" && !spec.At.After(now) {
		return spec, "", invalidSchedule("at must be in the future")
	}
	if spec.Kind == "delay" && (spec.Delay < time.Second || spec.Delay > 365*24*time.Hour) {
		return spec, "", invalidSchedule("delay must be between 1s and 365d")
	}
	out["one_shot"] = oneShotKind(spec)
	out["concurrency"] = spec.Concurrency
	out["misfire_policy"] = spec.MisfirePolicy
	raw, _ := json.Marshal(out)
	return spec, string(raw), nil
}

func validateWebhookFilter(v any) error {
	m, ok := v.(map[string]any)
	if !ok {
		return &ports.Error{Code: "webhook_filter_invalid", Message: "webhook_filter must be an object", HTTPStatus: 422}
	}
	if str(m["endpoint"]) == "" && str(m["endpoint_id"]) == "" {
		return &ports.Error{Code: "webhook_filter_invalid", Message: "webhook_filter.endpoint is required", HTTPStatus: 422}
	}
	if conds, ok := m["conditions"].([]any); ok {
		for _, raw := range conds {
			cm, ok := raw.(map[string]any)
			if !ok {
				return &ports.Error{Code: "webhook_filter_invalid", Message: "condition must be an object", HTTPStatus: 422}
			}
			path := str(cm["path"])
			if !strings.HasPrefix(path, "$") {
				return &ports.Error{Code: "webhook_filter_invalid", Message: "condition path must be a JSONPath starting with $", HTTPStatus: 422}
			}
			if _, ok := cm["equals"]; !ok {
				return &ports.Error{Code: "webhook_filter_invalid", Message: "condition requires equals", HTTPStatus: 422}
			}
		}
	}
	return nil
}

// mergeTrigger overlays a partial body onto a stored trigger as a generic map.
func mergeTrigger(cur triggerRow, body map[string]any) (map[string]any, error) {
	merged := map[string]any{
		"name":            cur.Name,
		"key":             cur.Key,
		"type":            cur.Type,
		"prompt_template": cur.PromptTemplate,
		"payload_mode":    cur.PayloadMode,
		"enabled":         cur.Enabled,
	}
	if cur.Target != "" {
		var t map[string]any
		if err := json.Unmarshal([]byte(cur.Target), &t); err == nil {
			merged["target"] = t
		}
	}
	if cur.Schedule != "" {
		var s map[string]any
		if err := json.Unmarshal([]byte(cur.Schedule), &s); err == nil {
			merged["schedule"] = s
		}
	}
	if cur.WebhookFilter != "" {
		var f map[string]any
		if err := json.Unmarshal([]byte(cur.WebhookFilter), &f); err == nil {
			merged["webhook_filter"] = f
		}
	}
	limits := map[string]any{}
	if cur.MaxRuns != nil {
		limits["max_runs"] = *cur.MaxRuns
	}
	if cur.ExpiresAt != nil {
		limits["expires_at"] = cur.ExpiresAt.Format(time.RFC3339)
	}
	if len(limits) > 0 {
		merged["limits"] = limits
	}
	for k, v := range body {
		merged[k] = v
	}
	return merged, nil
}

// hasScheduleRetime reports whether a PATCH supplies a new schedule instant.
// A delay/at is only materialized when explicitly (re)submitted, so repeated
// applies or restarts never recompute an existing delay (S4).
func hasScheduleRetime(body map[string]any) bool {
	s, ok := body["schedule"].(map[string]any)
	if !ok {
		return false
	}
	if str(s["at"]) != "" || str(s["delay"]) != "" || str(s["cron"]) != "" {
		return true
	}
	if v, ok := num(s["interval_seconds"]); ok && v > 0 {
		return true
	}
	return false
}

// --- projection -------------------------------------------------------------

// triggerProjection is the canonical API/file/MCP view (S7 six state fields).
func triggerProjection(r triggerRow) map[string]any {
	out := map[string]any{
		"id":              r.ID,
		"key":             r.Key,
		"name":            r.Name,
		"type":            r.Type,
		"prompt_template": r.PromptTemplate,
		"payload_mode":    r.PayloadMode,
		"enabled":         r.Enabled,
		"completed":       r.Completed,
		"misfire_policy":  r.MisfirePolicy,
		"run_count":       r.RunCount,
		"last_error":      r.LastError,
		"generation":      r.Generation,
		"created_at":      r.CreatedAt.Format(time.RFC3339),
		"updated_at":      r.UpdatedAt.Format(time.RFC3339),
		"next_run_at":     nil,
		"scheduled_for":   nil,
		"last_run_at":     nil,
		"concurrency":     "queue",
	}
	if r.NextRunAt != nil {
		out["next_run_at"] = r.NextRunAt.Format(time.RFC3339)
	}
	if r.ScheduledFor != nil {
		out["scheduled_for"] = r.ScheduledFor.Format(time.RFC3339)
	}
	if r.LastRunAt != nil {
		out["last_run_at"] = r.LastRunAt.Format(time.RFC3339)
	}
	if r.MaxRuns != nil {
		out["max_runs"] = *r.MaxRuns
	}
	if r.ExpiresAt != nil {
		out["expires_at"] = r.ExpiresAt.Format(time.RFC3339)
	}
	out["target"] = jsonOrRaw(r.Target)
	out["schedule"] = jsonOrRaw(r.Schedule)
	out["webhook_filter"] = jsonOrRaw(r.WebhookFilter)
	if s, ok := out["schedule"].(map[string]any); ok {
		if c := str(s["concurrency"]); c != "" {
			out["concurrency"] = c
		}
	}
	return out
}

func jsonOrRaw(raw string) any {
	if raw == "" {
		return nil
	}
	var v any
	if err := json.Unmarshal([]byte(raw), &v); err == nil {
		return v
	}
	return raw
}

// --- manual payload cache ---------------------------------------------------

var manualPayload = struct {
	sync.Mutex
	m map[string]map[string]any
}{m: map[string]map[string]any{}}

func (s *Scheduler) setManualPayload(runID string, payload map[string]any) {
	manualPayload.Lock()
	manualPayload.m[runID] = payload
	manualPayload.Unlock()
}

func (s *Scheduler) takeManualPayload(runID string) map[string]any {
	manualPayload.Lock()
	defer manualPayload.Unlock()
	p := manualPayload.m[runID]
	delete(manualPayload.m, runID)
	return p
}

// --- generic helpers --------------------------------------------------------

func validation(msg, pointer string) error {
	return &ports.Error{Code: "validation_failed", Message: msg, HTTPStatus: 422, Pointers: []string{pointer}}
}

func str(v any) string {
	if s, ok := v.(string); ok {
		return s
	}
	return ""
}

func num(v any) (float64, bool) {
	switch n := v.(type) {
	case float64:
		return n, true
	case int:
		return float64(n), true
	case int64:
		return float64(n), true
	case json.Number:
		f, err := n.Float64()
		return f, err == nil
	}
	return 0, false
}

func jsonField(v any, name string) (string, error) {
	if v == nil {
		return "", nil
	}
	raw, err := json.Marshal(v)
	if err != nil {
		return "", &ports.Error{Code: "validation_failed", Message: "invalid " + name, HTTPStatus: 422, Pointers: []string{"/" + name}}
	}
	return string(raw), nil
}

func nullableInt(v *int64) any {
	if v == nil {
		return nil
	}
	return *v
}

func nullableTime(t *time.Time) any {
	if t == nil {
		return nil
	}
	return t.UTC().Format(time.RFC3339)
}

func mustParse(s string) time.Time {
	t, _ := time.Parse(time.RFC3339, s)
	return t
}

func stringOf(v any) string {
	if s, ok := v.(string); ok {
		return s
	}
	return ""
}

var _ = fmt.Sprintf
