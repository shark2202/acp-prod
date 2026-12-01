package objectstore_test

import (
	"context"
	"errors"
	"testing"

	objectstore "acpprod/internal/object-store"
	"acpprod/internal/ports"
)

// TestD6_ObjectRefRejectsTraversal is the D6 path-traversal regression: an object
// ref whose digest is not a canonical sha256 must be treated as not-found, never
// used to build a filesystem path. Before the guard, a ref like
// "../../../../etc/passwd" made blobPath slice sum[:2]=".." and escape the root
// (and a short ref panicked on sum[:2]). Reachable only as defense-in-depth today
// (refs are internal today), but the object store must reject it by contract.
func TestD6_ObjectRefRejectsTraversal(t *testing.T) {
	s, err := objectstore.NewLocal(t.TempDir(), 1<<20)
	if err != nil {
		t.Fatalf("NewLocal: %v", err)
	}
	ctx := context.Background()
	bad := []ports.ObjectRef{
		{SHA256: "../../../../etc/passwd"},
		{SHA256: ".."},
		{SHA256: ""},
		{Key: "sha256:../../etc/passwd"},
		{SHA256: "zzzz"},                            // short, non-hex
		{SHA256: "0123456789abcdef0123456789abcde"}, // 31 chars
	}
	for i, ref := range bad {
		if _, err := s.Get(ctx, ref); !isNotFound(err) {
			t.Fatalf("case %d Get err=%v want object_not_found", i, err)
		}
		if _, err := s.Stat(ctx, ref); !isNotFound(err) {
			t.Fatalf("case %d Stat err=%v want object_not_found", i, err)
		}
		if err := s.Delete(ctx, ref); !isNotFound(err) {
			t.Fatalf("case %d Delete err=%v want object_not_found", i, err)
		}
	}
}

func isNotFound(err error) bool {
	var pe *ports.Error
	return errors.As(err, &pe) && pe.Code == "object_not_found"
}
