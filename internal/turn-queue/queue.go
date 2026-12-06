// Package turn implements the ACP TurnQueue port (detailed-design/turn-queue.md).
//
// Per-session FIFO, single active turn, bounded depth (default 32), leased
// claim, and (session_id, idempotency_key) idempotency. All mutations are
// serialized by a single mutex, which is the in-process analogue of the
// single-writer BEGIN IMMEDIATE transaction the design requires.
package turn

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"sync"
	"time"

	"acpprod/internal/ports"
)

// DefaultMaxDepth is the per-session queue depth before Enqueue returns
// queue_full (Q1: depth 32; the 33rd queued turn is rejected).
const DefaultMaxDepth = 32

// Turn status values stored on a row.
const (
	StatusQueued    = "queued"
	StatusRunning   = "running"
	StatusSucceeded = "succeeded"
	StatusFailed    = "failed"
	StatusCancelled = "cancelled"
)

// Gate reports whether a session exists and whether it has been closed. The
// supervisor's session store satisfies it structurally, so the two modules
// stay decoupled (no cross-module import).
type Gate interface {
	SessionState(ctx context.Context, sessionID string) (exists, closed bool, err error)
}

// QueueFullError is returned by Enqueue when a session's queue is at capacity.
// It carries the retry hint the access surface turns into 429 + retry_after.
type QueueFullError struct {
	Port       *ports.Error
	RetryAfter time.Duration
}

func newQueueFull(d time.Duration) *QueueFullError {
	return &QueueFullError{
		Port:       &ports.Error{Code: "queue_full", Message: "session queue is full", HTTPStatus: 429},
		RetryAfter: d,
	}
}

// Error implements error.
func (e *QueueFullError) Error() string { return e.Port.Error() }

// Unwrap exposes the embedded port error so errors.As(err, *ports.Error) works.
func (e *QueueFullError) Unwrap() error { return e.Port }

// Code returns the stable error code.
func (e *QueueFullError) Code() string { return e.Port.Code }

// Now is used to stamp queue timestamps; overridable in tests.
type Options struct {
	MaxDepth   int
	Gate       Gate
	RetryAfter time.Duration
	Now        func() time.Time
	ID         func() string
}

type entry struct {
	id         string
	sessionID  string
	input      ports.TurnInput
	status     string
	position   int64
	bodyHash   string
	queuedAt   time.Time
	startedAt  time.Time
	endedAt    time.Time
	leaseUntil time.Time
	result     ports.TurnResult
}

type sessionQ struct {
	queued  []*entry // FIFO by position (oldest first)
	running *entry
	idem    map[string]*entry // idempotency key -> original entry
	nextPos int64
}

// Queue implements ports.TurnQueue.
type Queue struct {
	mu         sync.Mutex
	sessions   map[string]*sessionQ
	byID       map[string]*entry
	maxDepth   int
	gate       Gate
	retryAfter time.Duration
	now        func() time.Time
	id         func() string
}

var _ ports.TurnQueue = (*Queue)(nil)

// New builds an empty queue. Zero-value Options fall back to sane defaults.
func New(opts Options) *Queue {
	if opts.MaxDepth <= 0 {
		opts.MaxDepth = DefaultMaxDepth
	}
	if opts.RetryAfter <= 0 {
		opts.RetryAfter = 2 * time.Second
	}
	if opts.Now == nil {
		opts.Now = time.Now
	}
	if opts.ID == nil {
		opts.ID = newID
	}
	return &Queue{
		sessions:   make(map[string]*sessionQ),
		byID:       make(map[string]*entry),
		maxDepth:   opts.MaxDepth,
		gate:       opts.Gate,
		retryAfter: opts.RetryAfter,
		now:        opts.Now,
		id:         opts.ID,
	}
}

var seqMu sync.Mutex
var seqNo int64

func newID() string {
	seqMu.Lock()
	seqNo++
	n := seqNo
	seqMu.Unlock()
	// The turn table's primary key is global, while the in-process sequence
	// resets when the server restarts. Include the wall clock so a post-restart
	// turn cannot collide with an already durable turn id and overwrite its
	// output via saveTurnOutput.
	return "turn_" + itoa(time.Now().UnixNano()) + "_" + itoa(n)
}

func itoa(n int64) string {
	if n == 0 {
		return "0"
	}
	var buf [20]byte
	i := len(buf)
	for n > 0 {
		i--
		buf[i] = byte('0' + n%10)
		n /= 10
	}
	return string(buf[i:])
}

// Enqueue appends a turn to the session's FIFO unless the queue is full. A
// non-empty IdempotencyKey makes the call idempotent: the same body returns the
// original turn_id, a different body returns idempotency_conflict.
func (q *Queue) Enqueue(ctx context.Context, sessionID string, in ports.TurnInput) (ports.TurnID, error) {
	if err := ctx.Err(); err != nil {
		return "", err
	}
	if q.gate != nil {
		exists, closed, err := q.gate.SessionState(ctx, sessionID)
		if err != nil {
			return "", err
		}
		if !exists {
			return "", errCode("session_not_found", 404)
		}
		if closed {
			return "", errCode("session_closed", 409)
		}
	}

	q.mu.Lock()
	defer q.mu.Unlock()

	sq := q.sessions[sessionID]
	if sq == nil {
		sq = &sessionQ{idem: make(map[string]*entry)}
		q.sessions[sessionID] = sq
	}

	hash := hashInput(in)
	if in.IdempotencyKey != "" {
		if prev, ok := sq.idem[in.IdempotencyKey]; ok {
			if prev.bodyHash != hash {
				return "", errCode("idempotency_conflict", 409)
			}
			return ports.TurnID(prev.id), nil
		}
	}

	if len(sq.queued) >= q.maxDepth {
		return "", newQueueFull(q.retryAfter)
	}

	e := &entry{
		id:        q.id(),
		sessionID: sessionID,
		input:     in,
		status:    StatusQueued,
		position:  sq.nextPos,
		bodyHash:  hash,
		queuedAt:  q.now(),
	}
	sq.nextPos++
	sq.queued = append(sq.queued, e)
	q.byID[e.id] = e
	if in.IdempotencyKey != "" {
		sq.idem[in.IdempotencyKey] = e
	}
	return ports.TurnID(e.id), nil
}

// Claim moves the oldest queued turn to running when the session has no active
// turn. It returns ErrNoTurn (code "no_turn") when nothing is claimable.
func (q *Queue) Claim(ctx context.Context, sessionID string, lease time.Duration) (ports.Turn, error) {
	if err := ctx.Err(); err != nil {
		return ports.Turn{}, err
	}
	q.mu.Lock()
	defer q.mu.Unlock()

	sq := q.sessions[sessionID]
	if sq == nil || sq.running != nil || len(sq.queued) == 0 {
		return ports.Turn{}, errCode("no_turn", 0)
	}
	e := sq.queued[0]
	sq.queued = sq.queued[1:]
	e.status = StatusRunning
	e.startedAt = q.now()
	if lease > 0 {
		e.leaseUntil = e.startedAt.Add(lease)
	}
	sq.running = e
	return ports.Turn{
		ID:        e.id,
		SessionID: e.sessionID,
		Status:    StatusRunning,
		Input:     e.input,
		QueuedAt:  e.queuedAt,
	}, nil
}

// Ack terminates a running turn with the given result.
func (q *Queue) Ack(ctx context.Context, turnID string, res ports.TurnResult) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	q.mu.Lock()
	defer q.mu.Unlock()

	e := q.byID[turnID]
	if e == nil {
		return errCode("turn_not_found", 404)
	}
	if e.status != StatusRunning {
		return nil // already terminal; idempotent no-op
	}
	switch {
	case res.Err != nil:
		e.status = StatusFailed
	case res.StopReason == StatusCancelled:
		e.status = StatusCancelled
	default:
		e.status = StatusSucceeded
	}
	e.result = res
	e.endedAt = q.now()
	if sq := q.sessions[e.sessionID]; sq != nil && sq.running == e {
		sq.running = nil
	}
	return nil
}

// Nack releases a running turn. retry=true returns it to the head of the queue
// (preserving FIFO position); retry=false marks it failed.
func (q *Queue) Nack(ctx context.Context, turnID string, retry bool) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	q.mu.Lock()
	defer q.mu.Unlock()

	e := q.byID[turnID]
	if e == nil {
		return errCode("turn_not_found", 404)
	}
	if e.status != StatusRunning {
		return nil
	}
	sq := q.sessions[e.sessionID]
	if sq == nil {
		return errCode("turn_not_found", 404)
	}
	if sq.running == e {
		sq.running = nil
	}
	if retry {
		e.status = StatusQueued
		e.startedAt = time.Time{}
		e.leaseUntil = time.Time{}
		sq.queued = append([]*entry{e}, sq.queued...)
		return nil
	}
	e.status = StatusFailed
	e.endedAt = q.now()
	return nil
}

// Depth reports the number of queued (not yet running) turns.
func (q *Queue) Depth(ctx context.Context, sessionID string) (int, error) {
	if err := ctx.Err(); err != nil {
		return 0, err
	}
	q.mu.Lock()
	defer q.mu.Unlock()
	sq := q.sessions[sessionID]
	if sq == nil {
		return 0, nil
	}
	return len(sq.queued), nil
}

// ReapExpired recovers running turns whose lease has expired and requeues them.
func (q *Queue) ReapExpired(ctx context.Context, now time.Time) ([]ports.TurnID, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	q.mu.Lock()
	defer q.mu.Unlock()

	var reaped []ports.TurnID
	for _, sq := range q.sessions {
		e := sq.running
		if e == nil {
			continue
		}
		if e.leaseUntil.IsZero() || e.leaseUntil.After(now) {
			continue
		}
		sq.running = nil
		e.status = StatusQueued
		e.startedAt = time.Time{}
		e.leaseUntil = time.Time{}
		sq.queued = append([]*entry{e}, sq.queued...)
		reaped = append(reaped, ports.TurnID(e.id))
	}
	return reaped, nil
}

// Status returns a turn's current status (test/diagnostic helper, not a port).
func (q *Queue) Status(turnID string) (string, bool) {
	q.mu.Lock()
	defer q.mu.Unlock()
	e := q.byID[turnID]
	if e == nil {
		return "", false
	}
	return e.status, true
}

// Result returns a turn's terminal result (test/diagnostic helper).
func (q *Queue) Result(turnID string) (ports.TurnResult, bool) {
	q.mu.Lock()
	defer q.mu.Unlock()
	e := q.byID[turnID]
	if e == nil {
		return ports.TurnResult{}, false
	}
	return e.result, true
}

// RunningCount reports how many turns are running for a session
// (test helper used to assert the single-active invariant).
func (q *Queue) RunningCount(sessionID string) int {
	q.mu.Lock()
	defer q.mu.Unlock()
	sq := q.sessions[sessionID]
	if sq == nil || sq.running == nil {
		return 0
	}
	return 1
}

func errCode(code string, status int) error {
	return &ports.Error{Code: code, HTTPStatus: status}
}

// hashInput canonicalizes the parts of a TurnInput that define "the same
// request" for idempotency purposes.
func hashInput(in ports.TurnInput) string {
	h := sha256.New()
	enc := json.NewEncoder(h)
	// TraceID is deliberately excluded: replaying the same logical request
	// under a new trace must still dedup on the business body.
	_ = enc.Encode(struct {
		Text      string
		Resources []ports.ResourceRef
		Source    string
	}{in.Text, in.Resources, in.Source})
	return hex.EncodeToString(h.Sum(nil))
}
