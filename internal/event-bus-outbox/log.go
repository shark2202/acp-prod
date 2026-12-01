package event

import (
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"sync"
	"time"

	"acpprod/internal/platform/db"
	"acpprod/internal/ports"
)

// subBuffer is the per-subscription bounded channel capacity (design default).
const subBuffer = 1024

// readBatch bounds each replay page during Subscribe.
const readBatch = 256

// Log is the SQLite-backed EventLog plus its live subscriber fan-out.
type Log struct {
	db *db.DB

	mu   sync.Mutex
	subs map[*logSub]struct{}
}

var _ ports.EventLog = (*Log)(nil)

// NewLog builds a Log over the shared, already-migrated database handle.
func NewLog(database *db.DB) *Log {
	return &Log{db: database, subs: make(map[*logSub]struct{})}
}

type logSub struct {
	ch     chan ports.Event
	filter ports.Filter
	// wake nudges the subscription goroutine that new matching events may have
	// been committed. It carries no data; the goroutine re-reads the durable
	// log so delivery is exactly-once and in seq order regardless of timing.
	wake chan struct{}
}

// Append writes events in one immediate transaction, assigning each a
// workspace-monotonic seq and an evt_-prefixed id when absent. It returns the
// assigned seqs in order and, after commit, fans the events out to subscribers.
func (l *Log) Append(ctx context.Context, events []ports.Event) ([]uint64, error) {
	out := make([]ports.Event, 0, len(events))
	seqs := make([]uint64, 0, len(events))
	err := l.immediate(ctx, func(conn *sql.Conn) error {
		for _, e := range events {
			if e.WorkspaceID == "" {
				return ports.New("validation_failed", "event.workspace_id required")
			}
			var max int64
			if err := conn.QueryRowContext(ctx,
				`SELECT COALESCE(MAX(seq), 0) FROM event WHERE workspace_id = ?`,
				e.WorkspaceID).Scan(&max); err != nil {
				return err
			}
			seq := uint64(max) + 1
			id := e.ID
			if id == "" {
				id = newID("evt_")
			}
			occurred := e.OccurredAt
			if occurred.IsZero() {
				occurred = time.Now().UTC()
			}
			data := "{}"
			if e.Data != nil {
				raw, err := json.Marshal(e.Data)
				if err != nil {
					return err
				}
				data = string(raw)
			}
			if _, err := conn.ExecContext(ctx,
				`INSERT INTO event
				   (id, seq, workspace_id, environment_id, session_id, turn_id,
				    type, occurred_at, data, trace_id, storage_ref)
				 VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
				id, int64(seq), e.WorkspaceID, e.EnvironmentID,
				nullable(e.SessionID), nullable(e.TurnID), e.Type,
				occurred.UTC().Format(time.RFC3339), data,
				nullable(e.TraceID), nullable(e.StorageRef)); err != nil {
				return err
			}
			e.ID = id
			e.Seq = seq
			e.OccurredAt = occurred
			out = append(out, e)
			seqs = append(seqs, seq)
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	l.publish(out)
	return seqs, nil
}

// Read returns up to limit events with seq >= fromSeq (inclusive, per
// detailed-design/event-bus-outbox.md "回放 [fromSeq, Head]"), ordered by seq,
// applying the type-prefix and session filters. The returned cursor is the last
// seq read (or fromSeq when nothing matched). seq is per-workspace; for the
// single workspace MVP this is a global cursor.
func (l *Log) Read(ctx context.Context, fromSeq uint64, limit int, f ports.Filter) ([]ports.Event, uint64, error) {
	if limit <= 0 {
		limit = 100
	}
	if limit > 1000 {
		limit = 1000
	}
	query := `SELECT id, seq, workspace_id, environment_id, session_id, turn_id,
	                 type, occurred_at, data, trace_id, storage_ref
	            FROM event
	           WHERE seq >= ?`
	args := []any{int64(fromSeq)}
	if f.TypePrefix != "" {
		query += ` AND type LIKE ?`
		args = append(args, f.TypePrefix+"%")
	}
	if f.SessionID != "" {
		query += ` AND session_id = ?`
		args = append(args, f.SessionID)
	}
	query += ` ORDER BY seq ASC LIMIT ?`
	args = append(args, limit)

	rows, err := l.db.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, fromSeq, err
	}
	defer rows.Close()
	out := make([]ports.Event, 0, limit)
	for rows.Next() {
		e, err := scanEvent(rows)
		if err != nil {
			return nil, fromSeq, err
		}
		out = append(out, e)
	}
	if err := rows.Err(); err != nil {
		return nil, fromSeq, err
	}
	next := fromSeq
	if len(out) > 0 {
		next = out[len(out)-1].Seq
	}
	return out, next, nil
}

// Head returns the highest committed seq (0 when the log is empty).
func (l *Log) Head(ctx context.Context) (uint64, error) {
	var max int64
	if err := l.db.QueryRowContext(ctx,
		`SELECT COALESCE(MAX(seq), 0) FROM event`).Scan(&max); err != nil {
		return 0, err
	}
	return uint64(max), nil
}

// Subscribe streams matching events from fromSeq (inclusive) onward and then
// live. Delivery is driven by a per-subscription goroutine that reads the
// durable log directly and blocks on the bounded channel, so every event in the
// replay window [fromSeq, Head] is delivered exactly once and in seq order even
// when the consumer is slower than the writer. The writer is never blocked:
// publish only nudges the goroutine via a capacity-1 wake channel (FR-E4).
func (l *Log) Subscribe(ctx context.Context, f ports.Filter, fromSeq uint64) (<-chan ports.Event, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	sub := &logSub{
		ch:     make(chan ports.Event, subBuffer),
		filter: f,
		wake:   make(chan struct{}, 1),
	}
	l.mu.Lock()
	l.subs[sub] = struct{}{}
	l.mu.Unlock()
	go l.runSub(ctx, sub, fromSeq)
	return sub.ch, nil
}

// runSub delivers events [fromSeq, Head] and then follows the log live. It keeps
// a single forward-only cursor, so an event is sent once even though the replay
// and live phases share one read loop. When caught up it waits for a wake (a new
// append) or cancellation. Blocking on the channel paces replay to the consumer
// instead of dropping (design §4: replay [fromSeq, Head], bounded buffer).
func (l *Log) runSub(ctx context.Context, s *logSub, fromSeq uint64) {
	defer func() {
		l.remove(s)
		close(s.ch)
	}()
	cursor := fromSeq
	for {
		for {
			if ctx.Err() != nil {
				return
			}
			evs, _, err := l.Read(ctx, cursor, readBatch, s.filter)
			if err != nil {
				return
			}
			if len(evs) == 0 {
				break
			}
			for _, e := range evs {
				select {
				case s.ch <- e:
				case <-ctx.Done():
					return
				}
			}
			cursor = evs[len(evs)-1].Seq + 1
			if len(evs) < readBatch {
				break
			}
		}
		select {
		case <-ctx.Done():
			return
		case <-s.wake:
		}
	}
}

// publish wakes every matching subscriber that a new event may be available. It
// carries no event data and never blocks, so a slow consumer cannot stall
// Append (FR-E4); the subscriber re-reads the durable log to pick up the event.
func (l *Log) publish(events []ports.Event) {
	if len(events) == 0 {
		return
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	for sub := range l.subs {
		for _, e := range events {
			if matchFilter(sub.filter, e) {
				select {
				case sub.wake <- struct{}{}:
				default:
				}
				break
			}
		}
	}
}

func (l *Log) remove(sub *logSub) {
	l.mu.Lock()
	delete(l.subs, sub)
	l.mu.Unlock()
}

func matchFilter(f ports.Filter, e ports.Event) bool {
	if f.TypePrefix != "" && !hasPrefix(e.Type, f.TypePrefix) {
		return false
	}
	if f.SessionID != "" && e.SessionID != f.SessionID {
		return false
	}
	return true
}

func hasPrefix(s, prefix string) bool {
	return len(s) >= len(prefix) && s[:len(prefix)] == prefix
}

func scanEvent(sc scanner) (ports.Event, error) {
	var (
		id            string
		seq           int64
		workspaceID   string
		environmentID string
		sessionID     sql.NullString
		turnID        sql.NullString
		typ           string
		occurredRaw   string
		data          sql.NullString
		traceID       sql.NullString
		storageRef    sql.NullString
	)
	if err := sc.Scan(&id, &seq, &workspaceID, &environmentID, &sessionID, &turnID,
		&typ, &occurredRaw, &data, &traceID, &storageRef); err != nil {
		return ports.Event{}, err
	}
	e := ports.Event{
		ID:            id,
		Seq:           uint64(seq),
		WorkspaceID:   workspaceID,
		EnvironmentID: environmentID,
		SessionID:     sessionID.String,
		TurnID:        turnID.String,
		Type:          typ,
		TraceID:       traceID.String,
		StorageRef:    storageRef.String,
	}
	if occurredRaw != "" {
		if t, err := time.Parse(time.RFC3339, occurredRaw); err == nil {
			e.OccurredAt = t
		}
	}
	if data.Valid && data.String != "" {
		m := map[string]any{}
		if err := json.Unmarshal([]byte(data.String), &m); err == nil {
			e.Data = m
		}
	}
	return e, nil
}

// immediate runs fn in one BEGIN IMMEDIATE transaction on a dedicated conn.
func (l *Log) immediate(ctx context.Context, fn func(conn *sql.Conn) error) error {
	return immediate(ctx, l.db.DB, fn)
}

func immediate(ctx context.Context, db *sql.DB, fn func(conn *sql.Conn) error) error {
	conn, err := db.Conn(ctx)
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

type scanner interface {
	Scan(dest ...any) error
}

func nullable(s string) any {
	if s == "" {
		return nil
	}
	return s
}

func nowRFC() string { return time.Now().UTC().Format(time.RFC3339) }

func newID(prefix string) string {
	var b [12]byte
	if _, err := rand.Read(b[:]); err != nil {
		panic("event: entropy source failed: " + err.Error())
	}
	return prefix + hex.EncodeToString(b[:])
}
