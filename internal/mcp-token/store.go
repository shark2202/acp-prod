// Package mcptoken owns the MCP token lifecycle: minting opaque
// session-scoped tokens, storing only their SHA-256 hash, listing, revoking,
// and the hash lookup the dynamic bearer authenticator uses.
package mcptoken

import (
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"strings"
	"time"

	"acpprod/internal/authn-authz"
	"acpprod/internal/platform/db"
	"acpprod/internal/ports"
)

// Store is the SQLite-backed ports.MCPTokenStore and authn.MCPTokenLookup.
// It holds no connection state of its own: the shared runtime handle is the
// single writer.
type Store struct {
	db  *db.DB
	now func() time.Time
}

var (
	_ ports.MCPTokenStore  = (*Store)(nil)
	_ authn.MCPTokenLookup = (*Store)(nil)

	// ErrSessionNotFound is deliberately the same shape for an unknown session
	// and one owned by another environment: create never reveals existence.
	ErrSessionNotFound = &ports.Error{
		Code:       "validation_failed",
		Message:    "session_id does not identify a session in this environment",
		HTTPStatus: 422,
	}
	ErrSessionInactive = &ports.Error{
		Code:       "validation_failed",
		Message:    "session_id is closed or failed",
		HTTPStatus: 422,
	}
	ErrInvalidScope = &ports.Error{
		Code:       "validation_failed",
		Message:    "scope must be self, operator, or admin",
		HTTPStatus: 422,
	}
	ErrInvalidExpiry = &ports.Error{
		Code:       "validation_failed",
		Message:    "expires_at must be in the future",
		HTTPStatus: 422,
	}
)

// New builds a Store over the shared, already-migrated database handle.
func New(database *db.DB) *Store { return &Store{db: database, now: time.Now} }

// CreateMCPToken validates the session and preset, mints `mcp_<random>`, stores
// only its hash and display prefix, and returns the plaintext exactly once.
func (s *Store) CreateMCPToken(ctx context.Context, env ports.EnvScope, sessionID, preset string, expiresAt time.Time) (ports.MCPToken, string, error) {
	sessionID = strings.TrimSpace(sessionID)
	if sessionID == "" {
		return ports.MCPToken{}, "", ErrSessionNotFound
	}
	scope, ok := ports.NormalizeMCPPreset(preset)
	if !ok {
		return ports.MCPToken{}, "", ErrInvalidScope
	}
	scopes, _ := ports.MCPPresetScopes(scope)
	now := s.now().UTC()
	if expiresAt.IsZero() || !expiresAt.After(now) {
		return ports.MCPToken{}, "", ErrInvalidExpiry
	}
	expiresAt = expiresAt.UTC()

	raw := "mcp_" + randomHex(32)
	prefix := raw[:12]
	id := "mcptok_" + randomHex(12)
	scopesRaw, err := json.Marshal(scopes)
	if err != nil {
		return ports.MCPToken{}, "", err
	}

	out := ports.MCPToken{
		ID:            id,
		WorkspaceID:   env.WorkspaceID,
		EnvironmentID: env.EnvironmentID,
		SessionID:     sessionID,
		Scope:         scope,
		Scopes:        scopes,
		Prefix:        prefix,
		ExpiresAt:     expiresAt,
		CreatedAt:     now,
	}
	err = s.db.Do(ctx, func(tx *sql.Tx) error {
		if err := activeSession(ctx, tx, env, sessionID); err != nil {
			return err
		}
		_, err := tx.ExecContext(ctx,
			`INSERT INTO mcp_token
			   (id, workspace_id, environment_id, session_id, scope, scopes,
			    expires_at, created_at, token_hash, prefix)
			 VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
			out.ID, out.WorkspaceID, out.EnvironmentID, out.SessionID,
			out.Scope, string(scopesRaw), formatTime(out.ExpiresAt),
			formatTime(out.CreatedAt), authn.HashToken(raw), out.Prefix)
		return err
	})
	if err != nil {
		return ports.MCPToken{}, "", err
	}
	return out, raw, nil
}

// ListMCPTokens returns the non-secret view of every token in env, newest
// first. Revoked and expired rows stay visible so operators can audit them.
func (s *Store) ListMCPTokens(ctx context.Context, env ports.EnvScope) ([]ports.MCPToken, error) {
	rows, err := s.db.QueryContext(ctx,
		`SELECT id, workspace_id, environment_id, session_id, scope, scopes,
		        prefix, expires_at, created_at, revoked_at
		   FROM mcp_token
		  WHERE workspace_id = ? AND environment_id = ?
		  ORDER BY created_at DESC, id DESC
		  LIMIT 100`,
		env.WorkspaceID, env.EnvironmentID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make([]ports.MCPToken, 0, 8)
	for rows.Next() {
		t, err := scanToken(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, t)
	}
	return out, rows.Err()
}

// RevokeMCPToken sets revoked_at once. A repeated revoke is a no-op; an id in
// another workspace/environment is not_found so existence never leaks.
func (s *Store) RevokeMCPToken(ctx context.Context, env ports.EnvScope, id string) error {
	now := formatTime(s.now().UTC())
	return s.db.Do(ctx, func(tx *sql.Tx) error {
		if _, err := tx.ExecContext(ctx,
			`UPDATE mcp_token SET revoked_at = ?
			  WHERE id = ? AND workspace_id = ? AND environment_id = ?
			    AND revoked_at IS NULL`,
			now, id, env.WorkspaceID, env.EnvironmentID); err != nil {
			return err
		}
		var one int
		err := tx.QueryRowContext(ctx,
			`SELECT 1 FROM mcp_token
			  WHERE id = ? AND workspace_id = ? AND environment_id = ?`,
			id, env.WorkspaceID, env.EnvironmentID).Scan(&one)
		if errors.Is(err, sql.ErrNoRows) {
			return ports.ErrNotFound
		}
		return err
	})
}

// LookupMCPToken resolves a SHA-256 digest to the session and scopes that
// authenticate it. A token whose session is closed/failed or gone resolves to
// not_found; revoked/expired rows are returned so the authenticator can collapse
// them to one stable 401.
func (s *Store) LookupMCPToken(ctx context.Context, tokenHash string) (authn.MCPTokenRecord, error) {
	if tokenHash == "" {
		return authn.MCPTokenRecord{}, ports.ErrNotFound
	}
	var (
		rec     authn.MCPTokenRecord
		scopes  string
		expires string
		revoked sql.NullString
	)
	err := s.db.QueryRowContext(ctx,
		`SELECT t.workspace_id, t.environment_id, t.session_id, t.scopes,
		        t.expires_at, t.revoked_at
		   FROM mcp_token t
		   JOIN agent_session s
		     ON s.id = t.session_id
		    AND s.workspace_id = t.workspace_id
		    AND s.environment_id = t.environment_id
		  WHERE t.token_hash = ?
		    AND s.status NOT IN ('closed','failed')
		    AND (s.closed_at IS NULL OR s.closed_at = '')`,
		tokenHash).Scan(&rec.WorkspaceID, &rec.EnvironmentID, &rec.SessionID,
		&scopes, &expires, &revoked)
	if errors.Is(err, sql.ErrNoRows) {
		return authn.MCPTokenRecord{}, ports.ErrNotFound
	}
	if err != nil {
		return authn.MCPTokenRecord{}, err
	}
	if err := json.Unmarshal([]byte(scopes), &rec.Scopes); err != nil {
		return authn.MCPTokenRecord{}, err
	}
	if rec.ExpiresAt, err = parseTime(expires); err != nil {
		return authn.MCPTokenRecord{}, err
	}
	if revoked.Valid && revoked.String != "" {
		t, err := parseTime(revoked.String)
		if err != nil {
			return authn.MCPTokenRecord{}, err
		}
		rec.RevokedAt = &t
	}
	return rec, nil
}

func activeSession(ctx context.Context, tx *sql.Tx, env ports.EnvScope, sessionID string) error {
	var status string
	var closed sql.NullString
	err := tx.QueryRowContext(ctx,
		`SELECT status, closed_at FROM agent_session
		  WHERE id = ? AND workspace_id = ? AND environment_id = ?`,
		sessionID, env.WorkspaceID, env.EnvironmentID).Scan(&status, &closed)
	if errors.Is(err, sql.ErrNoRows) {
		return ErrSessionNotFound
	}
	if err != nil {
		return err
	}
	if (closed.Valid && closed.String != "") || status == "closed" || status == "failed" {
		return ErrSessionInactive
	}
	return nil
}

type scanner interface {
	Scan(dest ...any) error
}

func scanToken(row scanner) (ports.MCPToken, error) {
	var (
		t       ports.MCPToken
		scopes  string
		expires string
		created string
		revoked sql.NullString
	)
	if err := row.Scan(&t.ID, &t.WorkspaceID, &t.EnvironmentID, &t.SessionID,
		&t.Scope, &scopes, &t.Prefix, &expires, &created, &revoked); err != nil {
		return ports.MCPToken{}, err
	}
	if err := json.Unmarshal([]byte(scopes), &t.Scopes); err != nil {
		return ports.MCPToken{}, err
	}
	var err error
	if t.ExpiresAt, err = parseTime(expires); err != nil {
		return ports.MCPToken{}, err
	}
	if t.CreatedAt, err = parseTime(created); err != nil {
		return ports.MCPToken{}, err
	}
	if revoked.Valid && revoked.String != "" {
		at, err := parseTime(revoked.String)
		if err != nil {
			return ports.MCPToken{}, err
		}
		t.RevokedAt = &at
	}
	return t, nil
}

func parseTime(raw string) (time.Time, error) {
	return time.Parse(time.RFC3339, raw)
}

func formatTime(t time.Time) string { return t.UTC().Format(time.RFC3339) }

func randomHex(n int) string {
	b := make([]byte, n)
	if _, err := rand.Read(b); err != nil {
		panic("mcptoken: entropy source failed: " + err.Error())
	}
	return hex.EncodeToString(b)
}
