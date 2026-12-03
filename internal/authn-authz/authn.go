package authn

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"strings"
	"sync"
	"time"

	"acpprod/internal/ports"
)

// KeySpec registers one bearer credential and the principal it maps to.
// Token is compared by SHA-256 so the raw value is never kept as a map key.
type KeySpec struct {
	Token     string
	Principal ports.Principal
	ExpiresAt time.Time
}

type keyEntry struct {
	principal ports.Principal
	expires   time.Time
}

// MCPTokenRecord is the verification view a token store returns for one hash.
// It carries no plaintext and no hash; the authenticator only needs the scope
// binding plus the expiry/revocation state.
type MCPTokenRecord struct {
	WorkspaceID   string
	EnvironmentID string
	SessionID     string
	Scopes        []string
	ExpiresAt     time.Time
	RevokedAt     *time.Time
}

// MCPTokenLookup is the store seam for dynamic (database-backed) MCP tokens.
// Implementations must treat an unknown hash as an error; any error fails
// closed to unauthorized at the authenticator.
type MCPTokenLookup interface {
	LookupMCPToken(ctx context.Context, tokenHash string) (MCPTokenRecord, error)
}

// BearerAuthenticator implements ports.Authenticator for API keys, OIDC
// short-lived tokens, and database-backed MCP tokens presented as
// `Authorization: Bearer <token>`.
type BearerAuthenticator struct {
	now  func() time.Time
	keys map[string]keyEntry

	mu        sync.RWMutex
	mcpTokens MCPTokenLookup
}

// SetMCPTokenLookup attaches the dynamic token verifier. It is called by the
// composition root once the runtime database is open; nil keeps the static-key
// behaviour (fail closed for any non-static token).
func (a *BearerAuthenticator) SetMCPTokenLookup(lookup MCPTokenLookup) {
	a.mu.Lock()
	a.mcpTokens = lookup
	a.mu.Unlock()
}

func (a *BearerAuthenticator) tokenLookup() MCPTokenLookup {
	a.mu.RLock()
	defer a.mu.RUnlock()
	return a.mcpTokens
}

// NewBearerAuthenticator builds a static key authenticator. It is the v1
// single-node implementation; the port shape allows swapping in a store-backed
// verifier later without touching the access plane.
func NewBearerAuthenticator(specs []KeySpec) *BearerAuthenticator {
	a := &BearerAuthenticator{now: time.Now, keys: make(map[string]keyEntry, len(specs))}
	for _, s := range specs {
		p := s.Principal
		p.Scopes = append([]string(nil), s.Principal.Scopes...)
		a.keys[HashToken(s.Token)] = keyEntry{principal: p, expires: s.ExpiresAt}
	}
	return a
}

// NewBearerAuthenticatorWithClock is the test seam for expiry assertions.
func NewBearerAuthenticatorWithClock(specs []KeySpec, now func() time.Time) *BearerAuthenticator {
	a := NewBearerAuthenticator(specs)
	if now != nil {
		a.now = now
	}
	return a
}

// Authenticate resolves a credential to a Principal; any failure is a single
// stable unauthorized(401) so callers cannot probe which part was wrong.
func (a *BearerAuthenticator) Authenticate(ctx context.Context, cred ports.Credential) (ports.Principal, error) {
	if err := ctx.Err(); err != nil {
		return ports.Principal{}, err
	}
	tok := cleanToken(cred)
	if tok == "" {
		return ports.Principal{}, ports.ErrUnauthorized
	}
	h := HashToken(tok)
	e, ok := a.keys[h]
	if !ok {
		return a.authenticateMCPToken(ctx, h)
	}
	if !e.expires.IsZero() && !a.now().Before(e.expires) {
		return ports.Principal{}, ports.ErrUnauthorized
	}
	p := e.principal
	p.Scopes = append([]string(nil), e.principal.Scopes...)
	if p.Kind == "" {
		p.Kind = cred.Kind
		if p.Kind == "" {
			p.Kind = "api_key"
		}
	}
	return p, nil
}

// authenticateMCPToken resolves a database-backed token. Unknown, expired,
// revoked, malformed, or store-error paths all collapse to unauthorized so a
// caller cannot distinguish them.
func (a *BearerAuthenticator) authenticateMCPToken(ctx context.Context, hash string) (ports.Principal, error) {
	lookup := a.tokenLookup()
	if lookup == nil {
		return ports.Principal{}, ports.ErrUnauthorized
	}
	rec, err := lookup.LookupMCPToken(ctx, hash)
	if err != nil {
		if cerr := ctx.Err(); cerr != nil {
			return ports.Principal{}, cerr
		}
		return ports.Principal{}, ports.ErrUnauthorized
	}
	if rec.WorkspaceID == "" || rec.EnvironmentID == "" || rec.SessionID == "" {
		return ports.Principal{}, ports.ErrUnauthorized
	}
	if rec.RevokedAt != nil {
		return ports.Principal{}, ports.ErrUnauthorized
	}
	if !rec.ExpiresAt.IsZero() && !a.now().Before(rec.ExpiresAt) {
		return ports.Principal{}, ports.ErrUnauthorized
	}
	return ports.Principal{
		Kind:          "mcp_token",
		WorkspaceID:   rec.WorkspaceID,
		EnvironmentID: rec.EnvironmentID,
		SessionID:     rec.SessionID,
		Scopes:        append([]string(nil), rec.Scopes...),
	}, nil
}

// cleanToken accepts a raw token or an `Authorization: Bearer ...` value and
// returns the bare token.
func cleanToken(cred ports.Credential) string {
	tok := strings.TrimSpace(cred.Token)
	if tok == "" && cred.Headers != nil {
		tok = strings.TrimSpace(cred.Headers["Authorization"])
		if tok == "" {
			tok = strings.TrimSpace(cred.Headers["authorization"])
		}
	}
	if len(tok) >= 7 && strings.EqualFold(tok[:7], "bearer ") {
		tok = strings.TrimSpace(tok[7:])
	}
	return tok
}

// HashToken is the canonical SHA-256 hex digest used for credential lookup.
// Tokens are never stored or logged in plaintext; the store persists only this
// digest.
func HashToken(tok string) string {
	sum := sha256.Sum256([]byte(tok))
	return hex.EncodeToString(sum[:])
}

// hasScope reports whether any granted scope covers want, supporting exact
// matches, `*`, `admin:*`, and prefix wildcards like `turns:*`.
func hasScope(scopes []string, want string) bool {
	if want == "" {
		return true
	}
	for _, s := range scopes {
		switch {
		case s == "*", s == "admin:*", s == want:
			return true
		case strings.HasSuffix(s, ":*"):
			prefix := strings.TrimSuffix(s, "*") // keep trailing ':'
			if strings.HasPrefix(want, prefix) {
				return true
			}
		}
	}
	return false
}
