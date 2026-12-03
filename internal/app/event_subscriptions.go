package app

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"time"

	event "acpprod/internal/event-bus-outbox"
	"acpprod/internal/platform/db"
	"acpprod/internal/platform/netpolicy"
	"acpprod/internal/ports"
)

// eventSubscription is the durable outbound callback registration.
type eventSubscription struct {
	ID           string
	URL          string
	SecretRef    string
	EventTypes   []string
	Status       string
	FailureCount int
	LastError    string
	CreatedAt    time.Time
}

func subValidation(msg, ptr string) error {
	return &ports.Error{
		Code:       "validation_failed",
		Message:    msg,
		HTTPStatus: http.StatusUnprocessableEntity,
		Pointers:   []string{ptr},
	}
}

func (s *eventSubscription) toMap() map[string]any {
	return map[string]any{
		"id":            s.ID,
		"url":           s.URL,
		"event_types":   s.EventTypes,
		"secret":        s.SecretRef, // reference, never the plaintext secret
		"status":        s.Status,
		"failure_count": s.FailureCount,
		"last_error":    s.LastError,
		"created_at":    s.CreatedAt.UTC().Format(time.RFC3339),
	}
}

func scanEventSubscription(sc rowScanner) (*eventSubscription, error) {
	var s eventSubscription
	var types, created string
	if err := sc.Scan(&s.ID, &s.URL, &s.SecretRef, &types, &s.Status,
		&s.FailureCount, &s.LastError, &created); err != nil {
		return nil, err
	}
	if types == "" {
		types = "[]"
	}
	_ = json.Unmarshal([]byte(types), &s.EventTypes)
	s.CreatedAt, _ = time.Parse(time.RFC3339, created)
	return &s, nil
}

// EventSubscriptionCreate validates and stores a callback registration. The
// secret is a resolver reference (env:/file:), never a plaintext credential.
func (r *Runtime) EventSubscriptionCreate(ctx context.Context, env ports.EnvScope, in map[string]any) (map[string]any, error) {
	rawURL, _ := in["url"].(string)
	secret, _ := in["secret"].(string)
	types, err := stringSlice(in["event_types"])
	if err != nil {
		return nil, subValidation("event_types must be an array of strings", "/event_types")
	}
	if strings.TrimSpace(rawURL) == "" {
		return nil, subValidation("url is required", "/url")
	}
	if err := netpolicy.CheckURL(ctx, rawURL, r.eventSubAllowPrivate); err != nil {
		return nil, subValidation(err.Error(), "/url")
	}
	if len(types) == 0 {
		return nil, subValidation("event_types is required", "/event_types")
	}
	for _, t := range types {
		if strings.TrimSpace(t) == "" {
			return nil, subValidation("event_types must not contain empty values", "/event_types")
		}
	}
	if err := r.checkSecretRef(ctx, secret); err != nil {
		return nil, err
	}
	id := idOrRandom("sub_")
	rawTypes, _ := json.Marshal(types)
	if _, err := r.DB.ExecContext(ctx, `
		INSERT INTO event_subscription
		  (id, workspace_id, environment_id, url, event_types, secret_ref, status,
		   failure_count, created_at)
		VALUES (?, ?, ?, ?, ?, ?, 'active', 0, ?)`,
		id, env.WorkspaceID, env.EnvironmentID, rawURL, string(rawTypes), secret,
		time.Now().UTC().Format(time.RFC3339)); err != nil {
		return nil, err
	}
	return r.EventSubscriptionGet(ctx, env, id)
}

func (r *Runtime) checkSecretRef(ctx context.Context, ref string) error {
	return r.checkSecretRefAt(ctx, ref, "/secret")
}

func (r *Runtime) checkSecretRefAt(ctx context.Context, ref, pointer string) error {
	ref = strings.TrimSpace(ref)
	if ref == "" {
		return subValidation("secret is required", pointer)
	}
	// The contract accepts only env:/file: references. A bare value (or the
	// resolver's inline fallback) would be stored and echoed as plaintext, so it
	// is rejected before it reaches the database.
	switch {
	case strings.HasPrefix(ref, "env:"):
		if strings.TrimSpace(strings.TrimPrefix(ref, "env:")) == "" {
			return subValidation("secret env reference must name a variable", pointer)
		}
	case strings.HasPrefix(ref, "file:"):
		if strings.TrimSpace(strings.TrimPrefix(ref, "file:")) == "" {
			return subValidation("secret file reference must name a path", pointer)
		}
	default:
		return subValidation("secret must be an env: or file: reference", pointer)
	}
	if r.SecretResolver == nil {
		return subValidation("secret resolver is not configured", pointer)
	}
	ok, err := r.SecretResolver.Present(ctx, ref)
	if err != nil || !ok {
		return subValidation("secret reference cannot be resolved", pointer)
	}
	return nil
}

// EventSubscriptionList returns this environment's subscriptions newest first.
func (r *Runtime) EventSubscriptionList(ctx context.Context, env ports.EnvScope) ([]map[string]any, error) {
	rows, err := r.DB.QueryContext(ctx, `
		SELECT id, url, secret_ref, COALESCE(event_types,'[]'), status,
		       failure_count, COALESCE(last_error,''), created_at
		  FROM event_subscription
		 WHERE workspace_id = ? AND environment_id = ?
		 ORDER BY created_at DESC, id DESC`, env.WorkspaceID, env.EnvironmentID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make([]map[string]any, 0)
	for rows.Next() {
		s, err := scanEventSubscription(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, s.toMap())
	}
	return out, rows.Err()
}

// EventSubscriptionGet returns one subscription or ErrNotFound.
func (r *Runtime) EventSubscriptionGet(ctx context.Context, env ports.EnvScope, id string) (map[string]any, error) {
	s, err := r.loadEventSubscription(ctx, env, id)
	if err != nil {
		return nil, err
	}
	return s.toMap(), nil
}

func (r *Runtime) loadEventSubscription(ctx context.Context, env ports.EnvScope, id string) (*eventSubscription, error) {
	row := r.DB.QueryRowContext(ctx, `
		SELECT id, url, secret_ref, COALESCE(event_types,'[]'), status,
		       failure_count, COALESCE(last_error,''), created_at
		  FROM event_subscription
		 WHERE id = ? AND workspace_id = ? AND environment_id = ?`,
		id, env.WorkspaceID, env.EnvironmentID)
	s, err := scanEventSubscription(row)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, ports.ErrNotFound
		}
		return nil, err
	}
	return s, nil
}

// EventSubscriptionUpdate applies the mutable fields (url/event_types/secret/
// status). Unknown or empty updates are validation failures.
func (r *Runtime) EventSubscriptionUpdate(ctx context.Context, env ports.EnvScope, id string, in map[string]any) (map[string]any, error) {
	sets := make([]string, 0, 4)
	args := make([]any, 0, 8)
	if v, ok := in["url"]; ok {
		rawURL, _ := v.(string)
		if strings.TrimSpace(rawURL) == "" {
			return nil, subValidation("url must not be empty", "/url")
		}
		if err := netpolicy.CheckURL(ctx, rawURL, r.eventSubAllowPrivate); err != nil {
			return nil, subValidation(err.Error(), "/url")
		}
		sets = append(sets, "url = ?")
		args = append(args, rawURL)
	}
	if v, ok := in["event_types"]; ok {
		types, err := stringSlice(v)
		if err != nil || len(types) == 0 {
			return nil, subValidation("event_types must be a non-empty array", "/event_types")
		}
		raw, _ := json.Marshal(types)
		sets = append(sets, "event_types = ?")
		args = append(args, string(raw))
	}
	if v, ok := in["secret"]; ok {
		secret, _ := v.(string)
		if err := r.checkSecretRef(ctx, secret); err != nil {
			return nil, err
		}
		sets = append(sets, "secret_ref = ?")
		args = append(args, secret)
	}
	if v, ok := in["status"]; ok {
		status, _ := v.(string)
		switch status {
		case "active", "paused", "disabled":
		default:
			return nil, subValidation("status must be active|paused|disabled", "/status")
		}
		sets = append(sets, "status = ?")
		args = append(args, status)
	}
	if len(sets) == 0 {
		return nil, subValidation("empty update", "")
	}
	args = append(args, id, env.WorkspaceID, env.EnvironmentID)
	res, err := r.DB.ExecContext(ctx,
		"UPDATE event_subscription SET "+strings.Join(sets, ", ")+
			" WHERE id = ? AND workspace_id = ? AND environment_id = ?", args...)
	if err != nil {
		return nil, err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return nil, ports.ErrNotFound
	}
	return r.EventSubscriptionGet(ctx, env, id)
}

// EventSubscriptionDelete removes the subscription; delivery rows remain as
// audit history and the dispatcher drops them when the subscription is gone.
func (r *Runtime) EventSubscriptionDelete(ctx context.Context, env ports.EnvScope, id string) error {
	res, err := r.DB.ExecContext(ctx,
		`DELETE FROM event_subscription WHERE id = ? AND workspace_id = ? AND environment_id = ?`,
		id, env.WorkspaceID, env.EnvironmentID)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ports.ErrNotFound
	}
	return nil
}

// EventSubscriptionTest enqueues one synthetic delivery addressed to this
// subscription (its event type is intentionally not a normal turn event).
func (r *Runtime) EventSubscriptionTest(ctx context.Context, env ports.EnvScope, id string) (map[string]any, error) {
	sub, err := r.loadEventSubscription(ctx, env, id)
	if err != nil {
		return nil, err
	}
	ev := ports.Event{
		ID:            idOrRandom("evt_"),
		WorkspaceID:   env.WorkspaceID,
		EnvironmentID: env.EnvironmentID,
		Type:          "subscription.test",
		OccurredAt:    time.Now().UTC(),
		Data:          map[string]any{"subscription_id": sub.ID},
	}
	if _, err := r.EventLog.Append(ctx, []ports.Event{ev}); err != nil {
		return nil, err
	}
	outbox := event.NewOutbox(r.DB)
	d := ports.Delivery{ID: idOrRandom("dlv_"), Kind: "event_subscription", SubscriptionID: sub.ID, Event: ev}
	if err := outbox.Enqueue(ctx, d); err != nil {
		return nil, err
	}
	return map[string]any{"delivery_id": d.ID, "event_id": ev.ID, "status": "queued"}, nil
}

// EventSubscriptionReplay resets exactly one dead outbox delivery for this
// subscription back to pending so the dispatcher retries it. It never performs
// delivery I/O itself, and refuses deliveries that are not dead (including a
// second replay of a row that is already pending).
func (r *Runtime) EventSubscriptionReplay(ctx context.Context, env ports.EnvScope, id string, in map[string]any) (map[string]any, error) {
	deliveryID, _ := in["delivery_id"].(string)
	deliveryID = strings.TrimSpace(deliveryID)
	if deliveryID == "" {
		return nil, subValidation("delivery_id is required", "/delivery_id")
	}
	if _, err := r.loadEventSubscription(ctx, env, id); err != nil {
		return nil, err
	}
	now := time.Now().Unix()
	err := r.DB.Do(ctx, func(tx *sql.Tx) error {
		var status string
		err := tx.QueryRowContext(ctx, `
			SELECT status FROM outbox
			 WHERE id = ? AND subscription_id = ? AND workspace_id = ? AND environment_id = ?
			   AND kind = 'event_subscription'`,
			deliveryID, id, env.WorkspaceID, env.EnvironmentID).Scan(&status)
		if errors.Is(err, sql.ErrNoRows) {
			return ports.ErrNotFound
		}
		if err != nil {
			return err
		}
		if status != "dead" {
			return deliveryNotDead()
		}
		res, err := tx.ExecContext(ctx, `
			UPDATE outbox
			   SET status = 'pending', attempts = 0, next_attempt = ?,
			       lease_owner = NULL, lease_expires_at = NULL, delivered_at = NULL
			 WHERE id = ? AND subscription_id = ? AND workspace_id = ? AND environment_id = ?
			   AND kind = 'event_subscription' AND status = 'dead'`,
			now, deliveryID, id, env.WorkspaceID, env.EnvironmentID)
		if err != nil {
			return err
		}
		if n, err := res.RowsAffected(); err != nil {
			return err
		} else if n == 0 {
			// The row changed between the check and the update; it is no longer
			// a dead delivery this handler may replay.
			return deliveryNotDead()
		}
		_, err = tx.ExecContext(ctx, `
			UPDATE event_subscription
			   SET status = 'active', failure_count = 0, last_error = NULL
			 WHERE id = ? AND workspace_id = ? AND environment_id = ?`,
			id, env.WorkspaceID, env.EnvironmentID)
		return err
	})
	if err != nil {
		return nil, err
	}
	return map[string]any{
		"replayed":        true,
		"subscription_id": id,
		"delivery_id":     deliveryID,
		"status":          "pending",
	}, nil
}

func deliveryNotDead() *ports.Error {
	return &ports.Error{
		Code:       "delivery_not_dead",
		Message:    "only dead deliveries can be replayed",
		HTTPStatus: http.StatusUnprocessableEntity,
		Pointers:   []string{"/delivery_id"},
	}
}

// EventSubscriptionDeliveries returns recent outbox rows for this subscription.
func (r *Runtime) EventSubscriptionDeliveries(ctx context.Context, env ports.EnvScope, id string) ([]map[string]any, error) {
	if _, err := r.loadEventSubscription(ctx, env, id); err != nil {
		return nil, err
	}
	rows, err := r.DB.QueryContext(ctx, `
		SELECT o.id, o.event_id, e.type, o.status, o.attempts,
		       o.next_attempt, COALESCE(o.delivered_at,'')
		  FROM outbox o JOIN event e ON e.id = o.event_id
		 WHERE o.subscription_id = ? AND o.workspace_id = ? AND o.environment_id = ?
		 ORDER BY o.created_at DESC, o.id DESC LIMIT 200`,
		id, env.WorkspaceID, env.EnvironmentID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make([]map[string]any, 0)
	for rows.Next() {
		var id, eventID, typ, status, delivered string
		var attempts, next int64
		if err := rows.Scan(&id, &eventID, &typ, &status, &attempts, &next, &delivered); err != nil {
			return nil, err
		}
		out = append(out, map[string]any{
			"id": id, "event_id": eventID, "event_type": typ, "status": status,
			"attempts": attempts, "next_attempt": next, "delivered_at": delivered,
		})
	}
	return out, rows.Err()
}

func stringSlice(v any) ([]string, error) {
	switch xs := v.(type) {
	case []any:
		out := make([]string, 0, len(xs))
		for _, x := range xs {
			s, ok := x.(string)
			if !ok {
				return nil, fmt.Errorf("not a string")
			}
			out = append(out, s)
		}
		return out, nil
	case []string:
		return append([]string(nil), xs...), nil
	default:
		return nil, fmt.Errorf("not an array")
	}
}

// --- dispatcher -------------------------------------------------------------

var eventRetryDelays = []time.Duration{
	time.Minute, 5 * time.Minute, 30 * time.Minute,
	2 * time.Hour, 6 * time.Hour, 24 * time.Hour,
}

// startEventSubscriptions runs the fan-out (event -> outbox) and the dispatcher
// (outbox -> HTTPS callback) until the returned stop func is called.
func startEventSubscriptions(ctx context.Context, database *db.DB, log ports.EventLog, resolver ports.SecretResolver, allowPrivate bool, baseClient *http.Client) (func(), error) {
	if database == nil || log == nil {
		return func() {}, nil
	}
	outbox := event.NewOutbox(database)
	last, err := lastEventSubSeq(ctx, database)
	if err != nil {
		return nil, err
	}
	subCtx, cancel := context.WithCancel(ctx)
	ch, err := log.Subscribe(subCtx, ports.Filter{}, last+1)
	if err != nil {
		cancel()
		return nil, err
	}
	go fanOutEventSubscriptions(subCtx, database, outbox, ch)
	go dispatchEventSubscriptions(subCtx, database, outbox, resolver, allowPrivate, baseClient)
	return cancel, nil
}

func lastEventSubSeq(ctx context.Context, database *db.DB) (uint64, error) {
	var max int64
	err := database.QueryRowContext(ctx, `
		SELECT COALESCE(MAX(e.seq), 0)
		  FROM outbox o JOIN event e ON e.id = o.event_id
		 WHERE o.kind = 'event_subscription'`).Scan(&max)
	if err != nil {
		return 0, err
	}
	return uint64(max), nil
}

func fanOutEventSubscriptions(ctx context.Context, database *db.DB, outbox *event.Outbox, ch <-chan ports.Event) {
	for {
		select {
		case <-ctx.Done():
			return
		case ev, ok := <-ch:
			if !ok {
				return
			}
			subs, err := activeSubscriptions(ctx, database, ev.WorkspaceID, ev.EnvironmentID)
			if err != nil {
				continue
			}
			for _, sub := range subs {
				if ev.OccurredAt.Before(sub.CreatedAt) || !matchesEventType(sub.EventTypes, ev.Type) {
					continue
				}
				var exists int
				err := database.QueryRowContext(ctx,
					`SELECT 1 FROM outbox WHERE subscription_id = ? AND event_id = ? LIMIT 1`,
					sub.ID, ev.ID).Scan(&exists)
				if err == nil {
					continue // already enqueued (restart/duplicate replay)
				}
				_ = outbox.Enqueue(ctx, ports.Delivery{
					Kind: "event_subscription", SubscriptionID: sub.ID, Event: ev,
				})
			}
		}
	}
}

func activeSubscriptions(ctx context.Context, database *db.DB, ws, env string) ([]*eventSubscription, error) {
	rows, err := database.QueryContext(ctx, `
		SELECT id, url, secret_ref, COALESCE(event_types,'[]'), status,
		       failure_count, COALESCE(last_error,''), created_at
		  FROM event_subscription
		 WHERE workspace_id = ? AND environment_id = ? AND status = 'active'`, ws, env)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []*eventSubscription
	for rows.Next() {
		s, err := scanEventSubscription(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, s)
	}
	return out, rows.Err()
}

func matchesEventType(types []string, eventType string) bool {
	for _, t := range types {
		if t == eventType {
			return true
		}
		if strings.HasSuffix(t, ".*") && strings.HasPrefix(eventType, strings.TrimSuffix(t, "*")) {
			return true
		}
	}
	return false
}

func dispatchEventSubscriptions(ctx context.Context, database *db.DB, outbox *event.Outbox, resolver ports.SecretResolver, allowPrivate bool, baseClient *http.Client) {
	ticker := time.NewTicker(200 * time.Millisecond)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			items, err := outbox.Claim(ctx, 30*time.Second, 10)
			if err != nil {
				continue
			}
			for _, d := range items {
				deliverEventSubscription(ctx, database, outbox, resolver, allowPrivate, baseClient, d)
			}
		}
	}
}

func deliverEventSubscription(ctx context.Context, database *db.DB, outbox *event.Outbox, resolver ports.SecretResolver, allowPrivate bool, baseClient *http.Client, d ports.Delivery) {
	sub, err := loadSubByID(ctx, database, d.SubscriptionID)
	if err != nil || sub == nil || sub.Status != "active" {
		_ = outbox.Ack(ctx, d.ID)
		return
	}
	secret, err := resolver.Resolve(ctx, sub.SecretRef)
	if err != nil {
		eventSubFailed(ctx, database, outbox, d, sub.ID, "secret resolve failed")
		return
	}
	body, _ := json.Marshal(map[string]any{
		"id": d.Event.ID, "seq": d.Event.Seq,
		"workspace_id": d.Event.WorkspaceID, "environment_id": d.Event.EnvironmentID,
		"session_id": d.Event.SessionID, "turn_id": d.Event.TurnID,
		"type": d.Event.Type, "occurred_at": d.Event.OccurredAt.UTC().Format(time.RFC3339),
		"data": d.Event.Data, "trace_id": d.Event.TraceID,
	})
	ts := fmt.Sprintf("%d", time.Now().Unix())
	mac := hmac.New(sha256.New, secret.Value)
	mac.Write([]byte(ts + "."))
	mac.Write(body)
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, sub.URL, strings.NewReader(string(body)))
	if err != nil {
		eventSubFailed(ctx, database, outbox, d, sub.ID, err.Error())
		return
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("X-ACP-Event", d.Event.Type)
	req.Header.Set("X-ACP-Delivery", d.ID)
	req.Header.Set("X-ACP-Timestamp", ts)
	req.Header.Set("X-ACP-Signature", "v1="+hex.EncodeToString(mac.Sum(nil)))
	client := netpolicy.SafeClient(baseClient, 15*time.Second, allowPrivate)
	resp, err := client.Do(req)
	if err == nil {
		resp.Body.Close()
		if resp.StatusCode >= 200 && resp.StatusCode < 300 {
			if err := outbox.Ack(ctx, d.ID); err == nil {
				_, _ = database.ExecContext(ctx,
					`UPDATE event_subscription SET failure_count = 0, last_error = NULL WHERE id = ?`, sub.ID)
			}
			return
		}
	}
	eventSubFailed(ctx, database, outbox, d, sub.ID, "callback returned non-2xx")
}

func loadSubByID(ctx context.Context, database *db.DB, id string) (*eventSubscription, error) {
	row := database.QueryRowContext(ctx, `
		SELECT id, url, secret_ref, COALESCE(event_types,'[]'), status,
		       failure_count, COALESCE(last_error,''), created_at
		  FROM event_subscription WHERE id = ?`, id)
	s, err := scanEventSubscription(row)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, nil
		}
		return nil, err
	}
	return s, nil
}

func eventSubFailed(ctx context.Context, database *db.DB, outbox *event.Outbox, d ports.Delivery, subID, msg string) {
	dead := d.Attempts >= len(eventRetryDelays)
	var retry time.Time
	if !dead {
		retry = time.Now().Add(eventRetryDelays[d.Attempts])
	}
	_ = outbox.Nack(ctx, d.ID, retry, dead)
	status := "active"
	if dead {
		status = "paused"
	}
	_, _ = database.ExecContext(ctx,
		`UPDATE event_subscription SET failure_count = failure_count + 1,
		        last_error = ?, status = ? WHERE id = ?`, msg, status, subID)
}
