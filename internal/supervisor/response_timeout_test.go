package supervisor_test

import (
	"context"
	"testing"
	"time"

	"acpprod/internal/ports"
	"acpprod/internal/supervisor"
	turn "acpprod/internal/turn-queue"
)

// anomalyDims counts anomaly.detected events per response_timeout dimension and
// returns the last payload seen for each.
func anomalyDims(log *recLog) (map[string]int, map[string]map[string]any) {
	counts := map[string]int{}
	payloads := map[string]map[string]any{}
	for _, e := range log.snapshot() {
		if e.Type != "anomaly.detected" {
			continue
		}
		dim, _ := e.Data["dimension"].(string)
		counts[dim]++
		payloads[dim] = e.Data
	}
	return counts, payloads
}

func parkedEvents(log *recLog) int {
	n := 0
	for _, e := range log.snapshot() {
		if e.Type == "session.parked" {
			n++
		}
	}
	return n
}

// SEN9: a supervised turn whose first content update arrives after the
// first-token threshold emits exactly one first_token anomaly, fails the turn
// with the typed first_token_timeout (504), and parks the session as
// waiting/error instead of failed.
func TestResponseTimeoutFirstToken_SEN9(t *testing.T) {
	ctx, _ := testCtx(t)
	log := &recLog{}
	h := newHarnessRuntime(t, func(o *supervisor.Options) {
		o.EventLog = log
		o.ResponseTimeouts = func(context.Context, string) (time.Duration, time.Duration, bool) {
			return 100 * time.Millisecond, 10 * time.Second, true
		}
	}, "resume=1", "first-token-delay=2s")
	h.spec.SupervisionEnabled = true
	sid := ensure(t, h, ctx)
	defer func() { _ = h.sup.Close(context.Background(), sid) }()

	id, err := h.sup.Prompt(ctx, sid, ports.TurnInput{Text: "slow first token", Source: "api"})
	if err != nil {
		t.Fatalf("Prompt: %v", err)
	}
	if err := h.sup.AwaitIdle(ctx, sid); err != nil {
		t.Fatalf("AwaitIdle: %v", err)
	}
	if st, _ := h.q.Status(string(id)); st != turn.StatusFailed {
		t.Fatalf("turn status=%q want failed", st)
	}
	res, ok := h.q.Result(string(id))
	if !ok || res.Err == nil {
		t.Fatalf("turn result=%+v ok=%v want a typed error", res, ok)
	}
	if res.Err.Code != "first_token_timeout" || res.Err.HTTPStatus != 504 {
		t.Fatalf("turn error=%+v want first_token_timeout/504", res.Err)
	}
	rec := mustGet(t, h.store, sid)
	if rec.Status != "waiting" || rec.WaitReason != "error" {
		t.Fatalf("session status=%q reason=%q want waiting/error", rec.Status, rec.WaitReason)
	}
	if n := parkedEvents(log); n != 1 {
		t.Fatalf("session.parked events=%d want 1", n)
	}

	counts, payloads := anomalyDims(log)
	if counts["first_token"] != 1 || counts["turn"] != 0 {
		t.Fatalf("anomaly counts=%v want exactly one first_token", counts)
	}
	p := payloads["first_token"]
	if p["kind"] != "response_timeout" || p["dimension"] != "first_token" {
		t.Fatalf("anomaly payload=%v", p)
	}
	if p["threshold_ms"] != int64(100) {
		t.Fatalf("threshold_ms=%v want 100", p["threshold_ms"])
	}
	if elapsed, _ := p["elapsed_ms"].(int64); elapsed < 100 {
		t.Fatalf("elapsed_ms=%v want >= 100", p["elapsed_ms"])
	}
	if p["turn_id"] != string(id) || p["session_id"] != sid {
		t.Fatalf("anomaly identifiers=%v want turn %s session %s", p, id, sid)
	}
}

// SEN9: when the first token arrives before its bound but the whole turn
// exceeds the turn threshold, the detector emits exactly one turn-dimension
// anomaly and the existing turn_timeout (504) failure still settles the turn.
func TestResponseTimeoutTurn_SEN9(t *testing.T) {
	ctx, _ := testCtx(t)
	log := &recLog{}
	h := newHarnessRuntime(t, func(o *supervisor.Options) {
		o.EventLog = log
		o.ResponseTimeouts = func(context.Context, string) (time.Duration, time.Duration, bool) {
			return 5 * time.Second, 100 * time.Millisecond, true
		}
	}, "resume=1", "first-token-delay=20ms", "delay=2s")
	h.spec.SupervisionEnabled = true
	sid := ensure(t, h, ctx)
	defer func() { _ = h.sup.Close(context.Background(), sid) }()

	id, err := h.sup.Prompt(ctx, sid, ports.TurnInput{Text: "slow whole turn", Source: "api"})
	if err != nil {
		t.Fatalf("Prompt: %v", err)
	}
	if err := h.sup.AwaitIdle(ctx, sid); err != nil {
		t.Fatalf("AwaitIdle: %v", err)
	}
	res, ok := h.q.Result(string(id))
	if !ok || res.Err == nil || res.Err.Code != "turn_timeout" || res.Err.HTTPStatus != 504 {
		t.Fatalf("turn result=%+v ok=%v want turn_timeout/504", res, ok)
	}
	rec := mustGet(t, h.store, sid)
	if rec.Status != "waiting" || rec.WaitReason != "error" {
		t.Fatalf("session status=%q reason=%q want waiting/error", rec.Status, rec.WaitReason)
	}

	counts, payloads := anomalyDims(log)
	if counts["turn"] != 1 || counts["first_token"] != 0 {
		t.Fatalf("anomaly counts=%v want exactly one turn", counts)
	}
	p := payloads["turn"]
	if p["kind"] != "response_timeout" || p["dimension"] != "turn" || p["threshold_ms"] != int64(100) {
		t.Fatalf("anomaly payload=%v", p)
	}
}

// SEN9: an unsupervised session keeps the A1 behavior under the same delays:
// the turn still times out with turn_timeout, but no anomaly is emitted and the
// session is not parked as waiting/error.
func TestResponseTimeoutNotSupervised_SEN9(t *testing.T) {
	ctx, _ := testCtx(t)
	log := &recLog{}
	h := newHarnessRuntime(t, func(o *supervisor.Options) {
		o.EventLog = log
		// The detector thresholds are ignored for an unsupervised session, so
		// make the supervisor's own TurnTimeout the binding bound to exercise
		// the pre-existing timeout behavior.
		o.TurnTimeout = 100 * time.Millisecond
		o.ResponseTimeouts = func(context.Context, string) (time.Duration, time.Duration, bool) {
			return 5 * time.Second, 100 * time.Millisecond, true
		}
	}, "resume=1", "first-token-delay=20ms", "delay=2s")
	sid := ensure(t, h, ctx)
	defer func() { _ = h.sup.Close(context.Background(), sid) }()

	id, err := h.sup.Prompt(ctx, sid, ports.TurnInput{Text: "slow whole turn", Source: "api"})
	if err != nil {
		t.Fatalf("Prompt: %v", err)
	}
	if err := h.sup.AwaitIdle(ctx, sid); err != nil {
		t.Fatalf("AwaitIdle: %v", err)
	}
	res, ok := h.q.Result(string(id))
	if !ok || res.Err == nil || res.Err.Code != "turn_timeout" {
		t.Fatalf("turn result=%+v ok=%v want turn_timeout", res, ok)
	}
	if counts, _ := anomalyDims(log); len(counts) != 0 {
		t.Fatalf("unsupervised session emitted anomalies: %v", counts)
	}
	rec := mustGet(t, h.store, sid)
	if rec.Status != "idle" {
		t.Fatalf("session status=%q want idle (A1 timeout behavior)", rec.Status)
	}
}

// SEN9: a disabled response_timeout policy is reported as ok with 0/0, which
// installs neither timer. A slow first token still completes normally and no
// anomaly is emitted.
func TestResponseTimeoutDisabled_SEN9(t *testing.T) {
	ctx, _ := testCtx(t)
	log := &recLog{}
	h := newHarnessRuntime(t, func(o *supervisor.Options) {
		o.EventLog = log
		o.ResponseTimeouts = func(context.Context, string) (time.Duration, time.Duration, bool) {
			return 0, 0, true
		}
	}, "resume=1", "first-token-delay=300ms")
	h.spec.SupervisionEnabled = true
	sid := ensure(t, h, ctx)
	defer func() { _ = h.sup.Close(context.Background(), sid) }()

	id, err := h.sup.Prompt(ctx, sid, ports.TurnInput{Text: "slow but allowed", Source: "api"})
	if err != nil {
		t.Fatalf("Prompt: %v", err)
	}
	if err := h.sup.AwaitIdle(ctx, sid); err != nil {
		t.Fatalf("AwaitIdle: %v", err)
	}
	if st, _ := h.q.Status(string(id)); st != turn.StatusSucceeded {
		res, _ := h.q.Result(string(id))
		t.Fatalf("turn status=%q want succeeded (res=%+v)", st, res)
	}
	if counts, _ := anomalyDims(log); len(counts) != 0 {
		t.Fatalf("disabled policy emitted anomalies: %v", counts)
	}
}
