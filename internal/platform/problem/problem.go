// Package problem maps stable port error codes to RFC 9457 problem documents.
// The mapping mirrors contracts/error-catalog.md and port-contracts.md §4.
package problem

import (
	"encoding/json"
	"errors"
	"net/http"

	"acpprod/internal/ports"
)

// Problem is an RFC 9457 "problem details" object.
type Problem struct {
	Type     string   `json:"type"`
	Title    string   `json:"title"`
	Status   int      `json:"status"`
	Detail   string   `json:"detail,omitempty"`
	Instance string   `json:"instance,omitempty"`
	Code     string   `json:"code,omitempty"`
	Pointers []string `json:"pointers,omitempty"`
}

// statusByCode is the single source of code→HTTP status for stable codes.
var statusByCode = map[string]int{
	"not_found":             http.StatusNotFound,
	"conflict":              http.StatusConflict,
	"validation_failed":     http.StatusUnprocessableEntity,
	"precondition_failed":   http.StatusPreconditionFailed,
	"service_unavailable":   http.StatusServiceUnavailable,
	"unauthorized":          http.StatusUnauthorized,
	"forbidden":             http.StatusForbidden,
	"rate_limited":          http.StatusTooManyRequests,
	"queue_full":            http.StatusTooManyRequests,
	"idempotency_conflict":  http.StatusConflict,
	"config_conflict":       http.StatusConflict,
	"config_invalid":        http.StatusUnprocessableEntity,
	"secret_unresolved":     http.StatusUnprocessableEntity,
	"insufficient_scope":    http.StatusForbidden,
	"session_not_resumable": http.StatusConflict,
}

// FromError builds a Problem from an error carrying a ports.Error in its chain.
func FromError(err error) Problem {
	var pe *ports.Error
	if errors.As(err, &pe) {
		status := pe.HTTPStatus
		if s, ok := statusByCode[pe.Code]; ok {
			status = s
		}
		if status == 0 {
			status = http.StatusInternalServerError
		}
		return Problem{
			Type:     "about:blank",
			Title:    pe.Code,
			Status:   status,
			Detail:   pe.Message,
			Code:     pe.Code,
			Pointers: pe.Pointers,
		}
	}
	return Problem{
		Type:   "about:blank",
		Title:  "internal_error",
		Status: http.StatusInternalServerError,
		Code:   "internal_error",
	}
}

// Write serializes a Problem as application/problem+json.
func (p Problem) Write(w http.ResponseWriter, requestID string) error {
	p.Instance = requestID
	w.Header().Set("Content-Type", "application/problem+json")
	w.WriteHeader(p.Status)
	return json.NewEncoder(w).Encode(p)
}
