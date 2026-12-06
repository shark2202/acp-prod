// Package secret implements the ACP SecretResolver port
// (detailed-design/secret-resolver.md).
//
// Supported reference schemes are exactly the ones enforced by
// internal/platform/secretref:
//
//	env:NAME        environment variable (fail closed when unset or empty)
//	file:/path      file contents (fail closed when unreadable or empty)
//	inline:VALUE    server-managed literal
//	literal:VALUE   server-managed literal (e.g. generated webhook secrets)
//
// There is deliberately no bare-value fallback: a bare or unknown-scheme
// reference is secret_unresolved, never the reference itself as plaintext (K5).
// Resolve never falls back from a declared scheme to a default or plaintext: a
// missing secret is always secret_unresolved.
package secret

import (
	"context"
	"errors"

	"acpprod/internal/platform/secretref"
	"acpprod/internal/ports"
)

// Resolver implements ports.SecretResolver.
type Resolver struct{}

var _ ports.SecretResolver = (*Resolver)(nil)

// New returns a Resolver.
func New() *Resolver { return &Resolver{} }

// Resolve implements ports.SecretResolver.
func (r *Resolver) Resolve(ctx context.Context, ref string) (ports.Secret, error) {
	if err := ctx.Err(); err != nil {
		return ports.Secret{}, err
	}
	kind, value, err := secretref.Parse(ref)
	if err != nil {
		return ports.Secret{}, err
	}
	return ports.Secret{Ref: ref, Value: value, Source: kind}, nil
}

// Present reports whether a reference resolves, without returning the value.
func (r *Resolver) Present(ctx context.Context, ref string) (bool, error) {
	_, err := r.Resolve(ctx, ref)
	if err != nil {
		var pe *ports.Error
		if errors.As(err, &pe) && pe.Code == "secret_unresolved" {
			return false, nil
		}
		return false, err
	}
	return true, nil
}

// Rotate is not supported by the local resolver (no writable credential store).
func (r *Resolver) Rotate(context.Context, ports.CredScope, []byte) (int, error) {
	return 0, &ports.Error{Code: "secret_rotation_unsupported", HTTPStatus: 501}
}
