// Package api implements the access-plane realtime projection shared by the
// SSE and WebSocket bindings (A1-2).
//
// Both bindings are thin formatters over one Realtime/Open session: they consume
// the same EventLog subscription and therefore deliver an identical seq set.
// The resume cursor is the workspace seq: SSE's Last-Event-ID and WS's
// hello.resume_from are the same exclusive cursor (docs/03 §8, docs/04 §4.1,
// docs/12 §3.5).
package api

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"strings"
	"sync"

	"acpprod/internal/ports"
)

// DefaultMaxBacklog bounds how far behind Head a resume cursor may be before
// the stream emits resync instead of replaying (ws.replay_max_events, default
// 10000).
const DefaultMaxBacklog uint64 = 10000

// DefaultBuffer is the advertised per-client buffer size (max_buffer).
const DefaultBuffer = 2000

// ResyncReason explains why a cursor could not be replayed.
type ResyncReason string

const (
	// ResyncGapTooOld means the cursor predates the replay window.
	ResyncGapTooOld ResyncReason = "gap_too_old"
	// ResyncFutureCursor means the cursor is ahead of Head.
	ResyncFutureCursor ResyncReason = "future_cursor"
	// ResyncLag means the subscription buffer overflowed and the server skipped
	// ahead; the client must pull a snapshot before continuing (FR-E4).
	ResyncLag ResyncReason = "lag"
)

// Resync asks the client to pull a snapshot and resubscribe. LastSeq echoes the
// rejected cursor.
type Resync struct {
	Reason  ResyncReason `json:"reason"`
	LastSeq uint64       `json:"last_seq"`
}

// Item is one unit of a stream: either an event or a resync directive.
type Item struct {
	Event  *ports.Event
	Resync *Resync
}

// Request opens a stream. From is the exclusive resume cursor (0 = live only).
// Types, when non-empty, is a list of prefix patterns (e.g. "turn.*") filtered
// locally because ports.Filter carries a single prefix.
type Request struct {
	Filter ports.Filter
	From   uint64
	Types  []string
}

// Realtime is the shared projection over a single EventLog.
type Realtime struct {
	log        ports.EventLog
	maxBacklog uint64
	buffer     int
}

// Option configures a Realtime.
type Option func(*Realtime)

// WithMaxBacklog overrides the resume replay window.
func WithMaxBacklog(n uint64) Option {
	return func(r *Realtime) {
		if n > 0 {
			r.maxBacklog = n
		}
	}
}

// WithBuffer overrides the advertised per-client buffer size.
func WithBuffer(n int) Option {
	return func(r *Realtime) {
		if n > 0 {
			r.buffer = n
		}
	}
}

// NewRealtime builds a projection over log. The server constructor New belongs
// to the HTTP access plane, so the realtime core is named distinctly.
func NewRealtime(log ports.EventLog, opts ...Option) *Realtime {
	r := &Realtime{log: log, maxBacklog: DefaultMaxBacklog, buffer: DefaultBuffer}
	for _, opt := range opts {
		opt(r)
	}
	return r
}

// Session is a resolved stream. Both SSE and WS adapters iterate it via Next.
type Session struct {
	ch     <-chan ports.Event
	cancel context.CancelFunc
	cursor uint64
	match  func(string) bool

	mu      sync.Mutex
	pending []Item
}

// Cursor is the first seq the stream will deliver (subscribed.cursor).
func (s *Session) Cursor() uint64 { return s.cursor }

// Next returns the next item, io.EOF when the log closes, or ctx's error.
func (s *Session) Next(ctx context.Context) (Item, error) {
	s.mu.Lock()
	if len(s.pending) > 0 {
		it := s.pending[0]
		s.pending = s.pending[1:]
		s.mu.Unlock()
		return it, nil
	}
	s.mu.Unlock()

	for {
		select {
		case <-ctx.Done():
			return Item{}, ctx.Err()
		case ev, ok := <-s.ch:
			if !ok {
				return Item{}, io.EOF
			}
			if ev.Type == ports.EventTypeStreamLag {
				// Synthetic gap marker: expose the explicit resync, never the
				// marker itself, and report the client's last delivered seq.
				from := lagUint64(ev.Data, "from_seq")
				var last uint64
				if from > 0 {
					last = from - 1
				}
				return Item{Resync: &Resync{Reason: ResyncLag, LastSeq: last}}, nil
			}
			if s.match != nil && !s.match(ev.Type) {
				continue
			}
			e := ev
			return Item{Event: &e}, nil
		}
	}
}

// lagUint64 reads one numeric lag field. Synthetic markers are in-process
// uint64, but tests and future transports may hand back JSON numbers.
func lagUint64(data map[string]any, key string) uint64 {
	switch v := data[key].(type) {
	case uint64:
		return v
	case int64:
		if v > 0 {
			return uint64(v)
		}
	case int:
		if v > 0 {
			return uint64(v)
		}
	case float64:
		if v > 0 {
			return uint64(v)
		}
	case json.Number:
		if n, err := v.Int64(); err == nil && n > 0 {
			return uint64(n)
		}
	}
	return 0
}

// Close releases the underlying subscription.
func (s *Session) Close() error {
	s.cancel()
	return nil
}

// typeMatcher compiles prefix patterns ("turn.*" or "turn.started") into a
// predicate over event type.
func typeMatcher(types []string) func(string) bool {
	var prefixes []string
	for _, t := range types {
		t = strings.TrimSpace(t)
		if t == "" {
			continue
		}
		prefixes = append(prefixes, strings.TrimSuffix(t, "*"))
	}
	if len(prefixes) == 0 {
		return nil
	}
	return func(eventType string) bool {
		for _, p := range prefixes {
			if strings.HasPrefix(eventType, p) {
				return true
			}
		}
		return false
	}
}

// Open resolves the cursor against Head and subscribes. The returned cursor is
// the first seq to be delivered. A rejected cursor yields a leading Resync item
// and then continues live from Head+1.
func (r *Realtime) Open(ctx context.Context, req Request) (*Session, error) {
	head, err := r.log.Head(ctx)
	if err != nil {
		return nil, err
	}

	fromSeq := head + 1 // inclusive first seq
	var resync *Resync
	switch {
	case req.From == 0:
		// Live only: newer events, no replay.
	case req.From > head:
		resync = &Resync{Reason: ResyncFutureCursor, LastSeq: req.From}
	case head-req.From > r.maxBacklog:
		resync = &Resync{Reason: ResyncGapTooOld, LastSeq: req.From}
	default:
		// EventLog.Subscribe takes an inclusive from_seq, so the exclusive
		// resume cursor advances by one.
		fromSeq = req.From + 1
	}

	subFilter := req.Filter
	var match func(string) bool
	if len(req.Types) > 0 {
		// Filter locally so one subscription can honor several type prefixes.
		subFilter.TypePrefix = ""
		match = typeMatcher(req.Types)
	}

	subCtx, cancel := context.WithCancel(ctx)
	ch, err := r.log.Subscribe(subCtx, subFilter, fromSeq)
	if err != nil {
		cancel()
		return nil, err
	}

	s := &Session{ch: ch, cancel: cancel, cursor: fromSeq, match: match}
	if resync != nil {
		s.pending = []Item{{Resync: resync}}
	}
	return s, nil
}

// ServeSSE streams events as text/event-stream. The resume cursor comes from
// Last-Event-ID (or the last_event_id query parameter).
func (r *Realtime) ServeSSE(w http.ResponseWriter, req *http.Request, filter ports.Filter) error {
	return r.ServeSSERequest(w, req, Request{Filter: filter})
}

// ServeSSERequest is ServeSSE with a full Request (e.g. type prefixes). The
// resume cursor always comes from the Last-Event-ID header/query.
func (r *Realtime) ServeSSERequest(w http.ResponseWriter, req *http.Request, spec Request) error {
	from, err := cursorFromSSE(req)
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return err
	}
	spec.From = from

	sess, err := r.Open(req.Context(), spec)
	if err != nil {
		http.Error(w, err.Error(), http.StatusServiceUnavailable)
		return err
	}
	defer sess.Close()

	h := w.Header()
	h.Set("Content-Type", "text/event-stream")
	h.Set("Cache-Control", "no-cache")
	h.Set("Connection", "keep-alive")
	w.WriteHeader(http.StatusOK)

	flusher, _ := w.(http.Flusher)
	io.WriteString(w, ": connected\n\n")
	if flusher != nil {
		flusher.Flush()
	}

	for {
		it, err := sess.Next(req.Context())
		if err == io.EOF {
			return nil
		}
		if err != nil {
			if req.Context().Err() != nil {
				return nil
			}
			return err
		}
		switch {
		case it.Resync != nil:
			data, _ := json.Marshal(it.Resync)
			fmt.Fprintf(w, "event: resync\ndata: %s\n\n", data)
		case it.Event != nil:
			data, _ := json.Marshal(it.Event)
			fmt.Fprintf(w, "id: %d\nevent: %s\ndata: %s\n\n", it.Event.Seq, it.Event.Type, data)
		}
		if flusher != nil {
			flusher.Flush()
		}
	}
}

func cursorFromSSE(req *http.Request) (uint64, error) {
	raw := req.Header.Get("Last-Event-ID")
	if raw == "" {
		raw = req.URL.Query().Get("last_event_id")
	}
	if raw == "" {
		return 0, nil
	}
	n, err := strconv.ParseUint(raw, 10, 64)
	if err != nil {
		return 0, fmt.Errorf("invalid Last-Event-ID %q", raw)
	}
	return n, nil
}

// WSRequest is the parsed hello+subscribe state for a WS connection.
type WSRequest struct {
	Filter     ports.Filter
	ResumeFrom uint64
	Types      []string
}

// frame is the acp.realtime.v1 JSON envelope (docs/12 §3.2).
type frame struct {
	Type    string          `json:"type"`
	ID      string          `json:"id,omitempty"`
	Payload json.RawMessage `json:"payload,omitempty"`
}

// ServeWS writes acp.realtime.v1 frames over rw as newline-delimited JSON. The
// HTTP Upgrade / RFC 6455 framing belongs to the gateway; this function owns the
// documented welcome/subscribed/event/resync semantics only.
func (r *Realtime) ServeWS(ctx context.Context, rw io.ReadWriter, req WSRequest) error {
	enc := json.NewEncoder(rw)

	sess, err := r.Open(ctx, Request{Filter: req.Filter, From: req.ResumeFrom, Types: req.Types})
	if err != nil {
		_ = writeFrame(enc, "error", "", map[string]any{
			"code": "service_unavailable", "message": err.Error(),
		})
		return err
	}
	defer sess.Close()

	if err := writeFrame(enc, "welcome", "", map[string]any{
		"protocol_version": 1,
		"resume_supported": true,
		"max_buffer":       r.buffer,
	}); err != nil {
		return err
	}
	if err := writeFrame(enc, "subscribed", "sub-main", map[string]any{
		"id":     "sub-main",
		"cursor": sess.Cursor(),
	}); err != nil {
		return err
	}

	for {
		it, err := sess.Next(ctx)
		if err == io.EOF {
			return nil
		}
		if err != nil {
			if ctx.Err() != nil {
				return nil
			}
			return err
		}
		switch {
		case it.Resync != nil:
			if err := writeFrame(enc, "resync", "", it.Resync); err != nil {
				return err
			}
		case it.Event != nil:
			if err := writeFrame(enc, "event", "", map[string]any{
				"subscription_id": "sub-main",
				"event":           it.Event,
			}); err != nil {
				return err
			}
		}
	}
}

func writeFrame(enc *json.Encoder, typ, id string, payload any) error {
	raw, err := json.Marshal(payload)
	if err != nil {
		return err
	}
	return enc.Encode(frame{Type: typ, ID: id, Payload: raw})
}
