package authn

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"strings"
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

// BearerAuthenticator implements ports.Authenticator for API keys and OIDC
// short-lived tokens presented as `Authorization: Bearer <token>`.
type BearerAuthenticator struct {
	now  func() time.Time
	keys map[string]keyEntry
}

// NewBearerAuthenticator builds a static key authenticator. It is the v1
// single-node implementation; the port shape allows swapping in a store-backed
// verifier later without touching the access plane.
func NewBearerAuthenticator(specs []KeySpec) *BearerAuthenticator {
	a := &BearerAuthenticator{now: time.Now, keys: make(map[string]keyEntry, len(specs))}
	for _, s := range specs {
		p := s.Principal
		p.Scopes = append([]string(nil), s.Principal.Scopes...)
		a.keys[hashToken(s.Token)] = keyEntry{principal: p, expires: s.ExpiresAt}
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
	e, ok := a.keys[hashToken(tok)]
	if !ok {
		return ports.Principal{}, ports.ErrUnauthorized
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

func hashToken(tok string) string {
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
