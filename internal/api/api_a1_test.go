package api

import (
	"bufio"
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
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

// --- fakes ------------------------------------------------------------------

type a1Sub struct {
	ch     chan ports.Event
	filter ports.Filter
	from   uint64
	closed bool
}

type a1Log struct {
	mu     sync.Mutex
	events []ports.Event
	seq    uint64
	subs   []*a1Sub
}

func newA1Log() *a1Log { return &a1Log{} }

func (l *a1Log) Append(_ context.Context, evs []ports.Event) ([]uint64, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	out := make([]uint64, 0, len(evs))
	for _, e := range evs {
		l.seq++
		e.Seq = l.seq
		if e.ID == "" {
			e.ID = fmt.Sprintf("evt_%d", e.Seq)
		}
		l.events = append(l.events, e)
		out = append(out, e.Seq)
		for _, s := range l.subs {
			if s.closed || e.Seq < s.from || !a1Match(s.filter, e) {
				continue
			}
			select {
			case s.ch <- e:
			default: // never block the writer on a slow consumer
			}
		}
	}
	return out, nil
}

func (l *a1Log) Subscribe(ctx context.Context, f ports.Filter, from uint64) (<-chan ports.Event, error) {
	l.mu.Lock()
	s := &a1Sub{ch: make(chan ports.Event, 1024), filter: f, from: from}
	for _, e := range l.events {
		if e.Seq >= from && a1Match(f, e) {
			s.ch <- e
		}
	}
	l.subs = append(l.subs, s)
	l.mu.Unlock()
	go func() {
		<-ctx.Done()
		l.mu.Lock()
		if !s.closed {
			s.closed = true
			close(s.ch)
		}
		l.mu.Unlock()
	}()
	return s.ch, nil
}

func (l *a1Log) Read(_ context.Context, from uint64, limit int, f ports.Filter) ([]ports.Event, uint64, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	var out []ports.Event
	for _, e := range l.events {
		if e.Seq < from || !a1Match(f, e) {
			continue
		}
		out = append(out, e)
		if limit > 0 && len(out) >= limit {
			break
		}
	}
	next := from
	if len(out) > 0 {
		next = out[len(out)-1].Seq + 1
	}
	return out, next, nil
}

func (l *a1Log) Head(_ context.Context) (uint64, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.seq, nil
}

func a1Match(f ports.Filter, e ports.Event) bool {
	if f.SessionID != "" && e.SessionID != f.SessionID {
		return false
	}
	if f.TypePrefix != "" && !strings.HasPrefix(e.Type, f.TypePrefix) {
		return false
	}
	return true
}

type staticAuth struct{ tokens map[string]ports.Principal }

func (a staticAuth) Authenticate(_ context.Context, cred ports.Credential) (ports.Principal, error) {
	tok := strings.TrimSpace(cred.Token)
	tok = strings.TrimSpace(strings.TrimPrefix(tok, "Bearer "))
	if p, ok := a.tokens[tok]; ok {
		return p, nil
	}
	return ports.Principal{}, ports.ErrUnauthorized
}

type denyLimiter struct{ retry time.Duration }

func (d denyLimiter) Allow(context.Context, ports.RateKey) (ports.Decision, error) {
	return ports.Decision{Allowed: false, RetryAfter: d.retry, Remaining: 0}, nil
}

func testPrincipal() ports.Principal {
	return ports.Principal{Kind: "api_key", WorkspaceID: "ws_1", EnvironmentID: "env_1", Scopes: []string{"*"}}
}

func newTestServer(log *a1Log, maxBacklog int) *httptest.Server {
	srv := NewServer(Deps{
		EventLog:      log,
		Authenticator: staticAuth{tokens: map[string]ports.Principal{"tok": testPrincipal()}},
		MaxBacklog:    maxBacklog,
	})
	return httptest.NewServer(srv.Handler())
}

func a1Seed(t *testing.T, log *a1Log, n int) {
	t.Helper()
	evs := make([]ports.Event, n)
	for i := 0; i < n; i++ {
		evs[i] = ports.Event{WorkspaceID: "ws_1", EnvironmentID: "env_1", SessionID: "sess_1", Type: "turn.output"}
	}
	if _, err := log.Append(context.Background(), evs); err != nil {
		t.Fatalf("append: %v", err)
	}
}

// --- SSE client -------------------------------------------------------------

func openSSE(t *testing.T, baseURL, lastEventID string) (*bufio.Scanner, func()) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, baseURL+"/v1/sessions/sess_1/events", nil)
	if err != nil {
		cancel()
		t.Fatalf("request: %v", err)
	}
	req.Header.Set("Authorization", "Bearer tok")
	if lastEventID != "" {
		req.Header.Set("Last-Event-ID", lastEventID)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		cancel()
		t.Fatalf("GET events: %v", err)
	}
	if resp.StatusCode != http.StatusOK {
		cancel()
		t.Fatalf("SSE status=%d", resp.StatusCode)
	}
	return bufio.NewScanner(resp.Body), func() {
		resp.Body.Close()
		cancel()
	}
}

func readSSEBlock(t *testing.T, sc *bufio.Scanner) (id uint64, event, data string, ok bool) {
	t.Helper()
	for sc.Scan() {
		line := sc.Text()
		if line == "" {
			if event != "" || data != "" {
				return id, event, data, true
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
			id, _ = strconv.ParseUint(val, 10, 64)
		case "event":
			event = val
		case "data":
			data = val
		}
	}
	return 0, "", "", false
}

// --- WS client --------------------------------------------------------------

func wsDial(t *testing.T, srvURL, token string) (*wsConn, func()) {
	t.Helper()
	host := strings.TrimPrefix(srvURL, "http://")
	conn, err := net.Dial("tcp", host)
	if err != nil {
		t.Fatalf("dial ws: %v", err)
	}
	var raw [16]byte
	key := base64.StdEncoding.EncodeToString(raw[:])
	req := "GET /v1/ws HTTP/1.1\r\n" +
		"Host: " + host + "\r\n" +
		"Upgrade: websocket\r\n" +
		"Connection: Upgrade\r\n" +
		"Sec-WebSocket-Key: " + key + "\r\n" +
		"Sec-WebSocket-Version: 13\r\n" +
		"Sec-WebSocket-Protocol: acp.realtime.v1\r\n" +
		"Authorization: Bearer " + token + "\r\n\r\n"
	if _, err := conn.Write([]byte(req)); err != nil {
		conn.Close()
		t.Fatalf("handshake write: %v", err)
	}
	br := bufio.NewReader(conn)
	status, err := br.ReadString('\n')
	if err != nil {
		conn.Close()
		t.Fatalf("handshake read: %v", err)
	}
	if !strings.Contains(status, "101") {
		conn.Close()
		t.Fatalf("handshake status: %q", status)
	}
	for {
		line, err := br.ReadString('\n')
		if err != nil {
			conn.Close()
			t.Fatalf("handshake headers: %v", err)
		}
		if line == "\r\n" || line == "\n" {
			break
		}
	}
	return &wsConn{conn: conn, br: br, mask: true}, func() { conn.Close() }
}

func wsRead(t *testing.T, c *wsConn) (string, json.RawMessage) {
	t.Helper()
	_ = c.conn.SetReadDeadline(time.Now().Add(5 * time.Second))
	op, payload, err := c.readMessage()
	if err != nil {
		t.Fatalf("ws read: %v", err)
	}
	if op != 0x1 {
		t.Fatalf("ws opcode=%d want text", op)
	}
	var fr struct {
		Type    string          `json:"type"`
		Payload json.RawMessage `json:"payload"`
	}
	if err := json.Unmarshal(payload, &fr); err != nil {
		t.Fatalf("ws unmarshal: %v", err)
	}
	return fr.Type, fr.Payload
}

func wsSendJSON(t *testing.T, c *wsConn, v any) {
	t.Helper()
	if err := c.writeJSON(v); err != nil {
		t.Fatalf("ws write: %v", err)
	}
}

// --- A1-2 tests -------------------------------------------------------------

// Same EventLog -> SSE and WS deliver the identical seq set (shared cursor).
func TestAccessPlane_SharedSeq(t *testing.T) {
	log := newA1Log()
	srv := newTestServer(log, 0)
	defer srv.Close()

	sc, closeSSE := openSSE(t, srv.URL, "")
	defer closeSSE()

	wsc, closeWS := wsDial(t, srv.URL, "tok")
	defer closeWS()
	wsSendJSON(t, wsc, map[string]any{"type": "hello", "payload": map[string]any{}})
	if typ, _ := wsRead(t, wsc); typ != "welcome" {
		t.Fatalf("expected welcome, got %q", typ)
	}
	wsSendJSON(t, wsc, map[string]any{
		"type": "subscribe",
		"payload": map[string]any{
			"subscriptions": []map[string]any{{
				"id":      "sub-A",
				"filters": map[string]any{"session_id": "sess_1"},
			}},
		},
	})
	if typ, _ := wsRead(t, wsc); typ != "subscribed" {
		t.Fatalf("expected subscribed, got %q", typ)
	}

	a1Seed(t, log, 3) // append AFTER both subscriptions are live

	var sseSeqs []uint64
	for len(sseSeqs) < 3 {
		id, ev, _, ok := readSSEBlock(t, sc)
		if !ok {
			t.Fatalf("SSE stream ended early: %v", sseSeqs)
		}
		if strings.HasPrefix(ev, "turn.") {
			sseSeqs = append(sseSeqs, id)
		}
	}

	var wsSeqs []uint64
	for len(wsSeqs) < 3 {
		typ, payload := wsRead(t, wsc)
		if typ != "event" {
			continue
		}
		var p struct {
			Event struct {
				Seq uint64 `json:"seq"`
			} `json:"event"`
		}
		_ = json.Unmarshal(payload, &p)
		wsSeqs = append(wsSeqs, p.Event.Seq)
	}

	if fmt.Sprint(sseSeqs) != fmt.Sprint([]uint64{1, 2, 3}) {
		t.Fatalf("SSE seqs=%v want [1 2 3]", sseSeqs)
	}
	if fmt.Sprint(wsSeqs) != fmt.Sprint(sseSeqs) {
		t.Fatalf("WS/SSE seq divergence: ws=%v sse=%v", wsSeqs, sseSeqs)
	}
}

// Resume by cursor yields only newer events, no replay (last seen = 2 -> [3]).
func TestAccessPlane_ResumeCursor(t *testing.T) {
	log := newA1Log()
	srv := newTestServer(log, 0)
	defer srv.Close()
	a1Seed(t, log, 3)

	sc, closeSSE := openSSE(t, srv.URL, "2")
	defer closeSSE()
	id, ev, _, ok := readSSEBlock(t, sc)
	if !ok || !strings.HasPrefix(ev, "turn.") || id != 3 {
		t.Fatalf("SSE resume: got id=%d event=%q ok=%v want seq 3", id, ev, ok)
	}

	wsc, closeWS := wsDial(t, srv.URL, "tok")
	defer closeWS()
	wsSendJSON(t, wsc, map[string]any{"type": "hello", "payload": map[string]any{"resume_from": 2}})
	if typ, _ := wsRead(t, wsc); typ != "welcome" {
		t.Fatalf("expected welcome got %q", typ)
	}
	wsSendJSON(t, wsc, map[string]any{
		"type": "subscribe",
		"payload": map[string]any{"subscriptions": []map[string]any{{
			"id": "sub-A", "filters": map[string]any{"session_id": "sess_1"},
		}}},
	})
	if typ, _ := wsRead(t, wsc); typ != "subscribed" {
		t.Fatalf("expected subscribed got %q", typ)
	}
	typ, payload := wsRead(t, wsc)
	if typ != "event" {
		t.Fatalf("expected event got %q", typ)
	}
	var p struct {
		Event struct {
			Seq uint64 `json:"seq"`
		} `json:"event"`
	}
	_ = json.Unmarshal(payload, &p)
	if p.Event.Seq != 3 {
		t.Fatalf("WS resume delivered seq %d want 3 (no replay)", p.Event.Seq)
	}
}

// A cursor outside the replay window forces an explicit resync on both paths.
func TestAccessPlane_GapResync(t *testing.T) {
	log := newA1Log()
	srv := newTestServer(log, 1) // tiny window
	defer srv.Close()
	a1Seed(t, log, 5)

	sc, closeSSE := openSSE(t, srv.URL, "1")
	defer closeSSE()
	_, ev, data, ok := readSSEBlock(t, sc)
	if !ok || ev != "resync" {
		t.Fatalf("SSE expected resync, got event=%q ok=%v", ev, ok)
	}
	if !strings.Contains(data, "gap_too_old") {
		t.Fatalf("SSE resync reason missing: %s", data)
	}

	wsc, closeWS := wsDial(t, srv.URL, "tok")
	defer closeWS()
	wsSendJSON(t, wsc, map[string]any{"type": "hello", "payload": map[string]any{"resume_from": 1}})
	if typ, _ := wsRead(t, wsc); typ != "welcome" {
		t.Fatalf("expected welcome got %q", typ)
	}
	wsSendJSON(t, wsc, map[string]any{
		"type": "subscribe",
		"payload": map[string]any{"subscriptions": []map[string]any{{
			"id": "sub-A", "filters": map[string]any{"session_id": "sess_1"},
		}}},
	})
	typ, payload := wsRead(t, wsc)
	if typ != "resync" {
		t.Fatalf("WS expected resync, got %q", typ)
	}
	if !strings.Contains(string(payload), "gap_too_old") {
		t.Fatalf("WS resync reason missing: %s", payload)
	}
}

// --- negatives --------------------------------------------------------------

func TestAPI_AuthMissing401(t *testing.T) {
	log := newA1Log()
	srv := newTestServer(log, 0)
	defer srv.Close()

	resp, err := http.Get(srv.URL + "/v1/events")
	if err != nil {
		t.Fatalf("GET: %v", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("status=%d want 401", resp.StatusCode)
	}
	if ct := resp.Header.Get("Content-Type"); ct != "application/problem+json" {
		t.Fatalf("content-type=%q", ct)
	}
}

func TestAPI_CrossEnv404(t *testing.T) {
	log := newA1Log()
	srv := newTestServer(log, 0)
	defer srv.Close()

	req, _ := http.NewRequest(http.MethodGet, srv.URL+"/v1/events", nil)
	req.Header.Set("Authorization", "Bearer tok")
	req.Header.Set("X-Environment-Id", "env_other")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("GET: %v", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusNotFound {
		t.Fatalf("cross-env status=%d want 404 (no existence leak)", resp.StatusCode)
	}
}

func TestAPI_RateLimit429(t *testing.T) {
	log := newA1Log()
	srv := NewServer(Deps{
		EventLog:      log,
		Authenticator: staticAuth{tokens: map[string]ports.Principal{"tok": testPrincipal()}},
		RateLimiter:   denyLimiter{retry: 2 * time.Second},
		RateLimit:     1,
	})
	ts := httptest.NewServer(srv.Handler())
	defer ts.Close()

	req, _ := http.NewRequest(http.MethodGet, ts.URL+"/v1/events", nil)
	req.Header.Set("Authorization", "Bearer tok")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("GET: %v", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusTooManyRequests {
		t.Fatalf("status=%d want 429", resp.StatusCode)
	}
	if ra := resp.Header.Get("Retry-After"); ra == "" {
		t.Fatalf("missing Retry-After on 429")
	}
}

// Degrade-closed: an unwired EventLog makes both realtime bindings answer 501
// (service_unavailable) instead of panicking or hanging. handleWS checks the log
// before touching the transport, so no upgrade headers are needed.
func TestAPI_EventLogNilDegradesClosed(t *testing.T) {
	t.Run("plugin_admin_refresh", testPluginAdminRefreshNotifiersAndSurfacesError)
	t.Run("plugin_admin_refresh_nil", testPluginAdminRefreshNilDegrades)
	srv := NewServer(Deps{
		Authenticator: staticAuth{tokens: map[string]ports.Principal{"tok": testPrincipal()}},
	})
	ts := httptest.NewServer(srv.Handler())
	defer ts.Close()

	sseReq, _ := http.NewRequest(http.MethodGet, ts.URL+"/v1/sessions/sess_1/events", nil)
	sseReq.Header.Set("Authorization", "Bearer tok")
	sseResp, err := http.DefaultClient.Do(sseReq)
	if err != nil {
		t.Fatalf("SSE GET: %v", err)
	}
	sseResp.Body.Close()
	if sseResp.StatusCode != http.StatusNotImplemented {
		t.Fatalf("SSE nil EventLog status=%d want 501", sseResp.StatusCode)
	}

	wsReq, _ := http.NewRequest(http.MethodGet, ts.URL+"/v1/ws", nil)
	wsReq.Header.Set("Authorization", "Bearer tok")
	wsResp, err := http.DefaultClient.Do(wsReq)
	if err != nil {
		t.Fatalf("WS GET: %v", err)
	}
	wsResp.Body.Close()
	if wsResp.StatusCode != http.StatusNotImplemented {
		t.Fatalf("WS nil EventLog status=%d want 501", wsResp.StatusCode)
	}
}
