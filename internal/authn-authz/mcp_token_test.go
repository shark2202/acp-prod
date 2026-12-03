package authn

import (
	"context"
	"errors"
	"testing"
	"time"

	"acpprod/internal/ports"
)

type fakeMCPLookup struct {
	rec MCPTokenRecord
	err error
	got string
}

func (f *fakeMCPLookup) LookupMCPToken(_ context.Context, hash string) (MCPTokenRecord, error) {
	f.got = hash
	if f.err != nil {
		return MCPTokenRecord{}, f.err
	}
	return f.rec, nil
}

func TestDynamicMCPTokenAuthenticatesAsScopedPrincipal(t *testing.T) {
	now := time.Date(2026, 12, 3, 12, 0, 0, 0, time.UTC)
	lookup := &fakeMCPLookup{rec: MCPTokenRecord{
		WorkspaceID:   "ws_1",
		EnvironmentID: "env_1",
		SessionID:     "sess_1",
		Scopes:        []string{"mcp:self", "sessions:read"},
		ExpiresAt:     now.Add(time.Hour),
	}}
	a := NewBearerAuthenticatorWithClock([]KeySpec{{
		Token: "static-key",
		Principal: ports.Principal{
			Kind: "api_key", WorkspaceID: "ws_1", EnvironmentID: "env_1",
			Scopes: []string{"admin:*"},
		},
	}}, func() time.Time { return now })
	a.SetMCPTokenLookup(lookup)

	const raw = "mcp_deadbeef"
	p, err := a.Authenticate(context.Background(), ports.Credential{
		Kind: "api_key", Headers: map[string]string{"Authorization": "Bearer " + raw},
	})
	if err != nil {
		t.Fatalf("Authenticate: %v", err)
	}
	if p.Kind != "mcp_token" || p.WorkspaceID != "ws_1" || p.EnvironmentID != "env_1" || p.SessionID != "sess_1" {
		t.Fatalf("principal = %+v", p)
	}
	if len(p.Scopes) != 2 || p.Scopes[0] != "mcp:self" {
		t.Fatalf("scopes = %v", p.Scopes)
	}
	if lookup.got != HashToken(raw) {
		t.Fatalf("lookup hash=%q want %q (raw token must never reach the store)", lookup.got, HashToken(raw))
	}

	// Static keys keep working after the dynamic verifier is attached.
	sp, err := a.Authenticate(context.Background(), ports.Credential{Token: "static-key"})
	if err != nil || sp.Kind != "api_key" || len(sp.Scopes) != 1 || sp.Scopes[0] != "admin:*" {
		t.Fatalf("static principal=%+v err=%v", sp, err)
	}
}

func TestDynamicMCPTokenFailuresAreUnauthorized(t *testing.T) {
	now := time.Date(2026, 12, 3, 12, 0, 0, 0, time.UTC)
	past := now.Add(-time.Minute)
	cases := []struct {
		name   string
		rec    MCPTokenRecord
		err    error
		raw    string
		attach bool
	}{
		{
			name: "valid baseline",
			rec:  MCPTokenRecord{WorkspaceID: "ws", EnvironmentID: "env", SessionID: "s", Scopes: []string{"mcp:self"}, ExpiresAt: now.Add(time.Hour)},
			raw:  "mcp_ok", attach: true,
		},
		{
			name: "revoked",
			rec:  MCPTokenRecord{WorkspaceID: "ws", EnvironmentID: "env", SessionID: "s", ExpiresAt: now.Add(time.Hour), RevokedAt: &past},
			raw:  "mcp_revoked", attach: true,
		},
		{
			name: "expired",
			rec:  MCPTokenRecord{WorkspaceID: "ws", EnvironmentID: "env", SessionID: "s", ExpiresAt: now},
			raw:  "mcp_expired", attach: true,
		},
		{
			name: "unknown",
			err:  ports.ErrNotFound,
			raw:  "mcp_unknown", attach: true,
		},
		{
			name: "store error",
			err:  errors.New("database is locked"),
			raw:  "mcp_error", attach: true,
		},
		{
			name: "incomplete record",
			rec:  MCPTokenRecord{WorkspaceID: "ws", ExpiresAt: now.Add(time.Hour)},
			raw:  "mcp_incomplete", attach: true,
		},
		{
			name: "no lookup wired",
			rec:  MCPTokenRecord{WorkspaceID: "ws", EnvironmentID: "env", SessionID: "s", ExpiresAt: now.Add(time.Hour)},
			raw:  "mcp_unwired",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			a := NewBearerAuthenticatorWithClock(nil, func() time.Time { return now })
			if tc.attach {
				a.SetMCPTokenLookup(&fakeMCPLookup{rec: tc.rec, err: tc.err})
			}
			_, err := a.Authenticate(context.Background(), ports.Credential{Token: tc.raw})
			if tc.name == "valid baseline" {
				if err != nil {
					t.Fatalf("baseline: %v", err)
				}
				return
			}
			if !errors.Is(err, ports.ErrUnauthorized) {
				t.Fatalf("err=%v want unauthorized", err)
			}
		})
	}
}
