package sentinolevaluator

import (
	"context"
	"database/sql"
	"encoding/json"
	"time"

	"acpprod/internal/ports"
)

const channelTimeout = 5 * time.Second

// execer is satisfied by both *sql.Tx and the shared *db.DB. Helpers that run
// inside a transaction take it, so they never open a second connection on the
// single-writer pool (which would deadlock).
type execer interface {
	ExecContext(ctx context.Context, query string, args ...any) (sql.Result, error)
}

// escRow is a stored escalation.
type escRow struct {
	ID            string
	SessionID     string
	WorkspaceID   string
	EnvironmentID string
	Kind          string
	Status        string
	Resolution    string
	Reason        string
	Question      string
	Token         string
	// TokenHash is the at-rest SHA-256 digest of Token (new rows); TokenPrefix
	// is a short digest prefix for lookup/observability. Legacy rows have an
	// empty hash and keep the plaintext Token column (dual-read).
	TokenHash     string
	TokenPrefix   string
	Notifications string
	Reply         string
	CreatedAt     time.Time
	UpdatedAt     time.Time
	ResolvedAt    *time.Time
}

// actNudge increments the nudge budget, records the event, then injects the
// reminder turn. The injection is agent I/O and therefore runs only after the
// business row is committed.
func (e *Evaluator) actNudge(ctx context.Context, c candidate, sig string, d decision) (ports.EvaluationResult, error) {
	now := nowRFC(e.opt.Now())
	err := e.db.Do(ctx, func(tx *sql.Tx) error {
		_, uerr := tx.ExecContext(ctx, `
			UPDATE supervision_state
			   SET nudge_count = nudge_count + 1, last_report_sig = ?,
			       last_evaluated_at = ?, updated_at = ?
			 WHERE session_id = ?`, sig, now, now, c.SessionID)
		return uerr
	})
	if err != nil {
		return ports.EvaluationResult{SessionID: c.SessionID}, err
	}
	var count int
	_ = e.db.QueryRowContext(ctx,
		`SELECT nudge_count FROM supervision_state WHERE session_id = ?`, c.SessionID).Scan(&count)
	e.emit(ctx, []ports.Event{{
		WorkspaceID: c.WorkspaceID, EnvironmentID: c.EnvironmentID, SessionID: c.SessionID,
		Type: "supervision.nudged", Data: map[string]any{"nudge_count": count},
	}})
	if e.opt.Wake != nil {
		wctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 10*time.Second)
		_ = e.opt.Wake(wctx, c.SessionID, nudgeText(c, d.reason))
		cancel()
	}
	return ports.EvaluationResult{SessionID: c.SessionID, Action: ActionNudge, Reason: d.reason}, nil
}

// actEscalate opens (or supersedes and re-opens) the single open escalation for
// a session, then fans it out through the notifier. State and timeline rows are
// committed before any notification I/O.
func (e *Evaluator) actEscalate(ctx context.Context, c candidate, st stateRow, sig string, d decision) (ports.EvaluationResult, error) {
	open, err := e.findOpenEscalation(ctx, c.SessionID)
	if err != nil {
		return ports.EvaluationResult{SessionID: c.SessionID}, err
	}
	// Dedup: the same park (same signature) with a live open escalation is not
	// re-escalated or re-notified.
	if open != nil && st.LastReportSig == sig {
		e.recordEvaluated(ctx, c, st, d)
		return ports.EvaluationResult{SessionID: c.SessionID, Action: ActionNone, Reason: "deduped"}, nil
	}

	now := e.opt.Now()
	nowStr := nowRFC(now)
	esc := escRow{
		ID:            newID("esc_"),
		SessionID:     c.SessionID,
		WorkspaceID:   c.WorkspaceID,
		EnvironmentID: c.EnvironmentID,
		Kind:          d.kind,
		Status:        "open",
		Reason:        d.reason,
		Question:      d.question,
		CreatedAt:     now,
		UpdatedAt:     now,
	}
	esc.Token = e.tokenFor(esc.ID, esc.SessionID)
	esc.TokenHash = tokenDigest(esc.Token)
	esc.TokenPrefix = tokenPrefix(esc.TokenHash)

	var events []ports.Event
	err = e.db.Do(ctx, func(tx *sql.Tx) error {
		if open != nil {
			if uerr := e.supersedeOpen(ctx, tx, open, nowStr); uerr != nil {
				return uerr
			}
			events = append(events, ports.Event{
				WorkspaceID: c.WorkspaceID, EnvironmentID: c.EnvironmentID, SessionID: c.SessionID,
				Type: "escalation.resolved",
				Data: map[string]any{"escalation_id": open.ID, "resolution": "superseded"},
			})
		}
		if ierr := e.insertEscalation(ctx, tx, esc); ierr != nil {
			return ierr
		}
		if ierr := e.appendEscalationEvent(ctx, tx, esc, "opened", map[string]any{
			"escalation_id": esc.ID, "kind": esc.Kind, "question": esc.Question,
		}); ierr != nil {
			return ierr
		}
		_, uerr := tx.ExecContext(ctx, `
			UPDATE supervision_state
			   SET last_report_sig = ?, last_evaluated_at = ?, held = 1, updated_at = ?
			 WHERE session_id = ?`, sig, nowStr, nowStr, c.SessionID)
		return uerr
	})
	if err != nil {
		return ports.EvaluationResult{SessionID: c.SessionID}, err
	}
	events = append(events, ports.Event{
		WorkspaceID: c.WorkspaceID, EnvironmentID: c.EnvironmentID, SessionID: c.SessionID,
		Type: "escalation.opened",
		Data: map[string]any{"escalation_id": esc.ID, "kind": esc.Kind, "question": esc.Question},
	})
	e.emit(ctx, events)

	e.notifyEscalation(ctx, c, esc)
	return ports.EvaluationResult{SessionID: c.SessionID, Action: ActionEscalate, Reason: d.reason}, nil
}

// notifyEscalation fans an opened escalation out to each channel and records the
// per-channel timeline. Fail-safe: a failing channel never blocks the others and
// never closes the escalation (invariants K2/K6).
func (e *Evaluator) notifyEscalation(ctx context.Context, c candidate, esc escRow) {
	channels := c.channels()
	records := make([]map[string]any, 0, len(channels))
	delivered := 0
	var events []ports.Event
	for _, ch := range channels {
		receipt, err := e.sendChannel(ctx, esc, ch)
		rec := map[string]any{"channel": ch, "status": "delivered"}
		switch {
		case err != nil:
			rec["status"] = "failed"
			rec["error_code"] = codeOf(err)
			events = append(events, ports.Event{
				WorkspaceID: c.WorkspaceID, EnvironmentID: c.EnvironmentID, SessionID: c.SessionID,
				Type: "escalation.notify_failed",
				Data: map[string]any{"escalation_id": esc.ID, "channel": ch, "code": codeOf(err)},
			})
		case receipt.Status == "skipped" || receipt.Status == "duplicate":
			// Unconfigured or already-notified route: neither delivered nor a
			// failure (fail-safe; never falsely closes the escalation as notified).
			rec["status"] = receipt.Status
		default:
			delivered++
			rec["delivery_id"] = receipt.ID
			events = append(events, ports.Event{
				WorkspaceID: c.WorkspaceID, EnvironmentID: c.EnvironmentID, SessionID: c.SessionID,
				Type: "escalation.notified",
				Data: map[string]any{"escalation_id": esc.ID, "channel": ch, "delivery_id": receipt.ID},
			})
		}
		records = append(records, rec)
	}

	// A delivered escalation stays in an open-like status (awaiting_reply) so the
	// next tick dedups on the report signature instead of re-opening/re-notifying
	// (A3-3 restart). "notified" is not a valid Escalation.status in the contract.
	status := "open"
	if delivered > 0 {
		status = "awaiting_reply"
	}
	raw, _ := json.Marshal(records)
	now := nowRFC(e.opt.Now())
	if err := e.db.Do(ctx, func(tx *sql.Tx) error {
		// A reply can arrive while the fan-out is still running (a process
		// notifier may push it before Send returns). Only an open-like escalation
		// may transition; a concurrent Reply already resolved must not be
		// overwritten back to awaiting_reply.
		if _, uerr := tx.ExecContext(ctx,
			`UPDATE escalation SET status = ?, notifications = ?, updated_at = ? WHERE id = ? AND status IN ('open','notifying')`,
			status, string(raw), now, esc.ID); uerr != nil {
			return uerr
		}
		esc.Status = status
		for _, rec := range records {
			typ := "notified"
			if rec["status"] != "delivered" {
				typ = "notify_failed"
			}
			if aerr := e.appendEscalationEvent(ctx, tx, esc, typ, rec); aerr != nil {
				return aerr
			}
		}
		return nil
	}); err != nil {
		return
	}
	e.emit(ctx, events)
}

// sendChannel dispatches one channel through the notifier. With no notifier the
// durable inbox (the escalation row itself) is the only delivered channel.
//
// The envelope is the entire K2 boundary: it carries only the bounded,
// redacted payload (invariant K2) — never the internal session id. The reply
// token is opaque to the notifier; the Kernel resolves it back to the session.
func (e *Evaluator) sendChannel(ctx context.Context, esc escRow, channel string) (ports.DeliveryReceipt, error) {
	if e.opt.Notifier == nil {
		if channel == "inbox" {
			return ports.DeliveryReceipt{ID: newID("ntf_"), Status: "delivered", At: e.opt.Now()}, nil
		}
		return ports.DeliveryReceipt{}, ports.New("notifier_unavailable", "no notifier wired")
	}
	cctx, cancel := context.WithTimeout(ctx, channelTimeout)
	defer cancel()
	return e.opt.Notifier.Send(cctx, ports.NotificationEnvelope{
		NotificationID: newID("ntf_"),
		EscalationID:   esc.ID,
		Channel:        channel,
		Text:           esc.Question,
		Target:         map[string]any{"notifier": channel},
		ReplyToken:     esc.Token,
		CreatedAt:      e.opt.Now(),
	})
}

func (e *Evaluator) findOpenEscalation(ctx context.Context, sessionID string) (*escRow, error) {
	return e.queryEscalation(ctx, `
		SELECT id, session_id, workspace_id, environment_id, kind, status, COALESCE(resolution, ''),
		       COALESCE(reason, ''), COALESCE(question, ''), COALESCE(token, ''), COALESCE(token_hash, ''), COALESCE(token_prefix, ''),
		       COALESCE(notifications, ''), COALESCE(reply, ''), created_at, updated_at, resolved_at
		  FROM escalation
		 WHERE session_id = ? AND status IN ('open','notifying','awaiting_reply','nudged')
		 ORDER BY created_at DESC LIMIT 1`, sessionID)
}

// hydrateReplyToken restores the plaintext token for an at-rest-hashed row by
// re-deriving it from the escalation identity. The derivation is deterministic
// for a given SupervisionTokenSecret; with the per-process random default an
// open escalation's token is intentionally unresolvable after a restart
// (fail-safe 404), matching the documented token-secret contract. Legacy rows
// keep their plaintext token and need no hydration.
func (e *Evaluator) hydrateReplyToken(esc *escRow) {
	if esc.Token == "" && esc.TokenHash != "" {
		esc.Token = e.tokenFor(esc.ID, esc.SessionID)
	}
}

func (e *Evaluator) queryEscalation(ctx context.Context, query string, args ...any) (*escRow, error) {
	var (
		esc              escRow
		created, updated string
		resolved         sql.NullString
	)
	err := e.db.QueryRowContext(ctx, query, args...).Scan(
		&esc.ID, &esc.SessionID, &esc.WorkspaceID, &esc.EnvironmentID, &esc.Kind, &esc.Status,
		&esc.Resolution, &esc.Reason, &esc.Question, &esc.Token, &esc.TokenHash, &esc.TokenPrefix, &esc.Notifications, &esc.Reply,
		&created, &updated, &resolved)
	if err == sql.ErrNoRows {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	esc.CreatedAt = parseRFC(created)
	esc.UpdatedAt = parseRFC(updated)
	esc.ResolvedAt = parseTimePtr(resolved)
	e.hydrateReplyToken(&esc)
	return &esc, nil
}

func (e *Evaluator) supersedeOpen(ctx context.Context, ex execer, open *escRow, now string) error {
	if _, err := ex.ExecContext(ctx,
		`UPDATE escalation SET status = 'resolved', resolution = 'superseded', resolved_at = ?, updated_at = ? WHERE id = ? AND status IN ('open','notifying','awaiting_reply','nudged')`,
		now, now, open.ID); err != nil {
		return err
	}
	return e.appendEscalationEvent(ctx, ex, *open, "resolved", map[string]any{"resolution": "superseded"})
}

func (e *Evaluator) insertEscalation(ctx context.Context, ex execer, esc escRow) error {
	// The plaintext token is returned to the notifier in the send envelope, but
	// at rest only its digest and a short digest prefix are stored. A new row
	// therefore leaves escalation.token empty; legacy rows keep plaintext and
	// their NULL hash for the bounded dual-read in escalationByToken.
	_, err := ex.ExecContext(ctx, `
		INSERT INTO escalation (id, session_id, workspace_id, environment_id, kind, status, reason, question, token, token_hash, token_prefix, created_at, updated_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, NULL, ?, ?, ?, ?)`,
		esc.ID, esc.SessionID, esc.WorkspaceID, esc.EnvironmentID, esc.Kind, esc.Status,
		nullable(esc.Reason), nullable(esc.Question), nullable(esc.TokenHash), esc.TokenPrefix,
		nowRFC(esc.CreatedAt), nowRFC(esc.UpdatedAt))
	return err
}

func (e *Evaluator) appendEscalationEvent(ctx context.Context, ex execer, esc escRow, typ string, data map[string]any) error {
	raw, _ := json.Marshal(data)
	_, err := ex.ExecContext(ctx, `
		INSERT INTO escalation_event (id, escalation_id, workspace_id, environment_id, type, data, created_at)
		VALUES (?, ?, ?, ?, ?, ?, ?)`,
		newID("ese_"), esc.ID, esc.WorkspaceID, esc.EnvironmentID, typ, string(raw), nowRFC(e.opt.Now()))
	return err
}

func codeOf(err error) string {
	if pe, ok := err.(*ports.Error); ok && pe.Code != "" {
		return pe.Code
	}
	return "internal_error"
}

func parseRFC(s string) time.Time {
	if t, err := time.Parse(time.RFC3339, s); err == nil {
		return t.UTC()
	}
	return time.Time{}
}
