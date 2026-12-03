package supervisor_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"

	agent "acpprod/internal/agent-adapter"
	"acpprod/internal/ports"
	"acpprod/internal/supervisor"
	turn "acpprod/internal/turn-queue"
)

// recordingEventLog is a minimal in-memory EventLog so a test can prove that a
// session/new credential never reaches the lifecycle event stream.
type recordingEventLog struct {
	mu     sync.Mutex
	events []ports.Event
	next   uint64
}

func (l *recordingEventLog) Append(_ context.Context, events []ports.Event) ([]uint64, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	seqs := make([]uint64, 0, len(events))
	for _, ev := range events {
		l.next++
		ev.Seq = l.next
		l.events = append(l.events, ev)
		seqs = append(seqs, l.next)
	}
	return seqs, nil
}

func (l *recordingEventLog) Read(_ context.Context, fromSeq uint64, limit int, f ports.Filter) ([]ports.Event, uint64, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	out := make([]ports.Event, 0, len(l.events))
	for _, ev := range l.events {
		if ev.Seq <= fromSeq {
			continue
		}
		if f.SessionID != "" && ev.SessionID != f.SessionID {
			continue
		}
		if f.TypePrefix != "" && !strings.HasPrefix(ev.Type, f.TypePrefix) {
			continue
		}
		out = append(out, ev)
		if limit > 0 && len(out) >= limit {
			break
		}
	}
	return out, l.next, nil
}

func (l *recordingEventLog) Subscribe(context.Context, ports.Filter, uint64) (<-chan ports.Event, error) {
	return nil, errors.New("not implemented")
}

func (l *recordingEventLog) Head(context.Context) (uint64, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.next, nil
}

func (l *recordingEventLog) dump() []ports.Event {
	l.mu.Lock()
	defer l.mu.Unlock()
	return append([]ports.Event(nil), l.events...)
}

type mcpHarness struct {
	sup   *supervisor.Supervisor
	store *supervisor.Store
	log   *recordingEventLog
	spec  ports.SessionSpec
}

// newMCPHarness builds a supervisor whose agent is the shared fake helper.
// opts.AgentSpec is preserved when supplied (the injection-failure test uses it
// to prove no process was ever launched).
func newMCPHarness(t *testing.T, opts supervisor.Options, argv ...string) *mcpHarness {
	t.Helper()
	return newMCPHarnessWithAdapter(t, agent.NewAdapter("fake", nil), opts, argv...)
}

func newMCPHarnessWithAdapter(t *testing.T, adapter ports.AgentAdapter, opts supervisor.Options, argv ...string) *mcpHarness {
	t.Helper()
	store := supervisor.NewStore()
	q := turn.New(turn.Options{Gate: store, RetryAfter: 100 * time.Millisecond})
	if len(argv) == 0 {
		argv = []string{os.Args[0], "-test.run=^TestHelperProcess$", "--", helperArg}
	}
	if opts.AgentSpec == nil {
		opts.AgentSpec = func(spec ports.SessionSpec) ports.AgentSpec {
			return ports.AgentSpec{Adapter: "fake", Argv: argv, CWD: spec.Workdir, AccessMode: spec.Mode}
		}
	}
	if opts.TurnTimeout == 0 {
		opts.TurnTimeout = 10 * time.Second
	}
	if opts.CancelGrace == 0 {
		opts.CancelGrace = 200 * time.Millisecond
	}
	if opts.OpTimeout == 0 {
		opts.OpTimeout = 10 * time.Second
	}
	if opts.LeaseTTL == 0 {
		opts.LeaseTTL = time.Minute
	}
	log := &recordingEventLog{}
	opts.EventLog = log
	sup := supervisor.New(adapter, q, store, opts)
	t.Cleanup(sup.Shutdown)
	return &mcpHarness{
		sup:   sup,
		store: store,
		log:   log,
		spec: ports.SessionSpec{
			WorkspaceID:      "default",
			EnvironmentID:    "dev",
			AgentKey:         "fake",
			Workdir:          t.TempDir(),
			Mode:             "managed",
			PermissionPolicy: "approve-reads",
		},
	}
}

type capturedMCPServer struct {
	Name    string   `json:"name"`
	Command string   `json:"command"`
	Args    []string `json:"args"`
	Env     []struct {
		Name  string `json:"name"`
		Value string `json:"value"`
	} `json:"env"`
}

type capturedSessionNew struct {
	Cwd        string              `json:"cwd"`
	McpServers []capturedMCPServer `json:"mcpServers"`
}

func readCapturedSessionNew(t *testing.T, path string) capturedSessionNew {
	t.Helper()
	return readCapturedParams(t, path)
}

// readCapturedParams decodes the first JSONL params object captured by the fake
// agent. session/new, session/resume and session/load share the fields this
// test decodes (cwd, mcpServers), so one reader serves all three.
func readCapturedParams(t *testing.T, path string) capturedSessionNew {
	t.Helper()
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read captured params: %v", err)
	}
	lines := strings.Split(strings.TrimSpace(string(raw)), "\n")
	if len(lines) == 0 || lines[0] == "" {
		t.Fatalf("no captured params payload")
	}
	var out capturedSessionNew
	if err := json.Unmarshal([]byte(lines[0]), &out); err != nil {
		t.Fatalf("decode captured params %q: %v", lines[0], err)
	}
	return out
}

// readCapturedFields decodes the first captured params object without a fixed
// shape, so a test can assert whether an optional field (mcpServers) is absent.
func readCapturedFields(t *testing.T, path string) map[string]json.RawMessage {
	t.Helper()
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read captured params: %v", err)
	}
	line := strings.SplitN(strings.TrimSpace(string(raw)), "\n", 2)[0]
	if line == "" {
		t.Fatalf("no captured params payload")
	}
	var out map[string]json.RawMessage
	if err := json.Unmarshal([]byte(line), &out); err != nil {
		t.Fatalf("decode captured params %q: %v", line, err)
	}
	return out
}

// TestMCPInjectionSessionNewShape proves the seam's payload reaches
// session/new verbatim, the default nil seam still sends an empty array, and
// the injected plaintext token never appears in any lifecycle event.
func TestMCPInjectionSessionNewShape(t *testing.T) {
	const secret = "mcp_supervisor_test_secret"

	capture := filepath.Join(t.TempDir(), "session-new.jsonl")
	var mu sync.Mutex
	var revoked []string
	h := newMCPHarness(t, supervisor.Options{
		MCPServers: func(_ context.Context, sessionID string, spec ports.SessionSpec) ([]map[string]any, error) {
			if sessionID == "" || spec.WorkspaceID != "default" || spec.EnvironmentID != "dev" {
				return nil, errors.New("unexpected session spec")
			}
			return []map[string]any{{
				"name":    "acp_prod",
				"command": "/usr/local/bin/acp-mcp",
				"args":    []string{"--url", "http://127.0.0.1:9090"},
				"env": []map[string]any{{
					"name":  "ACP_PROD_MCP_TOKEN",
					"value": secret,
				}},
			}}, nil
		},
		RevokeMCPToken: func(_ context.Context, sessionID string) {
			mu.Lock()
			revoked = append(revoked, sessionID)
			mu.Unlock()
		},
	}, os.Args[0], "-test.run=^TestHelperProcess$", "--", helperArg, "capture="+capture)

	ctx, cancel := testCtx(t)
	defer cancel()
	handle, err := h.sup.Ensure(ctx, h.spec)
	if err != nil {
		t.Fatalf("Ensure: %v", err)
	}
	got := readCapturedSessionNew(t, capture)
	if len(got.McpServers) != 1 {
		t.Fatalf("mcpServers len=%d want 1: %+v", len(got.McpServers), got.McpServers)
	}
	srv := got.McpServers[0]
	if srv.Name != "acp_prod" {
		t.Fatalf("name=%q want acp_prod", srv.Name)
	}
	if srv.Command != "/usr/local/bin/acp-mcp" {
		t.Fatalf("command=%q", srv.Command)
	}
	if len(srv.Args) != 2 || srv.Args[0] != "--url" || srv.Args[1] != "http://127.0.0.1:9090" {
		t.Fatalf("args=%q", srv.Args)
	}
	if len(srv.Env) != 1 || srv.Env[0].Name != "ACP_PROD_MCP_TOKEN" || srv.Env[0].Value != secret {
		t.Fatalf("env=%+v", srv.Env)
	}

	// The plaintext credential is never part of an emitted lifecycle event.
	events, _ := json.Marshal(h.log.dump())
	if strings.Contains(string(events), secret) {
		t.Fatalf("session event stream leaked the MCP token: %s", events)
	}

	if err := h.sup.Close(ctx, handle.SessionID); err != nil {
		t.Fatalf("Close: %v", err)
	}
	mu.Lock()
	closedRevoked := len(revoked)
	mu.Unlock()
	if closedRevoked != 1 || revoked[0] != handle.SessionID {
		t.Fatalf("revoked after Close = %v want [%s]", revoked, handle.SessionID)
	}

	// A second session that is still open is released by Shutdown.
	h2, err := h.sup.Ensure(ctx, h.spec)
	if err != nil {
		t.Fatalf("Ensure second: %v", err)
	}
	h.sup.Shutdown()
	mu.Lock()
	defer mu.Unlock()
	found := false
	for _, id := range revoked {
		if id == h2.SessionID {
			found = true
		}
	}
	if !found {
		t.Fatalf("Shutdown did not revoke session %s; revoked=%v", h2.SessionID, revoked)
	}
}

// TestMCPInjectionFailureFailsClosed proves an injection error becomes a typed
// handshake failure before any agent process is launched or session created.
func TestMCPInjectionFailureFailsClosed(t *testing.T) {
	var launched bool
	var revoked []string
	h := newMCPHarness(t, supervisor.Options{
		AgentSpec: func(spec ports.SessionSpec) ports.AgentSpec {
			launched = true
			return ports.AgentSpec{Adapter: "fake", Argv: []string{os.Args[0], "-test.run=^TestHelperProcess$", "--", helperArg}}
		},
		MCPServers: func(context.Context, string, ports.SessionSpec) ([]map[string]any, error) {
			return nil, errors.New("token store unavailable")
		},
		RevokeMCPToken: func(_ context.Context, sessionID string) {
			revoked = append(revoked, sessionID)
		},
	})

	ctx, cancel := testCtx(t)
	defer cancel()
	handle, err := h.sup.Ensure(ctx, h.spec)
	if err == nil {
		t.Fatalf("Ensure succeeded; want injection failure")
	}
	var pe *ports.Error
	if !errors.As(err, &pe) {
		t.Fatalf("err type %T want *ports.Error: %v", err, err)
	}
	if pe.Code != "agent_handshake_failed" || pe.HTTPStatus != 502 {
		t.Fatalf("typed error = %+v want agent_handshake_failed/502", pe)
	}
	if launched {
		t.Fatalf("agent process was launched despite injection failure")
	}
	if handle.Status != "failed" {
		t.Fatalf("handle status=%q want failed", handle.Status)
	}
	if got, _ := h.store.Get(handle.SessionID); got == nil || got.Status != "failed" {
		t.Fatalf("session status = %+v want failed", got)
	}
	events := h.log.dump()
	var failed bool
	for _, ev := range events {
		if ev.Type == "session.created" {
			t.Fatalf("session.created emitted after injection failure")
		}
		if ev.Type == "session.failed" && ev.Data["code"] == "agent_handshake_failed" {
			failed = true
		}
	}
	if !failed {
		t.Fatalf("missing session.failed agent_handshake_failed event: %+v", events)
	}
	if len(revoked) != 1 || revoked[0] != handle.SessionID {
		t.Fatalf("revoke after injection failure = %v want [%s]", revoked, handle.SessionID)
	}
}

func (h *mcpHarness) status(sessionID string) string {
	if rec, ok := h.store.Get(sessionID); ok {
		return rec.Status
	}
	return "<missing>"
}

// TestMCPInjectionRevokedOnTurnFailure covers the third terminal lifecycle: a
// turn that leaves the session failed releases the session-scoped credential.
func TestMCPInjectionRevokedOnTurnFailure(t *testing.T) {
	var mu sync.Mutex
	var revoked []string
	h := newMCPHarness(t, supervisor.Options{
		MCPServers: func(context.Context, string, ports.SessionSpec) ([]map[string]any, error) {
			return []map[string]any{{"name": "acp_prod", "command": "acp-mcp", "args": []string{"--url", "http://127.0.0.1:1"}, "env": []map[string]any{}}}, nil
		},
		RevokeMCPToken: func(_ context.Context, sessionID string) {
			mu.Lock()
			revoked = append(revoked, sessionID)
			mu.Unlock()
		},
	}, os.Args[0], "-test.run=^TestHelperProcess$", "--", helperArg, "crash=1")

	ctx, cancel := testCtx(t)
	defer cancel()
	handle, err := h.sup.Ensure(ctx, h.spec)
	if err != nil {
		t.Fatalf("Ensure: %v", err)
	}
	if _, err := h.sup.Prompt(ctx, handle.SessionID, ports.TurnInput{Text: "CRASH", Source: "api"}); err != nil {
		t.Fatalf("Prompt: %v", err)
	}
	if err := h.sup.AwaitIdle(ctx, handle.SessionID); err != nil {
		t.Fatalf("AwaitIdle: %v", err)
	}
	mu.Lock()
	defer mu.Unlock()
	found := false
	for _, id := range revoked {
		if id == handle.SessionID {
			found = true
		}
	}
	if !found {
		t.Fatalf("turn failure did not revoke session %s; revoked=%v status=%s events=%+v", handle.SessionID, revoked, h.status(handle.SessionID), h.log.dump())
	}
	if rec, ok := h.store.Get(handle.SessionID); !ok || rec.Status != "failed" {
		t.Fatalf("session status after crash = %+v want failed", rec)
	}
}

// TestMCPInjectionNilSeamSendsEmptyArray pins the backwards-compatible default:
// an unset seam still sends mcpServers:[] (never null/absent).
func TestMCPInjectionNilSeamSendsEmptyArray(t *testing.T) {
	capture := filepath.Join(t.TempDir(), "session-new.jsonl")
	h := newMCPHarness(t, supervisor.Options{}, os.Args[0], "-test.run=^TestHelperProcess$", "--", helperArg, "capture="+capture)
	ctx, cancel := testCtx(t)
	defer cancel()
	if _, err := h.sup.Ensure(ctx, h.spec); err != nil {
		t.Fatalf("Ensure: %v", err)
	}
	got := readCapturedSessionNew(t, capture)
	if got.McpServers == nil || len(got.McpServers) != 0 {
		t.Fatalf("mcpServers=%+v want empty array", got.McpServers)
	}
}

// mcpTestEntry builds the canonical reserved acp_prod server entry for a token.
func mcpTestEntry(token string) map[string]any {
	return map[string]any{
		"name":    "acp_prod",
		"command": "/usr/local/bin/acp-mcp",
		"args":    []string{"--url", "http://127.0.0.1:9090"},
		"env": []map[string]any{{
			"name":  "ACP_PROD_MCP_TOKEN",
			"value": token,
		}},
	}
}

// TestMCPInjectionResumeMintsFreshToken proves a suspended session is resumed
// with the reserved acp_prod server and a new credential: the previous token is
// revoked before the replacement is minted, and the plaintext stays out of the
// event stream.
func TestMCPInjectionResumeMintsFreshToken(t *testing.T) {
	newCapture := filepath.Join(t.TempDir(), "session-new.jsonl")
	resumeCapture := filepath.Join(t.TempDir(), "session-resume.jsonl")

	var mu sync.Mutex
	var seq []string
	mints := 0
	h := newMCPHarness(t, supervisor.Options{
		MCPServers: func(context.Context, string, ports.SessionSpec) ([]map[string]any, error) {
			mu.Lock()
			mints++
			n := mints
			seq = append(seq, fmt.Sprintf("mint:%d", n))
			mu.Unlock()
			return []map[string]any{mcpTestEntry(fmt.Sprintf("token-%d", n))}, nil
		},
		RevokeMCPToken: func(_ context.Context, sessionID string) {
			mu.Lock()
			seq = append(seq, "revoke:"+sessionID)
			mu.Unlock()
		},
	}, os.Args[0], "-test.run=^TestHelperProcess$", "--", helperArg,
		"resume=1", "resume-mcp=1", "capture="+newCapture, "resume-capture="+resumeCapture)

	ctx, cancel := testCtx(t)
	defer cancel()
	handle, err := h.sup.Ensure(ctx, h.spec)
	if err != nil {
		t.Fatalf("Ensure: %v", err)
	}
	if err := h.sup.Suspend(ctx, handle.SessionID); err != nil {
		t.Fatalf("Suspend: %v", err)
	}
	if err := h.sup.Resume(ctx, handle.SessionID); err != nil {
		t.Fatalf("Resume: %v", err)
	}

	got := readCapturedParams(t, resumeCapture)
	if len(got.McpServers) != 1 {
		t.Fatalf("resume mcpServers len=%d want 1: %+v", len(got.McpServers), got.McpServers)
	}
	srv := got.McpServers[0]
	if srv.Name != "acp_prod" {
		t.Fatalf("resume server name=%q want acp_prod", srv.Name)
	}
	if len(srv.Env) != 1 || srv.Env[0].Name != "ACP_PROD_MCP_TOKEN" {
		t.Fatalf("resume server env=%+v", srv.Env)
	}
	if srv.Env[0].Value != "token-2" {
		t.Fatalf("resume token=%q want a freshly minted token-2 (old token reused?)", srv.Env[0].Value)
	}

	mu.Lock()
	wantSeq := []string{"mint:1", "revoke:" + handle.SessionID, "mint:2"}
	if !reflect.DeepEqual(seq, wantSeq) {
		t.Fatalf("mint/revoke sequence=%v want %v", seq, wantSeq)
	}
	mu.Unlock()

	// The resumed credential never appears in a lifecycle event.
	events, _ := json.Marshal(h.log.dump())
	if strings.Contains(string(events), "token-2") || strings.Contains(string(events), "token-1") {
		t.Fatalf("session event stream leaked an MCP token: %s", events)
	}
}

// TestMCPInjectionResumeRejectedFailsClosed proves an agent that supports
// resume but rejects mcpServers cannot make the supervisor resume without the
// server: the resume fails typed, the fresh token is revoked, and the session
// is marked failed.
func TestMCPInjectionResumeRejectedFailsClosed(t *testing.T) {
	var mu sync.Mutex
	var seq []string
	mints := 0
	h := newMCPHarness(t, supervisor.Options{
		MCPServers: func(context.Context, string, ports.SessionSpec) ([]map[string]any, error) {
			mu.Lock()
			mints++
			n := mints
			seq = append(seq, fmt.Sprintf("mint:%d", n))
			mu.Unlock()
			return []map[string]any{mcpTestEntry(fmt.Sprintf("token-%d", n))}, nil
		},
		RevokeMCPToken: func(context.Context, string) {
			mu.Lock()
			seq = append(seq, "revoke")
			mu.Unlock()
		},
	}, os.Args[0], "-test.run=^TestHelperProcess$", "--", helperArg, "resume=1")

	ctx, cancel := testCtx(t)
	defer cancel()
	handle, err := h.sup.Ensure(ctx, h.spec)
	if err != nil {
		t.Fatalf("Ensure: %v", err)
	}
	if err := h.sup.Suspend(ctx, handle.SessionID); err != nil {
		t.Fatalf("Suspend: %v", err)
	}
	err = h.sup.Resume(ctx, handle.SessionID)
	if err == nil {
		t.Fatalf("Resume succeeded against an agent that rejects mcpServers")
	}
	var pe *ports.Error
	if !errors.As(err, &pe) {
		t.Fatalf("err type %T want *ports.Error: %v", err, err)
	}
	if pe.Code != "session_not_resumable" || pe.HTTPStatus != 409 {
		t.Fatalf("typed error=%+v want session_not_resumable/409", pe)
	}
	if strings.Contains(err.Error(), "token-2") {
		t.Fatalf("resume error leaked the injected token: %v", err)
	}
	if rec, ok := h.store.Get(handle.SessionID); !ok || rec.Status != "failed" {
		t.Fatalf("session after failed resume=%+v want failed", rec)
	}
	if pgid := h.sup.ProcessGroupID(handle.SessionID); pgid != 0 {
		t.Fatalf("failed resume left a process group %d", pgid)
	}

	mu.Lock()
	// Resume's error path also revokes as a safety net, so the terminal
	// credential is released twice (the callback is idempotent); what matters is
	// that the old token is revoked before mint:2 is created.
	wantSeq := []string{"mint:1", "revoke", "mint:2", "revoke", "revoke"}
	if !reflect.DeepEqual(seq, wantSeq) {
		t.Fatalf("mint/revoke sequence=%v want %v", seq, wantSeq)
	}
	mu.Unlock()
}

// legacyMCPAdapter models an adapter written before resume re-injection: it
// exposes only the base AgentAdapter method set.
type legacyMCPAdapter struct{ ports.AgentAdapter }

// TestMCPInjectionResumeUnsupportedAdapterFailsClosed proves the optional seam
// is mandatory when MCPServers is configured: no process is launched and the
// previous credential is released instead of resuming without acp_prod.
func TestMCPInjectionResumeUnsupportedAdapterFailsClosed(t *testing.T) {
	var revoked []string
	launches := 0
	argv := []string{os.Args[0], "-test.run=^TestHelperProcess$", "--", helperArg, "resume=1"}
	h := newMCPHarnessWithAdapter(t, legacyMCPAdapter{agent.NewAdapter("fake", nil)}, supervisor.Options{
		AgentSpec: func(spec ports.SessionSpec) ports.AgentSpec {
			launches++
			return ports.AgentSpec{Adapter: "fake", Argv: argv, CWD: spec.Workdir, AccessMode: spec.Mode}
		},
		MCPServers: func(context.Context, string, ports.SessionSpec) ([]map[string]any, error) {
			return []map[string]any{mcpTestEntry("token-1")}, nil
		},
		RevokeMCPToken: func(_ context.Context, sessionID string) {
			revoked = append(revoked, sessionID)
		},
	})

	ctx, cancel := testCtx(t)
	defer cancel()
	handle, err := h.sup.Ensure(ctx, h.spec)
	if err != nil {
		t.Fatalf("Ensure: %v", err)
	}
	if launches != 1 {
		t.Fatalf("launches after Ensure=%d want 1", launches)
	}
	if err := h.sup.Suspend(ctx, handle.SessionID); err != nil {
		t.Fatalf("Suspend: %v", err)
	}
	err = h.sup.Resume(ctx, handle.SessionID)
	if err == nil {
		t.Fatalf("Resume succeeded on an adapter without MCP resume support")
	}
	var pe *ports.Error
	if !errors.As(err, &pe) || pe.Code != "agent_handshake_failed" || pe.HTTPStatus != 502 {
		t.Fatalf("err=%v want typed agent_handshake_failed/502", err)
	}
	if launches != 1 {
		t.Fatalf("failed resume launched the agent (%d launches)", launches)
	}
	if len(revoked) == 0 || revoked[0] != handle.SessionID {
		t.Fatalf("previous credential not revoked on unsupported resume: %v", revoked)
	}
	if rec, ok := h.store.Get(handle.SessionID); !ok || rec.Status != "failed" {
		t.Fatalf("session after unsupported resume=%+v want failed", rec)
	}
}

// TestMCPInjectionResumeLoadFallbackCarriesServers proves the session/load
// fallback sends the same server set instead of a plain load.
func TestMCPInjectionResumeLoadFallbackCarriesServers(t *testing.T) {
	loadCapture := filepath.Join(t.TempDir(), "session-load.jsonl")
	h := newMCPHarness(t, supervisor.Options{
		MCPServers: func(context.Context, string, ports.SessionSpec) ([]map[string]any, error) {
			return []map[string]any{mcpTestEntry("load-token")}, nil
		},
		RevokeMCPToken: func(context.Context, string) {},
	}, os.Args[0], "-test.run=^TestHelperProcess$", "--", helperArg,
		"load=1", "load-mcp=1", "load-capture="+loadCapture)

	ctx, cancel := testCtx(t)
	defer cancel()
	handle, err := h.sup.Ensure(ctx, h.spec)
	if err != nil {
		t.Fatalf("Ensure: %v", err)
	}
	if err := h.sup.Suspend(ctx, handle.SessionID); err != nil {
		t.Fatalf("Suspend: %v", err)
	}
	if err := h.sup.Resume(ctx, handle.SessionID); err != nil {
		t.Fatalf("Resume via load fallback: %v", err)
	}
	got := readCapturedParams(t, loadCapture)
	if len(got.McpServers) != 1 || got.McpServers[0].Name != "acp_prod" {
		t.Fatalf("load mcpServers=%+v want one acp_prod", got.McpServers)
	}
	if len(got.McpServers[0].Env) != 1 || got.McpServers[0].Env[0].Value != "load-token" {
		t.Fatalf("load token=%+v want load-token", got.McpServers[0].Env)
	}
}

// TestMCPInjectionResumeNilSeamUnchanged pins the compatibility default: with
// MCPServers nil the old adapter.Resume path is used and no mcpServers field is
// sent on session/resume.
func TestMCPInjectionResumeNilSeamUnchanged(t *testing.T) {
	resumeCapture := filepath.Join(t.TempDir(), "session-resume.jsonl")
	h := newMCPHarness(t, supervisor.Options{}, os.Args[0], "-test.run=^TestHelperProcess$", "--", helperArg,
		"resume=1", "resume-capture="+resumeCapture)

	ctx, cancel := testCtx(t)
	defer cancel()
	handle, err := h.sup.Ensure(ctx, h.spec)
	if err != nil {
		t.Fatalf("Ensure: %v", err)
	}
	if err := h.sup.Suspend(ctx, handle.SessionID); err != nil {
		t.Fatalf("Suspend: %v", err)
	}
	if err := h.sup.Resume(ctx, handle.SessionID); err != nil {
		t.Fatalf("Resume: %v", err)
	}
	fields := readCapturedFields(t, resumeCapture)
	if _, ok := fields["mcpServers"]; ok {
		t.Fatalf("nil seam sent mcpServers on resume: %v", fields)
	}
}
