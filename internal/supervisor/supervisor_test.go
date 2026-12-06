package supervisor_test

import (
	"context"
	"errors"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	agent "acpprod/internal/agent-adapter"
	"acpprod/internal/ports"
	"acpprod/internal/supervisor"
	"acpprod/internal/testkit/fakeagent"
	turn "acpprod/internal/turn-queue"
)

const helperArg = "__acp_fake_agent__"

// TestHelperProcess re-execs the test binary as a fake ACP agent when invoked
// with helperArg. This gives the supervisor a real subprocess (real process
// group, real pipes) without building a separate binary.
func TestHelperProcess(t *testing.T) {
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
		case a == "config=1":
			srv.SupportConfigOptions = true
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
		case strings.HasPrefix(a, "capture="):
			srv.CapturePath = strings.TrimPrefix(a, "capture=")
		case strings.HasPrefix(a, "resume-capture="):
			srv.CaptureResumePath = strings.TrimPrefix(a, "resume-capture=")
		case strings.HasPrefix(a, "load-capture="):
			srv.CaptureLoadPath = strings.TrimPrefix(a, "load-capture=")
		case a == "crash=1":
			srv.CrashOnPrompt = true
		}
	}
	_ = srv.Serve(context.Background(), os.Stdin, os.Stdout)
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

type harness struct {
	sup   *supervisor.Supervisor
	q     *turn.Queue
	store *supervisor.Store
	spec  ports.SessionSpec
}

func newHarness(t *testing.T, mode ...string) *harness {
	t.Helper()
	return newHarnessShared(t, supervisor.NewStore(), mode...)
}

func newHarnessShared(t *testing.T, store *supervisor.Store, mode ...string) *harness {
	t.Helper()
	q := turn.New(turn.Options{Gate: store, RetryAfter: 100 * time.Millisecond})
	return newHarnessOn(t, store, q, mode...)
}

func newHarnessOn(t *testing.T, store *supervisor.Store, q *turn.Queue, mode ...string) *harness {
	t.Helper()
	argv := append([]string{os.Args[0], "-test.run=^TestHelperProcess$", "--", helperArg}, mode...)
	opts := supervisor.Options{
		AgentSpec: func(spec ports.SessionSpec) ports.AgentSpec {
			return ports.AgentSpec{Adapter: "fake", Argv: argv, CWD: spec.Workdir, AccessMode: spec.Mode}
		},
		TurnTimeout: 10 * time.Second,
		CancelGrace: 200 * time.Millisecond,
		OpTimeout:   10 * time.Second,
		LeaseTTL:    time.Minute,
	}
	sup := supervisor.New(agent.NewAdapter("fake", nil), q, store, opts)
	t.Cleanup(sup.Shutdown)
	return &harness{
		sup:   sup,
		q:     q,
		store: store,
		spec: ports.SessionSpec{
			AgentKey:         "fake",
			Workdir:          t.TempDir(),
			Mode:             "managed",
			PermissionPolicy: "approve-reads",
		},
	}
}

func testCtx(t *testing.T) (context.Context, context.CancelFunc) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 25*time.Second)
	t.Cleanup(cancel)
	return ctx, cancel
}

func ensure(t *testing.T, h *harness, ctx context.Context) string {
	t.Helper()
	handle, err := h.sup.Ensure(ctx, h.spec)
	if err != nil {
		t.Fatalf("Ensure: %v", err)
	}
	return handle.SessionID
}

func runTurn(t *testing.T, h *harness, ctx context.Context, sid, text string) ports.TurnID {
	t.Helper()
	id, err := h.sup.Prompt(ctx, sid, ports.TurnInput{Text: text, Source: "api"})
	if err != nil {
		t.Fatalf("Prompt(%q): %v", text, err)
	}
	if err := h.sup.AwaitIdle(ctx, sid); err != nil {
		t.Fatalf("AwaitIdle after %q: %v", text, err)
	}
	st, _ := h.q.Status(string(id))
	if st != turn.StatusSucceeded {
		t.Fatalf("turn %s status=%q want succeeded", id, st)
	}
	return id
}

// A1-1: create → two turns → cancel → reclaim → resume → converse again.
func TestA1_1_FullLifecycle(t *testing.T) {
	ctx, _ := testCtx(t)
	h := newHarness(t, "resume=1", "delay=250ms")
	sid := ensure(t, h, ctx)
	defer func() { _ = h.sup.Close(context.Background(), sid) }()

	if acp := mustGet(t, h.store, sid).AcpSessionID; acp == "" {
		t.Fatal("session created without acp_session_id")
	}

	runTurn(t, h, ctx, sid, "first")
	runTurn(t, h, ctx, sid, "second")

	// Third turn runs long enough to cancel while active.
	cancelled, err := h.sup.Prompt(ctx, sid, ports.TurnInput{Text: "long", Source: "api"})
	if err != nil {
		t.Fatalf("prompt long: %v", err)
	}
	waitActive(t, h.sup, sid, string(cancelled), ctx)
	if err := h.sup.Cancel(ctx, string(cancelled)); err != nil {
		t.Fatalf("Cancel: %v", err)
	}
	if err := h.sup.AwaitIdle(ctx, sid); err != nil {
		t.Fatalf("AwaitIdle after cancel: %v", err)
	}
	if st, _ := h.q.Status(string(cancelled)); st != turn.StatusCancelled {
		t.Fatalf("cancelled turn status=%q want cancelled", st)
	}

	// Reclaim (suspend) then resume: the session survives, the process does not.
	acpBefore := mustGet(t, h.store, sid).AcpSessionID
	if err := h.sup.Suspend(ctx, sid); err != nil {
		t.Fatalf("Suspend: %v", err)
	}
	if rec := mustGet(t, h.store, sid); rec.Status != "suspended" {
		t.Fatalf("status after suspend=%q", rec.Status)
	}
	if err := h.sup.Resume(ctx, sid); err != nil {
		t.Fatalf("Resume: %v", err)
	}
	rec := mustGet(t, h.store, sid)
	if rec.Status != "idle" {
		t.Fatalf("status after resume=%q", rec.Status)
	}
	if rec.AcpSessionID != acpBefore {
		t.Fatalf("resume changed acp_session_id %q -> %q", acpBefore, rec.AcpSessionID)
	}

	runTurn(t, h, ctx, sid, "after resume")
}

// A1-5: closing a session kills the whole process group (no orphans).
func TestA1_5_NoOrphansOnClose(t *testing.T) {
	ctx, _ := testCtx(t)
	h := newHarness(t, "resume=1")
	sid := ensure(t, h, ctx)

	pgid := h.sup.ProcessGroupID(sid)
	if pgid <= 0 {
		t.Fatal("no process group id for live session")
	}
	if !supervisor.ProcessGroupAlive(pgid) {
		t.Fatal("expected process group alive before close")
	}
	if err := h.sup.Close(ctx, sid); err != nil {
		t.Fatalf("Close: %v", err)
	}
	deadline := time.Now().Add(3 * time.Second)
	for supervisor.ProcessGroupAlive(pgid) {
		if time.Now().After(deadline) {
			t.Fatalf("process group %d still alive after close", pgid)
		}
		time.Sleep(20 * time.Millisecond)
	}
	if rec := mustGet(t, h.store, sid); !rec.Closed || rec.Status != "closed" {
		t.Fatalf("session not closed: %+v", rec)
	}
}

// A1-5: after a node restart the session is resumed, not silently recreated.
func TestA1_5_RestartResumes(t *testing.T) {
	ctx, _ := testCtx(t)
	store := supervisor.NewStore()
	h := newHarnessShared(t, store, "resume=1", "delay=50ms")
	sid := ensure(t, h, ctx)
	runTurn(t, h, ctx, sid, "before restart")
	acpBefore := mustGet(t, store, sid).AcpSessionID

	// Model a node going away: reclaim the process, then build a fresh
	// Supervisor sharing only the durable store and queue.
	if err := h.sup.Suspend(ctx, sid); err != nil {
		t.Fatalf("Suspend: %v", err)
	}

	argv := []string{os.Args[0], "-test.run=^TestHelperProcess$", "--", helperArg, "resume=1", "delay=50ms"}
	opts := supervisor.Options{
		AgentSpec: func(spec ports.SessionSpec) ports.AgentSpec {
			return ports.AgentSpec{Adapter: "fake", Argv: argv, CWD: spec.Workdir}
		},
		TurnTimeout: 10 * time.Second, OpTimeout: 10 * time.Second, LeaseTTL: time.Minute,
	}
	sup2 := supervisor.New(agent.NewAdapter("fake", nil), h.q, store, opts)
	t.Cleanup(sup2.Shutdown)
	defer func() { _ = sup2.Close(context.Background(), sid) }()

	if err := sup2.Resume(ctx, sid); err != nil {
		t.Fatalf("Resume after restart: %v", err)
	}
	rec := mustGet(t, store, sid)
	if rec.AcpSessionID != acpBefore {
		t.Fatalf("restart changed acp_session_id %q -> %q (silent new session?)", acpBefore, rec.AcpSessionID)
	}
	// Converse again through the restarted supervisor.
	id, err := sup2.Prompt(ctx, sid, ports.TurnInput{Text: "after restart", Source: "api"})
	if err != nil {
		t.Fatalf("Prompt after restart: %v", err)
	}
	if err := sup2.AwaitIdle(ctx, sid); err != nil {
		t.Fatalf("AwaitIdle: %v", err)
	}
	if st, _ := h.q.Status(string(id)); st != turn.StatusSucceeded {
		t.Fatalf("turn after restart status=%q", st)
	}
}

// A1-5: if the agent cannot resume, the failure is explicit and no new session
// is created.
func TestA1_5_RestartNotResumable(t *testing.T) {
	ctx, _ := testCtx(t)
	store := supervisor.NewStore()
	h := newHarnessShared(t, store) // no resume/load support
	sid := ensure(t, h, ctx)
	acpBefore := mustGet(t, store, sid).AcpSessionID

	if err := h.sup.Suspend(ctx, sid); err != nil {
		t.Fatalf("Suspend: %v", err)
	}
	argv := []string{os.Args[0], "-test.run=^TestHelperProcess$", "--", helperArg}
	opts := supervisor.Options{
		AgentSpec: func(spec ports.SessionSpec) ports.AgentSpec {
			return ports.AgentSpec{Adapter: "fake", Argv: argv, CWD: spec.Workdir}
		},
		TurnTimeout: 10 * time.Second, OpTimeout: 10 * time.Second, LeaseTTL: time.Minute,
	}
	sup2 := supervisor.New(agent.NewAdapter("fake", nil), h.q, store, opts)
	t.Cleanup(sup2.Shutdown)

	err := sup2.Resume(ctx, sid)
	if !codeIs(err, "session_not_resumable") {
		t.Fatalf("Resume: want session_not_resumable, got %v", err)
	}
	rec := mustGet(t, store, sid)
	if rec.AcpSessionID != acpBefore {
		t.Fatalf("failed resume changed acp_session_id %q -> %q (silent new session!)", acpBefore, rec.AcpSessionID)
	}
	if rec.Status != "failed" {
		t.Fatalf("status after failed resume=%q want failed", rec.Status)
	}
}

// V1 (negative): concurrent Prompt never yields two running turns.
func TestV1_ConcurrentPromptSingleActive(t *testing.T) {
	ctx, _ := testCtx(t)
	h := newHarness(t, "resume=1", "delay=150ms")
	sid := ensure(t, h, ctx)
	defer func() { _ = h.sup.Close(context.Background(), sid) }()

	const n = 6
	var wg sync.WaitGroup
	ids := make([]ports.TurnID, n)
	for i := 0; i < n; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			id, err := h.sup.Prompt(ctx, sid, ports.TurnInput{Text: "parallel", Source: "api"})
			if err != nil {
				t.Errorf("Prompt %d: %v", i, err)
				return
			}
			ids[i] = id
		}(i)
	}

	maxSeen := 0
	stop := make(chan struct{})
	monitorDone := make(chan struct{})
	go func() {
		defer close(monitorDone)
		for {
			if rc := h.q.RunningCount(sid); rc > maxSeen {
				maxSeen = rc
			}
			select {
			case <-stop:
				return
			case <-time.After(2 * time.Millisecond):
			}
		}
	}()

	wg.Wait()
	if err := h.sup.AwaitIdle(ctx, sid); err != nil {
		t.Fatalf("AwaitIdle: %v", err)
	}
	close(stop)
	<-monitorDone

	if maxSeen > 1 {
		t.Fatalf("observed %d concurrent running turns for one session", maxSeen)
	}
	if rc := h.q.RunningCount(sid); rc != 0 {
		t.Fatalf("running after idle=%d", rc)
	}
	for i, id := range ids {
		if id == "" {
			continue
		}
		if st, _ := h.q.Status(string(id)); st != turn.StatusSucceeded {
			t.Fatalf("turn %d (%s) status=%q want succeeded", i, id, st)
		}
	}
}

// Q1 (negative, ingress): filling the pending queue returns queue_full(429)+retry_after.
func TestQ1_QueueFullThroughIngress(t *testing.T) {
	ctx, _ := testCtx(t)
	h := newHarness(t, "resume=1", "delay=2s")
	sid := ensure(t, h, ctx)
	defer func() { _ = h.sup.Close(context.Background(), sid) }()

	sawFull := false
	for i := 0; i < 40; i++ {
		_, err := h.sup.Prompt(ctx, sid, ports.TurnInput{Text: "x", Source: "api"})
		if err == nil {
			continue
		}
		if codeIs(err, "queue_full") {
			var pe *ports.Error
			if errors.As(err, &pe) && pe.HTTPStatus == 429 {
				sawFull = true
				break
			}
		}
		t.Fatalf("unexpected Prompt error %d: %v", i, err)
	}
	if !sawFull {
		t.Fatal("never observed queue_full while flooding the queue")
	}
	if depth, _ := h.q.Depth(ctx, sid); depth > turn.DefaultMaxDepth {
		t.Fatalf("depth %d exceeded max %d", depth, turn.DefaultMaxDepth)
	}
}

func waitActive(t *testing.T, sup *supervisor.Supervisor, sid, turnID string, ctx context.Context) {
	t.Helper()
	for {
		if active, ok := sup.ActiveTurn(sid); ok && active == turnID {
			return
		}
		select {
		case <-ctx.Done():
			t.Fatalf("turn %s never became active", turnID)
		case <-time.After(5 * time.Millisecond):
		}
	}
}

func mustGet(t *testing.T, store *supervisor.Store, sid string) *supervisor.Session {
	t.Helper()
	rec, ok := store.Get(sid)
	if !ok {
		t.Fatalf("session %s missing from store", sid)
	}
	return rec
}

func codeIs(err error, code string) bool {
	var pe *ports.Error
	return errors.As(err, &pe) && pe.Code == code
}

// probeQueue is a TurnQueue that records whether the worker claimed the turn.
// It never returns a claimable turn, so Prompt's worker exits after the probe.
type probeQueue struct {
	claimed     chan struct{}
	claimedOnce sync.Once
}

func (q *probeQueue) Enqueue(context.Context, string, ports.TurnInput) (ports.TurnID, error) {
	return ports.TurnID("turn_probe"), nil
}

func (q *probeQueue) Claim(context.Context, string, time.Duration) (ports.Turn, error) {
	q.claimedOnce.Do(func() { close(q.claimed) })
	return ports.Turn{}, errors.New("probe: no claimable turn")
}

func (q *probeQueue) Ack(context.Context, string, ports.TurnResult) error { return nil }
func (q *probeQueue) Nack(context.Context, string, bool) error            { return nil }
func (q *probeQueue) Depth(context.Context, string) (int, error)          { return 0, nil }
func (q *probeQueue) ReapExpired(context.Context, time.Time) ([]ports.TurnID, error) {
	return nil, nil
}

// OnTurnQueued must run before the per-session worker is kicked: the
// composition root persists the durable turn row there, and a fast agent must
// not complete (and write turn.output) before that row exists. If kick happened
// first, the probe worker would claim before the hook returns.
func TestOnTurnQueuedRunsBeforeWorkerKick(t *testing.T) {
	q := &probeQueue{claimed: make(chan struct{})}
	store := supervisor.NewStore()
	store.Put(&supervisor.Session{
		ID: "sess_probe", WorkspaceID: "ws", EnvironmentID: "env",
		AgentKey: "fake", Status: "idle",
	})

	hookEntered := make(chan struct{})
	releaseHook := make(chan struct{})
	claimedBeforeHookReturned := false
	opts := supervisor.Options{
		OnTurnQueued: func(context.Context, string, string, ports.TurnInput) {
			// Give a wrongly-started worker time to reach Claim.
			time.Sleep(50 * time.Millisecond)
			select {
			case <-q.claimed:
				claimedBeforeHookReturned = true
			default:
			}
			close(hookEntered)
			<-releaseHook
		},
	}
	sup := supervisor.New(nil, q, store, opts)
	t.Cleanup(sup.Shutdown)

	errCh := make(chan error, 1)
	go func() {
		_, err := sup.Prompt(context.Background(), "sess_probe", ports.TurnInput{Text: "x"})
		errCh <- err
	}()
	<-hookEntered
	if claimedBeforeHookReturned {
		t.Fatal("worker claimed the turn before OnTurnQueued returned")
	}
	close(releaseHook)
	select {
	case <-q.claimed:
	case <-time.After(2 * time.Second):
		t.Fatal("worker never claimed after OnTurnQueued returned")
	}
	if err := <-errCh; err != nil {
		t.Fatalf("Prompt: %v", err)
	}
}
