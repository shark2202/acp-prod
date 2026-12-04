package app_test

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"acpprod/internal/app"
	"acpprod/internal/ports"
)

// startClassifierRuntime builds the real Access+Runtime with the HTTP
// classifier fields under test. The Sentinel tick loop is disabled; the test
// drives Tick so the assertion is deterministic.
func startClassifierRuntime(t *testing.T, cfg app.RuntimeConfig) (*app.Access, *app.Runtime, *httptest.Server) {
	t.Helper()
	access, err := app.NewAccess(app.AccessConfig{
		ObjectRoot:    t.TempDir(),
		APIBaseURL:    "http://127.0.0.1",
		Token:         apiToken,
		WorkspaceID:   "default",
		EnvironmentID: "dev",
		Scopes:        []string{"admin:*"},
		LogWriter:     io.Discard,
	})
	if err != nil {
		t.Fatalf("NewAccess: %v", err)
	}
	cfg.AgentKey = "fake"
	cfg.AgentArgv = helperArgv("resume=1")
	rt, err := app.NewRuntime(context.Background(), cfg)
	if err != nil {
		t.Fatalf("NewRuntime: %v", err)
	}
	access.AttachRuntime(rt)
	if _, err := access.Health.Check(context.Background()); err != nil {
		t.Fatalf("health check: %v", err)
	}
	srv := httptest.NewServer(access.Handler())
	t.Cleanup(func() {
		srv.Close()
		rt.Close()
		access.Close()
	})
	return access, rt, srv
}

// FR-SEN4: RuntimeConfig assembles the bounded HTTP classifier and the Sentinel
// maps its needs_human verdict to a blocker escalation. The fake model endpoint
// also proves the model name and bearer key reached the wire.
func TestAppSEN4_RuntimeConfigAssemblesHTTPClassifier(t *testing.T) {
	const secret = "runtime-classifier-key"
	t.Setenv("ACP_TEST_RUNTIME_CLASSIFIER_KEY", secret)
	gotCh := make(chan map[string]any, 1)
	authCh := make(chan string, 1)
	fake := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body map[string]any
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			t.Errorf("decode classifier request: %v", err)
		}
		gotCh <- body
		authCh <- r.Header.Get("Authorization")
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"kind":"needs_human","reason":"blocked"}`))
	}))
	t.Cleanup(fake.Close)

	_, rt, srv := startClassifierRuntime(t, app.RuntimeConfig{
		DBPath:                            filepath.Join(t.TempDir(), "sen4.db"),
		SupervisionClassifierURL:          fake.URL + "/classify",
		SupervisionClassifierModel:        "acceptance-small",
		SupervisionClassifierAPIKeyRef:    "env:ACP_TEST_RUNTIME_CLASSIFIER_KEY",
		SupervisionClassifierTimeout:      time.Second,
		SupervisionClassifierAllowPrivate: true,
		SupervisionClassifyTimeout:        2 * time.Second,
		SupervisionTickInterval:           0,
	})
	sid := createSession(t, srv)
	park(t, rt, sid, "supervision")
	putPolicy(t, srv, sid, map[string]any{
		"enabled": true, "classify_after_seconds": 0, "max_nudges": 5,
	})
	if _, err := rt.Sentinel.Tick(context.Background(), time.Now().UTC()); err != nil {
		t.Fatalf("tick: %v", err)
	}
	escs := listEscalations(t, srv)
	if len(escs) != 1 || escs[0]["kind"] != "blocker" || escs[0]["reason"] != "classifier_needs_human" {
		t.Fatalf("escalations=%v want one classifier_needs_human blocker", escs)
	}
	body := <-gotCh
	if body["session_id"] != sid || body["model"] != "acceptance-small" {
		t.Fatalf("classifier request=%v", body)
	}
	if got := <-authCh; got != "Bearer "+secret {
		t.Fatalf("Authorization=%q want bearer key", got)
	}
}

// An absent URL preserves the historical nil classifier: an ambiguous park is a
// NOOP, never a nudge or escalation.
func TestAppSEN4_NoURLKeepsNilClassifier(t *testing.T) {
	_, rt, srv := startClassifierRuntime(t, app.RuntimeConfig{
		DBPath: filepath.Join(t.TempDir(), "sen4-nil.db"),
	})
	sid := createSession(t, srv)
	park(t, rt, sid, "supervision")
	putPolicy(t, srv, sid, map[string]any{
		"enabled": true, "classify_after_seconds": 0, "max_nudges": 5,
	})
	if _, err := rt.Sentinel.Tick(context.Background(), time.Now().UTC()); err != nil {
		t.Fatalf("tick: %v", err)
	}
	if got := len(listEscalations(t, srv)); got != 0 {
		t.Fatalf("nil classifier escalated: %d", got)
	}
	var turns int
	if err := rt.DB.QueryRowContext(context.Background(),
		`SELECT COUNT(*) FROM turn WHERE session_id=? AND source='supervision'`, sid).Scan(&turns); err != nil {
		t.Fatalf("count supervision turns: %v", err)
	}
	if turns != 0 {
		t.Fatalf("nil classifier injected %d supervision turn(s)", turns)
	}
}

// A configured but unresolvable key reference fails startup closed, and the
// error only names the reference (never a value).
func TestAppSEN4_BadKeyReferenceFailsClosed(t *testing.T) {
	t.Setenv("ACP_TEST_RUNTIME_EMPTY_KEY", "")
	_, err := app.NewRuntime(context.Background(), app.RuntimeConfig{
		DBPath:                         filepath.Join(t.TempDir(), "sen4-bad.db"),
		AgentKey:                       "fake",
		AgentArgv:                      helperArgv("resume=1"),
		SupervisionClassifierURL:       "https://8.8.8.8/classify",
		SupervisionClassifierAPIKeyRef: "env:ACP_TEST_RUNTIME_EMPTY_KEY",
		SupervisionClassifierTimeout:   time.Second,
	})
	if err == nil {
		t.Fatal("NewRuntime accepted an empty key reference")
	}
	if !strings.Contains(err.Error(), "classifier") {
		t.Fatalf("error=%v want classifier context", err)
	}
}

// An explicit injected function wins over the HTTP fields (the test/embed seam).
func TestAppSEN4_ExplicitClassifierWins(t *testing.T) {
	injected := func(context.Context, ports.ClassifyInput) (ports.ClassifyResult, error) {
		return ports.ClassifyResult{Kind: "errored"}, nil
	}
	rt, err := app.NewRuntime(context.Background(), app.RuntimeConfig{
		DBPath:                   filepath.Join(t.TempDir(), "sen4-inject.db"),
		AgentKey:                 "fake",
		AgentArgv:                helperArgv("resume=1"),
		SupervisionClassify:      injected,
		SupervisionClassifierURL: "://not-a-url",
	})
	if err != nil {
		t.Fatalf("explicit classifier should bypass URL validation: %v", err)
	}
	rt.Close()
}
