package config

import (
	"context"
	"errors"
	"testing"

	"acpprod/internal/ports"
)

// C2: a dangling reference at a non-zero index must point at that item and must
// not touch the store (zero Tx calls / zero writes).
func TestC2_DanglingRefNonZeroIndex(t *testing.T) {
	fsys := mapFS(map[string]string{
		"0.json": `{"kind":"session","key":"s1","spec":{}}`,
		"1.json": `{"kind":"trigger","key":"t1","spec":{"agent":"missing"}}`,
	})

	store := &fakeStore{}
	_, err := NewReconciler(NewFileProvider(fsys), NewSchemaRegistry(), store).Apply(context.Background())

	var pe *ports.Error
	if !errors.As(err, &pe) || pe.Code != "config_invalid" || pe.HTTPStatus != 422 {
		t.Fatalf("want config_invalid(422), got %v", err)
	}
	if len(pe.Pointers) != 1 || pe.Pointers[0] != "/items/1/spec/agent" {
		t.Fatalf("want pointer /items/1/spec/agent, got %v", pe.Pointers)
	}
	if store.txCalls != 0 || store.puts != 0 {
		t.Fatalf("rejected apply must write nothing: txCalls=%d puts=%d", store.txCalls, store.puts)
	}
}

// C2: a schema error is also rejected before any transaction, with its pointer.
func TestC2_SchemaErrorZeroWrites(t *testing.T) {
	fsys := mapFS(map[string]string{
		"0.json": `{"kind":"session","spec":{}}`, // missing key
	})

	store := &fakeStore{}
	_, err := NewReconciler(NewFileProvider(fsys), NewSchemaRegistry(), store).Apply(context.Background())

	var pe *ports.Error
	if !errors.As(err, &pe) || pe.Code != "config_invalid" {
		t.Fatalf("want config_invalid, got %v", err)
	}
	if len(pe.Pointers) != 1 || pe.Pointers[0] != "/items/0/key" {
		t.Fatalf("want pointer /items/0/key, got %v", pe.Pointers)
	}
	if store.txCalls != 0 || store.puts != 0 {
		t.Fatalf("rejected apply must write nothing: txCalls=%d puts=%d", store.txCalls, store.puts)
	}
}

// Validate reports a rejection that matches ports.ErrRejected and exposes the
// JSON Pointer on the returned Document.
func TestSchemaValidateRejectedPointer(t *testing.T) {
	doc, err := NewSchemaRegistry().Validate(context.Background(), "", []byte(`{"kind":"session"}`))
	if !errors.Is(err, ports.ErrRejected) {
		t.Fatalf("want error matching ports.ErrRejected, got %v", err)
	}
	if len(doc.Pointers) != 1 || doc.Pointers[0] != "/key" {
		t.Fatalf("want Document.Pointers [/key], got %v", doc.Pointers)
	}
}

// C2/C4: a failure inside the transaction commits nothing (no partial commit).
func TestC2_NoPartialCommitOnTxFailure(t *testing.T) {
	fsys := mapFS(map[string]string{
		"0.json": `{"kind":"session","key":"s1","spec":{}}`,
		"1.json": `{"kind":"trigger","key":"t1","spec":{"session":"s1"}}`,
	})

	store := &stagedStore{failAt: 2}
	if _, err := NewReconciler(NewFileProvider(fsys), NewSchemaRegistry(), store).Apply(context.Background()); err == nil {
		t.Fatal("want error when a Put fails mid-transaction")
	}
	if store.committed != 0 {
		t.Fatalf("partial commit: committed=%d want 0", store.committed)
	}
}

// Validate enforces strict JSON: one object, typed kind/key, object spec. Every
// rejection matches ports.ErrRejected and carries the failing pointer when set.
func TestSchemaStrictJSONAndTypes(t *testing.T) {
	cases := []struct{ name, raw, pointer string }{
		{"trailing garbage", `{"kind":"session","key":"s1"} {}`, ""},
		{"non-object root", `[]`, ""},
		{"spec not object", `{"kind":"session","key":"s1","spec":42}`, "/spec"},
		{"kind not string", `{"kind":42,"key":"s1"}`, "/kind"},
	}
	for _, c := range cases {
		_, err := NewSchemaRegistry().Validate(context.Background(), "", []byte(c.raw))
		if !errors.Is(err, ports.ErrRejected) {
			t.Fatalf("%s: want ErrRejected, got %v", c.name, err)
		}
		var pe *ports.Error
		_ = errors.As(err, &pe)
		if c.pointer == "" {
			continue
		}
		if len(pe.Pointers) != 1 || pe.Pointers[0] != c.pointer {
			t.Fatalf("%s: want pointer %q, got %v", c.name, c.pointer, pe.Pointers)
		}
	}
}

// A read-only FS must not advertise Writeback, and Publish reports unsupported.
func TestReadOnlyFSPublishUnsupported(t *testing.T) {
	p := NewFileProvider(mapFS(nil))
	if p.Capabilities().Writeback {
		t.Fatal("read-only FS must not advertise Writeback")
	}
	if err := p.Publish(context.Background(), ports.Snapshot{}); !errors.Is(err, ports.ErrUnsupported) {
		t.Fatalf("want ErrUnsupported, got %v", err)
	}
}

// A stale CAS (ErrPrecondition from Put) maps to config_conflict(409) and the
// transaction commits nothing.
func TestCASConflict409(t *testing.T) {
	fsys := mapFS(map[string]string{
		"0.json": `{"kind":"session","key":"s1","spec":{}}`,
		"1.json": `{"kind":"trigger","key":"t1","spec":{"session":"s1"}}`,
	})

	store := &stagedStore{failAt: 2, failErr: ports.ErrPrecondition}
	_, err := NewReconciler(NewFileProvider(fsys), NewSchemaRegistry(), store).Apply(context.Background())

	var pe *ports.Error
	if !errors.As(err, &pe) || pe.Code != "config_conflict" || pe.HTTPStatus != 409 {
		t.Fatalf("want config_conflict(409), got %v", err)
	}
	if store.committed != 0 {
		t.Fatalf("conflict must not commit: committed=%d want 0", store.committed)
	}
}

// PASS: FileProvider Load/Export/Publish roundtrip preserves every document.
func TestFileProviderExportRoundtrip(t *testing.T) {
	ctx := context.Background()
	files := map[string][]byte{
		"a/1.json": []byte(`{"kind":"session","key":"s1"}`),
		"b/2.json": []byte(`{"kind":"trigger","key":"t1","spec":{"session":"s1"}}`),
	}

	src := NewFileProvider(newWritableMapFS())
	if err := src.Publish(ctx, ports.Snapshot{Files: files}); err != nil {
		t.Fatalf("publish: %v", err)
	}
	bundle, err := src.Export(ctx, ports.ExportOptions{})
	if err != nil {
		t.Fatalf("export: %v", err)
	}
	assertFiles(t, "export", bundle.Documents, files)

	dst := NewFileProvider(newWritableMapFS())
	if err := dst.Publish(ctx, ports.Snapshot{Files: bundle.Documents}); err != nil {
		t.Fatalf("publish export: %v", err)
	}
	loaded, err := dst.Load(ctx)
	if err != nil {
		t.Fatalf("load: %v", err)
	}
	assertFiles(t, "reloaded", loaded.Files, files)

	srcSnap, err := src.Load(ctx)
	if err != nil {
		t.Fatalf("load src: %v", err)
	}
	if srcSnap.Hash != loaded.Hash {
		t.Fatalf("hash divergence after roundtrip: %q vs %q", srcSnap.Hash, loaded.Hash)
	}
}

func assertFiles(t *testing.T, label string, got, want map[string][]byte) {
	t.Helper()
	if len(got) != len(want) {
		t.Fatalf("%s: %d files, want %d (%v)", label, len(got), len(want), keys(want))
	}
	for k, w := range want {
		g, ok := got[k]
		if !ok {
			t.Fatalf("%s: missing %s", label, k)
		}
		if string(g) != string(w) {
			t.Fatalf("%s: %s content=%q want %q", label, k, g, w)
		}
	}
}

func keys(m map[string][]byte) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	return out
}

// stagedStore commits only when the transaction function succeeds; a mid-tx
// error therefore leaves zero committed resources.
type stagedStore struct {
	failAt    int // 1-based Put to fail; 0 = never
	failErr   error
	puts      int
	committed int
}

func (s *stagedStore) Get(context.Context, ports.ResourceRef) (ports.Resource, error) {
	return ports.Resource{}, ports.ErrNotFound
}
func (s *stagedStore) Put(context.Context, ports.Resource, uint64) (uint64, error) {
	return 0, errors.New("not used outside Tx")
}
func (s *stagedStore) Delete(context.Context, ports.ResourceRef) error { return nil }
func (s *stagedStore) List(context.Context, ports.ResourceRef, string, int) ([]ports.Resource, string, error) {
	return nil, "", nil
}
func (s *stagedStore) Tx(ctx context.Context, fn func(ports.Tx) error) error {
	tx := &stagedTx{s: s}
	if err := fn(tx); err != nil {
		return err
	}
	s.committed += tx.staged
	return nil
}

type stagedTx struct {
	s      *stagedStore
	staged int
}

func (t *stagedTx) Get(context.Context, ports.ResourceRef) (ports.Resource, error) {
	return ports.Resource{}, ports.ErrNotFound
}
func (t *stagedTx) Put(context.Context, ports.Resource, uint64) (uint64, error) {
	t.s.puts++
	if t.s.failAt > 0 && t.s.puts == t.s.failAt {
		if t.s.failErr != nil {
			return 0, t.s.failErr
		}
		return 0, errors.New("put failed")
	}
	t.staged++
	return 1, nil
}
func (t *stagedTx) AppendEvent(context.Context, ports.Event) (uint64, error) { return 1, nil }
func (t *stagedTx) EnqueueOutbox(context.Context, ports.Delivery) error      { return nil }
func (t *stagedTx) AppendAudit(context.Context, ports.AuditRecord) error     { return nil }
