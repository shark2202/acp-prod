package objectstore

import (
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"acpprod/internal/ports"
)

// a1Implemented 在 A1 实现后置 true。
const a1Implemented = true

func countBlobs(t *testing.T, root string) int {
	t.Helper()
	n := 0
	err := filepath.WalkDir(filepath.Join(root, "objects"), func(p string, d os.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if !d.IsDir() && !strings.HasSuffix(p, ".json") {
			n++
		}
		return nil
	})
	if err != nil {
		t.Fatalf("walk: %v", err)
	}
	return n
}

func TestAcceptance_OS2(t *testing.T) {
	const criterion = "OS2：内容寻址去重；同内容返回同一 ref。"
	if !a1Implemented {
		t.Skipf("A0-6 deferred: criterion %s", criterion)
	}

	root := t.TempDir()
	s, err := NewLocal(root, 0)
	if err != nil {
		t.Fatalf("NewLocal: %v", err)
	}
	ctx := context.Background()
	const payload = "the same transcript bytes"

	r1, err := s.Put(ctx, strings.NewReader(payload), ports.ObjectMeta{ContentType: "text/plain"})
	if err != nil {
		t.Fatalf("first put: %v", err)
	}
	r2, err := s.Put(ctx, strings.NewReader(payload), ports.ObjectMeta{ContentType: "text/plain"})
	if err != nil {
		t.Fatalf("second put: %v", err)
	}
	if r1.SHA256 == "" || r1.Key != "sha256:"+r1.SHA256 {
		t.Fatalf("ref must be content-addressed, got %+v", r1)
	}
	if r1.SHA256 != r2.SHA256 || r1.Key != r2.Key {
		t.Fatalf("identical content must dedupe to one ref: %+v vs %+v", r1, r2)
	}
	if got := countBlobs(t, root); got != 1 {
		t.Fatalf("dedupe must store one blob, stored %d", got)
	}

	rc, err := s.Get(ctx, r1)
	if err != nil {
		t.Fatalf("get: %v", err)
	}
	got, _ := io.ReadAll(rc)
	rc.Close()
	if string(got) != payload {
		t.Fatalf("roundtrip mismatch: %q", got)
	}
	meta, err := s.Stat(ctx, r1)
	if err != nil || meta.ContentType != "text/plain" || meta.Size != int64(len(payload)) {
		t.Fatalf("stat mismatch: %+v err=%v", meta, err)
	}
}

// OS3: the size cap rejects before publishing any object.
func TestSizeCap(t *testing.T) {
	root := t.TempDir()
	s, err := NewLocal(root, 4)
	if err != nil {
		t.Fatalf("NewLocal: %v", err)
	}
	_, err = s.Put(context.Background(), strings.NewReader("too large"), ports.ObjectMeta{})
	var pe *ports.Error
	if !errors.As(err, &pe) || pe.Code != "payload_too_large" || pe.HTTPStatus != 413 {
		t.Fatalf("want payload_too_large(413), got %v", err)
	}
	if got := countBlobs(t, root); got != 0 {
		t.Fatalf("oversize put must not write a blob, found %d", got)
	}
}
