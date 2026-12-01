package supervisor_test

import (
	"context"
	"os"
	"sync"
	"testing"
	"time"

	agent "acpprod/internal/agent-adapter"
	"acpprod/internal/ports"
	"acpprod/internal/supervisor"
	turn "acpprod/internal/turn-queue"
)

// recLog is a minimal in-memory ports.EventLog that records appended events so
// tests can assert the supervisor emits lifecycle events for SSE/WS.
type recLog struct {
	mu  sync.Mutex
	seq uint64
	evs []ports.Event
}

func (r *recLog) Append(_ context.Context, in []ports.Event) ([]uint64, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	var seqs []uint64
	for _, e := range in {
		r.seq++
		e.Seq = r.seq
		r.evs = append(r.evs, e)
		seqs = append(seqs, e.Seq)
	}
	return seqs, nil
}

func (r *recLog) Read(context.Context, uint64, int, ports.Filter) ([]ports.Event, uint64, error) {
	return nil, 0, nil
}

func (r *recLog) Head(context.Context) (uint64, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.seq, nil
}

func (r *recLog) Subscribe(context.Context, ports.Filter, uint64) (<-chan ports.Event, error) {
	ch := make(chan ports.Event)
	close(ch)
	return ch, nil
}

func (r *recLog) snapshot() []ports.Event {
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([]ports.Event(nil), r.evs...)
}

func (r *recLog) types() map[string]int {
	m := map[string]int{}
	for _, e := range r.snapshot() {
		m[e.Type]++
	}
	return m
}

// newHarnessRuntime mirrors newHarnessOn but lets a test inject extra Options
// (EventLog, DecidePermission, Interactive, ApprovalTimeout).
func newHarnessRuntime(t *testing.T, extra func(*supervisor.Options), mode ...string) *harness {
	t.Helper()
	store := supervisor.NewStore()
	q := turn.New(turn.Options{Gate: store, RetryAfter: 100 * time.Millisecond})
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
	if extra != nil {
		extra(&opts)
	}
	sup := supervisor.New(agent.NewAdapter("fake", nil), q, store, opts)
	t.Cleanup(sup.Shutdown)
	return &harness{
		sup:   sup,
		q:     q,
		store: store,
		spec: ports.SessionSpec{
			WorkspaceID:      "ws_test",
			EnvironmentID:    "env_test",
			AgentKey:         "fake",
			Workdir:          t.TempDir(),
			Mode:             "managed",
			PermissionPolicy: "approve-reads",
		},
	}
}

// permRec records the policy calls the supervisor makes.
type permRec struct {
	mu    sync.Mutex
	calls []permCall
}

type permCall struct {
	policy, class string
	interactive   bool
	timedOut      bool
	verdict       string
}

func (p *permRec) decide(policy, class string, interactive bool, _ *bool, timedOut bool) string {
	v := "deny"
	switch {
	case timedOut:
		v = "deny"
	case !interactive:
		v = "deny"
	case class == "read":
		v = "allow"
	default:
		v = "pending"
	}
	p.mu.Lock()
	p.calls = append(p.calls, permCall{policy, class, interactive, timedOut, v})
	p.mu.Unlock()
	return v
}

func (p *permRec) snapshot() []permCall {
	p.mu.Lock()
	defer p.mu.Unlock()
	return append([]permCall(nil), p.calls...)
}

// A1-3: approve-reads auto-approves a read when an interactive decider exists.
func TestA1_3_ApproveReadsAutoApprovesRead(t *testing.T) {
	rec := &permRec{}
	h := newHarnessRuntime(t, func(o *supervisor.Options) {
		o.DecidePermission = rec.decide
		o.Interactive = func(string) bool { return true }
	}, "resume=1", "perm=read")
	ctx, _ := testCtx(t)
	sid := ensure(t, h, ctx)
	runTurn(t, h, ctx, sid, "read something")

	calls := rec.snapshot()
	if len(calls) == 0 {
		t.Fatal("supervisor never consulted the permission policy for session/request_permission")
	}
	last := calls[len(calls)-1]
	if last.class != "read" || last.verdict != "allow" {
		t.Fatalf("read under approve-reads: class=%q verdict=%q, want read/allow", last.class, last.verdict)
	}
}

// A1-3: non-interactive (unattended) requests are denied, even for reads.
func TestA1_3_NonInteractiveDeniesRead(t *testing.T) {
	rec := &permRec{}
	h := newHarnessRuntime(t, func(o *supervisor.Options) {
		o.DecidePermission = rec.decide
		// Interactive is nil => unattended.
	}, "resume=1", "perm=read")
	ctx, _ := testCtx(t)
	sid := ensure(t, h, ctx)
	runTurn(t, h, ctx, sid, "read unattended")

	calls := rec.snapshot()
	if len(calls) == 0 {
		t.Fatal("supervisor never consulted the permission policy")
	}
	last := calls[len(calls)-1]
	if last.interactive || last.verdict != "deny" {
		t.Fatalf("unattended read: interactive=%v verdict=%q, want false/deny", last.interactive, last.verdict)
	}
}

// A1-3: a pending request that gets no decision within ApprovalTimeout is
// denied unconditionally (expiry is a hard fail-safe, not a policy decision).
func TestA1_3_PendingTimesOutDeny(t *testing.T) {
	rec := &permRec{}
	log := &recLog{}
	h := newHarnessRuntime(t, func(o *supervisor.Options) {
		o.DecidePermission = rec.decide
		o.Interactive = func(string) bool { return true }
		o.ApprovalTimeout = 80 * time.Millisecond
		o.EventLog = log
	}, "resume=1", "perm=edit")
	ctx, _ := testCtx(t)
	sid := ensure(t, h, ctx)
	runTurn(t, h, ctx, sid, "edit something")

	deadline := time.Now().Add(2 * time.Second)
	for {
		for _, e := range log.snapshot() {
			if e.Type != "approval.resolved" {
				continue
			}
			if e.Data["class"] == "write" && e.Data["verdict"] == "deny" {
				return
			}
		}
		if time.Now().After(deadline) {
			t.Fatalf("no expiry deny emitted; events=%+v", log.snapshot())
		}
		time.Sleep(10 * time.Millisecond)
	}
}

// A1-2 (data plane): the supervisor emits session/turn lifecycle events that the
// EventLog projection serves to SSE/WS.
func TestA1_2_SupervisorEmitsLifecycleEvents(t *testing.T) {
	log := &recLog{}
	h := newHarnessRuntime(t, func(o *supervisor.Options) {
		o.EventLog = log
	}, "resume=1")
	ctx, _ := testCtx(t)
	sid := ensure(t, h, ctx)
	id := runTurn(t, h, ctx, sid, "hello")

	counts := log.types()
	for _, want := range []string{"session.created", "turn.queued", "turn.started", "turn.completed"} {
		if counts[want] == 0 {
			t.Fatalf("missing event %q; got %v", want, counts)
		}
	}
	var completed ports.Event
	for _, e := range log.snapshot() {
		if e.Type == "turn.completed" {
			completed = e
		}
	}
	if completed.SessionID != sid || completed.TurnID != string(id) {
		t.Fatalf("turn.completed ids: session=%q turn=%q, want %q/%q", completed.SessionID, completed.TurnID, sid, id)
	}
	if completed.WorkspaceID == "" || completed.Seq == 0 {
		t.Fatalf("turn.completed missing workspace/seq: %+v", completed)
	}
}
