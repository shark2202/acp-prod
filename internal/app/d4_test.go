package app_test

import (
	"bufio"
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"acpprod/internal/app"
)

// metricValue parses the value of a Prometheus text-series by name, tolerating
// an optional label set (e.g. acp_rate_limited_total{scope="token"} 0).
func metricValue(body, name string) (float64, bool) {
	for _, line := range strings.Split(body, "\n") {
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		if !strings.HasPrefix(line, name) {
			continue
		}
		rest := line[len(name):]
		if rest != "" && rest[0] != '{' && rest[0] != ' ' {
			continue // a longer series name sharing this prefix
		}
		fields := strings.Fields(line)
		if len(fields) < 2 {
			continue
		}
		v, err := strconv.ParseFloat(fields[len(fields)-1], 64)
		if err == nil {
			return v, true
		}
	}
	return 0, false
}

// D4: the /metrics endpoint exposes the full required metric set with real
// values, and a failed turn can be located through the API (SSE events) by its
// turn_id. Real SQLite + fake agent.
func TestD4_MetricsCoverageAndFailureLocatable(t *testing.T) {
	_, rt, srv := startA3Runtime(t, filepath.Join(t.TempDir(), "d4.db"),
		helperArgv("resume=1", "crash=1"), nil)
	sid := createSession(t, srv)

	// Open the live event stream BEFORE the failing turn so the emitted
	// turn.failed event is delivered (SSE from=0 is live-only).
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	sseReq := authReq(t, "GET", srv.URL+"/v1/sessions/"+sid+"/events", nil).WithContext(ctx)
	sseReq.Header.Set("Accept", "text/event-stream")
	sseResp, err := (&http.Client{}).Do(sseReq)
	if err != nil {
		t.Fatalf("open SSE: %v", err)
	}
	defer sseResp.Body.Close()

	// A crashing turn fails at the agent-process level.
	callJSON(t, authReq(t, "POST", srv.URL+"/v1/sessions/"+sid+"/turns",
		map[string]any{"text": "CRASH: fail this turn"}), http.StatusAccepted)

	// Locate the failure through the API: scan the stream for the turn.failed
	// envelope and read its turn_id/session_id.
	turnID := ""
	sc := bufio.NewScanner(sseResp.Body)
	sc.Buffer(make([]byte, 0, 64*1024), 1<<20)
	for sc.Scan() {
		line := sc.Text()
		// The SSE data line is json.Marshal(ports.Event), whose fields have no
		// JSON tags, so the wire keys are PascalCase ("Type"/"TurnID"/
		// "SessionID"). Accept snake_case too in case the envelope is normalized.
		if strings.Contains(line, `"Type":"turn.failed"`) || strings.Contains(line, `"type":"turn.failed"`) {
			turnID = jsonField(line, "TurnID", "turn_id")
			if got := jsonField(line, "SessionID", "session_id"); got != sid {
				t.Fatalf("turn.failed session_id=%q want %q", got, sid)
			}
			break
		}
	}
	if turnID == "" {
		t.Fatalf("could not locate the failed turn via the events API (scanner err=%v)", sc.Err())
	}
	waitAgentSessionStatus(t, rt, sid, "failed", "")

	// The failed turn is locatable three ways for the same session: the events
	// stream above (what failed, with turn_id/session_id), the audit log (who
	// triggered it: the POST .../turns mutation, recorded as 202), and /metrics
	// (aggregate acp_turns_failed_total). This exercises the events+audit+metrics
	// triangulation, not just one of the three.
	auditURL := srv.URL + "/v1/audit?resource=/v1/sessions/" + sid + "/turns"
	auditHasTurn := func() bool {
		resp, err := http.DefaultClient.Do(authReq(t, "GET", auditURL, nil))
		if err != nil {
			return false
		}
		defer resp.Body.Close()
		if resp.StatusCode != http.StatusOK {
			return false
		}
		raw, _ := io.ReadAll(resp.Body)
		body := string(raw)
		return strings.Contains(body, `"resource":"/v1/sessions/`+sid+`/turns"`) &&
			strings.Contains(body, `"result":"202"`)
	}
	if !waitCond(t, 3*time.Second, auditHasTurn) {
		t.Fatalf("failed turn not attributable in audit log (resource=/v1/sessions/%s/turns)", sid)
	}

	// Real escalation so escalations_open is exercised with a non-zero value.
	sid2 := createSupervisedSessionHTTP(t, srv)
	putPolicy(t, srv, sid2, map[string]any{
		"enabled": true, "classify_after_seconds": 0, "max_nudges": 5, "escalate_on_hard_blocker": true,
	})
	callJSON(t, authReq(t, "POST", srv.URL+"/v1/sessions/"+sid2+"/park",
		map[string]any{"wait_reason": "ask_user"}), http.StatusOK)
	// The park must be durable before the Sentinel evaluates the session.
	waitAgentSessionStatus(t, rt, sid2, "waiting", "ask_user")
	if _, err := rt.Sentinel.Tick(ctx, time.Now().UTC()); err != nil {
		t.Fatalf("tick: %v", err)
	}
	if len(listEscalations(t, srv)) < 1 {
		t.Fatalf("escalation was not opened; acp_escalations_open cannot be exercised")
	}

	// /metrics must expose every required series name.
	metrics := callText(t, authReq(t, "GET", srv.URL+"/metrics", nil), http.StatusOK)
	required := []string{
		"acp_ready", "acp_sessions_active",
		"acp_turns_total", "acp_turns_completed_total", "acp_turns_failed_total",
		"acp_webhook_deliveries_total", "acp_webhook_dead_total",
		"acp_escalations_open", "acp_approvals_pending",
		"acp_sender_sent_total", "acp_sender_failed_total",
		"acp_rate_limited_total",
	}
	for _, name := range required {
		if _, ok := metricValue(metrics, name); !ok {
			t.Fatalf("metric %q missing from /metrics:\n%s", name, metrics)
		}
	}
	// Real values prove the series are wired to durable state, not constants.
	if v, _ := metricValue(metrics, "acp_turns_failed_total"); v < 1 {
		t.Fatalf("acp_turns_failed_total=%v want >=1", v)
	}
	if v, _ := metricValue(metrics, "acp_ready"); v != 1 {
		t.Fatalf("acp_ready=%v want 1", v)
	}
	if v, _ := metricValue(metrics, "acp_sessions_active"); v < 1 {
		t.Fatalf("acp_sessions_active=%v want >=1", v)
	}
	if v, _ := metricValue(metrics, "acp_escalations_open"); v < 1 {
		t.Fatalf("acp_escalations_open=%v want >=1", v)
	}
	if v, _ := metricValue(metrics, "acp_turns_total"); v < 1 {
		t.Fatalf("acp_turns_total=%v want >=1", v)
	}
}

// TestD4_RateLimitedMetricIncrements proves acp_rate_limited_total is wired to
// the 429 site (a real value), not merely registered at zero. A one-token budget
// forces the second /v1 request to 429; /metrics lives on the root mux outside
// the /v1 rate-limit middleware, so the scrape that reads the counter still works
// exactly when the API is throttling callers.
func TestD4_RateLimitedMetricIncrements(t *testing.T) {
	access, err := app.NewAccess(app.AccessConfig{
		ObjectRoot: t.TempDir(), APIBaseURL: "http://127.0.0.1",
		Token: apiToken, WorkspaceID: "default", EnvironmentID: "dev",
		Scopes: []string{"admin:*"}, RateLimit: 1, RateWindow: time.Hour,
		LogWriter: io.Discard,
	})
	if err != nil {
		t.Fatalf("NewAccess: %v", err)
	}
	rt, err := app.NewRuntime(context.Background(), app.RuntimeConfig{
		DBPath: filepath.Join(t.TempDir(), "d4rl.db"), AgentKey: "fake", AgentArgv: helperArgv("resume=1"),
	})
	if err != nil {
		t.Fatalf("NewRuntime: %v", err)
	}
	access.AttachRuntime(rt)
	srv := httptest.NewServer(access.Handler())
	t.Cleanup(func() { srv.Close(); rt.Close(); access.Close() })

	doOnce := func() int {
		resp, err := http.DefaultClient.Do(authReq(t, "GET", srv.URL+"/v1/sessions", nil))
		if err != nil {
			t.Fatalf("request: %v", err)
		}
		resp.Body.Close()
		return resp.StatusCode
	}
	// Routing happens after the limiter, so the first request consumes the sole
	// token whatever its route status; the second must be rejected.
	_ = doOnce()
	if got := doOnce(); got != http.StatusTooManyRequests {
		t.Fatalf("second /v1 request status=%d want 429", got)
	}

	metrics := callText(t, authReq(t, "GET", srv.URL+"/metrics", nil), http.StatusOK)
	if v, ok := metricValue(metrics, "acp_rate_limited_total"); !ok || v < 1 {
		t.Fatalf("acp_rate_limited_total=%v present=%v want >=1 after a 429:\n%s", v, ok, metrics)
	}
}

// callText runs req, asserts the status, and returns the raw response body.
func callText(t *testing.T, req *http.Request, wantStatus int) string {
	t.Helper()
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("%s %s: %v", req.Method, req.URL, err)
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(resp.Body)
	if resp.StatusCode != wantStatus {
		t.Fatalf("%s %s status=%d want %d body=%s", req.Method, req.URL, resp.StatusCode, wantStatus, raw)
	}
	return string(raw)
}

// jsonField returns the first non-empty value among the candidate field names,
// so callers can tolerate either PascalCase or snake_case wire keys.
func jsonField(line string, fields ...string) string {
	for _, f := range fields {
		if v := jsonStringField(line, f); v != "" {
			return v
		}
	}
	return ""
}

// jsonStringField extracts a top-level string field from a JSON line without a
// full decode (the SSE data line is a flat event envelope).
func jsonStringField(line, field string) string {
	key := `"` + field + `":"`
	i := strings.Index(line, key)
	if i < 0 {
		return ""
	}
	rest := line[i+len(key):]
	j := strings.IndexByte(rest, '"')
	if j < 0 {
		return ""
	}
	return rest[:j]
}
