package sender

import (
	"bufio"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"acpprod/internal/platform/db"
	"acpprod/internal/ports"
)

// --- test harness -----------------------------------------------------------

func openDB(t *testing.T) *db.DB {
	t.Helper()
	database, err := db.Open(":memory:")
	if err != nil {
		t.Fatalf("open db: %v", err)
	}
	if err := database.Migrate(context.Background()); err != nil {
		t.Fatalf("migrate: %v", err)
	}
	t.Cleanup(func() { _ = database.Close() })
	return database
}

type captureLog struct {
	mu     sync.Mutex
	events []ports.Event
}

func (c *captureLog) Append(ctx context.Context, evs []ports.Event) ([]uint64, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	seqs := make([]uint64, 0, len(evs))
	for _, e := range evs {
		c.events = append(c.events, e)
		seqs = append(seqs, uint64(len(c.events)))
	}
	return seqs, nil
}

func (c *captureLog) Read(context.Context, uint64, int, ports.Filter) ([]ports.Event, uint64, error) {
	return nil, 0, nil
}
func (c *captureLog) Subscribe(context.Context, ports.Filter, uint64) (<-chan ports.Event, error) {
	ch := make(chan ports.Event)
	close(ch)
	return ch, nil
}
func (c *captureLog) Head(context.Context) (uint64, error) { return 0, nil }

func (c *captureLog) has(typ string) bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	for _, e := range c.events {
		if e.Type == typ {
			return true
		}
	}
	return false
}

func (c *captureLog) count(typ string) int {
	c.mu.Lock()
	defer c.mu.Unlock()
	n := 0
	for _, e := range c.events {
		if e.Type == typ {
			n++
		}
	}
	return n
}

type injectCall struct {
	sessionID string
	input     ports.TurnInput
}

type fakeInjector struct {
	mu    sync.Mutex
	calls []injectCall
}

func (f *fakeInjector) Prompt(_ context.Context, sessionID string, in ports.TurnInput) (ports.TurnID, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls = append(f.calls, injectCall{sessionID: sessionID, input: in})
	return ports.TurnID("turn_test"), nil
}

func (f *fakeInjector) last() (injectCall, bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if len(f.calls) == 0 {
		return injectCall{}, false
	}
	return f.calls[len(f.calls)-1], true
}

// fakeTransport is a controllable SenderTransport for retry/quota tests.
type fakeTransport struct {
	mu    sync.Mutex
	sends int
	err   *DeliverError
}

func (f *fakeTransport) Type() string                               { return "email" }
func (f *fakeTransport) Verify(context.Context, ports.Sender) error { return nil }
func (f *fakeTransport) Send(context.Context, ports.Message) (ports.DeliveryReceipt, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.sends++
	if f.err != nil {
		return ports.DeliveryReceipt{}, f.err
	}
	return ports.DeliveryReceipt{ID: "fake-1", Status: "sent", ProviderMessageID: "fake-1", At: time.Now().UTC()}, nil
}
func (f *fakeTransport) setErr(e *DeliverError) { f.mu.Lock(); f.err = e; f.mu.Unlock() }
func (f *fakeTransport) count() int             { f.mu.Lock(); defer f.mu.Unlock(); return f.sends }

var env = ports.EnvScope{WorkspaceID: "default", EnvironmentID: "dev"}

// --- in-process SMTP sink (real SMTP protocol, no external network) ----------

type smtpSink struct {
	ln     net.Listener
	addr   string
	mu     sync.Mutex
	bodies []string
}

func startSMTPSink(t *testing.T) *smtpSink {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("smtp listen: %v", err)
	}
	s := &smtpSink{ln: ln, addr: ln.Addr().String()}
	go func() {
		for {
			conn, err := ln.Accept()
			if err != nil {
				return
			}
			go s.handle(conn)
		}
	}()
	t.Cleanup(func() { _ = ln.Close() })
	return s
}

func (s *smtpSink) handle(conn net.Conn) {
	defer conn.Close()
	r := bufio.NewReader(conn)
	w := func(line string) { _, _ = conn.Write([]byte(line + "\r\n")) }
	w("220 localhost ESMTP sink")
	var body strings.Builder
	inData := false
	for {
		line, err := r.ReadString('\n')
		if err != nil {
			return
		}
		line = strings.TrimRight(line, "\r\n")
		if inData {
			if line == "." {
				inData = false
				s.mu.Lock()
				s.bodies = append(s.bodies, body.String())
				s.mu.Unlock()
				body.Reset()
				w("250 OK queued")
				continue
			}
			body.WriteString(line)
			body.WriteString("\r\n")
			continue
		}
		upper := strings.ToUpper(line)
		switch {
		case strings.HasPrefix(upper, "EHLO"), strings.HasPrefix(upper, "HELO"):
			w("250 localhost")
		case strings.HasPrefix(upper, "MAIL FROM"), strings.HasPrefix(upper, "RCPT TO"):
			w("250 OK")
		case upper == "DATA":
			inData = true
			w("354 End data with <CR><LF>.<CR><LF>")
		case upper == "QUIT":
			w("221 Bye")
			return
		case upper == "RSET", upper == "NOOP":
			w("250 OK")
		default:
			w("250 OK")
		}
	}
}

func (s *smtpSink) captured() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]string(nil), s.bodies...)
}

// --- B-1: email send -> delivered -> reply -> same session -------------------

func TestB1_EmailSendDeliveredReply(t *testing.T) {
	database := openDB(t)
	events := &captureLog{}
	sink := startSMTPSink(t)
	email := NewEmailTransport(EmailOptions{Addr: sink.addr, Hostname: "localhost", Timeout: 3 * time.Second})
	injector := &fakeInjector{}
	d := New(Options{
		DB:         database,
		Events:     events,
		Transports: map[string]ports.SenderTransport{"email": email},
		Injector:   injector,
		Now:        func() time.Time { return time.Date(2026, 12, 1, 10, 0, 0, 0, time.UTC) },
	})
	ctx := context.Background()

	if _, err := d.UpsertSender(ctx, env, map[string]any{
		"key": "mail", "type": "email",
		"spec": map[string]any{"from_email": "bot@acme.test"},
	}); err != nil {
		t.Fatalf("upsert sender: %v", err)
	}
	acc, err := d.Accept(ctx, env, SendRequest{
		SenderKey: "mail", To: []string{"human@acme.test"},
		Subject: "status", Body: "build is green", SessionID: "sess_1", IdempotencyKey: "k1",
	})
	if err != nil {
		t.Fatalf("accept: %v", err)
	}
	msgID, _ := acc["message_id"].(string)
	if err := d.Process(ctx, msgID); err != nil {
		t.Fatalf("process: %v", err)
	}
	if got := len(sink.captured()); got != 1 {
		t.Fatalf("smtp sink captured %d messages, want 1", got)
	}
	if !strings.Contains(sink.captured()[0], "build is green") {
		t.Fatalf("smtp body missing text: %q", sink.captured()[0])
	}
	if !events.has("message.accepted") || !events.has("message.sent") {
		t.Fatalf("missing events: %+v", events.events)
	}
	got, _ := d.GetMessage(ctx, env, msgID)
	if got["status"] != "sent" {
		t.Fatalf("status=%v want sent", got["status"])
	}
	// Provider confirms delivery.
	if err := d.MarkDelivered(ctx, msgID); err != nil {
		t.Fatalf("mark delivered: %v", err)
	}
	if !events.has("message.delivered") {
		t.Fatal("missing message.delivered event")
	}
	// Inbound reply routes to the same session via the conversation token.
	target, _ := got["target"].(messageTarget)
	token := got["conversation_token"].(string)
	_ = target
	reply, err := d.RouteReply(ctx, env, InboundReply{
		ConversationToken: token, From: "human@acme.test", Text: "thanks, ship it",
	})
	if err != nil {
		t.Fatalf("route reply: %v", err)
	}
	if reply["session_id"] != "sess_1" {
		t.Fatalf("reply session=%v want sess_1", reply["session_id"])
	}
	call, ok := injector.last()
	if !ok || call.sessionID != "sess_1" || call.input.Source != "email" {
		t.Fatalf("reply did not inject into same session: %+v", call)
	}
	if !events.has("email.replied") {
		t.Fatal("missing email.replied event")
	}
}

// --- B-3: idempotency, conflict --------------------------------------------

func TestB3_Idempotency(t *testing.T) {
	database := openDB(t)
	ft := &fakeTransport{}
	d := New(Options{DB: database, Transports: map[string]ports.SenderTransport{"email": ft}})
	ctx := context.Background()
	if _, err := d.UpsertSender(ctx, env, map[string]any{
		"key": "mail", "type": "email", "spec": map[string]any{"from_email": "b@a.test"},
	}); err != nil {
		t.Fatalf("upsert: %v", err)
	}
	req := SendRequest{SenderKey: "mail", To: []string{"x@a.test"}, Subject: "s", Body: "b", IdempotencyKey: "same"}
	first, err := d.Accept(ctx, env, req)
	if err != nil {
		t.Fatalf("accept1: %v", err)
	}
	second, err := d.Accept(ctx, env, req)
	if err != nil {
		t.Fatalf("accept2: %v", err)
	}
	if second["status"] != "duplicate" || second["message_id"] != first["message_id"] {
		t.Fatalf("duplicate mismatch: first=%v second=%v", first, second)
	}
	var n int
	if err := database.QueryRowContext(ctx, `SELECT COUNT(*) FROM message`).Scan(&n); err != nil {
		t.Fatalf("count: %v", err)
	}
	if n != 1 {
		t.Fatalf("message rows=%d want 1 (duplicate must not insert)", n)
	}
	// Same key, different body is a conflict.
	bad := req
	bad.Body = "different"
	if _, err := d.Accept(ctx, env, bad); err == nil {
		t.Fatal("expected idempotency_conflict")
	} else if pe, ok := err.(*ports.Error); !ok || pe.Code != "idempotency_conflict" {
		t.Fatalf("conflict code=%v", err)
	}
}

// --- B-3/SND8: per-sender daily quota, fail closed --------------------------

func TestB3_QuotaReservation(t *testing.T) {
	database := openDB(t)
	ft := &fakeTransport{}
	d := New(Options{DB: database, Transports: map[string]ports.SenderTransport{"email": ft}})
	ctx := context.Background()
	if _, err := d.UpsertSender(ctx, env, map[string]any{
		"key": "mail", "type": "email", "daily_limit": 1,
		"spec": map[string]any{"from_email": "b@a.test"},
	}); err != nil {
		t.Fatalf("upsert: %v", err)
	}
	a1, _ := d.Accept(ctx, env, SendRequest{SenderKey: "mail", To: []string{"x@a.test"}, Subject: "s", Body: "one", IdempotencyKey: "a1"})
	a2, _ := d.Accept(ctx, env, SendRequest{SenderKey: "mail", To: []string{"x@a.test"}, Subject: "s", Body: "two", IdempotencyKey: "a2"})
	if err := d.Process(ctx, a1["message_id"].(string)); err != nil {
		t.Fatalf("process1: %v", err)
	}
	if err := d.Process(ctx, a2["message_id"].(string)); err != nil {
		t.Fatalf("process2: %v", err)
	}
	if ft.count() != 1 {
		t.Fatalf("transport sends=%d want 1 (quota fail-closed)", ft.count())
	}
	m2, _ := d.GetMessage(ctx, env, a2["message_id"].(string))
	if m2["status"] != "failed" || m2["error"] != "quota_exceeded" {
		t.Fatalf("over-quota message=%v want failed/quota_exceeded", m2)
	}
}

// --- B-3/SND4/SND9: suppression --------------------------------------------

func TestB3_Suppression(t *testing.T) {
	database := openDB(t)
	ft := &fakeTransport{}
	events := &captureLog{}
	d := New(Options{DB: database, Events: events, Transports: map[string]ports.SenderTransport{"email": ft}})
	ctx := context.Background()
	if _, err := d.UpsertSender(ctx, env, map[string]any{
		"key": "mail", "type": "email", "spec": map[string]any{"from_email": "b@a.test"},
	}); err != nil {
		t.Fatalf("upsert: %v", err)
	}
	if _, err := d.AddSuppression(ctx, env, map[string]any{"address": "blocked@a.test", "reason": "hard_bounce"}); err != nil {
		t.Fatalf("suppress: %v", err)
	}
	// Re-adding the same address stays unique (SND9).
	if _, err := d.AddSuppression(ctx, env, map[string]any{"address": "blocked@a.test", "reason": "manual"}); err != nil {
		t.Fatalf("suppress again: %v", err)
	}
	var n int
	_ = database.QueryRowContext(ctx, `SELECT COUNT(*) FROM suppression WHERE address='blocked@a.test'`).Scan(&n)
	if n != 1 {
		t.Fatalf("suppression rows=%d want 1", n)
	}
	acc, _ := d.Accept(ctx, env, SendRequest{SenderKey: "mail", To: []string{"blocked@a.test"}, Subject: "s", Body: "b", IdempotencyKey: "s1"})
	if err := d.Process(ctx, acc["message_id"].(string)); err != nil {
		t.Fatalf("process: %v", err)
	}
	if ft.count() != 0 {
		t.Fatalf("suppressed message was sent (%d)", ft.count())
	}
	m, _ := d.GetMessage(ctx, env, acc["message_id"].(string))
	if m["status"] != "suppressed" {
		t.Fatalf("status=%v want suppressed", m["status"])
	}
	if !events.has("message.suppressed") {
		t.Fatal("missing message.suppressed event")
	}
}

// --- B-3/SND6: retryable error -> retrying -> exhausted -> failed -----------

func TestB3_RetryThenFailAndQuotaRelease(t *testing.T) {
	database := openDB(t)
	ft := &fakeTransport{err: &DeliverError{Code: "smtp_timeout", Retryable: true}}
	events := &captureLog{}
	d := New(Options{
		DB: database, Events: events, Transports: map[string]ports.SenderTransport{"email": ft},
		MaxAttempts: 2, Backoff: []time.Duration{time.Millisecond},
	})
	ctx := context.Background()
	sender, _ := d.UpsertSender(ctx, env, map[string]any{
		"key": "mail", "type": "email", "spec": map[string]any{"from_email": "b@a.test"},
	})
	acc, _ := d.Accept(ctx, env, SendRequest{SenderKey: "mail", To: []string{"x@a.test"}, Subject: "s", Body: "b", IdempotencyKey: "r1"})
	id := acc["message_id"].(string)
	if err := d.Process(ctx, id); err != nil {
		t.Fatalf("process1: %v", err)
	}
	m, _ := d.GetMessage(ctx, env, id)
	if m["status"] != "retrying" {
		t.Fatalf("after retryable: status=%v want retrying", m["status"])
	}
	if !events.has("message.retrying") {
		t.Fatal("missing message.retrying")
	}
	// Second attempt exhausts MaxAttempts (2) and terminalizes.
	if err := d.Process(ctx, id); err != nil {
		t.Fatalf("process2: %v", err)
	}
	m, _ = d.GetMessage(ctx, env, id)
	if m["status"] != "failed" {
		t.Fatalf("after exhaustion: status=%v want failed", m["status"])
	}
	if !events.has("message.failed") {
		t.Fatal("missing message.failed")
	}
	// Both reservations were released: used_today is back at 0.
	got, _ := d.GetSender(ctx, env, sender["id"].(string))
	if got["used_today"] != int64(0) {
		t.Fatalf("used_today=%v want 0 after releases", got["used_today"])
	}
}

// --- SND5: illegal state transition rejected --------------------------------

func TestSND5_StateMachine(t *testing.T) {
	database := openDB(t)
	d := New(Options{DB: database, Transports: map[string]ports.SenderTransport{"email": &fakeTransport{}}})
	ctx := context.Background()
	_, _ = d.UpsertSender(ctx, env, map[string]any{
		"key": "mail", "type": "email", "spec": map[string]any{"from_email": "b@a.test"},
	})
	acc, _ := d.Accept(ctx, env, SendRequest{SenderKey: "mail", To: []string{"x@a.test"}, Body: "b", IdempotencyKey: "t1"})
	if err := d.MarkDelivered(ctx, acc["message_id"].(string)); err == nil {
		t.Fatal("delivered from accepted must be rejected")
	} else if pe, ok := err.(*ports.Error); !ok || pe.Code != "invalid_transition" {
		t.Fatalf("code=%v want invalid_transition", err)
	}
}

// --- SND1/SND3: kind/sender mismatch and SSRF policy -----------------------

func TestSND1SND3_TransportChecks(t *testing.T) {
	t.Setenv("ACP_TEST_SENDER_SECRET", "test-secret")
	database := openDB(t)
	d := New(Options{DB: database, Transports: map[string]ports.SenderTransport{
		"email": &fakeTransport{},
	}})
	ctx := context.Background()
	if _, err := d.UpsertSender(ctx, env, map[string]any{
		"key": "hook", "type": "webhook",
		"spec": map[string]any{"url": "https://api.example.com/hook", "secret_ref": "env:ACP_TEST_SENDER_SECRET"},
	}); err != nil {
		t.Fatalf("upsert sender: %v", err)
	}
	// SND1: message kind must match sender type.
	if _, err := d.Accept(ctx, env, SendRequest{SenderKey: "hook", Kind: "email", To: []string{"x@a.test"}, Body: "b"}); err == nil {
		t.Fatal("kind/sender mismatch must be rejected")
	}
	// SND3: loopback SSRF target rejected by the strict webhook verifier.
	strict := NewWebhookTransport(WebhookOptions{AllowPrivate: false})
	if err := strict.Verify(ctx, ports.Sender{Type: "webhook", Spec: map[string]any{"url": "https://127.0.0.1/hook"}}); err == nil {
		t.Fatal("loopback target must be rejected")
	} else if pe, ok := err.(*ports.Error); !ok || pe.Code != "invalid_outbound_url" {
		t.Fatalf("ssrf code=%v want invalid_outbound_url", err)
	}
	if err := strict.Verify(ctx, ports.Sender{Type: "webhook", Spec: map[string]any{"url": "http://api.example.com/h"}}); err == nil {
		t.Fatal("non-https target must be rejected")
	}
}

// --- B-3: real outbound webhook send + HMAC signature -----------------------

func TestB3_WebhookSend(t *testing.T) {
	t.Setenv("ACP_TEST_SENDER_SECRET", "topsecret")
	database := openDB(t)
	var (
		mu    sync.Mutex
		got   string
		sigOK bool
	)
	secret := []byte("topsecret")
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		mu.Lock()
		got = string(b)
		mac := hmac.New(sha256.New, secret)
		mac.Write(b)
		sigOK = r.Header.Get("X-ACP-Signature") == hex.EncodeToString(mac.Sum(nil))
		mu.Unlock()
		w.WriteHeader(http.StatusOK)
	}))
	defer srv.Close()

	d := New(Options{
		DB: database,
		Transports: map[string]ports.SenderTransport{
			"webhook": NewWebhookTransport(WebhookOptions{
				AllowPrivate: true, Client: srv.Client(), Timeout: 3 * time.Second,
				Resolver: staticResolver{"env:ACP_TEST_SENDER_SECRET": secret},
			}),
		},
	})
	ctx := context.Background()
	if _, err := d.UpsertSender(ctx, env, map[string]any{
		"key": "hook", "type": "webhook",
		"spec": map[string]any{"url": srv.URL, "secret_ref": "env:ACP_TEST_SENDER_SECRET"},
	}); err != nil {
		t.Fatalf("upsert: %v", err)
	}
	acc, err := d.Accept(ctx, env, SendRequest{SenderKey: "hook", Body: `{"event":"deploy"}`, IdempotencyKey: "w1"})
	if err != nil {
		t.Fatalf("accept: %v", err)
	}
	if err := d.Process(ctx, acc["message_id"].(string)); err != nil {
		t.Fatalf("process: %v", err)
	}
	mu.Lock()
	defer mu.Unlock()
	if got != `{"event":"deploy"}` {
		t.Fatalf("webhook body=%q", got)
	}
	if !sigOK {
		t.Fatal("webhook HMAC signature missing/invalid")
	}
}

type staticResolver map[string][]byte

func (s staticResolver) Resolve(_ context.Context, ref string) (ports.Secret, error) {
	if v, ok := s[ref]; ok {
		return ports.Secret{Ref: ref, Value: v, Source: "test"}, nil
	}
	return ports.Secret{}, ports.ErrNotFound
}
func (s staticResolver) Present(context.Context, string) (bool, error) { return true, nil }
func (s staticResolver) Rotate(context.Context, ports.CredScope, []byte) (int, error) {
	return 1, nil
}
