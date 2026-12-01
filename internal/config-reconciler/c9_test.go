package config

import (
	"context"
	"errors"
	"testing"

	"acpprod/internal/ports"
)

// C9: config migration is one-directional Export -> apply, never a dual-write.
// file -> db and db -> file both round-trip, and a stale CAS is rejected.
func TestAcceptance_C9_ConfigMigrationNoDualWrite(t *testing.T) {
	ctx := context.Background()

	fileSrc := writableMapFS{mapFS(map[string]string{
		"triggers.json": `{"items":[]}`,
		"senders.json":  `{"items":[]}`,
	})}
	fp := NewFileProvider(fileSrc)

	mem := NewMemDocStore()
	dbp := NewDBProvider(mem)

	// file -> db: the target receives every document; the source is untouched.
	if err := MigrateConfig(ctx, fp, dbp); err != nil {
		t.Fatalf("file->db migrate: %v", err)
	}
	got, err := dbp.Load(ctx)
	if err != nil {
		t.Fatalf("db load: %v", err)
	}
	if string(got.Files["triggers.json"]) != `{"items":[]}` || string(got.Files["senders.json"]) != `{"items":[]}` {
		t.Fatalf("db did not receive the bundle: %v", got.Files)
	}
	if got.Generation != 1 {
		t.Fatalf("first apply generation=%d want 1", got.Generation)
	}

	// A stale CAS baseline is rejected rather than overwriting.
	if err := dbp.Publish(ctx, ports.Snapshot{Generation: 0, Files: map[string][]byte{"x.json": []byte(`{}`)}}); !errors.Is(err, ports.ErrConflict) {
		t.Fatalf("stale publish want ErrConflict, got %v", err)
	}

	// db -> file (rollback direction): a different file media receives the db
	// bundle. Only the target changes.
	fileDst := newWritableMapFS()
	fp2 := NewFileProvider(fileDst)
	if err := MigrateConfig(ctx, dbp, fp2); err != nil {
		t.Fatalf("db->file migrate: %v", err)
	}
	back, err := fp2.Load(ctx)
	if err != nil {
		t.Fatalf("file load: %v", err)
	}
	if string(back.Files["triggers.json"]) != `{"items":[]}` {
		t.Fatalf("rollback file missing document: %v", back.Files)
	}

	// Capabilities advertise CAS/writeback, and the provider is not watched.
	caps := dbp.Capabilities()
	if !caps.Writeback || !caps.CAS || caps.Watch {
		t.Fatalf("unexpected db capabilities: %+v", caps)
	}
	if ch, err := dbp.Watch(ctx); err != nil || ch != nil {
		t.Fatalf("db Watch = (%v,%v), want (nil,nil)", ch, err)
	}
}
