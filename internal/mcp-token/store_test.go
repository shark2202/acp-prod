package mcptoken

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"acpprod/internal/authn-authz"
	"acpprod/internal/platform/db"
	"acpprod/internal/ports"
)

func openTestStore(t *testing.T) (*Store, *db.DB) {
	t.Helper()
	d, err := db.Open(":memory:")
	if err != nil {
		t.Fatalf("db.Open: %v", err)
	}
	t.Cleanup(func() { _ = d.Close() })
	if err := d.Migrate(context.Background()); err != nil {
		t.Fatalf("migrate: %v", err)
	}
	return New(d), d
}

func seedSession(t *testing.T, d *db.DB, ws, env, id, status string) {
	t.Helper()
	now := time.Now().UTC().Format(time.RFC3339)
	agentID := "agent_" + id
	if _, err := d.ExecContext(context.Background(),
		`INSERT INTO agent (id, key, workspace_id, environment_id, name, adapter, argv, created_at, updated_at)
		 VALUES (?, ?, ?, ?, ?, 'fake', '[]', ?, ?)`,
		agentID, agentID, ws, env, agentID, now, now); err != nil {
		t.Fatalf("seed agent: %v", err)
	}
	if _, err := d.ExecContext(context.Background(),
		`INSERT INTO agent_session
		   (id, key, workspace_id, environment_id, agent_id, name, status, mode, created_at, updated_at)
		 VALUES (?, ?, ?, ?, ?, ?, ?, 'managed', ?, ?)`,
		id, id, ws, env, agentID, id, status, now, now); err != nil {
		t.Fatalf("seed session: %v", err)
	}
}

func TestCreateListRevokeAndLookup(t *testing.T) {
	s, d := openTestStore(t)
	ctx := context.Background()
	dev := ports.EnvScope{WorkspaceID: "ws", EnvironmentID: "dev"}
	prod := ports.EnvScope{WorkspaceID: "ws", EnvironmentID: "prod"}
	seedSession(t, d, dev.WorkspaceID, dev.EnvironmentID, "sess_dev", "idle")
	seedSession(t, d, prod.WorkspaceID, prod.EnvironmentID, "sess_prod", "idle")

	tok, raw, err := s.CreateMCPToken(ctx, dev, "sess_dev", "self", time.Now().Add(time.Hour))
	if err != nil {
		t.Fatalf("CreateMCPToken: %v", err)
	}
	if !strings.HasPrefix(raw, "mcp_") || len(raw) < 20 {
		t.Fatalf("plaintext token shape = %q", raw)
	}
	if tok.Prefix != raw[:12] || !strings.HasPrefix(tok.Prefix, "mcp_") {
		t.Fatalf("prefix=%q token=%q", tok.Prefix, raw)
	}
	if tok.Scope != ports.MCPPresetSelf || !contains(tok.Scopes, "sessions:read") || !contains(tok.Scopes, "mcp:self") {
		t.Fatalf("scope/scopes = %q %v", tok.Scope, tok.Scopes)
	}

	var storedHash, storedPrefix string
	if err := d.QueryRowContext(ctx,
		`SELECT token_hash, prefix FROM mcp_token WHERE id = ?`, tok.ID).
		Scan(&storedHash, &storedPrefix); err != nil {
		t.Fatalf("read stored token: %v", err)
	}
	if storedHash != authn.HashToken(raw) || storedHash == raw {
		t.Fatalf("stored hash=%q raw=%q (plaintext or wrong hash persisted)", storedHash, raw)
	}
	if storedPrefix != tok.Prefix {
		t.Fatalf("stored prefix=%q want %q", storedPrefix, tok.Prefix)
	}

	rec, err := s.LookupMCPToken(ctx, authn.HashToken(raw))
	if err != nil {
		t.Fatalf("LookupMCPToken: %v", err)
	}
	if rec.SessionID != "sess_dev" || rec.EnvironmentID != "dev" || !contains(rec.Scopes, "mcp:self") {
		t.Fatalf("lookup record = %+v", rec)
	}

	devList, err := s.ListMCPTokens(ctx, dev)
	if err != nil || len(devList) != 1 || devList[0].ID != tok.ID {
		t.Fatalf("dev list=%v err=%v", devList, err)
	}
	if other, err := s.ListMCPTokens(ctx, prod); err != nil || len(other) != 0 {
		t.Fatalf("cross-env list=%v err=%v", other, err)
	}

	if err := s.RevokeMCPToken(ctx, prod, tok.ID); !errors.Is(err, ports.ErrNotFound) {
		t.Fatalf("cross-env revoke err=%v want not_found", err)
	}
	if err := s.RevokeMCPToken(ctx, dev, tok.ID); err != nil {
		t.Fatalf("revoke: %v", err)
	}
	if err := s.RevokeMCPToken(ctx, dev, tok.ID); err != nil {
		t.Fatalf("repeat revoke must be idempotent: %v", err)
	}
	rec, err = s.LookupMCPToken(ctx, authn.HashToken(raw))
	if err != nil {
		t.Fatalf("lookup revoked: %v", err)
	}
	if rec.RevokedAt == nil {
		t.Fatal("lookup did not expose revoked_at")
	}
	if list, err := s.ListMCPTokens(ctx, dev); err != nil || len(list) != 1 || list[0].RevokedAt == nil {
		t.Fatalf("revoked token missing from list: %v err=%v", list, err)
	}

	// operator is a canonical preset; arbitrary scopes are rejected.
	op, _, err := s.CreateMCPToken(ctx, dev, "sess_dev", "operator", time.Now().Add(time.Hour))
	if err != nil || op.Scope != ports.MCPPresetOperator || !contains(op.Scopes, "senders:write") {
		t.Fatalf("operator token=%+v err=%v", op, err)
	}
	if _, _, err := s.CreateMCPToken(ctx, dev, "sess_dev", "root", time.Now().Add(time.Hour)); err != ErrInvalidScope {
		t.Fatalf("invalid scope err=%v want %v", err, ErrInvalidScope)
	}
	if _, _, err := s.CreateMCPToken(ctx, dev, "sess_missing", "self", time.Now().Add(time.Hour)); err != ErrSessionNotFound {
		t.Fatalf("unknown session err=%v want %v", err, ErrSessionNotFound)
	}
	if _, _, err := s.CreateMCPToken(ctx, dev, "sess_dev", "self", time.Now().Add(-time.Minute)); err != ErrInvalidExpiry {
		t.Fatalf("past expiry err=%v want %v", err, ErrInvalidExpiry)
	}
}

func TestTokenForClosedSessionFailsClosed(t *testing.T) {
	s, d := openTestStore(t)
	ctx := context.Background()
	env := ports.EnvScope{WorkspaceID: "ws", EnvironmentID: "dev"}
	seedSession(t, d, env.WorkspaceID, env.EnvironmentID, "sess_closed", "idle")

	_, raw, err := s.CreateMCPToken(ctx, env, "sess_closed", "self", time.Now().Add(time.Hour))
	if err != nil {
		t.Fatalf("CreateMCPToken: %v", err)
	}
	if _, err := d.ExecContext(ctx,
		`UPDATE agent_session SET status='closed', closed_at=? WHERE id='sess_closed'`,
		time.Now().UTC().Format(time.RFC3339)); err != nil {
		t.Fatalf("close session: %v", err)
	}
	if _, err := s.LookupMCPToken(ctx, authn.HashToken(raw)); !errors.Is(err, ports.ErrNotFound) {
		t.Fatalf("lookup closed session err=%v want not_found", err)
	}
	if _, _, err := s.CreateMCPToken(ctx, env, "sess_closed", "self", time.Now().Add(time.Hour)); err != ErrSessionInactive {
		t.Fatalf("create for closed session err=%v want %v", err, ErrSessionInactive)
	}
}

func contains(xs []string, want string) bool {
	for _, x := range xs {
		if x == want {
			return true
		}
	}
	return false
}
