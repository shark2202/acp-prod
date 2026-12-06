package sentinolevaluator

import (
	"context"
	"testing"
	"time"
)

// sameTimeoutValues compares the public response_timeout policy fields, so a
// decoded/parsed spec (configured bit set) can be compared with a literal.
func sameTimeoutValues(a, b ResponseTimeoutSpec) bool {
	return a.Enabled == b.Enabled &&
		a.FirstTokenSeconds == b.FirstTokenSeconds &&
		a.TurnSeconds == b.TurnSeconds
}

// SEN9: response_timeout parses with the documented defaults (enabled,
// 120s/900s), keeps an explicit 0 as "dimension off", and is strictly
// validated against the 1800s supervisor ceiling.
func TestResponseTimeoutPolicy_SEN9(t *testing.T) {
	if got := ParsePolicy(map[string]any{}).ResponseTimeout; !sameTimeoutValues(got, defaultResponseTimeout()) || got.configured {
		t.Fatalf("default policy=%+v want unconfigured %+v", got, defaultResponseTimeout())
	}
	if got := ParsePolicy(map[string]any{
		"response_timeout": map[string]any{"enabled": true},
	}).ResponseTimeout; !sameTimeoutValues(got, defaultResponseTimeout()) || !got.configured {
		t.Fatalf("empty object=%+v want configured defaults", got)
	}
	explicit := ParsePolicy(map[string]any{
		"response_timeout": map[string]any{
			"enabled":              false,
			"first_token_seconds":  0,
			"turn_timeout_seconds": 0,
		},
	}).ResponseTimeout
	if explicit != (ResponseTimeoutSpec{Enabled: false, FirstTokenSeconds: 0, TurnSeconds: 0, configured: true}) {
		t.Fatalf("explicit zeros=%+v want configured disabled/0/0", explicit)
	}

	valid := []map[string]any{
		{"response_timeout": map[string]any{"first_token_seconds": 0, "turn_timeout_seconds": 0}},
		{"response_timeout": map[string]any{"first_token_seconds": maxResponseTimeoutSeconds, "turn_timeout_seconds": maxResponseTimeoutSeconds}},
		{"response_timeout": map[string]any{"enabled": false}},
	}
	for i, body := range valid {
		if err := ValidatePolicyBody(body, nil); err != nil {
			t.Fatalf("valid body %d rejected: %v", i, err)
		}
	}
	if err := ValidatePolicySpec(PolicySpec{
		Enabled: true,
		ResponseTimeout: ResponseTimeoutSpec{
			Enabled: true, FirstTokenSeconds: maxResponseTimeoutSeconds, TurnSeconds: 0,
		},
	}, nil); err != nil {
		t.Fatalf("typed boundary spec rejected: %v", err)
	}

	cases := []struct {
		name    string
		spec    map[string]any
		pointer string
	}{
		{"negative first token", map[string]any{"first_token_seconds": -1}, "/response_timeout/first_token_seconds"},
		{"fractional first token", map[string]any{"first_token_seconds": 1.5}, "/response_timeout/first_token_seconds"},
		{"first token over max", map[string]any{"first_token_seconds": maxResponseTimeoutSeconds + 1}, "/response_timeout/first_token_seconds"},
		{"negative turn", map[string]any{"turn_timeout_seconds": -1}, "/response_timeout/turn_timeout_seconds"},
		{"turn over max", map[string]any{"turn_timeout_seconds": maxResponseTimeoutSeconds + 1}, "/response_timeout/turn_timeout_seconds"},
		{"turn not integer", map[string]any{"turn_timeout_seconds": "900"}, "/response_timeout/turn_timeout_seconds"},
		{"enabled not bool", map[string]any{"enabled": "yes"}, "/response_timeout/enabled"},
		{"unknown field", map[string]any{"budget_seconds": 5}, "/response_timeout/budget_seconds"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			body := map[string]any{"enabled": true, "response_timeout": tc.spec}
			requireValidationError(t, ValidatePolicyBody(body, nil), tc.pointer)
		})
	}
	t.Run("not an object", func(t *testing.T) {
		requireValidationError(t,
			ValidatePolicyBody(map[string]any{"response_timeout": "fast"}, nil),
			"/response_timeout")
	})
	t.Run("typed over max", func(t *testing.T) {
		requireValidationError(t, ValidatePolicySpec(PolicySpec{
			Enabled: true,
			ResponseTimeout: ResponseTimeoutSpec{
				Enabled: true, FirstTokenSeconds: 120, TurnSeconds: maxResponseTimeoutSeconds + 1,
			},
		}, nil), "/response_timeout/turn_timeout_seconds")
	})
	t.Run("typed negative", func(t *testing.T) {
		requireValidationError(t, ValidatePolicySpec(PolicySpec{
			Enabled: true,
			ResponseTimeout: ResponseTimeoutSpec{
				Enabled: true, FirstTokenSeconds: -1, TurnSeconds: 900,
			},
		}, nil), "/response_timeout/first_token_seconds")
	})
}

// SEN9: the policy persists next to response_duplicate and ResponseTimeouts
// projects it for the supervisor: durations when enabled, (0,0,true) when
// disabled, and ok=false when the session has no policy row.
func TestResponseTimeoutPersist_SEN9(t *testing.T) {
	d, _ := newTestDB(t)
	e := New(d, Options{})
	ctx := context.Background()
	seedWaitingSession(t, d, "rt_policy", "supervision")

	if _, _, ok, err := e.ResponseTimeouts(ctx, "rt_policy"); err != nil || ok {
		t.Fatalf("no policy: ok=%v err=%v want ok=false", ok, err)
	}

	spec := policy(0, 5, true)
	spec.ResponseTimeout = ResponseTimeoutSpec{Enabled: true, FirstTokenSeconds: 7, TurnSeconds: 11}
	mustUpsert(t, e, "rt_policy", spec)
	firstToken, turn, ok, err := e.ResponseTimeouts(ctx, "rt_policy")
	if err != nil || !ok {
		t.Fatalf("policy lookup: ok=%v err=%v want ok=true", ok, err)
	}
	if firstToken != 7*time.Second || turn != 11*time.Second {
		t.Fatalf("thresholds=%v/%v want 7s/11s", firstToken, turn)
	}
	got, ok, err := e.GetPolicy(ctx, testScope, "rt_policy")
	if err != nil || !ok {
		t.Fatalf("GetPolicy: ok=%v err=%v", ok, err)
	}
	if !sameTimeoutValues(got.ResponseTimeout, spec.ResponseTimeout) {
		t.Fatalf("stored response_timeout=%+v want %+v", got.ResponseTimeout, spec.ResponseTimeout)
	}

	// The API/file face projects the defaults even when the object is absent.
	projected, err := e.PutSupervisionPolicy(ctx, testScope, "rt_policy",
		map[string]any{"enabled": true, "response_timeout": map[string]any{"first_token_seconds": 30}})
	if err != nil {
		t.Fatalf("PutSupervisionPolicy: %v", err)
	}
	rt, _ := projected["response_timeout"].(map[string]any)
	if rt["enabled"] != true || rt["first_token_seconds"] != 30 ||
		rt["turn_timeout_seconds"] != int(defaultTurnSeconds) {
		t.Fatalf("projected response_timeout=%v", rt)
	}

	// disabled=true yields no enforcement.
	disabled := spec
	disabled.ResponseTimeout = ResponseTimeoutSpec{Enabled: false, FirstTokenSeconds: 7, TurnSeconds: 11}
	mustUpsert(t, e, "rt_policy", disabled)
	firstToken, turn, ok, err = e.ResponseTimeouts(ctx, "rt_policy")
	if err != nil || !ok || firstToken != 0 || turn != 0 {
		t.Fatalf("disabled: %v/%v ok=%v err=%v want 0/0 ok=true", firstToken, turn, ok, err)
	}
}

// SEN9: an explicit {"enabled": false} really disables both dimensions, while
// an absent response_timeout object still yields the 120s/900s defaults. The
// two used to collapse into the same all-zero struct.
func TestResponseTimeoutExplicitDisable_SEN9(t *testing.T) {
	d, _ := newTestDB(t)
	e := New(d, Options{})
	ctx := context.Background()
	seedWaitingSession(t, d, "rt_disabled", "supervision")

	assertThresholds := func(step string, wantFirst, wantTurn time.Duration) {
		t.Helper()
		ft, turn, ok, err := e.ResponseTimeouts(ctx, "rt_disabled")
		if err != nil || !ok {
			t.Fatalf("%s: ok=%v err=%v want ok=true", step, ok, err)
		}
		if ft != wantFirst || turn != wantTurn {
			t.Fatalf("%s: thresholds=%v/%v want %v/%v", step, ft, turn, wantFirst, wantTurn)
		}
	}

	// PUT {"response_timeout":{"enabled":false}} disables both dimensions.
	if _, err := e.PutSupervisionPolicy(ctx, testScope, "rt_disabled", map[string]any{
		"enabled":          true,
		"response_timeout": map[string]any{"enabled": false},
	}); err != nil {
		t.Fatalf("PutSupervisionPolicy(disabled): %v", err)
	}
	assertThresholds("explicit disabled", 0, 0)
	projected, ok, err := e.GetSupervisionPolicy(ctx, testScope, "rt_disabled")
	if err != nil || !ok {
		t.Fatalf("GetSupervisionPolicy: ok=%v err=%v", ok, err)
	}
	rt, _ := projected["response_timeout"].(map[string]any)
	if rt["enabled"] != false {
		t.Fatalf("projected response_timeout=%v want enabled=false", rt)
	}
	// Disabling keeps the documented thresholds underneath, so re-enabling the
	// detector does not silently turn both dimensions off.
	if rt["first_token_seconds"] != defaultFirstTokenSeconds || rt["turn_timeout_seconds"] != defaultTurnSeconds {
		t.Fatalf("projected disabled thresholds=%v want %d/%d", rt, defaultFirstTokenSeconds, defaultTurnSeconds)
	}

	// Omitting the key keeps the documented defaults.
	if _, err := e.PutSupervisionPolicy(ctx, testScope, "rt_disabled", map[string]any{"enabled": true}); err != nil {
		t.Fatalf("PutSupervisionPolicy(absent): %v", err)
	}
	assertThresholds("key absent", 120*time.Second, 900*time.Second)

	// An empty object is still a configured policy and keeps the defaults.
	if _, err := e.PutSupervisionPolicy(ctx, testScope, "rt_disabled", map[string]any{
		"enabled":          true,
		"response_timeout": map[string]any{},
	}); err != nil {
		t.Fatalf("PutSupervisionPolicy(empty object): %v", err)
	}
	assertThresholds("empty object", 120*time.Second, 900*time.Second)

	// An explicit disabled policy with all-zero thresholds must stay disabled
	// (this is the case that previously collapsed into the enabled defaults).
	if _, err := e.PutSupervisionPolicy(ctx, testScope, "rt_disabled", map[string]any{
		"enabled": true,
		"response_timeout": map[string]any{
			"enabled":              false,
			"first_token_seconds":  0,
			"turn_timeout_seconds": 0,
		},
	}); err != nil {
		t.Fatalf("PutSupervisionPolicy(disabled zeros): %v", err)
	}
	assertThresholds("explicit disabled zeros", 0, 0)

	// Programmatic callers: the zero spec means unset (defaults), while the
	// DisabledResponseTimeout constructor means explicitly off.
	spec := policy(0, 5, true)
	mustUpsert(t, e, "rt_disabled", spec)
	assertThresholds("zero typed spec", 120*time.Second, 900*time.Second)
	spec.ResponseTimeout = DisabledResponseTimeout()
	mustUpsert(t, e, "rt_disabled", spec)
	assertThresholds("typed disabled", 0, 0)
}
