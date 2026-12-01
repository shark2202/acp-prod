package scheduler

import (
	"context"
	"strings"
	"sync"
	"testing"
	"time"

	"acpprod/internal/platform/db"
	"acpprod/internal/ports"
)

var testEnv = ports.EnvScope{WorkspaceID: "ws1", EnvironmentID: "env1"}

func openDB(t *testing.T) *db.DB {
	t.Helper()
	d, err := db.Open("")
	if err != nil {
		t.Fatalf("open db: %v", err)
	}
	if err := d.Migrate(context.Background()); err != nil {
		t.Fatalf("migrate: %v", err)
	}
	return d
}

func newSched(t *testing.T, d *db.DB, now time.Time) *Scheduler {
	t.Helper()
	return New(d, Options{Now: func() time.Time { return now }, LateTolerance: time.Second})
}

func createTrigger(t *testing.T, s *Scheduler, body map[string]any) map[string]any {
	t.Helper()
	out, err := s.CreateTrigger(context.Background(), testEnv, body)
	if err != nil {
		t.Fatalf("CreateTrigger: %v", err)
	}
	return out
}

type injectorCall struct {
	sessionID string
	input     ports.TurnInput
}

type fakeInjector struct {
	mu      sync.Mutex
	calls   []injectorCall
	byKey   map[string]ports.TurnID
	busy    bool
	cancels []string
}

func (f *fakeInjector) Prompt(_ context.Context, sessionID string, in ports.TurnInput) (ports.TurnID, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.byKey == nil {
		f.byKey = map[string]ports.TurnID{}
	}
	if id, ok := f.byKey[in.IdempotencyKey]; ok && in.IdempotencyKey != "" {
		return id, nil
	}
	id := ports.TurnID("turn_" + string(rune('a'+len(f.calls))))
	f.calls = append(f.calls, injectorCall{sessionID: sessionID, input: in})
	if in.IdempotencyKey != "" {
		f.byKey[in.IdempotencyKey] = id
	}
	return id, nil
}

func (f *fakeInjector) Snapshot(context.Context, string) (ports.SessionSnapshot, error) {
	status := "idle"
	if f.busy {
		status = "running"
	}
	return ports.SessionSnapshot{Status: status}, nil
}

func (f *fakeInjector) ActiveTurn(string) (string, bool) { return "turn_active", f.busy }
func (f *fakeInjector) Cancel(_ context.Context, id string) error {
	f.mu.Lock()
	f.cancels = append(f.cancels, id)
	f.mu.Unlock()
	return nil
}

func (f *fakeInjector) count() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return len(f.calls)
}

func (f *fakeInjector) last() injectorCall {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.calls[len(f.calls)-1]
}

func TestS2_ScheduleValidation(t *testing.T) {
	now := time.Date(2026, 12, 1, 9, 0, 0, 0, time.UTC)
	s := newSched(t, openDB(t), now)
	ctx := context.Background()

	valid := []map[string]any{
		{"type": "schedule", "name": "cron", "target": map[string]any{"kind": "session", "session": "s1"},
			"schedule": map[string]any{"cron": "*/5 * * * *"}, "prompt_template": "x"},
		{"type": "schedule", "name": "interval", "target": map[string]any{"kind": "session", "session": "s1"},
			"schedule": map[string]any{"interval_seconds": 60}, "prompt_template": "x"},
		{"type": "schedule", "name": "at", "target": map[string]any{"kind": "session", "session": "s1"},
			"schedule": map[string]any{"at": "2026-12-02T09:00:00Z"}, "prompt_template": "x"},
		{"type": "schedule", "name": "delay", "target": map[string]any{"kind": "session", "session": "s1"},
			"schedule": map[string]any{"delay": "30m"}, "prompt_template": "x"},
	}
	for _, body := range valid {
		if _, err := s.CreateTrigger(ctx, testEnv, body); err != nil {
			t.Fatalf("valid body %v rejected: %v", body["name"], err)
		}
	}

	invalid := []map[string]any{
		{"type": "schedule", "target": map[string]any{"kind": "session", "session": "s1"},
			"schedule": map[string]any{"cron": "bad"}, "prompt_template": "x"},
		{"type": "schedule", "target": map[string]any{"kind": "session", "session": "s1"},
			"schedule": map[string]any{}, "prompt_template": "x"},
		{"type": "schedule", "target": map[string]any{"kind": "session", "session": "s1"},
			"schedule": map[string]any{"cron": "*/5 * * * *", "interval_seconds": 5}, "prompt_template": "x"},
		{"type": "schedule", "target": map[string]any{"kind": "session", "session": "s1"},
			"schedule": map[string]any{"at": "2020-01-01T00:00:00Z"}, "prompt_template": "x"},
		{"type": "schedule", "target": map[string]any{"kind": "session", "session": "s1"},
			"schedule": map[string]any{"delay": "500ms"}, "prompt_template": "x"},
		{"type": "schedule", "target": map[string]any{"kind": "session", "session": "s1"},
			"schedule": map[string]any{"delay": "5m", "misfire_policy": "run_all"}, "prompt_template": "x"},
		{"type": "schedule", "target": map[string]any{"kind": "session", "session": "s1"},
			"schedule": map[string]any{"delay": "5m", "one_shot": false}, "prompt_template": "x"},
	}
	for i, body := range invalid {
		_, err := s.CreateTrigger(ctx, testEnv, body)
		if err == nil {
			t.Fatalf("invalid body %d accepted", i)
		}
		pe, ok := err.(*ports.Error)
		if !ok || pe.Code != "invalid_schedule" {
			t.Fatalf("invalid body %d code=%v, want invalid_schedule", i, err)
		}
	}
}

func TestNextCronUTC(t *testing.T) {
	from := time.Date(2026, 12, 1, 10, 2, 0, 0, time.UTC)
	next, err := nextCron(mustParseCron(t, "*/5 * * * *"), from)
	if err != nil {
		t.Fatal(err)
	}
	want := time.Date(2026, 12, 1, 10, 5, 0, 0, time.UTC)
	if !next.Equal(want) {
		t.Fatalf("next=%s want %s", next, want)
	}
}

func mustParseCron(t *testing.T, expr string) *cronSpec {
	t.Helper()
	c, err := parseCron(expr)
	if err != nil {
		t.Fatalf("parseCron(%q): %v", expr, err)
	}
	return c
}

func TestS4_DelayMaterializedAndOneShotCompletes(t *testing.T) {
	now := time.Date(2026, 12, 1, 9, 0, 0, 0, time.UTC)
	d := openDB(t)
	s := newSched(t, d, now)
	out := createTrigger(t, s, map[string]any{
		"type": "schedule", "name": "delayed",
		"target":          map[string]any{"kind": "session", "session": "sess_1"},
		"schedule":        map[string]any{"delay": "30m"},
		"prompt_template": "do it",
	})
	wantNext := now.Add(30 * time.Minute).Format(time.RFC3339)
	if out["next_run_at"] != wantNext || out["scheduled_for"] != wantNext {
		t.Fatalf("next/scheduled = %v/%v, want %s", out["next_run_at"], out["scheduled_for"], wantNext)
	}

	// A restart (new instance, later clock) must not recompute the delay.
	restarted := newSched(t, d, now.Add(10*time.Minute))
	if err := restarted.Reload(context.Background(), out["id"].(string)); err != nil {
		t.Fatalf("Reload: %v", err)
	}
	got, _ := restarted.GetTrigger(context.Background(), testEnv, out["id"].(string))
	if got["next_run_at"] != wantNext {
		t.Fatalf("reload recomputed delay: %v want %s", got["next_run_at"], wantNext)
	}

	// Advance to due and drive: the one-shot must complete exactly once.
	later := newSched(t, d, now.Add(31*time.Minute))
	inj := &fakeInjector{}
	if err := later.Step(context.Background(), inj); err != nil {
		t.Fatalf("Step: %v", err)
	}
	if inj.count() != 1 {
		t.Fatalf("injected %d turns, want 1", inj.count())
	}
	got, _ = later.GetTrigger(context.Background(), testEnv, out["id"].(string))
	if got["completed"] != true || got["enabled"] != false {
		t.Fatalf("one-shot not completed: completed=%v enabled=%v", got["completed"], got["enabled"])
	}
	if got["run_count"] != float64(1) && got["run_count"] != int64(1) {
		t.Fatalf("run_count=%v want 1", got["run_count"])
	}
	// A second tick must not re-run.
	if err := later.Step(context.Background(), inj); err != nil {
		t.Fatalf("second Step: %v", err)
	}
	if inj.count() != 1 {
		t.Fatalf("one-shot re-ran: %d injections", inj.count())
	}
}

func TestS3_MisfirePolicies(t *testing.T) {
	for _, tc := range []struct {
		policy  string
		want    int
		catchUp []bool
	}{
		{policy: "skip", want: 1, catchUp: []bool{false}},
		{policy: "run_once", want: 1, catchUp: []bool{true}},
		{policy: "run_all", want: 3, catchUp: []bool{false, true, true}},
	} {
		t.Run(tc.policy, func(t *testing.T) {
			now := time.Date(2026, 12, 1, 9, 0, 0, 0, time.UTC)
			d := openDB(t)
			s := newSched(t, d, now)
			out := createTrigger(t, s, map[string]any{
				"type": "schedule", "name": "iv",
				"target":          map[string]any{"kind": "session", "session": "sess_1"},
				"schedule":        map[string]any{"interval_seconds": 60, "misfire_policy": tc.policy},
				"prompt_template": "tick",
			})
			// Backdate 2.5 intervals so the claim sees three due instants.
			past := now.Add(-150 * time.Second).Format(time.RFC3339)
			if _, err := d.ExecContext(context.Background(),
				`UPDATE trigger SET next_run_at=?, scheduled_for=? WHERE id=?`, past, past, out["id"]); err != nil {
				t.Fatal(err)
			}
			runs, err := s.ClaimDue(context.Background(), now, 10)
			if err != nil {
				t.Fatalf("ClaimDue: %v", err)
			}
			if len(runs) != tc.want {
				t.Fatalf("runs=%d want %d", len(runs), tc.want)
			}
			for i, r := range runs {
				if r.CatchUp != tc.catchUp[i] {
					t.Fatalf("run %d catch_up=%v want %v", i, r.CatchUp, tc.catchUp[i])
				}
			}
			got, _ := s.GetTrigger(context.Background(), testEnv, out["id"].(string))
			next, _ := time.Parse(time.RFC3339, got["next_run_at"].(string))
			if !next.After(now) {
				t.Fatalf("next_run_at %s not advanced past now", next)
			}
		})
	}
}

func TestA2_3_RestartNoLossNoDoubleRun(t *testing.T) {
	now := time.Date(2026, 12, 1, 9, 0, 0, 0, time.UTC)
	d := openDB(t)
	s1 := newSched(t, d, now)
	out := createTrigger(t, s1, map[string]any{
		"type": "schedule", "name": "iv",
		"target":          map[string]any{"kind": "session", "session": "sess_1"},
		"schedule":        map[string]any{"interval_seconds": 60},
		"prompt_template": "tick",
	})
	past := now.Add(-time.Minute).Format(time.RFC3339)
	if _, err := d.ExecContext(context.Background(),
		`UPDATE trigger SET next_run_at=?, scheduled_for=? WHERE id=?`, past, past, out["id"]); err != nil {
		t.Fatal(err)
	}
	// Simulate a crash right after ClaimDue: the run is claimed but not injected.
	runs, err := s1.ClaimDue(context.Background(), now, 10)
	if err != nil || len(runs) != 1 {
		t.Fatalf("ClaimDue: %v runs=%d", err, len(runs))
	}

	// New process instance over the same DB recovers the claimed run.
	s2 := newSched(t, d, now.Add(time.Second))
	inj := &fakeInjector{}
	if err := s2.RecoverPending(context.Background(), inj); err != nil {
		t.Fatalf("RecoverPending: %v", err)
	}
	if inj.count() != 1 {
		t.Fatalf("recovered injections=%d want 1", inj.count())
	}
	if !strings.HasPrefix(inj.last().input.IdempotencyKey, "trigger_run:"+runs[0].ID) {
		t.Fatalf("idempotency key=%q, want trigger_run:%s", inj.last().input.IdempotencyKey, runs[0].ID)
	}

	// A second recovery pass must not re-drive a completed run.
	if err := s2.RecoverPending(context.Background(), inj); err != nil {
		t.Fatalf("second RecoverPending: %v", err)
	}
	if inj.count() != 1 {
		t.Fatalf("run re-injected after completion: %d", inj.count())
	}
	got, _ := s2.GetTrigger(context.Background(), testEnv, out["id"].(string))
	if got["run_count"] != int64(1) && got["run_count"] != float64(1) {
		t.Fatalf("run_count=%v want 1", got["run_count"])
	}
}

func TestRunTriggerInjectsEnvelopeWithPayload(t *testing.T) {
	now := time.Date(2026, 12, 1, 9, 0, 0, 0, time.UTC)
	s := newSched(t, openDB(t), now)
	out := createTrigger(t, s, map[string]any{
		"type": "manual", "name": "adhoc",
		"target":          map[string]any{"kind": "session", "session": "sess_9"},
		"prompt_template": "repo={{payload.repo}} run={{payload.run_id}}",
		"payload_mode":    "json_block",
	})
	runID, err := s.RunTrigger(context.Background(), testEnv, out["id"].(string),
		map[string]any{"repo": "acme/app", "run_id": 8812})
	if err != nil {
		t.Fatalf("RunTrigger: %v", err)
	}
	inj := &fakeInjector{}
	if err := s.Step(context.Background(), inj); err != nil {
		t.Fatalf("Step: %v", err)
	}
	if inj.count() != 1 {
		t.Fatalf("injections=%d want 1", inj.count())
	}
	call := inj.last()
	if call.sessionID != "sess_9" || call.input.Source != "trigger" {
		t.Fatalf("bad injection: session=%s source=%s", call.sessionID, call.input.Source)
	}
	if !strings.Contains(call.input.Text, "[TRIGGER: manual/adhoc]") {
		t.Fatalf("envelope missing source header: %s", call.input.Text)
	}
	if !strings.Contains(call.input.Text, "repo=acme/app") || !strings.Contains(call.input.Text, "run=8812") {
		t.Fatalf("template not rendered: %s", call.input.Text)
	}
	if !strings.Contains(call.input.Text, `"run_id":8812`) {
		t.Fatalf("payload block missing: %s", call.input.Text)
	}
	if call.input.IdempotencyKey != "trigger_run:"+runID {
		t.Fatalf("idempotency key=%q", call.input.IdempotencyKey)
	}
}

func TestS3_ConcurrencySkipWhenSessionBusy(t *testing.T) {
	now := time.Date(2026, 12, 1, 9, 0, 0, 0, time.UTC)
	s := newSched(t, openDB(t), now)
	out := createTrigger(t, s, map[string]any{
		"type": "manual", "name": "busy",
		"target":          map[string]any{"kind": "session", "session": "sess_busy"},
		"schedule":        map[string]any{"interval_seconds": 60, "concurrency": "skip"},
		"prompt_template": "x",
	})
	past := now.Add(-time.Minute).Format(time.RFC3339)
	_, _ = s.db.ExecContext(context.Background(),
		`UPDATE trigger SET next_run_at=?, scheduled_for=? WHERE id=?`, past, past, out["id"])
	inj := &fakeInjector{busy: true}
	if err := s.Step(context.Background(), inj); err != nil {
		t.Fatalf("Step: %v", err)
	}
	if inj.count() != 0 {
		t.Fatalf("busy skip injected %d turns, want 0", inj.count())
	}
}

// TestS3_RunAllCatchUpCap proves a large misfire backlog is bounded by the
// MaxCatchUp cap (default 10) instead of replaying every missed interval.
func TestS3_RunAllCatchUpCap(t *testing.T) {
	now := time.Date(2026, 12, 1, 9, 0, 0, 0, time.UTC)
	d := openDB(t)
	s := newSched(t, d, now)
	out := createTrigger(t, s, map[string]any{
		"type": "schedule", "name": "iv",
		"target":          map[string]any{"kind": "session", "session": "sess_1"},
		"schedule":        map[string]any{"interval_seconds": 60, "misfire_policy": "run_all"},
		"prompt_template": "tick",
	})
	// Backdate one hour = 60 missed one-minute intervals, far above the cap.
	past := now.Add(-time.Hour).Format(time.RFC3339)
	if _, err := d.ExecContext(context.Background(),
		`UPDATE trigger SET next_run_at=?, scheduled_for=? WHERE id=?`, past, past, out["id"]); err != nil {
		t.Fatal(err)
	}
	runs, err := s.ClaimDue(context.Background(), now, 100)
	if err != nil {
		t.Fatalf("ClaimDue: %v", err)
	}
	if len(runs) != 10 {
		t.Fatalf("catch-up runs=%d want cap 10", len(runs))
	}
	if runs[0].CatchUp {
		t.Fatalf("first run must not be catch_up")
	}
	for i := 1; i < len(runs); i++ {
		if !runs[i].CatchUp {
			t.Fatalf("run %d catch_up=false want true", i)
		}
	}
	got, _ := s.GetTrigger(context.Background(), testEnv, out["id"].(string))
	next, _ := time.Parse(time.RFC3339, got["next_run_at"].(string))
	if !next.After(now) {
		t.Fatalf("next_run_at %s not advanced past now after capped claim", next)
	}
}

// TestS3_AtDelayRejectRunAll proves run_all is rejected for one-shot kinds
// (at/delay), whose backlog cannot be reconstructed.
func TestS3_AtDelayRejectRunAll(t *testing.T) {
	now := time.Date(2026, 12, 1, 9, 0, 0, 0, time.UTC)
	s := newSched(t, openDB(t), now)
	for _, sched := range []map[string]any{
		{"at": now.Add(time.Hour).Format(time.RFC3339), "misfire_policy": "run_all"},
		{"delay": "5m", "misfire_policy": "run_all"},
	} {
		_, err := s.CreateTrigger(context.Background(), testEnv, map[string]any{
			"type": "schedule", "name": "oneshot",
			"target":          map[string]any{"kind": "session", "session": "sess_1"},
			"schedule":        sched,
			"prompt_template": "x",
		})
		pe, ok := err.(*ports.Error)
		if !ok || pe.Code != "invalid_schedule" || !strings.Contains(pe.Message, "run_all") {
			t.Fatalf("schedule %v: err=%v, want invalid_schedule rejecting run_all", sched, err)
		}
	}
}

// TestA2_3_InjectedCrashWindowLinksNotReinjects covers the A2-3 crash window
// that can lose or duplicate work: process 1 marked the run 'injecting' and
// durably enqueued its turn (idempotency key trigger_run:<run>), then crashed
// before the terminal write. Process 2 must LINK that turn, never inject again.
func TestA2_3_InjectedCrashWindowLinksNotReinjects(t *testing.T) {
	ctx := context.Background()
	now := time.Date(2026, 12, 1, 9, 0, 0, 0, time.UTC)
	d := openDB(t)
	s1 := newSched(t, d, now)
	out := createTrigger(t, s1, map[string]any{
		"type": "schedule", "name": "iv",
		"target":          map[string]any{"kind": "session", "session": "sess_1"},
		"schedule":        map[string]any{"interval_seconds": 60},
		"prompt_template": "tick",
	})
	past := now.Add(-time.Minute).Format(time.RFC3339)
	if _, err := d.ExecContext(ctx,
		`UPDATE trigger SET next_run_at=?, scheduled_for=? WHERE id=?`, past, past, out["id"]); err != nil {
		t.Fatal(err)
	}
	runs, err := s1.ClaimDue(ctx, now, 10)
	if err != nil || len(runs) != 1 {
		t.Fatalf("ClaimDue: %v runs=%d", err, len(runs))
	}
	runID := runs[0].ID

	// Process 1 reached the injection border and enqueued the turn durably. The
	// turn table FKs to agent_session, so seed the minimal session row first.
	ts := now.Format(time.RFC3339)
	if _, err := d.ExecContext(ctx, `
		INSERT INTO agent (id, key, workspace_id, environment_id, name, adapter, argv,
		  access_mode, status, generation, created_at, updated_at)
		VALUES ('agt_test', 'fake', ?, ?, 'fake', 'fake', '[]', 'managed', 'available', 1, ?, ?)`,
		testEnv.WorkspaceID, testEnv.EnvironmentID, ts, ts); err != nil {
		t.Fatalf("seed agent: %v", err)
	}
	if _, err := d.ExecContext(ctx, `
		INSERT INTO agent_session (id, key, workspace_id, environment_id, agent_id, status, mode,
		  permission_policy, supervision_enabled, generation, created_at, updated_at)
		VALUES ('sess_1', 'sess_1', ?, ?, 'agt_test', 'idle', 'managed', 'deny-all', 0, 1, ?, ?)`,
		testEnv.WorkspaceID, testEnv.EnvironmentID, ts, ts); err != nil {
		t.Fatalf("seed session: %v", err)
	}
	if _, err := d.ExecContext(ctx,
		`UPDATE trigger_run SET status='injecting', session_id=? WHERE id=?`, "sess_1", runID); err != nil {
		t.Fatal(err)
	}
	if _, err := d.ExecContext(ctx, `
		INSERT INTO turn
		  (id, session_id, workspace_id, environment_id, status, source, input, idempotency_key, trace_id, queued_at)
		VALUES ('turn_prev', 'sess_1', ?, ?, 'queued', 'trigger', '{}', ?, ?, ?)`,
		testEnv.WorkspaceID, testEnv.EnvironmentID, "trigger_run:"+runID, runID, ts); err != nil {
		t.Fatal(err)
	}

	// Process 2 recovers: the durable turn row proves the enqueue happened, so the
	// run is linked (no second injection).
	s2 := newSched(t, d, now.Add(time.Second))
	inj := &fakeInjector{}
	if err := s2.RecoverPending(ctx, inj); err != nil {
		t.Fatalf("RecoverPending: %v", err)
	}
	if inj.count() != 0 {
		t.Fatalf("recovery re-injected %d times, want 0 (link only)", inj.count())
	}
	var status, turnID string
	if err := d.QueryRowContext(ctx,
		`SELECT status, turn_id FROM trigger_run WHERE id=?`, runID).Scan(&status, &turnID); err != nil {
		t.Fatal(err)
	}
	if status != "injected" || turnID != "turn_prev" {
		t.Fatalf("run status=%q turn_id=%q want injected/turn_prev", status, turnID)
	}
	got, _ := s2.GetTrigger(ctx, testEnv, out["id"].(string))
	if got["run_count"] != float64(1) && got["run_count"] != int64(1) {
		t.Fatalf("run_count=%v want 1", got["run_count"])
	}
	// A later tick must not inject either (the run is terminal and next_run_at
	// already advanced past now).
	if err := s2.Step(ctx, inj); err != nil {
		t.Fatalf("Step: %v", err)
	}
	if inj.count() != 0 {
		t.Fatalf("subsequent Step re-injected: %d", inj.count())
	}
}
