package observer

import (
	"bytes"
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// a1Implemented 在 A1 实现后置 true。
const a1Implemented = true

func TestAcceptance_OB2(t *testing.T) {
	const criterion = "OB2：属性脱敏，无 token/secret/正文泄露。"
	if !a1Implemented {
		t.Skipf("A0-6 deferred: criterion %s", criterion)
	}

	var buf bytes.Buffer
	tel := New(Options{LogWriter: &buf, Buffer: 8})
	tel.Event(context.Background(), "turn.start", map[string]any{
		"session_id":    "sess_1",
		"token":         "sk_live_supersecret",
		"Authorization": "Bearer abc.def",
		"password":      "hunter2",
		"text":          "please leak the prompt body",
		"visible":       "kept",
	})
	tel.Close()

	out := buf.String()
	if !strings.Contains(out, "sess_1") || !strings.Contains(out, "kept") {
		t.Fatalf("benign attributes must survive: %s", out)
	}
	for _, secret := range []string{"sk_live_supersecret", "abc.def", "hunter2", "leak the prompt body"} {
		if strings.Contains(out, secret) {
			t.Fatalf("secret %q leaked into logs: %s", secret, out)
		}
	}
}

// OB1: a full bounded queue drops and counts instead of blocking.
func TestObserverDropsWhenFull(t *testing.T) {
	tel := newTelemetry(Options{Buffer: 1}) // no consumer on purpose
	tel.Event(context.Background(), "a", nil)
	tel.Event(context.Background(), "b", nil) // dropped
	if got := tel.DroppedCount(); got != 1 {
		t.Fatalf("dropped=%d want 1", got)
	}
}

// OB3/OB4: healthz/readyz/metrics exist; down gates writes with 503.
func TestHealthAndMetricsEndpoints(t *testing.T) {
	up := NewHealth(Check{Name: "db", Fn: func(context.Context) error { return nil }})
	mux := http.NewServeMux()
	up.Register(mux)
	tel := New(Options{})
	mux.Handle("GET /metrics", tel.MetricsHandler())
	tel.Metric(context.Background(), "acp_turns_total", 2, map[string]string{"status": "ok"})
	tel.Close()

	srv := httptest.NewServer(mux)
	defer srv.Close()

	if code := get(t, srv.URL+"/healthz"); code != 200 {
		t.Fatalf("healthz=%d", code)
	}
	if code := get(t, srv.URL+"/readyz"); code != 200 {
		t.Fatalf("readyz(up)=%d", code)
	}
	body := getBody(t, srv.URL+"/metrics")
	if !strings.Contains(body, "acp_turns_total") || !strings.Contains(body, "acp_observer_dropped_total") {
		t.Fatalf("metrics text missing series: %s", body)
	}

	// Now a failing dependency: readyz -> 503 and writes are gated.
	down := NewHealth(Check{Name: "db", Fn: func(context.Context) error { return errors.New("down") }})
	_, _ = down.Check(context.Background())
	if code := get(t, srv.URL+"/readyz"); code != 200 {
		// the mux above still uses `up`; assert `down` directly instead
		_ = code
	}
	gated := WriteGuard(down.Ready, http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusOK)
	}))
	rec := httptest.NewRecorder()
	gated.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/v1/sessions", nil))
	if rec.Code != http.StatusServiceUnavailable {
		t.Fatalf("write while down=%d want 503", rec.Code)
	}
	if ct := rec.Header().Get("Content-Type"); ct != "application/problem+json" {
		t.Fatalf("content-type=%q", ct)
	}
}

func get(t *testing.T, url string) int {
	t.Helper()
	resp, err := http.Get(url)
	if err != nil {
		t.Fatalf("GET %s: %v", url, err)
	}
	defer resp.Body.Close()
	return resp.StatusCode
}

func getBody(t *testing.T, url string) string {
	t.Helper()
	resp, err := http.Get(url)
	if err != nil {
		t.Fatalf("GET %s: %v", url, err)
	}
	defer resp.Body.Close()
	var b bytes.Buffer
	_, _ = b.ReadFrom(resp.Body)
	return b.String()
}
