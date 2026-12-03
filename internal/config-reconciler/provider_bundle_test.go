package config

import (
	"context"
	"errors"
	"strings"
	"testing"
	"testing/fstest"
)

// faultBundleFS is a writable in-memory media that can fail a chosen write or
// removal so bundle compensation is exercised for real.
type faultBundleFS struct {
	fstest.MapFS
	failOnWrite  int
	writes       int
	failOnRemove int
	removes      int
}

func (f *faultBundleFS) WriteFileAtomic(name string, data []byte) error {
	f.writes++
	if f.failOnWrite > 0 && f.writes == f.failOnWrite {
		return errors.New("injected write failure")
	}
	f.MapFS[name] = &fstest.MapFile{Data: append([]byte(nil), data...)}
	return nil
}

func (f *faultBundleFS) Remove(name string) error {
	f.removes++
	if f.failOnRemove > 0 && f.removes == f.failOnRemove {
		return errors.New("injected remove failure")
	}
	delete(f.MapFS, name)
	return nil
}

func (f *faultBundleFS) body(t *testing.T, name string) string {
	t.Helper()
	mf, ok := f.MapFS[name]
	if !ok {
		t.Fatalf("document %s missing", name)
	}
	return string(mf.Data)
}

func newFaultFS(files map[string]string) *faultBundleFS {
	return &faultBundleFS{MapFS: mapFS(files)}
}

// A bundle write that fails part-way must leave every already-written document
// at its prior bytes: no half-applied candidate.
func TestWriteBundleRestoresPriorBytesOnWriteFailure(t *testing.T) {
	fsys := newFaultFS(map[string]string{"a.json": "old-a", "b.json": "old-b"})
	fsys.failOnWrite = 2
	p := NewFileProvider(fsys)

	err := p.WriteBundle(context.Background(), map[string][]byte{
		"a.json": []byte("new-a"),
		"b.json": []byte("new-b"),
	})
	if err == nil {
		t.Fatal("WriteBundle succeeded despite injected write failure")
	}
	if got := fsys.body(t, "a.json"); got != "old-a" {
		t.Fatalf("a.json=%q want restored old-a", got)
	}
	if got := fsys.body(t, "b.json"); got != "old-b" {
		t.Fatalf("b.json=%q want untouched old-b", got)
	}
	snap, lerr := p.Load(context.Background())
	if lerr != nil {
		t.Fatalf("Load: %v", lerr)
	}
	if snap.Generation != 0 {
		t.Fatalf("generation=%d want 0 after failed bundle", snap.Generation)
	}
}

// A document created by the failed bundle must be removed again, not left
// behind as a partial candidate.
func TestWriteBundleRemovesNewDocumentOnFailure(t *testing.T) {
	fsys := newFaultFS(map[string]string{"a.json": "old-a"})
	fsys.failOnWrite = 2
	p := NewFileProvider(fsys)

	err := p.WriteBundle(context.Background(), map[string][]byte{
		"a.json": []byte("new-a"),
		"b.json": []byte("new-b"),
	})
	if err == nil {
		t.Fatal("WriteBundle succeeded despite injected write failure")
	}
	if got := fsys.body(t, "a.json"); got != "old-a" {
		t.Fatalf("a.json=%q want restored old-a", got)
	}
	if _, ok := fsys.MapFS["b.json"]; ok {
		t.Fatal("new document b.json survived a failed bundle")
	}
}

// Replace semantics are exact: documents absent from the supplied set are
// removed. Generation only advances via CommitBundle.
func TestWriteBundleReplaceAndCommit(t *testing.T) {
	fsys := newFaultFS(map[string]string{"a.json": "old-a", "b.json": "old-b"})
	p := NewFileProvider(fsys)

	if err := p.WriteBundle(context.Background(), map[string][]byte{"a.json": []byte("new-a")}); err != nil {
		t.Fatalf("WriteBundle: %v", err)
	}
	if got := fsys.body(t, "a.json"); got != "new-a" {
		t.Fatalf("a.json=%q want new-a", got)
	}
	if _, ok := fsys.MapFS["b.json"]; ok {
		t.Fatal("b.json was not removed by replace semantics")
	}
	snap, err := p.Load(context.Background())
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if snap.Generation != 0 {
		t.Fatalf("generation=%d before CommitBundle want 0", snap.Generation)
	}
	p.CommitBundle()
	snap, err = p.Load(context.Background())
	if err != nil {
		t.Fatalf("Load after commit: %v", err)
	}
	if snap.Generation != 1 {
		t.Fatalf("generation=%d after CommitBundle want 1", snap.Generation)
	}

	// Re-applying the same bytes is a no-op and does not mint a generation.
	if err := p.WriteBundle(context.Background(), map[string][]byte{"a.json": []byte("new-a")}); err != nil {
		t.Fatalf("idempotent WriteBundle: %v", err)
	}
	snap, _ = p.Load(context.Background())
	if snap.Generation != 1 {
		t.Fatalf("generation=%d after idempotent bundle want 1", snap.Generation)
	}
}

// A failed removal restores the documents written earlier in the same bundle.
func TestWriteBundleRestoresOnRemoveFailure(t *testing.T) {
	fsys := newFaultFS(map[string]string{"a.json": "old-a", "b.json": "old-b"})
	fsys.failOnRemove = 1
	p := NewFileProvider(fsys)

	err := p.WriteBundle(context.Background(), map[string][]byte{"a.json": []byte("new-a")})
	if err == nil {
		t.Fatal("WriteBundle succeeded despite injected remove failure")
	}
	if got := fsys.body(t, "a.json"); got != "old-a" {
		t.Fatalf("a.json=%q want restored old-a", got)
	}
	if got := fsys.body(t, "b.json"); got != "old-b" {
		t.Fatalf("b.json=%q want restored old-b", got)
	}
}

func TestWriteBundleRejectsInvalidPaths(t *testing.T) {
	for _, name := range []string{"", "/abs.json", "../x.json", "a/../../x.json", "a//b.json", ".hidden/x.json", "x.txt"} {
		fsys := newFaultFS(nil)
		p := NewFileProvider(fsys)
		err := p.WriteBundle(context.Background(), map[string][]byte{name: []byte("{}")})
		if err == nil {
			t.Fatalf("WriteBundle accepted invalid path %q", name)
		}
		if fsys.writes != 0 {
			t.Fatalf("invalid path %q caused %d write(s)", name, fsys.writes)
		}
	}
}

// ValidateSnapshot must use the same schema/reference rules as Apply and touch
// neither the media nor the resource store.
func TestValidateSnapshotDoesNotWrite(t *testing.T) {
	fsys := newFaultFS(map[string]string{"keep.json": `{"kind":"session","key":"s1"}`})
	store := &fakeStore{}
	rec := NewReconciler(NewFileProvider(fsys), NewSchemaRegistry(), store)

	valid := map[string][]byte{
		"keep.json": []byte(`{"kind":"session","key":"s1"}`),
	}
	if err := rec.ValidateSnapshot(context.Background(), valid); err != nil {
		t.Fatalf("valid snapshot rejected: %v", err)
	}
	bad := map[string][]byte{
		"keep.json": []byte(`{"kind":"trigger","key":"t1","spec":{"session":"missing"}}`),
	}
	err := rec.ValidateSnapshot(context.Background(), bad)
	if err == nil || !strings.Contains(err.Error(), "dangling") {
		t.Fatalf("dangling reference: want error, got %v", err)
	}
	if fsys.writes != 0 || fsys.removes != 0 {
		t.Fatalf("ValidateSnapshot wrote to the media: writes=%d removes=%d", fsys.writes, fsys.removes)
	}
	if store.txCalls != 0 || store.puts != 0 {
		t.Fatalf("ValidateSnapshot used the resource store: tx=%d puts=%d", store.txCalls, store.puts)
	}
}
