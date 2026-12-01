package supervisor

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"net"
	"strings"
	"testing"
	"time"
)

// A2: inbound fs/*, terminal/* and auth requests from the agent are rejected
// with JSON-RPC -32601 — the client advertises none of those capabilities.
func TestRPCInboundMethodsRejected(t *testing.T) {
	client, peer := net.Pipe()
	defer client.Close()
	defer peer.Close()

	conn := newRPCConn(client, client, nil)
	conn.start()
	defer conn.Close()

	br := bufio.NewReader(peer)
	for i, method := range []string{
		"fs/read_text_file",
		"fs/write_text_file",
		"terminal/create",
		"authenticate",
		"auth/login",
	} {
		_ = peer.SetDeadline(time.Now().Add(2 * time.Second))
		req := fmt.Sprintf(`{"jsonrpc":"2.0","id":%d,"method":%q,"params":{}}`, i+1, method)
		if _, err := peer.Write([]byte(req + "\n")); err != nil {
			t.Fatalf("%s: write: %v", method, err)
		}
		line, err := br.ReadBytes('\n')
		if err != nil {
			t.Fatalf("%s: read: %v", method, err)
		}
		var resp rpcMessage
		if err := json.Unmarshal(line, &resp); err != nil {
			t.Fatalf("%s: unmarshal: %v", method, err)
		}
		if resp.Error == nil || resp.Error.Code != -32601 {
			t.Fatalf("%s: want -32601, got %+v", method, resp.Error)
		}
	}
}

// A1: notifications are demultiplexed away from responses.
func TestRPCNotificationCallback(t *testing.T) {
	client, peer := net.Pipe()
	defer client.Close()
	defer peer.Close()

	got := make(chan string, 1)
	conn := newRPCConn(client, client, func(method string, _ json.RawMessage) { got <- method })
	conn.start()
	defer conn.Close()

	_ = peer.SetDeadline(time.Now().Add(2 * time.Second))
	note := `{"jsonrpc":"2.0","method":"session/update","params":{"x":1}}`
	if _, err := peer.Write([]byte(note + "\n")); err != nil {
		t.Fatalf("write: %v", err)
	}
	select {
	case m := <-got:
		if m != "session/update" {
			t.Fatalf("notification method=%q", m)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("notification not delivered")
	}
}

// A1: a very large notification frame does not crash the reader and the
// connection stays usable afterwards.
func TestRPCLargeNotification(t *testing.T) {
	client, peer := net.Pipe()
	defer client.Close()
	defer peer.Close()

	got := make(chan struct{}, 1)
	conn := newRPCConn(client, client, func(method string, params json.RawMessage) {
		if method == "session/update" && len(params) > 512<<10 {
			got <- struct{}{}
		}
	})
	conn.start()
	defer conn.Close()

	big := strings.Repeat("x", 1<<20) // 1 MiB
	frame := `{"jsonrpc":"2.0","method":"session/update","params":{"text":"` + big + `"}}` + "\n"
	go func() { _, _ = peer.Write([]byte(frame)) }()

	select {
	case <-got:
	case <-time.After(3 * time.Second):
		t.Fatal("large notification not delivered")
	}
	// Stream still healthy: a subsequent Call round-trips.
	go func() {
		br := bufio.NewReader(peer)
		line, err := br.ReadBytes('\n')
		if err != nil {
			return
		}
		var req rpcMessage
		_ = json.Unmarshal(line, &req)
		_, _ = peer.Write([]byte(fmt.Sprintf(`{"jsonrpc":"2.0","id":%s,"result":{}}`, string(req.ID)) + "\n"))
	}()
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	if err := conn.Call(ctx, "initialize", map[string]any{}, nil); err != nil {
		t.Fatalf("call after large frame: %v", err)
	}
}

// A1: request/response round-trip and EOF handling.
func TestRPCCallRoundTripAndEOF(t *testing.T) {
	client, peer := net.Pipe()
	defer client.Close()

	conn := newRPCConn(client, client, nil)
	conn.start()

	go func() {
		br := bufio.NewReader(peer)
		line, err := br.ReadBytes('\n')
		if err != nil {
			return
		}
		var req rpcMessage
		_ = json.Unmarshal(line, &req)
		resp := fmt.Sprintf(`{"jsonrpc":"2.0","id":%s,"result":{"ok":true}}`, string(req.ID))
		_, _ = peer.Write([]byte(resp + "\n"))
	}()

	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	var out struct {
		OK bool `json:"ok"`
	}
	if err := conn.Call(ctx, "initialize", map[string]any{}, &out); err != nil {
		t.Fatalf("call: %v", err)
	}
	if !out.OK {
		t.Fatal("result not decoded")
	}

	peer.Close()
	select {
	case <-conn.Done():
	case <-time.After(2 * time.Second):
		t.Fatal("conn.Done not closed on EOF")
	}
}
