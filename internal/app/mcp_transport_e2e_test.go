package app_test

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	mcpadapter "acpprod/internal/mcp-adapter"
	mcptransport "acpprod/internal/mcp-transport"
)

// TestMCPStdioTransportRealWire drives the real 25-tool catalog over the MCP
// stdio wire (newline-delimited JSON-RPC), bridges a tool call to the live /v1
// API, and asserts the resource response. It is the end-to-end proof that the
// transport is wired, not just the adapter.
func TestMCPStdioTransportRealWire(t *testing.T) {
	t.Setenv("ACP_TEST_WEBHOOK", "mcp-test-secret")
	_, _, srv := startA3Runtime(t, filepath.Join(t.TempDir(), "mcp.db"), helperArgv("resume=1"), nil)
	sid := createSession(t, srv)
	who := callJSON(t, authReq(t, "GET", srv.URL+"/v1/whoami", nil), http.StatusOK)
	if who["workspace_id"] == "" {
		t.Fatalf("whoami=%v", who)
	}
	if scopes, _ := who["scopes"].([]any); len(scopes) == 0 {
		t.Fatalf("whoami has no scopes: %v", who)
	}

	spec, err := os.ReadFile("../../contracts/openapi.yaml")
	if err != nil {
		t.Fatalf("read spec: %v", err)
	}
	tools, err := mcpadapter.ToolsFromSpec(spec)
	if err != nil {
		t.Fatalf("ToolsFromSpec: %v", err)
	}
	if len(tools) != 25 {
		t.Fatalf("tools=%d want 25", len(tools))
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
		`{"jsonrpc":"2.0","id":8,"method":"tools/call","params":{"name":"acp_webhook_endpoint_create","arguments":{"secret_ref":"env:ACP_TEST_WEBHOOK"}}}`,
		`{"jsonrpc":"2.0","id":9,"method":"tools/call","params":{"name":"acp_whoami","arguments":{}}}`,
	}, "\n") + "\n"
	var out bytes.Buffer
	if err := server.Serve(context.Background(), strings.NewReader(in), &out); err != nil {
		t.Fatalf("serve: %v", err)
	}
	lines := strings.Split(strings.TrimSpace(out.String()), "\n")
	if len(lines) != 9 {
		t.Fatalf("responses=%d want 9: %s", len(lines), out.String())
	}

	list := decodeLine(t, lines[1])
	descs := list["result"].(map[string]any)["tools"].([]any)
	if len(descs) != 25 {
		t.Fatalf("tools/list=%d want 25", len(descs))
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
	whoCall := decodeLine(t, lines[8])
	wres := whoCall["result"].(map[string]any)
	if wres["isError"] != false {
		t.Fatalf("acp_whoami isError=true: %v", wres)
	}
	wtext, _ := wres["content"].([]any)[0].(map[string]any)["text"].(string)
	if !strings.Contains(wtext, "workspace_id") {
		t.Fatalf("acp_whoami response=%s", wtext)
	}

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

	// Every bridged /v1 call carries X-ACP-Surface: mcp, so audit rows are
	// attributable to the MCP surface rather than the generic HTTP surface.
	if !waitCond(t, 3*time.Second, func() bool {
		body := callJSON(t, authReq(t, "GET", srv.URL+"/v1/audit?limit=200", nil), http.StatusOK)
		rows, _ := body["data"].([]any)
		for _, raw := range rows {
			row, _ := raw.(map[string]any)
			if row["surface"] == "mcp" {
				return true
			}
		}
		return false
	}) {
		t.Fatal("audit has no surface=mcp row from the MCP bridge")
	}
}

func TestMCPHTTPTransportRealWire(t *testing.T) {
	_, _, srv := startA3Runtime(t, filepath.Join(t.TempDir(), "mcp-http.db"), helperArgv("resume=1"), nil)
	sid := createSession(t, srv)
	spec, err := os.ReadFile("../../contracts/openapi.yaml")
	if err != nil {
		t.Fatalf("read spec: %v", err)
	}
	tools, err := mcpadapter.ToolsFromSpec(spec)
	if err != nil {
		t.Fatalf("ToolsFromSpec: %v", err)
	}
	ms := mcptransport.NewServer(tools, mcptransport.NewBridge(srv.URL, apiToken, tools))
	hs := httptest.NewServer(mcptransport.NewHTTPHandler(ms, apiToken))
	defer hs.Close()

	post := func(body string) (*http.Response, map[string]any) {
		req, _ := http.NewRequest(http.MethodPost, hs.URL+"/mcp", strings.NewReader(body))
		req.Header.Set("Authorization", "Bearer "+apiToken)
		req.Header.Set("Content-Type", "application/json")
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatalf("http post: %v", err)
		}
		defer resp.Body.Close()
		var out map[string]any
		_ = json.NewDecoder(resp.Body).Decode(&out)
		return resp, out
	}

	resp, init := post(`{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-06-18"}}`)
	if resp.StatusCode != http.StatusOK || resp.Header.Get("Mcp-Session-Id") == "" {
		t.Fatalf("initialize status=%d headers=%v", resp.StatusCode, resp.Header)
	}
	if init["result"].(map[string]any)["protocolVersion"] != "2025-06-18" {
		t.Fatalf("initialize=%v", init)
	}
	_, call := post(`{"jsonrpc":"2.0","id":2,"method":"tools/call","params":{"name":"acp_session_get","arguments":{"session_id":"` + sid + `"}}}`)
	res, _ := call["result"].(map[string]any)
	if res["isError"] != false {
		t.Fatalf("http tool call failed: %v", call)
	}
	text, _ := res["content"].([]any)[0].(map[string]any)["text"].(string)
	if !strings.Contains(text, sid) {
		t.Fatalf("http session_get does not contain %s: %s", sid, text)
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
