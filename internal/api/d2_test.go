package api

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"acpprod/internal/ports"
)

// recordingLimiter records every RateKey the middleware consults and can deny a
// chosen scope. It lets a test prove which layers ran and in what order, that a
// denial short-circuits the lower layers, and how each layer is keyed (D2).
type recordingLimiter struct {
	denyScope string
	seen      []ports.RateKey
}

func (r *recordingLimiter) Allow(_ context.Context, key ports.RateKey) (ports.Decision, error) {
	r.seen = append(r.seen, key)
	if key.Scope == r.denyScope {
		return ports.Decision{Allowed: false, RetryAfter: time.Second, Remaining: 0}, nil
	}
	return ports.Decision{Allowed: true, Remaining: key.Limit - 1}, nil
}

func (r *recordingLimiter) scopes() []string {
	out := make([]string, len(r.seen))
	for i, k := range r.seen {
		out[i] = k.Scope
	}
	return out
}

func equalStrings(a, b []string) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}

type d2Spec struct {
	ws, ep, sess ports.RateSpec
	tokenLimit   int
}

// d2Server builds an access-only server (no runtime) over the recording limiter
// and the two static principals tok/tok2, both scoped to ws_1/env_1.
func d2Server(t *testing.T, rl *recordingLimiter, spec d2Spec) *httptest.Server {
	t.Helper()
	deps := Deps{
		Authenticator: staticAuth{tokens: map[string]ports.Principal{
			"tok": testPrincipal(), "tok2": testPrincipal(),
		}},
		RateLimiter:   rl,
		RateLimit:     spec.tokenLimit,
		RateWindow:    time.Hour,
		WorkspaceRate: spec.ws,
		EndpointRate:  spec.ep,
		SessionRate:   spec.sess,
	}
	srv := httptest.NewServer(NewServer(deps).Handler())
	t.Cleanup(srv.Close)
	return srv
}

func d2Request(t *testing.T, srv *httptest.Server, token, method, path string) (*http.Response, string) {
	t.Helper()
	req, err := http.NewRequest(method, srv.URL+path, nil)
	if err != nil {
		t.Fatalf("request: %v", err)
	}
	req.Header.Set("Authorization", "Bearer "+token)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("%s %s: %v", method, path, err)
	}
	raw, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	return resp, string(raw)
}

// TestD2_DimensionOrderAndKeys proves the four HTTP layers run in the order
// workspace -> token -> endpoint -> session, and that each is keyed correctly:
// the workspace layer keys on the workspace (shared by tok and tok2), the token
// layer keys on the credential (distinct per token), and endpoint/session key on
// the route and the session id.
func TestD2_DimensionOrderAndKeys(t *testing.T) {
	rl := &recordingLimiter{}
	srv := d2Server(t, rl, d2Spec{
		ws:         ports.RateSpec{Limit: 100, Window: time.Hour},
		tokenLimit: 100,
		ep:         ports.RateSpec{Limit: 100, Window: time.Hour},
		sess:       ports.RateSpec{Limit: 100, Window: time.Hour},
	})

	// First token.
	d2Request(t, srv, "tok", "POST", "/v1/sessions/sess_1/turns")
	first := append([]ports.RateKey(nil), rl.seen...)
	if got := scopeNames(first); !equalStrings(got, []string{"workspace", "token", "endpoint", "session"}) {
		t.Fatalf("layer order=%v want [workspace token endpoint session]", got)
	}

	// Second, *different* token in the same workspace. The workspace key must be
	// identical (proving workspace-wide, not per-token), but the token key differs.
	rl.seen = nil
	d2Request(t, srv, "tok2", "POST", "/v1/sessions/sess_1/turns")
	second := append([]ports.RateKey(nil), rl.seen...)
	if len(second) != 4 {
		t.Fatalf("second request consulted %d layers want 4", len(second))
	}

	if first[0].ID != "ws_1" || second[0].ID != "ws_1" {
		t.Fatalf("workspace ids=%q/%q want ws_1 for both tokens", first[0].ID, second[0].ID)
	}
	if first[1].ID == second[1].ID || first[1].ID == "" {
		t.Fatalf("token ids=%q/%q want distinct non-empty", first[1].ID, second[1].ID)
	}
	if first[2].ID != second[2].ID || first[2].ID != "POST /v1/sessions/{id}/turns" {
		t.Fatalf("endpoint ids=%q/%q want identical collapsed template", first[2].ID, second[2].ID)
	}
	if first[3].ID != "sess_1" || second[3].ID != "sess_1" {
		t.Fatalf("session ids=%q/%q want sess_1", first[3].ID, second[3].ID)
	}
}

// TestD2_ShortCircuitSkipsLowerLayers proves a denial at the workspace layer
// stops the chain: the token/endpoint/session layers are never consulted, so a
// 429 at one layer never consumes another layer's budget. It also asserts the
// denial surfaces the contract's 429 rate_limited body + Retry-After +
// RateLimit-Limit headers.
func TestD2_ShortCircuitSkipsLowerLayers(t *testing.T) {
	rl := &recordingLimiter{denyScope: "workspace"}
	srv := d2Server(t, rl, d2Spec{
		ws:         ports.RateSpec{Limit: 1, Window: time.Hour},
		tokenLimit: 100,
		ep:         ports.RateSpec{Limit: 100, Window: time.Hour},
		sess:       ports.RateSpec{Limit: 100, Window: time.Hour},
	})

	resp, body := d2Request(t, srv, "tok", "POST", "/v1/sessions/sess_1/turns")
	if resp.StatusCode != http.StatusTooManyRequests {
		t.Fatalf("status=%d want 429", resp.StatusCode)
	}
	if got := rl.scopes(); !equalStrings(got, []string{"workspace"}) {
		t.Fatalf("layers consulted=%v want only [workspace] (short-circuit)", got)
	}
	if h := resp.Header.Get("Retry-After"); h == "" || h == "0" {
		t.Fatalf("Retry-After=%q want positive seconds", h)
	}
	if h := resp.Header.Get("RateLimit-Limit"); h != "1" {
		t.Fatalf("RateLimit-Limit=%q want the denying layer's limit 1", h)
	}
	if !strings.Contains(body, `"code":"rate_limited"`) {
		t.Fatalf("body missing rate_limited code: %s", body)
	}
}

// TestD2_DisabledAndAbsentLayersSkipped proves a layer with Limit<=0 is skipped
// entirely, and the session layer is skipped on a path that carries no session
// id (so it never buckets a non-session route).
func TestD2_DisabledAndAbsentLayersSkipped(t *testing.T) {
	rl := &recordingLimiter{}
	srv := d2Server(t, rl, d2Spec{
		// workspace, token, endpoint disabled; only session enabled.
		tokenLimit: 0,
		sess:       ports.RateSpec{Limit: 5, Window: time.Hour},
	})

	d2Request(t, srv, "tok", "POST", "/v1/sessions/sess_1/turns")
	if got := rl.scopes(); !equalStrings(got, []string{"session"}) {
		t.Fatalf("layers consulted=%v want only [session]", got)
	}

	// A path without a session id consults no layer at all.
	rl.seen = nil
	d2Request(t, srv, "tok", "GET", "/v1/sessions")
	if got := rl.scopes(); len(got) != 0 {
		t.Fatalf("layers consulted=%v want none on a non-session path", got)
	}
}

// TestD2_EndpointSharedSessionIsolated proves requests to the same route share
// one endpoint bucket even across different session ids, while the session layer
// keeps a distinct bucket per session — the property the /{id}/turns limit needs.
func TestD2_EndpointSharedSessionIsolated(t *testing.T) {
	rl := &recordingLimiter{}
	srv := d2Server(t, rl, d2Spec{
		ep:   ports.RateSpec{Limit: 100, Window: time.Hour},
		sess: ports.RateSpec{Limit: 100, Window: time.Hour},
	})

	d2Request(t, srv, "tok", "POST", "/v1/sessions/sess_1/turns")
	a := append([]ports.RateKey(nil), rl.seen...)
	rl.seen = nil
	d2Request(t, srv, "tok", "POST", "/v1/sessions/sess_2/turns")
	b := append([]ports.RateKey(nil), rl.seen...)

	if len(a) != 2 || len(b) != 2 {
		t.Fatalf("consulted layers a=%d b=%d want 2 each", len(a), len(b))
	}
	if a[0].ID != b[0].ID {
		t.Fatalf("endpoint buckets %q != %q want shared for the same route", a[0].ID, b[0].ID)
	}
	if a[1].ID != "sess_1" || b[1].ID != "sess_2" {
		t.Fatalf("session buckets %q/%q want per-session", a[1].ID, b[1].ID)
	}
}

func scopeNames(keys []ports.RateKey) []string {
	out := make([]string, len(keys))
	for i, k := range keys {
		out[i] = k.Scope
	}
	return out
}
