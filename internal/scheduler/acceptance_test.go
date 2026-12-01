package scheduler

import (
	"context"
	"testing"
	"time"
)

// a1Implemented is true: the scheduler is implemented, so this acceptance test
// asserts the real behaviour instead of skipping.
const a1Implemented = true

// TestAcceptance_S4 is the executable form of detailed-design/scheduler.md S4:
// one_shot/at/delay complete after one run; delay is materialized once and is
// not recomputed across restart/reload; next_run_at/scheduled_for stay stable.
func TestAcceptance_S4(t *testing.T) {
	const criterion = "S4：one_shot/at/delay 执行后 completed；delay 重启/重复 apply 不重算；max_runs/expires 到点停用；next_run_at/scheduled_for 稳定。"
	if !a1Implemented {
		t.Skipf("A0-6 deferred: criterion %s", criterion)
	}
	now := time.Date(2026, 12, 1, 9, 0, 0, 0, time.UTC)
	d := openDB(t)
	s := newSched(t, d, now)
	out := createTrigger(t, s, map[string]any{
		"type": "schedule", "name": "delay-s4",
		"target":          map[string]any{"kind": "session", "session": "sess_s4"},
		"schedule":        map[string]any{"delay": "30m"},
		"prompt_template": "run",
	})
	wantNext := now.Add(30 * time.Minute).Format(time.RFC3339)
	if out["next_run_at"] != wantNext || out["scheduled_for"] != wantNext {
		t.Fatalf("delay not materialized: next=%v scheduled=%v want %s (%s)",
			out["next_run_at"], out["scheduled_for"], wantNext, criterion)
	}

	// Reload on a later clock (restart / repeated apply) must not recompute.
	restarted := newSched(t, d, now.Add(10*time.Minute))
	if err := restarted.Reload(context.Background(), out["id"].(string)); err != nil {
		t.Fatalf("Reload: %v", err)
	}
	again, _ := restarted.GetTrigger(context.Background(), testEnv, out["id"].(string))
	if again["next_run_at"] != wantNext || again["scheduled_for"] != wantNext {
		t.Fatalf("reload recomputed delay: next=%v scheduled=%v want %s (%s)",
			again["next_run_at"], again["scheduled_for"], wantNext, criterion)
	}

	// Once due and injected, the one-shot is terminal and does not re-run.
	due := newSched(t, d, now.Add(31*time.Minute))
	inj := &fakeInjector{}
	if err := due.Step(context.Background(), inj); err != nil {
		t.Fatalf("Step: %v", err)
	}
	if inj.count() != 1 {
		t.Fatalf("one-shot injected %d turns, want 1 (%s)", inj.count(), criterion)
	}
	done, _ := due.GetTrigger(context.Background(), testEnv, out["id"].(string))
	if done["completed"] != true || done["enabled"] != false {
		t.Fatalf("one-shot not completed: completed=%v enabled=%v (%s)",
			done["completed"], done["enabled"], criterion)
	}
	if err := due.Step(context.Background(), inj); err != nil {
		t.Fatalf("second Step: %v", err)
	}
	if inj.count() != 1 {
		t.Fatalf("completed one-shot re-ran (%s)", criterion)
	}
}
