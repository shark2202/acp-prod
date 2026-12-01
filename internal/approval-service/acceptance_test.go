package approvalservice

import (
	"context"
	"testing"
	"time"

	"acpprod/internal/ports"
)

// A3：超时 deny；回合结束撤销未决；状态 CAS 防竞争。
func TestAcceptance_A3(t *testing.T) {
	d := newApprovalDB(t)
	s := New(d, Options{})
	seedSession(t, d, "s1")

	// Timeout denies (fail-closed) — an expired approval can never be approved.
	timeoutID := mustRequest(t, s, "s1", "t1", time.Hour)
	if err := s.Expire(context.Background(), time.Now().UTC().Add(2*time.Hour)); err != nil {
		t.Fatalf("expire: %v", err)
	}
	if got := statusOf(t, s, timeoutID); got != "expired" {
		t.Fatalf("A3: expired approval status=%q want expired", got)
	}

	// Turn end revokes the still-pending approvals of that turn.
	pendingID := mustRequest(t, s, "s1", "t2", time.Hour)
	if err := s.RevokeForTurn(context.Background(), "s1", "t2"); err != nil {
		t.Fatalf("revoke: %v", err)
	}
	if got := statusOf(t, s, pendingID); got != "cancelled" {
		t.Fatalf("A3: revoked approval status=%q want cancelled", got)
	}

	// CAS: a conflicting decision on an already-decided row is a 412 race.
	raceID := mustRequest(t, s, "s1", "t3", time.Hour)
	if err := s.Decide(context.Background(), raceID, ports.ApprovalDecision{Approved: true, By: "human"}); err != nil {
		t.Fatalf("decide approve: %v", err)
	}
	if err := s.Decide(context.Background(), raceID, ports.ApprovalDecision{Approved: false, By: "human"}); err == nil {
		t.Fatal("A3: conflicting decision must fail the CAS")
	}
	if got := statusOf(t, s, raceID); got != "approved" {
		t.Fatalf("A3: race row status=%q want approved (first decision wins)", got)
	}
}
