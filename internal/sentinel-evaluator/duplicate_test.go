package sentinolevaluator

import (
	"context"
	"encoding/json"
	"fmt"
	"testing"

	event "acpprod/internal/event-bus-outbox"
	"acpprod/internal/platform/db"
	"acpprod/internal/ports"
)

// insertTurn seeds one completed turn row with a final assistant text.
func insertTurn(t *testing.T, d *db.DB, sid, id, output string) {
	t.Helper()
	if _, err := d.ExecContext(context.Background(), `
		INSERT INTO turn (id, session_id, workspace_id, environment_id, status, source, output,
		                  trace_id, queued_at, ended_at)
		VALUES (?, ?, ?, ?, 'succeeded', 'api', ?, ?, '2026-01-02T03:04:05Z', '2026-01-02T03:04:06Z')`,
		id, sid, testWS, testEnv, output, id); err != nil {
		t.Fatalf("seed turn %s: %v", id, err)
	}
}

// insertTurnCompleted seeds the turn.completed event carrying the tool sequence.
func insertTurnCompleted(t *testing.T, d *db.DB, sid, turnID string, _ int, tools []string) {
	t.Helper()
	data, _ := json.Marshal(map[string]any{"stop_reason": "end_turn", "tool_sequence": tools})
	var seq int
	if err := d.QueryRowContext(context.Background(),
		`SELECT COALESCE(MAX(seq), 0) + 1 FROM event WHERE workspace_id = ?`, testWS).Scan(&seq); err != nil {
		t.Fatalf("next event seq: %v", err)
	}
	if _, err := d.ExecContext(context.Background(), `
		INSERT INTO event (id, seq, workspace_id, environment_id, session_id, turn_id, type, occurred_at, data)
		VALUES (?, ?, ?, ?, ?, ?, 'turn.completed', '2026-01-02T03:04:06Z', ?)`,
		fmt.Sprintf("evt_%s_%d", turnID, seq), seq, testWS, testEnv, sid, turnID, string(data)); err != nil {
		t.Fatalf("seed turn.completed %s: %v", turnID, err)
	}
}

type anomalyRow struct {
	Type string
	Data map[string]any
}

func anomalyEvents(t *testing.T, d *db.DB, sid string) []anomalyRow {
	t.Helper()
	rows, err := d.QueryContext(context.Background(), `
		SELECT type, COALESCE(data, '') FROM event
		 WHERE session_id = ? AND type IN ('anomaly.detected', 'anomaly.resolved')
		 ORDER BY seq`, sid)
	if err != nil {
		t.Fatalf("query anomaly events: %v", err)
	}
	defer rows.Close()
	var out []anomalyRow
	for rows.Next() {
		var typ, raw string
		if err := rows.Scan(&typ, &raw); err != nil {
			t.Fatalf("scan anomaly event: %v", err)
		}
		var data map[string]any
		_ = json.Unmarshal([]byte(raw), &data)
		out = append(out, anomalyRow{Type: typ, Data: data})
	}
	return out
}

func dupPolicy(maxRepeats int) ResponseDuplicateSpec {
	return ResponseDuplicateSpec{
		Enabled:             true,
		SimilarityThreshold: defaultDuplicateThreshold,
		Consecutive:         defaultDuplicateConsec,
		MaxRepeats:          maxRepeats,
		Action:              "escalate",
	}
}

// SEN10: repeated normalized assistant text nudges first, then escalates(loop)
// once the repeats pass max_repeats. The hit happens before the classifier, and
// the nudge path uses the real supervision_state.nudge_count budget.
func TestResponseDuplicateTextLoop_SEN10(t *testing.T) {
	d, _ := newTestDB(t)
	classifierCalls := 0
	wakes := 0
	e := New(d, Options{
		Events: event.NewLog(d),
		Classify: func(context.Context, ports.ClassifyInput) (ports.ClassifyResult, error) {
			classifierCalls++
			return ports.ClassifyResult{Kind: verdictNeedsHuman}, nil
		},
		Wake: func(context.Context, string, string) error { wakes++; return nil },
	})
	seedWaitingSession(t, d, "duptext", "supervision")
	spec := policy(0, 5, true)
	spec.ResponseDuplicate = dupPolicy(3)
	mustUpsert(t, e, "duptext", spec)

	insertTurn(t, d, "duptext", "trn_dup_1", "Same answer, **bold**.")
	insertTurn(t, d, "duptext", "trn_dup_2", "same   answer bold")
	if res := mustTick(t, e, "duptext"); res.Action != ActionNudge || res.Reason != "duplicate_detected" {
		t.Fatalf("first duplicate hit: res=%+v want nudge/duplicate_detected", res)
	}
	if classifierCalls != 0 {
		t.Fatalf("classifier was consulted despite a deterministic duplicate hit (%d calls)", classifierCalls)
	}
	if wakes != 1 {
		t.Fatalf("wake calls=%d want 1", wakes)
	}
	evs := anomalyEvents(t, d, "duptext")
	if len(evs) != 1 || evs[0].Type != "anomaly.detected" {
		t.Fatalf("anomaly events=%v want one detected", evs)
	}
	if evs[0].Data["kind"] != "response_duplicate" || evs[0].Data["action"] != "nudge" {
		t.Fatalf("anomaly payload=%v", evs[0].Data)
	}

	insertTurn(t, d, "duptext", "trn_dup_3", "Same answer, **bold**.")
	insertTurn(t, d, "duptext", "trn_dup_4", "same answer bold")
	if res := mustTick(t, e, "duptext"); res.Action != ActionNudge {
		t.Fatalf("third repeat: res=%+v want nudge", res)
	}
	insertTurn(t, d, "duptext", "trn_dup_5", "same answer bold")
	if res := mustTick(t, e, "duptext"); res.Action != ActionEscalate {
		t.Fatalf("fourth repeat: res=%+v want escalate", res)
	}
	esc, ok := escFor(t, e, "duptext")
	if !ok || esc["kind"] != kindLoop || esc["reason"] != "duplicate_loop" {
		t.Fatalf("loop escalation=%v want kind=loop reason=duplicate_loop", esc)
	}
	var count int
	if err := d.QueryRowContext(context.Background(),
		`SELECT nudge_count FROM supervision_state WHERE session_id = 'duptext'`).Scan(&count); err != nil {
		t.Fatalf("read nudge_count: %v", err)
	}
	if count != 2 {
		t.Fatalf("nudge_count=%d want 2", count)
	}
	evs = anomalyEvents(t, d, "duptext")
	last := evs[len(evs)-1]
	if last.Type != "anomaly.detected" || last.Data["action"] != "escalate" {
		t.Fatalf("last anomaly=%v want detected/escalate", last)
	}
}

// SEN10: identical non-empty tool-call sequences hit even when the assistant
// text is entirely different.
func TestResponseDuplicateToolSequence_SEN10(t *testing.T) {
	d, _ := newTestDB(t)
	wakes := 0
	e := New(d, Options{Events: event.NewLog(d), Wake: func(context.Context, string, string) error { wakes++; return nil }})
	seedWaitingSession(t, d, "duptool", "supervision")
	spec := policy(0, 5, true)
	spec.ResponseDuplicate = dupPolicy(2)
	mustUpsert(t, e, "duptool", spec)

	tools := []string{"read_file", "write_file"}
	for i, text := range []string{"alpha result", "beta result"} {
		id := fmt.Sprintf("trn_tool_%d", i+1)
		insertTurn(t, d, "duptool", id, text)
		insertTurnCompleted(t, d, "duptool", id, i+1, tools)
	}
	if res := mustTick(t, e, "duptool"); res.Action != ActionNudge || res.Reason != "duplicate_detected" {
		t.Fatalf("tool duplicate: res=%+v want nudge", res)
	}
	evs := anomalyEvents(t, d, "duptool")
	if len(evs) == 0 || evs[0].Data["kind"] != "response_duplicate" {
		t.Fatalf("tool anomaly events=%v", evs)
	}
	detail, _ := evs[0].Data["detail"].(map[string]any)
	if detail["mode"] != "tool" {
		t.Fatalf("anomaly mode=%v want tool", detail["mode"])
	}

	// Same sequence once more: repeatCount 2 is still at max_repeats=2 and
	// nudges; the next identical turn (repeatCount 3) escalates the loop.
	id := "trn_tool_3"
	insertTurn(t, d, "duptool", id, "gamma result")
	insertTurnCompleted(t, d, "duptool", id, 3, tools)
	if res := mustTick(t, e, "duptool"); res.Action != ActionNudge {
		t.Fatalf("third tool run: res=%+v want nudge", res)
	}
	id = "trn_tool_4"
	insertTurn(t, d, "duptool", id, "delta result")
	insertTurnCompleted(t, d, "duptool", id, 4, tools)
	if res := mustTick(t, e, "duptool"); res.Action != ActionEscalate {
		t.Fatalf("past max_repeats tool run: res=%+v want escalate", res)
	}
	if esc, ok := escFor(t, e, "duptool"); !ok || esc["kind"] != kindLoop {
		t.Fatalf("tool loop escalation=%v", esc)
	}
	if wakes != 2 {
		t.Fatalf("wake calls=%d want 2", wakes)
	}
}

// SEN10: response_duplicate.enabled=false (or an explicit modules.detectors
// list without it) leaves the deterministic detector dormant: no nudge, no
// escalation, no anomaly.
func TestResponseDuplicateDisabled_SEN10(t *testing.T) {
	d, _ := newTestDB(t)
	wakes := 0
	e := New(d, Options{
		Events:   event.NewLog(d),
		Classify: classifyAs(verdictContinue),
		Wake:     func(context.Context, string, string) error { wakes++; return nil },
	})
	for _, tc := range []struct {
		sid  string
		spec PolicySpec
	}{
		{
			sid: "dupdisabled",
			spec: func() PolicySpec {
				p := policy(0, 5, true)
				p.ResponseDuplicate = dupPolicy(3)
				p.ResponseDuplicate.Enabled = false
				return p
			}(),
		},
		{
			sid: "dupexcluded",
			spec: func() PolicySpec {
				p := policy(0, 5, true)
				p.ResponseDuplicate = dupPolicy(3)
				p.Modules.Detectors = []string{"response_timeout"}
				return p
			}(),
		},
	} {
		seedWaitingSession(t, d, tc.sid, "supervision")
		mustUpsert(t, e, tc.sid, tc.spec)
		insertTurn(t, d, tc.sid, "trn_"+tc.sid+"_1", "identical answer")
		insertTurn(t, d, tc.sid, "trn_"+tc.sid+"_2", "identical answer")
		insertTurn(t, d, tc.sid, "trn_"+tc.sid+"_3", "identical answer")
		res := mustTick(t, e, tc.sid)
		if tc.sid == "dupdisabled" {
			// Detector off: the classifier path is the only remaining action.
			if res.Action != ActionNudge || res.Reason != "classifier_continue" {
				t.Fatalf("%s: res=%+v want classifier nudge", tc.sid, res)
			}
		} else {
			if res.Action != ActionNudge || res.Reason != "classifier_continue" {
				t.Fatalf("%s: res=%+v want classifier nudge", tc.sid, res)
			}
		}
		if got := anomalyEvents(t, d, tc.sid); len(got) != 0 {
			t.Fatalf("%s: disabled detector emitted anomalies: %v", tc.sid, got)
		}
	}
	if wakes != 2 {
		t.Fatalf("classifier nudges=%d want 2", wakes)
	}
}

// SEN10: when nudge is not an allowed action the detector still records the
// anomaly and never injects a turn; past max_repeats the loop escalation fires.
func TestResponseDuplicateNudgeDisabled_SEN10(t *testing.T) {
	d, _ := newTestDB(t)
	wakes := 0
	e := New(d, Options{
		Events:   event.NewLog(d),
		Classify: classifyAs(verdictNeedsHuman),
		Wake:     func(context.Context, string, string) error { wakes++; return nil },
	})
	seedWaitingSession(t, d, "dupnudgeoff", "supervision")
	spec := policy(0, 5, true)
	spec.ResponseDuplicate = dupPolicy(2)
	spec.Modules.Actions = []string{"escalate", "resolve"}
	mustUpsert(t, e, "dupnudgeoff", spec)

	insertTurn(t, d, "dupnudgeoff", "trn_off_1", "same reply")
	insertTurn(t, d, "dupnudgeoff", "trn_off_2", "same reply")
	res := mustTick(t, e, "dupnudgeoff")
	if res.Action != ActionNone || res.Reason != "duplicate_nudge_disabled" {
		t.Fatalf("nudge disabled: res=%+v want none/duplicate_nudge_disabled", res)
	}
	if wakes != 0 {
		t.Fatalf("nudge-disabled detector injected %d turns", wakes)
	}
	evs := anomalyEvents(t, d, "dupnudgeoff")
	if len(evs) != 1 || evs[0].Data["action"] != ActionNone {
		t.Fatalf("nudge-disabled anomaly=%v want action none", evs)
	}

	insertTurn(t, d, "dupnudgeoff", "trn_off_3", "same reply")
	insertTurn(t, d, "dupnudgeoff", "trn_off_4", "same reply")
	if res := mustTick(t, e, "dupnudgeoff"); res.Action != ActionEscalate {
		t.Fatalf("nudge-disabled past max repeats: res=%+v want escalate", res)
	}
	if esc, ok := escFor(t, e, "dupnudgeoff"); !ok || esc["kind"] != kindLoop {
		t.Fatalf("nudge-disabled loop escalation=%v", esc)
	}
}

// SEN10: hard blocker and the nudge budget still win over the loop breaker.
func TestResponseDuplicateOrdering_SEN10(t *testing.T) {
	d, _ := newTestDB(t)
	e := New(d, Options{Events: event.NewLog(d), Classify: classifyAs(verdictContinue)})

	seedWaitingSession(t, d, "dupblock", waitError)
	p := policy(0, 5, true)
	p.ResponseDuplicate = dupPolicy(3)
	mustUpsert(t, e, "dupblock", p)
	insertTurn(t, d, "dupblock", "trn_block_1", "same")
	insertTurn(t, d, "dupblock", "trn_block_2", "same")
	if res := mustTick(t, e, "dupblock"); res.Action != ActionEscalate {
		t.Fatalf("hard blocker: res=%+v want escalate", res)
	}
	if esc, _ := escFor(t, e, "dupblock"); esc["kind"] != kindBlocker {
		t.Fatalf("hard blocker kind=%v want blocker", esc["kind"])
	}
	if evs := anomalyEvents(t, d, "dupblock"); len(evs) != 0 {
		t.Fatalf("hard blocker path emitted anomaly: %v", evs)
	}

	seedWaitingSession(t, d, "dupbudget", "supervision")
	p = policy(0, 0, true)
	p.ResponseDuplicate = dupPolicy(3)
	mustUpsert(t, e, "dupbudget", p)
	insertTurn(t, d, "dupbudget", "trn_budget_1", "same")
	insertTurn(t, d, "dupbudget", "trn_budget_2", "same")
	if res := mustTick(t, e, "dupbudget"); res.Action != ActionEscalate {
		t.Fatalf("budget: res=%+v want escalate", res)
	}
	if esc, _ := escFor(t, e, "dupbudget"); esc["kind"] != kindHeartbeat {
		t.Fatalf("budget kind=%v want heartbeat", esc["kind"])
	}
}

// SEN10/docs 03: a later non-duplicate turn resolves a prior detection.
func TestResponseDuplicateResolved(t *testing.T) {
	d, _ := newTestDB(t)
	e := New(d, Options{Events: event.NewLog(d)})
	seedWaitingSession(t, d, "dupresolve", "supervision")
	spec := policy(0, 5, true)
	spec.ResponseDuplicate = dupPolicy(3)
	mustUpsert(t, e, "dupresolve", spec)

	insertTurn(t, d, "dupresolve", "trn_res_1", "same answer")
	insertTurn(t, d, "dupresolve", "trn_res_2", "same answer")
	if res := mustTick(t, e, "dupresolve"); res.Action != ActionNudge {
		t.Fatalf("seed hit: res=%+v want nudge", res)
	}
	insertTurn(t, d, "dupresolve", "trn_res_3", "different answer entirely")
	insertTurn(t, d, "dupresolve", "trn_res_4", "another distinct response")
	if res := mustTick(t, e, "dupresolve"); res.Action != ActionNone {
		t.Fatalf("resolved pass: res=%+v want none", res)
	}
	evs := anomalyEvents(t, d, "dupresolve")
	if len(evs) < 2 || evs[len(evs)-1].Type != "anomaly.resolved" {
		t.Fatalf("anomaly events=%v want trailing anomaly.resolved", evs)
	}
}

// SEN10: the threshold and consecutive count come from the per-session policy.
func TestResponseDuplicateThresholdConfigurable(t *testing.T) {
	d, _ := newTestDB(t)
	e := New(d, Options{
		Events:   event.NewLog(d),
		Classify: classifyAs(verdictContinue),
	})
	nearA := "the quick brown fox jumps over the lazy dog"
	nearB := "the quick brown cat jumps over the lazy dog" // similarity ~0.88 < 0.95

	seedWaitingSession(t, d, "duphigh", "supervision")
	high := policy(0, 5, true)
	high.ResponseDuplicate = dupPolicy(3)
	mustUpsert(t, e, "duphigh", high)
	insertTurn(t, d, "duphigh", "trn_high_1", nearA)
	insertTurn(t, d, "duphigh", "trn_high_2", nearB)
	if res := mustTick(t, e, "duphigh"); res.Reason != "classifier_continue" {
		t.Fatalf("threshold 0.95: res=%+v want classifier fallthrough", res)
	}
	if evs := anomalyEvents(t, d, "duphigh"); len(evs) != 0 {
		t.Fatalf("threshold 0.95 emitted anomaly: %v", evs)
	}

	seedWaitingSession(t, d, "duplow", "supervision")
	low := policy(0, 5, true)
	low.ResponseDuplicate = dupPolicy(3)
	low.ResponseDuplicate.SimilarityThreshold = 0.85
	mustUpsert(t, e, "duplow", low)
	insertTurn(t, d, "duplow", "trn_low_1", nearA)
	insertTurn(t, d, "duplow", "trn_low_2", nearB)
	if res := mustTick(t, e, "duplow"); res.Reason != "duplicate_detected" {
		t.Fatalf("threshold 0.85: res=%+v want duplicate_detected", res)
	}

	seedWaitingSession(t, d, "dupthree", "supervision")
	three := policy(0, 5, true)
	three.ResponseDuplicate = dupPolicy(3)
	three.ResponseDuplicate.Consecutive = 3
	mustUpsert(t, e, "dupthree", three)
	insertTurn(t, d, "dupthree", "trn_three_1", "identical answer")
	insertTurn(t, d, "dupthree", "trn_three_2", "identical answer")
	if res := mustTick(t, e, "dupthree"); res.Reason != "classifier_continue" {
		t.Fatalf("consecutive 3 with 2 turns: res=%+v want classifier fallthrough", res)
	}
	insertTurn(t, d, "dupthree", "trn_three_3", "identical answer")
	if res := mustTick(t, e, "dupthree"); res.Reason != "duplicate_detected" {
		t.Fatalf("consecutive 3 with 3 turns: res=%+v want duplicate_detected", res)
	}
}

func TestNormalizeAssistantTextSimilarity(t *testing.T) {
	if got := textSimilarity("Hello, **world**!", "hello   world"); got != 1 {
		t.Fatalf("markdown/whitespace normalization similarity=%v want 1", got)
	}
	if got := textSimilarity("the quick brown fox", "a completely different answer"); got >= 0.5 {
		t.Fatalf("unrelated similarity=%v want < 0.5", got)
	}
	if got := textSimilarity("", ""); got != 1 {
		t.Fatalf("empty similarity=%v want 1", got)
	}
	if got := textSimilarity("abc", "abc"); got != 1 {
		t.Fatalf("identical similarity=%v want 1", got)
	}
	if got := textSimilarity("abc", "xyz"); got != 0 {
		t.Fatalf("disjoint similarity=%v want 0", got)
	}
}
