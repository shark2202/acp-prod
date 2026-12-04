package sentinolevaluator

import (
	"context"
	"strings"
	"testing"
)

// SEN16: the nudge_append variables render from real acp_prod storage at
// injection time. wait_reason comes from the session row, stop_reason from the
// last session.parked/turn.completed event, recent_input from the newest
// non-supervision turn's persisted TurnInput, last_error from the newest turn
// error, and reason from the evaluator decision. last_assistant has no writer in
// this build and plan is never exposed, so both render empty rather than a
// guessed value. The append changes wording only: the action stays nudge and
// nudge_count increments once.
func TestNudgeAppendRendersObservableSignals_SEN16(t *testing.T) {
	d, _ := newTestDB(t)
	var got string
	e := New(d, Options{
		Classify: classifyAs(verdictContinue),
		Wake: func(_ context.Context, _ string, text string) error {
			got = text
			return nil
		},
	})
	seedWaitingSession(t, d, "render", "supervision")
	ctx := context.Background()
	now := "2026-01-02T03:04:05Z"
	for _, row := range []struct {
		id, source, input string
		errText           any
	}{
		{"trn_render_1", "api", `{"Text":"fix the failing build","Source":"api"}`, nil},
		{"trn_render_2", "api", `{"Text":"retry with verbose logs","Source":"api"}`, "agent_crashed"},
		// A newer supervision turn must not replace the last human input.
		{"trn_render_3", "supervision", `{"Text":"Please continue and report your progress.","Source":"supervision"}`, nil},
	} {
		if _, err := d.ExecContext(ctx, `
			INSERT INTO turn (id, session_id, workspace_id, environment_id, status, source, input, error, trace_id, queued_at)
			VALUES (?, 'render', ?, ?, 'succeeded', ?, ?, ?, ?, ?)`,
			row.id, testWS, testEnv, row.source, row.input, row.errText, row.id, now); err != nil {
			t.Fatalf("seed turn %s: %v", row.id, err)
		}
	}
	if _, err := d.ExecContext(ctx, `
		INSERT INTO event (id, seq, workspace_id, environment_id, session_id, type, occurred_at, data)
		VALUES ('evt_render_1', 1, ?, ?, 'render', 'session.parked', ?, ?)`,
		testWS, testEnv, now, `{"wait_reason":"supervision","stop_reason":"max_tokens"}`); err != nil {
		t.Fatalf("seed event: %v", err)
	}

	spec := policy(0, 5, true)
	spec.NudgeAppend = "wait={{wait_reason}} stop={{stop_reason}} input={{recent_input}} " +
		"err={{last_error}} why={{reason}} last={{last_assistant}} plan={{plan}}"
	mustUpsert(t, e, "render", spec)

	res := mustTick(t, e, "render")
	if res.Action != ActionNudge {
		t.Fatalf("action=%q want nudge", res.Action)
	}
	want := defaultNudgeText + nudgeAppendSeparator +
		"wait=supervision stop=max_tokens input=retry with verbose logs " +
		"err=agent_crashed why=classifier_continue last= plan="
	if got != want {
		t.Fatalf("injected turn text:\n got %q\nwant %q", got, want)
	}
	if strings.Contains(got, "{{") || strings.Contains(got, "}}") {
		t.Fatalf("injected turn kept an unrendered template token: %q", got)
	}

	var count int
	if err := d.QueryRowContext(ctx,
		`SELECT nudge_count FROM supervision_state WHERE session_id = 'render'`).Scan(&count); err != nil {
		t.Fatalf("read nudge_count: %v", err)
	}
	if count != 1 {
		t.Fatalf("nudge_count=%d want 1 (append must not change the nudge budget)", count)
	}
}

// SEN16: with no append the fixed envelope is injected unchanged, so the
// zero-config path stays exactly as before.
func TestNudgeWithoutAppendUsesFixedEnvelope(t *testing.T) {
	d, _ := newTestDB(t)
	var got string
	e := New(d, Options{
		Classify: classifyAs(verdictContinue),
		Wake: func(_ context.Context, _ string, text string) error {
			got = text
			return nil
		},
	})
	seedWaitingSession(t, d, "plain", "supervision")
	mustUpsert(t, e, "plain", policy(0, 5, true))
	if res := mustTick(t, e, "plain"); res.Action != ActionNudge {
		t.Fatalf("action=%q reason=%q want nudge", res.Action, res.Reason)
	}
	if got != defaultNudgeText {
		t.Fatalf("injected %q, want the fixed envelope %q", got, defaultNudgeText)
	}
}

// SEN16: substitution is literal, single pass, and preserves a token outside the
// whitelist instead of evaluating or silently dropping it. Write-time validation
// makes that token unreachable through the product surface; the renderer must
// not invent expression support.
func TestRenderNudgeAppendLiteralSubstitution(t *testing.T) {
	vars := map[string]string{"wait_reason": "supervision", "reason": "{{wait_reason}}"}
	got := renderNudgeAppend("w={{wait_reason}} r={{reason}} x={{goal}}", vars)
	want := "w=supervision r={{wait_reason}} x={{goal}}"
	if got != want {
		t.Fatalf("rendered %q want %q", got, want)
	}
	if got := renderNudgeAppend("plain text", vars); got != "plain text" {
		t.Fatalf("literal append changed: %q", got)
	}
}
