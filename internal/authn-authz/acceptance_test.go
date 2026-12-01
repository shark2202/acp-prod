package authn

import (
	"context"
	"errors"
	"testing"
	"time"

	"acpprod/internal/ports"
)

// a1Implemented 在 A1 实现后置 true。
const a1Implemented = true

func TestAcceptance_Z4(t *testing.T) {
	const criterion = "Z4（FR-ENV1）：`(workspace_id, environment_id)` 双过滤；跨环境访问返回 404 且不泄露存在性。"
	if !a1Implemented {
		t.Skipf("A0-6 deferred: criterion %s", criterion)
	}

	ctx := context.Background()
	authz := NewScopeAuthorizer()
	p := ports.Principal{WorkspaceID: "ws_1", EnvironmentID: "env_1", Scopes: []string{"sessions:read"}}
	act := ports.Action{Name: "sessions:read"}

	if err := authz.Authorize(ctx, p, act, ports.ResourceRef{WorkspaceID: "ws_1", EnvironmentID: "env_1"}); err != nil {
		t.Fatalf("same workspace+environment must be allowed: %v", err)
	}

	for _, ref := range []ports.ResourceRef{
		{WorkspaceID: "ws_1", EnvironmentID: "env_2"}, // other environment
		{WorkspaceID: "ws_2", EnvironmentID: "env_1"}, // other tenant
	} {
		err := authz.Authorize(ctx, p, act, ref)
		var pe *ports.Error
		if !errors.As(err, &pe) || pe.HTTPStatus != 404 || pe.Code != "not_found" {
			t.Fatalf("cross-env %+v must be not_found(404), got %v", ref, err)
		}
	}
}

// Z1/Z6 adjacent checks exercised by the access plane negatives.
func TestUnauthorized(t *testing.T) {
	a := NewBearerAuthenticator([]KeySpec{{Token: "good", Principal: ports.Principal{WorkspaceID: "ws"}}})
	if _, err := a.Authenticate(context.Background(), ports.Credential{Token: "bad"}); !errors.Is(err, ports.ErrUnauthorized) {
		t.Fatalf("invalid token must be unauthorized, got %v", err)
	}
	if _, err := a.Authenticate(context.Background(), ports.Credential{Kind: "api_key"}); !errors.Is(err, ports.ErrUnauthorized) {
		t.Fatalf("missing token must be unauthorized, got %v", err)
	}
	if _, err := a.Authenticate(context.Background(), ports.Credential{Token: "Bearer good"}); err != nil {
		t.Fatalf("bearer prefix should be stripped: %v", err)
	}
}

func TestScopeDenied403(t *testing.T) {
	p := ports.Principal{WorkspaceID: "ws", EnvironmentID: "env", Scopes: []string{"sessions:read"}}
	err := NewScopeAuthorizer().Authorize(context.Background(), p, ports.Action{Name: "turns:write"}, ports.ResourceRef{WorkspaceID: "ws", EnvironmentID: "env"})
	var pe *ports.Error
	if !errors.As(err, &pe) || pe.HTTPStatus != 403 || pe.Code != "insufficient_scope" {
		t.Fatalf("missing scope must be insufficient_scope(403), got %v", err)
	}
}

func TestRateLimit429(t *testing.T) {
	now := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	l := NewTokenBucketLimiterWithClock(func() time.Time { return now })
	key := ports.RateKey{WorkspaceID: "ws", EnvironmentID: "env", Scope: "token", ID: "k", Limit: 1, Window: time.Minute}

	d, err := l.Allow(context.Background(), key)
	if err != nil || !d.Allowed {
		t.Fatalf("first request must be allowed: %+v %v", d, err)
	}
	d, err = l.Allow(context.Background(), key)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if d.Allowed || d.RetryAfter <= 0 {
		t.Fatalf("second request must be limited with RetryAfter>0 (429), got %+v", d)
	}

	now = now.Add(time.Minute)
	d, _ = l.Allow(context.Background(), key)
	if !d.Allowed {
		t.Fatalf("bucket must refill after the window: %+v", d)
	}
}

// A1-3: default approve-reads auto-approves reads; unattended and expired
// decisions deny (fail closed).
func TestPermissionPolicyA1_3(t *testing.T) {
	allow, deny := true, false
	cases := []struct {
		name        string
		policy      string
		class       string
		interactive bool
		decided     *bool
		timedOut    bool
		want        string
	}{
		{"default read auto", "", ClassRead, true, nil, false, VerdictAllow},
		{"default write pending", "", ClassWrite, true, nil, false, VerdictPending},
		{"default execute pending", "approve-reads", ClassExecute, true, nil, false, VerdictPending},
		{"non-interactive read denied", "", ClassRead, false, nil, false, VerdictDeny},
		{"timeout denies", "", ClassWrite, true, nil, true, VerdictDeny},
		{"approve-all", "approve-all", ClassExecute, true, nil, false, VerdictAllow},
		{"deny-all", "deny-all", ClassRead, true, nil, false, VerdictDeny},
		{"explicit allow", "", ClassWrite, true, &allow, false, VerdictAllow},
		{"explicit deny", "", ClassRead, true, &deny, false, VerdictDeny},
	}
	for _, c := range cases {
		if got := ResolvePermission(c.policy, c.class, c.interactive, c.decided, c.timedOut); got != c.want {
			t.Errorf("%s: got %q want %q", c.name, got, c.want)
		}
	}
}
