package api

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"acpprod/internal/ports"
)

type quotaFunc func(ctx context.Context, env ports.EnvScope, scope ports.QuotaScope) (ports.Decision, error)

func (f quotaFunc) Check(ctx context.Context, env ports.EnvScope, scope ports.QuotaScope) (ports.Decision, error) {
	return f(ctx, env, scope)
}

func quotaRequest(t *testing.T) (*httptest.ResponseRecorder, *http.Request) {
	t.Helper()
	req := httptest.NewRequest(http.MethodPost, "/v1/sessions", nil)
	return httptest.NewRecorder(), req
}

// FR-OPS3: a denial renders the deterministic 429 problem body plus both the
// Retry-After header and the retry_after JSON field.
func TestEnforceQuotaDenialContract(t *testing.T) {
	s := NewServer(Deps{Quota: quotaFunc(func(context.Context, ports.EnvScope, ports.QuotaScope) (ports.Decision, error) {
		return ports.Decision{Allowed: false, RetryAfter: 90 * time.Second}, nil
	})})
	rr, req := quotaRequest(t)
	if !s.enforceQuota(rr, req, ports.Principal{WorkspaceID: "ws_a", EnvironmentID: "env"}, ports.QuotaSessions) {
		t.Fatal("enforceQuota reported continue, want stop")
	}
	if rr.Code != http.StatusTooManyRequests {
		t.Fatalf("status=%d want 429", rr.Code)
	}
	if got := rr.Header().Get("Retry-After"); got != "90" {
		t.Fatalf("Retry-After=%q want 90", got)
	}
	body := rr.Body.String()
	for _, want := range []string{`"code":"quota_exceeded"`, `"retry_after":90`, `"status":429`} {
		if !strings.Contains(body, want) {
			t.Fatalf("body missing %s: %s", want, body)
		}
	}
}

// A quota storage failure must fail closed (503), never admit the request.
func TestEnforceQuotaFailsClosedOnError(t *testing.T) {
	s := NewServer(Deps{Quota: quotaFunc(func(context.Context, ports.EnvScope, ports.QuotaScope) (ports.Decision, error) {
		return ports.Decision{}, errors.New("db down")
	})})
	rr, req := quotaRequest(t)
	if !s.enforceQuota(rr, req, ports.Principal{WorkspaceID: "ws_a", EnvironmentID: "env"}, ports.QuotaSessions) {
		t.Fatal("enforceQuota reported continue on checker error")
	}
	if rr.Code != http.StatusServiceUnavailable {
		t.Fatalf("status=%d want 503", rr.Code)
	}
}

// nil quota is the disabled posture: the handler continues without writing.
func TestEnforceQuotaNilDisabled(t *testing.T) {
	s := NewServer(Deps{})
	rr, req := quotaRequest(t)
	if s.enforceQuota(rr, req, ports.Principal{WorkspaceID: "ws_a", EnvironmentID: "env"}, ports.QuotaSessions) {
		t.Fatal("nil quota stopped the request")
	}
}
