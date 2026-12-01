package ports

import (
	"errors"
	"testing"
)

// P2 (port-contracts.md §5): sentinel errors must be identifiable via errors.Is,
// including through wrapping, so access surfaces can map them to status codes.
func TestSentinelErrorsIs(t *testing.T) {
	if !errors.Is(ErrNotFound, ErrNotFound) {
		t.Fatal("ErrNotFound must match itself")
	}
	wrapped := errors.Join(errors.New("ctx"), ErrConflict)
	if !errors.Is(wrapped, ErrConflict) {
		t.Fatal("ErrConflict must be matchable through wrapping")
	}
	if errors.Is(ErrConflict, ErrNotFound) {
		t.Fatal("distinct codes must not match")
	}
	if ErrRejected.Code != "validation_failed" || ErrRejected.HTTPStatus != 422 {
		t.Fatalf("ErrRejected wrong: %+v", ErrRejected)
	}
}

// A0-2: the ports package must not import os/database/sql/fsnotify.
// This is enforced by scripts/check_deps.sh; here we assert the error type
// stringifies without fmt (which would pull os).
func TestErrorStringNoFmt(t *testing.T) {
	e := New("conflict", "boom")
	if got := e.Error(); got != "conflict: boom" {
		t.Fatalf("got %q", got)
	}
	if got := (&Error{Code: "x"}).Error(); got != "x" {
		t.Fatalf("got %q", got)
	}
}
