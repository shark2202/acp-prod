package api

import (
	"testing"
	"time"

	"acpprod/internal/ports"
)

func TestSelfTriggerRunBudget(t *testing.T) {
	now := time.Date(2026, 12, 3, 12, 0, 0, 0, time.UTC)
	s := NewServer(Deps{Now: func() time.Time { return now }})
	p := ports.Principal{Kind: "mcp_token", SessionID: "sess_self", Scopes: []string{ports.MCPPresetSelf}}
	for i := 0; i < selfTriggerRunsPerMinute; i++ {
		if !s.selfTriggerRunAllowed(p) {
			t.Fatalf("run %d/%d unexpectedly denied", i+1, selfTriggerRunsPerMinute)
		}
	}
	if s.selfTriggerRunAllowed(p) {
		t.Fatal("self trigger over budget was allowed")
	}
	// A different session has its own budget.
	other := p
	other.SessionID = "sess_other"
	if !s.selfTriggerRunAllowed(other) {
		t.Fatal("other session was denied")
	}
	// Non-self principals are not subject to this self-run budget.
	admin := ports.Principal{Kind: "api_key"}
	if !s.selfTriggerRunAllowed(admin) {
		t.Fatal("admin was denied by self budget")
	}
	now = now.Add(time.Minute + time.Second)
	if !s.selfTriggerRunAllowed(p) {
		t.Fatal("budget did not refill after the window")
	}
}
