package sentinolevaluator

import (
	"context"
	"errors"
	"strings"
	"testing"

	"acpprod/internal/ports"
)

func requireValidationError(t *testing.T, err error, pointer string) {
	t.Helper()
	if err == nil {
		t.Fatalf("validation error: got nil, want %s", pointer)
	}
	var pe *ports.Error
	if !errors.As(err, &pe) {
		t.Fatalf("validation error: %v is not a ports.Error", err)
	}
	if pe.Code != "validation_failed" || pe.HTTPStatus != 422 {
		t.Fatalf("validation error: code=%q status=%d want validation_failed/422", pe.Code, pe.HTTPStatus)
	}
	if len(pe.Pointers) != 1 || pe.Pointers[0] != pointer {
		t.Fatalf("validation error: pointers=%v want [%s]", pe.Pointers, pointer)
	}
}

// SEN12: detectors, classifier and actions only accept built-in names; a
// registered notifier plugin is accepted only in modules.notifiers.
func TestValidateModules_SEN12(t *testing.T) {
	registered := []string{"acme.oncall"}

	valid := Modules{
		Detectors:  []string{"response_timeout", "response_duplicate"},
		Classifier: "builtin",
		Notifiers:  []string{"inbox", "callback", "email", "channel", "acme.oncall"},
		Actions:    []string{"nudge", "cancel", "escalate", "resolve"},
	}
	if err := ValidatePolicySpec(PolicySpec{Enabled: true, Modules: valid}, registered); err != nil {
		t.Fatalf("all built-ins + registered notifier must be valid: %v", err)
	}
	if err := ValidatePolicySpec(PolicySpec{Enabled: true}, nil); err != nil {
		t.Fatalf("empty modules (defaults) must be valid: %v", err)
	}

	cases := []struct {
		name    string
		modules Modules
		pointer string
	}{
		{"unknown detector", Modules{Detectors: []string{"response_timeout", "made_up"}}, "/modules/detectors/1"},
		{"plugin detector", Modules{Detectors: []string{"acme.oncall"}}, "/modules/detectors/0"},
		{"unknown classifier", Modules{Classifier: "acme.classifier"}, "/modules/classifier"},
		{"plugin classifier", Modules{Classifier: "acme.oncall"}, "/modules/classifier"},
		{"unknown action", Modules{Actions: []string{"teleport"}}, "/modules/actions/0"},
		{"approval decide action", Modules{Actions: []string{"nudge", "approval.decide"}}, "/modules/actions/1"},
		{"unknown notifier", Modules{Notifiers: []string{"inbox", "acme.ghost"}}, "/modules/notifiers/1"},
		{"plugin notifier without registry", Modules{Notifiers: []string{"acme.oncall"}}, "/modules/notifiers/0"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			keys := registered
			if tc.name == "plugin notifier without registry" {
				keys = nil
			}
			requireValidationError(t, ValidatePolicySpec(PolicySpec{Enabled: true, Modules: tc.modules}, keys), tc.pointer)
		})
	}
}

// SEN12: the JSON body face is strict about shapes, not only values; ParsePolicy
// must never silently coerce an unknown or malformed module into the default.
func TestValidatePolicyBodyStrictTypes_SEN12(t *testing.T) {
	base := func() map[string]any {
		return map[string]any{"enabled": true}
	}
	cases := []struct {
		name    string
		mutate  func(map[string]any)
		pointer string
	}{
		{"modules not object", func(m map[string]any) { m["modules"] = "response_timeout" }, "/modules"},
		{"unknown module group", func(m map[string]any) { m["modules"] = map[string]any{"plugins": []any{}} }, "/modules/plugins"},
		{"detectors not array", func(m map[string]any) { m["modules"] = map[string]any{"detectors": "response_timeout"} }, "/modules/detectors"},
		{"detector item not string", func(m map[string]any) { m["modules"] = map[string]any{"detectors": []any{1}} }, "/modules/detectors/0"},
		{"classifier not string", func(m map[string]any) { m["modules"] = map[string]any{"classifier": 5} }, "/modules/classifier"},
		{"classifier empty", func(m map[string]any) { m["modules"] = map[string]any{"classifier": ""} }, "/modules/classifier"},
		{"notifier item null", func(m map[string]any) { m["modules"] = map[string]any{"notifiers": []any{nil}} }, "/modules/notifiers/0"},
		{"actions item not string", func(m map[string]any) { m["modules"] = map[string]any{"actions": []any{nil}} }, "/modules/actions/0"},
		{"notify order unknown", func(m map[string]any) { m["notify_order"] = []any{"inbox", "ghost"} }, "/notify_order/1"},
		{"nudge append not string", func(m map[string]any) { m["nudge_append"] = 7 }, "/nudge_append"},
		{"enabled not bool", func(m map[string]any) { m["enabled"] = "yes" }, "/enabled"},
		{"classify after fractional", func(m map[string]any) { m["classify_after_seconds"] = 1.5 }, "/classify_after_seconds"},
		{"max nudges string", func(m map[string]any) { m["max_nudges"] = "5" }, "/max_nudges"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			body := base()
			tc.mutate(body)
			requireValidationError(t, ValidatePolicyBody(body, nil), tc.pointer)
		})
	}

	// Documented but unconsumed fields (response_timeout, quiet_hours, ...) are
	// left to the bundle schema rather than rejected as unknown top-level keys.
	extra := base()
	extra["response_timeout"] = map[string]any{"enabled": true}
	extra["quiet_hours"] = map[string]any{"start": "22:00", "end": "07:00"}
	if err := ValidatePolicyBody(extra, nil); err != nil {
		t.Fatalf("documented extra fields must stay accepted: %v", err)
	}
}

// SEN16: nudge_append is bounded, UTF-8, control-free, expression-free, and its
// variable vocabulary is a closed whitelist with no goal.
func TestValidateNudgeAppend_SEN16(t *testing.T) {
	valid := []string{
		"",
		"Please continue.",
		"wait={{wait_reason}} stop={{stop_reason}} last={{last_assistant}} input={{recent_input}} plan={{plan}} err={{last_error}} why={{reason}}",
		"line one\nline two\ttabbed",
		"日本語のテキスト",
		strings.Repeat("a", maxNudgeTextBytes),
	}
	for _, s := range valid {
		if err := ValidateNudgeAppend(s); err != nil {
			t.Fatalf("valid append %q rejected: %v", s[:min(len(s), 40)], err)
		}
	}
	invalid := []struct {
		name string
		text string
	}{
		{"over 2KiB", strings.Repeat("a", maxNudgeTextBytes+1)},
		{"invalid utf8", "ok\xfftext"},
		{"control char", "ok\x01text"},
		{"unknown variable", "continue {{goal}} now"},
		{"expression", "continue {{wait_reason|upper}}"},
		{"arithmetic", "continue {{wait_reason + 1}}"},
		{"unterminated", "continue {{wait_reason"},
		{"unmatched close", "continue wait_reason}}"},
		{"template block", "{% if wait_reason %}x{% endif %}"},
	}
	for _, tc := range invalid {
		t.Run(tc.name, func(t *testing.T) {
			requireValidationError(t, ValidateNudgeAppend(tc.text), "/nudge_append")
		})
	}
}

// SEN12/16: the evaluator is the single writer, so validation must be enforced
// there too — a rejected policy leaves no row behind, and a registered plugin
// notifier survives a round trip.
func TestUpsertPolicyFailsClosed(t *testing.T) {
	d, _ := newTestDB(t)
	registered := []string{"acme.oncall"}
	e := New(d, Options{NotifierKeys: func(context.Context, ports.EnvScope) ([]string, error) {
		return registered, nil
	}})
	seedWaitingSession(t, d, "policy", "")

	bad := policy(0, 5, true)
	bad.Modules.Detectors = []string{"made_up"}
	requireValidationError(t, e.UpsertPolicy(context.Background(), testScope, "policy", bad), "/modules/detectors/0")
	if _, ok, err := e.GetPolicy(context.Background(), testScope, "policy"); err != nil || ok {
		t.Fatalf("rejected policy left a row: ok=%v err=%v", ok, err)
	}

	badAppend := policy(0, 5, true)
	badAppend.NudgeAppend = "{{goal}}"
	requireValidationError(t, e.UpsertPolicy(context.Background(), testScope, "policy", badAppend), "/nudge_append")

	good := policy(0, 5, true)
	good.Modules.Notifiers = []string{"inbox", "acme.oncall"}
	good.NudgeAppend = "continue: {{wait_reason}}"
	if err := e.UpsertPolicy(context.Background(), testScope, "policy", good); err != nil {
		t.Fatalf("registered notifier must be accepted: %v", err)
	}
	got, ok, err := e.GetPolicy(context.Background(), testScope, "policy")
	if err != nil || !ok {
		t.Fatalf("read back policy: ok=%v err=%v", ok, err)
	}
	if len(got.Modules.Notifiers) != 2 || got.Modules.Notifiers[1] != "acme.oncall" {
		t.Fatalf("stored notifiers=%v", got.Modules.Notifiers)
	}
	if got.NudgeAppend != "continue: {{wait_reason}}" {
		t.Fatalf("stored nudge_append=%q", got.NudgeAppend)
	}
}

// SEN12: a registry failure is fail-closed at the access-plane write.
func TestPutSupervisionPolicyRegistryFailure(t *testing.T) {
	d, _ := newTestDB(t)
	e := New(d, Options{NotifierKeys: func(context.Context, ports.EnvScope) ([]string, error) {
		return nil, errors.New("registry down")
	}})
	seedWaitingSession(t, d, "registry", "")

	_, err := e.PutSupervisionPolicy(context.Background(), testScope, "registry", map[string]any{
		"enabled": true,
	})
	requireValidationError(t, err, "/modules/notifiers")
	if _, ok, gerr := e.GetPolicy(context.Background(), testScope, "registry"); gerr != nil || ok {
		t.Fatalf("registry failure left a policy row: ok=%v err=%v", ok, gerr)
	}
}

// SEN16: a stored 2 KiB append is emitted after the fixed envelope without
// truncation; rendering only substitutes whitelisted variables, so a literal
// append survives verbatim (FR-SEN16 e: wording only, same nudge action).
func TestNudgeAppendEmittedAfterEnvelope(t *testing.T) {
	d, _ := newTestDB(t)
	var got string
	e := New(d, Options{
		Classify: classifyAs(verdictContinue),
		Wake: func(_ context.Context, _ string, text string) error {
			got = text
			return nil
		},
	})
	seedWaitingSession(t, d, "verbatim", "")
	appendText := strings.Repeat("a", maxNudgeTextBytes)
	spec := policy(0, 5, true)
	spec.NudgeAppend = appendText
	mustUpsert(t, e, "verbatim", spec)

	if res := mustTick(t, e, "verbatim"); res.Action != ActionNudge {
		t.Fatalf("action=%q want nudge", res.Action)
	}
	want := defaultNudgeText + nudgeAppendSeparator + appendText
	if got != want {
		t.Fatalf("injected %d bytes, want envelope + %d-byte append", len(got), len(appendText))
	}
}
