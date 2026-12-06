package telegramchannel

import (
	"bufio"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"acpprod/internal/ports"
)

type wireMsg struct {
	raw  map[string]json.RawMessage
	line []byte
}

type harness struct {
	t      *testing.T
	srv    *Server
	inW    *io.PipeWriter
	respCh chan wireMsg
	inCh   chan wireMsg

	runDone chan struct{}
	runMu   sync.Mutex
	runErr  error
}

func newHarness(t *testing.T, handler http.HandlerFunc, opts ...func(*Options)) *harness {
	t.Helper()
	ts := httptest.NewServer(handler)
	inR, inW := io.Pipe()
	outR, outW := io.Pipe()

	o := Options{
		In:          inR,
		Out:         outW,
		Err:         io.Discard,
		Token:       "test-token",
		APIBase:     ts.URL,
		HTTPClient:  ts.Client(),
		PollTimeout: 200 * time.Millisecond,
		SendTimeout: 5 * time.Second,
	}
	for _, fn := range opts {
		fn(&o)
	}
	h := &harness{
		t:       t,
		srv:     NewServer(o),
		inW:     inW,
		respCh:  make(chan wireMsg, 32),
		inCh:    make(chan wireMsg, 32),
		runDone: make(chan struct{}),
	}

	go func() {
		sc := bufio.NewScanner(outR)
		for sc.Scan() {
			line := append([]byte(nil), sc.Bytes()...)
			var raw map[string]json.RawMessage
			if err := json.Unmarshal(line, &raw); err != nil {
				continue
			}
			m := wireMsg{raw: raw, line: line}
			if _, isNotification := raw["method"]; isNotification {
				h.inCh <- m
			} else {
				h.respCh <- m
			}
		}
	}()

	go func() {
		err := h.srv.Run(context.Background())
		_ = outW.Close()
		h.runMu.Lock()
		h.runErr = err
		h.runMu.Unlock()
		close(h.runDone)
	}()

	t.Cleanup(func() {
		_ = inW.Close()
		select {
		case <-h.runDone:
		case <-time.After(5 * time.Second):
			t.Errorf("server did not exit after stdin close")
		}
		ts.Close()
	})
	return h
}

func (h *harness) send(id uint64, method string, params any) {
	h.t.Helper()
	req := map[string]any{"jsonrpc": "2.0", "id": id, "method": method}
	if params != nil {
		req["params"] = params
	}
	line, err := json.Marshal(req)
	if err != nil {
		h.t.Fatalf("marshal request: %v", err)
	}
	if _, err := h.inW.Write(append(line, '\n')); err != nil {
		h.t.Fatalf("write request: %v", err)
	}
}

func (h *harness) sendRaw(line string) {
	h.t.Helper()
	if _, err := h.inW.Write([]byte(line + "\n")); err != nil {
		h.t.Fatalf("write raw request: %v", err)
	}
}

func (h *harness) response(id uint64) wireMsg {
	h.t.Helper()
	timer := time.NewTimer(5 * time.Second)
	defer timer.Stop()
	for {
		select {
		case m := <-h.respCh:
			var got uint64
			if err := json.Unmarshal(m.raw["id"], &got); err == nil && got == id {
				return m
			}
			h.t.Fatalf("unexpected response: %s", m.line)
		case <-timer.C:
			h.t.Fatalf("timeout waiting for response id=%d", id)
		}
	}
}

func (h *harness) anyResponse() wireMsg {
	h.t.Helper()
	select {
	case m := <-h.respCh:
		return m
	case <-time.After(5 * time.Second):
		h.t.Fatal("timeout waiting for any response")
		return wireMsg{}
	}
}

func (h *harness) inbound() ports.Inbound {
	h.t.Helper()
	select {
	case m := <-h.inCh:
		var in ports.Inbound
		if err := json.Unmarshal(m.raw["params"], &in); err != nil {
			h.t.Fatalf("decode inbound: %v (%s)", err, m.line)
		}
		return in
	case <-time.After(5 * time.Second):
		h.t.Fatal("timeout waiting for inbound notification")
		return ports.Inbound{}
	}
}

func (h *harness) waitRun(timeout time.Duration) error {
	h.t.Helper()
	select {
	case <-h.runDone:
		h.runMu.Lock()
		defer h.runMu.Unlock()
		return h.runErr
	case <-time.After(timeout):
		h.t.Fatalf("server did not exit within %s", timeout)
		return nil
	}
}

func resultInto[T any](t *testing.T, m wireMsg) T {
	t.Helper()
	if m.raw["error"] != nil {
		t.Fatalf("expected result, got error: %s", m.raw["error"])
	}
	var out T
	if err := json.Unmarshal(m.raw["result"], &out); err != nil {
		t.Fatalf("decode result: %v (%s)", err, m.line)
	}
	return out
}

func responseError(t *testing.T, m wireMsg) rpcError {
	t.Helper()
	if m.raw["error"] == nil {
		t.Fatalf("expected JSON-RPC error, got result: %s", m.line)
	}
	var e rpcError
	if err := json.Unmarshal(m.raw["error"], &e); err != nil {
		t.Fatalf("decode error: %v", err)
	}
	return e
}

func TestFullProtocolAndInbound(t *testing.T) {
	const token = "test-token"
	var mu sync.Mutex
	var offsets []int64
	var sends []map[string]any
	pollCount := 0
	secondPoll := make(chan int64, 1)
	releasePoll := make(chan struct{})

	handler := func(w http.ResponseWriter, r *http.Request) {
		if !strings.HasPrefix(r.URL.Path, "/bot"+token+"/") {
			t.Errorf("request path does not carry bot token: %s", r.URL.Path)
			http.NotFound(w, r)
			return
		}
		switch {
		case strings.HasSuffix(r.URL.Path, "/getUpdates"):
			var body struct {
				Offset  int64 `json:"offset"`
				Timeout int   `json:"timeout"`
			}
			if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
				t.Errorf("decode getUpdates: %v", err)
				http.Error(w, "bad body", http.StatusBadRequest)
				return
			}
			mu.Lock()
			offsets = append(offsets, body.Offset)
			n := pollCount
			pollCount++
			mu.Unlock()
			if n == 0 {
				select {
				case <-releasePoll:
				case <-r.Context().Done():
					return
				}
				w.Header().Set("Content-Type", "application/json")
				_, _ = io.WriteString(w, `{"ok":true,"result":[`+
					`{"update_id":100,"message":{"message_id":7,"date":1700000000,"text":"hello from telegram","chat":{"id":42,"type":"private"},"from":{"id":9,"username":"alice","first_name":"Alice"}}},`+
					`{"update_id":101,"channel_post":{"message_id":8,"text":"ignore me","chat":{"id":42,"type":"channel"}}},`+
					`{"update_id":102,"message":{"message_id":9,"date":1700000001,"text":"","chat":{"id":42,"type":"private"}}}`+
					`]}`)
				return
			}
			if n == 1 {
				select {
				case secondPoll <- body.Offset:
				default:
				}
			}
			w.Header().Set("Content-Type", "application/json")
			_, _ = io.WriteString(w, `{"ok":true,"result":[]}`)
		case strings.HasSuffix(r.URL.Path, "/sendMessage"):
			var body map[string]any
			if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
				t.Errorf("decode sendMessage: %v", err)
				http.Error(w, "bad body", http.StatusBadRequest)
				return
			}
			mu.Lock()
			sends = append(sends, body)
			mu.Unlock()
			w.Header().Set("Content-Type", "application/json")
			_, _ = io.WriteString(w, `{"ok":true,"result":{"message_id":55,"date":1700000002,"chat":{"id":42}}}`)
		default:
			t.Errorf("unexpected path: %s", r.URL.Path)
			http.NotFound(w, r)
		}
	}

	h := newHarness(t, handler)

	h.send(1, "hello", map[string]any{"protocol": "acp-channel/1"})
	caps := resultInto[helloResult](t, h.response(1))
	if !caps.Inbound || !caps.Outbound {
		t.Fatalf("hello capabilities = %+v, want inbound+outbound", caps)
	}
	if len(caps.Platforms) != 1 || caps.Platforms[0] != "telegram" {
		t.Fatalf("hello platforms = %v, want [telegram]", caps.Platforms)
	}

	h.send(2, "start", ports.BindingConfig{
		// plugin-host sends ChannelID=spec.Key and no BindingID.
		ChannelID: "chan-1",
		Config: map[string]any{
			"chat_id":              "42",
			"poll_timeout_seconds": 0.2,
		},
	})
	if got := string(h.response(2).raw["result"]); got != "{}" {
		t.Fatalf("start result = %s, want {}", got)
	}

	// A send is what teaches the connector the real BindingRef. The fake
	// vendor holds the first getUpdates until that has happened.
	h.send(3, "send", ports.Outbound{
		BindingRef: ports.BindingRef{
			BindingID: "bind-1",
			ChannelID: "chan-1",
			Target:    map[string]any{"chat_id": "42"},
		},
		Kind: "message",
		Text: "prime the binding",
	})
	_ = resultInto[sendResult](t, h.response(3))
	close(releasePoll)

	in := h.inbound()
	if in.BindingRef.BindingID != "bind-1" || in.BindingRef.ChannelID != "chan-1" {
		t.Fatalf("inbound binding ref = %+v, want bind-1/chan-1 from send", in.BindingRef)
	}
	if got := scalarString(in.BindingRef.Target["chat_id"]); got != "42" {
		t.Fatalf("inbound target chat_id = %q, want 42", got)
	}
	if in.Kind != "message" || in.Text != "hello from telegram" || in.PlatformMessageID != "7" {
		t.Fatalf("inbound = %+v", in)
	}
	if got := scalarString(in.Meta["from_username"]); got != "alice" {
		t.Fatalf("inbound from_username = %q", got)
	}

	select {
	case off := <-secondPoll:
		if off != 103 {
			t.Fatalf("second getUpdates offset = %d, want 103 (all three updates consumed)", off)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("poller never issued a second getUpdates")
	}

	h.send(4, "send", ports.Outbound{
		BindingRef: ports.BindingRef{BindingID: "bind-1", ChannelID: "chan-1", Target: map[string]any{"chat_id": "99"}},
		Kind:       "message",
		Text:       "hi there",
	})
	rcpt := resultInto[sendResult](t, h.response(4))
	if rcpt.Status != "sent" || rcpt.MessageID != 55 || rcpt.ProviderMessageID != "55" {
		t.Fatalf("send receipt = %+v", rcpt)
	}

	h.send(5, "send", ports.Outbound{
		BindingRef: ports.BindingRef{BindingID: "bind-1", ChannelID: "chan-1"},
		Kind:       "message",
		Text:       "fallback chat",
	})
	_ = resultInto[sendResult](t, h.response(5))

	mu.Lock()
	recorded := append([]map[string]any(nil), sends...)
	mu.Unlock()
	if len(recorded) != 3 {
		t.Fatalf("sendMessage calls = %d, want 3", len(recorded))
	}
	if got := scalarString(recorded[0]["chat_id"]); got != "42" {
		t.Fatalf("priming send chat_id = %q, want 42", got)
	}
	if got := scalarString(recorded[1]["chat_id"]); got != "99" {
		t.Fatalf("explicit send chat_id = %q, want 99", got)
	}
	if got := scalarString(recorded[2]["chat_id"]); got != "42" {
		t.Fatalf("fallback send chat_id = %q, want 42", got)
	}
	if got := recorded[1]["text"]; got != "hi there" {
		t.Fatalf("explicit send text = %v", got)
	}

	h.send(6, "health", nil)
	health := resultInto[healthResult](t, h.response(6))
	if health.Status != "healthy" {
		t.Fatalf("health = %+v, want healthy", health)
	}

	h.send(7, "stop", map[string]any{"reason": "test"})
	if got := string(h.response(7).raw["result"]); got != "{}" {
		t.Fatalf("stop result = %s, want {}", got)
	}
	if err := h.waitRun(2 * time.Second); err != nil {
		t.Fatalf("run returned %v", err)
	}
	if got := h.srv.handleHealth(); got.Status != "failed" {
		t.Fatalf("health after stop = %+v, want failed", got)
	}

	mu.Lock()
	defer mu.Unlock()
	if len(offsets) < 2 || offsets[0] != 0 || offsets[1] != 103 {
		t.Fatalf("getUpdates offsets = %v, want [0 103 ...]", offsets)
	}
}

func TestSendErrorIsRPCErrorAndProcessSurvives(t *testing.T) {
	const token = "secret-token-value"
	var mu sync.Mutex
	sendCalls := 0

	handler := func(w http.ResponseWriter, r *http.Request) {
		switch {
		case strings.HasSuffix(r.URL.Path, "/getUpdates"):
			w.Header().Set("Content-Type", "application/json")
			_, _ = io.WriteString(w, `{"ok":true,"result":[]}`)
		case strings.HasSuffix(r.URL.Path, "/sendMessage"):
			mu.Lock()
			sendCalls++
			mu.Unlock()
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusBadRequest)
			// The description deliberately contains the token to prove errors
			// are redacted before they reach stdout/stderr.
			_, _ = io.WriteString(w, `{"ok":false,"error_code":400,"description":"Bad Request: chat not found (token `+token+`)"}`)
		default:
			http.NotFound(w, r)
		}
	}

	h := newHarness(t, handler, func(o *Options) { o.Token = token })
	h.send(1, "hello", map[string]any{"protocol": "acp-channel/1"})
	_ = resultInto[helloResult](t, h.response(1))
	h.send(2, "start", ports.BindingConfig{ChannelID: "chan-1", Config: map[string]any{"chat_id": "42", "poll_timeout_seconds": 0}})
	_ = resultInto[struct{}](t, h.response(2))

	h.send(3, "send", ports.Outbound{BindingRef: ports.BindingRef{BindingID: "bind-1"}, Text: "boom"})
	rerr := responseError(t, h.response(3))
	if rerr.Code != codeUpstream {
		t.Fatalf("error code = %d, want %d", rerr.Code, codeUpstream)
	}
	if !strings.Contains(rerr.Message, "chat not found") {
		t.Fatalf("error message = %q, want Telegram description", rerr.Message)
	}
	if strings.Contains(rerr.Message, token) {
		t.Fatalf("token leaked in error message: %q", rerr.Message)
	}

	// A Telegram API error must not kill the module.
	h.send(4, "health", nil)
	if got := resultInto[healthResult](t, h.response(4)); got.Status != "healthy" {
		t.Fatalf("health after send error = %+v, want healthy", got)
	}
	h.send(5, "stop", nil)
	_ = resultInto[struct{}](t, h.response(5))
	if err := h.waitRun(2 * time.Second); err != nil {
		t.Fatalf("run returned %v", err)
	}
}

func TestRetryAfter429ThenSuccess(t *testing.T) {
	var mu sync.Mutex
	polls := 0
	sends := 0

	handler := func(w http.ResponseWriter, r *http.Request) {
		switch {
		case strings.HasSuffix(r.URL.Path, "/getUpdates"):
			mu.Lock()
			polls++
			n := polls
			mu.Unlock()
			if n == 1 {
				w.Header().Set("Content-Type", "application/json")
				w.WriteHeader(http.StatusTooManyRequests)
				_, _ = io.WriteString(w, `{"ok":false,"error_code":429,"description":"Too Many Requests: retry after 1","parameters":{"retry_after":1}}`)
				return
			}
			if n == 2 {
				w.Header().Set("Content-Type", "application/json")
				_, _ = io.WriteString(w, `{"ok":true,"result":[{"update_id":200,"message":{"message_id":11,"date":1700000010,"text":"after 429","chat":{"id":42,"type":"private"},"from":{"id":9,"username":"alice"}}}]}`)
				return
			}
			w.Header().Set("Content-Type", "application/json")
			_, _ = io.WriteString(w, `{"ok":true,"result":[]}`)
		case strings.HasSuffix(r.URL.Path, "/sendMessage"):
			mu.Lock()
			sends++
			n := sends
			mu.Unlock()
			if n == 1 {
				w.Header().Set("Content-Type", "application/json")
				w.WriteHeader(http.StatusTooManyRequests)
				_, _ = io.WriteString(w, `{"ok":false,"error_code":429,"description":"Too Many Requests","parameters":{"retry_after":1}}`)
				return
			}
			w.Header().Set("Content-Type", "application/json")
			_, _ = io.WriteString(w, `{"ok":true,"result":{"message_id":77,"date":1700000011,"chat":{"id":42}}}`)
		default:
			http.NotFound(w, r)
		}
	}

	h := newHarness(t, handler)
	h.send(1, "hello", map[string]any{"protocol": "acp-channel/1"})
	_ = resultInto[helloResult](t, h.response(1))
	h.send(2, "start", ports.BindingConfig{ChannelID: "chan-1", Config: map[string]any{"chat_id": "42", "poll_timeout_seconds": 0}})
	_ = resultInto[struct{}](t, h.response(2))

	in := h.inbound()
	if in.Text != "after 429" {
		t.Fatalf("inbound after poll 429 = %+v", in)
	}

	h.send(3, "send", ports.Outbound{BindingRef: ports.BindingRef{BindingID: "bind-1"}, Text: "retry me"})
	rcpt := resultInto[sendResult](t, h.response(3))
	if rcpt.MessageID != 77 {
		t.Fatalf("receipt after send 429 = %+v", rcpt)
	}

	h.send(4, "stop", nil)
	_ = resultInto[struct{}](t, h.response(4))
	if err := h.waitRun(2 * time.Second); err != nil {
		t.Fatalf("run returned %v", err)
	}

	mu.Lock()
	defer mu.Unlock()
	if polls < 2 || sends != 2 {
		t.Fatalf("polls=%d sends=%d, want polls>=2 sends=2", polls, sends)
	}
}

func TestStopCancelsBlockedLongPoll(t *testing.T) {
	entered := make(chan struct{}, 1)
	release := make(chan struct{})
	exited := make(chan struct{})

	handler := func(w http.ResponseWriter, r *http.Request) {
		switch {
		case strings.HasSuffix(r.URL.Path, "/getUpdates"):
			select {
			case entered <- struct{}{}:
			default:
			}
			select {
			case <-release:
			case <-r.Context().Done():
			}
			close(exited)
		default:
			http.NotFound(w, r)
		}
	}

	h := newHarness(t, handler)
	h.send(1, "hello", map[string]any{"protocol": "acp-channel/1"})
	_ = resultInto[helloResult](t, h.response(1))
	// No updates configured; the poller must sit inside the long poll.
	h.send(2, "start", ports.BindingConfig{ChannelID: "chan-1", Config: map[string]any{"chat_id": "42"}})
	_ = resultInto[struct{}](t, h.response(2))

	select {
	case <-entered:
	case <-time.After(5 * time.Second):
		t.Fatal("poller never entered getUpdates")
	}

	start := time.Now()
	h.send(3, "stop", map[string]any{"reason": "test"})
	_ = resultInto[struct{}](t, h.response(3))
	if err := h.waitRun(2 * time.Second); err != nil {
		t.Fatalf("run returned %v", err)
	}
	// Stop only answers after stopPolling observed the poller goroutine exit;
	// a long-poll stall would push this past the 5s stopWait ceiling.
	if elapsed := time.Since(start); elapsed > 2*time.Second {
		t.Fatalf("stop took %s, want a prompt cancellation", elapsed)
	}

	close(release)
	select {
	case <-exited:
	case <-time.After(2 * time.Second):
		t.Fatal("fake getUpdates handler did not finish")
	}
}

func TestMissingTokenFailsHelloAndStart(t *testing.T) {
	t.Setenv("TELEGRAM_BOT_TOKEN", "")
	h := newHarness(t, func(w http.ResponseWriter, r *http.Request) {
		t.Error("HTTP must not be called without a token")
		http.Error(w, "unexpected", http.StatusInternalServerError)
	}, func(o *Options) {
		o.Token = ""
	})

	h.send(1, "hello", map[string]any{"protocol": "acp-channel/1"})
	rerr := responseError(t, h.response(1))
	if rerr.Code != codeNotConfigured || !strings.Contains(rerr.Message, "TELEGRAM_BOT_TOKEN") {
		t.Fatalf("hello error = %+v, want TELEGRAM_BOT_TOKEN notice", rerr)
	}

	h.send(2, "start", ports.BindingConfig{BindingID: "bind-1"})
	rerr = responseError(t, h.response(2))
	if rerr.Code != codeNotConfigured || !strings.Contains(rerr.Message, "TELEGRAM_BOT_TOKEN") {
		t.Fatalf("start error = %+v, want TELEGRAM_BOT_TOKEN notice", rerr)
	}

	h.send(3, "health", nil)
	if got := resultInto[healthResult](t, h.response(3)); got.Status != "degraded" {
		t.Fatalf("health before start = %+v, want degraded", got)
	}

	h.send(4, "stop", nil)
	_ = resultInto[struct{}](t, h.response(4))
	if err := h.waitRun(2 * time.Second); err != nil {
		t.Fatalf("run returned %v", err)
	}
}

func TestParseErrorKeepsProcessAlive(t *testing.T) {
	h := newHarness(t, func(w http.ResponseWriter, r *http.Request) {
		<-r.Context().Done()
	})
	h.sendRaw("{not json")
	parse := h.anyResponse()
	if parse.raw["error"] == nil || string(parse.raw["id"]) != "null" {
		t.Fatalf("parse error response = %s", parse.line)
	}

	h.send(1, "hello", map[string]any{"protocol": "acp-channel/1"})
	_ = resultInto[helloResult](t, h.response(1))
	h.send(2, "stop", nil)
	_ = resultInto[struct{}](t, h.response(2))
	if err := h.waitRun(2 * time.Second); err != nil {
		t.Fatalf("run returned %v", err)
	}
}

// TestInboundUsesBindingRefFromSend pins the plugin-host lifecycle: Start gets
// no BindingID, so the first send's Outbound.BindingRef is the only way inbound
// updates can be addressed to a host subscription.
func TestInboundUsesBindingRefFromSend(t *testing.T) {
	sendSeen := make(chan struct{})
	var sendOnce sync.Once
	var updateOnce sync.Once

	handler := func(w http.ResponseWriter, r *http.Request) {
		switch {
		case strings.HasSuffix(r.URL.Path, "/getUpdates"):
			select {
			case <-sendSeen:
			case <-r.Context().Done():
				return
			}
			first := false
			updateOnce.Do(func() { first = true })
			w.Header().Set("Content-Type", "application/json")
			if !first {
				_, _ = io.WriteString(w, `{"ok":true,"result":[]}`)
				return
			}
			_, _ = io.WriteString(w, `{"ok":true,"result":[{"update_id":300,"message":{"message_id":21,"date":1700000100,"text":"reply from user","chat":{"id":42,"type":"private"},"from":{"id":9,"username":"alice"}}}]}`)
		case strings.HasSuffix(r.URL.Path, "/sendMessage"):
			w.Header().Set("Content-Type", "application/json")
			_, _ = io.WriteString(w, `{"ok":true,"result":{"message_id":5,"date":1700000101,"chat":{"id":42}}}`)
			sendOnce.Do(func() { close(sendSeen) })
		default:
			http.NotFound(w, r)
		}
	}

	h := newHarness(t, handler)
	h.send(1, "hello", map[string]any{"protocol": "acp-channel/1"})
	_ = resultInto[helloResult](t, h.response(1))

	// Start exactly as plugin-host does: ChannelID only, no BindingID.
	h.send(2, "start", ports.BindingConfig{
		ChannelID: "chan-1",
		Config:    map[string]any{"chat_id": "42", "poll_timeout_seconds": 0.2},
	})
	_ = resultInto[struct{}](t, h.response(2))

	// The host's first outbound message carries the real binding identity.
	h.send(3, "send", ports.Outbound{
		BindingRef: ports.BindingRef{
			BindingID: "b-42",
			ChannelID: "ch-42",
			Target:    map[string]any{"chat_id": "42"},
		},
		Kind: "message",
		Text: "hello",
	})
	_ = resultInto[sendResult](t, h.response(3))

	in := h.inbound()
	if in.BindingRef.BindingID != "b-42" {
		t.Fatalf("inbound BindingID = %q, want b-42 from send", in.BindingRef.BindingID)
	}
	if in.BindingRef.ChannelID != "ch-42" {
		t.Fatalf("inbound ChannelID = %q, want ch-42 from send", in.BindingRef.ChannelID)
	}
	if in.PlatformMessageID != "21" || in.Text != "reply from user" {
		t.Fatalf("inbound = %+v", in)
	}

	h.send(4, "stop", nil)
	_ = resultInto[struct{}](t, h.response(4))
	if err := h.waitRun(2 * time.Second); err != nil {
		t.Fatalf("run returned %v", err)
	}
}

func TestZeroPollTimeoutDoesNotSpin(t *testing.T) {
	var mu sync.Mutex
	calls := 0

	handler := func(w http.ResponseWriter, r *http.Request) {
		if !strings.HasSuffix(r.URL.Path, "/getUpdates") {
			http.NotFound(w, r)
			return
		}
		mu.Lock()
		calls++
		mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{"ok":true,"result":[]}`)
	}

	h := newHarness(t, handler)
	h.send(1, "hello", map[string]any{"protocol": "acp-channel/1"})
	_ = resultInto[helloResult](t, h.response(1))
	h.send(2, "start", ports.BindingConfig{
		ChannelID: "chan-1",
		Config:    map[string]any{"chat_id": "42", "poll_timeout_seconds": 0},
	})
	_ = resultInto[struct{}](t, h.response(2))

	// An immediate empty result must be followed by a breather, not a hot loop.
	time.Sleep(250 * time.Millisecond)
	mu.Lock()
	got := calls
	mu.Unlock()
	if got != 1 {
		t.Fatalf("getUpdates calls after 250ms = %d, want 1 (no short-poll spin)", got)
	}

	h.send(3, "stop", nil)
	_ = resultInto[struct{}](t, h.response(3))
	if err := h.waitRun(2 * time.Second); err != nil {
		t.Fatalf("run returned %v", err)
	}
}
