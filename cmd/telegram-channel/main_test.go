package main

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"
)

type safeBuffer struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (s *safeBuffer) Write(p []byte) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.b.Write(p)
}

func (s *safeBuffer) String() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.b.String()
}

type rpcLine struct {
	raw map[string]json.RawMessage
}

// TestRunProcessForm drives the real entrypoint over NDJSON against a local
// fake Telegram vendor, proving the command's wire shape and clean exit.
func TestRunProcessForm(t *testing.T) {
	const token = "cmd-secret-token"
	sendSeen := make(chan struct{})
	var sendOnce sync.Once
	var updateOnce sync.Once
	var mu sync.Mutex
	var sendBodies []map[string]any

	fake := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !strings.HasPrefix(r.URL.Path, "/bot"+token+"/") {
			t.Errorf("vendor path = %s, want /bot<token>/...", r.URL.Path)
			http.NotFound(w, r)
			return
		}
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
			_, _ = io.WriteString(w, `{"ok":true,"result":[{"update_id":1,"message":{"message_id":3,"date":1700000000,"text":"hello from tg","chat":{"id":42,"type":"private"},"from":{"id":7,"username":"alice"}}}]}`)
		case strings.HasSuffix(r.URL.Path, "/sendMessage"):
			var body map[string]any
			if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
				t.Errorf("decode sendMessage: %v", err)
			}
			mu.Lock()
			sendBodies = append(sendBodies, body)
			mu.Unlock()
			w.Header().Set("Content-Type", "application/json")
			_, _ = io.WriteString(w, `{"ok":true,"result":{"message_id":9,"date":1700000001,"chat":{"id":42}}}`)
			sendOnce.Do(func() { close(sendSeen) })
		default:
			t.Errorf("unexpected vendor path: %s", r.URL.Path)
			http.NotFound(w, r)
		}
	}))
	defer fake.Close()

	t.Setenv("TELEGRAM_BOT_TOKEN", token)
	t.Setenv("TELEGRAM_API_BASE", fake.URL)

	inR, inW := io.Pipe()
	outR, outW := io.Pipe()
	var stderr safeBuffer
	var runMu sync.Mutex
	var runErr error
	runDone := make(chan struct{})
	go func() {
		err := run(context.Background(), inR, outW, &stderr)
		runMu.Lock()
		runErr = err
		runMu.Unlock()
		_ = outW.Close()
		close(runDone)
	}()
	t.Cleanup(func() {
		_ = inW.Close()
		select {
		case <-runDone:
		case <-time.After(5 * time.Second):
			t.Error("run did not exit")
		}
	})
	waitRun := func() error {
		select {
		case <-runDone:
			runMu.Lock()
			defer runMu.Unlock()
			return runErr
		case <-time.After(5 * time.Second):
			t.Fatal("run did not exit")
			return nil
		}
	}

	lines := make(chan rpcLine, 32)
	go func() {
		sc := bufio.NewScanner(outR)
		for sc.Scan() {
			var raw map[string]json.RawMessage
			if err := json.Unmarshal(sc.Bytes(), &raw); err != nil {
				continue
			}
			lines <- rpcLine{raw: raw}
		}
	}()

	send := func(id uint64, method string, params any) {
		req := map[string]any{"jsonrpc": "2.0", "id": id, "method": method}
		if params != nil {
			req["params"] = params
		}
		line, _ := json.Marshal(req)
		if _, err := inW.Write(append(line, '\n')); err != nil {
			t.Fatalf("write request: %v", err)
		}
	}
	waitResponse := func(id uint64) rpcLine {
		deadline := time.After(5 * time.Second)
		for {
			select {
			case m := <-lines:
				var got uint64
				if json.Unmarshal(m.raw["id"], &got) == nil && got == id {
					return m
				}
			case <-deadline:
				t.Fatalf("timeout waiting for response %d", id)
			}
		}
	}
	waitInbound := func() map[string]json.RawMessage {
		deadline := time.After(5 * time.Second)
		for {
			select {
			case m := <-lines:
				if _, ok := m.raw["method"]; ok {
					var params map[string]json.RawMessage
					if err := json.Unmarshal(m.raw["params"], &params); err != nil {
						t.Fatalf("decode inbound: %v", err)
					}
					return params
				}
			case <-deadline:
				t.Fatal("timeout waiting for inbound")
			}
		}
	}

	send(1, "hello", nil)
	if string(waitResponse(1).raw["result"]) == "" {
		t.Fatal("hello returned no result")
	}
	send(2, "start", map[string]any{
		"ChannelID": "tg-main",
		"Config":    map[string]any{"chat_id": "42", "poll_timeout_seconds": 0.05},
	})
	if got := string(waitResponse(2).raw["result"]); got != "{}" {
		t.Fatalf("start result = %s", got)
	}
	send(3, "send", map[string]any{
		"BindingRef": map[string]any{
			"BindingID": "b1",
			"ChannelID": "c1",
			"Target":    map[string]any{"chat_id": "42"},
		},
		"Kind": "message",
		"Text": "outbound",
	})
	if got := string(waitResponse(3).raw["result"]); !strings.Contains(got, `"status":"sent"`) {
		t.Fatalf("send result = %s", got)
	}

	in := waitInbound()
	var ref struct {
		BindingID string
		ChannelID string
	}
	if err := json.Unmarshal(in["BindingRef"], &ref); err != nil {
		t.Fatalf("decode inbound BindingRef: %v", err)
	}
	if ref.BindingID != "b1" || ref.ChannelID != "c1" {
		t.Fatalf("inbound ref = %+v, want b1/c1 from send", ref)
	}
	if got := string(in["Text"]); got != `"hello from tg"` {
		t.Fatalf("inbound text = %s", got)
	}

	send(4, "health", nil)
	if got := string(waitResponse(4).raw["result"]); !strings.Contains(got, `"healthy"`) {
		t.Fatalf("health result = %s", got)
	}
	send(5, "stop", nil)
	if got := string(waitResponse(5).raw["result"]); got != "{}" {
		t.Fatalf("stop result = %s", got)
	}
	if err := waitRun(); err != nil {
		t.Fatalf("run returned %v", err)
	}

	mu.Lock()
	bodies := append([]map[string]any(nil), sendBodies...)
	mu.Unlock()
	if len(bodies) != 1 || bodies[0]["text"] != "outbound" {
		t.Fatalf("sendMessage bodies = %+v", bodies)
	}
	if strings.Contains(stderr.String(), token) {
		t.Fatalf("token leaked to stderr: %s", stderr.String())
	}
}
