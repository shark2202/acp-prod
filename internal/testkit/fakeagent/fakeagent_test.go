package fakeagent

import (
	"context"
	"errors"
	"net"
	"strings"
	"testing"
	"time"
)

// A0-5: the fake agent completes one initialize → session/new → prompt
// round-trip, and unsupported methods (fs/*, unknown) reply JSON-RPC -32601.
func TestA05RoundTrip(t *testing.T) {
	srv := New()
	clientSide, serverSide := net.Pipe()
	deadline := time.Now().Add(5 * time.Second)
	_ = clientSide.SetDeadline(deadline)
	_ = serverSide.SetDeadline(deadline)

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	go func() { _ = srv.Serve(ctx, serverSide, serverSide) }()

	c := Dial(clientSide)
	defer c.Close()

	// 1. initialize
	var init struct {
		ProtocolVersion int `json:"protocolVersion"`
	}
	if err := c.Call(ctx, "initialize", map[string]any{
		"protocolVersion":    1,
		"clientCapabilities": map[string]any{},
	}, &init); err != nil {
		t.Fatalf("initialize: %v", err)
	}
	if init.ProtocolVersion != 1 {
		t.Fatalf("protocolVersion=%d want 1", init.ProtocolVersion)
	}

	// 2. session/new
	var ns struct {
		SessionID string `json:"sessionId"`
	}
	if err := c.Call(ctx, "session/new", map[string]any{"cwd": "/tmp", "mcpServers": []any{}}, &ns); err != nil {
		t.Fatalf("session/new: %v", err)
	}
	if !strings.HasPrefix(ns.SessionID, "sess_fake_") {
		t.Fatalf("sessionId=%q want sess_fake_*", ns.SessionID)
	}

	// 3. session/prompt
	var pr struct {
		StopReason string `json:"stopReason"`
	}
	if err := c.Call(ctx, "session/prompt", map[string]any{
		"sessionId": ns.SessionID,
		"prompt":    []map[string]any{{"type": "text", "text": "hello"}},
	}, &pr); err != nil {
		t.Fatalf("session/prompt: %v", err)
	}
	if pr.StopReason != "end_turn" {
		t.Fatalf("stopReason=%q want end_turn", pr.StopReason)
	}

	// 4. fs/* must be unsupported (-32601) per FR-S9.
	var ignored map[string]any
	err := c.Call(ctx, "fs/read_text_file", map[string]any{"path": "/etc/passwd"}, &ignored)
	var rpcErr *RPCError
	if !errors.As(err, &rpcErr) || rpcErr.Code != -32601 {
		t.Fatalf("fs/read_text_file: want -32601, got %v", err)
	}

	// 5. unknown method also -32601.
	err = c.Call(ctx, "bogus/method", map[string]any{}, &ignored)
	if !errors.As(err, &rpcErr) || rpcErr.Code != -32601 {
		t.Fatalf("bogus/method: want -32601, got %v", err)
	}
}

// FR-S7: the fake agent can model a v2 Preview peer and forward-compatibility
// fields the client must ignore.
func TestProtocolVersionSelectionAndUnknownFields(t *testing.T) {
	srv := New()
	srv.ProtocolVersion = 2
	srv.InitializeUnknownFields = true
	clientSide, serverSide := net.Pipe()
	deadline := time.Now().Add(5 * time.Second)
	_ = clientSide.SetDeadline(deadline)
	_ = serverSide.SetDeadline(deadline)

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	go func() { _ = srv.Serve(ctx, serverSide, serverSide) }()

	c := Dial(clientSide)
	defer c.Close()

	var init struct {
		ProtocolVersion int            `json:"protocolVersion"`
		Meta            map[string]any `json:"_meta"`
		AgentCaps       map[string]any `json:"agentCapabilities"`
	}
	if err := c.Call(ctx, "initialize", map[string]any{
		"protocolVersion":    2,
		"clientCapabilities": map[string]any{},
	}, &init); err != nil {
		t.Fatalf("initialize: %v", err)
	}
	if init.ProtocolVersion != 2 {
		t.Fatalf("protocolVersion=%d want 2", init.ProtocolVersion)
	}
	if init.Meta["vendor"] != "fake-agent" {
		t.Fatalf("_meta not emitted: %v", init.Meta)
	}
	if _, ok := init.AgentCaps["futureCapability"]; !ok {
		t.Fatalf("futureCapability not emitted: %v", init.AgentCaps)
	}
}

// W-ACP-MCP regression: real opcteam rejects session/new without an mcpServers
// array with -32602, so the fake must too. This guards the client in
// internal/supervisor/supervisor.go from silently dropping the field again.
func TestSessionNewRequiresMcpServers(t *testing.T) {
	srv := New()
	clientSide, serverSide := net.Pipe()
	deadline := time.Now().Add(5 * time.Second)
	_ = clientSide.SetDeadline(deadline)
	_ = serverSide.SetDeadline(deadline)

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	go func() { _ = srv.Serve(ctx, serverSide, serverSide) }()

	c := Dial(clientSide)
	defer c.Close()

	var out map[string]any
	err := c.Call(ctx, "session/new", map[string]any{"cwd": "/tmp"}, &out)
	var rpcErr *RPCError
	if !errors.As(err, &rpcErr) || rpcErr.Code != -32602 {
		t.Fatalf("session/new without mcpServers: want -32602, got %v", err)
	}
}
