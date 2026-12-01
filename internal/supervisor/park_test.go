package supervisor

import (
	"context"
	"testing"
)

func newParkFixture() (*Supervisor, *Store) {
	st := NewStore()
	st.Put(&Session{ID: "s1", WorkspaceID: "ws", EnvironmentID: "env"})
	// Park does not touch the adapter or the queue, so both may be nil here.
	return New(nil, nil, st, Options{}), st
}

func TestParkSetsWaitingAndReason(t *testing.T) {
	sup, st := newParkFixture()
	if err := sup.Park(context.Background(), "s1", "permission"); err != nil {
		t.Fatalf("park: %v", err)
	}
	rec, _ := st.Get("s1")
	if rec.Status != statusWaiting || rec.WaitReason != "permission" {
		t.Fatalf("status=%q reason=%q want waiting/permission", rec.Status, rec.WaitReason)
	}
}

func TestParkDefaultsReason(t *testing.T) {
	sup, st := newParkFixture()
	if err := sup.Park(context.Background(), "s1", ""); err != nil {
		t.Fatalf("park: %v", err)
	}
	rec, _ := st.Get("s1")
	if rec.WaitReason != "ask_user" {
		t.Fatalf("reason=%q want ask_user", rec.WaitReason)
	}
}

func TestParkRejectsMissingAndBusy(t *testing.T) {
	sup, _ := newParkFixture()
	if err := sup.Park(context.Background(), "missing", "ask_user"); !isCode(err, "session_not_found") {
		t.Fatalf("missing: err=%v want session_not_found", err)
	}
	sup.mu.Lock()
	sup.active["s1"] = "turn_x"
	sup.mu.Unlock()
	if err := sup.Park(context.Background(), "s1", "ask_user"); !isCode(err, "session_busy") {
		t.Fatalf("busy: err=%v want session_busy", err)
	}
}

func TestWaitReasonForStop(t *testing.T) {
	cases := map[string]string{
		"refusal":           "blocker",
		"error":             "error",
		"end_turn":          "supervision",
		"max_tokens":        "supervision",
		"max_turn_requests": "supervision",
		"cancelled":         "supervision",
		"":                  "supervision",
	}
	for stop, want := range cases {
		if got := waitReasonForStop(stop); got != want {
			t.Errorf("waitReasonForStop(%q)=%q want %q", stop, got, want)
		}
	}
}
