package sentinolevaluator

import (
	"context"
	"testing"
	"time"

	"acpprod/internal/ports"
)

// inlineReplyNotifier simulates a notifier that pushes the human reply back
// through the ReplySink before Send returns (a process notifier can do this).
type inlineReplyNotifier struct {
	e     *Evaluator
	wakes int
}

func (n *inlineReplyNotifier) Send(ctx context.Context, env ports.NotificationEnvelope) (ports.DeliveryReceipt, error) {
	if _, err := n.e.ReplyByToken(ctx, testScope, env.ReplyToken, "inline reply", "human"); err != nil {
		return ports.DeliveryReceipt{}, err
	}
	return ports.DeliveryReceipt{ID: "ntf_inline", Status: "delivered", At: time.Now().UTC()}, nil
}

// A reply that lands while the escalation fan-out is still running must not be
// overwritten back to awaiting_reply by the post-fan-out bookkeeping update.
func TestReplyDuringFanoutIsNotOverwritten(t *testing.T) {
	d, _ := newTestDB(t)
	notif := &inlineReplyNotifier{}
	notif.wakes = 0
	e := New(d, Options{
		Notifier: notif,
		Classify: classifyAs(verdictNeedsHuman),
		WakeReply: func(context.Context, string, string) error {
			notif.wakes++
			return nil
		},
	})
	notif.e = e
	seedWaitingSession(t, d, "race1", waitAskUser)
	mustUpsert(t, e, "race1", PolicySpec{
		Enabled: true, ClassifyAfterSeconds: 0, MaxNudges: 5,
		Modules: Modules{Notifiers: []string{"inbox"}},
	})

	if res := mustTick(t, e, "race1"); res.Action != ActionEscalate {
		t.Fatalf("tick action=%q want escalate", res.Action)
	}
	esc, ok := escFor(t, e, "race1")
	if !ok {
		t.Fatal("no escalation")
	}
	if esc["status"] != "resolved" || esc["resolution"] != "resolved" {
		t.Fatalf("reply during fan-out was overwritten: %v", esc)
	}
	if esc["reply"] != "inline reply" {
		t.Fatalf("escalation reply=%v want inline reply", esc["reply"])
	}
	if notif.wakes != 1 {
		t.Fatalf("wakes=%d want 1", notif.wakes)
	}
}
