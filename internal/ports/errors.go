// Package ports defines the only cross-module coupling surface for ACP Prod.
//
// It contains interfaces and contract types only (architecture/port-contracts.md).
// It must never import os, database/sql or fsnotify — see A0-2 in
// architecture/implementation-plan.md and layering-and-modules.md §2.
package ports

// Error is the stable, code-bearing error carried across ports.
//
// The Error() method deliberately avoids fmt (which transitively imports os)
// so that `go list -deps ./internal/ports` stays free of os. Codes map to
// contracts/error-catalog.md; access nets translate Code to HTTP/JSON-RPC.
type Error struct {
	Code       string
	Message    string
	HTTPStatus int
	Pointers   []string
}

// Error implements the error interface without importing fmt.
func (e *Error) Error() string {
	if e.Message == "" {
		return e.Code
	}
	return e.Code + ": " + e.Message
}

// Is lets errors.Is match on stable code rather than pointer identity, so a
// wrapped or reconstructed error still satisfies errors.Is(err, ErrConflict).
func (e *Error) Is(target error) bool {
	t, ok := target.(*Error)
	return ok && t.Code == e.Code
}

// New builds a code-bearing error. HTTPStatus defaults to 0 (transport-agnostic).
func New(code, message string) *Error {
	return &Error{Code: code, Message: message}
}

// Stable sentinel errors used by ports. Access surfaces map these to status
// codes; see port-contracts.md §4 and contracts/error-catalog.md.
var (
	ErrNotFound     = &Error{Code: "not_found", HTTPStatus: 404}
	ErrConflict     = &Error{Code: "conflict", HTTPStatus: 409}
	ErrRejected     = &Error{Code: "validation_failed", HTTPStatus: 422}
	ErrPrecondition = &Error{Code: "precondition_failed", HTTPStatus: 412}
	ErrUnsupported  = &Error{Code: "service_unavailable", HTTPStatus: 501}
	ErrUnauthorized = &Error{Code: "unauthorized", HTTPStatus: 401}
	ErrForbidden    = &Error{Code: "forbidden", HTTPStatus: 403}
	ErrRateLimited  = &Error{Code: "rate_limited", HTTPStatus: 429}
)
