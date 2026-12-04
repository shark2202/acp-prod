package config

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"testing"

	"acpprod/internal/ports"
)

// recorder captures the conflict the reconciler preserves on a stale CAS.
type recorder struct {
	calls int
	last  ports.ConfigConflict
}

func (r *recorder) RecordConfigConflict(_ context.Context, c ports.ConfigConflict) error {
	r.calls++
	r.last = c
	return nil
}

// casStore simulates a writer that commits between the reconciler's
// expectedGeneration read and its Put: the transaction sees generation 7, the
// Put loses, and the post-rollback read sees the winner at generation 8.
type casStore struct{}

func (casStore) Get(context.Context, ports.ResourceRef) (ports.Resource, error) {
	return ports.Resource{
		Generation: 8,
		Spec: map[string]any{
			"kind": "trigger", "key": "t1",
			"spec": map[string]any{"type": "manual", "source": "api"},
		},
	}, nil
}
func (casStore) Put(context.Context, ports.Resource, uint64) (uint64, error) {
	return 0, errors.New("not used outside Tx")
}
func (casStore) Delete(context.Context, ports.ResourceRef) error { return nil }
func (casStore) List(context.Context, ports.ResourceRef, string, int) ([]ports.Resource, string, error) {
	return nil, "", nil
}
func (casStore) Tx(ctx context.Context, fn func(ports.Tx) error) error { return fn(casTx{}) }

type casTx struct{}

func (casTx) Get(_ context.Context, ref ports.ResourceRef) (ports.Resource, error) {
	return ports.Resource{
		Ref: ref, Generation: 7,
		Spec: map[string]any{"kind": "trigger", "key": "t1", "spec": map[string]any{"type": "manual"}},
	}, nil
}
func (casTx) Put(context.Context, ports.Resource, uint64) (uint64, error) {
	return 0, ports.ErrPrecondition
}
func (casTx) AppendEvent(context.Context, ports.Event) (uint64, error) { return 1, nil }
func (casTx) EnqueueOutbox(context.Context, ports.Delivery) error      { return nil }
func (casTx) AppendAudit(context.Context, ports.AuditRecord) error     { return nil }

// okStore accepts every Put and reports no prior resource.
type okStore struct{}

func (okStore) Get(context.Context, ports.ResourceRef) (ports.Resource, error) {
	return ports.Resource{}, ports.ErrNotFound
}
func (okStore) Put(context.Context, ports.Resource, uint64) (uint64, error) { return 1, nil }
func (okStore) Delete(context.Context, ports.ResourceRef) error             { return nil }
func (okStore) List(context.Context, ports.ResourceRef, string, int) ([]ports.Resource, string, error) {
	return nil, "", nil
}
func (okStore) Tx(ctx context.Context, fn func(ports.Tx) error) error { return fn(okTx{}) }

type okTx struct{}

func (okTx) Get(context.Context, ports.ResourceRef) (ports.Resource, error) {
	return ports.Resource{}, ports.ErrNotFound
}
func (okTx) Put(context.Context, ports.Resource, uint64) (uint64, error) { return 1, nil }
func (okTx) AppendEvent(context.Context, ports.Event) (uint64, error)    { return 1, nil }
func (okTx) EnqueueOutbox(context.Context, ports.Delivery) error         { return nil }
func (okTx) AppendAudit(context.Context, ports.AuditRecord) error        { return nil }

func conflictFixture() map[string]string {
	return map[string]string{
		"triggers.json": `{"version":1,"items":[{"key":"t1","spec":{"type":"manual"}}]}`,
	}
}

// A stale file-side CAS must return config_conflict(409) and preserve the
// losing file snapshot beside the winning committed generation.
func TestReconcilerConflictPreservesBothVersions(t *testing.T) {
	files := conflictFixture()
	rec := &recorder{}
	r := NewReconciler(NewFileProvider(mapFS(files)), NewSchemaRegistry(), casStore{})
	r.SetConflictRecorder(rec)

	_, err := r.Apply(context.Background())

	var pe *ports.Error
	if !errors.As(err, &pe) || pe.Code != "config_conflict" || pe.HTTPStatus != 409 {
		t.Fatalf("want config_conflict(409), got %v", err)
	}
	if rec.calls != 1 {
		t.Fatalf("conflict recorder calls=%d want 1", rec.calls)
	}
	c := rec.last
	if c.Key != "t1" || c.Kind != "trigger" || c.FilePath != "triggers.json" {
		t.Fatalf("conflict identity=%+v", c)
	}
	sum := sha256.Sum256([]byte(files["triggers.json"]))
	if c.FileHash != hex.EncodeToString(sum[:]) {
		t.Fatalf("file hash=%q want sha256 of losing file", c.FileHash)
	}
	if c.ExpectedGeneration != 7 || c.CurrentGeneration != 8 {
		t.Fatalf("generations expected/current=%d/%d want 7/8", c.ExpectedGeneration, c.CurrentGeneration)
	}
	if got := string(c.LosingFiles["triggers.json"]); got != files["triggers.json"] {
		t.Fatalf("losing document=%q want %q", got, files["triggers.json"])
	}
	var current map[string]any
	if err := json.Unmarshal(c.CurrentDocument, &current); err != nil {
		t.Fatalf("current document is not JSON: %v", err)
	}
	if current["key"] != "t1" {
		t.Fatalf("current document key=%v want t1", current["key"])
	}
}

// A successful apply records no conflict.
func TestReconcilerNoConflictOnCleanApply(t *testing.T) {
	rec := &recorder{}
	r := NewReconciler(NewFileProvider(mapFS(conflictFixture())), NewSchemaRegistry(), okStore{})
	r.SetConflictRecorder(rec)

	gen, err := r.Apply(context.Background())
	if err != nil {
		t.Fatalf("apply: %v", err)
	}
	if gen != 1 {
		t.Fatalf("generation=%d want 1", gen)
	}
	if rec.calls != 0 {
		t.Fatalf("clean apply recorded %d conflicts", rec.calls)
	}
}

// A non-CAS failure is not a conflict and must not be recorded as one.
func TestReconcilerGenericFailureIsNotAConflict(t *testing.T) {
	rec := &recorder{}
	r := NewReconciler(NewFileProvider(mapFS(conflictFixture())), NewSchemaRegistry(),
		&stagedStore{failAt: 1, failErr: errors.New("storage down")})
	r.SetConflictRecorder(rec)

	_, err := r.Apply(context.Background())
	if err == nil {
		t.Fatal("want storage error")
	}
	var pe *ports.Error
	if errors.As(err, &pe) && pe.Code == "config_conflict" {
		t.Fatalf("generic failure misclassified as conflict: %v", err)
	}
	if rec.calls != 0 {
		t.Fatalf("generic failure recorded %d conflicts", rec.calls)
	}
}

// The 409 remains stable when no recorder is wired (the behavior before the
// conflict store existed); it must not panic or change code.
func TestReconcilerConflictWithoutRecorder(t *testing.T) {
	r := NewReconciler(NewFileProvider(mapFS(conflictFixture())), NewSchemaRegistry(), casStore{})
	_, err := r.Apply(context.Background())
	var pe *ports.Error
	if !errors.As(err, &pe) || pe.Code != "config_conflict" || pe.HTTPStatus != 409 {
		t.Fatalf("want config_conflict(409), got %v", err)
	}
}
