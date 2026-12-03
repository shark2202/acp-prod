package app_test

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"acpprod/internal/app"
	authn "acpprod/internal/authn-authz"
	"acpprod/internal/ports"
)

// injectedSessionNew mirrors the ACP session/new params the fake agent
// captured. Only the injected list is decoded; any extra fields are ignored.
type injectedSessionNew struct {
	McpServers []struct {
		Name    string   `json:"name"`
		Command string   `json:"command"`
		Args    []string `json:"args"`
		Env     []struct {
			Name  string `json:"name"`
			Value string `json:"value"`
		} `json:"env"`
	} `json:"mcpServers"`
}

func readInjectedSessionNew(t *testing.T, path string) injectedSessionNew {
	t.Helper()
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read captured session/new: %v", err)
	}
	var out injectedSessionNew
	line := strings.SplitN(strings.TrimSpace(string(raw)), "\n", 2)[0]
	if err := json.Unmarshal([]byte(line), &out); err != nil {
		t.Fatalf("decode captured session/new %q: %v", line, err)
	}
	return out
}

// startMCPInjectRuntime wires the real Access+Runtime with MCP injection
// enabled, the shared fake-agent helper, and a capture path for session/new.
func startMCPInjectRuntime(t *testing.T, dbPath string, argv []string) (*app.Access, *app.Runtime, *httptest.Server) {
	t.Helper()
	access, err := app.NewAccess(app.AccessConfig{
		ObjectRoot:    t.TempDir(),
		APIBaseURL:    "http://127.0.0.1",
		Token:         apiToken,
		WorkspaceID:   "default",
		EnvironmentID: "dev",
		Scopes:        []string{"admin:*"},
		LogWriter:     io.Discard,
	})
	if err != nil {
		t.Fatalf("NewAccess: %v", err)
	}
	rt, err := app.NewRuntime(context.Background(), app.RuntimeConfig{
		DBPath:      dbPath,
		AgentKey:    "fake",
		AgentArgv:   argv,
		MCPCommand:  "acp-mcp",
		MCPAPIURL:   "http://127.0.0.1:4321",
		MCPTokenTTL: 2 * time.Hour,
	})
	if err != nil {
		t.Fatalf("NewRuntime: %v", err)
	}
	access.AttachRuntime(rt)
	if _, err := access.Health.Check(context.Background()); err != nil {
		t.Fatalf("health check: %v", err)
	}
	srv := httptest.NewServer(access.Handler())
	t.Cleanup(func() {
		srv.Close()
		rt.Close()
		access.Close()
	})
	return access, rt, srv
}

// TestSessionNewInjectsAcpProdMCPToken drives the production composition path:
// a session is created through /v1, the fake agent captures the session/new
// payload, the plaintext token authenticates against the dynamic bearer
// authenticator as a session-scoped mcp:self principal, and closing the session
// revokes it immediately.
func TestSessionNewInjectsAcpProdMCPToken(t *testing.T) {
	capture := filepath.Join(t.TempDir(), "session-new.jsonl")
	argv := append(helperArgv(), "capture="+capture)
	_, rt, srv := startMCPInjectRuntime(t, filepath.Join(t.TempDir(), "acp.db"), argv)

	sid := createSession(t, srv)
	payload := readInjectedSessionNew(t, capture)
	if len(payload.McpServers) != 1 {
		t.Fatalf("mcpServers len=%d want 1: %+v", len(payload.McpServers), payload.McpServers)
	}
	server := payload.McpServers[0]
	if server.Name != "acp_prod" {
		t.Fatalf("server name=%q want acp_prod", server.Name)
	}
	if server.Command != "acp-mcp" {
		t.Fatalf("server command=%q want acp-mcp", server.Command)
	}
	if len(server.Args) != 2 || server.Args[0] != "--url" || server.Args[1] != "http://127.0.0.1:4321" {
		t.Fatalf("server args=%q", server.Args)
	}
	if len(server.Env) != 1 || server.Env[0].Name != "ACP_PROD_MCP_TOKEN" {
		t.Fatalf("server env=%+v", server.Env)
	}
	token := server.Env[0].Value
	if !strings.HasPrefix(token, "mcp_") || len(token) < 40 {
		t.Fatalf("token shape=%q", token)
	}

	// The session-scoped token authenticates as its own session with mcp:self.
	who := callJSON(t, mcpBearerReq(t, "GET", srv.URL+"/v1/whoami", token, nil), http.StatusOK)
	if who["kind"] != "mcp_token" || who["session_id"] != sid {
		t.Fatalf("whoami = %v want mcp_token for %s", who, sid)
	}
	if !stringSliceContains(who["scopes"], "mcp:self") {
		t.Fatalf("whoami scopes missing mcp:self: %v", who["scopes"])
	}

	// Only the hash is stored; the plaintext never reaches the row.
	var (
		tokenHash, prefix, scope, boundSession, expiresAt string
	)
	if err := rt.DB.QueryRowContext(context.Background(),
		`SELECT token_hash, prefix, scope, session_id, expires_at FROM mcp_token WHERE session_id = ?`,
		sid).Scan(&tokenHash, &prefix, &scope, &boundSession, &expiresAt); err != nil {
		t.Fatalf("read minted token row: %v", err)
	}
	if tokenHash != authn.HashToken(token) || tokenHash == token {
		t.Fatalf("stored token_hash is not the hash of the plaintext")
	}
	if prefix != token[:12] {
		t.Fatalf("prefix=%q want %q", prefix, token[:12])
	}
	if scope != "mcp:self" || boundSession != sid {
		t.Fatalf("token row scope=%q session=%q", scope, boundSession)
	}
	exp, err := time.Parse(time.RFC3339, expiresAt)
	if err != nil {
		t.Fatalf("parse expires_at %q: %v", expiresAt, err)
	}
	if ttl := time.Until(exp); ttl <= time.Hour || ttl > 3*time.Hour {
		t.Fatalf("token TTL=%v want within (1h,3h]", ttl)
	}

	// No lifecycle event may carry the plaintext credential.
	events, _, err := rt.EventLog.Read(context.Background(), 0, 1000, ports.Filter{SessionID: sid})
	if err != nil {
		t.Fatalf("read events: %v", err)
	}
	rawEvents, _ := json.Marshal(events)
	if strings.Contains(string(rawEvents), token) {
		t.Fatalf("session event stream leaked the MCP token: %s", rawEvents)
	}

	// Closing the session revokes the token: the next bearer call is 401 and the
	// row records revoked_at.
	callJSON(t, authReq(t, "DELETE", srv.URL+"/v1/sessions/"+sid, nil), http.StatusNoContent)
	status, body := doRaw(t, mcpBearerReq(t, "GET", srv.URL+"/v1/whoami", token, nil))
	if status != http.StatusUnauthorized {
		t.Fatalf("revoked token whoami status=%d body=%s", status, body)
	}
	var revokedAt *string
	if err := rt.DB.QueryRowContext(context.Background(),
		`SELECT revoked_at FROM mcp_token WHERE session_id = ?`, sid).Scan(&revokedAt); err != nil {
		t.Fatalf("read revoked_at: %v", err)
	}
	if revokedAt == nil || *revokedAt == "" {
		t.Fatalf("revoked_at not set after session close")
	}
}

// TestSessionNewTokenRevokedOnShutdown covers the process-shutdown path: the
// supervisor's Shutdown drains, then the app factory revokes the still-open
// session's token while the database is open.
func TestSessionNewTokenRevokedOnShutdown(t *testing.T) {
	capture := filepath.Join(t.TempDir(), "session-new.jsonl")
	argv := append(helperArgv(), "capture="+capture)
	_, rt, srv := startMCPInjectRuntime(t, filepath.Join(t.TempDir(), "acp.db"), argv)

	sid := createSession(t, srv)
	payload := readInjectedSessionNew(t, capture)
	if len(payload.McpServers) != 1 || len(payload.McpServers[0].Env) != 1 {
		t.Fatalf("injected payload = %+v", payload.McpServers)
	}
	token := payload.McpServers[0].Env[0].Value
	callJSON(t, mcpBearerReq(t, "GET", srv.URL+"/v1/whoami", token, nil), http.StatusOK)

	rt.Core.Shutdown()

	status, body := doRaw(t, mcpBearerReq(t, "GET", srv.URL+"/v1/whoami", token, nil))
	if status != http.StatusUnauthorized {
		t.Fatalf("token after shutdown status=%d body=%s", status, body)
	}
	var revokedAt *string
	if err := rt.DB.QueryRowContext(context.Background(),
		`SELECT revoked_at FROM mcp_token WHERE session_id = ?`, sid).Scan(&revokedAt); err != nil {
		t.Fatalf("read revoked_at: %v", err)
	}
	if revokedAt == nil || *revokedAt == "" {
		t.Fatalf("revoked_at not set after shutdown")
	}
}

// TestSessionNewInjectionFailureFailsClosed proves a mint failure is a typed
// handshake failure: no token row, no session.created event, and the session is
// persisted failed rather than left as an active provisioning row.
func TestSessionNewInjectionFailureFailsClosed(t *testing.T) {
	_, rt, srv := startMCPInjectRuntime(t, filepath.Join(t.TempDir(), "acp.db"), helperArgv())
	// Force every mint to fail. The session row must still end up failed.
	if _, err := rt.DB.ExecContext(context.Background(), `DROP TABLE mcp_token`); err != nil {
		t.Fatalf("drop mcp_token: %v", err)
	}

	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	handle, err := rt.Supervisor.Ensure(ctx, ports.SessionSpec{
		WorkspaceID: "default", EnvironmentID: "dev", AgentKey: "fake",
		Mode: "managed", Workdir: t.TempDir(),
	})
	if err == nil {
		t.Fatalf("Ensure succeeded with an unavailable token store")
	}
	var pe *ports.Error
	if !errors.As(err, &pe) || pe.Code != "agent_handshake_failed" || pe.HTTPStatus != 502 {
		t.Fatalf("err = %v want typed agent_handshake_failed/502", err)
	}
	if handle.Status != "failed" {
		t.Fatalf("handle status=%q want failed", handle.Status)
	}

	var status string
	if err := rt.DB.QueryRowContext(context.Background(),
		`SELECT status FROM agent_session WHERE id = ?`, handle.SessionID).Scan(&status); err != nil {
		t.Fatalf("read session status: %v", err)
	}
	if status != "failed" {
		t.Fatalf("persisted session status=%q want failed (stuck provisioning row?)", status)
	}

	events, _, err := rt.EventLog.Read(context.Background(), 0, 1000, ports.Filter{SessionID: handle.SessionID})
	if err != nil {
		t.Fatalf("read events: %v", err)
	}
	for _, ev := range events {
		if ev.Type == "session.created" {
			t.Fatalf("session.created emitted after injection failure: %+v", ev)
		}
	}
	_ = srv
}
