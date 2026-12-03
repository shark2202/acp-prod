package supervisor_test

import (
	"testing"
	"time"

	"acpprod/internal/ports"
	"acpprod/internal/supervisor"
	turn "acpprod/internal/turn-queue"
)

// waitSessionStatus polls the store until the session reaches want.
func waitSessionStatus(t *testing.T, store *supervisor.Store, sid, want string, timeout time.Duration) *supervisor.Session {
	t.Helper()
	deadline := time.Now().Add(timeout)
	for {
		rec := mustGet(t, store, sid)
		if rec.Status == want {
			return rec
		}
		if time.Now().After(deadline) {
			t.Fatalf("session %s status=%q, want %q after %s", sid, rec.Status, want, timeout)
		}
		time.Sleep(10 * time.Millisecond)
	}
}

// waitProcessGone waits until the process group is no longer alive.
func waitProcessGone(t *testing.T, pgid int, timeout time.Duration) {
	t.Helper()
	deadline := time.Now().Add(timeout)
	for supervisor.ProcessGroupAlive(pgid) {
		if time.Now().After(deadline) {
			t.Fatalf("process group %d still alive after %s", pgid, timeout)
		}
		time.Sleep(10 * time.Millisecond)
	}
}

// FR-S4: an idle session past IdleTTL is suspended through the existing path
// (event + resumable record), and a later resume still works.
func TestFR_S4_IdleTTLReclaimsAndResumes(t *testing.T) {
	ctx, _ := testCtx(t)
	log := &recLog{}
	h := newHarnessRuntime(t, func(o *supervisor.Options) {
		o.IdleTTL = 80 * time.Millisecond
		o.ReclaimInterval = 10 * time.Millisecond
		o.EventLog = log
	}, "resume=1")
	sid := ensure(t, h, ctx)
	acpBefore := mustGet(t, h.store, sid).AcpSessionID
	pgid := h.sup.ProcessGroupID(sid)
	if pgid <= 0 {
		t.Fatal("expected a resident process after Ensure")
	}

	rec := waitSessionStatus(t, h.store, sid, "suspended", 5*time.Second)
	if rec.AcpSessionID != acpBefore {
		t.Fatalf("reclaim changed acp_session_id %q -> %q", acpBefore, rec.AcpSessionID)
	}
	if rec.Closed {
		t.Fatal("reclaim closed the session; it must stay resumable")
	}
	waitProcessGone(t, pgid, 3*time.Second)
	if log.types()["session.suspended"] == 0 {
		t.Fatalf("reclaim did not emit session.suspended; events=%v", log.types())
	}

	if err := h.sup.Resume(ctx, sid); err != nil {
		t.Fatalf("Resume after reclaim: %v", err)
	}
	if got := mustGet(t, h.store, sid).Status; got != "idle" {
		t.Fatalf("status after resume=%q want idle", got)
	}
	if h.sup.ProcessGroupID(sid) <= 0 {
		t.Fatal("resume did not start a resident process")
	}
	runTurn(t, h, ctx, sid, "after reclaim")
}

// FR-S4: a session with a running turn is never evicted, even when the TTL is
// much shorter than the turn.
func TestFR_S4_ActiveTurnNotReclaimed(t *testing.T) {
	ctx, _ := testCtx(t)
	h := newHarnessRuntime(t, func(o *supervisor.Options) {
		o.IdleTTL = 40 * time.Millisecond
		o.ReclaimInterval = 10 * time.Millisecond
	}, "resume=1", "delay=400ms")
	sid := ensure(t, h, ctx)

	id, err := h.sup.Prompt(ctx, sid, ports.TurnInput{Text: "long running", Source: "api"})
	if err != nil {
		t.Fatalf("Prompt: %v", err)
	}
	waitActive(t, h.sup, sid, string(id), ctx)

	// Span several janitor ticks while the turn runs.
	time.Sleep(200 * time.Millisecond)
	if got := mustGet(t, h.store, sid).Status; got != "running" {
		t.Fatalf("active session status=%q want running (janitor evicted it)", got)
	}
	if h.sup.ProcessGroupID(sid) <= 0 {
		t.Fatal("active session lost its process to the janitor")
	}

	if err := h.sup.AwaitIdle(ctx, sid); err != nil {
		t.Fatalf("AwaitIdle: %v", err)
	}
	if st, _ := h.q.Status(string(id)); st != turn.StatusSucceeded {
		t.Fatalf("turn status=%q want succeeded", st)
	}
}

// FR-S4: a queued-but-not-yet-running turn also protects the session; only
// status=idle with an empty queue is reclaimable.
func TestFR_S4_QueuedTurnNotReclaimed(t *testing.T) {
	ctx, _ := testCtx(t)
	h := newHarnessRuntime(t, func(o *supervisor.Options) {
		o.IdleTTL = 20 * time.Millisecond
		o.ReclaimInterval = 5 * time.Millisecond
	}, "resume=1", "delay=200ms")
	sid := ensure(t, h, ctx)

	// Two turns: the second is queued while the first runs.
	first, err := h.sup.Prompt(ctx, sid, ports.TurnInput{Text: "first", Source: "api"})
	if err != nil {
		t.Fatalf("Prompt first: %v", err)
	}
	second, err := h.sup.Prompt(ctx, sid, ports.TurnInput{Text: "second", Source: "api"})
	if err != nil {
		t.Fatalf("Prompt second: %v", err)
	}
	waitActive(t, h.sup, sid, string(first), ctx)
	time.Sleep(100 * time.Millisecond)
	if got := mustGet(t, h.store, sid).Status; got == "suspended" {
		t.Fatal("janitor suspended a session with queued work")
	}
	if err := h.sup.AwaitIdle(ctx, sid); err != nil {
		t.Fatalf("AwaitIdle: %v", err)
	}
	for _, id := range []string{string(first), string(second)} {
		if st, _ := h.q.Status(id); st != turn.StatusSucceeded {
			t.Fatalf("turn %s status=%q want succeeded", id, st)
		}
	}
}

// FR-S4: MaxResidentSessions evicts the least-recently-used idle session and
// leaves the newer one resident.
func TestFR_S4_MaxResidentEvictsLRUIdle(t *testing.T) {
	ctx, _ := testCtx(t)
	h := newHarnessRuntime(t, func(o *supervisor.Options) {
		o.MaxResidentSessions = 1
		o.ReclaimInterval = 10 * time.Millisecond
	}, "resume=1")

	oldSID := ensure(t, h, ctx)
	runTurn(t, h, ctx, oldSID, "old session activity")
	newSID := ensure(t, h, ctx)
	if h.sup.ProcessGroupID(newSID) <= 0 {
		t.Fatal("new session has no resident process")
	}

	waitSessionStatus(t, h.store, oldSID, "suspended", 5*time.Second)
	rec := mustGet(t, h.store, newSID)
	if rec.Status != "idle" {
		t.Fatalf("newest session status=%q want idle (LRU must evict the older one)", rec.Status)
	}
	if h.sup.ProcessGroupID(newSID) <= 0 {
		t.Fatal("newest session lost its process; LRU evicted the wrong session")
	}

	// The reclaimed session stays fully usable.
	if err := h.sup.Resume(ctx, oldSID); err != nil {
		t.Fatalf("Resume evicted session: %v", err)
	}
	runTurn(t, h, ctx, oldSID, "after resume")
}

// FR-S4: waiting sessions (parked for a human) are never reclaimed by the TTL.
func TestFR_S4_WaitingNotReclaimed(t *testing.T) {
	ctx, _ := testCtx(t)
	h := newHarnessRuntime(t, func(o *supervisor.Options) {
		o.IdleTTL = 30 * time.Millisecond
		o.ReclaimInterval = 5 * time.Millisecond
	}, "resume=1")
	sid := ensure(t, h, ctx)
	if err := h.sup.Park(ctx, sid, "ask_user"); err != nil {
		t.Fatalf("Park: %v", err)
	}
	time.Sleep(200 * time.Millisecond)
	rec := mustGet(t, h.store, sid)
	if rec.Status != "waiting" {
		t.Fatalf("parked session status=%q want waiting (janitor must not evict it)", rec.Status)
	}
	if h.sup.ProcessGroupID(sid) <= 0 {
		t.Fatal("parked session lost its process")
	}
}

// FR-S4: with both limits unset the janitor never runs (default behavior is
// unchanged).
func TestFR_S4_DisabledDoesNothing(t *testing.T) {
	ctx, _ := testCtx(t)
	h := newHarnessRuntime(t, nil, "resume=1")
	sid := ensure(t, h, ctx)
	pgid := h.sup.ProcessGroupID(sid)
	time.Sleep(150 * time.Millisecond)
	if got := mustGet(t, h.store, sid).Status; got != "idle" {
		t.Fatalf("status=%q want idle when reclaim is disabled", got)
	}
	if !supervisor.ProcessGroupAlive(pgid) {
		t.Fatal("disabled reclaim suspended the session")
	}
}
