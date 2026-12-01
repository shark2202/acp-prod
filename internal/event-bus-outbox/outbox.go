package event

import (
	"context"
	"database/sql"
	"encoding/json"
	"time"

	"acpprod/internal/platform/db"
	"acpprod/internal/ports"
)

// Outbox is the durable at-least-once delivery queue: Enqueue enqueues,
// Claim leases due rows, Ack marks delivered, and Nack reschedules or
// dead-letters. Status transitions follow event-bus-outbox.md §5.
type Outbox struct {
	db    *db.DB
	owner string // lease owner id for this dispatcher instance
}

var _ ports.Outbox = (*Outbox)(nil)

// NewOutbox builds an Outbox over the shared, already-migrated database handle.
func NewOutbox(database *db.DB) *Outbox {
	return &Outbox{db: database, owner: newID("obx_")}
}

// Enqueue inserts a pending delivery due at NextAttempt (now when zero).
func (o *Outbox) Enqueue(ctx context.Context, d ports.Delivery) error {
	return o.immediate(ctx, func(conn *sql.Conn) error {
		return enqueueDelivery(ctx, conn, d)
	})
}

// Claim leases up to limit due deliveries (pending, or claimed with an expired
// lease) and marks them claimed by this dispatcher. The embedded event row is
// joined so callers can sign and POST it.
func (o *Outbox) Claim(ctx context.Context, lease time.Duration, limit int) ([]ports.Delivery, error) {
	if limit <= 0 {
		limit = 1
	}
	leaseSecs := int64(lease / time.Second)
	if leaseSecs < 1 {
		leaseSecs = 1
	}
	var out []ports.Delivery
	err := o.immediate(ctx, func(conn *sql.Conn) error {
		now := time.Now().Unix()
		rows, err := conn.QueryContext(ctx,
			`SELECT o.id, o.kind, o.subscription_id, o.attempts, o.next_attempt,
			        e.id, e.seq, e.workspace_id, e.environment_id, e.session_id,
			        e.turn_id, e.type, e.occurred_at, e.data, e.trace_id, e.storage_ref
			   FROM outbox o
			   JOIN event e ON e.id = o.event_id
			  WHERE (o.status = 'pending'  AND o.next_attempt  <= ?)
			     OR (o.status = 'claimed'  AND o.lease_expires_at <= ?)
			  ORDER BY o.next_attempt ASC, o.id ASC
			  LIMIT ?`,
			now, now, limit)
		if err != nil {
			return err
		}
		for rows.Next() {
			d, err := scanDelivery(rows)
			if err != nil {
				rows.Close()
				return err
			}
			out = append(out, d)
		}
		if err := rows.Err(); err != nil {
			rows.Close()
			return err
		}
		rows.Close()
		expiry := now + leaseSecs
		for _, d := range out {
			if _, err := conn.ExecContext(ctx,
				`UPDATE outbox
				    SET status = 'claimed', lease_owner = ?, lease_expires_at = ?
				  WHERE id = ?`,
				o.owner, expiry, d.ID); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return out, nil
}

// Ack marks a delivery delivered.
func (o *Outbox) Ack(ctx context.Context, id string) error {
	return o.immediate(ctx, func(conn *sql.Conn) error {
		res, err := conn.ExecContext(ctx,
			`UPDATE outbox SET status = 'delivered', delivered_at = ?
			  WHERE id = ?`,
			nowRFC(), id)
		if err != nil {
			return err
		}
		return requireOneRow(res)
	})
}

// Nack reschedules (retryAt, status pending, attempts+1) or dead-letters
// (dead=true, status dead).
func (o *Outbox) Nack(ctx context.Context, id string, retryAt time.Time, dead bool) error {
	return o.immediate(ctx, func(conn *sql.Conn) error {
		var (
			res sql.Result
			err error
		)
		if dead {
			res, err = conn.ExecContext(ctx,
				`UPDATE outbox SET status = 'dead', attempts = attempts + 1
				  WHERE id = ?`, id)
		} else {
			next := retryAt.Unix()
			if retryAt.IsZero() {
				next = time.Now().Unix()
			}
			res, err = conn.ExecContext(ctx,
				`UPDATE outbox
				    SET status = 'pending', next_attempt = ?, attempts = attempts + 1,
				        lease_owner = NULL, lease_expires_at = NULL
				  WHERE id = ?`, next, id)
		}
		if err != nil {
			return err
		}
		return requireOneRow(res)
	})
}

func (o *Outbox) immediate(ctx context.Context, fn func(conn *sql.Conn) error) error {
	return immediate(ctx, o.db.DB, fn)
}

func enqueueDelivery(ctx context.Context, conn *sql.Conn, d ports.Delivery) error {
	id := d.ID
	if id == "" {
		id = newID("dlv_")
	}
	if d.Event.ID == "" {
		return ports.New("validation_failed", "outbox event_id required")
	}
	if d.Kind == "" {
		return ports.New("validation_failed", "outbox kind required")
	}
	next := time.Now().Unix()
	if !d.NextAttempt.IsZero() {
		next = d.NextAttempt.Unix()
	}
	_, err := conn.ExecContext(ctx,
		`INSERT INTO outbox
		   (id, workspace_id, environment_id, kind, subscription_id, event_id,
		    attempts, status, next_attempt, created_at)
		 VALUES (?, ?, ?, ?, ?, ?, ?, 'pending', ?, ?)`,
		id, d.Event.WorkspaceID, d.Event.EnvironmentID, d.Kind,
		nullable(d.SubscriptionID), d.Event.ID, d.Attempts, next, nowRFC())
	return err
}

func scanDelivery(sc scanner) (ports.Delivery, error) {
	var (
		id             string
		kind           string
		subscriptionID sql.NullString
		attempts       int
		nextAttempt    int64
		event          ports.Event
		seq            int64
		sessionID      sql.NullString
		turnID         sql.NullString
		occurredRaw    string
		data           sql.NullString
		traceID        sql.NullString
		storageRef     sql.NullString
	)
	if err := sc.Scan(&id, &kind, &subscriptionID, &attempts, &nextAttempt,
		&event.ID, &seq, &event.WorkspaceID, &event.EnvironmentID, &sessionID,
		&turnID, &event.Type, &occurredRaw, &data, &traceID, &storageRef); err != nil {
		return ports.Delivery{}, err
	}
	event.Seq = uint64(seq)
	event.SessionID = sessionID.String
	event.TurnID = turnID.String
	event.TraceID = traceID.String
	event.StorageRef = storageRef.String
	if occurredRaw != "" {
		if t, err := time.Parse(time.RFC3339, occurredRaw); err == nil {
			event.OccurredAt = t
		}
	}
	if data.Valid && data.String != "" {
		m := map[string]any{}
		if err := json.Unmarshal([]byte(data.String), &m); err == nil {
			event.Data = m
		}
	}
	return ports.Delivery{
		ID:             id,
		Kind:           kind,
		SubscriptionID: subscriptionID.String,
		Event:          event,
		Attempts:       attempts,
		NextAttempt:    time.Unix(nextAttempt, 0).UTC(),
	}, nil
}

func requireOneRow(res sql.Result) error {
	n, err := res.RowsAffected()
	if err != nil {
		return err
	}
	if n == 0 {
		return ports.ErrNotFound
	}
	return nil
}
