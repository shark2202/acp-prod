package agent

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"sync"
	"testing"
	"time"

	"acpprod/internal/ports"
)

type fakeCall struct {
	method string
	params map[string]any
}

type fakeRPCErr struct{ code int }

func (e fakeRPCErr) Error() string          { return "rpc error" }
func (e fakeRPCErr) IsMethodNotFound() bool { return e.code == -32601 }
func (e fakeRPCErr) RPCErrorCode() int      { return e.code }

// fakeConn records calls and dispatches to per-method handlers.
type fakeConn struct {
	mu       sync.Mutex
	calls    []fakeCall
	handlers map[string]func(params map[string]any) (any, error)
}

func newFakeConn() *fakeConn {
	return &fakeConn{handlers: make(map[string]func(map[string]any) (any, error))}
}

func (c *fakeConn) on(method string, fn func(map[string]any) (any, error)) {
	c.handlers[method] = fn
}

func (c *fakeConn) Call(_ context.Context, method string, params any, result any) error {
	c.mu.Lock()
	var p map[string]any
	switch v := params.(type) {
	case map[string]any:
		p = v
	default:
		if b, err := json.Marshal(params); err == nil {
			_ = json.Unmarshal(b, &p)
		}
	}
	c.calls = append(c.calls, fakeCall{method: method, params: p})
	c.mu.Unlock()

	h, ok := c.handlers[method]
	if !ok {
		return fakeRPCErr{code: -32601}
	}
	val, err := h(p)
	if err != nil {
		return err
	}
	if result != nil && val != nil {
		b, err := json.Marshal(val)
		if err != nil {
			return err
		}
		return json.Unmarshal(b, result)
	}
	return nil
}

func (c *fakeConn) Close() error { return nil }

func (c *fakeConn) methods() []string {
	c.mu.Lock()
	defer c.mu.Unlock()
	out := make([]string, len(c.calls))
	for i, cl := range c.calls {
		out[i] = cl.method
	}
	return out
}

func testCtx(t *testing.T) context.Context {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	t.Cleanup(cancel)
	return ctx
}

// A6: argv is never routed through a shell; metacharacters stay literal.
func TestCommandLiteralArgv(t *testing.T) {
	a := NewAdapter("x", []string{"agent"})
	dangerous := "$(touch /tmp/pwned); rm -rf /"
	argv, err := a.Command(ports.AgentSpec{Adapter: "x", Argv: []string{"agent", "--flag=" + dangerous}})
	if err != nil {
		t.Fatalf("Command: %v", err)
	}
	if len(argv) != 2 || argv[1] != "--flag="+dangerous {
		t.Fatalf("argv not preserved verbatim: %v", argv)
	}
}

func TestCommandUnknownAdapter(t *testing.T) {
	a := NewAdapter("x", []string{"agent"})
	if _, err := a.Command(ports.AgentSpec{Adapter: "other"}); codeOf(err) != "agent_not_found" {
		t.Fatalf("want agent_not_found, got %v", err)
	}
	if _, err := a.Command(ports.AgentSpec{Adapter: "x", Argv: []string{}}); err != nil {
		t.Fatalf("override empty falls back to template: %v", err)
	}
}

func TestEnvironmentAllowBlock(t *testing.T) {
	t.Setenv("ACP_TEST_ALLOW", "yes")
	t.Setenv("ACP_TEST_BLOCK", "no")
	t.Setenv("AWS_SECRET_KEY", "leak")

	a := NewAdapter("x", []string{"agent"})
	env, err := a.Environment(testCtx(t), ports.AgentSpec{
		EnvAllow: []string{"ACP_TEST_*"},
		EnvBlock: []string{"ACP_TEST_BLOCK", "AWS_*"},
	})
	if err != nil {
		t.Fatalf("Environment: %v", err)
	}
	joined := strings.Join(env, "\n")
	if !strings.Contains(joined, "ACP_TEST_ALLOW=yes") {
		t.Fatalf("allow-listed var missing: %v", env)
	}
	if strings.Contains(joined, "ACP_TEST_BLOCK=") {
		t.Fatalf("blocked var present: %v", env)
	}
	if strings.Contains(joined, "AWS_SECRET_KEY=") {
		t.Fatalf("prefix-blocked var present")
	}
	if !strings.Contains(joined, "PATH=") {
		t.Fatalf("base PATH missing")
	}
}

// A configured agent may require a fixed switch (e.g. OPCTEAM_CODE_USE_OPCTEAM=1)
// that is neither inherited nor allowlisted. WithEnv injects it explicitly, wins
// over an inherited value of the same name, and survives EnvBlock.
func TestEnvironmentExplicitSet(t *testing.T) {
	t.Setenv("ACP_TEST_INHERITED", "from-parent")
	t.Setenv("ACP_TEST_ADAPTER_ALLOW", "ok")
	t.Setenv("OPCTEAM_CODE_USE_OPCTEAM", "0")

	a := NewAdapter("x", []string{"agent"}).
		WithEnv(map[string]string{"OPCTEAM_CODE_USE_OPCTEAM": "1"}).
		WithEnvAllow("ACP_TEST_ADAPTER_*")
	env, err := a.Environment(testCtx(t), ports.AgentSpec{
		EnvBlock: []string{"ACP_TEST_INHERITED", "OPCTEAM_*"},
	})
	if err != nil {
		t.Fatalf("Environment: %v", err)
	}
	got := map[string]string{}
	for _, kv := range env {
		k, v, ok := strings.Cut(kv, "=")
		if ok {
			got[k] = v
		}
	}
	if got["OPCTEAM_CODE_USE_OPCTEAM"] != "1" {
		t.Fatalf("explicit env not set/winning: %q", got["OPCTEAM_CODE_USE_OPCTEAM"])
	}
	if got["ACP_TEST_ADAPTER_ALLOW"] != "ok" {
		t.Fatalf("adapter-level allow missing: %v", env)
	}
	if _, ok := got["ACP_TEST_INHERITED"]; ok {
		t.Fatalf("EnvBlock must still filter inherited vars: %v", env)
	}
}

// A2: initialize must not advertise fs/*, terminal/* or auth.
func TestNegotiateOmitsClientCaps(t *testing.T) {
	conn := newFakeConn()
	conn.on("initialize", func(map[string]any) (any, error) {
		return map[string]any{
			"protocolVersion": 1,
			"agentCapabilities": map[string]any{
				"loadSession":   true,
				"resumeSession": true,
				"unknownField":  "ignored",
			},
		}, nil
	})
	a := NewAdapter("x", []string{"agent"})
	caps, err := a.Negotiate(testCtx(t), conn)
	if err != nil {
		t.Fatalf("Negotiate: %v", err)
	}
	if !caps.Resume || !caps.LoadSession {
		t.Fatalf("caps not parsed: %+v", caps)
	}
	if caps.ProtocolVersion != "1" {
		t.Fatalf("protocol version=%q", caps.ProtocolVersion)
	}

	var init map[string]any
	for _, cl := range conn.calls {
		if cl.method == "initialize" {
			init = cl.params
		}
	}
	cc, _ := init["clientCapabilities"].(map[string]any)
	if len(cc) != 0 {
		t.Fatalf("clientCapabilities must be empty, got %v", cc)
	}
	raw, _ := json.Marshal(init)
	for _, forbidden := range []string{"fs.", "fs/", "terminal", "auth"} {
		if strings.Contains(string(raw), forbidden) {
			t.Fatalf("initialize advertises %q: %s", forbidden, raw)
		}
	}
}

func TestNegotiateProtocolMismatch(t *testing.T) {
	conn := newFakeConn()
	conn.on("initialize", func(map[string]any) (any, error) {
		return map[string]any{"protocolVersion": 99}, nil
	})
	a := NewAdapter("x", []string{"agent"})
	if _, err := a.Negotiate(testCtx(t), conn); codeOf(err) != "agent_protocol_mismatch" {
		t.Fatalf("want agent_protocol_mismatch, got %v", err)
	}
}

// FR-S7: the default connection requests stable v1, and unknown result fields
// (top-level and inside agentCapabilities) are ignored.
func TestNegotiateV1DefaultIgnoresUnknownFields(t *testing.T) {
	conn := newFakeConn()
	conn.on("initialize", func(map[string]any) (any, error) {
		return map[string]any{
			"protocolVersion": 1,
			"agentCapabilities": map[string]any{
				"loadSession":      true,
				"resumeSession":    true,
				"futureCapability": map[string]any{"mode": "preview"},
			},
			"_meta":        map[string]any{"vendor": "future-agent"},
			"unknownField": []any{"ignored"},
		}, nil
	})
	a := NewAdapter("x", []string{"agent"})
	caps, err := a.Negotiate(testCtx(t), conn)
	if err != nil {
		t.Fatalf("Negotiate v1: %v", err)
	}
	if caps.ProtocolVersion != "1" {
		t.Fatalf("protocol version=%q want 1", caps.ProtocolVersion)
	}
	if !caps.LoadSession || !caps.Resume {
		t.Fatalf("caps not parsed: %+v", caps)
	}
	if got := initializeParam(t, conn)["protocolVersion"]; got != 1 {
		t.Fatalf("initialize protocolVersion=%v want 1", got)
	}
}

// FR-S7: opting into v2 sends protocolVersion 2, accepts an exact v2 reply with
// unknown fields, and records the negotiated version.
func TestNegotiateV2ExactReply(t *testing.T) {
	conn := newFakeConn()
	conn.on("initialize", func(params map[string]any) (any, error) {
		if params["protocolVersion"] != 2 {
			t.Fatalf("initialize protocolVersion=%v want 2", params["protocolVersion"])
		}
		return map[string]any{
			"protocolVersion": 2,
			"agentCapabilities": map[string]any{
				"loadSession":      false,
				"resumeSession":    true,
				"futureCapability": true,
			},
			"authMethods": []any{map[string]any{"id": "_future_auth", "name": "Future"}},
		}, nil
	})
	a := NewAdapter("x", []string{"agent"}).WithProtocolVersion(2)
	caps, err := a.Negotiate(testCtx(t), conn)
	if err != nil {
		t.Fatalf("Negotiate v2: %v", err)
	}
	if caps.ProtocolVersion != "2" {
		t.Fatalf("protocol version=%q want 2", caps.ProtocolVersion)
	}
	if !caps.Resume {
		t.Fatalf("v2 caps not parsed: %+v", caps)
	}
}

// FR-S7: a different supported version is still a mismatch. The agent may not
// silently downgrade a v2 connection to v1 (or vice versa).
func TestNegotiateRejectsDowngrade(t *testing.T) {
	conn := newFakeConn()
	conn.on("initialize", func(map[string]any) (any, error) {
		return map[string]any{"protocolVersion": 1}, nil
	})
	a := NewAdapter("x", []string{"agent"}).WithProtocolVersion(2)
	_, err := a.Negotiate(testCtx(t), conn)
	if codeOf(err) != "agent_protocol_mismatch" {
		t.Fatalf("want agent_protocol_mismatch, got %v", err)
	}
	var pe *ports.Error
	if !errors.As(err, &pe) || pe.HTTPStatus != 502 {
		t.Fatalf("want typed 502 mismatch, got %#v", err)
	}
}

// FR-S7 startup validation: only 1 and 2 are accepted, and a bad configured
// value never reaches the wire.
func TestProtocolVersionValidation(t *testing.T) {
	for _, v := range []int{1, 2} {
		if err := ValidateProtocolVersion(v); err != nil {
			t.Fatalf("ValidateProtocolVersion(%d): %v", v, err)
		}
	}
	for _, v := range []int{0, -1, 3, 99} {
		if err := ValidateProtocolVersion(v); codeOf(err) != "agent_protocol_unsupported" {
			t.Fatalf("ValidateProtocolVersion(%d)=%v want agent_protocol_unsupported", v, err)
		}
	}
	conn := newFakeConn()
	a := NewAdapter("x", []string{"agent"}).WithProtocolVersion(3)
	if _, err := a.Negotiate(testCtx(t), conn); codeOf(err) != "agent_protocol_unsupported" {
		t.Fatalf("Negotiate with unsupported version: %v", err)
	}
	if got := len(conn.methods()); got != 0 {
		t.Fatalf("unsupported version must not reach the wire, calls=%v", conn.methods())
	}
}

// initializeParam returns the recorded initialize params from a fakeConn.
func initializeParam(t *testing.T, conn *fakeConn) map[string]any {
	t.Helper()
	for _, cl := range conn.calls {
		if cl.method == "initialize" {
			return cl.params
		}
	}
	t.Fatal("initialize was not called")
	return nil
}

// A3: resume is preferred; load is only a fallback; both missing → not resumable.
func TestResumePrefersResume(t *testing.T) {
	conn := newFakeConn()
	conn.on("session/resume", func(map[string]any) (any, error) { return map[string]any{}, nil })
	conn.on("session/load", func(map[string]any) (any, error) { return map[string]any{}, nil })
	a := NewAdapter("x", []string{"agent"})
	if err := a.Resume(testCtx(t), conn, "sess_1", "/tmp", 0); err != nil {
		t.Fatalf("Resume: %v", err)
	}
	if got := conn.methods(); len(got) != 1 || got[0] != "session/resume" {
		t.Fatalf("methods=%v want [session/resume]", got)
	}
}

func TestResumeFallsBackToLoad(t *testing.T) {
	conn := newFakeConn()
	conn.on("session/load", func(map[string]any) (any, error) { return map[string]any{}, nil })
	a := NewAdapter("x", []string{"agent"})
	if err := a.Resume(testCtx(t), conn, "sess_1", "/tmp", 3); err != nil {
		t.Fatalf("Resume fallback: %v", err)
	}
	got := conn.methods()
	if len(got) != 2 || got[0] != "session/resume" || got[1] != "session/load" {
		t.Fatalf("methods=%v want [session/resume session/load]", got)
	}
}

func TestResumeNotResumable(t *testing.T) {
	conn := newFakeConn() // every method returns -32601
	a := NewAdapter("x", []string{"agent"})
	err := a.Resume(testCtx(t), conn, "sess_1", "/tmp", 0)
	if codeOf(err) != "session_not_resumable" {
		t.Fatalf("want session_not_resumable, got %v", err)
	}
	for _, m := range conn.methods() {
		if m == "session/new" {
			t.Fatalf("Resume must never call session/new")
		}
	}
}

func mcpServersForTest() []map[string]any {
	return []map[string]any{{
		"name":    "acp_prod",
		"command": "acp-mcp",
		"args":    []string{"--url", "http://127.0.0.1:8080"},
		"env":     []map[string]any{{"name": "ACP_PROD_MCP_TOKEN", "value": "mcp_secret"}},
	}}
}

// ResumeWithMCP must carry the server set on session/resume. If the adapter
// silently dropped it, an agent would resume without acp_prod.
func TestResumeWithMCPSendsServers(t *testing.T) {
	conn := newFakeConn()
	var got map[string]any
	conn.on("session/resume", func(p map[string]any) (any, error) {
		got = p
		return map[string]any{}, nil
	})
	a := NewAdapter("x", []string{"agent"})
	if err := a.ResumeWithMCP(testCtx(t), conn, "sess_1", "/tmp", 4, mcpServersForTest()); err != nil {
		t.Fatalf("ResumeWithMCP: %v", err)
	}
	if got["sessionId"] != "sess_1" {
		t.Fatalf("sessionId=%v want sess_1", got["sessionId"])
	}
	if got["replayFrom"] != uint64(4) {
		t.Fatalf("replayFrom=%v want 4", got["replayFrom"])
	}
	if got["cwd"] != "/tmp" {
		t.Fatalf("cwd=%v want /tmp", got["cwd"])
	}
	servers, _ := got["mcpServers"].([]any)
	if len(servers) != 1 {
		t.Fatalf("mcpServers=%v want one entry", got["mcpServers"])
	}
	srv, _ := servers[0].(map[string]any)
	if srv["name"] != "acp_prod" {
		t.Fatalf("server name=%v want acp_prod", srv["name"])
	}
	if methods := conn.methods(); len(methods) != 1 || methods[0] != "session/resume" {
		t.Fatalf("methods=%v want [session/resume]", methods)
	}
}

// ResumeWithMCP may fall back to session/load, but only with the same servers.
func TestResumeWithMCPFallsBackToLoadWithServers(t *testing.T) {
	conn := newFakeConn()
	var got map[string]any
	conn.on("session/load", func(p map[string]any) (any, error) {
		got = p
		return map[string]any{}, nil
	})
	a := NewAdapter("x", []string{"agent"})
	if err := a.ResumeWithMCP(testCtx(t), conn, "sess_1", "/tmp", 0, mcpServersForTest()); err != nil {
		t.Fatalf("ResumeWithMCP fallback: %v", err)
	}
	methods := conn.methods()
	if len(methods) != 2 || methods[0] != "session/resume" || methods[1] != "session/load" {
		t.Fatalf("methods=%v want [session/resume session/load]", methods)
	}
	servers, _ := got["mcpServers"].([]any)
	if len(servers) != 1 {
		t.Fatalf("load mcpServers=%v want one entry", got["mcpServers"])
	}
	if got["cwd"] != "/tmp" {
		t.Fatalf("load cwd=%v want /tmp", got["cwd"])
	}
}

// When neither method accepts mcpServers, the result is a typed resumable
// error; the adapter must never retry without the fields.
func TestResumeWithMCPNotResumable(t *testing.T) {
	conn := newFakeConn()
	a := NewAdapter("x", []string{"agent"})
	err := a.ResumeWithMCP(testCtx(t), conn, "sess_1", "/tmp", 0, mcpServersForTest())
	if codeOf(err) != "session_not_resumable" {
		t.Fatalf("want session_not_resumable, got %v", err)
	}
	methods := conn.methods()
	if len(methods) != 2 || methods[0] != "session/resume" || methods[1] != "session/load" {
		t.Fatalf("methods=%v want one attempt each", methods)
	}
	for _, m := range methods {
		if m == "session/new" {
			t.Fatalf("ResumeWithMCP must never create a new session")
		}
	}
}

// LoadWithMCP carries the server set and maps method-not-found to the resumable
// error, mirroring Load's contract.
func TestLoadWithMCPSendsServers(t *testing.T) {
	conn := newFakeConn()
	var got map[string]any
	conn.on("session/load", func(p map[string]any) (any, error) {
		got = p
		return map[string]any{}, nil
	})
	a := NewAdapter("x", []string{"agent"})
	if err := a.LoadWithMCP(testCtx(t), conn, "sess_1", "/tmp", mcpServersForTest()); err != nil {
		t.Fatalf("LoadWithMCP: %v", err)
	}
	if servers, _ := got["mcpServers"].([]any); len(servers) != 1 {
		t.Fatalf("load mcpServers=%v want one entry", got["mcpServers"])
	}
}

func TestLoadWithMCPNotResumable(t *testing.T) {
	conn := newFakeConn()
	a := NewAdapter("x", []string{"agent"})
	if err := a.LoadWithMCP(testCtx(t), conn, "sess_1", "/tmp", mcpServersForTest()); codeOf(err) != "session_not_resumable" {
		t.Fatalf("want session_not_resumable, got %v", err)
	}
}

func TestRegistry(t *testing.T) {
	r := NewRegistry()
	if _, err := r.For("claude-acp"); err != nil {
		t.Fatalf("builtin claude-acp: %v", err)
	}
	if _, err := r.For("nope"); codeOf(err) != "agent_not_found" {
		t.Fatalf("want agent_not_found, got %v", err)
	}
}

func codeOf(err error) string {
	var pe *ports.Error
	if errors.As(err, &pe) {
		return pe.Code
	}
	return ""
}
