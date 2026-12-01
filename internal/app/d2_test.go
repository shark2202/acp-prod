package app_test

import (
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
	"acpprod/internal/ports"
)

// startD2Access builds a fully wired Access+Runtime, letting the caller mutate
// the access/runtime config (e.g. to enable exactly one limiting layer).
func startD2Access(t *testing.T, mutate func(*app.AccessConfig, *app.RuntimeConfig)) (*app.Access, *app.Runtime, *httptest.Server) {
	t.Helper()
	ac := app.AccessConfig{
		ObjectRoot:    t.TempDir(),
		APIBaseURL:    "http://127.0.0.1",
		Token:         apiToken,
		WorkspaceID:   "default",
		EnvironmentID: "dev",
		Scopes:        []string{"admin:*"},
		LogWriter:     io.Discard,
	}
	rc := app.RuntimeConfig{
		DBPath:    filepath.Join(t.TempDir(), "d2.db"),
		AgentKey:  "fake",
		AgentArgv: helperArgv("resume=1"),
	}
	if mutate != nil {
		mutate(&ac, &rc)
	}
	access, err := app.NewAccess(ac)
	if err != nil {
		t.Fatalf("NewAccess: %v", err)
	}
	rt, err := app.NewRuntime(context.Background(), rc)
	if err != nil {
		t.Fatalf("NewRuntime: %v", err)
	}
	access.AttachRuntime(rt)
	if _, err := access.Health.Check(context.Background()); err != nil {
		t.Fatalf("health check: %v", err)
	}
	srv := httptest.NewServer(access.Handler())
	t.Cleanup(func() { srv.Close(); rt.Close(); access.Close() })
	return access, rt, srv
}

func d2Do(t *testing.T, req *http.Request) (*http.Response, string) {
	t.Helper()
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("%s %s: %v", req.Method, req.URL, err)
	}
	raw, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	return resp, string(raw)
}

// metricScopeValue reads acp_*_total{scope="X"} from a Prometheus text body.
func metricScopeValue(body, name, scope string) (float64, bool) {
	for _, line := range strings.Split(body, "\n") {
		if !strings.HasPrefix(line, name+"{") || !strings.Contains(line, `scope="`+scope+`"`) {
			continue
		}
		fields := strings.Fields(line)
		if len(fields) < 2 {
			continue
		}
		if v, err := strconv.ParseFloat(fields[len(fields)-1], 64); err == nil {
			return v, true
		}
	}
	return 0, false
}

// TestD2_RealSessionLayerIsolatesPerSession proves the session layer, with the
// real token-bucket limiter, throttles a second request to the same session with
// a contract 429 while a different session is unaffected, and that the denial is
// attributed to scope="session" (not the token layer, which is disabled here).
func TestD2_RealSessionLayerIsolatesPerSession(t *testing.T) {
	_, _, srv := startD2Access(t, func(ac *app.AccessConfig, rc *app.RuntimeConfig) {
		ac.SessionRate = ports.RateSpec{Limit: 1, Window: time.Hour}
	})
	sessA := createSession(t, srv)
	sessB := createSession(t, srv)

	snap := func(sid string) (*http.Response, string) {
		return d2Do(t, authReq(t, "GET", srv.URL+"/v1/sessions/"+sid+"/snapshot", nil))
	}

	resp, _ := snap(sessA)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("first snapshot session A status=%d want 200", resp.StatusCode)
	}
	resp, body := snap(sessA)
	if resp.StatusCode != http.StatusTooManyRequests {
		t.Fatalf("second snapshot session A status=%d want 429", resp.StatusCode)
	}
	if resp.Header.Get("Retry-After") == "" {
		t.Fatal("429 missing Retry-After")
	}
	if !strings.Contains(body, `"code":"rate_limited"`) {
		t.Fatalf("429 body missing rate_limited code: %s", body)
	}
	// A different session has its own bucket and is not throttled.
	if resp, _ := snap(sessB); resp.StatusCode != http.StatusOK {
		t.Fatalf("snapshot session B status=%d want 200 (session isolation)", resp.StatusCode)
	}

	metrics := callText(t, authReq(t, "GET", srv.URL+"/metrics", nil), http.StatusOK)
	if v, ok := metricScopeValue(metrics, "acp_rate_limited_total", "session"); !ok || v < 1 {
		t.Fatalf("acp_rate_limited_total{scope=session}=%v present=%v want >=1:\n%s", v, ok, metrics)
	}
	if v, _ := metricScopeValue(metrics, "acp_rate_limited_total", "token"); v != 0 {
		t.Fatalf("acp_rate_limited_total{scope=token}=%v want 0 (token layer disabled)", v)
	}
}

// TestD2_RealTokenLayerStillLimits is the token no-regression guard: enabling the
// other layers does not break the original per-token bucket. With only the token
// layer on, the second /v1 request 429s and is attributed to scope="token".
func TestD2_RealTokenLayerStillLimits(t *testing.T) {
	_, _, srv := startD2Access(t, func(ac *app.AccessConfig, rc *app.RuntimeConfig) {
		ac.RateLimit = 1
		ac.RateWindow = time.Hour
	})
	do := func() (*http.Response, string) {
		return d2Do(t, authReq(t, "GET", srv.URL+"/v1/audit", nil))
	}
	if resp, _ := do(); resp.StatusCode != http.StatusOK {
		t.Fatalf("first /v1/audit status=%d want 200", resp.StatusCode)
	}
	resp, body := do()
	if resp.StatusCode != http.StatusTooManyRequests {
		t.Fatalf("second /v1/audit status=%d want 429", resp.StatusCode)
	}
	if !strings.Contains(body, `"code":"rate_limited"`) {
		t.Fatalf("429 body missing rate_limited code: %s", body)
	}
	metrics := callText(t, authReq(t, "GET", srv.URL+"/metrics", nil), http.StatusOK)
	if v, ok := metricScopeValue(metrics, "acp_rate_limited_total", "token"); !ok || v < 1 {
		t.Fatalf("acp_rate_limited_total{scope=token}=%v present=%v want >=1:\n%s", v, ok, metrics)
	}
}

// TestD2_RealWorkspaceLayerSpansRoutes proves the workspace layer, with the real
// token-bucket limiter, is a workspace-wide budget rather than a per-route one:
// the second request to a different endpoint is throttled, the contract headers
// and problem body are present, and the denial is attributed to scope=workspace
// (the disabled token layer is not consumed).
func TestD2_RealWorkspaceLayerSpansRoutes(t *testing.T) {
	_, _, srv := startD2Access(t, func(ac *app.AccessConfig, rc *app.RuntimeConfig) {
		ac.WorkspaceRate = ports.RateSpec{Limit: 1, Window: time.Hour}
	})
	first, _ := d2Do(t, authReq(t, "GET", srv.URL+"/v1/audit", nil))
	if first.StatusCode != http.StatusOK {
		t.Fatalf("first /v1/audit status=%d want 200", first.StatusCode)
	}
	if got := first.Header.Get("RateLimit-Limit"); got != "1" {
		t.Fatalf("first 200 RateLimit-Limit=%q want 1", got)
	}
	if got := first.Header.Get("RateLimit-Remaining"); got != "0" {
		t.Fatalf("first 200 RateLimit-Remaining=%q want 0", got)
	}

	resp, body := d2Do(t, authReq(t, "GET", srv.URL+"/v1/usage?group_by=day", nil))
	if resp.StatusCode != http.StatusTooManyRequests {
		t.Fatalf("second route in same workspace status=%d want 429", resp.StatusCode)
	}
	if resp.Header.Get("Retry-After") == "" {
		t.Fatal("429 missing Retry-After")
	}
	if got := resp.Header.Get("RateLimit-Limit"); got != "1" {
		t.Fatalf("429 RateLimit-Limit=%q want 1", got)
	}
	if got := resp.Header.Get("RateLimit-Remaining"); got != "0" {
		t.Fatalf("429 RateLimit-Remaining=%q want 0", got)
	}
	if !strings.Contains(body, `"code":"rate_limited"`) {
		t.Fatalf("429 body missing rate_limited code: %s", body)
	}

	metrics := callText(t, authReq(t, "GET", srv.URL+"/metrics", nil), http.StatusOK)
	if v, ok := metricScopeValue(metrics, "acp_rate_limited_total", "workspace"); !ok || v < 1 {
		t.Fatalf("acp_rate_limited_total{scope=workspace}=%v present=%v want >=1:\n%s", v, ok, metrics)
	}
	if v, _ := metricScopeValue(metrics, "acp_rate_limited_total", "token"); v != 0 {
		t.Fatalf("acp_rate_limited_total{scope=token}=%v want 0 (token layer disabled)", v)
	}
}

// TestD2_RealEndpointLayerPerRoute proves the endpoint layer, with the real
// token-bucket limiter, spends one budget per method+route template: two
// snapshots of the same session share a bucket and the second is throttled,
// while a different route is unaffected; the denial is attributed to
// scope=endpoint.
func TestD2_RealEndpointLayerPerRoute(t *testing.T) {
	_, _, srv := startD2Access(t, func(ac *app.AccessConfig, rc *app.RuntimeConfig) {
		ac.EndpointRate = ports.RateSpec{Limit: 1, Window: time.Hour}
	})
	sid := createSession(t, srv) // POST /v1/sessions has its own budget
	snapPath := srv.URL + "/v1/sessions/" + sid + "/snapshot"

	first, _ := d2Do(t, authReq(t, "GET", snapPath, nil))
	if first.StatusCode != http.StatusOK {
		t.Fatalf("first snapshot status=%d want 200", first.StatusCode)
	}
	if got := first.Header.Get("RateLimit-Remaining"); got != "0" {
		t.Fatalf("first snapshot RateLimit-Remaining=%q want 0", got)
	}
	resp, body := d2Do(t, authReq(t, "GET", snapPath, nil))
	if resp.StatusCode != http.StatusTooManyRequests {
		t.Fatalf("second snapshot status=%d want 429", resp.StatusCode)
	}
	if resp.Header.Get("Retry-After") == "" {
		t.Fatal("429 missing Retry-After")
	}
	if !strings.Contains(body, `"code":"rate_limited"`) {
		t.Fatalf("429 body missing rate_limited code: %s", body)
	}
	// A different route keeps its own endpoint bucket.
	if other, _ := d2Do(t, authReq(t, "GET", srv.URL+"/v1/audit", nil)); other.StatusCode != http.StatusOK {
		t.Fatalf("different route status=%d want 200 (endpoint isolation)", other.StatusCode)
	}

	metrics := callText(t, authReq(t, "GET", srv.URL+"/metrics", nil), http.StatusOK)
	if v, ok := metricScopeValue(metrics, "acp_rate_limited_total", "endpoint"); !ok || v < 1 {
		t.Fatalf("acp_rate_limited_total{scope=endpoint}=%v present=%v want >=1:\n%s", v, ok, metrics)
	}
	if v, _ := metricScopeValue(metrics, "acp_rate_limited_total", "token"); v != 0 {
		t.Fatalf("acp_rate_limited_total{scope=token}=%v want 0 (token layer disabled)", v)
	}
}
