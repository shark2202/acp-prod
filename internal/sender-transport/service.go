package sender

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"strings"
	"sync"
	"time"

	"acpprod/internal/platform/db"
	"acpprod/internal/platform/secretref"
	"acpprod/internal/ports"
)

// Injector enqueues a turn into a resident session. The supervisor satisfies it;
// the sender uses it to route an email reply back to its original conversation.
type Injector interface {
	Prompt(ctx context.Context, sessionID string, in ports.TurnInput) (ports.TurnID, error)
}

// Options configures the sender dispatcher.
type Options struct {
	// DB is the shared, migrated database handle (single writer).
	DB *db.DB
	// Events receives message.* lifecycle events post-commit. Nil disables them.
	Events ports.EventLog
	// Transports maps kind (email|webhook) to its transport.
	Transports map[string]ports.SenderTransport
	// Resolver resolves a sender secret_ref for webhook signing. Optional.
	Resolver ports.SecretResolver
	// Injector routes email replies back to a session. Optional.
	Injector Injector
	// Now is injectable for deterministic tests.
	Now func() time.Time
	// MaxAttempts caps retries for a retryable failure (<=0 uses 5).
	MaxAttempts int
	// Backoff is the retry schedule (<=0 uses 30s/2m/10m/1h).
	Backoff []time.Duration
	// RateLimiter + SenderRate bound outbound dispatch per sender (D2). A denial
	// defers the message (status retrying) rather than terminally failing it, so
	// the daily quota is never consumed and the send retries once the bucket
	// refills. Limit<=0 or a nil limiter disables this layer.
	RateLimiter ports.RateLimiter
	SenderRate  ports.RateSpec
}

// Dispatcher is the outbound message pipeline.
type Dispatcher struct {
	opt      Options
	backoff  []time.Duration
	mu       sync.Mutex
	stop     chan struct{}
	stopOnce sync.Once
}

// New builds a dispatcher over the shared database.
func New(opt Options) *Dispatcher {
	if opt.Now == nil {
		opt.Now = time.Now
	}
	if opt.MaxAttempts <= 0 {
		opt.MaxAttempts = 5
	}
	if len(opt.Backoff) == 0 {
		opt.Backoff = []time.Duration{30 * time.Second, 2 * time.Minute, 10 * time.Minute, time.Hour}
	}
	if opt.SenderRate.Limit > 0 && opt.SenderRate.Window <= 0 {
		opt.SenderRate.Window = time.Minute
	}
	return &Dispatcher{opt: opt, backoff: opt.Backoff}
}

// --- sender resource CRUD ---------------------------------------------------

type senderRow struct {
	id         string
	key        string
	typ        string
	enabled    bool
	dailyLimit sql.NullInt64
	spec       map[string]any
	usedToday  int64
	resetAt    sql.NullString
}

// UpsertSender creates or updates a sender by (workspace, environment, key).
func (d *Dispatcher) UpsertSender(ctx context.Context, env ports.EnvScope, body map[string]any) (map[string]any, error) {
	key := strings.TrimSpace(str(body["key"]))
	typ := strings.TrimSpace(str(body["type"]))
	if key == "" {
		return nil, validation("key is required", "/key")
	}
	if typ != "email" && typ != "webhook" {
		return nil, validation("type must be email|webhook", "/type")
	}
	spec, _ := body["spec"].(map[string]any)
	if spec == nil {
		spec = map[string]any{}
	}
	if typ == "webhook" && str(spec["url"]) == "" {
		return nil, validation("webhook sender requires spec.url", "/spec/url")
	}
	if typ == "email" && str(spec["from_email"]) == "" {
		return nil, validation("email sender requires spec.from_email", "/spec/from_email")
	}
	if typ == "email" && hasCtl(str(spec["from_email"])) {
		// from_email becomes the From: header; reject CR/LF and other control
		// characters so it cannot smuggle additional headers (SND4).
		return nil, validation("from_email contains control characters", "/spec/from_email")
	}
	// A sender signs outbound bodies with spec.secret_ref. The field's presence
	// is the intent: an explicitly empty or bare reference must never be
	// persisted, because the outbound webhook signer would then MAC
	// attacker-controlled bodies with a value the server does not control.
	// Every write surface applies the same policy via secretref.
	if raw, ok := spec["secret_ref"]; ok {
		if err := secretref.Validate(str(raw)); err != nil {
			return nil, validation("secret_ref must be a set, non-empty env:, file:, inline: or literal: reference", "/spec/secret_ref")
		}
	}
	if typ == "webhook" {
		// SND3: validate the fixed outbound URL policy before persisting a
		// sender. The transport re-validates at send time and on every redirect;
		// this early check makes an invalid URL a 4xx create error, not a
		// silently broken sender.
		if tr := d.opt.Transports[typ]; tr != nil {
			if verr := tr.Verify(ctx, ports.Sender{Type: typ, Spec: spec}); verr != nil {
				return nil, verr
			}
		}
	}
	specRaw, err := json.Marshal(spec)
	if err != nil {
		return nil, validation("spec is not serializable", "/spec")
	}
	now := nowRFC(d.opt.Now)
	var id string
	err = d.immediate(ctx, func(conn *sql.Conn) error {
		var existing string
		qerr := conn.QueryRowContext(ctx,
			`SELECT id FROM sender WHERE workspace_id=? AND environment_id=? AND key=?`,
			env.WorkspaceID, env.EnvironmentID, key).Scan(&existing)
		switch {
		case qerr == nil:
			id = existing
			_, uerr := conn.ExecContext(ctx,
				`UPDATE sender SET type=?, name=?, enabled=?, daily_limit=?, spec=?,
				        generation=generation+1, updated_at=? WHERE id=?`,
				typ, nullable(str(body["name"])), boolInt(bodyBool(body, "enabled", true)),
				nullableInt(intOf(body["daily_limit"])), string(specRaw), now, id)
			return uerr
		case errors.Is(qerr, sql.ErrNoRows):
			id = newID("snd_")
			_, ierr := conn.ExecContext(ctx,
				`INSERT INTO sender (id, key, workspace_id, environment_id, type, name, enabled,
				                     daily_limit, spec, status, generation, created_at, updated_at)
				 VALUES (?,?,?,?,?,?,?,?,?, 'active', 1, ?, ?)`,
				id, key, env.WorkspaceID, env.EnvironmentID, typ, nullable(str(body["name"])),
				boolInt(bodyBool(body, "enabled", true)), nullableInt(intOf(body["daily_limit"])),
				string(specRaw), now, now)
			return ierr
		default:
			return qerr
		}
	})
	if err != nil {
		return nil, err
	}
	return d.GetSender(ctx, env, id)
}

// GetSender returns a sender projection by id.
func (d *Dispatcher) GetSender(ctx context.Context, env ports.EnvScope, id string) (map[string]any, error) {
	row, err := d.loadSender(ctx, env, id)
	if err != nil {
		return nil, err
	}
	return senderProjection(row), nil
}

// ListSenders lists senders in scope.
func (d *Dispatcher) ListSenders(ctx context.Context, env ports.EnvScope, limit int) ([]map[string]any, error) {
	if limit <= 0 || limit > 1000 {
		limit = 100
	}
	rows, err := d.opt.DB.QueryContext(ctx,
		`SELECT id, key, type, enabled, daily_limit, spec, used_today, reset_at
		   FROM sender WHERE workspace_id=? AND environment_id=? ORDER BY created_at ASC LIMIT ?`,
		env.WorkspaceID, env.EnvironmentID, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []map[string]any
	for rows.Next() {
		row, err := scanSender(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, senderProjection(row))
	}
	return out, rows.Err()
}

// DeleteSender removes a sender row.
func (d *Dispatcher) DeleteSender(ctx context.Context, env ports.EnvScope, id string) error {
	res, err := d.opt.DB.ExecContext(ctx,
		`DELETE FROM sender WHERE id=? AND workspace_id=? AND environment_id=?`,
		id, env.WorkspaceID, env.EnvironmentID)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ports.ErrNotFound
	}
	return nil
}

func (d *Dispatcher) loadSender(ctx context.Context, env ports.EnvScope, id string) (senderRow, error) {
	row := d.opt.DB.QueryRowContext(ctx,
		`SELECT id, key, type, enabled, daily_limit, spec, used_today, reset_at
		   FROM sender WHERE id=? AND workspace_id=? AND environment_id=?`,
		id, env.WorkspaceID, env.EnvironmentID)
	return scanSender(row)
}

func (d *Dispatcher) senderByKey(ctx context.Context, env ports.EnvScope, key string) (senderRow, error) {
	row := d.opt.DB.QueryRowContext(ctx,
		`SELECT id, key, type, enabled, daily_limit, spec, used_today, reset_at
		   FROM sender WHERE key=? AND workspace_id=? AND environment_id=?`,
		key, env.WorkspaceID, env.EnvironmentID)
	return scanSender(row)
}

type scanner interface{ Scan(...any) error }

func scanSender(sc scanner) (senderRow, error) {
	var (
		r       senderRow
		enabled int
		specRaw string
		daily   sql.NullInt64
		resetAt sql.NullString
	)
	if err := sc.Scan(&r.id, &r.key, &r.typ, &enabled, &daily, &specRaw, &r.usedToday, &resetAt); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return r, ports.ErrNotFound
		}
		return r, err
	}
	r.enabled = enabled != 0
	r.dailyLimit = daily
	r.resetAt = resetAt
	r.spec = map[string]any{}
	_ = json.Unmarshal([]byte(specRaw), &r.spec)
	return r, nil
}

func senderProjection(r senderRow) map[string]any {
	m := map[string]any{
		"id":         r.id,
		"key":        r.key,
		"type":       r.typ,
		"enabled":    r.enabled,
		"used_today": r.usedToday,
		"spec":       r.spec,
	}
	if r.dailyLimit.Valid {
		m["daily_limit"] = r.dailyLimit.Int64
	}
	return m
}

// --- suppression ------------------------------------------------------------

// AddSuppression records (or refreshes) a suppressed address (SND9).
func (d *Dispatcher) AddSuppression(ctx context.Context, env ports.EnvScope, body map[string]any) (map[string]any, error) {
	address := strings.TrimSpace(str(body["address"]))
	if address == "" {
		return nil, validation("address is required", "/address")
	}
	reason := str(body["reason"])
	if reason == "" {
		reason = "manual"
	}
	now := nowRFC(d.opt.Now)
	var id string
	err := d.immediate(ctx, func(conn *sql.Conn) error {
		var existing string
		qerr := conn.QueryRowContext(ctx,
			`SELECT id FROM suppression WHERE workspace_id=? AND address=?`,
			env.WorkspaceID, address).Scan(&existing)
		if qerr == nil {
			id = existing
			_, uerr := conn.ExecContext(ctx,
				`UPDATE suppression SET reason=?, source=? WHERE id=?`,
				reason, nullable(str(body["source"])), id)
			return uerr
		}
		if !errors.Is(qerr, sql.ErrNoRows) {
			return qerr
		}
		id = newID("sup_")
		_, ierr := conn.ExecContext(ctx,
			`INSERT INTO suppression (id, workspace_id, environment_id, address, reason, source, created_at)
			 VALUES (?,?,?,?,?,?,?)`,
			id, env.WorkspaceID, env.EnvironmentID, address, reason, nullable(str(body["source"])), now)
		return ierr
	})
	if err != nil {
		return nil, err
	}
	return map[string]any{"id": id, "address": address, "reason": reason}, nil
}

// ListSuppressions lists suppressed addresses in scope.
func (d *Dispatcher) ListSuppressions(ctx context.Context, env ports.EnvScope, limit int) ([]map[string]any, error) {
	if limit <= 0 || limit > 1000 {
		limit = 100
	}
	rows, err := d.opt.DB.QueryContext(ctx,
		`SELECT id, address, reason, source FROM suppression
		  WHERE workspace_id=? AND environment_id=? ORDER BY created_at ASC LIMIT ?`,
		env.WorkspaceID, env.EnvironmentID, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []map[string]any
	for rows.Next() {
		var id, address, reason string
		var source sql.NullString
		if err := rows.Scan(&id, &address, &reason, &source); err != nil {
			return nil, err
		}
		out = append(out, map[string]any{"id": id, "address": address, "reason": reason, "source": source.String})
	}
	return out, rows.Err()
}

// --- send pipeline ----------------------------------------------------------

// SendRequest asks the sender to deliver one message.
type SendRequest struct {
	Kind           string
	SenderID       string
	SenderKey      string
	To             []string
	Subject        string
	Body           string
	Headers        map[string]string
	SessionID      string // conversation the reply should route to (email)
	IdempotencyKey string
}

type messageTarget struct {
	To          []string          `json:"to,omitempty"`
	Subject     string            `json:"subject,omitempty"`
	Body        string            `json:"body,omitempty"`
	Headers     map[string]string `json:"headers,omitempty"`
	SessionID   string            `json:"session_id,omitempty"`
	RequestHash string            `json:"request_hash"`
}

// Accept persists an outbound request as message(status=accepted) and emits
// message.accepted. A repeated idempotency_key with the same body returns the
// existing message as duplicate; a different body is a conflict (409).
func (d *Dispatcher) Accept(ctx context.Context, env ports.EnvScope, req SendRequest) (map[string]any, error) {
	var sender senderRow
	var err error
	if req.SenderID != "" {
		sender, err = d.loadSender(ctx, env, req.SenderID)
	} else if req.SenderKey != "" {
		sender, err = d.senderByKey(ctx, env, req.SenderKey)
	} else {
		return nil, validation("sender_id or sender_key is required", "/sender")
	}
	if err != nil {
		return nil, err
	}
	if !sender.enabled {
		return nil, &ports.Error{Code: "sender_disabled", Message: "sender is disabled", HTTPStatus: 422}
	}
	kind := req.Kind
	if kind == "" {
		kind = sender.typ
	}
	if kind != sender.typ {
		// SND1: message.kind must match sender.type.
		return nil, validation("message kind does not match sender type", "/kind")
	}
	if kind == "email" {
		if len(req.To) == 0 {
			return nil, validation("email requires at least one recipient", "/to")
		}
		// The sender's from_email becomes the From: header. Re-check it here so a
		// row persisted before this validation existed (or via another writer) is
		// still rejected before the message is accepted (defense in depth).
		if hasCtl(str(sender.spec["from_email"])) {
			return nil, validation("sender from_email contains control characters", "/sender")
		}
	}
	if err := validateHeaderFields(req.To, req.Subject, req.Headers); err != nil {
		return nil, err
	}
	hash := requestHash(kind, sender.id, req)
	target := messageTarget{
		To: req.To, Subject: req.Subject, Body: req.Body,
		Headers: req.Headers, SessionID: req.SessionID, RequestHash: hash,
	}
	targetRaw, _ := json.Marshal(target)

	now := nowRFC(d.opt.Now)
	var msgID string
	var duplicate bool
	err = d.immediate(ctx, func(conn *sql.Conn) error {
		if req.IdempotencyKey != "" {
			var (
				existingID                     string
				existingTarget, existingStatus string
			)
			qerr := conn.QueryRowContext(ctx,
				`SELECT id, target, status FROM message WHERE workspace_id=? AND idempotency_key=?`,
				env.WorkspaceID, req.IdempotencyKey).Scan(&existingID, &existingTarget, &existingStatus)
			switch {
			case qerr == nil:
				var prev messageTarget
				_ = json.Unmarshal([]byte(existingTarget), &prev)
				if prev.RequestHash != hash {
					return &ports.Error{Code: "idempotency_conflict", Message: "idempotency key reused with a different body", HTTPStatus: 409}
				}
				msgID = existingID
				duplicate = true
				return nil
			case errors.Is(qerr, sql.ErrNoRows):
				// fall through to insert
			default:
				return qerr
			}
		}
		msgID = newID("msg_")
		var conversationToken any
		if kind == "email" && req.SessionID != "" {
			conversationToken = newID("cnv_")
		}
		_, ierr := conn.ExecContext(ctx,
			`INSERT INTO message (id, workspace_id, environment_id, kind, sender_id, status, target,
			                      conversation_token, idempotency_key, created_at, updated_at)
			 VALUES (?,?,?,?,?, 'accepted', ?,?,?,?,?)`,
			msgID, env.WorkspaceID, env.EnvironmentID, kind, sender.id, string(targetRaw),
			conversationToken, nullable(req.IdempotencyKey), now, now)
		return ierr
	})
	if err != nil {
		return nil, err
	}
	if !duplicate {
		d.emit(ctx, env, "message.accepted", map[string]any{"message_id": msgID, "kind": kind})
	}
	status := "accepted"
	if duplicate {
		status = "duplicate"
	}
	return map[string]any{"message_id": msgID, "status": status, "kind": kind}, nil
}

// Replay re-accepts an existing message as a new one. The idempotency key is
// derived from the original id, so the first replay creates a new message and a
// repeated replay returns that same message as duplicate. The original must be
// visible in env; an id from another workspace/environment is not_found.
//
// A replay whose original data can no longer be replayed (sender deleted,
// malformed target, no recipients) fails validation instead of panicking or
// silently sending something different from the persisted target.
func (d *Dispatcher) Replay(ctx context.Context, env ports.EnvScope, id string) (map[string]any, error) {
	orig, err := d.loadMessageScoped(ctx, env, id)
	if err != nil {
		return nil, err
	}
	var target messageTarget
	if err := json.Unmarshal([]byte(orig.target), &target); err != nil || target.RequestHash == "" {
		return nil, validation("original message target is malformed", "/message_id")
	}
	if orig.kind != "email" && orig.kind != "webhook" {
		return nil, validation("original message kind is not replayable", "/message_id")
	}
	if orig.senderID == "" {
		return nil, validation("original message has no sender", "/message_id")
	}
	if orig.kind == "email" && len(target.To) == 0 {
		return nil, validation("original message has no recipients", "/message_id")
	}
	if _, err := d.loadSender(ctx, env, orig.senderID); err != nil {
		if errors.Is(err, ports.ErrNotFound) {
			return nil, validation("original sender no longer exists", "/message_id")
		}
		return nil, err
	}
	out, err := d.Accept(ctx, env, SendRequest{
		Kind:           orig.kind,
		SenderID:       orig.senderID,
		To:             target.To,
		Subject:        target.Subject,
		Body:           target.Body,
		Headers:        target.Headers,
		SessionID:      target.SessionID,
		IdempotencyKey: "replay:" + orig.id,
	})
	if err != nil {
		return nil, err
	}
	out["replayed_from"] = orig.id
	// The first replay creates (and audits) one new message; a duplicate replay
	// points at that same message and must not emit a second creation event.
	if out["status"] != "duplicate" {
		d.emit(ctx, env, "message.replayed", map[string]any{
			"message_id":    out["message_id"],
			"replayed_from": orig.id,
			"kind":          orig.kind,
		})
	}
	return out, nil
}

func requestHash(kind, senderID string, req SendRequest) string {
	h := sha256.New()
	h.Write([]byte(kind))
	h.Write([]byte{0})
	h.Write([]byte(senderID))
	h.Write([]byte{0})
	h.Write([]byte(strings.Join(req.To, ",")))
	h.Write([]byte{0})
	h.Write([]byte(req.Subject))
	h.Write([]byte{0})
	h.Write([]byte(req.Body))
	return hex.EncodeToString(h.Sum(nil))
}

// Process runs the reserve -> send -> complete pipeline for one message. It is
// idempotent: a message already in a terminal/sending state is left unchanged.
func (d *Dispatcher) Process(ctx context.Context, messageID string) error {
	m, err := d.loadMessage(ctx, messageID)
	if err != nil {
		return err
	}
	if !processable(m.status) {
		return nil
	}

	transport := d.opt.Transports[m.kind]
	if transport == nil {
		return d.failMessage(ctx, m, "transport_unavailable", false, false)
	}
	var target messageTarget
	_ = json.Unmarshal([]byte(m.target), &target)

	// D2 sender dimension: per-sender dispatch budget. A denial defers the send
	// (status retrying) instead of consuming the daily quota, so it retries once
	// the bucket refills. Checked before Reserve so no quota is spent on a send
	// that will not happen.
	if d.opt.RateLimiter != nil && d.opt.SenderRate.Limit > 0 {
		decision, rerr := d.opt.RateLimiter.Allow(ctx, ports.RateKey{
			WorkspaceID:   m.workspaceID,
			EnvironmentID: m.environmentID,
			Scope:         "sender",
			ID:            m.senderID,
			Limit:         d.opt.SenderRate.Limit,
			Window:        d.opt.SenderRate.Window,
		})
		if rerr != nil {
			return rerr
		}
		if !decision.Allowed {
			return d.completeRetry(ctx, m, messageAttempt{Code: "rate_limited", Retryable: true}, false)
		}
	}

	// Reserve: verify + suppression + quota, transactional (design §6).
	var sender senderRow
	var suppressed, rejected bool
	var rejectCode string
	var incremented, skip bool
	now := d.opt.Now().UTC()
	err = d.immediate(ctx, func(conn *sql.Conn) error {
		// Re-check status inside the transaction so a concurrent Process on the
		// same message cannot double-reserve or double-send.
		var st string
		if e := conn.QueryRowContext(ctx, `SELECT status FROM message WHERE id=?`, m.id).Scan(&st); e != nil {
			return e
		}
		if !processable(st) {
			skip = true
			return nil
		}
		row, serr := scanSender(conn.QueryRowContext(ctx,
			`SELECT id, key, type, enabled, daily_limit, spec, used_today, reset_at
			   FROM sender WHERE id=? AND workspace_id=? AND environment_id=?`,
			m.senderID, m.workspaceID, m.environmentID))
		if serr != nil {
			return serr
		}
		sender = row
		if m.kind != sender.typ {
			rejected, rejectCode = true, "sender_type_mismatch"
			return nil
		}
		// Sender verification (SPF/DKIM/DMARC for email, URL/SSRF for webhook).
		if verr := transport.Verify(ctx, ports.Sender{ID: sender.id, Type: sender.typ, Spec: sender.spec}); verr != nil {
			rejected, rejectCode = true, codeOf(verr)
			return nil
		}
		// Email suppression (SND4/SND9).
		if m.kind == "email" {
			for _, addr := range target.To {
				var one int
				eerr := conn.QueryRowContext(ctx,
					`SELECT 1 FROM suppression WHERE workspace_id=? AND address=? LIMIT 1`,
					m.workspaceID, addr).Scan(&one)
				if eerr == nil {
					suppressed = true
					return nil
				}
				if !errors.Is(eerr, sql.ErrNoRows) {
					return eerr
				}
			}
		}
		// Daily quota reservation (SND8): reset on the UTC day boundary, then
		// fail closed when exhausted without decrementing.
		used, limit, resetAt := sender.usedToday, sender.dailyLimit, sender.resetAt
		if resetAt.Valid {
			if t, perr := time.Parse(time.RFC3339, resetAt.String); perr == nil && !now.Before(t) {
				used = 0
				resetAt = sql.NullString{}
			}
		}
		if limit.Valid && limit.Int64 > 0 && used >= limit.Int64 {
			rejected, rejectCode = true, "quota_exceeded"
			return nil
		}
		var resetVal any
		if resetAt.Valid {
			resetVal = resetAt.String
		} else {
			resetVal = nextUTCMidnight(now).Format(time.RFC3339)
		}
		if _, uerr := conn.ExecContext(ctx,
			`UPDATE sender SET used_today=?, reset_at=?, updated_at=? WHERE id=?`,
			used+1, resetVal, nowRFC(d.opt.Now), sender.id); uerr != nil {
			return uerr
		}
		incremented = true
		_, terr := conn.ExecContext(ctx,
			`UPDATE message SET status='sending', updated_at=? WHERE id=?`, nowRFC(d.opt.Now), m.id)
		return terr
	})
	if err != nil {
		return err
	}
	if skip {
		return nil
	}
	if suppressed {
		return d.finish(ctx, m, "suppressed", "", messageAttempt{}, false,
			"message.suppressed", map[string]any{"message_id": m.id, "reason": "suppression"})
	}
	if rejected {
		retryable := rejectCode == "quota_exceeded" // quota is not terminal data; the caller may retry
		return d.finish(ctx, m, "failed", rejectCode, messageAttempt{Code: rejectCode, Retryable: retryable}, false,
			"message.failed", map[string]any{"message_id": m.id, "code": rejectCode, "retryable": retryable})
	}

	// Send outside the transaction (network cannot be rolled back).
	sendMsg := buildTransportMessage(m.kind, sender.spec, target)
	receipt, sendErr := transport.Send(ctx, sendMsg)

	if sendErr == nil {
		return d.completeSent(ctx, m, receipt, incremented)
	}
	de := asDeliverError(sendErr)
	attempt := messageAttempt{Code: de.Code, Retryable: de.Retryable}
	if de.Retryable {
		return d.completeRetry(ctx, m, attempt, incremented)
	}
	// Terminal failure: release the reservation.
	return d.finish(ctx, m, "failed", de.Code, attempt, incremented,
		"message.failed", map[string]any{"message_id": m.id, "code": de.Code, "retryable": false})
}

func processable(status string) bool {
	return status == "accepted" || status == "retrying"
}

// buildTransportMessage assembles the transport payload from the persisted
// sender spec and message target.
func buildTransportMessage(kind string, spec map[string]any, t messageTarget) ports.Message {
	msg := ports.Message{Kind: kind, Body: t.Body, Headers: t.Headers, Meta: map[string]any{}}
	if kind == "email" {
		msg.To = t.To
		msg.Subject = t.Subject
		msg.Meta["from_email"] = spec["from_email"]
		msg.Meta["from_name"] = spec["from_name"]
		msg.Meta["reply_to"] = spec["reply_to"]
		return msg
	}
	msg.Meta["url"] = spec["url"]
	msg.Meta["method"] = spec["method"]
	msg.Meta["content_type"] = spec["content_type"]
	msg.Meta["secret_ref"] = spec["secret_ref"]
	return msg
}

type messageAttempt struct {
	Attempt    int    `json:"attempt"`
	Status     string `json:"status"`
	Code       string `json:"code,omitempty"`
	Retryable  bool   `json:"retryable,omitempty"`
	StartedAt  string `json:"started_at,omitempty"`
	FinishedAt string `json:"finished_at"`
	NextAt     string `json:"next_at,omitempty"`
}

// completeSent records a successful delivery (status=sent).
func (d *Dispatcher) completeSent(ctx context.Context, m messageRow, receipt ports.DeliveryReceipt, incremented bool) error {
	attempts := appendAttempt(m.attempts, messageAttempt{
		Attempt: len(m.attempts) + 1, Status: "sent", FinishedAt: nowRFC(d.opt.Now),
	})
	raw, _ := json.Marshal(attempts)
	err := d.immediate(ctx, func(conn *sql.Conn) error {
		_, e := conn.ExecContext(ctx,
			`UPDATE message SET status='sent', provider_message_id=?, attempts=?, error=NULL, updated_at=? WHERE id=?`,
			nullable(receipt.ProviderMessageID), string(raw), nowRFC(d.opt.Now), m.id)
		return e
	})
	if err != nil {
		return err
	}
	d.emit(ctx, envScope(m), "message.sent", map[string]any{
		"message_id": m.id, "provider_message_id": receipt.ProviderMessageID,
	})
	return nil
}

// completeRetry releases the quota reservation and schedules a backoff retry, or
// terminalizes once max_attempts is exhausted (SND6).
func (d *Dispatcher) completeRetry(ctx context.Context, m messageRow, attempt messageAttempt, incremented bool) error {
	attempt.Attempt = len(m.attempts) + 1
	attempt.Status = "retrying"
	attempt.FinishedAt = nowRFC(d.opt.Now)
	if attempt.Attempt >= d.opt.MaxAttempts {
		return d.finish(ctx, m, "failed", attempt.Code, attempt, incremented,
			"message.failed", map[string]any{"message_id": m.id, "code": attempt.Code, "retryable": false})
	}
	delay := d.backoff[len(d.backoff)-1]
	if idx := attempt.Attempt - 1; idx >= 0 && idx < len(d.backoff) {
		delay = d.backoff[idx]
	}
	attempt.NextAt = d.opt.Now().UTC().Add(delay).Format(time.RFC3339)
	attempts := appendAttempt(m.attempts, attempt)
	raw, _ := json.Marshal(attempts)
	err := d.immediate(ctx, func(conn *sql.Conn) error {
		if incremented {
			_, _ = conn.ExecContext(ctx, `UPDATE sender SET used_today = MAX(used_today-1,0) WHERE id=?`, m.senderID)
		}
		_, e := conn.ExecContext(ctx,
			`UPDATE message SET status='retrying', attempts=?, error=?, updated_at=? WHERE id=?`,
			string(raw), attempt.Code, nowRFC(d.opt.Now), m.id)
		return e
	})
	if err != nil {
		return err
	}
	d.emit(ctx, envScope(m), "message.retrying", map[string]any{
		"message_id": m.id, "attempt": attempt.Attempt, "code": attempt.Code,
	})
	return nil
}

// finish sets a terminal status and releases the reservation, then emits the
// given event.
func (d *Dispatcher) finish(ctx context.Context, m messageRow, status, errCode string, attempt messageAttempt, incremented bool, eventType string, data map[string]any) error {
	attempts := m.attempts
	if attempt.Status != "" || attempt.Code != "" {
		attempt.Attempt = len(m.attempts) + 1
		if attempt.Status == "" {
			attempt.Status = status
		}
		attempt.FinishedAt = nowRFC(d.opt.Now)
		attempts = appendAttempt(m.attempts, attempt)
	}
	raw, _ := json.Marshal(attempts)
	err := d.immediate(ctx, func(conn *sql.Conn) error {
		if incremented {
			_, _ = conn.ExecContext(ctx, `UPDATE sender SET used_today = MAX(used_today-1,0) WHERE id=?`, m.senderID)
		}
		_, e := conn.ExecContext(ctx,
			`UPDATE message SET status=?, error=?, attempts=?, updated_at=? WHERE id=?`,
			status, nullable(errCode), string(raw), nowRFC(d.opt.Now), m.id)
		return e
	})
	if err != nil {
		return err
	}
	d.emit(ctx, envScope(m), eventType, data)
	return nil
}

func (d *Dispatcher) failMessage(ctx context.Context, m messageRow, code string, retryable, incremented bool) error {
	return d.finish(ctx, m, "failed", code, messageAttempt{Code: code, Retryable: retryable}, incremented,
		"message.failed", map[string]any{"message_id": m.id, "code": code, "retryable": retryable})
}

// --- provider callbacks -----------------------------------------------------

// MarkDelivered confirms provider delivery (status sent -> delivered).
func (d *Dispatcher) MarkDelivered(ctx context.Context, messageID string) error {
	m, err := d.loadMessage(ctx, messageID)
	if err != nil {
		return err
	}
	if !canTransition(m.status, "delivered") {
		return &ports.Error{Code: "invalid_transition", Message: "cannot deliver from " + m.status, HTTPStatus: 409}
	}
	if err := d.setStatus(ctx, m, "delivered", ""); err != nil {
		return err
	}
	d.emit(ctx, envScope(m), "message.delivered", map[string]any{"message_id": m.id})
	return nil
}

// MarkBounced records a bounce/complaint (email terminal states).
func (d *Dispatcher) MarkBounced(ctx context.Context, messageID, bounceType, eventType string) error {
	m, err := d.loadMessage(ctx, messageID)
	if err != nil {
		return err
	}
	if !canTransition(m.status, "bounced") {
		return &ports.Error{Code: "invalid_transition", Message: "cannot bounce from " + m.status, HTTPStatus: 409}
	}
	if err := d.setStatus(ctx, m, "bounced", bounceType); err != nil {
		return err
	}
	if eventType == "" {
		eventType = "email.bounced"
	}
	d.emit(ctx, envScope(m), eventType, map[string]any{"message_id": m.id, "bounce_type": bounceType})
	return nil
}

func (d *Dispatcher) setStatus(ctx context.Context, m messageRow, status, errCode string) error {
	_, err := d.opt.DB.ExecContext(ctx,
		`UPDATE message SET status=?, error=?, updated_at=? WHERE id=?`,
		status, nullable(errCode), nowRFC(d.opt.Now), m.id)
	return err
}

// canTransition enforces the message state machine (SND5).
func canTransition(from, to string) bool {
	switch from {
	case "accepted":
		return to == "sending" || to == "suppressed" || to == "duplicate" || to == "failed"
	case "sending":
		return to == "sent" || to == "retrying" || to == "failed"
	case "retrying":
		return to == "sending" || to == "failed"
	case "sent":
		return to == "delivered" || to == "bounced" || to == "complained"
	case "delivered":
		return to == "bounced" || to == "complained"
	}
	return false
}

// --- reply routing ----------------------------------------------------------

// InboundReply is a human reply received out of band (email/webhook provider).
type InboundReply struct {
	ConversationToken string
	From              string
	Text              string
}

// RouteReply routes a reply to the conversation that produced the original
// message using its conversation_token (SND7). An unknown token injects
// nothing: the sender never guesses a session.
func (d *Dispatcher) RouteReply(ctx context.Context, env ports.EnvScope, r InboundReply) (map[string]any, error) {
	if strings.TrimSpace(r.ConversationToken) == "" {
		return nil, validation("conversation_token is required", "/conversation_token")
	}
	var (
		id, targetRaw, kind string
	)
	err := d.opt.DB.QueryRowContext(ctx,
		`SELECT id, target, kind FROM message
		  WHERE workspace_id=? AND environment_id=? AND conversation_token=?
		  ORDER BY created_at DESC LIMIT 1`,
		env.WorkspaceID, env.EnvironmentID, r.ConversationToken).Scan(&id, &targetRaw, &kind)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, &ports.Error{Code: "reply_unroutable", Message: "no message for conversation token", HTTPStatus: 404}
	}
	if err != nil {
		return nil, err
	}
	var target messageTarget
	_ = json.Unmarshal([]byte(targetRaw), &target)
	if target.SessionID == "" {
		return nil, &ports.Error{Code: "reply_unroutable", Message: "conversation has no session", HTTPStatus: 404}
	}
	if d.opt.Injector == nil {
		return nil, &ports.Error{Code: "reply_unroutable", Message: "no injector wired", HTTPStatus: 503}
	}
	sum := sha256.Sum256([]byte(r.Text))
	tid, err := d.opt.Injector.Prompt(ctx, target.SessionID, ports.TurnInput{
		Text:           r.Text,
		Source:         "email",
		IdempotencyKey: "email_reply:" + id + ":" + hex.EncodeToString(sum[:8]),
	})
	if err != nil {
		return nil, err
	}
	d.emit(ctx, env, "email.replied", map[string]any{"message_id": id, "session_id": target.SessionID})
	return map[string]any{
		"message_id": id,
		"session_id": target.SessionID,
		"turn_id":    string(tid),
		"from":       r.From,
	}, nil
}

// --- message reads ----------------------------------------------------------

// GetMessage returns a message projection.
func (d *Dispatcher) GetMessage(ctx context.Context, env ports.EnvScope, id string) (map[string]any, error) {
	m, err := d.loadMessageScoped(ctx, env, id)
	if err != nil {
		return nil, err
	}
	return messageProjection(m), nil
}

// ListMessages lists messages in scope.
func (d *Dispatcher) ListMessages(ctx context.Context, env ports.EnvScope, status string, limit int) ([]map[string]any, error) {
	if limit <= 0 || limit > 1000 {
		limit = 100
	}
	q := `SELECT id, workspace_id, environment_id, kind, COALESCE(sender_id,''), status, target,
	             COALESCE(conversation_token,''), COALESCE(provider_message_id,''), COALESCE(attempts,'[]'),
	             COALESCE(idempotency_key,''), COALESCE(error,''), created_at, updated_at
	        FROM message WHERE workspace_id=? AND environment_id=?`
	args := []any{env.WorkspaceID, env.EnvironmentID}
	if status != "" {
		q += ` AND status=?`
		args = append(args, status)
	}
	q += ` ORDER BY created_at ASC LIMIT ?`
	args = append(args, limit)
	rows, err := d.opt.DB.QueryContext(ctx, q, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []map[string]any
	for rows.Next() {
		m, err := scanMessage(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, messageProjection(m))
	}
	return out, rows.Err()
}

type messageRow struct {
	id                string
	workspaceID       string
	environmentID     string
	kind              string
	senderID          string
	status            string
	target            string
	conversationToken string
	providerMessageID string
	attempts          []messageAttempt
	idempotencyKey    string
	err               string
	createdAt         string
	updatedAt         string
}

func (d *Dispatcher) loadMessage(ctx context.Context, id string) (messageRow, error) {
	return d.loadMessageScoped(ctx, ports.EnvScope{}, id)
}

func (d *Dispatcher) loadMessageScoped(ctx context.Context, env ports.EnvScope, id string) (messageRow, error) {
	q := `SELECT id, workspace_id, environment_id, kind, COALESCE(sender_id,''), status, target,
	             COALESCE(conversation_token,''), COALESCE(provider_message_id,''), COALESCE(attempts,'[]'),
	             COALESCE(idempotency_key,''), COALESCE(error,''), created_at, updated_at
	        FROM message WHERE id=?`
	args := []any{id}
	if env.WorkspaceID != "" {
		q += ` AND workspace_id=? AND environment_id=?`
		args = append(args, env.WorkspaceID, env.EnvironmentID)
	}
	m, err := scanMessage(d.opt.DB.QueryRowContext(ctx, q, args...))
	if errors.Is(err, sql.ErrNoRows) || errors.Is(err, ports.ErrNotFound) {
		return m, ports.ErrNotFound
	}
	return m, err
}

func scanMessage(sc scanner) (messageRow, error) {
	var (
		m        messageRow
		attempts string
	)
	err := sc.Scan(&m.id, &m.workspaceID, &m.environmentID, &m.kind, &m.senderID, &m.status,
		&m.target, &m.conversationToken, &m.providerMessageID, &attempts,
		&m.idempotencyKey, &m.err, &m.createdAt, &m.updatedAt)
	if err != nil {
		return m, err
	}
	_ = json.Unmarshal([]byte(attempts), &m.attempts)
	return m, nil
}

func messageProjection(m messageRow) map[string]any {
	var target messageTarget
	_ = json.Unmarshal([]byte(m.target), &target)
	out := map[string]any{
		"id":         m.id,
		"kind":       m.kind,
		"sender_id":  m.senderID,
		"status":     m.status,
		"target":     target,
		"attempts":   m.attempts,
		"created_at": m.createdAt,
		"updated_at": m.updatedAt,
	}
	if m.providerMessageID != "" {
		out["provider_message_id"] = m.providerMessageID
	}
	if m.conversationToken != "" {
		out["conversation_token"] = m.conversationToken
	}
	if m.idempotencyKey != "" {
		out["idempotency_key"] = m.idempotencyKey
	}
	if m.err != "" {
		out["error"] = m.err
	}
	return out
}

func appendAttempt(prev []messageAttempt, a messageAttempt) []messageAttempt {
	out := make([]messageAttempt, len(prev)+1)
	copy(out, prev)
	out[len(prev)] = a
	return out
}

// --- background drain -------------------------------------------------------

// Run processes due messages on an interval until the returned stop func is
// called. Each tick is bounded by the interval.
func (d *Dispatcher) Run(interval time.Duration) func() {
	if interval <= 0 {
		return func() {}
	}
	d.mu.Lock()
	d.stop = make(chan struct{})
	stop := d.stop
	d.mu.Unlock()
	go func() {
		t := time.NewTicker(interval)
		defer t.Stop()
		for {
			select {
			case <-stop:
				return
			case <-t.C:
				cctx, cancel := context.WithTimeout(context.Background(), interval)
				_, _ = d.ProcessDue(cctx, 50)
				cancel()
			}
		}
	}()
	return func() { d.stopOnce.Do(func() { close(stop) }) }
}

// ProcessDue processes up to limit due messages (accepted, or retrying past its
// backoff), returning how many were attempted.
func (d *Dispatcher) ProcessDue(ctx context.Context, limit int) (int, error) {
	if limit <= 0 {
		limit = 50
	}
	rows, err := d.opt.DB.QueryContext(ctx,
		`SELECT id FROM message WHERE status IN ('accepted','retrying') ORDER BY created_at ASC LIMIT ?`,
		limit)
	if err != nil {
		return 0, err
	}
	var ids []string
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			rows.Close()
			return 0, err
		}
		ids = append(ids, id)
	}
	rows.Close()
	n := 0
	for _, id := range ids {
		m, lerr := d.loadMessage(ctx, id)
		if lerr != nil {
			continue
		}
		if m.status == "retrying" && !d.due(m) {
			continue
		}
		_ = d.Process(ctx, id)
		n++
	}
	return n, nil
}

// due reports whether a retrying message's backoff has elapsed.
func (d *Dispatcher) due(m messageRow) bool {
	if len(m.attempts) == 0 {
		return true
	}
	next := m.attempts[len(m.attempts)-1].NextAt
	if next == "" {
		return true
	}
	t, err := time.Parse(time.RFC3339, next)
	return err != nil || !d.opt.Now().UTC().Before(t)
}

// --- plumbing ---------------------------------------------------------------

func (d *Dispatcher) emit(ctx context.Context, env ports.EnvScope, typ string, data map[string]any) {
	if d.opt.Events == nil || env.WorkspaceID == "" {
		return
	}
	cctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 2*time.Second)
	defer cancel()
	_, _ = d.opt.Events.Append(cctx, []ports.Event{{
		WorkspaceID: env.WorkspaceID, EnvironmentID: env.EnvironmentID, Type: typ, Data: data,
	}})
}

func (d *Dispatcher) immediate(ctx context.Context, fn func(conn *sql.Conn) error) error {
	conn, err := d.opt.DB.Conn(ctx)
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

func envScope(m messageRow) ports.EnvScope {
	return ports.EnvScope{WorkspaceID: m.workspaceID, EnvironmentID: m.environmentID}
}

func nextUTCMidnight(now time.Time) time.Time {
	return time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, time.UTC).Add(24 * time.Hour)
}

// hasCtl reports whether s contains a C0 control character or DEL. These are
// never valid in an RFC 5322 header value and are the vector for header
// injection (CR/LF) and log/terminal corruption.
func hasCtl(s string) bool {
	for i := 0; i < len(s); i++ {
		if c := s[i]; c < 0x20 || c == 0x7f {
			return true
		}
	}
	return false
}

// validateHeaderFields rejects control characters in the fields that become
// RFC 5322 headers (recipients, subject, custom header name/value) at the input
// boundary, so a bad request fails with validation_failed instead of being
// persisted and only caught at send time. The body is exempt.
func validateHeaderFields(to []string, subject string, headers map[string]string) error {
	for _, addr := range to {
		if hasCtl(addr) {
			return validation("recipient contains control characters", "/to")
		}
	}
	if hasCtl(subject) {
		return validation("subject contains control characters", "/subject")
	}
	for k, v := range headers {
		if !validHeaderName(k) {
			return validation("invalid header name", "/headers")
		}
		if hasCtl(v) {
			return validation("header value contains control characters", "/headers")
		}
	}
	return nil
}

func validation(msg, pointer string) *ports.Error {
	return &ports.Error{Code: "validation_failed", Message: msg, HTTPStatus: 422, Pointers: []string{pointer}}
}

func codeOf(err error) string {
	var pe *ports.Error
	if errors.As(err, &pe) && pe.Code != "" {
		return pe.Code
	}
	return "delivery_error"
}

func nowRFC(now func() time.Time) string { return now().UTC().Format(time.RFC3339) }

func str(v any) string {
	s, _ := v.(string)
	return s
}

func intOf(v any) (int64, bool) {
	switch n := v.(type) {
	case float64:
		return int64(n), true
	case int:
		return int64(n), true
	case int64:
		return n, true
	case json.Number:
		i, err := n.Int64()
		return i, err == nil
	}
	return 0, false
}

func boolInt(b bool) int {
	if b {
		return 1
	}
	return 0
}

func bodyBool(body map[string]any, key string, def bool) bool {
	if v, ok := body[key].(bool); ok {
		return v
	}
	return def
}

func nullable(s string) any {
	if s == "" {
		return nil
	}
	return s
}

func nullableInt(v int64, ok bool) any {
	if !ok {
		return nil
	}
	return v
}

func newID(prefix string) string {
	var b [12]byte
	if _, err := rand.Read(b[:]); err != nil {
		panic("sender: entropy source failed: " + err.Error())
	}
	return prefix + hex.EncodeToString(b[:])
}
