package config

import (
	"context"
	"errors"
	"strings"
	"testing"
	"testing/fstest"

	"acpprod/internal/ports"
)

// a1Implemented 在 A1 实现后置 true。
const a1Implemented = true

// mapFS builds a read-only in-memory config media. The provider takes an fs.FS,
// so tests never touch the real filesystem.
func mapFS(files map[string]string) fstest.MapFS {
	m := make(fstest.MapFS, len(files))
	for name, body := range files {
		m[name] = &fstest.MapFile{Data: []byte(body)}
	}
	return m
}

// writableMapFS is MapFS plus the writeback hook the provider requires for
// Publish. It models the os-backed adapter the assembly layer would inject.
type writableMapFS struct{ fstest.MapFS }

func newWritableMapFS() writableMapFS { return writableMapFS{fstest.MapFS{}} }

func (m writableMapFS) WriteFileAtomic(name string, data []byte) error {
	m.MapFS[name] = &fstest.MapFile{Data: data}
	return nil
}

func (m writableMapFS) Remove(name string) error {
	delete(m.MapFS, name)
	return nil
}

func TestAcceptance_C2(t *testing.T) {
	const criterion = "C2（FR-CFG2）：引用缺失 → 整份 apply 失败并返回 JSON Pointer（如 `/items/0/spec/session`），不落任何部分变更。"
	if !a1Implemented {
		t.Skipf("A0-6 deferred: criterion %s", criterion)
	}

	// 0.json sorts first and dangles; 1.json is a valid session.
	fsys := mapFS(map[string]string{
		"0.json": `{"kind":"trigger","key":"t1","spec":{"session":"missing"}}`,
		"1.json": `{"kind":"session","key":"s1","spec":{}}`,
	})

	store := &fakeStore{}
	rec := NewReconciler(NewFileProvider(fsys), NewSchemaRegistry(), store)

	_, err := rec.Apply(context.Background())
	var pe *ports.Error
	if !errors.As(err, &pe) || pe.Code != "config_invalid" || pe.HTTPStatus != 422 {
		t.Fatalf("want config_invalid(422), got %v", err)
	}
	if len(pe.Pointers) != 1 || pe.Pointers[0] != "/items/0/spec/session" {
		t.Fatalf("want pointer /items/0/spec/session, got %v", pe.Pointers)
	}
	if store.txCalls != 0 || store.puts != 0 {
		t.Fatalf("failed apply must write nothing: txCalls=%d puts=%d", store.txCalls, store.puts)
	}
}

// A valid snapshot commits all resources in one transaction.
func TestApplyAllOrNothing(t *testing.T) {
	fsys := mapFS(map[string]string{
		"1.json": `{"kind":"session","key":"s1","spec":{}}`,
		"0.json": `{"kind":"trigger","key":"t1","spec":{"session":"s1"}}`,
	})

	store := &fakeStore{}
	rec := NewReconciler(NewFileProvider(fsys), NewSchemaRegistry(), store)
	gen, err := rec.Apply(context.Background())
	if err != nil {
		t.Fatalf("apply: %v", err)
	}
	if gen != 1 {
		t.Fatalf("generation=%d want 1", gen)
	}
	if store.txCalls != 1 || store.puts != 2 {
		t.Fatalf("want one tx with two puts, got tx=%d puts=%d", store.txCalls, store.puts)
	}
}

// FileProvider roundtrip: Publish -> Load reflects content and bumps generation.
func TestFileProviderRoundtrip(t *testing.T) {
	p := NewFileProvider(newWritableMapFS())
	ctx := context.Background()
	if err := p.Publish(ctx, ports.Snapshot{Files: map[string][]byte{"a/1.json": []byte(`{"kind":"session","key":"s1"}`)}}); err != nil {
		t.Fatalf("publish: %v", err)
	}
	snap, err := p.Load(ctx)
	if err != nil {
		t.Fatalf("load: %v", err)
	}
	if snap.Generation != 1 || len(snap.Files) != 1 || snap.Hash == "" {
		t.Fatalf("unexpected snapshot: gen=%d files=%d hash=%q", snap.Generation, len(snap.Files), snap.Hash)
	}
	if !strings.Contains(string(snap.Files["a/1.json"]), "s1") {
		t.Fatalf("file content not round-tripped: %s", snap.Files["a/1.json"])
	}
}

// The provider advertises Watch when a media is present and returns a live
// channel that closes on context cancellation.
func TestFileProviderWatchEnabled(t *testing.T) {
	p := NewFileProvider(mapFS(nil))
	if caps := p.Capabilities(); !caps.Watch {
		t.Fatalf("provider with a media must advertise Watch: %+v", caps)
	}
	ctx, cancel := context.WithCancel(context.Background())
	ch, err := p.Watch(ctx)
	if err != nil || ch == nil {
		t.Fatalf("Watch must return a live channel; got %v,%v", ch, err)
	}
	cancel()
	if _, ok := <-ch; ok {
		t.Fatal("watcher channel must close on context cancellation")
	}
}

// DisableWatch keeps explicit-apply-only semantics even with a media present.
func TestFileProviderWatchDisabled(t *testing.T) {
	p := NewFileProviderWithOptions(mapFS(nil), FileProviderOptions{DisableWatch: true})
	if caps := p.Capabilities(); caps.Watch {
		t.Fatalf("disabled watcher must not advertise Watch: %+v", caps)
	}
	ch, err := p.Watch(context.Background())
	if err != nil || ch != nil {
		t.Fatalf("Watch must be nil,nil when disabled; got %v,%v", ch, err)
	}
	// No media is never watchable either.
	if caps := NewFileProvider(nil).Capabilities(); caps.Watch {
		t.Fatalf("provider without media advertised Watch: %+v", caps)
	}
}

// An empty media loads as an empty snapshot; the root-only walk must not error.
func TestFileProviderEmptyFS(t *testing.T) {
	snap, err := NewFileProvider(mapFS(nil)).Load(context.Background())
	if err != nil {
		t.Fatalf("load: %v", err)
	}
	if len(snap.Files) != 0 || snap.Generation != 0 {
		t.Fatalf("want empty snapshot at gen 0, got files=%d gen=%d", len(snap.Files), snap.Generation)
	}
	if snap.Hash == "" {
		t.Fatal("hash of empty snapshot must still be set")
	}
}

type fakeStore struct {
	txCalls int
	puts    int
}

func (f *fakeStore) Get(context.Context, ports.ResourceRef) (ports.Resource, error) {
	return ports.Resource{}, ports.ErrNotFound
}
func (f *fakeStore) Put(context.Context, ports.Resource, uint64) (uint64, error) {
	f.puts++
	return 1, nil
}
func (f *fakeStore) Delete(context.Context, ports.ResourceRef) error { return nil }
func (f *fakeStore) List(context.Context, ports.ResourceRef, string, int) ([]ports.Resource, string, error) {
	return nil, "", nil
}
func (f *fakeStore) Tx(ctx context.Context, fn func(ports.Tx) error) error {
	f.txCalls++
	return fn(&fakeTx{f: f})
}

type fakeTx struct{ f *fakeStore }

func (t *fakeTx) Get(context.Context, ports.ResourceRef) (ports.Resource, error) {
	return ports.Resource{}, ports.ErrNotFound
}
func (t *fakeTx) Put(context.Context, ports.Resource, uint64) (uint64, error) {
	t.f.puts++
	return 1, nil
}
func (t *fakeTx) AppendEvent(context.Context, ports.Event) (uint64, error) { return 1, nil }
func (t *fakeTx) EnqueueOutbox(context.Context, ports.Delivery) error      { return nil }
func (t *fakeTx) AppendAudit(context.Context, ports.AuditRecord) error     { return nil }
