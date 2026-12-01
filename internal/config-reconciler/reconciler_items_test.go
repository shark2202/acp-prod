package config

import (
	"context"
	"errors"
	"testing"

	"acpprod/internal/ports"
)

// applyFiles runs one Apply over an in-memory config tree and returns the store
// so callers can assert write counts.
func applyFiles(files map[string]string) (*fakeStore, error) {
	store := &fakeStore{}
	_, err := NewReconciler(NewFileProvider(mapFS(files)), NewSchemaRegistry(), store).Apply(context.Background())
	return store, err
}

func mustConfigInvalid(t *testing.T, err error) *ports.Error {
	t.Helper()
	var pe *ports.Error
	if !errors.As(err, &pe) || pe.Code != "config_invalid" || pe.HTTPStatus != 422 {
		t.Fatalf("want config_invalid(422), got %v", err)
	}
	return pe
}

func assertNoWrites(t *testing.T, store *fakeStore) {
	t.Helper()
	if store.txCalls != 0 || store.puts != 0 {
		t.Fatalf("rejected apply must write nothing: txCalls=%d puts=%d", store.txCalls, store.puts)
	}
}

// ItemsFile envelopes (agents.json/sessions.json) expand to one document per
// item and commit them all in a single transaction.
func TestC2_ItemsFileAppliesAllItems(t *testing.T) {
	store, err := applyFiles(map[string]string{
		"agents.json": `{"version":1,"items":[
			{"key":"a1","spec":{"adapter":"acp","argv":["agent"]}},
			{"key":"a2","name":"Second","labels":{"tier":"prod"},"spec":{"adapter":"acp","argv":["agent2"]}}
		]}`,
		"sessions.json": `{"version":1,"items":[
			{"key":"s1","spec":{"agent":"a1"}},
			{"key":"s2","spec":{"agent":"a2"}}
		]}`,
	})
	if err != nil {
		t.Fatalf("apply: %v", err)
	}
	if store.txCalls != 1 || store.puts != 4 {
		t.Fatalf("want one tx with 4 puts, got txCalls=%d puts=%d", store.txCalls, store.puts)
	}
}

// A dangling reference inside an ItemsFile points at the in-file item index
// (/items/1), not the file's position in the snapshot, and commits nothing.
func TestC2_ItemsFileDanglingRefPointer(t *testing.T) {
	store, err := applyFiles(map[string]string{
		"agents.json": `{"version":1,"items":[{"key":"a1","spec":{"adapter":"acp","argv":["agent"]}}]}`,
		"sessions.json": `{"version":1,"items":[
			{"key":"s1","spec":{"agent":"a1"}},
			{"key":"s2","spec":{"agent":"missing"}}
		]}`,
	})
	pe := mustConfigInvalid(t, err)
	if len(pe.Pointers) != 1 || pe.Pointers[0] != "/items/1/spec/agent" {
		t.Fatalf("want pointer /items/1/spec/agent, got %v", pe.Pointers)
	}
	assertNoWrites(t, store)
}

// A missing key in a later item points at that item and commits nothing.
func TestC2_ItemsFileMissingKeyPointer(t *testing.T) {
	store, err := applyFiles(map[string]string{
		"agents.json": `{"version":1,"items":[
			{"key":"a1","spec":{"adapter":"acp","argv":["agent"]}},
			{"spec":{"adapter":"acp","argv":["x"]}}
		]}`,
	})
	pe := mustConfigInvalid(t, err)
	if len(pe.Pointers) != 1 || pe.Pointers[0] != "/items/1/key" {
		t.Fatalf("want pointer /items/1/key, got %v", pe.Pointers)
	}
	assertNoWrites(t, store)
}

// A non-object spec is rejected at the item's spec pointer, before any write.
func TestC2_ItemsFileSpecNotObject(t *testing.T) {
	store, err := applyFiles(map[string]string{
		"sessions.json": `{"version":1,"items":[{"key":"s1","spec":42}]}`,
	})
	pe := mustConfigInvalid(t, err)
	if len(pe.Pointers) != 1 || pe.Pointers[0] != "/items/0/spec" {
		t.Fatalf("want pointer /items/0/spec, got %v", pe.Pointers)
	}
	assertNoWrites(t, store)
}

// The envelope version must be the constant 1.
func TestC2_ItemsFileBadVersion(t *testing.T) {
	store, err := applyFiles(map[string]string{
		"agents.json": `{"version":2,"items":[]}`,
	})
	pe := mustConfigInvalid(t, err)
	if len(pe.Pointers) != 1 || pe.Pointers[0] != "/version" {
		t.Fatalf("want pointer /version, got %v", pe.Pointers)
	}
	assertNoWrites(t, store)
}

// All-or-nothing: a broken snapshot commits nothing, a good one commits every
// item, and re-applying the same snapshot is stable (roundtrip).
func TestC2_ItemsFileAllOrNothingRoundtrip(t *testing.T) {
	good := map[string]string{
		"agents.json":   `{"version":1,"items":[{"key":"a1","spec":{"adapter":"acp","argv":["agent"]}}]}`,
		"sessions.json": `{"version":1,"items":[{"key":"s1","spec":{"agent":"a1"}}]}`,
	}
	broken := map[string]string{
		"agents.json":   good["agents.json"],
		"sessions.json": `{"version":1,"items":[{"key":"s1","spec":{"agent":"ghost"}}]}`,
	}

	if store, err := applyFiles(broken); err == nil {
		t.Fatalf("broken snapshot must be rejected")
	} else {
		assertNoWrites(t, store)
	}

	store := &fakeStore{}
	rc := NewReconciler(NewFileProvider(mapFS(good)), NewSchemaRegistry(), store)
	if _, err := rc.Apply(context.Background()); err != nil {
		t.Fatalf("first apply: %v", err)
	}
	if store.puts != 2 || store.txCalls != 1 {
		t.Fatalf("first apply: want 2 puts in 1 tx, got puts=%d txCalls=%d", store.puts, store.txCalls)
	}
	if _, err := rc.Apply(context.Background()); err != nil {
		t.Fatalf("re-apply: %v", err)
	}
	if store.puts != 4 || store.txCalls != 2 {
		t.Fatalf("re-apply must be stable: want 4 puts in 2 tx, got puts=%d txCalls=%d", store.puts, store.txCalls)
	}
}
