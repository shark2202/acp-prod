package sentinolevaluator

import (
	"context"
	"errors"
	"testing"
	"time"

	"acpprod/internal/platform/db"
	"acpprod/internal/ports"
)

func escFor(t *testing.T, e *Evaluator, sid string) (map[string]any, bool) {
	t.Helper()
	for _, e := range escalations(t, e) {
		if e["session_id"] == sid {
			return e, true
		}
	}
	return nil, false
}

func reopen(t *testing.T, path string) *db.DB {
	t.Helper()
	d, err := db.Open("file:" + path)
	if err != nil {
		t.Fatalf("reopen db: %v", err)
	}
	if err := d.Migrate(context.Background()); err != nil {
		t.Fatalf("reopen migrate: %v", err)
	}
	t.Cleanup(func() { _ = d.Close() })
	return d
}

// SEN3: the decision order is fixed (hard blocker -> budget -> wait_reason map ->
// classifier); later stages never override an earlier one.
func TestDeterministicOrder_SEN3(t *testing.T) {
	d, _ := newTestDB(t)
	e := New(d, Options{Classify: classifyAs(verdictContinue)})

	// (a) hard blocker escalates even though the classifier says "continue".
	seedWaitingSession(t, d, "a", waitError)
	mustUpsert(t, e, "a", policy(0, 5, true))
	if res := mustTick(t, e, "a"); res.Action != ActionEscalate {
		t.Fatalf("hard blocker: action=%q want escalate", res.Action)
	}
	if esc, ok := escFor(t, e, "a"); !ok || esc["kind"] != kindBlocker {
		t.Fatalf("hard blocker: escalation=%v want kind blocker", esc)
	}

	// (b) wait_reason map wins over the classifier: ask_user -> question.
	seedWaitingSession(t, d, "b", waitAskUser)
	mustUpsert(t, e, "b", policy(0, 5, true))
	if res := mustTick(t, e, "b"); res.Action != ActionEscalate {
		t.Fatalf("ask_user: action=%q want escalate", res.Action)
	}
	if esc, ok := escFor(t, e, "b"); !ok || esc["kind"] != kindQuestion {
		t.Fatalf("ask_user: escalation=%v want kind question", esc)
	}

	// (c) channel_reply holds (no action) even when waiting past threshold.
	seedWaitingSession(t, d, "c", waitChannelReply)
	mustUpsert(t, e, "c", policy(0, 5, true))
	if res := mustTick(t, e, "c"); res.Action != ActionNone {
		t.Fatalf("channel_reply: action=%q want none", res.Action)
	}
	if _, ok := escFor(t, e, "c"); ok {
		t.Fatalf("channel_reply must not escalate")
	}

	// (d) budget is checked before the classifier: with max_nudges=1 the first
	// pass nudges (classifier continue), the next escalates regardless.
	seedWaitingSession(t, d, "d", "")
	mustUpsert(t, e, "d", policy(0, 1, true))
	if res := mustTick(t, e, "d"); res.Action != ActionNudge {
		t.Fatalf("budget pass 1: action=%q want nudge", res.Action)
	}
	if res := mustTick(t, e, "d"); res.Action != ActionEscalate {
		t.Fatalf("budget pass 2: action=%q want escalate", res.Action)
	}
	if esc, ok := escFor(t, e, "d"); !ok || esc["kind"] != kindHeartbeat {
		t.Fatalf("budget: escalation=%v want kind heartbeat", esc)
	}

	// (e) classifier is consulted last and maps continue/needs_human/errored.
	seedWaitingSession(t, d, "e1", "")
	mustUpsert(t, e, "e1", policy(0, 5, true))
	if res := mustTick(t, e, "e1"); res.Action != ActionNudge {
		t.Fatalf("classifier continue: action=%q want nudge", res.Action)
	}
}

func TestClassifierVerdicts(t *testing.T) {
	d, _ := newTestDB(t)

	needsHuman := New(d, Options{Classify: classifyAs(verdictNeedsHuman)})
	seedWaitingSession(t, d, "nh", "")
	mustUpsert(t, needsHuman, "nh", policy(0, 5, true))
	if res := mustTick(t, needsHuman, "nh"); res.Action != ActionEscalate {
		t.Fatalf("needs_human: action=%q want escalate", res.Action)
	}
	if esc, ok := escFor(t, needsHuman, "nh"); !ok || esc["kind"] != kindBlocker {
		t.Fatalf("needs_human: escalation=%v want blocker", esc)
	}

	errored := New(d, Options{Classify: classifyAs(verdictErrored)})
	seedWaitingSession(t, d, "er", "")
	mustUpsert(t, errored, "er", policy(0, 5, true))
	if res := mustTick(t, errored, "er"); res.Action != ActionNone {
		t.Fatalf("errored: action=%q want none", res.Action)
	}
	if _, ok := escFor(t, errored, "er"); ok {
		t.Fatalf("errored classifier must not escalate")
	}
}

// A3-2: a broken classifier (error / bad JSON / timeout / unknown verdict) never
// nudges or escalates, but deterministic paths still fire.
func TestFailSafeClassifier_A32(t *testing.T) {
	d, _ := newTestDB(t)

	// error (models a JSON decode failure inside the classifier).
	errEval := New(d, Options{Classify: classifyErr(errors.New("bad json"))})
	seedWaitingSession(t, d, "err", "")
	mustUpsert(t, errEval, "err", policy(0, 5, true))
	if res := mustTick(t, errEval, "err"); res.Action != ActionNone {
		t.Fatalf("classifier error: action=%q want none", res.Action)
	}
	if _, ok := escFor(t, errEval, "err"); ok {
		t.Fatalf("classifier error must not escalate")
	}

	// unknown verdict ("done" is explicitly forbidden) is a NOOP.
	doneEval := New(d, Options{Classify: classifyAs("done")})
	seedWaitingSession(t, d, "done", "")
	mustUpsert(t, doneEval, "done", policy(0, 5, true))
	if res := mustTick(t, doneEval, "done"); res.Action != ActionNone {
		t.Fatalf("unknown verdict: action=%q want none", res.Action)
	}

	// timeout: a ctx-honoring slow classifier is cut off and fails closed.
	slow := func(ctx context.Context, _ ports.ClassifyInput) (ports.ClassifyResult, error) {
		select {
		case <-ctx.Done():
			return ports.ClassifyResult{}, ctx.Err()
		case <-time.After(2 * time.Second):
			return ports.ClassifyResult{Kind: verdictContinue}, nil
		}
	}
	toEval := New(d, Options{Classify: slow, ClassifyTimeout: 50 * time.Millisecond})
	seedWaitingSession(t, d, "to", "")
	mustUpsert(t, toEval, "to", policy(0, 5, true))
	if res := mustTick(t, toEval, "to"); res.Action != ActionNone {
		t.Fatalf("classifier timeout: action=%q want none", res.Action)
	}
	if _, ok := escFor(t, toEval, "to"); ok {
		t.Fatalf("classifier timeout must not escalate")
	}

	// deterministic hard blocker still fires with a broken classifier.
	hb := New(d, Options{Classify: classifyErr(errors.New("bad json"))})
	seedWaitingSession(t, d, "hb", waitError)
	mustUpsert(t, hb, "hb", policy(0, 5, true))
	if res := mustTick(t, hb, "hb"); res.Action != ActionEscalate {
		t.Fatalf("hard blocker with broken classifier: action=%q want escalate", res.Action)
	}
}

// A3-1: park -> threshold -> escalation -> reply -> same session continues ->
// escalation resolved.
func TestParkEscalateReply_A31(t *testing.T) {
	d, _ := newTestDB(t)
	var woke struct {
		sid, text string
	}
	e := New(d, Options{
		Classify: classifyAs(verdictContinue),
		Wake: func(_ context.Context, sid, text string) error {
			woke.sid, woke.text = sid, text
			return nil
		},
	})
	seedWaitingSession(t, d, "s1", waitAskUser)
	mustUpsert(t, e, "s1", policy(0, 5, true))

	if res := mustTick(t, e, "s1"); res.Action != ActionEscalate {
		t.Fatalf("park: action=%q want escalate", res.Action)
	}
	esc, ok := escFor(t, e, "s1")
	if !ok {
		t.Fatal("park: no escalation created")
	}
	if esc["status"] != "awaiting_reply" {
		t.Fatalf("park: escalation status=%v want awaiting_reply", esc["status"])
	}
	id, _ := esc["id"].(string)
	if id == "" {
		t.Fatal("park: escalation id empty")
	}

	out, err := e.Reply(context.Background(), testScope, id, "please proceed", "human")
	if err != nil {
		t.Fatalf("reply: %v", err)
	}
	if out["status"] != "resolved" {
		t.Fatalf("reply: status=%v want resolved", out["status"])
	}
	if woke.sid != "s1" || woke.text != "please proceed" {
		t.Fatalf("reply: wake=%+v want s1/please proceed", woke)
	}
	esc, _ = escFor(t, e, "s1")
	if esc["status"] != "resolved" || esc["resolution"] != "resolved" {
		t.Fatalf("reply: escalation=%v want resolved/resolved", esc)
	}

	// The reply woke the same session (the Wake callback above re-enters it).
	// Once that turn is running the session is no longer parked.
	if _, err := d.ExecContext(context.Background(),
		`UPDATE agent_session SET status='running' WHERE id='s1'`); err != nil {
		t.Fatalf("resume session: %v", err)
	}
	if res := mustTick(t, e, "s1"); res.Action != ActionNone || res.Reason != "not_a_park" {
		t.Fatalf("after resume: res=%+v want none/not_a_park", res)
	}
}

// A3-3: an unresolved escalation persists across a restart, the reply still
// associates, and a re-evaluation does not duplicate the notification.
func TestRestartNoDuplicateNotification_A33(t *testing.T) {
	d, path := newTestDB(t)
	notif := &countingNotifier{}

	e1 := New(d, Options{Notifier: notif, Classify: classifyAs(verdictNeedsHuman)})
	seedWaitingSession(t, d, "r1", "")
	mustUpsert(t, e1, "r1", policy(0, 5, true))
	if res := mustTick(t, e1, "r1"); res.Action != ActionEscalate {
		t.Fatalf("restart pass1: action=%q want escalate", res.Action)
	}
	first := notif.count()
	if first == 0 {
		t.Fatal("restart pass1: expected notifications to be sent")
	}
	if got := len(escalations(t, e1)); got != 1 {
		t.Fatalf("restart pass1: escalations=%d want 1", got)
	}

	// Simulated restart: reopen the same database and rebuild the evaluator (and
	// event log) from scratch, sharing only the notifier counter.
	_ = d.Close()
	d2 := reopen(t, path)
	e2 := New(d2, Options{Notifier: notif, Classify: classifyAs(verdictNeedsHuman)})

	// The escalation is still visible after the restart.
	persisted := escalations(t, e2)
	if len(persisted) != 1 {
		t.Fatalf("restart: escalations after reopen=%d want 1", len(persisted))
	}
	id, _ := persisted[0]["id"].(string)

	// Re-evaluating the same park dedups: no new notification, no new escalation.
	if res := mustTick(t, e2, "r1"); res.Action != ActionNone {
		t.Fatalf("restart pass2: action=%q want none (dedup)", res.Action)
	}
	if notif.count() != first {
		t.Fatalf("restart: duplicate notification sends=%d want %d", notif.count(), first)
	}
	if got := len(escalations(t, e2)); got != 1 {
		t.Fatalf("restart: escalations after re-eval=%d want 1", got)
	}

	// The reply still associates and resolves after the restart.
	if _, err := e2.Reply(context.Background(), testScope, id, "resume", "human"); err != nil {
		t.Fatalf("restart reply: %v", err)
	}
	if esc, _ := escFor(t, e2, "r1"); esc["status"] != "resolved" {
		t.Fatalf("restart reply: status=%v want resolved", esc["status"])
	}
}

// A3-4: completion is only ever explicit; it is idempotent; a new external input
// opens a new episode; decide never infers DONE.
func TestExplicitCompletion_A34(t *testing.T) {
	d, _ := newTestDB(t)
	e := New(d, Options{Classify: classifyAs(verdictContinue)})
	seedWaitingSession(t, d, "cc", "")
	mustUpsert(t, e, "cc", policy(0, 5, true))

	// A pass nudges; nothing here completes the episode.
	if res := mustTick(t, e, "cc"); res.Action != ActionNudge {
		t.Fatalf("pre-complete: action=%q want nudge", res.Action)
	}
	if stateCompleted(t, d, "cc") {
		t.Fatal("completion must not be inferred from evaluation")
	}

	out, err := e.Complete(context.Background(), testScope, "cc", "done", "human")
	if err != nil {
		t.Fatalf("complete: %v", err)
	}
	if out["completed"] != true {
		t.Fatalf("complete: result=%v want completed=true", out)
	}
	if !stateCompleted(t, d, "cc") {
		t.Fatal("complete: completed_at not written")
	}

	// Post-completion evaluation does not nudge.
	if res := mustTick(t, e, "cc"); res.Action != ActionNone || res.Reason != "episode_completed" {
		t.Fatalf("post-complete: res=%+v want none/episode_completed", res)
	}

	// Idempotent repeat.
	again, err := e.Complete(context.Background(), testScope, "cc", "done", "human")
	if err != nil {
		t.Fatalf("complete repeat: %v", err)
	}
	if again["idempotent"] != true || again["completed"] != true {
		t.Fatalf("complete repeat: %v want idempotent+completed", again)
	}

	// New external input opens a new episode.
	if err := e.ResetEpisode(context.Background(), "cc"); err != nil {
		t.Fatalf("reset episode: %v", err)
	}
	if stateCompleted(t, d, "cc") {
		t.Fatal("reset: completed_at should be cleared")
	}
	if res := mustTick(t, e, "cc"); res.Action != ActionNudge {
		t.Fatalf("new episode: action=%q want nudge", res.Action)
	}

	// decide never returns DONE: a "done" classifier verdict is a NOOP, never a
	// completion.
	infer := New(d, Options{Classify: classifyAs("done")})
	seedWaitingSession(t, d, "inf", "")
	mustUpsert(t, infer, "inf", policy(0, 5, true))
	if res := mustTick(t, infer, "inf"); res.Action != ActionNone {
		t.Fatalf("inferred done: action=%q want none", res.Action)
	}
	if stateCompleted(t, d, "inf") {
		t.Fatal("a classifier verdict must never write completed_at")
	}
}

// A3-5: an agent has no reply path; only a human/policy actor may act.
func TestReplyRejectsAgent_A35(t *testing.T) {
	d, _ := newTestDB(t)
	e := New(d, Options{Classify: classifyAs(verdictNeedsHuman)})
	seedWaitingSession(t, d, "ag", "")
	mustUpsert(t, e, "ag", policy(0, 5, true))
	if _, err := e.Evaluate(context.Background(), "ag", e.opt.Now()); err != nil {
		t.Fatalf("evaluate: %v", err)
	}
	esc, ok := escFor(t, e, "ag")
	if !ok {
		t.Fatal("no escalation to reply to")
	}
	id, _ := esc["id"].(string)

	_, err := e.Reply(context.Background(), testScope, id, "let me in", "agent")
	if err == nil {
		t.Fatal("agent reply must be rejected")
	}
	var pe *ports.Error
	if !errors.As(err, &pe) || pe.Code != "forbidden" {
		t.Fatalf("agent reply: err=%v want forbidden", err)
	}
	if esc, _ := escFor(t, e, "ag"); esc["status"] == "resolved" {
		t.Fatal("agent reply must not resolve the escalation")
	}
}

func TestBelowThreshold_NoAction(t *testing.T) {
	d, _ := newTestDB(t)
	e := New(d, Options{Classify: classifyAs(verdictContinue)})
	seedWaitingSession(t, d, "th", waitAskUser)
	mustUpsert(t, e, "th", policy(3600, 5, true))
	if res := mustTick(t, e, "th"); res.Action != ActionNone || res.Reason != "below_threshold" {
		t.Fatalf("below threshold: res=%+v want none/below_threshold", res)
	}
}
