package sentinolevaluator

import "testing"

// SEN3：判定顺序确定：硬阻塞 → 预算 → loop breaker → 分类器。
//
// The testify-free assertion below pins the top of the order: a deterministic
// hard blocker must escalate even when the injected classifier would say
// "continue". The full ordering is exercised in TestDeterministicOrder_SEN3.
func TestAcceptance_SEN3(t *testing.T) {
	d, _ := newTestDB(t)
	e := New(d, Options{Classify: classifyAs(verdictContinue)})
	seedWaitingSession(t, d, "acc", waitError)
	mustUpsert(t, e, "acc", policy(0, 5, true))

	if res := mustTick(t, e, "acc"); res.Action != ActionEscalate {
		t.Fatalf("SEN3: hard blocker must win over a continue classifier; got %q", res.Action)
	}
	if esc, ok := escFor(t, e, "acc"); !ok || esc["kind"] != kindBlocker {
		t.Fatalf("SEN3: expected a blocker escalation, got %v", esc)
	}
}
