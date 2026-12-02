package app_test

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	mcpadapter "acpprod/internal/mcp-adapter"
	mcptransport "acpprod/internal/mcp-transport"
)

// TestMCPStdioTransportRealWire drives the real 24-tool catalog over the MCP
// stdio wire (newline-delimited JSON-RPC), bridges a tool call to the live /v1
// API, and asserts the resource response. It is the end-to-end proof that the
// transport is wired, not just the adapter.
func TestMCPStdioTransportRealWire(t *testing.T) {
	_, _, srv := startA3Runtime(t, filepath.Join(t.TempDir(), "mcp.db"), helperArgv("resume=1"), nil)
	sid := createSession(t, srv)

	spec, err := os.ReadFile("../../contracts/openapi.yaml")
	if err != nil {
		t.Fatalf("read spec: %v", err)
	}
	tools, err := mcpadapter.ToolsFromSpec(spec)
	if err != nil {
		t.Fatalf("ToolsFromSpec: %v", err)
	}
	if len(tools) != 24 {
		t.Fatalf("tools=%d want 24", len(tools))
	}
	server := mcptransport.NewServer(tools, mcptransport.NewBridge(srv.URL, apiToken, tools))

	in := strings.Join([]string{
		`{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-06-18","capabilities":{},"clientInfo":{"name":"e2e","version":"1"}}}`,
		`{"jsonrpc":"2.0","method":"notifications/initialized"}`,
		`{"jsonrpc":"2.0","id":2,"method":"tools/list"}`,
		`{"jsonrpc":"2.0","id":3,"method":"tools/call","params":{"name":"acp_session_get","arguments":{"session_id":"` + sid + `"}}}`,
		`{"jsonrpc":"2.0","id":4,"method":"tools/call","params":{"name":"acp_session_get","arguments":{"session_id":"sess_missing"}}}`,
		`{"jsonrpc":"2.0","id":5,"method":"tools/call","params":{"name":"acp_session_list","arguments":{"limit":10}}}`,
		`{"jsonrpc":"2.0","id":6,"method":"tools/call","params":{"name":"acp_message_send","arguments":{"kind":"webhook","sender_id":"sen_missing","target":{"payload":{}}}}}`,
		`{"jsonrpc":"2.0","id":7,"method":"tools/call","params":{"name":"acp_channel_binding_create","arguments":{"channel_id":"chn_missing","session_id":"` + sid + `","target":"x"}}}`,
	}, "\n") + "\n"
	var out bytes.Buffer
	if err := server.Serve(context.Background(), strings.NewReader(in), &out); err != nil {
		t.Fatalf("serve: %v", err)
	}
	lines := strings.Split(strings.TrimSpace(out.String()), "\n")
	if len(lines) != 7 {
		t.Fatalf("responses=%d want 7: %s", len(lines), out.String())
	}

	list := decodeLine(t, lines[1])
	descs := list["result"].(map[string]any)["tools"].([]any)
	if len(descs) != 24 {
		t.Fatalf("tools/list=%d want 24", len(descs))
	}

	call := decodeLine(t, lines[2])
	res := call["result"].(map[string]any)
	if res["isError"] != false {
		t.Fatalf("tool call isError=true: %v", res)
	}
	text, _ := res["content"].([]any)[0].(map[string]any)["text"].(string)
	if !strings.Contains(text, sid) {
		t.Fatalf("session_get response does not contain %s: %s", sid, text)
	}

	missing := decodeLine(t, lines[3])
	mres := missing["result"].(map[string]any)
	if mres["isError"] != true {
		t.Fatalf("missing session isError=%v want true", mres["isError"])
	}
	mtext, _ := mres["content"].([]any)[0].(map[string]any)["text"].(string)
	if !strings.Contains(mtext, "not_found") {
		t.Fatalf("missing session error=%s want not_found", mtext)
	}

	listCall := decodeLine(t, lines[4])
	lres := listCall["result"].(map[string]any)
	if lres["isError"] != false {
		t.Fatalf("session list isError=true: %v", lres)
	}
	ltext, _ := lres["content"].([]any)[0].(map[string]any)["text"].(string)
	if !strings.Contains(ltext, sid) {
		t.Fatalf("session list does not contain %s: %s", sid, ltext)
	}

	// The two routes that were previously missing must be handled by the API,
	// not by the mux's 404. A service-level not_found/validation/unsupported is
	// fine; "http_404 Not Found" would mean the route is still absent.
	for _, idx := range []int{5, 6} {
		resp := decodeLine(t, lines[idx])
		r := resp["result"].(map[string]any)
		if r["isError"] != true {
			t.Fatalf("call %d isError=%v want true (missing resource)", idx, r["isError"])
		}
		text, _ := r["content"].([]any)[0].(map[string]any)["text"].(string)
		if strings.Contains(text, "http_404") {
			t.Fatalf("call %d hit the mux 404, route missing: %s", idx, text)
		}
	}
}

func decodeLine(t *testing.T, line string) map[string]any {
	t.Helper()
	var m map[string]any
	if err := json.Unmarshal([]byte(line), &m); err != nil {
		t.Fatalf("decode %q: %v", line, err)
	}
	return m
}
