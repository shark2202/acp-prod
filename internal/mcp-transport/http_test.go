package mcptransport

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	mcpadapter "acpprod/internal/mcp-adapter"
)

type httpCaller struct{}

func (httpCaller) Call(ctx context.Context, tool string, args map[string]any) ([]byte, bool, error) {
	return []byte(`{"tool":"` + tool + `"}`), false, nil
}

func postMCP(t *testing.T, url, token, session, body string) (*http.Response, map[string]any) {
	t.Helper()
	req, err := http.NewRequest(http.MethodPost, url+"/mcp", strings.NewReader(body))
	if err != nil {
		t.Fatalf("request: %v", err)
	}
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("Content-Type", "application/json")
	if session != "" {
		req.Header.Set("Mcp-Session-Id", session)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("post: %v", err)
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(resp.Body)
	var out map[string]any
	if len(raw) > 0 {
		_ = json.Unmarshal(raw, &out)
	}
	return resp, out
}

// TestHTTPTransportAndScopeFiltering covers the P4 HTTP transport: initialize,
// session id, scope-filtered tools/list, hidden tools/call, notifications, bad
// auth, SSE GET, DELETE, and batch rejection.
func TestHTTPTransportAndScopeFiltering(t *testing.T) {
	tools := []mcpadapter.Tool{
		{Name: "self_tool", Scope: "mcp:self", Path: "/v1/self"},
		{Name: "operator_tool", Scope: "mcp:operator", Path: "/v1/op"},
		{Name: "admin_tool", Scope: "mcp:admin", Path: "/v1/admin"},
	}
	srv := NewServer(tools, httpCaller{})
	srv.Scopes = []string{"mcp:operator"}
	hs := httptest.NewServer(NewHTTPHandler(srv, "tok"))
	defer hs.Close()

	resp, init := postMCP(t, hs.URL, "tok", "",
		`{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-06-18"}}`)
	if resp.StatusCode != http.StatusOK || resp.Header.Get("Mcp-Session-Id") == "" {
		t.Fatalf("initialize status=%d headers=%v", resp.StatusCode, resp.Header)
	}
	result, _ := init["result"].(map[string]any)
	if result["protocolVersion"] != "2025-06-18" {
		t.Fatalf("initialize=%v", init)
	}
	sid := resp.Header.Get("Mcp-Session-Id")

	_, list := postMCP(t, hs.URL, "tok", sid, `{"jsonrpc":"2.0","id":2,"method":"tools/list"}`)
	toolsOut, _ := list["result"].(map[string]any)["tools"].([]any)
	names := map[string]bool{}
	for _, raw := range toolsOut {
		m, _ := raw.(map[string]any)
		names[m["name"].(string)] = true
	}
	if !names["self_tool"] || !names["operator_tool"] || names["admin_tool"] {
		t.Fatalf("tools/list=%v", names)
	}

	_, ok := postMCP(t, hs.URL, "tok", sid, `{"jsonrpc":"2.0","id":3,"method":"tools/call","params":{"name":"operator_tool","arguments":{}}}`)
	if _, ok := ok["result"]; !ok {
		t.Fatalf("allowed call=%v", ok)
	}
	_, denied := postMCP(t, hs.URL, "tok", sid, `{"jsonrpc":"2.0","id":4,"method":"tools/call","params":{"name":"admin_tool","arguments":{}}}`)
	errObj, _ := denied["error"].(map[string]any)
	if errObj["code"] != float64(-32601) {
		t.Fatalf("hidden call=%v", denied)
	}

	resp, _ = postMCP(t, hs.URL, "tok", sid, `{"jsonrpc":"2.0","method":"notifications/initialized"}`)
	if resp.StatusCode != http.StatusAccepted {
		t.Fatalf("notification status=%d", resp.StatusCode)
	}
	resp, _ = postMCP(t, hs.URL, "bad", sid, `{"jsonrpc":"2.0","id":5,"method":"ping"}`)
	if resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("bad token status=%d", resp.StatusCode)
	}
	resp, _ = postMCP(t, hs.URL, "tok", sid, `[{"jsonrpc":"2.0","id":6,"method":"ping"}]`)
	if resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("batch status=%d", resp.StatusCode)
	}

	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	req, _ := http.NewRequestWithContext(ctx, http.MethodGet, hs.URL+"/mcp", nil)
	req.Header.Set("Authorization", "Bearer tok")
	stream, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("sse: %v", err)
	}
	buf := make([]byte, 16)
	_, _ = stream.Body.Read(buf)
	stream.Body.Close()
	if !bytes.Contains(buf, []byte("keepalive")) {
		t.Fatalf("sse first bytes=%q", buf)
	}

	req, _ = http.NewRequest(http.MethodDelete, hs.URL+"/mcp", nil)
	req.Header.Set("Authorization", "Bearer tok")
	del, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("delete: %v", err)
	}
	del.Body.Close()
	if del.StatusCode != http.StatusNoContent {
		t.Fatalf("delete status=%d", del.StatusCode)
	}
}
