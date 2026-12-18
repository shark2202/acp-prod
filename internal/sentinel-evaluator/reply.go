package sentinolevaluator

import (
	"context"
	"crypto/subtle"
	"database/sql"
	"encoding/json"
	"strings"
	"time"

	"acpprod/internal/ports"
)

// maxReplyTokenLen is the contract bound on the opaque reply token
// (docs/05-mechanisms.md §5.12.4).
const maxReplyTokenLen = 128

// terminalEscalation reports whether an escalation can no longer be replied to.
func terminalEscalation(status string) bool {
	switch status {
	case "resolved", "expired", "cancelled":
		return true
	}
	return false
}

// Reply resolves an escalation and wakes its session with the human text. The
// injected turn is agent I/O; if it cannot be enqueued the escalation stays open
// (fail-safe) and an escalation.reply_failed entry is recorded.
func (e *Evaluator) Reply(ctx context.Context, env ports.EnvScope, id, text, by string) (map[string]any, error) {
	if text == "" {
		return nil, &ports.Error{Code: "invalid_request", Message: "reply text is required", HTTPStatus: 400, Pointers: []string{"/text"}}
	}
	if by == "" {
		by = "human"
	}
	if !humanActor(by) {
		return nil, &ports.Error{Code: "forbidden", Message: "only a human may reply to an escalation", HTTPStatus: 403}
	}
	esc, err := e.getEscalation(ctx, id)
	if err != nil {
		return nil, err
	}
	if esc == nil || !scopeMatches(env, esc.WorkspaceID, esc.EnvironmentID) {
		return nil, ports.ErrNotFound
	}
	if terminalEscalation(esc.Status) {
		return nil, &ports.Error{Code: "precondition_failed", Message: "escalation already " + esc.Status, HTTPStatus: 412}
	}

	// Wake first: only a delivered reply may resolve the escalation. A human
	// reply is source=supervision_reply, distinct from a Kernel nudge
	// (supervision) so the two entry points stay observable (FR-SEN15).
	wake := e.opt.WakeReply
	if wake == nil {
		wake = e.opt.Wake
	}
	if wake != nil {
		wctx, cancel := context.WithTimeout(ctx, 10*time.Second)
		werr := wake(wctx, esc.SessionID, text)
		cancel()
		if werr != nil {
			_ = e.appendEscalationEvent(ctx, e.db, *esc, "reply_failed", map[string]any{"code": codeOf(werr)})
			e.emit(ctx, []ports.Event{{
				WorkspaceID: esc.WorkspaceID, EnvironmentID: esc.EnvironmentID, SessionID: esc.SessionID,
				Type: "escalation.reply_failed", Data: map[string]any{"escalation_id": esc.ID, "code": codeOf(werr)},
			}})
			return nil, &ports.Error{Code: "reply_failed", Message: "could not wake session", HTTPStatus: 502}
		}
	}

	now := nowRFC(e.opt.Now())
	err = e.db.Do(ctx, func(tx *sql.Tx) error {
		if _, uerr := tx.ExecContext(ctx, `
			UPDATE escalation SET status = 'resolved', resolution = 'resolved', reply = ?, resolved_at = ?, updated_at = ?
			 WHERE id = ? AND status IN ('open','notifying','awaiting_reply','nudged')`,
			text, now, now, esc.ID); uerr != nil {
			return uerr
		}
		if aerr := e.appendEscalationEvent(ctx, tx, *esc, "replied", map[string]any{
			"escalation_id": esc.ID, "session_id": esc.SessionID, "source": by,
		}); aerr != nil {
			return aerr
		}
		return e.appendEscalationEvent(ctx, tx, *esc, "resolved", map[string]any{"resolution": "resolved"})
	})
	if err != nil {
		return nil, err
	}
	e.emit(ctx, []ports.Event{
		{WorkspaceID: esc.WorkspaceID, EnvironmentID: esc.EnvironmentID, SessionID: esc.SessionID,
			Type: "escalation.replied", Data: map[string]any{"escalation_id": esc.ID, "session_id": esc.SessionID, "source": by}},
		{WorkspaceID: esc.WorkspaceID, EnvironmentID: esc.EnvironmentID, SessionID: esc.SessionID,
			Type: "escalation.resolved", Data: map[string]any{"escalation_id": esc.ID, "resolution": "resolved"}},
	})
	// The reply is external input: open a new supervision episode.
	_ = e.ResetEpisode(ctx, esc.SessionID)

	updated, _ := e.getEscalation(ctx, esc.ID)
	if updated == nil {
		updated = esc
	}
	return escalationToMap(*updated), nil
}

// ReplyByToken resolves the opaque token a notifier received back to its one
// escalation and delegates to Reply. The notifier never sees the escalation id
// or session id (K2/K4): the Kernel owns token -> escalation resolution.
//
// An unknown or malformed token is a 404 (never a resolve). A token that matches
// more than one escalation is ambiguous and must not continue or close
// anything (docs/05 §5.12.5): it is a 412. A token whose escalation already
// reached a terminal state hits Reply's 412 precondition, so a duplicate reply
// cannot re-wake or re-resolve it.
func (e *Evaluator) ReplyByToken(ctx context.Context, env ports.EnvScope, token, text, by string) (map[string]any, error) {
	if token == "" || len(token) > maxReplyTokenLen {
		return nil, ports.ErrNotFound
	}
	esc, err := e.escalationByToken(ctx, env, token)
	if err != nil {
		return nil, err
	}
	if esc == nil {
		return nil, ports.ErrNotFound
	}
	return e.Reply(ctx, env, esc.ID, text, by)
}

// escalationByToken returns the unique escalation in env whose stored token
// digest matches token. New rows store only the SHA-256 digest and a short
// digest prefix; legacy rows still carry the plaintext token and a NULL hash,
// so the lookup is a bounded dual-read (hash first, plaintext fallback). Every
// returned row is re-verified in constant time so a database collation quirk
// cannot turn a near match into an ownership match.
func (e *Evaluator) escalationByToken(ctx context.Context, env ports.EnvScope, token string) (*escRow, error) {
	digest := tokenDigest(token)
	query := `
		SELECT id, session_id, workspace_id, environment_id, kind, status, COALESCE(resolution, ''),
		       COALESCE(reason, ''), COALESCE(question, ''), COALESCE(token, ''), COALESCE(token_hash, ''), COALESCE(token_prefix, ''),
		       COALESCE(notifications, ''), COALESCE(reply, ''), created_at, updated_at, resolved_at
		  FROM escalation WHERE (token_hash = ? OR token = ?)`
	args := []any{digest, token}
	if env.WorkspaceID != "" {
		query += ` AND workspace_id = ?`
		args = append(args, env.WorkspaceID)
	}
	if env.EnvironmentID != "" {
		query += ` AND environment_id = ?`
		args = append(args, env.EnvironmentID)
	}
	query += ` ORDER BY created_at DESC`
	rows, err := e.db.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var matches []escRow
	for rows.Next() {
		var (
			esc              escRow
			created, updated string
			resolved         sql.NullString
		)
		if err := rows.Scan(&esc.ID, &esc.SessionID, &esc.WorkspaceID, &esc.EnvironmentID, &esc.Kind,
			&esc.Status, &esc.Resolution, &esc.Reason, &esc.Question, &esc.Token, &esc.TokenHash, &esc.TokenPrefix,
			&esc.Notifications, &esc.Reply, &created, &updated, &resolved); err != nil {
			return nil, err
		}
		hashMatch := esc.TokenHash != "" && subtle.ConstantTimeCompare([]byte(esc.TokenHash), []byte(digest)) == 1
		plainMatch := esc.Token != "" && subtle.ConstantTimeCompare([]byte(esc.Token), []byte(token)) == 1
		if !hashMatch && !plainMatch {
			continue
		}
		esc.CreatedAt = parseRFC(created)
		esc.UpdatedAt = parseRFC(updated)
		esc.ResolvedAt = parseTimePtr(resolved)
		matches = append(matches, esc)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	switch len(matches) {
	case 0:
		return nil, nil
	case 1:
		return &matches[0], nil
	default:
		return nil, &ports.Error{
			Code:       "ambiguous_reply_token",
			Message:    "reply token matches more than one escalation",
			HTTPStatus: 412,
		}
	}
}

// Complete records an explicit completion declaration (agent via
// acp_session_complete, human via API/CLI). Completion is NEVER inferred; this
// is the only writer of supervision_state.completed_at.
func (e *Evaluator) Complete(ctx context.Context, env ports.EnvScope, sessionID, summary, by string) (map[string]any, error) {
	if by == "" {
		by = "human"
	}
	if by != "agent" && !humanActor(by) {
		return nil, &ports.Error{Code: "forbidden", Message: "completion by is agent|human", HTTPStatus: 403}
	}
	ws, eid, ok, err := e.sessionScope(ctx, sessionID)
	if err != nil {
		return nil, err
	}
	if !ok || !scopeMatches(env, ws, eid) {
		return nil, ports.ErrNotFound
	}
	st, err := e.ensureState(ctx, candidate{SessionID: sessionID, WorkspaceID: ws, EnvironmentID: eid})
	if err != nil {
		return nil, err
	}
	// Idempotent: the same episode completed again returns its terminal state and
	// emits nothing (docs/15 §7.1).
	if st.CompletedAt != nil {
		return map[string]any{
			"session_id": sessionID, "completed_at": st.CompletedAt.UTC().Format(time.RFC3339),
			"completed": true, "idempotent": true,
		}, nil
	}
	open, err := e.openEscalations(ctx, sessionID)
	if err != nil {
		return nil, err
	}
	for _, esc := range open {
		// A pending permission approval cannot be replaced by a completion.
		if esc.Kind == kindPermission {
			return nil, &ports.Error{Code: "approval_pending", Message: "open permission escalation must be decided first", HTTPStatus: 409}
		}
	}

	now := nowRFC(e.opt.Now())
	var closed []escRow
	err = e.db.Do(ctx, func(tx *sql.Tx) error {
		if _, uerr := tx.ExecContext(ctx, `
			UPDATE supervision_state
			   SET completed_at = ?, completed_by = ?, completion_summary = ?,
			       completion_pending_turn_id = NULL, updated_at = ?
			 WHERE session_id = ?`, now, by, nullable(summary), now, sessionID); uerr != nil {
			return uerr
		}
		for _, esc := range open {
			if _, uerr := tx.ExecContext(ctx, `
				UPDATE escalation SET status = 'resolved', resolution = 'completed', resolved_at = ?, updated_at = ?
				 WHERE id = ? AND status IN ('open','notifying','awaiting_reply','nudged')`,
				now, now, esc.ID); uerr != nil {
				return uerr
			}
			if aerr := e.appendEscalationEvent(ctx, tx, esc, "resolved", map[string]any{"resolution": "completed"}); aerr != nil {
				return aerr
			}
			closed = append(closed, esc)
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	events := []ports.Event{{
		WorkspaceID: ws, EnvironmentID: eid, SessionID: sessionID,
		Type: "supervision.completed",
		Data: map[string]any{"by": by, "summary": summary, "session_id": sessionID, "source": "api"},
	}}
	for _, esc := range closed {
		events = append(events, ports.Event{
			WorkspaceID: ws, EnvironmentID: eid, SessionID: sessionID,
			Type: "escalation.resolved", Data: map[string]any{"escalation_id": esc.ID, "resolution": "completed"},
		})
	}
	e.emit(ctx, events)
	out := map[string]any{
		"session_id": sessionID, "completed_at": now, "completed": true,
		"completed_by": by, "episode_id": st.EpisodeID,
	}
	if summary != "" {
		out["summary"] = summary
	}
	if len(closed) > 0 {
		out["escalation_id"] = closed[0].ID
	}
	return out, nil
}

// ResetEpisode starts a new supervision episode after external input: it clears
// completion and per-episode counters (docs/15 §3). It is a no-op when the
// session has no episode row.
func (e *Evaluator) ResetEpisode(ctx context.Context, sessionID string) error {
	_, err := e.db.ExecContext(ctx, `
		UPDATE supervision_state
		   SET completed_at = NULL, completed_by = NULL, completion_summary = NULL,
		       completion_pending_turn_id = NULL, nudge_count = 0, last_report_sig = NULL,
		       episode_id = ?, held = 0, updated_at = ?
		 WHERE session_id = ?`, newID("epi_"), nowRFC(e.opt.Now()), sessionID)
	return err
}

// ListEscalations is the inbox read (GET /v1/escalations).
func (e *Evaluator) ListEscalations(ctx context.Context, env ports.EnvScope, status, sessionID string, limit int) ([]map[string]any, error) {
	if limit <= 0 {
		limit = 100
	}
	query := `SELECT id, session_id, workspace_id, environment_id, kind, status, COALESCE(resolution, ''),
	                 COALESCE(reason, ''), COALESCE(question, ''), COALESCE(token, ''), COALESCE(token_hash, ''), COALESCE(token_prefix, ''),
	                 COALESCE(notifications, ''), COALESCE(reply, ''), created_at, updated_at, resolved_at
	            FROM escalation WHERE workspace_id = ? AND environment_id = ?`
	args := []any{env.WorkspaceID, env.EnvironmentID}
	if status != "" {
		query += ` AND status = ?`
		args = append(args, status)
	}
	if sessionID != "" {
		query += ` AND session_id = ?`
		args = append(args, sessionID)
	}
	query += ` ORDER BY created_at DESC LIMIT ?`
	args = append(args, limit)
	rows, err := e.db.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make([]map[string]any, 0, limit)
	for rows.Next() {
		var (
			esc              escRow
			created, updated string
			resolved         sql.NullString
		)
		if err := rows.Scan(&esc.ID, &esc.SessionID, &esc.WorkspaceID, &esc.EnvironmentID, &esc.Kind,
			&esc.Status, &esc.Resolution, &esc.Reason, &esc.Question, &esc.Token, &esc.TokenHash, &esc.TokenPrefix,
			&esc.Notifications, &esc.Reply, &created, &updated, &resolved); err != nil {
			return nil, err
		}
		esc.CreatedAt = parseRFC(created)
		esc.UpdatedAt = parseRFC(updated)
		esc.ResolvedAt = parseTimePtr(resolved)
		out = append(out, escalationToMap(esc))
	}
	return out, rows.Err()
}

func (e *Evaluator) getEscalation(ctx context.Context, id string) (*escRow, error) {
	return e.queryEscalation(ctx, `
		SELECT id, session_id, workspace_id, environment_id, kind, status, COALESCE(resolution, ''),
		       COALESCE(reason, ''), COALESCE(question, ''), COALESCE(token, ''), COALESCE(token_hash, ''), COALESCE(token_prefix, ''),
		       COALESCE(notifications, ''), COALESCE(reply, ''), created_at, updated_at, resolved_at
		  FROM escalation WHERE id = ?`, id)
}

func (e *Evaluator) openEscalations(ctx context.Context, sessionID string) ([]escRow, error) {
	rows, err := e.db.QueryContext(ctx, `
		SELECT id, session_id, workspace_id, environment_id, kind, status, COALESCE(resolution, ''),
		       COALESCE(reason, ''), COALESCE(question, ''), COALESCE(token, ''), COALESCE(token_hash, ''), COALESCE(token_prefix, ''),
		       COALESCE(notifications, ''), COALESCE(reply, ''), created_at, updated_at, resolved_at
		  FROM escalation
		 WHERE session_id = ? AND status IN ('open','notifying','awaiting_reply','nudged')`,
		sessionID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []escRow
	for rows.Next() {
		var (
			esc              escRow
			created, updated string
			resolved         sql.NullString
		)
		if err := rows.Scan(&esc.ID, &esc.SessionID, &esc.WorkspaceID, &esc.EnvironmentID, &esc.Kind,
			&esc.Status, &esc.Resolution, &esc.Reason, &esc.Question, &esc.Token, &esc.TokenHash, &esc.TokenPrefix,
			&esc.Notifications, &esc.Reply, &created, &updated, &resolved); err != nil {
			return nil, err
		}
		esc.CreatedAt = parseRFC(created)
		esc.UpdatedAt = parseRFC(updated)
		esc.ResolvedAt = parseTimePtr(resolved)
		out = append(out, esc)
	}
	return out, rows.Err()
}

func humanActor(by string) bool {
	return by == "human" || by == "api" || by == "cli"
}

func scopeMatches(env ports.EnvScope, ws, eid string) bool {
	if env.WorkspaceID != "" && env.WorkspaceID != ws {
		return false
	}
	if env.EnvironmentID != "" && env.EnvironmentID != eid {
		return false
	}
	return true
}

// sessionScope loads a session's dual scope; ok=false when it does not exist.
func (e *Evaluator) sessionScope(ctx context.Context, sessionID string) (string, string, bool, error) {
	var ws, eid string
	err := e.db.QueryRowContext(ctx,
		`SELECT workspace_id, environment_id FROM agent_session WHERE id = ?`, sessionID).Scan(&ws, &eid)
	if err == sql.ErrNoRows {
		return "", "", false, nil
	}
	if err != nil {
		return "", "", false, err
	}
	return ws, eid, true, nil
}

func escalationToMap(esc escRow) map[string]any {
	m := map[string]any{
		"id":            esc.ID,
		"session_id":    esc.SessionID,
		"kind":          esc.Kind,
		"status":        esc.Status,
		"created_at":    esc.CreatedAt.UTC().Format(time.RFC3339),
		"updated_at":    esc.UpdatedAt.UTC().Format(time.RFC3339),
		"notifications": notificationsOf(esc.Notifications),
	}
	if esc.Resolution != "" {
		m["resolution"] = esc.Resolution
	}
	if esc.Reason != "" {
		m["reason"] = esc.Reason
	}
	if esc.Question != "" {
		m["question"] = esc.Question
	}
	if esc.Reply != "" {
		m["reply"] = esc.Reply
	}
	if esc.ResolvedAt != nil {
		m["resolved_at"] = esc.ResolvedAt.UTC().Format(time.RFC3339)
	}
	return m
}

func notificationsOf(raw string) []map[string]any {
	if strings.TrimSpace(raw) == "" {
		return []map[string]any{}
	}
	var out []map[string]any
	if err := json.Unmarshal([]byte(raw), &out); err != nil {
		return []map[string]any{}
	}
	return out
}
