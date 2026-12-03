package scheduler

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"regexp"
	"strings"
	"time"

	"acpprod/internal/ports"
)

// Injector is the minimal supervisor surface the run loop needs: enqueue a
// turn into a session and return its id. The concrete supervisor satisfies it.
type Injector interface {
	Prompt(ctx context.Context, sessionID string, in ports.TurnInput) (ports.TurnID, error)
}

// Supervisors that expose these diagnostics enable the concurrency policies and
// the ephemeral target without widening the core Injector interface.
type snapshotter interface {
	Snapshot(ctx context.Context, sessionID string) (ports.SessionSnapshot, error)
}

type activeTurner interface {
	ActiveTurn(sessionID string) (string, bool)
}

type canceler interface {
	Cancel(ctx context.Context, turnID string) error
}

type ensurer interface {
	Ensure(ctx context.Context, spec ports.SessionSpec) (ports.SessionHandle, error)
}

// Start runs the scheduling loop until ctx is cancelled. It returns a function
// that stops the loop and waits for it. errs receives non-fatal step errors so
// the composition root can log them without stopping the scheduler.
func (s *Scheduler) Start(ctx context.Context, inj Injector, interval time.Duration, errs func(error)) func() {
	if interval <= 0 {
		interval = time.Second
	}
	runCtx, cancel := context.WithCancel(ctx)
	done := make(chan struct{})
	go func() {
		defer close(done)
		// Recover runs claimed before a restart before the first tick (A2-3).
		if err := s.RecoverPending(runCtx, inj); err != nil && errs != nil {
			errs(err)
		}
		ticker := time.NewTicker(interval)
		defer ticker.Stop()
		for {
			select {
			case <-runCtx.Done():
				return
			case <-s.wake:
			case <-ticker.C:
			}
			if err := s.Step(runCtx, inj); err != nil && errs != nil {
				errs(err)
			}
		}
	}()
	return func() {
		cancel()
		<-done
	}
}

// Step performs one scheduling pass: recover leases this instance owns (or that
// expired), claim due triggers, and drive each run.
func (s *Scheduler) Step(ctx context.Context, inj Injector) error {
	if err := s.recoverOwned(ctx, inj); err != nil {
		return err
	}
	runs, err := s.ClaimDue(ctx, s.opt.Now().UTC(), 100)
	if err != nil {
		return err
	}
	for _, run := range runs {
		if err := s.drive(ctx, inj, run); err != nil {
			return err
		}
	}
	return nil
}

// RecoverPending drives every run that was claimed or left mid-injection before
// a restart. A run already recorded in the durable turn table is linked rather
// than re-enqueued, so the same logical run executes at most once (A2-3).
func (s *Scheduler) RecoverPending(ctx context.Context, inj Injector) error {
	now := s.opt.Now().UTC()
	if err := s.immediate(ctx, func(conn *sql.Conn) error {
		_, err := conn.ExecContext(ctx,
			`UPDATE trigger_run SET lease_owner = ?, lease_expires_at = ?
			  WHERE status IN ('claimed', 'injecting')`,
			s.opt.Owner, now.Add(s.opt.LeaseTTL).Unix())
		return err
	}); err != nil {
		return err
	}
	return s.recoverOwned(ctx, inj)
}

func (s *Scheduler) recoverOwned(ctx context.Context, inj Injector) error {
	now := s.opt.Now().UTC()
	rows, err := s.db.QueryContext(ctx,
		`SELECT `+triggerRunColumns+` FROM trigger_run
		  WHERE status IN ('claimed', 'injecting')
		    AND (lease_owner = ? OR lease_expires_at IS NULL OR lease_expires_at < ?)
		  ORDER BY created_at ASC LIMIT 100`,
		s.opt.Owner, now.Unix())
	if err != nil {
		return err
	}
	var runs []ports.TriggerRun
	for rows.Next() {
		r, err := scanRun(rows)
		if err != nil {
			rows.Close()
			return err
		}
		runs = append(runs, r)
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return err
	}
	rows.Close()
	for _, run := range runs {
		if err := s.recoverOne(ctx, inj, run); err != nil {
			return err
		}
	}
	return nil
}

// recoverOne links an already-enqueued run or drives a run that never reached
// the queue.
func (s *Scheduler) recoverOne(ctx context.Context, inj Injector, run ports.TriggerRun) error {
	status, sessionID, err := s.lookupRunState(ctx, run.ID)
	if err != nil {
		return err
	}
	if status == "injecting" && sessionID != "" {
		if tid, ok, err := s.lookupTurn(ctx, sessionID, "trigger_run:"+run.ID); err != nil {
			return err
		} else if ok {
			row, err := s.loadTrigger(ctx, run.TriggerID)
			if err != nil {
				return err
			}
			return s.markInjected(ctx, row, run, tid, s.opt.Now().UTC())
		}
	}
	return s.drive(ctx, inj, run)
}

// lookupRunState reads the columns the recovery decision needs.
func (s *Scheduler) lookupRunState(ctx context.Context, runID string) (status, sessionID string, err error) {
	var sess sql.NullString
	err = s.db.QueryRowContext(ctx,
		`SELECT status, session_id FROM trigger_run WHERE id = ?`, runID).
		Scan(&status, &sess)
	return status, sess.String, err
}

// lookupTurn checks the durable turn table for an idempotency key. The
// supervisor persists a row per enqueued turn (session_id, idempotency_key is
// UNIQUE), so its presence proves the run was already enqueued.
func (s *Scheduler) lookupTurn(ctx context.Context, sessionID, idemKey string) (string, bool, error) {
	var turnID string
	err := s.db.QueryRowContext(ctx,
		`SELECT id FROM turn WHERE session_id = ? AND idempotency_key = ?`,
		sessionID, idemKey).Scan(&turnID)
	if err == sql.ErrNoRows {
		return "", false, nil
	}
	if err != nil {
		return "", false, err
	}
	return turnID, true, nil
}

const triggerRunColumns = `id, trigger_id, scheduled_for, catch_up`

func scanRun(scanner interface{ Scan(...any) error }) (ports.TriggerRun, error) {
	var (
		r         ports.TriggerRun
		scheduled sql.NullString
		catchUp   int
	)
	if err := scanner.Scan(&r.ID, &r.TriggerID, &scheduled, &catchUp); err != nil {
		return ports.TriggerRun{}, err
	}
	if t := parseTimePtr(scheduled); t != nil {
		r.ScheduledFor = *t
	}
	r.CatchUp = catchUp != 0
	return r, nil
}

// drive injects one claimed run and records the terminal outcome.
func (s *Scheduler) drive(ctx context.Context, inj Injector, run ports.TriggerRun) error {
	row, err := s.loadTrigger(ctx, run.TriggerID)
	if err != nil {
		return s.Complete(ctx, run.ID, ports.RunResult{Status: "failed", Error: "trigger_not_found"})
	}
	now := s.opt.Now().UTC()
	if !row.Enabled || row.Completed {
		return s.Complete(ctx, run.ID, ports.RunResult{Status: "skipped", Error: "trigger_inactive"})
	}
	if row.ExpiresAt != nil && !now.Before(*row.ExpiresAt) {
		s.deactivate(ctx, row, "expires_at")
		return s.Complete(ctx, run.ID, ports.RunResult{Status: "skipped", Error: "expired"})
	}
	if row.MaxRuns != nil && row.RunCount >= *row.MaxRuns {
		s.deactivate(ctx, row, "max_runs")
		return s.Complete(ctx, run.ID, ports.RunResult{Status: "skipped", Error: "max_runs"})
	}

	target := parseTarget(row.Target)
	sessionID := target.Session
	createdEphemeral := false
	if target.Kind == "ephemeral" {
		if e, ok := inj.(ensurer); ok {
			h, err := e.Ensure(ctx, ports.SessionSpec{
				WorkspaceID:      row.WorkspaceID,
				EnvironmentID:    row.EnvironmentID,
				AgentKey:         target.Agent,
				Mode:             "managed",
				Workdir:          target.Workdir,
				PermissionPolicy: target.PermissionPolicy,
			})
			if err != nil {
				s.emit(ctx, row.WorkspaceID, row.EnvironmentID, "trigger.run_failed",
					map[string]any{"run_id": run.ID, "code": "provision_failed"})
				return s.Complete(ctx, run.ID, ports.RunResult{Status: "failed", Error: "provision_failed"})
			}
			sessionID = h.SessionID
			createdEphemeral = true
		} else {
			return s.Complete(ctx, run.ID, ports.RunResult{Status: "failed", Error: "ephemeral_unsupported"})
		}
	}
	if sessionID == "" {
		return s.Complete(ctx, run.ID, ports.RunResult{Status: "failed", Error: "target_session_required"})
	}

	// Concurrency policy only applies to resident sessions.
	spec, _ := scheduleFromRaw(row.Schedule)
	if !createdEphemeral && s.sessionBusy(ctx, inj, sessionID) {
		switch spec.Concurrency {
		case "skip":
			s.emit(ctx, row.WorkspaceID, row.EnvironmentID, "trigger.skipped",
				map[string]any{"trigger_id": row.ID, "run_id": run.ID, "reason": "session_busy"})
			return s.Complete(ctx, run.ID, ports.RunResult{Status: "skipped", Error: "session_busy"})
		case "replace":
			if at, ok := inj.(activeTurner); ok {
				if tid, running := at.ActiveTurn(sessionID); running {
					if c, ok := inj.(canceler); ok {
						_ = c.Cancel(ctx, tid)
					}
				}
			}
		}
	}

	payload := s.takeManualPayload(run.ID)
	text := renderEnvelope(row, run, payload)
	// Persist "injecting" before enqueueing so recovery can distinguish a run
	// that may already be in the queue from one that has not started (A2-3).
	if err := s.markInjecting(ctx, run.ID, sessionID); err != nil {
		return err
	}
	tid, err := inj.Prompt(ctx, sessionID, ports.TurnInput{
		Text:           text,
		Source:         "trigger",
		IdempotencyKey: "trigger_run:" + run.ID,
		TraceID:        run.ID,
	})
	if err != nil {
		s.emit(ctx, row.WorkspaceID, row.EnvironmentID, "trigger.run_failed",
			map[string]any{"run_id": run.ID, "code": codeOf(err)})
		return s.Complete(ctx, run.ID, ports.RunResult{Status: "failed", Error: codeOf(err)})
	}
	if err := s.markInjected(ctx, row, run, string(tid), now); err != nil {
		return err
	}
	// An ephemeral session must outlive the turn it was provisioned for, so it
	// is not closed here; its lifetime is bounded by session TTL/GC.
	return s.Complete(ctx, run.ID, ports.RunResult{Status: "succeeded"})
}

// markInjecting durably records that a run is about to be enqueued, along with
// the target session, so a crash before the terminal write is recoverable.
func (s *Scheduler) markInjecting(ctx context.Context, runID, sessionID string) error {
	return s.immediate(ctx, func(conn *sql.Conn) error {
		_, err := conn.ExecContext(ctx,
			`UPDATE trigger_run SET status = 'injecting', session_id = ? WHERE id = ?`,
			nullable(sessionID), runID)
		return err
	})
}

// markInjected records the enqueue in the same write path that advances the
// run_count and terminal state (one-shot / max_runs).
func (s *Scheduler) markInjected(ctx context.Context, row triggerRow, run ports.TriggerRun, turnID string, now time.Time) error {
	var (
		count     int64
		completed bool
		reason    string
	)
	// Events are emitted after COMMIT, never inside the write transaction: the
	// single-connection SQLite writer would otherwise self-block every event
	// append until its timeout while the transaction holds the connection.
	err := s.immediate(ctx, func(conn *sql.Conn) error {
		if _, err := conn.ExecContext(ctx,
			`UPDATE trigger_run SET status = 'injected', turn_id = ? WHERE id = ?`,
			nullable(turnID), run.ID); err != nil {
			return err
		}
		cur, err := loadTriggerConn(ctx, conn, row.ID)
		if err != nil {
			return err
		}
		count = cur.RunCount + 1
		completed = cur.Completed
		enabled := cur.Enabled
		spec, _ := scheduleFromRaw(cur.Schedule)
		switch {
		case oneShotKind(spec):
			completed, enabled, reason = true, false, "one_shot"
		case cur.MaxRuns != nil && count >= *cur.MaxRuns:
			completed, enabled, reason = true, false, "max_runs"
		case cur.ExpiresAt != nil && !now.Before(*cur.ExpiresAt):
			completed, enabled, reason = true, false, "expires_at"
		}
		_, err = conn.ExecContext(ctx, `
			UPDATE trigger
			   SET run_count = ?, last_run_at = ?, completed = ?, enabled = ?, updated_at = ?
			 WHERE id = ?`,
			count, now.Format(time.RFC3339), boolInt(completed), boolInt(enabled),
			now.Format(time.RFC3339), row.ID)
		return err
	})
	if err != nil {
		return err
	}
	s.emit(ctx, row.WorkspaceID, row.EnvironmentID, "trigger.fired",
		map[string]any{"trigger_id": row.ID, "run_id": run.ID, "turn_id": turnID,
			"scheduled_for": run.ScheduledFor.Format(time.RFC3339), "catch_up": run.CatchUp})
	if completed {
		s.emit(ctx, row.WorkspaceID, row.EnvironmentID, "trigger.completed",
			map[string]any{"trigger_id": row.ID, "run_count": count, "reason": reason})
		if reason == "max_runs" {
			// FR-MCP7: the budget pause is observable at the moment the
			// trigger is automatically deactivated, not only on the next run.
			s.emit(ctx, row.WorkspaceID, row.EnvironmentID, "trigger.paused_budget",
				map[string]any{"trigger_id": row.ID, "reason": reason, "run_count": count})
		}
	}
	return nil
}

func (s *Scheduler) deactivate(ctx context.Context, row triggerRow, reason string) {
	now := s.opt.Now().UTC()
	_ = s.immediate(ctx, func(conn *sql.Conn) error {
		_, err := conn.ExecContext(ctx,
			`UPDATE trigger SET enabled = 0, completed = 1, updated_at = ? WHERE id = ?`,
			now.Format(time.RFC3339), row.ID)
		return err
	})
	eventType := "trigger.deactivated"
	if reason == "max_runs" {
		eventType = "trigger.paused_budget"
	}
	s.emit(ctx, row.WorkspaceID, row.EnvironmentID, eventType,
		map[string]any{"trigger_id": row.ID, "reason": reason})
}

func (s *Scheduler) sessionBusy(ctx context.Context, inj Injector, sessionID string) bool {
	snap, ok := inj.(snapshotter)
	if !ok {
		return false
	}
	ss, err := snap.Snapshot(ctx, sessionID)
	if err != nil {
		return false
	}
	return ss.Depth > 0 || ss.Status == "running"
}

// --- target + envelope ------------------------------------------------------

type triggerTarget struct {
	Kind             string `json:"kind"`
	Session          string `json:"session"`
	Agent            string `json:"agent"`
	Workdir          string `json:"workdir"`
	PermissionPolicy string `json:"permission_policy"`
	SessionTTL       int    `json:"session_ttl_seconds"`
	CloseOnComplete  bool   `json:"close_on_complete"`
}

func parseTarget(raw string) triggerTarget {
	var t triggerTarget
	if raw != "" {
		_ = json.Unmarshal([]byte(raw), &t)
	}
	if t.Kind == "" {
		t.Kind = "session"
	}
	if t.PermissionPolicy == "" {
		t.PermissionPolicy = "deny-all"
	}
	return t
}

var templateVar = regexp.MustCompile(`\{\{\s*([A-Za-z0-9_.\[\]-]+)\s*\}\}`)

// renderEnvelope builds the injected text. Templates support only plain string
// substitution ({{run.scheduled_for}}, {{trigger.name}}, {{payload.x.y}}); no
// expressions or code are evaluated (FR-TR5).
func renderEnvelope(row triggerRow, run ports.TriggerRun, payload map[string]any) string {
	body := templateVar.ReplaceAllStringFunc(row.PromptTemplate, func(match string) string {
		name := strings.TrimSpace(match[2 : len(match)-2])
		if v, ok := resolveTemplateVar(name, row, run, payload); ok {
			return v
		}
		return match
	})
	kind := row.Type
	if kind == "" {
		kind = "schedule"
	}
	label := row.Name
	if label == "" {
		label = row.Key
	}
	var b strings.Builder
	fmt.Fprintf(&b, "[%s]\n", run.ScheduledFor.UTC().Format(time.RFC3339))
	fmt.Fprintf(&b, "[TRIGGER: %s/%s]\n", kind, label)
	fmt.Fprintf(&b, "Task: %s\n", body)
	if payload != nil && (row.PayloadMode == "json_block" || row.PayloadMode == "raw" || row.PayloadMode == "") {
		if raw, err := json.Marshal(payload); err == nil {
			b.WriteString("\n")
			b.Write(raw)
			b.WriteString("\n")
		}
	}
	return b.String()
}

func resolveTemplateVar(name string, row triggerRow, run ports.TriggerRun, payload map[string]any) (string, bool) {
	switch name {
	case "run.scheduled_for":
		return run.ScheduledFor.UTC().Format(time.RFC3339), true
	case "trigger.name":
		return row.Name, true
	case "trigger.id":
		return row.ID, true
	}
	if strings.HasPrefix(name, "payload.") && payload != nil {
		if v, ok := lookupPath(payload, strings.TrimPrefix(name, "payload.")); ok {
			return fmt.Sprint(v), true
		}
	}
	return "", false
}

func lookupPath(root map[string]any, path string) (any, bool) {
	var cur any = root
	for _, seg := range strings.Split(path, ".") {
		m, ok := cur.(map[string]any)
		if !ok {
			return nil, false
		}
		cur, ok = m[seg]
		if !ok {
			return nil, false
		}
	}
	return cur, true
}

func codeOf(err error) string {
	if pe, ok := err.(*ports.Error); ok && pe.Code != "" {
		return pe.Code
	}
	return "trigger_run_failed"
}
