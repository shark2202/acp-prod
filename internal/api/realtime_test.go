package api

import (
	"bufio"
	"context"
	"encoding/json"
	"net"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"acpprod/internal/ports"
)

// memLog is a minimal in-memory EventLog: Append assigns workspace seq, Read
// selects seq >= fromSeq (inclusive), and Subscribe replays [fromSeq, Head] then
// delivers live events (detailed-design/event-bus-outbox.md §4).
type memLog struct {
	mu      sync.Mutex
	events  []ports.Event
	nextSeq uint64
	subs    map[*memSub]struct{}
}

type memSub struct {
	ch     chan ports.Event
	filter ports.Filter
	from   uint64 // inclusive
	closed bool
}

func newMemLog() *memLog {
	return &memLog{subs: make(map[*memSub]struct{})}
}

func (m *memLog) Append(_ context.Context, events []ports.Event) ([]uint64, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	seqs := make([]uint64, 0, len(events))
	for _, e := range events {
		m.nextSeq++
		e.Seq = m.nextSeq
		m.events = append(m.events, e)
		seqs = append(seqs, e.Seq)
		for s := range m.subs {
			if s.closed || e.Seq < s.from || !matchFilter(s.filter, e) {
				continue
			}
			s.ch <- e
		}
	}
	return seqs, nil
}

func (m *memLog) Read(_ context.Context, fromSeq uint64, limit int, f ports.Filter) ([]ports.Event, uint64, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	var out []ports.Event
	for _, e := range m.events {
		if e.Seq < fromSeq || !matchFilter(f, e) {
			continue
		}
		out = append(out, e)
		if limit > 0 && len(out) >= limit {
			break
		}
	}
	next := fromSeq
	if len(out) > 0 {
		next = out[len(out)-1].Seq + 1
	}
	return out, next, nil
}

func (m *memLog) Subscribe(ctx context.Context, f ports.Filter, fromSeq uint64) (<-chan ports.Event, error) {
	m.mu.Lock()
	s := &memSub{ch: make(chan ports.Event, 1024), filter: f, from: fromSeq}
	for _, e := range m.events {
		if e.Seq >= fromSeq && matchFilter(f, e) {
			s.ch <- e
		}
	}
	m.subs[s] = struct{}{}
	m.mu.Unlock()

	go func() {
		<-ctx.Done()
		m.mu.Lock()
		if !s.closed {
			s.closed = true
			delete(m.subs, s)
			close(s.ch)
		}
		m.mu.Unlock()
	}()
	return s.ch, nil
}

func (m *memLog) Head(_ context.Context) (uint64, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.nextSeq, nil
}

func matchFilter(f ports.Filter, e ports.Event) bool {
	if f.SessionID != "" && e.SessionID != f.SessionID {
		return false
	}
	if f.TypePrefix != "" && !strings.HasPrefix(e.Type, f.TypePrefix) {
		return false
	}
	return true
}

func seed(t *testing.T, log *memLog, n int) {
	t.Helper()
	events := make([]ports.Event, 0, n)
	for i := 0; i < n; i++ {
		events = append(events, ports.Event{
			WorkspaceID:   "ws_1",
			EnvironmentID: "env_1",
			SessionID:     "sess_1",
			Type:          "turn.output",
			Data:          map[string]any{"index": i},
		})
	}
	if _, err := log.Append(context.Background(), events); err != nil {
		t.Fatalf("append: %v", err)
	}
}

// observed is the transport-neutral view used to compare SSE and WS.
type observed struct {
	kind   string // "event" or "resync"
	seq    uint64
	resync *Resync
}

func startSSE(t *testing.T, rt *Realtime, from uint64) <-chan observed {
	t.Helper()
	mux := http.NewServeMux()
	mux.HandleFunc("/events", func(w http.ResponseWriter, r *http.Request) {
		_ = rt.ServeSSE(w, r, ports.Filter{SessionID: "sess_1"})
	})
	srv := httptest.NewServer(mux)

	req, err := http.NewRequest(http.MethodGet, srv.URL+"/events", nil)
	if err != nil {
		srv.Close()
		t.Fatalf("request: %v", err)
	}
	if from > 0 {
		req.Header.Set("Last-Event-ID", strconv.FormatUint(from, 10))
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		srv.Close()
		t.Fatalf("GET events: %v", err)
	}

	out := make(chan observed, 64)
	go func() {
		defer close(out)
		sc := bufio.NewScanner(resp.Body)
		var cur observed
		has := false
		for sc.Scan() {
			line := sc.Text()
			if line == "" {
				if has {
					out <- cur
					cur, has = observed{}, false
				}
				continue
			}
			if strings.HasPrefix(line, ":") {
				continue
			}
			field, val, _ := strings.Cut(line, ":")
			val = strings.TrimPrefix(val, " ")
			switch field {
			case "id":
				n, _ := strconv.ParseUint(val, 10, 64)
				cur.kind, cur.seq, has = "event", n, true
			case "event":
				if val == "resync" {
					cur.kind, has = "resync", true
				} else {
					cur.kind, has = "event", true
				}
			case "data":
				if cur.kind == "resync" {
					var rs Resync
					if err := json.Unmarshal([]byte(val), &rs); err == nil {
						cur.resync = &rs
					}
				}
			}
		}
	}()

	t.Cleanup(func() {
		resp.Body.Close()
		srv.Close()
	})
	return out
}

func startWS(t *testing.T, rt *Realtime, from uint64) <-chan observed {
	t.Helper()
	client, server := net.Pipe()
	ctx, cancel := context.WithCancel(context.Background())
	go func() {
		_ = rt.ServeWS(ctx, server, WSRequest{
			Filter:     ports.Filter{SessionID: "sess_1"},
			ResumeFrom: from,
		})
		server.Close()
	}()

	out := make(chan observed, 64)
	go func() {
		defer close(out)
		dec := json.NewDecoder(client)
		for {
			var f frame
			if err := dec.Decode(&f); err != nil {
				return
			}
			switch f.Type {
			case "event":
				var p struct {
					Event ports.Event `json:"event"`
				}
				if err := json.Unmarshal(f.Payload, &p); err == nil {
					out <- observed{kind: "event", seq: p.Event.Seq}
				}
			case "resync":
				var rs Resync
				if err := json.Unmarshal(f.Payload, &rs); err == nil {
					out <- observed{kind: "resync", resync: &rs}
				}
			}
		}
	}()

	t.Cleanup(func() {
		cancel()
		client.Close()
	})
	return out
}

func takeN(t *testing.T, ch <-chan observed, n int) []observed {
	t.Helper()
	out := make([]observed, 0, n)
	timer := time.NewTimer(3 * time.Second)
	defer timer.Stop()
	for len(out) < n {
		select {
		case o, ok := <-ch:
			if !ok {
				t.Fatalf("stream closed after %d/%d items", len(out), n)
			}
			out = append(out, o)
		case <-timer.C:
			t.Fatalf("timeout after %d/%d items", len(out), n)
		}
	}
	return out
}

func eventSeqs(t *testing.T, items []observed) []uint64 {
	t.Helper()
	seqs := make([]uint64, 0, len(items))
	for _, o := range items {
		if o.kind != "event" {
			t.Fatalf("unexpected %q item in event stream", o.kind)
		}
		seqs = append(seqs, o.seq)
	}
	return seqs
}

func assertSeqs(t *testing.T, label string, got, want []uint64) {
	t.Helper()
	if len(got) != len(want) {
		t.Fatalf("%s: got seqs %v, want %v", label, got, want)
	}
	seen := make(map[uint64]bool, len(got))
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("%s: seq[%d]=%d want %d (duplicate/missing/reordered)", label, i, got[i], want[i])
		}
		if seen[got[i]] {
			t.Fatalf("%s: duplicate seq %d", label, got[i])
		}
		seen[got[i]] = true
	}
}

// TestA1_2_SharedSeq proves SSE and WS project the same seq set from one
// EventLog, across both replay and live delivery, with no duplicates.
func TestA1_2_SharedSeq(t *testing.T) {
	log := newMemLog()
	seed(t, log, 3)
	rt := NewRealtime(log)

	sse := startSSE(t, rt, 1)
	ws := startWS(t, rt, 1)

	// Both replay seq 2..3 from the same log before any live append.
	replaySSE := eventSeqs(t, takeN(t, sse, 2))
	replayWS := eventSeqs(t, takeN(t, ws, 2))
	assertSeqs(t, "sse replay", replaySSE, []uint64{2, 3})
	assertSeqs(t, "ws replay", replayWS, []uint64{2, 3})

	// Live events appended once after both subscriptions exist.
	seed(t, log, 2)
	liveSSE := eventSeqs(t, takeN(t, sse, 2))
	liveWS := eventSeqs(t, takeN(t, ws, 2))

	want := []uint64{2, 3, 4, 5}
	assertSeqs(t, "sse all", append(replaySSE, liveSSE...), want)
	assertSeqs(t, "ws all", append(replayWS, liveWS...), want)
}

// TestA1_2_ResumeCursor proves Last-Event-ID and hello.resume_from are the same
// exclusive cursor: only newer events are delivered, with no replay or loss.
func TestA1_2_ResumeCursor(t *testing.T) {
	log := newMemLog()
	seed(t, log, 10)
	rt := NewRealtime(log)

	sse := startSSE(t, rt, 4)
	ws := startWS(t, rt, 4)

	gotSSE := eventSeqs(t, takeN(t, sse, 6))
	gotWS := eventSeqs(t, takeN(t, ws, 6))

	want := []uint64{5, 6, 7, 8, 9, 10}
	assertSeqs(t, "sse resume", gotSSE, want)
	assertSeqs(t, "ws resume", gotWS, want)

	for _, o := range append(append([]observed{}, toObserved(gotSSE)...), toObserved(gotWS)...) {
		if o.seq <= 4 {
			t.Fatalf("resume replayed old seq %d", o.seq)
		}
	}
}

func toObserved(seqs []uint64) []observed {
	out := make([]observed, len(seqs))
	for i, s := range seqs {
		out[i] = observed{kind: "event", seq: s}
	}
	return out
}

// TestFR_E4_LagMarkerProjectsToResync proves the synthetic stream.lag marker is
// never exposed as a normal event: Next returns reason=lag and the last seq the
// client actually received, and a following real event is delivered normally.
func TestFR_E4_LagMarkerProjectsToResync(t *testing.T) {
	ch := make(chan ports.Event, 2)
	ch <- ports.Event{
		Seq:  9,
		Type: ports.EventTypeStreamLag,
		Data: map[string]any{
			"dropped":  uint64(5),
			"from_seq": uint64(5),
			"to_seq":   uint64(9),
		},
	}
	ch <- ports.Event{Seq: 10, Type: "turn.started"}

	s := &Session{ch: ch, match: func(typ string) bool { return typ != ports.EventTypeStreamLag }}
	it, err := s.Next(context.Background())
	if err != nil {
		t.Fatalf("Next(lag): %v", err)
	}
	if it.Event != nil {
		t.Fatalf("lag marker leaked as event: %+v", it.Event)
	}
	if it.Resync == nil || it.Resync.Reason != ResyncLag {
		t.Fatalf("resync=%+v, want reason %q", it.Resync, ResyncLag)
	}
	if it.Resync.LastSeq != 4 {
		t.Fatalf("resync last_seq=%d, want the last delivered seq 4", it.Resync.LastSeq)
	}

	next, err := s.Next(context.Background())
	if err != nil {
		t.Fatalf("Next(event): %v", err)
	}
	if next.Resync != nil || next.Event == nil || next.Event.Seq != 10 {
		t.Fatalf("post-lag item=%+v, want event seq 10", next)
	}
}

// TestA1_2_GapResync proves a cursor older than MaxBacklog (and a future cursor)
// emits resync instead of replaying.
func TestA1_2_GapResync(t *testing.T) {
	log := newMemLog()
	seed(t, log, 10)
	rt := NewRealtime(log, WithMaxBacklog(3))

	sse := startSSE(t, rt, 2)
	first := takeN(t, sse, 1)[0]
	if first.kind != "resync" || first.resync == nil {
		t.Fatalf("sse: want resync, got %+v", first)
	}
	if first.resync.Reason != ResyncGapTooOld || first.resync.LastSeq != 2 {
		t.Fatalf("sse: resync=%+v want reason=%s last_seq=2", first.resync, ResyncGapTooOld)
	}

	ws := startWS(t, rt, 2)
	firstWS := takeN(t, ws, 1)[0]
	if firstWS.kind != "resync" || firstWS.resync == nil {
		t.Fatalf("ws: want resync, got %+v", firstWS)
	}
	if firstWS.resync.Reason != ResyncGapTooOld || firstWS.resync.LastSeq != 2 {
		t.Fatalf("ws: resync=%+v want reason=%s last_seq=2", firstWS.resync, ResyncGapTooOld)
	}

	future := takeN(t, startSSE(t, rt, 999), 1)[0]
	if future.kind != "resync" || future.resync == nil || future.resync.Reason != ResyncFutureCursor {
		t.Fatalf("future cursor: want future_cursor resync, got %+v", future)
	}
}
