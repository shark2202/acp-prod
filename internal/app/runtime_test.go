package app_test

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"acpprod/internal/app"
	"acpprod/internal/ports"
	"acpprod/internal/supervisor"
	"acpprod/internal/testkit/fakeagent"
	turn "acpprod/internal/turn-queue"
)

const (
	helperArg = "__acp_runtime_fake_agent__"
	apiToken  = "runtime-test-token"
)

// TestHelperProcess re-execs the test binary as a fake ACP agent when launched
// with helperArg, giving the supervisor a real subprocess without a separate
// binary (same pattern as the supervisor package tests).
func TestHelperProcess(t *testing.T) {
	if hasArg(channelPluginHelperArg) {
		runChannelPluginHelper()
		return
	}
	if !hasArg(helperArg) {
		return
	}
	srv := fakeagent.New()
	for _, a := range os.Args {
		switch {
		case a == "resume=1":
			srv.SupportResume = true
		case a == "resume-mcp=1":
			srv.SupportResumeMCP = true
		case a == "load=1":
			srv.SupportLoad = true
		case a == "load-mcp=1":
			srv.SupportLoadMCP = true
		case strings.HasPrefix(a, "delay="):
			if d, err := time.ParseDuration(strings.TrimPrefix(a, "delay=")); err == nil {
				srv.PromptDelay = d
			}
		case strings.HasPrefix(a, "first-token-delay="):
			if d, err := time.ParseDuration(strings.TrimPrefix(a, "first-token-delay=")); err == nil {
				srv.FirstTokenDelay = d
			}
		case strings.HasPrefix(a, "perm="):
			if len(srv.Script) > 0 {
				srv.Script[0].PermissionKind = strings.TrimPrefix(a, "perm=")
			}
		case strings.HasPrefix(a, "perm2="):
			// Append a second scripted prompt that also asks for permission, so
			// a test can compare decisions before/after a runtime policy PATCH.
			srv.Script = append(srv.Script, fakeagent.PromptResult{
				StopReason: "end_turn", OutputText: "fake reply 2", InputTokens: 1, OutputTokens: 2,
				PermissionKind: strings.TrimPrefix(a, "perm2="),
			})
		case strings.HasPrefix(a, "stop="):
			if len(srv.Script) > 0 {
				srv.Script[0].StopReason = strings.TrimPrefix(a, "stop=")
			}
		case strings.HasPrefix(a, "context="):
			parts := strings.SplitN(strings.TrimPrefix(a, "context="), "/", 2)
			if len(parts) == 2 {
				if used, err := strconv.ParseInt(parts[0], 10, 64); err == nil {
					if size, err := strconv.ParseInt(parts[1], 10, 64); err == nil {
						srv.ContextUsed, srv.ContextSize = used, size
					}
				}
			}
		case a == "omit-usage=1":
			srv.OmitUsage = true
		case a == "crash=1":
			srv.CrashOnPrompt = true
		case strings.HasPrefix(a, "capture="):
			srv.CapturePath = strings.TrimPrefix(a, "capture=")
		case strings.HasPrefix(a, "resume-capture="):
			srv.CaptureResumePath = strings.TrimPrefix(a, "resume-capture=")
		case strings.HasPrefix(a, "load-capture="):
			srv.CaptureLoadPath = strings.TrimPrefix(a, "load-capture=")
		}
	}
	if err := srv.Serve(context.Background(), os.Stdin, os.Stdout); errors.Is(err, fakeagent.ErrCrashed) {
		// Simulate an agent process dying mid-turn: exit non-zero without ever
		// writing the session/prompt response.
		os.Exit(7)
	}
	os.Exit(0)
}

func hasArg(want string) bool {
	for _, a := range os.Args {
		if a == want {
			return true
		}
	}
	return false
}

func helperArgv(mode ...string) []string {
	return append([]string{os.Args[0], "-test.run=^TestHelperProcess$", "--", helperArg}, mode...)
}

// startRuntime builds a fully wired Access+Runtime and serves it over httptest.
func startRuntime(t *testing.T, dbPath string, argv []string) (*app.Access, *app.Runtime, *httptest.Server) {
	t.Helper()
	return startRuntimeOpts(t, dbPath, argv, supervisor.Options{})
}

// startRuntimeOpts is startRuntime with injected supervisor.Options so a test
// can exercise the permission path (e.g. an interactive decider).
func startRuntimeOpts(t *testing.T, dbPath string, argv []string, sup supervisor.Options) (*app.Access, *app.Runtime, *httptest.Server) {
	t.Helper()
	return startRuntimeFull(t, dbPath, argv, sup, "")
}

// startRuntimeConfig starts a runtime whose authoritative file config lives in
// configDir, so the file→trigger projection (A2-5) can be exercised end to end.
func startRuntimeConfig(t *testing.T, dbPath string, argv []string, configDir string) (*app.Access, *app.Runtime, *httptest.Server) {
	t.Helper()
	return startRuntimeFull(t, dbPath, argv, supervisor.Options{}, configDir)
}

func startRuntimeFull(t *testing.T, dbPath string, argv []string, sup supervisor.Options, configDir string) (*app.Access, *app.Runtime, *httptest.Server) {
	t.Helper()
	return startRuntimeWithConfig(t, app.RuntimeConfig{
		DBPath:     dbPath,
		AgentKey:   "fake",
		AgentArgv:  argv,
		Supervisor: sup,
		ConfigDir:  configDir,
	})
}

// startRuntimeWithConfig starts a runtime from an explicit config so a test can
// tune capacity knobs (e.g. the per-subscription event buffer).
func startRuntimeWithConfig(t *testing.T, cfg app.RuntimeConfig) (*app.Access, *app.Runtime, *httptest.Server) {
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
	rt, err := app.NewRuntime(context.Background(), cfg)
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

func authReq(t *testing.T, method, url string, body any) *http.Request {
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
	req.Header.Set("Authorization", "Bearer "+apiToken)
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	return req
}

func callJSON(t *testing.T, req *http.Request, wantStatus int) map[string]any {
	t.Helper()
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("%s %s: %v", req.Method, req.URL, err)
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(resp.Body)
	if resp.StatusCode != wantStatus {
		t.Fatalf("%s %s status=%d want %d body=%s", req.Method, req.URL, resp.StatusCode, wantStatus, raw)
	}
	var out map[string]any
	if len(raw) > 0 {
		_ = json.Unmarshal(raw, &out)
	}
	return out
}

// TestRuntimeE2E drives the real access plane over the real runtime: create a
// session, run two turns, cancel a third, and confirm the SSE stream delivers
// monotonically increasing seqs.
func TestRuntimeE2E(t *testing.T) {
	_, rt, srv := startRuntime(t, filepath.Join(t.TempDir(), "acp.db"), helperArgv("resume=1", "delay=500ms"))
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()

	// 1. Create a session.
	created := callJSON(t, authReq(t, "POST", srv.URL+"/v1/sessions", map[string]any{
		"agent": "fake",
	}), http.StatusCreated)
	sid, _ := created["session_id"].(string)
	if sid == "" {
		t.Fatalf("no session_id in %v", created)
	}

	// 2. Open the SSE stream (live) AFTER the session exists but BEFORE turns.
	sseCtx, sseCancel := context.WithCancel(context.Background())
	defer sseCancel()
	sseReq := authReq(t, "GET", srv.URL+"/v1/sessions/"+sid+"/events", nil)
	sseReq = sseReq.WithContext(sseCtx)
	sseResp, err := (&http.Client{}).Do(sseReq)
	if err != nil {
		t.Fatalf("open SSE: %v", err)
	}
	defer sseResp.Body.Close()
	if sseResp.StatusCode != http.StatusOK {
		t.Fatalf("SSE status=%d", sseResp.StatusCode)
	}
	seqs := make(chan uint64, 32)
	go streamSeqs(sseResp.Body, seqs)

	// 3. Two turns must actually execute through the supervisor.
	for i := 0; i < 2; i++ {
		out := callJSON(t, authReq(t, "POST", srv.URL+"/v1/sessions/"+sid+"/turns", map[string]any{
			"text": fmt.Sprintf("turn %d", i+1),
		}), http.StatusAccepted)
		if out["turn_id"] == "" {
			t.Fatalf("turn %d: no turn_id in %v", i+1, out)
		}
	}
	awaitIdle(t, ctx, rt, sid)

	snap, err := rt.Core.Snapshot(ctx, sid)
	if err != nil {
		t.Fatalf("snapshot: %v", err)
	}
	if snap.Usage.Turns < 2 {
		t.Fatalf("usage.turns=%d want>=2 (turns did not execute)", snap.Usage.Turns)
	}

	// 4. A third long turn is cancelled while active.
	cancelled := callJSON(t, authReq(t, "POST", srv.URL+"/v1/sessions/"+sid+"/turns", map[string]any{
		"text": "long turn",
	}), http.StatusAccepted)
	turnID, _ := cancelled["turn_id"].(string)
	waitActive(t, ctx, rt, sid, turnID)
	callJSON(t, authReq(t, "POST", srv.URL+"/v1/turns/"+turnID+"/cancel", nil), http.StatusOK)
	awaitIdle(t, ctx, rt, sid)
	if st, _ := rt.Queue.Status(turnID); st != turn.StatusCancelled {
		t.Fatalf("cancelled turn status=%q want %q", st, turn.StatusCancelled)
	}

	// 5. The SSE stream delivered increasing, non-zero seqs.
	got := collectSeqs(t, seqs, 3)
	for i := 1; i < len(got); i++ {
		if got[i] <= got[i-1] {
			t.Fatalf("SSE seqs not strictly increasing: %v", got)
		}
	}
	if got[0] == 0 {
		t.Fatalf("SSE seqs contain zero: %v", got)
	}

	// 6. The session is durably persisted to agent_session (A1-5 recovery).
	rec, ok := rt.Core.Store().Get(sid)
	if !ok {
		t.Fatal("session missing from supervisor store")
	}
	var acp string
	if err := rt.DB.QueryRow(
		`SELECT COALESCE(acp_session_id, '') FROM agent_session WHERE id = ?`, sid).Scan(&acp); err != nil {
		t.Fatalf("agent_session row missing: %v", err)
	}
	if acp == "" || acp != rec.AcpSessionID {
		t.Fatalf("persisted acp_session_id=%q store=%q", acp, rec.AcpSessionID)
	}
}

// TestRuntimeSSEResumeNoSkip verifies A1-2 resume against the real SQLite event
// log through the real HTTP access plane: reopening the stream with Last-Event-ID
// =N must deliver N's immediate successor first (no skip), then everything after
// it, exactly once (no duplicate, no over-replay). A fake EventLog masks the
// off-by-one that this test exists to catch, so it intentionally uses the real
// log wired by NewRuntime.
func TestRuntimeSSEResumeNoSkip(t *testing.T) {
	_, rt, srv := startRuntime(t, filepath.Join(t.TempDir(), "acp.db"), helperArgv("resume=1", "delay=10ms"))
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()

	created := callJSON(t, authReq(t, "POST", srv.URL+"/v1/sessions", map[string]any{
		"agent": "fake",
	}), http.StatusCreated)
	sid, _ := created["session_id"].(string)
	if sid == "" {
		t.Fatalf("no session_id in %v", created)
	}
	for i := 0; i < 2; i++ {
		callJSON(t, authReq(t, "POST", srv.URL+"/v1/sessions/"+sid+"/turns", map[string]any{
			"text": fmt.Sprintf("turn %d", i+1),
		}), http.StatusAccepted)
	}
	awaitIdle(t, ctx, rt, sid)

	// Every event durably persisted for this session, in seq order.
	events, _, err := rt.EventLog.Read(ctx, 0, 1000, ports.Filter{SessionID: sid})
	if err != nil {
		t.Fatalf("read event log: %v", err)
	}
	if len(events) < 4 {
		t.Fatalf("expected several session events, got %d", len(events))
	}

	// Resume from a mid-stream cursor; the expected delivery is exactly the
	// session events strictly after it, in order.
	resumeAt := events[len(events)/2].Seq
	var want []uint64
	for _, e := range events {
		if e.Seq > resumeAt {
			want = append(want, e.Seq)
		}
	}
	if len(want) == 0 {
		t.Fatalf("need events after resume cursor %d", resumeAt)
	}

	sseCtx, sseCancel := context.WithCancel(context.Background())
	defer sseCancel()
	req := authReq(t, "GET", srv.URL+"/v1/sessions/"+sid+"/events", nil)
	req.Header.Set("Last-Event-ID", strconv.FormatUint(resumeAt, 10))
	req = req.WithContext(sseCtx)
	resp, err := (&http.Client{}).Do(req)
	if err != nil {
		t.Fatalf("open SSE: %v", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("SSE status=%d", resp.StatusCode)
	}
	seqs := make(chan uint64, 32)
	go streamSeqs(resp.Body, seqs)

	got := collectSeqs(t, seqs, len(want))
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("resume from %d: got=%v want=%v (skip/duplicate at index %d: %d vs %d)",
				resumeAt, got, want, i, got[i], want[i])
		}
	}
}

// TestRuntimeSSEResumeLargeBacklogNoLoss regresses the silent-loss bug the
// verifier reproduced: a resume whose replay window exceeds the per-subscription
// channel (1024 slots) must still deliver every event after the cursor, in order,
// with no loss (design §4/§7, E3/E4). It appends a backlog far larger than the
// channel and drives the real SQLite log through the real HTTP SSE plane, so the
// async, consumer-paced replay is actually exercised — a bounded trySend would
// truncate the tail.
func TestRuntimeSSEResumeLargeBacklogNoLoss(t *testing.T) {
	// A 1500-event replay must not be classified as a slow consumer: that path is
	// the documented lag/resync behaviour (FR-E4, ACC-83), and letting it trigger
	// made this test depend on socket speed. Give the subscription headroom.
	_, rt, srv := startRuntimeWithConfig(t, app.RuntimeConfig{
		DBPath:         filepath.Join(t.TempDir(), "acp.db"),
		AgentKey:       "fake",
		AgentArgv:      helperArgv("resume=1", "delay=10ms"),
		EventSubBuffer: 8192,
	})
	ctx, cancel := context.WithTimeout(context.Background(), 40*time.Second)
	defer cancel()

	created := callJSON(t, authReq(t, "POST", srv.URL+"/v1/sessions", map[string]any{
		"agent": "fake",
	}), http.StatusCreated)
	sid, _ := created["session_id"].(string)
	if sid == "" {
		t.Fatalf("no session_id in %v", created)
	}

	// A backlog far larger than subBuffer (1024), committed before the stream
	// opens, so replay must page it all out.
	const backlog = 1500
	batch := make([]ports.Event, backlog)
	for i := range batch {
		batch[i] = ports.Event{
			WorkspaceID: "default", EnvironmentID: "dev", SessionID: sid,
			Type: "turn.progress", Data: map[string]any{"i": i},
		}
	}
	if _, err := rt.EventLog.Append(ctx, batch); err != nil {
		t.Fatalf("append backlog: %v", err)
	}

	// Gather every event durably persisted for this session. Read caps a page at
	// 1000, so page by cursor.
	filter := ports.Filter{SessionID: sid}
	var all []ports.Event
	cursor := uint64(0)
	for {
		evs, next, err := rt.EventLog.Read(ctx, cursor, 1000, filter)
		if err != nil {
			t.Fatalf("read event log: %v", err)
		}
		all = append(all, evs...)
		if len(evs) < 1000 {
			break
		}
		cursor = next + 1
	}
	if len(all) < 2 {
		t.Fatalf("expected session events, got %d", len(all))
	}
	resumeAt := all[0].Seq
	var want []uint64
	for _, e := range all {
		if e.Seq > resumeAt {
			want = append(want, e.Seq)
		}
	}
	if len(want) <= 1024 {
		t.Fatalf("backlog %d not large enough to regress truncation", len(want))
	}

	sseCtx, sseCancel := context.WithCancel(context.Background())
	defer sseCancel()
	req := authReq(t, "GET", srv.URL+"/v1/sessions/"+sid+"/events", nil)
	req.Header.Set("Last-Event-ID", strconv.FormatUint(resumeAt, 10))
	req = req.WithContext(sseCtx)
	resp, err := (&http.Client{}).Do(req)
	if err != nil {
		t.Fatalf("open SSE: %v", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("SSE status=%d", resp.StatusCode)
	}
	seqs := make(chan uint64, 64)
	go streamSeqs(resp.Body, seqs)

	got := collectSeqs(t, seqs, len(want), 30*time.Second)
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("large-backlog resume from %d: got[%d]=%d want %d (loss/dup/reorder); got=%d events, want=%d",
				resumeAt, i, got[i], want[i], len(got), len(want))
		}
	}
}

// TestRuntimeRestartRecovers verifies A1-5: a session persisted by one runtime
// is restored and resumed (never silently recreated) by the next.
func TestRuntimeRestartRecovers(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	dbPath := filepath.Join(t.TempDir(), "acp.db")
	argv := helperArgv("resume=1", "delay=10ms")

	_, rt1, _ := startRuntime(t, dbPath, argv)
	h, err := rt1.Supervisor.Ensure(ctx, ports.SessionSpec{
		WorkspaceID: "default", EnvironmentID: "dev", AgentKey: "fake", Mode: "managed",
	})
	if err != nil {
		t.Fatalf("Ensure: %v", err)
	}
	rec1, ok := rt1.Core.Store().Get(h.SessionID)
	if !ok || rec1.AcpSessionID == "" {
		t.Fatal("no persisted acp_session_id after Ensure")
	}
	acpBefore := rec1.AcpSessionID
	rt1.Close() // simulate process/node restart (kills agents, closes DB)

	_, rt2, _ := startRuntime(t, dbPath, argv)
	restored, ok := rt2.Core.Store().Get(h.SessionID)
	if !ok || restored.AcpSessionID != acpBefore {
		t.Fatalf("session not restored: ok=%v acp=%q want %q", ok, restored.AcpSessionID, acpBefore)
	}
	tid, err := rt2.Supervisor.Prompt(ctx, h.SessionID, ports.TurnInput{Text: "after restart", Source: "api"})
	if err != nil {
		t.Fatalf("Prompt after restart: %v", err)
	}
	awaitIdle(t, ctx, rt2, h.SessionID)
	if st, _ := rt2.Queue.Status(string(tid)); st != turn.StatusSucceeded {
		t.Fatalf("turn after restart status=%q want succeeded", st)
	}
	if after, _ := rt2.Core.Store().Get(h.SessionID); after != nil && after.AcpSessionID != acpBefore {
		t.Fatalf("restart changed acp_session_id %q -> %q (silent new session)", acpBefore, after.AcpSessionID)
	}

	// A freshly created session must not reuse a restored id (a process-local
	// counter would collide with sess_1..sess_N).
	h2, err := rt2.Supervisor.Ensure(ctx, ports.SessionSpec{
		WorkspaceID: "default", EnvironmentID: "dev", AgentKey: "fake", Mode: "managed",
	})
	if err != nil {
		t.Fatalf("Ensure after restart: %v", err)
	}
	if h2.SessionID == h.SessionID {
		t.Fatalf("new session reused restored id %q", h.SessionID)
	}
	_ = rt2.Supervisor.Close(context.Background(), h2.SessionID)
}

// TestRuntimeRestartNotResumable verifies A1-5's explicit-failure branch: when
// the agent cannot resume, the turn fails and the session id is unchanged (no
// silent new session).
func TestRuntimeRestartNotResumable(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	dbPath := filepath.Join(t.TempDir(), "acp.db")

	_, rt1, _ := startRuntime(t, dbPath, helperArgv("resume=1", "delay=10ms"))
	h, err := rt1.Supervisor.Ensure(ctx, ports.SessionSpec{
		WorkspaceID: "default", EnvironmentID: "dev", AgentKey: "fake", Mode: "managed",
	})
	if err != nil {
		t.Fatalf("Ensure: %v", err)
	}
	rec1, ok := rt1.Core.Store().Get(h.SessionID)
	if !ok {
		t.Fatalf("session %s missing after Ensure", h.SessionID)
	}
	acpBefore := rec1.AcpSessionID
	rt1.Close()

	// Restarted agent supports neither resume nor load.
	_, rt2, _ := startRuntime(t, dbPath, helperArgv("delay=10ms"))
	tid, err := rt2.Supervisor.Prompt(ctx, h.SessionID, ports.TurnInput{Text: "after restart", Source: "api"})
	if err != nil {
		t.Fatalf("Prompt: %v", err)
	}
	awaitIdle(t, ctx, rt2, h.SessionID)
	if st, _ := rt2.Queue.Status(string(tid)); st != turn.StatusFailed {
		t.Fatalf("non-resumable turn status=%q want failed", st)
	}
	if after, _ := rt2.Core.Store().Get(h.SessionID); after != nil && after.AcpSessionID != acpBefore {
		t.Fatalf("failure changed acp_session_id %q -> %q (silent new session)", acpBefore, after.AcpSessionID)
	}
}

func streamSeqs(body io.Reader, out chan<- uint64) {
	defer close(out)
	sc := bufio.NewScanner(body)
	for sc.Scan() {
		line := sc.Text()
		if strings.HasPrefix(line, "id: ") {
			if n, err := strconv.ParseUint(strings.TrimSpace(line[len("id: "):]), 10, 64); err == nil {
				out <- n
			}
		}
	}
}

func collectSeqs(t *testing.T, ch <-chan uint64, want int, timeout ...time.Duration) []uint64 {
	t.Helper()
	var got []uint64
	d := 8 * time.Second
	if len(timeout) > 0 && timeout[0] > 0 {
		d = timeout[0]
	}
	deadline := time.After(d)
	for len(got) < want {
		select {
		case n, ok := <-ch:
			if !ok {
				t.Fatalf("SSE stream closed after %d seqs: %v", len(got), got)
			}
			got = append(got, n)
		case <-deadline:
			t.Fatalf("timed out waiting for %d SSE seqs, got %v", want, got)
		}
	}
	return got
}

func awaitIdle(t *testing.T, ctx context.Context, rt *app.Runtime, sid string) {
	t.Helper()
	if err := rt.Core.AwaitIdle(ctx, sid); err != nil {
		t.Fatalf("AwaitIdle(%s): %v", sid, err)
	}
}

func waitActive(t *testing.T, ctx context.Context, rt *app.Runtime, sid, turnID string) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		if err := ctx.Err(); err != nil {
			t.Fatalf("waitActive: %v", err)
		}
		if id, ok := rt.Core.ActiveTurn(sid); ok && id == turnID {
			return
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatalf("turn %s never became active", turnID)
}

// TestRuntimeRequiresAuth proves the runtime-backed server still fails closed
// without a token (401) and that session creation is wired, not degrading to
// 501, once a valid token is presented (A1-2 / A1-S3b).
func TestRuntimeRequiresAuth(t *testing.T) {
	_, _, srv := startRuntime(t, filepath.Join(t.TempDir(), "acp.db"), helperArgv("resume=1"))

	resp, err := http.Post(srv.URL+"/v1/sessions", "application/json", strings.NewReader(`{"agent":"fake"}`))
	if err != nil {
		t.Fatalf("unauthenticated POST: %v", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("unauthenticated status=%d want 401", resp.StatusCode)
	}

	created := callJSON(t, authReq(t, "POST", srv.URL+"/v1/sessions", map[string]any{"agent": "fake"}), http.StatusCreated)
	if created["session_id"] == "" {
		t.Fatalf("authenticated create returned no session_id: %v", created)
	}
}

// TestRuntimeWiresPermissionPolicy proves authn.ResolvePermission is the live
// runtime decider (A1-3): an interactive, approve-reads read request is allowed,
// which only holds when the composition root injected ResolvePermission. The
// supervisor's built-in default decider denies everything, so it fails here if
// the wiring is missing.
func TestRuntimeWiresPermissionPolicy(t *testing.T) {
	_, rt, srv := startRuntimeOpts(t, filepath.Join(t.TempDir(), "acp.db"),
		helperArgv("resume=1", "perm=read"),
		supervisor.Options{Interactive: func(string) bool { return true }})
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()

	created := callJSON(t, authReq(t, "POST", srv.URL+"/v1/sessions", map[string]any{
		"agent":             "fake",
		"permission_policy": "approve-reads",
	}), http.StatusCreated)
	sid, _ := created["session_id"].(string)
	if sid == "" {
		t.Fatalf("no session_id in %v", created)
	}
	callJSON(t, authReq(t, "POST", srv.URL+"/v1/sessions/"+sid+"/turns", map[string]any{
		"text": "read something",
	}), http.StatusAccepted)
	awaitIdle(t, ctx, rt, sid)

	deadline := time.Now().Add(5 * time.Second)
	for {
		events, _, err := rt.EventLog.Read(ctx, 0, 500, ports.Filter{})
		if err != nil {
			t.Fatalf("read event log: %v", err)
		}
		for _, ev := range events {
			if ev.Type == "approval.resolved" && ev.Data["class"] == "read" && ev.Data["verdict"] == "allow" {
				return
			}
		}
		if time.Now().After(deadline) {
			t.Fatalf("no allow approval.resolved event after %d events; ResolvePermission may not be wired", len(events))
		}
		time.Sleep(10 * time.Millisecond)
	}
}

// TestRuntimeRestartRestoresAndAvoidsIDCollision covers A1-5: after a restart on
// the same DB the previous session is restored and queryable, and a newly
// created session gets an id that collides with none of the restored ids (the
// supervisor's process-local counter would reuse sess_1 and clobber the row).
func TestRuntimeRestartRestoresAndAvoidsIDCollision(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	dbPath := filepath.Join(t.TempDir(), "acp.db")
	argv := helperArgv("resume=1", "delay=10ms")
	spec := ports.SessionSpec{WorkspaceID: "default", EnvironmentID: "dev", AgentKey: "fake", Mode: "managed"}

	_, rt1, _ := startRuntime(t, dbPath, argv)
	h1, err := rt1.Supervisor.Ensure(ctx, spec)
	if err != nil {
		t.Fatalf("Ensure rt1: %v", err)
	}
	oldID := h1.SessionID
	rec1, ok := rt1.Core.Store().Get(oldID)
	if !ok || rec1.AcpSessionID == "" {
		t.Fatalf("session not persisted before restart: ok=%v", ok)
	}
	acpBefore := rec1.AcpSessionID
	rt1.Close()

	_, rt2, _ := startRuntime(t, dbPath, argv)
	if _, ok := rt2.Core.Store().Get(oldID); !ok {
		t.Fatalf("restored session %s missing from store after restart", oldID)
	}
	if _, err := rt2.Supervisor.Snapshot(ctx, oldID); err != nil {
		t.Fatalf("Snapshot restored %s: %v", oldID, err)
	}

	h2, err := rt2.Supervisor.Ensure(ctx, spec)
	if err != nil {
		t.Fatalf("Ensure rt2: %v", err)
	}
	if h2.SessionID == oldID {
		t.Fatalf("new session reused restored id %q (collision)", oldID)
	}
	// The restored row must be untouched by the new create.
	rec2, ok := rt2.Core.Store().Get(oldID)
	if !ok {
		t.Fatalf("creating a new session clobbered restored %s", oldID)
	}
	if rec2.AcpSessionID != acpBefore {
		t.Fatalf("restored acp_session_id changed %q -> %q", acpBefore, rec2.AcpSessionID)
	}
}
