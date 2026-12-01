package objectstore

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"sync"
	"time"

	"acpprod/internal/ports"
)

// DefaultMaxBytes caps a single object at 64 MiB (object-store.md §3).
const DefaultMaxBytes int64 = 64 << 20

type storedMeta struct {
	ContentType string    `json:"content_type"`
	Size        int64     `json:"size"`
	SHA256      string    `json:"sha256"`
	CreatedAt   time.Time `json:"created_at"`
}

// LocalStore is the v1 content-addressed object store backed by a local
// directory. Objects are addressed by sha256, so identical content dedupes to
// one blob and concurrent puts converge (OS2/OS5).
type LocalStore struct {
	root     string
	maxBytes int64
	now      func() time.Time

	mu sync.Mutex // serialize puts: single writer keeps temp/rename simple
}

// NewLocal opens (creating if needed) a store rooted at root.
func NewLocal(root string, maxBytes int64) (*LocalStore, error) {
	if maxBytes <= 0 {
		maxBytes = DefaultMaxBytes
	}
	for _, d := range []string{"tmp", "objects"} {
		if err := os.MkdirAll(filepath.Join(root, d), 0o755); err != nil {
			return nil, err
		}
	}
	return &LocalStore{root: root, maxBytes: maxBytes, now: time.Now}, nil
}

// Put streams r to disk, hashing as it goes. Over-limit input is rejected
// before any object is published, so no partial object exists (OS3).
func (s *LocalStore) Put(ctx context.Context, r io.Reader, meta ports.ObjectMeta) (ports.ObjectRef, error) {
	if err := ctx.Err(); err != nil {
		return ports.ObjectRef{}, err
	}
	s.mu.Lock()
	defer s.mu.Unlock()

	tmp, err := os.CreateTemp(filepath.Join(s.root, "tmp"), "put-*")
	if err != nil {
		return ports.ObjectRef{}, err
	}
	tmpName := tmp.Name()
	cleanup := func() { _ = os.Remove(tmpName) }

	h := sha256.New()
	n, err := io.Copy(io.MultiWriter(tmp, h), io.LimitReader(r, s.maxBytes+1))
	if err != nil {
		_ = tmp.Close()
		cleanup()
		return ports.ObjectRef{}, err
	}
	if n > s.maxBytes {
		_ = tmp.Close()
		cleanup()
		return ports.ObjectRef{}, &ports.Error{Code: "payload_too_large", Message: "object exceeds size limit", HTTPStatus: 413}
	}
	if err := tmp.Sync(); err != nil {
		_ = tmp.Close()
		cleanup()
		return ports.ObjectRef{}, err
	}
	if err := tmp.Close(); err != nil {
		cleanup()
		return ports.ObjectRef{}, err
	}

	sum := hex.EncodeToString(h.Sum(nil))
	ref := ports.ObjectRef{Key: "sha256:" + sum, SHA256: sum, Size: n}
	final := s.blobPath(sum)

	if _, statErr := os.Stat(final); statErr == nil {
		cleanup() // dedupe: identical content already stored
		return ref, nil
	} else if !errors.Is(statErr, os.ErrNotExist) {
		cleanup()
		return ports.ObjectRef{}, statErr
	}
	if err := os.MkdirAll(filepath.Dir(final), 0o755); err != nil {
		cleanup()
		return ports.ObjectRef{}, err
	}
	if err := os.Rename(tmpName, final); err != nil {
		cleanup()
		return ports.ObjectRef{}, err
	}

	m := storedMeta{ContentType: meta.ContentType, Size: n, SHA256: sum, CreatedAt: s.now().UTC()}
	if m.ContentType == "" {
		m.ContentType = "application/octet-stream"
	}
	raw, _ := json.Marshal(m)
	if err := os.WriteFile(s.metaPath(sum), raw, 0o644); err != nil {
		return ports.ObjectRef{}, err
	}
	return ref, nil
}

func (s *LocalStore) Get(ctx context.Context, ref ports.ObjectRef) (io.ReadCloser, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	sum := refSHA(ref)
	if !validSHA256(sum) {
		return nil, errObjectNotFound
	}
	f, err := os.Open(s.blobPath(sum))
	if errors.Is(err, os.ErrNotExist) {
		return nil, errObjectNotFound
	}
	return f, err
}

func (s *LocalStore) Stat(ctx context.Context, ref ports.ObjectRef) (ports.ObjectMeta, error) {
	if err := ctx.Err(); err != nil {
		return ports.ObjectMeta{}, err
	}
	sum := refSHA(ref)
	if !validSHA256(sum) {
		return ports.ObjectMeta{}, errObjectNotFound
	}
	fi, err := os.Stat(s.blobPath(sum))
	if errors.Is(err, os.ErrNotExist) {
		return ports.ObjectMeta{}, errObjectNotFound
	}
	if err != nil {
		return ports.ObjectMeta{}, err
	}
	out := ports.ObjectMeta{Size: fi.Size(), SHA256: sum, ContentType: "application/octet-stream"}
	if raw, err := os.ReadFile(s.metaPath(sum)); err == nil {
		var m storedMeta
		if json.Unmarshal(raw, &m) == nil {
			out.ContentType = m.ContentType
		}
	}
	return out, nil
}

func (s *LocalStore) Delete(ctx context.Context, ref ports.ObjectRef) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	sum := refSHA(ref)
	if !validSHA256(sum) {
		return errObjectNotFound
	}
	if err := os.Remove(s.blobPath(sum)); errors.Is(err, os.ErrNotExist) {
		return errObjectNotFound
	} else if err != nil {
		return err
	}
	_ = os.Remove(s.metaPath(sum))
	return nil
}

func (s *LocalStore) blobPath(sum string) string {
	return filepath.Join(s.root, "objects", sum[:2], sum)
}

func (s *LocalStore) metaPath(sum string) string {
	return filepath.Join(s.root, "objects", sum[:2], sum+".json")
}

func refSHA(ref ports.ObjectRef) string {
	if ref.SHA256 != "" {
		return ref.SHA256
	}
	if len(ref.Key) > 7 && ref.Key[:7] == "sha256:" {
		return ref.Key[7:]
	}
	return ref.Key
}

// validSHA256 reports whether s is a canonical lowercase hex sha256 digest. Path
// building slices s[:2] and joins it under the object root, so an unvalidated ref
// could traverse out of the root ("../../etc/passwd") or panic on a short value.
// Treating an invalid ref as not-found keeps object keys from escaping the store
// (D6 path traversal) without leaking existence.
func validSHA256(s string) bool {
	if len(s) != 64 {
		return false
	}
	for i := 0; i < len(s); i++ {
		c := s[i]
		if (c < '0' || c > '9') && (c < 'a' || c > 'f') {
			return false
		}
	}
	return true
}

var errObjectNotFound = &ports.Error{Code: "object_not_found", Message: "object not found", HTTPStatus: 404}
