package supervisor

import (
	"testing"
	"time"

	turn "acpprod/internal/turn-queue"
)

// FR-S4: Shutdown stops the reclaim janitor goroutine; a supervisor with no
// limit never starts one.
func TestFR_S4_ShutdownStopsJanitor(t *testing.T) {
	store := NewStore()
	q := turn.New(turn.Options{Gate: store, RetryAfter: 100 * time.Millisecond})
	s := New(nil, q, store, Options{IdleTTL: time.Hour, ReclaimInterval: time.Hour})
	if s.janitorDone == nil {
		t.Fatal("janitor not started despite IdleTTL")
	}
	s.Shutdown()
	select {
	case <-s.janitorDone:
	case <-time.After(2 * time.Second):
		t.Fatal("janitor still running after Shutdown")
	}

	disabled := New(nil, q, NewStore(), Options{})
	if disabled.janitorDone != nil {
		t.Fatal("janitor started with reclaim disabled")
	}
	disabled.Shutdown()
}

// List returns detached copies: mutating one never changes the store.
func TestStoreListReturnsCopies(t *testing.T) {
	store := NewStore()
	store.Put(&Session{ID: "s1", Status: statusIdle})
	list := store.List()
	if len(list) != 1 || list[0].ID != "s1" {
		t.Fatalf("List() = %+v", list)
	}
	list[0].Status = statusClosed
	if got, _ := store.Get("s1"); got.Status != statusIdle {
		t.Fatalf("List leaked a mutable record: status=%q", got.Status)
	}
}
