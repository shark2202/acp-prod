// Package secret implements the ACP SecretResolver port
// (detailed-design/secret-resolver.md).
//
// Supported reference schemes:
//
//	env:NAME        environment variable (fail closed when unset)
//	file:/path      file contents (fail closed when unreadable)
//	inline:VALUE    server-managed literal (e.g. generated webhook secrets)
//	VALUE           treated as inline for ergonomic local config
//
// Resolve never falls back from a declared scheme to a default or plaintext: a
// missing secret is always secret_unresolved (K5).
package secret

import (
	"context"
	"os"
	"strings"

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
	ref = strings.TrimSpace(ref)
	if ref == "" {
		return ports.Secret{}, unresolved("")
	}
	switch {
	case strings.HasPrefix(ref, "env:"):
		name := strings.TrimPrefix(ref, "env:")
		v, ok := os.LookupEnv(name)
		if !ok {
			return ports.Secret{}, unresolved(ref)
		}
		return ports.Secret{Ref: ref, Value: []byte(v), Source: "env"}, nil
	case strings.HasPrefix(ref, "file:"):
		path := strings.TrimPrefix(ref, "file:")
		b, err := os.ReadFile(path)
		if err != nil {
			return ports.Secret{}, unresolved(ref)
		}
		return ports.Secret{Ref: ref, Value: b, Source: "file"}, nil
	case strings.HasPrefix(ref, "inline:"):
		return ports.Secret{Ref: ref, Value: []byte(strings.TrimPrefix(ref, "inline:")), Source: "inline"}, nil
	case strings.HasPrefix(ref, "literal:"):
		// Server-managed literal used by the webhook endpoint create path. It is
		// still never echoed outside the use point.
		return ports.Secret{Ref: ref, Value: []byte(strings.TrimPrefix(ref, "literal:")), Source: "literal"}, nil
	default:
		return ports.Secret{Ref: ref, Value: []byte(ref), Source: "inline"}, nil
	}
}

// Present reports whether a reference resolves, without returning the value.
func (r *Resolver) Present(ctx context.Context, ref string) (bool, error) {
	_, err := r.Resolve(ctx, ref)
	if err != nil {
		var pe *ports.Error
		if asPorts(err, &pe) && pe.Code == "secret_unresolved" {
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

func unresolved(ref string) *ports.Error {
	return &ports.Error{Code: "secret_unresolved", HTTPStatus: 422, Message: "cannot resolve secret " + ref}
}

// asPorts avoids importing errors in the hot path by doing a type assertion the
// caller can share; kept tiny and local.
func asPorts(err error, target **ports.Error) bool {
	pe, ok := err.(*ports.Error)
	if !ok {
		return false
	}
	*target = pe
	return true
}
