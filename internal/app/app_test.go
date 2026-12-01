package app

import "testing"

// The composition root must fail closed: an empty Components reports every
// required dependency missing, in deterministic order.
func TestMissingWhenEmpty(t *testing.T) {
	got := Components{}.Missing()
	want := []string{"ResourceStore", "EventLog", "Supervisor", "TurnQueue", "SecretResolver"}
	if len(got) != len(want) {
		t.Fatalf("missing=%v want %v", got, want)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("missing[%d]=%q want %q (order stable)", i, got[i], want[i])
		}
	}
}
