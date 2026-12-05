package resource

import (
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"time"

	"acpprod/internal/platform/db"
	"acpprod/internal/ports"
)

// Store is the SQLite-backed ResourceStore + IdempotencyStore. Construct it
// with New; it holds no connection state of its own.
type Store struct {
	db *db.DB
}

var (
	_ ports.ResourceStore    = (*Store)(nil)
	_ ports.IdempotencyStore = (*Store)(nil)
)

// New builds a Store over the shared, already-migrated database handle.
func New(database *db.DB) *Store { return &Store{db: database} }

// execer is satisfied by *sql.DB, *sql.Conn and *sql.Tx, so the same SQL runs
// inside or outside a transaction.
type execer interface {
	ExecContext(ctx context.Context, query string, args ...any) (sql.Result, error)
	QueryContext(ctx context.Context, query string, args ...any) (*sql.Rows, error)
	QueryRowContext(ctx context.Context, query string, args ...any) *sql.Row
}

// Get returns one resource scoped to its (workspace, environment). A missing
// row, including one that exists only in another environment, is ErrNotFound.
func (s *Store) Get(ctx context.Context, ref ports.ResourceRef) (ports.Resource, error) {
	return getWithin(ctx, s.db, ref)
}

// Put runs a standalone CAS write (its own immediate transaction).
func (s *Store) Put(ctx context.Context, r ports.Resource, expectedGeneration uint64) (uint64, error) {
	var gen uint64
	err := s.Tx(ctx, func(tx ports.Tx) error {
		g, e := tx.Put(ctx, r, expectedGeneration)
		gen = g
		return e
	})
	return gen, err
}

// Delete removes a resource; deleting a row that does not exist in this scope
// (including cross-environment) is ErrNotFound.
func (s *Store) Delete(ctx context.Context, ref ports.ResourceRef) error {
	return s.immediate(ctx, func(conn *sql.Conn) error {
		res, err := conn.ExecContext(ctx,
			`DELETE FROM config_resource
			  WHERE workspace_id = ? AND environment_id = ? AND kind = ? AND key = ?`,
			ref.WorkspaceID, ref.EnvironmentID, ref.Kind, ref.Key)
		if err != nil {
			return err
		}
		n, err := res.RowsAffected()
		if err != nil {
			return err
		}
		if n == 0 {
			return ports.ErrNotFound
		}
		return nil
	})
}

// List returns resources of one kind in key order, using the last returned key
// as the opaque cursor. limit<=0 defaults to 100 and is capped at 1000.
func (s *Store) List(ctx context.Context, ref ports.ResourceRef, cursor string, limit int) ([]ports.Resource, string, error) {
	if limit <= 0 {
		limit = 100
	}
	if limit > 1000 {
		limit = 1000
	}
	rows, err := s.db.QueryContext(ctx,
		`SELECT id, key, spec, generation, updated_at
		   FROM config_resource
		  WHERE workspace_id = ? AND environment_id = ? AND kind = ?
		    AND key > ?
		  ORDER BY key ASC
		  LIMIT ?`,
		ref.WorkspaceID, ref.EnvironmentID, ref.Kind, cursor, limit+1)
	if err != nil {
		return nil, "", err
	}
	defer rows.Close()
	out := make([]ports.Resource, 0, limit)
	for rows.Next() {
		r, err := scanResource(rows, ref)
		if err != nil {
			return nil, "", err
		}
		out = append(out, r)
	}
	if err := rows.Err(); err != nil {
		return nil, "", err
	}
	next := ""
	if len(out) > limit {
		out = out[:limit]
		next = out[len(out)-1].Ref.Key
	}
	return out, next, nil
}

// Tx runs fn inside one BEGIN IMMEDIATE transaction. Committing requires fn to
// return nil; any error rolls back the resource row, events, outbox and audit
// writes atomically (port-contracts P5).
func (s *Store) Tx(ctx context.Context, fn func(ports.Tx) error) error {
	return s.immediate(ctx, func(conn *sql.Conn) error {
		return fn(&tx{conn: conn})
	})
}

// immediate opens a dedicated connection, begins BEGIN IMMEDIATE, runs fn and
// commits or rolls back. A single writer serializes all mutations.
func (s *Store) immediate(ctx context.Context, fn func(conn *sql.Conn) error) error {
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

// tx implements ports.Tx over one immediate transaction. It also remembers
// appended events so a following EnqueueOutbox can link to the last event id
// without the caller having to plumb the generated id.
type tx struct {
	conn     *sql.Conn
	appended []appendedEvent
}

type appendedEvent struct {
	id  string
	seq uint64
}

var _ ports.Tx = (*tx)(nil)

func (t *tx) Get(ctx context.Context, ref ports.ResourceRef) (ports.Resource, error) {
	return getWithin(ctx, t.conn, ref)
}

func (t *tx) Put(ctx context.Context, r ports.Resource, expectedGeneration uint64) (uint64, error) {
	return putWithin(ctx, t.conn, r, expectedGeneration)
}

func (t *tx) AppendEvent(ctx context.Context, e ports.Event) (uint64, error) {
	if e.WorkspaceID == "" {
		return 0, ports.New("validation_failed", "event.workspace_id required")
	}
	var max int64
	if err := t.conn.QueryRowContext(ctx,
		`SELECT COALESCE(MAX(seq), 0) FROM event WHERE workspace_id = ?`,
		e.WorkspaceID).Scan(&max); err != nil {
		return 0, err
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
			return 0, err
		}
		data = string(raw)
	}
	if _, err := t.conn.ExecContext(ctx,
		`INSERT INTO event
		   (id, seq, workspace_id, environment_id, session_id, turn_id,
		    type, occurred_at, data, trace_id, storage_ref)
		 VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		id, int64(seq), e.WorkspaceID, e.EnvironmentID,
		nullable(e.SessionID), nullable(e.TurnID), e.Type,
		occurred.UTC().Format(time.RFC3339), data,
		nullable(e.TraceID), nullable(e.StorageRef)); err != nil {
		return 0, err
	}
	t.appended = append(t.appended, appendedEvent{id: id, seq: seq})
	return seq, nil
}

func (t *tx) EnqueueOutbox(ctx context.Context, d ports.Delivery) error {
	id := d.ID
	if id == "" {
		id = newID("dlv_")
	}
	eventID := d.Event.ID
	if eventID == "" && len(t.appended) > 0 {
		eventID = t.appended[len(t.appended)-1].id
	}
	if eventID == "" {
		return ports.New("validation_failed", "outbox event_id required")
	}
	if d.Kind == "" {
		return ports.New("validation_failed", "outbox kind required")
	}
	next := time.Now().Unix()
	if !d.NextAttempt.IsZero() {
		next = d.NextAttempt.Unix()
	}
	_, err := t.conn.ExecContext(ctx,
		`INSERT INTO outbox
		   (id, workspace_id, environment_id, kind, subscription_id, event_id,
		    attempts, status, next_attempt, created_at)
		 VALUES (?, ?, ?, ?, ?, ?, ?, 'pending', ?, ?)`,
		id, d.Event.WorkspaceID, d.Event.EnvironmentID, d.Kind,
		nullable(d.SubscriptionID), eventID, d.Attempts, next, nowRFC())
	return err
}

func (t *tx) AppendAudit(ctx context.Context, a ports.AuditRecord) error {
	id := a.ID
	if id == "" {
		id = newID("aud_")
	}
	created := a.CreatedAt
	if created.IsZero() {
		created = time.Now().UTC()
	}
	_, err := t.conn.ExecContext(ctx,
		`INSERT INTO audit_log
		   (id, workspace_id, environment_id, surface, actor, action,
		    resource, result, ip, user_agent, request_id, detail, created_at)
		 VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		id, a.WorkspaceID, a.EnvironmentID, a.Surface, a.Actor, a.Action,
		nullable(a.Resource), nullable(a.Result), nullable(a.IP),
		nullable(a.UserAgent), nullable(a.RequestID), nullable(a.Detail),
		created.UTC().Format(time.RFC3339))
	return err
}

// getWithin reads one resource row via the given executor.
func getWithin(ctx context.Context, ex execer, ref ports.ResourceRef) (ports.Resource, error) {
	row := ex.QueryRowContext(ctx,
		`SELECT id, key, spec, generation, updated_at
		   FROM config_resource
		  WHERE workspace_id = ? AND environment_id = ? AND kind = ? AND key = ?`,
		ref.WorkspaceID, ref.EnvironmentID, ref.Kind, ref.Key)
	r, err := scanResourceRow(row, ref)
	if errors.Is(err, sql.ErrNoRows) {
		return ports.Resource{}, ports.ErrNotFound
	}
	if err != nil {
		return ports.Resource{}, err
	}
	return r, nil
}

// putWithin performs the CAS write described in resource-store.md §4.
func putWithin(ctx context.Context, ex execer, r ports.Resource, expectedGeneration uint64) (uint64, error) {
	if r.Ref.WorkspaceID == "" || r.Ref.EnvironmentID == "" || r.Ref.Kind == "" || r.Ref.Key == "" {
		return 0, ports.New("validation_failed", "resource ref requires workspace, environment, kind and key")
	}
	cur, err := getWithin(ctx, ex, r.Ref)
	switch {
	case errors.Is(err, ports.ErrNotFound):
		if expectedGeneration != 0 {
			return 0, ports.ErrPrecondition
		}
		raw, err := marshalSpec(r.Spec)
		if err != nil {
			return 0, err
		}
		if _, err := ex.ExecContext(ctx,
			`INSERT INTO config_resource
			   (id, workspace_id, environment_id, kind, key, spec,
			    generation, source, managed_by, updated_at)
			 VALUES (?, ?, ?, ?, ?, ?, 1, 'store', 'resource-store', ?)`,
			newID("res_"), r.Ref.WorkspaceID, r.Ref.EnvironmentID,
			r.Ref.Kind, r.Ref.Key, raw, nowRFC()); err != nil {
			return 0, err
		}
		return 1, nil
	case err != nil:
		return 0, err
	}
	if cur.Generation != expectedGeneration {
		return 0, ports.ErrPrecondition
	}
	if specEqual(cur.Spec, r.Spec) {
		return cur.Generation, nil // idempotent no-op: no generation bump, no event
	}
	raw, err := marshalSpec(r.Spec)
	if err != nil {
		return 0, err
	}
	next := cur.Generation + 1
	if _, err := ex.ExecContext(ctx,
		`UPDATE config_resource
		    SET spec = ?, generation = ?, updated_at = ?
		  WHERE workspace_id = ? AND environment_id = ? AND kind = ? AND key = ?`,
		raw, int64(next), nowRFC(),
		r.Ref.WorkspaceID, r.Ref.EnvironmentID, r.Ref.Kind, r.Ref.Key); err != nil {
		return 0, err
	}
	return next, nil
}

// scanner is satisfied by *sql.Row and *sql.Rows.
type scanner interface {
	Scan(dest ...any) error
}

func scanResource(rows *sql.Rows, ref ports.ResourceRef) (ports.Resource, error) {
	return scanResourceRow(rows, ref)
}

func scanResourceRow(sc scanner, ref ports.ResourceRef) (ports.Resource, error) {
	var (
		id         string
		key        string
		specRaw    string
		generation int64
		updatedRaw string
	)
	if err := sc.Scan(&id, &key, &specRaw, &generation, &updatedRaw); err != nil {
		return ports.Resource{}, err
	}
	spec := map[string]any{}
	if specRaw != "" {
		if err := json.Unmarshal([]byte(specRaw), &spec); err != nil {
			return ports.Resource{}, err
		}
	}
	r := ports.Resource{
		Ref:        ref,
		Generation: uint64(generation),
		Spec:       spec,
	}
	r.Ref.Key = key
	// config_resource has no created_at column; expose updated_at as the
	// authoritative timestamp so callers get a consistent, non-zero value.
	if t, err := time.Parse(time.RFC3339, updatedRaw); err == nil {
		r.UpdatedAt = t
		r.CreatedAt = t
	}
	return r, nil
}

func marshalSpec(spec map[string]any) (string, error) {
	if spec == nil {
		return "{}", nil
	}
	raw, err := json.Marshal(spec)
	if err != nil {
		return "", err
	}
	return string(raw), nil
}

func specEqual(a, b map[string]any) bool {
	ra, err1 := marshalSpec(a)
	rb, err2 := marshalSpec(b)
	return err1 == nil && err2 == nil && ra == rb
}

func nullable(s string) any {
	if s == "" {
		return nil
	}
	return s
}

func nowRFC() string { return time.Now().UTC().Format(time.RFC3339) }

// newID returns prefix + 12 random bytes hex (crypto/rand), collision-safe
// enough for a single-writer SQLite instance without an external dep.
func newID(prefix string) string {
	var b [12]byte
	if _, err := rand.Read(b[:]); err != nil {
		// crypto/rand should never fail; if it does, fail loudly rather than
		// silently reusing ids.
		panic("resource: entropy source failed: " + err.Error())
	}
	return prefix + hex.EncodeToString(b[:])
}
