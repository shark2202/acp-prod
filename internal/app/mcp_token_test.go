package app_test

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"acpprod/internal/app"
)

func mcpBearerReq(t *testing.T, method, url, token string, body any) *http.Request {
	t.Helper()
	var rdr io.Reader
	if body != nil {
		raw, err := json.Marshal(body)
		if err != nil {
			t.Fatalf("marshal: %v", err)
		}
		rdr = bytes.NewReader(raw)
	}
	req, err := http.NewRequest(method, url, rdr)
	if err != nil {
		t.Fatalf("request: %v", err)
	}
	req.Header.Set("Authorization", "Bearer "+token)
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	return req
}

func doRaw(t *testing.T, req *http.Request) (int, []byte) {
	t.Helper()
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("%s %s: %v", req.Method, req.URL, err)
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(resp.Body)
	return resp.StatusCode, raw
}

func decodeBody(t *testing.T, raw []byte) map[string]any {
	t.Helper()
	var out map[string]any
	if err := json.Unmarshal(raw, &out); err != nil {
		t.Fatalf("decode %q: %v", raw, err)
	}
	return out
}

func TestMCPTokenLifecycleAndDynamicAuth(t *testing.T) {
	_, rt, srv := startRuntime(t, filepath.Join(t.TempDir(), "acp.db"), helperArgv())
	sid := createSession(t, srv)

	created := callJSON(t, authReq(t, "POST", srv.URL+"/v1/mcp-tokens", map[string]any{
		"session_id": sid,
		"scope":      "self",
	}), http.StatusCreated)
	id, _ := created["id"].(string)
	token, _ := created["token"].(string)
	prefix, _ := created["prefix"].(string)
	if id == "" || token == "" || prefix == "" {
		t.Fatalf("create response missing id/token/prefix: %v", created)
	}
	if !strings.HasPrefix(token, "mcp_") || token[:12] != prefix {
		t.Fatalf("token=%q prefix=%q", token, prefix)
	}
	if created["scope"] != "mcp:self" {
		t.Fatalf("scope=%v", created["scope"])
	}

	// The dynamic token authenticates as the bound session with preset scopes.
	who := callJSON(t, mcpBearerReq(t, "GET", srv.URL+"/v1/whoami", token, nil), http.StatusOK)
	if who["kind"] != "mcp_token" || who["session_id"] != sid {
		t.Fatalf("whoami = %v", who)
	}
	for _, want := range []string{"mcp:self", "sessions:read", "triggers:write"} {
		if !stringSliceContains(who["scopes"], want) {
			t.Fatalf("whoami scopes missing %q: %v", want, who["scopes"])
		}
	}

	// A real API call, not only introspection.
	callJSON(t, mcpBearerReq(t, "GET", srv.URL+"/v1/sessions/"+sid, token, nil), http.StatusOK)

	// Session binding: another session in the same environment is not found,
	// and a self token cannot reach operator-only sender creation.
	otherSid := createSession(t, srv)
	callJSON(t, mcpBearerReq(t, "GET", srv.URL+"/v1/sessions/"+otherSid, token, nil), http.StatusNotFound)
	callJSON(t, mcpBearerReq(t, "POST", srv.URL+"/v1/senders", token, map[string]any{"name": "x"}), http.StatusForbidden)
	ownList := callJSON(t, mcpBearerReq(t, "GET", srv.URL+"/v1/sessions", token, nil), http.StatusOK)
	ownData, _ := ownList["data"].([]any)
	if len(ownData) != 1 {
		t.Fatalf("self session list must contain only its own session: %v", ownList["data"])
	}
	if first, _ := ownData[0].(map[string]any); first["id"] != sid {
		t.Fatalf("self session list returned %v want %s", first["id"], sid)
	}

	// List is admin-only and never returns plaintext or the hash column.
	status, raw := doRaw(t, authReq(t, "GET", srv.URL+"/v1/mcp-tokens", nil))
	if status != http.StatusOK {
		t.Fatalf("list status=%d body=%s", status, raw)
	}
	if bytes.Contains(raw, []byte(token)) {
		t.Fatalf("list leaked plaintext token: %s", raw)
	}
	if bytes.Contains(raw, []byte("token_hash")) || bytes.Contains(raw, []byte("hash")) {
		t.Fatalf("list leaked hash field: %s", raw)
	}
	list := decodeBody(t, raw)
	data, _ := list["data"].([]any)
	if len(data) != 1 {
		t.Fatalf("list data = %v", list["data"])
	}
	item, _ := data[0].(map[string]any)
	if item["prefix"] != prefix || item["id"] != id {
		t.Fatalf("list item = %v", item)
	}
	if _, ok := item["token"]; ok {
		t.Fatalf("list item has token field: %v", item)
	}

	// The token cannot manage tokens and cannot change supervision policy.
	callJSON(t, mcpBearerReq(t, "GET", srv.URL+"/v1/mcp-tokens", token, nil), http.StatusForbidden)
	callJSON(t, mcpBearerReq(t, "DELETE", srv.URL+"/v1/mcp-tokens/"+id, token, nil), http.StatusForbidden)
	callJSON(t, mcpBearerReq(t, "PUT", srv.URL+"/v1/sessions/"+sid+"/supervision", token,
		map[string]any{"enabled": false}), http.StatusForbidden)

	// mcp:self may still declare its own session complete (audited as agent).
	callJSON(t, mcpBearerReq(t, "POST", srv.URL+"/v1/sessions/"+sid+"/complete", token, nil), http.StatusOK)

	// Revocation is immediate: the very next request is 401.
	callJSON(t, authReq(t, "DELETE", srv.URL+"/v1/mcp-tokens/"+id, nil), http.StatusNoContent)
	status, raw = doRaw(t, mcpBearerReq(t, "GET", srv.URL+"/v1/whoami", token, nil))
	if status != http.StatusUnauthorized {
		t.Fatalf("revoked token status=%d body=%s", status, raw)
	}

	// The static server key is unaffected, and the revoked row stays visible.
	callJSON(t, authReq(t, "GET", srv.URL+"/v1/whoami", nil), http.StatusOK)
	_, raw = doRaw(t, authReq(t, "GET", srv.URL+"/v1/mcp-tokens", nil))
	list = decodeBody(t, raw)
	data, _ = list["data"].([]any)
	if len(data) != 1 {
		t.Fatalf("revoked list data = %v", list["data"])
	}
	item, _ = data[0].(map[string]any)
	if item["revoked_at"] == nil {
		t.Fatalf("revoked_at missing: %v", item)
	}

	// The hash is what reached the store, never the plaintext.
	var storedHash string
	if err := rt.DB.QueryRowContext(context.Background(),
		`SELECT token_hash FROM mcp_token WHERE id = ?`, id).Scan(&storedHash); err != nil {
		t.Fatalf("read hash: %v", err)
	}
	if storedHash == token || storedHash == "" {
		t.Fatalf("stored hash=%q", storedHash)
	}
}

func TestMCPTokenExpiryValidationAndCrossEnv(t *testing.T) {
	access, rt, srv := startMCPRuntimeWithKeys(t, filepath.Join(t.TempDir(), "acp.db"))
	_ = access
	sid := createSession(t, srv)

	// Missing/invalid fields are 422, never a token.
	for _, body := range []map[string]any{
		{"scope": "self"},
		{"session_id": "sess_missing", "scope": "self"},
		{"session_id": sid, "scope": "root"},
		{"session_id": sid, "scope": "self", "expires_at": "2020-01-01T00:00:00Z"},
		{"session_id": sid, "scope": "self", "expires_at": "not-a-time"},
	} {
		callJSON(t, authReq(t, "POST", srv.URL+"/v1/mcp-tokens", body), http.StatusUnprocessableEntity)
	}

	created := callJSON(t, authReq(t, "POST", srv.URL+"/v1/mcp-tokens", map[string]any{
		"session_id": sid,
		"scope":      "admin",
	}), http.StatusCreated)
	id, _ := created["id"].(string)
	token, _ := created["token"].(string)
	if created["scope"] != "mcp:admin" {
		t.Fatalf("scope=%v", created["scope"])
	}

	// An expired stored row fails closed even though the token was once valid.
	callJSON(t, mcpBearerReq(t, "GET", srv.URL+"/v1/whoami", token, nil), http.StatusOK)
	past := time.Now().Add(-time.Hour).UTC().Format(time.RFC3339)
	if _, err := rt.DB.ExecContext(context.Background(),
		`UPDATE mcp_token SET expires_at = ? WHERE id = ?`, past, id); err != nil {
		t.Fatalf("expire token: %v", err)
	}
	callJSON(t, mcpBearerReq(t, "GET", srv.URL+"/v1/whoami", token, nil), http.StatusUnauthorized)

	// A token id outside the caller's environment is 404, and the list is empty.
	callJSON(t, authReqAs(t, "DELETE", srv.URL+"/v1/mcp-tokens/"+id, nil, "prod-token"), http.StatusNotFound)
	other := callJSON(t, authReqAs(t, "GET", srv.URL+"/v1/mcp-tokens", nil, "prod-token"), http.StatusOK)
	if data, _ := other["data"].([]any); len(data) != 0 {
		t.Fatalf("cross-env list leaked data: %v", other["data"])
	}
	callJSON(t, authReq(t, "DELETE", srv.URL+"/v1/mcp-tokens/mcptok_missing", nil), http.StatusNotFound)
}

func startMCPRuntimeWithKeys(t *testing.T, dbPath string) (*app.Access, *app.Runtime, *httptest.Server) {
	t.Helper()
	access, err := app.NewAccess(app.AccessConfig{
		ObjectRoot:    t.TempDir(),
		APIBaseURL:    "http://127.0.0.1",
		Token:         apiToken,
		WorkspaceID:   "default",
		EnvironmentID: "dev",
		Scopes:        []string{"admin:*"},
		Keys: []app.AccessKey{{
			Token: "prod-token", WorkspaceID: "default", EnvironmentID: "prod",
			Scopes: []string{"admin:*"},
		}},
		LogWriter: io.Discard,
	})
	if err != nil {
		t.Fatalf("NewAccess: %v", err)
	}
	rt, err := app.NewRuntime(context.Background(), app.RuntimeConfig{
		DBPath:    dbPath,
		AgentKey:  "fake",
		AgentArgv: helperArgv(),
	})
	if err != nil {
		t.Fatalf("NewRuntime: %v", err)
	}
	// Main's composition path: HandlerWith(rt) must wire the dynamic token store
	// without a prior AttachRuntime call.
	handler := access.HandlerWith(rt)
	if _, err := access.Health.Check(context.Background()); err != nil {
		t.Fatalf("health check: %v", err)
	}
	srv := httptest.NewServer(handler)
	t.Cleanup(func() {
		srv.Close()
		rt.Close()
		access.Close()
	})
	return access, rt, srv
}

func authReqAs(t *testing.T, method, url string, body any, token string) *http.Request {
	t.Helper()
	return mcpBearerReq(t, method, url, token, body)
}

func stringSliceContains(v any, want string) bool {
	items, _ := v.([]any)
	for _, it := range items {
		if s, _ := it.(string); s == want {
			return true
		}
	}
	return false
}
