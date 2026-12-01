package app

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"
)

// The access-plane assembly must construct every port and serve health endpoints
// once its dependency probe is green.
func TestNewAccessWiresAccessPlane(t *testing.T) {
	access, err := NewAccess(AccessConfig{
		ObjectRoot: t.TempDir() + "/objects",
		APIBaseURL: "http://127.0.0.1:1",
	})
	if err != nil {
		t.Fatalf("NewAccess: %v", err)
	}
	defer access.Close()

	if access.ObjectStore == nil || access.Observer == nil || access.Health == nil ||
		access.CLI == nil || access.Authenticator == nil || access.Authorizer == nil || access.RateLimiter == nil {
		t.Fatalf("access plane not fully wired: %+v", access)
	}

	if rep, err := access.Health.Check(context.Background()); err != nil || rep.Status != "up" {
		t.Fatalf("health check: status=%q err=%v", rep.Status, err)
	}

	h := access.Handler()
	if h == nil {
		t.Fatal("nil handler")
	}
	for _, path := range []string{"/readyz", "/metrics"} {
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, path, nil))
		if rec.Code != http.StatusOK {
			t.Fatalf("%s=%d want 200", path, rec.Code)
		}
	}
}
