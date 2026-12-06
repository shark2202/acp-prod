package app_test

import (
	"bufio"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"acpprod/internal/app"
	"acpprod/internal/ports"
)

// channelPluginHelperArg selects the process-form channel plugin helper inside
// the shared TestHelperProcess entrypoint (runtime_test.go).
const channelPluginHelperArg = "__acp_channel_plugin__"

// --- process-form channel plugin fixture ------------------------------------

type channelPluginRPCRequest struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      uint64          `json:"id"`
	Method  string          `json:"method"`
	Params  json.RawMessage `json:"params,omitempty"`
}

type channelPluginRPCResponse struct {
	JSONRPC string `json:"jsonrpc"`
	ID      uint64 `json:"id,omitempty"`
	Result  any    `json:"result,omitempty"`
	Error   any    `json:"error,omitempty"`
	Method  string `json:"method,omitempty"`
	Params  any    `json:"params,omitempty"`
}

type channelProbeEvent struct {
	Event       string   `json:"event"`
	Version     string   `json:"version,omitempty"`
	PID         int      `json:"pid,omitempty"`
	Argv        []string `json:"argv,omitempty"`
	SecretName  string   `json:"secret_name,omitempty"`
	SecretValue string   `json:"secret_value,omitempty"`
	StartCount  int      `json:"start_count,omitempty"`
	Kind        string   `json:"kind,omitempty"`
	Text        string   `json:"text,omitempty"`
	Reason      string   `json:"reason,omitempty"`
}

// runChannelPluginHelper speaks the process-form NDJSON JSON-RPC protocol:
// hello returns inbound/outbound caps, start records a durable start counter and
// the child argv/env, send/stop record what happened, health is healthy, and an
// optional inbound notification is emitted until the process stops.
func runChannelPluginHelper() {
	var probe, version, secretName string
	var emitInbound, crashOnSend bool
	for _, a := range os.Args {
		switch {
		case strings.HasPrefix(a, "probe="):
			probe = strings.TrimPrefix(a, "probe=")
		case strings.HasPrefix(a, "version="):
			version = strings.TrimPrefix(a, "version=")
		case strings.HasPrefix(a, "secret="):
			secretName = strings.TrimPrefix(a, "secret=")
		case a == "inbound=1":
			emitInbound = true
		case a == "crash_on_send=1":
			crashOnSend = true
		}
	}
	var wmu sync.Mutex
	out := bufio.NewWriter(os.Stdout)
	enc := func(v any) {
		wmu.Lock()
		defer wmu.Unlock()
		b, _ := json.Marshal(v)
		_, _ = out.Write(b)
		_ = out.WriteByte('\n')
		_ = out.Flush()
	}
	record := func(ev channelProbeEvent) {
		ev.Version = version
		ev.PID = os.Getpid()
		ev.Argv = append([]string(nil), os.Args...)
		if secretName != "" {
			ev.SecretName = secretName
			ev.SecretValue = os.Getenv(secretName)
		}
		if ev.Event == "start" {
			ev.StartCount = len(readChannelProbe(probe, "start")) + 1
		}
		writeChannelProbe(probe, ev)
	}
	emitInboundLoop := func() {
		t := time.NewTicker(50 * time.Millisecond)
		defer t.Stop()
		for range t.C {
			enc(channelPluginRPCResponse{JSONRPC: "2.0", Method: "inbound", Params: map[string]any{
				"kind": "message", "text": "hello from the plugin process",
				"platform_message_id": "pm-plugin-auto",
			}})
		}
	}

	sc := bufio.NewScanner(os.Stdin)
	sc.Buffer(make([]byte, 0, 64<<10), 1<<20)
	for sc.Scan() {
		var req channelPluginRPCRequest
		if json.Unmarshal(sc.Bytes(), &req) != nil {
			continue
		}
		switch req.Method {
		case "hello":
			record(channelProbeEvent{Event: "hello"})
			enc(channelPluginRPCResponse{JSONRPC: "2.0", ID: req.ID, Result: map[string]any{"inbound": true, "outbound": true}})
		case "start":
			record(channelProbeEvent{Event: "start"})
			enc(channelPluginRPCResponse{JSONRPC: "2.0", ID: req.ID, Result: map[string]any{}})
			if emitInbound {
				go emitInboundLoop()
			}
		case "send":
			var o ports.Outbound
			_ = json.Unmarshal(req.Params, &o)
			record(channelProbeEvent{Event: "send", Kind: o.Kind, Text: o.Text})
			if crashOnSend {
				os.Exit(3) // die before answering: a real mid-call crash
			}
			enc(channelPluginRPCResponse{JSONRPC: "2.0", ID: req.ID, Result: map[string]any{"status": "sent"}})
		case "health":
			enc(channelPluginRPCResponse{JSONRPC: "2.0", ID: req.ID, Result: map[string]any{"status": "healthy"}})
		case "stop":
			var p struct {
				Reason string `json:"reason"`
			}
			_ = json.Unmarshal(req.Params, &p)
			record(channelProbeEvent{Event: "stop", Reason: p.Reason})
			enc(channelPluginRPCResponse{JSONRPC: "2.0", ID: req.ID, Result: map[string]any{}})
			os.Exit(0)
		default:
			enc(channelPluginRPCResponse{JSONRPC: "2.0", ID: req.ID, Error: map[string]any{"code": -32601, "message": "method not found"}})
		}
	}
	os.Exit(0)
}

func writeChannelProbe(path string, ev channelProbeEvent) {
	if path == "" {
		return
	}
	b, _ := json.Marshal(ev)
	f, err := os.OpenFile(path, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600)
	if err != nil {
		return
	}
	_, _ = f.Write(append(b, '\n'))
	_ = f.Close()
}

func readChannelProbe(path, event string) []channelProbeEvent {
	raw, err := os.ReadFile(path)
	if err != nil {
		return nil
	}
	var out []channelProbeEvent
	for _, line := range strings.Split(string(raw), "\n") {
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}
		var ev channelProbeEvent
		if json.Unmarshal([]byte(line), &ev) != nil {
			continue
		}
		if event == "" || ev.Event == event {
			out = append(out, ev)
		}
	}
	return out
}

func channelPluginArgv(probe, version string, extra ...string) []string {
	base := []string{
		os.Args[0], "-test.run=^TestHelperProcess$", "--", channelPluginHelperArg,
		"probe=" + probe, "version=" + version,
	}
	return append(base, extra...)
}

func installProcessPlugin(t *testing.T, srv *httptest.Server, key, version string, argv []string, envAllow []any) string {
	t.Helper()
	inst := callJSON(t, authReq(t, "POST", srv.URL+"/v1/plugins", map[string]any{
		"key": key, "kind": "channel", "integration": "process", "version": version,
		"entrypoint": argv, "config": map[string]any{"env_allow": envAllow},
	}), http.StatusCreated)
	pid, _ := inst["plugin_id"].(string)
	if pid == "" {
		t.Fatalf("no plugin_id in %v", inst)
	}
	return pid
}

func startProcessPlugin(t *testing.T, srv *httptest.Server, pid string) {
	t.Helper()
	started := callJSON(t, authReq(t, "POST", srv.URL+"/v1/plugins/"+pid+"/start", nil), http.StatusOK)
	if started["status"] != "running" {
		t.Fatalf("plugin status=%v want running", started["status"])
	}
}

func createChannelWithBinding(t *testing.T, srv *httptest.Server, sid, key, plugin string) (chID, bID string) {
	t.Helper()
	ch := callJSON(t, authReq(t, "POST", srv.URL+"/v1/channels", map[string]any{
		"key": key, "kind": "chat", "plugin": plugin, "direction": "bidirectional",
	}), http.StatusCreated)
	chID, _ = ch["id"].(string)
	if chID == "" {
		t.Fatalf("no channel id in %v", ch)
	}
	bind := callJSON(t, authReq(t, "POST", srv.URL+"/v1/channel-bindings", map[string]any{
		"channel": chID, "session": sid, "target": map[string]any{"room": key},
	}), http.StatusCreated)
	bID, _ = bind["id"].(string)
	if bID == "" {
		t.Fatalf("no binding id in %v", bind)
	}
	callJSON(t, authReq(t, "POST", srv.URL+"/v1/channels/"+chID+"/start", nil), http.StatusOK)
	return chID, bID
}

func deliverOutbound(t *testing.T, srv *httptest.Server, bID, text string) {
	t.Helper()
	out := callJSON(t, authReq(t, "POST", srv.URL+"/v1/channel-bindings/"+bID+"/outbound", map[string]any{
		"kind": "message", "text": text,
	}), http.StatusAccepted)
	if out["status"] != "queued" {
		t.Fatalf("outbound result=%v", out)
	}
}

func (c *appTestChannel) sentCount() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return len(c.sent)
}

// callAs sends a request with an arbitrary bearer token.
func callAs(t *testing.T, token, method, url string, body any, want int) map[string]any {
	t.Helper()
	req := authReq(t, method, url, body)
	req.Header.Set("Authorization", "Bearer "+token)
	return callJSON(t, req, want)
}

// startReadOnlyAccess serves the same runtime with a non-admin token, proving
// the plugin admin surface rejects it with 403.
func startReadOnlyAccess(t *testing.T, rt *app.Runtime) *httptest.Server {
	t.Helper()
	access, err := app.NewAccess(app.AccessConfig{
		ObjectRoot:    t.TempDir(),
		APIBaseURL:    "http://127.0.0.1",
		Token:         "c8-readonly-token",
		WorkspaceID:   "default",
		EnvironmentID: "dev",
		Scopes:        []string{"channels:read"},
		LogWriter:     io.Discard,
	})
	if err != nil {
		t.Fatalf("NewAccess(readonly): %v", err)
	}
	access.AttachRuntime(rt)
	// WriteGuard gates non-GET requests on readiness, so warm the same checks
	// the admin server uses before asserting a 403 from authorization.
	if _, err := access.Health.Check(context.Background()); err != nil {
		t.Fatalf("readonly health check: %v", err)
	}
	srv := httptest.NewServer(access.Handler())
	t.Cleanup(func() {
		srv.Close()
		access.Close()
	})
	return srv
}

// --- C8: process plugin -> channel start -> inbound/outbound -> stop ---------

func TestC8_ProcessPluginChannelLifecycle(t *testing.T) {
	rt, srv, _, _ := startB(t)
	probe := filepath.Join(t.TempDir(), "proc.jsonl")
	pid := installProcessPlugin(t, srv, "procx", "1.0.0",
		channelPluginArgv(probe, "1.0.0", "inbound=1"),
		[]any{"PATH", "HOME", "TMPDIR"})
	startProcessPlugin(t, srv, pid)
	starts := readChannelProbe(probe, "start")
	if len(starts) != 1 {
		t.Fatalf("plugin start calls=%d want 1", len(starts))
	}
	if starts[0].StartCount != 1 {
		t.Fatalf("durable start counter=%d want 1", starts[0].StartCount)
	}

	sid := createSession(t, srv)
	chID, bID := createChannelWithBinding(t, srv, sid, "proc-room", "procx")

	// The channel host attaches routing without re-negotiating: still exactly
	// one hello and one start reached the child process.
	if n := len(readChannelProbe(probe, "start")); n != 1 {
		t.Fatalf("channel start renegotiated plugin: start calls=%d want 1", n)
	}
	if n := len(readChannelProbe(probe, "hello")); n != 1 {
		t.Fatalf("channel start renegotiated plugin: hello calls=%d want 1", n)
	}

	// The child's inbound notification becomes a source=channel turn.
	if !waitCond(t, 20*time.Second, func() bool { return countEvents(t, rt, sid, "turn.completed") >= 1 }) {
		t.Fatal("plugin inbound did not execute a turn")
	}
	for _, turn := range listSessionTurns(t, srv, sid) {
		if turn["source"] != "channel" {
			t.Fatalf("turn source=%v want channel (%v)", turn["source"], turn)
		}
	}

	// Outbound reaches the child's send method with the queued kind/text.
	deliverOutbound(t, srv, bID, "outbound to the process")
	if !waitCond(t, 5*time.Second, func() bool {
		for _, ev := range readChannelProbe(probe, "send") {
			if ev.Text == "outbound to the process" && ev.Kind == "message" {
				return true
			}
		}
		return false
	}) {
		t.Fatal("process plugin never recorded the outbound send")
	}

	// Stopping the plugin unregisters its module: the still-running channel
	// fails closed with 503 instead of a panic.
	callJSON(t, authReq(t, "POST", srv.URL+"/v1/plugins/"+pid+"/stop", nil), http.StatusOK)
	missing := callJSON(t, authReq(t, "POST", srv.URL+"/v1/channels/"+chID+"/start", nil), http.StatusServiceUnavailable)
	if missing["code"] != "channel_module_missing" {
		t.Fatalf("channel start after plugin stop code=%v want channel_module_missing (%v)", missing["code"], missing)
	}

	// A queued outbound on the orphaned channel records channel.error and the
	// API keeps serving.
	deliverOutbound(t, srv, bID, "after plugin stop")
	if !waitCond(t, 5*time.Second, func() bool { return countEventType(t, rt, "channel.error") >= 1 }) {
		t.Fatal("orphaned channel send did not record channel.error")
	}
	callJSON(t, authReq(t, "GET", srv.URL+"/v1/channels/"+chID, nil), http.StatusOK)
}

// --- C8: a crashing process is isolated from builtin channels ----------------

func TestC8_ProcessCrashIsolation(t *testing.T) {
	rt, srv, local, _ := startB(t)
	probe := filepath.Join(t.TempDir(), "crash.jsonl")
	pid := installProcessPlugin(t, srv, "crasher", "1.0.0",
		channelPluginArgv(probe, "1.0.0", "crash_on_send=1"),
		[]any{"PATH", "HOME", "TMPDIR"})
	startProcessPlugin(t, srv, pid)

	procSID := createSession(t, srv)
	procCh, procBind := createChannelWithBinding(t, srv, procSID, "crash-room", "crasher")
	localSID := createSession(t, srv)
	_, localBind := createChannelWithBinding(t, srv, localSID, "local-room", "local")

	// The process dies mid-send: the worker sees the failure, the API survives.
	deliverOutbound(t, srv, procBind, "crash now")
	if !waitCond(t, 5*time.Second, func() bool { return len(readChannelProbe(probe, "send")) == 1 }) {
		t.Fatal("crasher never received the send")
	}
	if !waitCond(t, 10*time.Second, func() bool {
		h := callJSON(t, authReq(t, "GET", srv.URL+"/v1/plugins/"+pid+"/health", nil), http.StatusOK)
		return h["status"] == "failed"
	}) {
		t.Fatal("crashed plugin did not report failed")
	}
	if !waitCond(t, 5*time.Second, func() bool { return countEventType(t, rt, "channel.error") >= 1 }) {
		t.Fatal("crashed channel send did not record channel.error")
	}

	// The builtin channel is unaffected and keeps delivering.
	deliverOutbound(t, srv, localBind, "still works")
	if !waitCond(t, 5*time.Second, func() bool { return local.sentCount() == 1 }) {
		t.Fatalf("builtin channel sends=%d want 1", local.sentCount())
	}
	if !waitCond(t, 5*time.Second, func() bool { return countEventType(t, rt, "channel.outbound") >= 1 }) {
		t.Fatal("builtin channel lost its outbound event")
	}
	callJSON(t, authReq(t, "GET", srv.URL+"/v1/channels", nil), http.StatusOK)

	// Starting the crashed process channel fails closed, not with a panic.
	startErr := callJSON(t, authReq(t, "POST", srv.URL+"/v1/channels/"+procCh+"/start", nil), http.StatusBadGateway)
	if startErr["code"] != "channel_start_failed" {
		t.Fatalf("crashed channel start code=%v want channel_start_failed (%v)", startErr["code"], startErr)
	}
}

// --- C8/PL4: hot upgrade routes to the new process, rollback keeps the old ---

func TestC8_ProcessHotUpgrade(t *testing.T) {
	_, srv, _, _ := startB(t)
	probeV1 := filepath.Join(t.TempDir(), "v1.jsonl")
	probeV2 := filepath.Join(t.TempDir(), "v2.jsonl")
	envAllow := []any{"PATH", "HOME", "TMPDIR"}
	pid := installProcessPlugin(t, srv, "upx", "1.0.0", channelPluginArgv(probeV1, "1.0.0"), envAllow)
	startProcessPlugin(t, srv, pid)

	sid := createSession(t, srv)
	_, bID := createChannelWithBinding(t, srv, sid, "up-room", "upx")
	deliverOutbound(t, srv, bID, "before upgrade")
	if !waitCond(t, 5*time.Second, func() bool {
		return len(readChannelProbe(probeV1, "send")) == 1
	}) {
		t.Fatal("v1 never received the pre-upgrade outbound")
	}

	up := callJSON(t, authReq(t, "POST", srv.URL+"/v1/plugins/"+pid+"/upgrade", map[string]any{
		"key": "upx", "kind": "channel", "integration": "process", "version": "2.0.0",
		"entrypoint": channelPluginArgv(probeV2, "2.0.0"), "config": map[string]any{"env_allow": envAllow},
	}), http.StatusOK)
	if up["version"] != "2.0.0" {
		t.Fatalf("version after upgrade=%v want 2.0.0", up["version"])
	}
	if !waitCond(t, 5*time.Second, func() bool { return len(readChannelProbe(probeV1, "stop")) >= 1 }) {
		t.Fatal("old plugin process was not stopped by the upgrade")
	}

	// The next outbound goes to the new process/version, not the old one.
	deliverOutbound(t, srv, bID, "after upgrade")
	if !waitCond(t, 5*time.Second, func() bool {
		for _, ev := range readChannelProbe(probeV2, "send") {
			if ev.Text == "after upgrade" && ev.Version == "2.0.0" {
				return true
			}
		}
		return false
	}) {
		t.Fatal("v2 never received the post-upgrade outbound")
	}
	for _, ev := range readChannelProbe(probeV1, "send") {
		if ev.Text == "after upgrade" {
			t.Fatal("post-upgrade outbound still went to the old process")
		}
	}

	// A failed upgrade rolls back: v2 keeps serving and the version is unchanged.
	bad := callJSON(t, authReq(t, "POST", srv.URL+"/v1/plugins/"+pid+"/upgrade", map[string]any{
		"key": "upx", "kind": "channel", "integration": "process", "version": "3.0.0",
		"entrypoint": []string{"/nonexistent/acp-channel-plugin"}, "config": map[string]any{"env_allow": envAllow},
	}), http.StatusBadGateway)
	if bad["code"] != "plugin_upgrade_failed" {
		t.Fatalf("failed upgrade code=%v want plugin_upgrade_failed (%v)", bad["code"], bad)
	}
	after := callJSON(t, authReq(t, "GET", srv.URL+"/v1/plugins/"+pid, nil), http.StatusOK)
	if after["version"] != "2.0.0" {
		t.Fatalf("version after failed upgrade=%v want 2.0.0", after["version"])
	}
	deliverOutbound(t, srv, bID, "after rollback")
	if !waitCond(t, 5*time.Second, func() bool {
		for _, ev := range readChannelProbe(probeV2, "send") {
			if ev.Text == "after rollback" {
				return true
			}
		}
		return false
	}) {
		t.Fatal("old process stopped serving after a failed upgrade")
	}
	if h := callJSON(t, authReq(t, "GET", srv.URL+"/v1/plugins/"+pid+"/health", nil), http.StatusOK); h["status"] != "healthy" {
		t.Fatalf("plugin health after rollback=%v want healthy", h["status"])
	}
}

// --- C7: credential via env allowlist, never argv; admin-only install/start --

func TestC7_ProcessPluginCredentialEnvNotArgvAdminOnly(t *testing.T) {
	rt, srv, _, _ := startB(t)
	const secret = "c8-super-secret-value"
	t.Setenv("ACP_CHANNEL_SECRET", secret)
	probe := filepath.Join(t.TempDir(), "cred.jsonl")
	pid := installProcessPlugin(t, srv, "cred", "1.0.0",
		channelPluginArgv(probe, "1.0.0", "secret=ACP_CHANNEL_SECRET"),
		[]any{"PATH", "HOME", "TMPDIR", "ACP_CHANNEL_SECRET"})
	startProcessPlugin(t, srv, pid)

	starts := readChannelProbe(probe, "start")
	if len(starts) != 1 {
		t.Fatalf("start records=%d want 1", len(starts))
	}
	// The allowlisted credential reached the child environment...
	if starts[0].SecretName != "ACP_CHANNEL_SECRET" || starts[0].SecretValue != secret {
		t.Fatalf("child env secret=%q name=%q want the allowlisted value", starts[0].SecretValue, starts[0].SecretName)
	}
	// ...and appears in no argv element (argv is administrator-controlled).
	for _, a := range starts[0].Argv {
		if strings.Contains(a, secret) {
			t.Fatalf("secret leaked into argv element %q", a)
		}
	}

	// A non-admin token cannot install or start plugins (PL3) and start does not
	// spawn another process.
	roSrv := startReadOnlyAccess(t, rt)
	denied := callAs(t, "c8-readonly-token", "POST", roSrv.URL+"/v1/plugins", map[string]any{
		"key": "evil", "kind": "channel", "integration": "process", "version": "1.0.0",
		"entrypoint": channelPluginArgv(filepath.Join(t.TempDir(), "evil.jsonl"), "1.0.0"),
	}, http.StatusForbidden)
	if denied["code"] != "insufficient_scope" {
		t.Fatalf("non-admin install code=%v want insufficient_scope (%v)", denied["code"], denied)
	}
	denied = callAs(t, "c8-readonly-token", "POST", roSrv.URL+"/v1/plugins/"+pid+"/start", nil, http.StatusForbidden)
	if denied["code"] != "insufficient_scope" {
		t.Fatalf("non-admin start code=%v want insufficient_scope (%v)", denied["code"], denied)
	}
	if n := len(readChannelProbe(probe, "start")); n != 1 {
		t.Fatalf("non-admin start spawned a process: start records=%d want 1", n)
	}
}
