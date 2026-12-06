// Package secretref parses and validates secret references for the write
// surfaces that accept one (event subscriptions, webhook endpoints, senders).
//
// Accepted schemes:
//
//	env:NAME        environment variable; must be set and non-empty
//	file:PATH       file contents; the file must exist and be non-empty
//	inline:VALUE    server-managed literal
//	literal:VALUE   server-managed literal (webhook endpoint create/rotate)
//
// A bare value or an unknown scheme is never a secret. Accepting one would let
// a stored reference be resolved as plaintext, or let a caller point a signing
// surface at a value the server does not control. Parse returns the secret value
// verbatim (it is never trimmed); TrimSpace is only used to reject an empty
// reference and to normalize an env name / file path.
//
// Error messages never include the reference or its value.
package secretref

import (
	"os"
	"strings"

	"acpprod/internal/ports"
)

// Supported reference kinds.
const (
	KindEnv     = "env"
	KindFile    = "file"
	KindInline  = "inline"
	KindLiteral = "literal"
)

// Parse splits ref into its scheme kind and secret value. It fails closed:
// every malformed, unset, unreadable or empty reference is a secret_unresolved
// error.
func Parse(ref string) (kind string, value []byte, err error) {
	// Strip leading whitespace so " env:NAME" is still a reference, but keep the
	// value bytes after the scheme untouched (trailing spaces can be meaningful).
	ref = strings.TrimLeft(ref, " \t\r\n")
	if ref == "" {
		return "", nil, unresolved("secret reference is empty")
	}
	scheme, rest, ok := strings.Cut(ref, ":")
	if !ok {
		return "", nil, unresolved("secret reference must use a supported scheme")
	}
	switch scheme {
	case KindEnv:
		name := strings.TrimSpace(rest)
		if name == "" {
			return "", nil, unresolved("secret env reference must name a variable")
		}
		v, ok := os.LookupEnv(name)
		if !ok || strings.TrimSpace(v) == "" {
			return "", nil, unresolved("secret env variable is not set or is empty")
		}
		return KindEnv, []byte(v), nil
	case KindFile:
		path := strings.TrimSpace(rest)
		if path == "" {
			return "", nil, unresolved("secret file reference must name a path")
		}
		b, err := os.ReadFile(path)
		if err != nil {
			return "", nil, unresolved("secret file cannot be read")
		}
		if strings.TrimSpace(string(b)) == "" {
			return "", nil, unresolved("secret file is empty")
		}
		return KindFile, b, nil
	case KindInline, KindLiteral:
		if strings.TrimSpace(rest) == "" {
			return "", nil, unresolved("secret " + scheme + " value is empty")
		}
		return scheme, []byte(rest), nil
	default:
		return "", nil, unresolved("secret reference scheme is not supported")
	}
}

// Validate reports whether ref is a well-formed, resolvable secret reference.
// It never returns the secret value.
func Validate(ref string) error {
	_, _, err := Parse(ref)
	return err
}

func unresolved(msg string) *ports.Error {
	return &ports.Error{Code: "secret_unresolved", Message: msg, HTTPStatus: 422}
}
