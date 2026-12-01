package observer

import (
	"bytes"
	"context"
	"errors"
	"strings"
	"testing"
	"time"
)

// OPS4: a span end emits a structured span log line, a span counter and a
// cumulative duration series that Prometheus can scrape.
func TestOPS4_SpanEmitsLogAndMetrics(t *testing.T) {
	var buf bytes.Buffer
	now := time.Unix(1000, 0)
	tel := New(Options{
		LogWriter: &buf,
		Buffer:    16,
		Now:       func() time.Time { return now },
	})
	ctx, end := tel.Span(context.Background(), "turn.pipeline")
	now = now.Add(1500 * time.Millisecond) // simulate 1.5s elapsed
	end()
	tel.Close()

	logs := buf.String()
	for _, want := range []string{
		`"event":"span.end"`,
		`"span":"turn.pipeline"`,
		`"duration_ms":1500`,
	} {
		if !strings.Contains(logs, want) {
			t.Fatalf("span log missing %s: %s", want, logs)
		}
	}
	metrics := tel.RenderMetrics()
	for _, want := range []string{
		`acp_observer_span_total{name="turn.pipeline"} 1`,
		`acp_observer_span_duration_ms_total{name="turn.pipeline"} 1500`,
	} {
		if !strings.Contains(metrics, want) {
			t.Fatalf("metrics missing %q:\n%s", want, metrics)
		}
	}
	_ = ctx
}

// OB2: redaction is recursive — secrets nested in maps/slices must not leak.
func TestOB2_NestedRedaction(t *testing.T) {
	var buf bytes.Buffer
	tel := New(Options{LogWriter: &buf, Buffer: 8})
	tel.Event(context.Background(), "turn.start", map[string]any{
		"session_id": "sess-1",
		"api_key":    "sk_live_top",
		"nested": map[string]any{
			"authorization": "Bearer abc123",
			"safe":          "visible",
			"deeper":        []any{map[string]any{"password": "hunter2"}},
		},
	})
	tel.Close()

	logs := buf.String()
	for _, leak := range []string{"sk_live_top", "Bearer abc123", "hunter2"} {
		if strings.Contains(logs, leak) {
			t.Fatalf("secret %q leaked in log: %s", leak, logs)
		}
	}
	if !strings.Contains(logs, "visible") {
		t.Fatalf("non-secret nested value was dropped: %s", logs)
	}
	if strings.Count(logs, "[REDACTED]") < 3 {
		t.Fatalf("expected nested redaction markers, got: %s", logs)
	}
}

// OB4: checks registered after construction (db/migrations/plugins) participate
// in readiness, and any single failure marks the node down.
func TestOB4_AddChecksAffectsReadiness(t *testing.T) {
	h := NewHealth(Check{Name: "object_store", Fn: func(context.Context) error { return nil }})
	h.AddChecks(
		Check{Name: "db", Fn: func(context.Context) error { return nil }},
		Check{Name: "migrations", Fn: func(context.Context) error { return errors.New("pending") }},
		Check{Name: "plugins", Fn: func(context.Context) error { return nil }},
	)
	rep, err := h.Check(context.Background())
	if err != nil {
		t.Fatalf("Check: %v", err)
	}
	if rep.Status != "down" {
		t.Fatalf("status=%q want down", rep.Status)
	}
	if rep.Checks["object_store"] != "up" || rep.Checks["db"] != "up" || rep.Checks["plugins"] != "up" {
		t.Fatalf("unexpected upstream results: %v", rep.Checks)
	}
	if rep.Checks["migrations"] != "down" {
		t.Fatalf("migrations should be down: %v", rep.Checks)
	}
	if h.Ready() {
		t.Fatal("ready must be false when a dependency is down")
	}
}
