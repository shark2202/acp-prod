package scheduler

import (
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"time"

	"acpprod/internal/platform/db"
	"acpprod/internal/ports"
)

// Options configures the scheduler's lease and misfire behaviour. Zero values
// take the documented defaults.
type Options struct {
	// LeaseTTL is how long a claimed run stays reserved for its owner. Default 30s.
	LeaseTTL time.Duration
	// LateTolerance is how far past scheduled_for a claim may be before the run
	// is treated as a misfire. Default 5s.
	LateTolerance time.Duration
	// MaxCatchUp caps run_all catch-up executions per claim. Default and hard
	// cap 10 (detailed-design/scheduler.md S3).
	MaxCatchUp int
	// Owner identifies this scheduler instance in lease columns. Default is a
	// random per-process token.
	Owner string
	// Now is injectable for tests. Default time.Now.
	Now func() time.Time
	// Events receives trigger.* lifecycle events (best effort).
	Events ports.EventLog
}

func (o *Options) defaults() {
	if o.LeaseTTL <= 0 {
		o.LeaseTTL = 30 * time.Second
	}
	if o.LateTolerance <= 0 {
		o.LateTolerance = 5 * time.Second
	}
	if o.MaxCatchUp <= 0 || o.MaxCatchUp > 10 {
		o.MaxCatchUp = 10
	}
	if o.Owner == "" {
		o.Owner = newID("sched_")
	}
	if o.Now == nil {
		o.Now = time.Now
	}
}

// Scheduler is the SQLite-backed Trigger scheduler. It implements
// ports.Scheduler (Next/ClaimDue/Complete/Reload) and also owns trigger CRUD,
// manual runs and the run loop. It is constructed once by the composition root.
type Scheduler struct {
	db  *db.DB
	opt Options

	// wake nudges the run loop after a manual RunTrigger.
	wake chan struct{}
}

var _ ports.Scheduler = (*Scheduler)(nil)

// New builds a Scheduler over the shared, already-migrated database.
func New(database *db.DB, opt Options) *Scheduler {
	opt.defaults()
	return &Scheduler{db: database, opt: opt, wake: make(chan struct{}, 1)}
}

// Wake nudges the run loop to run a pass immediately after a manual enqueue.
func (s *Scheduler) Wake() {
	select {
	case s.wake <- struct{}{}:
	default:
	}
}

// Next returns the first scheduled instant strictly after from. A terminal
// schedule (at/delay/one-shot) returns the zero time, meaning "no next run".
func (s *Scheduler) Next(ctx context.Context, spec ports.TriggerSchedule, from time.Time) (time.Time, error) {
	if err := ctx.Err(); err != nil {
		return time.Time{}, err
	}
	from = from.UTC()
	switch spec.Kind {
	case "cron":
		parsed, err := parseCron(spec.Cron)
		if err != nil {
			return time.Time{}, invalidSchedule(err.Error())
		}
		return nextCron(parsed, from)
	case "interval":
		if spec.IntervalSeconds <= 0 {
			return time.Time{}, invalidSchedule("interval_seconds must be > 0")
		}
		return from.Add(time.Duration(spec.IntervalSeconds) * time.Second), nil
	case "at":
		if spec.At.After(from) {
			return spec.At.UTC(), nil
		}
		return time.Time{}, nil
	case "delay":
		return time.Time{}, nil
	default:
		return time.Time{}, invalidSchedule("unknown schedule kind " + spec.Kind)
	}
}

// ClaimDue atomically claims trigger rows whose next_run_at is due and inserts
// one trigger_run per execution to perform. It advances next_run_at past now so
// a crash after claim cannot re-claim the same instant; the persisted run rows
// are recovered on restart (A2-3 no-loss/no-double-run).
func (s *Scheduler) ClaimDue(ctx context.Context, now time.Time, limit int) ([]ports.TriggerRun, error) {
	if limit <= 0 {
		limit = 50
	}
	now = now.UTC()
	var out []ports.TriggerRun
	err := s.immediate(ctx, func(conn *sql.Conn) error {
		rows, err := conn.QueryContext(ctx, `
			SELECT id, workspace_id, environment_id, type, schedule, misfire_policy,
			       enabled, completed, max_runs, expires_at, next_run_at, scheduled_for,
			       run_count
			  FROM trigger
			 WHERE enabled = 1 AND completed = 0
			   AND next_run_at IS NOT NULL AND next_run_at <= ?
			 ORDER BY next_run_at ASC
			 LIMIT ?`, now.Format(time.RFC3339), limit)
		if err != nil {
			return err
		}
		type due struct {
			row dueRow
		}
		var dueds []due
		for rows.Next() {
			r, err := scanDue(rows)
			if err != nil {
				rows.Close()
				return err
			}
			dueds = append(dueds, due{row: r})
		}
		if err := rows.Err(); err != nil {
			rows.Close()
			return err
		}
		rows.Close()

		for _, d := range dueds {
			runs, nextAfter, lastFor, err := s.planClaim(d.row, now)
			if err != nil {
				return err
			}
			for _, r := range runs {
				if _, err := conn.ExecContext(ctx, `
					INSERT INTO trigger_run
					  (id, trigger_id, workspace_id, environment_id, scheduled_for,
					   catch_up, status, lease_owner, lease_expires_at, created_at)
					VALUES (?, ?, ?, ?, ?, ?, 'claimed', ?, ?, ?)`,
					r.ID, r.TriggerID, d.row.WorkspaceID, d.row.EnvironmentID,
					r.ScheduledFor.UTC().Format(time.RFC3339), boolInt(r.CatchUp),
					s.opt.Owner, now.Add(s.opt.LeaseTTL).Unix(),
					now.Format(time.RFC3339)); err != nil {
					return err
				}
			}
			// A terminal schedule (one-shot or no further instant) sets
			// next_run_at NULL so it cannot be re-claimed; completion is
			// recorded by markInjected after the turn is actually enqueued so a
			// crash cannot silently swallow the run (A2-3).
			var next any
			if !nextAfter.IsZero() {
				next = nextAfter.UTC().Format(time.RFC3339)
			}
			if _, err := conn.ExecContext(ctx, `
				UPDATE trigger
				   SET next_run_at = ?, scheduled_for = ?, updated_at = ?
				 WHERE id = ?`,
				next, lastFor.UTC().Format(time.RFC3339),
				now.Format(time.RFC3339), d.row.ID); err != nil {
				return err
			}
			out = append(out, runs...)
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return out, nil
}

// Complete records the terminal outcome of a run and frees its lease.
func (s *Scheduler) Complete(ctx context.Context, runID string, res ports.RunResult) error {
	if res.Status == "" {
		res.Status = "succeeded"
	}
	now := s.opt.Now().UTC()
	return s.immediate(ctx, func(conn *sql.Conn) error {
		var triggerID string
		if err := conn.QueryRowContext(ctx,
			`SELECT trigger_id FROM trigger_run WHERE id = ?`, runID).Scan(&triggerID); err != nil {
			if err == sql.ErrNoRows {
				return ports.New("trigger_run_not_found", "run "+runID+" not found")
			}
			return err
		}
		if _, err := conn.ExecContext(ctx, `
			UPDATE trigger_run
			   SET status = ?, error = ?, finished_at = ?,
			       lease_owner = NULL, lease_expires_at = NULL
			 WHERE id = ?`,
			res.Status, nullable(res.Error), now.Format(time.RFC3339), runID); err != nil {
			return err
		}
		if res.Status == "failed" && res.Error != "" {
			_, err := conn.ExecContext(ctx,
				`UPDATE trigger SET last_error = ?, updated_at = ? WHERE id = ?`,
				res.Error, now.Format(time.RFC3339), triggerID)
			return err
		}
		return nil
	})
}

// Reload recomputes next_run_at for a trigger whose definition changed. It is
// idempotent: delay/at schedules that already materialized keep their stored
// instant (S4 "重启/重复 apply 不重算").
func (s *Scheduler) Reload(ctx context.Context, triggerID string) error {
	now := s.opt.Now().UTC()
	return s.immediate(ctx, func(conn *sql.Conn) error {
		row, err := loadTriggerConn(ctx, conn, triggerID)
		if err != nil {
			return err
		}
		if row.Completed || !row.Enabled {
			return nil
		}
		if row.NextRunAt != nil {
			return nil
		}
		spec, err := scheduleFromRaw(row.Schedule)
		if err != nil {
			return err
		}
		next, sched, err := materialize(now, spec)
		if err != nil {
			return err
		}
		if next.IsZero() {
			return nil
		}
		_, err = conn.ExecContext(ctx, `
			UPDATE trigger SET next_run_at = ?, scheduled_for = ?, updated_at = ? WHERE id = ?`,
			next.Format(time.RFC3339), sched.Format(time.RFC3339),
			now.Format(time.RFC3339), triggerID)
		return err
	})
}

// --- claim planning ---------------------------------------------------------

type dueRow struct {
	ID                string
	WorkspaceID       string
	EnvironmentID     string
	Type              string
	Schedule          string
	MisfirePolicy     string
	Enabled           bool
	Completed         bool
	MaxRuns           *int64
	ExpiresAt         *time.Time
	NextRunAt         *time.Time
	ScheduledFor      *time.Time
	RunCount          int64
	OneShot           bool
	TriggerSchedule   ports.TriggerSchedule
	MaterializedDelay bool
}

func scanDue(scanner interface{ Scan(...any) error }) (dueRow, error) {
	var (
		r                                            dueRow
		maxRuns                                      sql.NullInt64
		expiresAt, nextRunAt, scheduledFor           sql.NullString
		enabled, completed                           int
		scheduleRaw, misfirePolicy, typ, ws, env, id string
		runCount                                     int64
	)
	if err := scanner.Scan(&id, &ws, &env, &typ, &scheduleRaw, &misfirePolicy,
		&enabled, &completed, &maxRuns, &expiresAt, &nextRunAt, &scheduledFor, &runCount); err != nil {
		return dueRow{}, err
	}
	r = dueRow{ID: id, WorkspaceID: ws, EnvironmentID: env, Type: typ,
		Schedule: scheduleRaw, MisfirePolicy: misfirePolicy,
		Enabled: enabled != 0, Completed: completed != 0, RunCount: runCount}
	if maxRuns.Valid {
		v := maxRuns.Int64
		r.MaxRuns = &v
	}
	r.ExpiresAt = parseTimePtr(expiresAt)
	r.NextRunAt = parseTimePtr(nextRunAt)
	r.ScheduledFor = parseTimePtr(scheduledFor)
	spec, err := scheduleFromRaw(scheduleRaw)
	if err != nil {
		return dueRow{}, err
	}
	r.TriggerSchedule = spec
	r.OneShot = oneShotKind(spec)
	return r, nil
}

// planClaim decides which executions the due trigger owes now and returns the
// next_run_at to store (zero for terminal schedules).
func (s *Scheduler) planClaim(r dueRow, now time.Time) ([]ports.TriggerRun, time.Time, time.Time, error) {
	spec := r.TriggerSchedule
	start := now
	if r.NextRunAt != nil {
		start = r.NextRunAt.UTC()
	}
	if r.ScheduledFor != nil && r.ScheduledFor.Before(start) {
		start = r.ScheduledFor.UTC()
	}
	late := now.Sub(start) > s.opt.LateTolerance
	instants := []time.Time{start}
	if late && spec.MisfirePolicy == "run_all" && !oneShotKind(spec) {
		t := start
		for len(instants) < s.opt.MaxCatchUp {
			next, err := s.Next(context.Background(), spec, t)
			if err != nil || next.IsZero() || next.After(now) || !next.After(t) {
				break
			}
			instants = append(instants, next)
			t = next
		}
	}
	var runs []ports.TriggerRun
	for i, inst := range instants {
		catchUp := false
		if i > 0 {
			catchUp = true
		} else if late && spec.MisfirePolicy == "run_once" {
			catchUp = true
		}
		runs = append(runs, ports.TriggerRun{
			ID:           newID("run_"),
			TriggerID:    r.ID,
			ScheduledFor: inst.UTC().Truncate(time.Second),
			CatchUp:      catchUp,
		})
	}
	// Advance past every instant at or before now so this claim is not repeated.
	t := start
	var nextAfter time.Time
	for {
		next, err := s.Next(context.Background(), spec, t)
		if err != nil {
			return nil, time.Time{}, time.Time{}, err
		}
		if next.IsZero() {
			break
		}
		if next.After(now) {
			nextAfter = next
			break
		}
		t = next
	}
	lastFor := instants[len(instants)-1]
	return runs, nextAfter, lastFor, nil
}

// --- projection + schedule parsing -----------------------------------------

// scheduleFromRaw decodes the stored schedule JSON into a TriggerSchedule.
func scheduleFromRaw(raw string) (ports.TriggerSchedule, error) {
	spec := ports.TriggerSchedule{Concurrency: "queue", MisfirePolicy: "skip"}
	if raw == "" {
		return spec, nil
	}
	var doc struct {
		Cron            string `json:"cron"`
		IntervalSeconds int64  `json:"interval_seconds"`
		At              string `json:"at"`
		Delay           string `json:"delay"`
		OneShot         bool   `json:"one_shot"`
		Concurrency     string `json:"concurrency"`
		MisfirePolicy   string `json:"misfire_policy"`
	}
	if err := json.Unmarshal([]byte(raw), &doc); err != nil {
		return spec, invalidSchedule("invalid schedule JSON")
	}
	switch {
	case doc.Cron != "":
		spec.Kind = "cron"
		spec.Cron = doc.Cron
	case doc.IntervalSeconds > 0:
		spec.Kind = "interval"
		spec.IntervalSeconds = doc.IntervalSeconds
	case doc.At != "":
		t, err := time.Parse(time.RFC3339, doc.At)
		if err != nil {
			return spec, invalidSchedule("invalid at timestamp")
		}
		spec.Kind = "at"
		spec.At = t.UTC()
	case doc.Delay != "":
		d, err := parseDelay(doc.Delay)
		if err != nil {
			return spec, invalidSchedule(err.Error())
		}
		spec.Kind = "delay"
		spec.Delay = d
	}
	spec.OneShot = doc.OneShot
	if doc.Concurrency != "" {
		spec.Concurrency = doc.Concurrency
	}
	if doc.MisfirePolicy != "" {
		spec.MisfirePolicy = doc.MisfirePolicy
	}
	return spec, nil
}

func oneShotKind(spec ports.TriggerSchedule) bool {
	return spec.OneShot || spec.Kind == "at" || spec.Kind == "delay"
}

// materialize computes the first run instant and scheduled_for for a schedule
// at creation/apply time.
func materialize(now time.Time, spec ports.TriggerSchedule) (time.Time, time.Time, error) {
	now = now.UTC().Truncate(time.Second)
	switch spec.Kind {
	case "cron":
		parsed, err := parseCron(spec.Cron)
		if err != nil {
			return time.Time{}, time.Time{}, invalidSchedule(err.Error())
		}
		n, err := nextCron(parsed, now)
		if err != nil {
			return time.Time{}, time.Time{}, invalidSchedule(err.Error())
		}
		return n, n, nil
	case "interval":
		if spec.IntervalSeconds <= 0 {
			return time.Time{}, time.Time{}, invalidSchedule("interval_seconds must be > 0")
		}
		n := now.Add(time.Duration(spec.IntervalSeconds) * time.Second)
		return n, n, nil
	case "at":
		at := spec.At.UTC().Truncate(time.Second)
		if !at.After(now) {
			return time.Time{}, time.Time{}, invalidSchedule("at must be in the future")
		}
		return at, at, nil
	case "delay":
		if spec.Delay < time.Second || spec.Delay > 365*24*time.Hour {
			return time.Time{}, time.Time{}, invalidSchedule("delay must be between 1s and 365d")
		}
		n := now.Add(spec.Delay)
		return n, n, nil
	default:
		return time.Time{}, time.Time{}, invalidSchedule("schedule requires exactly one of cron, interval_seconds, at or delay")
	}
}

// parseDelay accepts Go durations plus the `d` (24h) suffix used by config.
func parseDelay(raw string) (time.Duration, error) {
	if raw == "" {
		return 0, fmt.Errorf("empty delay")
	}
	if d, err := time.ParseDuration(raw); err == nil {
		return d, nil
	}
	if len(raw) > 1 && raw[len(raw)-1] == 'd' {
		var days float64
		if _, err := fmt.Sscanf(raw[:len(raw)-1], "%f", &days); err == nil && days > 0 {
			return time.Duration(days * 24 * float64(time.Hour)), nil
		}
	}
	return 0, fmt.Errorf("invalid duration %q", raw)
}

func invalidSchedule(msg string) error {
	return &ports.Error{Code: "invalid_schedule", Message: msg, HTTPStatus: 422}
}

// --- low-level helpers ------------------------------------------------------

func (s *Scheduler) immediate(ctx context.Context, fn func(conn *sql.Conn) error) error {
	conn, err := s.db.Conn(ctx)
	if err != nil {
		return err
	}
	defer conn.Close()
	if _, err := conn.ExecContext(ctx, "BEGIN IMMEDIATE"); err != nil {
		return err
	}
	if err := fn(conn); err != nil {
		_, _ = conn.ExecContext(ctx, "ROLLBACK")
		return err
	}
	if _, err := conn.ExecContext(ctx, "COMMIT"); err != nil {
		_, _ = conn.ExecContext(ctx, "ROLLBACK")
		return err
	}
	return nil
}

func (s *Scheduler) emit(ctx context.Context, ws, env, typ string, data map[string]any) {
	if s.opt.Events == nil || ws == "" {
		return
	}
	cctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 2*time.Second)
	defer cancel()
	_, _ = s.opt.Events.Append(cctx, []ports.Event{{
		WorkspaceID: ws, EnvironmentID: env, Type: typ, Data: data,
	}})
}

func parseTimePtr(v sql.NullString) *time.Time {
	if !v.Valid || v.String == "" {
		return nil
	}
	if t, err := time.Parse(time.RFC3339, v.String); err == nil {
		u := t.UTC()
		return &u
	}
	return nil
}

func nullable(s string) any {
	if s == "" {
		return nil
	}
	return s
}

func boolInt(b bool) int {
	if b {
		return 1
	}
	return 0
}

func newID(prefix string) string {
	var b [12]byte
	if _, err := rand.Read(b[:]); err != nil {
		panic("scheduler: entropy source failed: " + err.Error())
	}
	return prefix + hex.EncodeToString(b[:])
}
