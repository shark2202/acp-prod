package db

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"acpprod/internal/platform/migrate"
)

// CLI6: backup produces a consistent, integrity-clean copy; migrate is
// idempotent; Applied gates readiness on schema completeness.
func TestMaintenanceBackupCheckMigrate(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	src := filepath.Join(dir, "acp.db")

	live, err := Open(src)
	if err != nil {
		t.Fatalf("open src: %v", err)
	}
	if err := live.Migrate(ctx); err != nil {
		t.Fatalf("migrate src: %v", err)
	}
	if err := live.Close(); err != nil {
		t.Fatalf("close src: %v", err)
	}

	dst := filepath.Join(dir, "backup.db")
	if err := Backup(ctx, src, dst); err != nil {
		t.Fatalf("Backup: %v", err)
	}
	if fi, err := os.Stat(dst); err != nil || fi.Size() == 0 {
		t.Fatalf("backup file missing/empty: %v", err)
	}
	if err := IntegrityCheck(ctx, src); err != nil {
		t.Fatalf("integrity src: %v", err)
	}
	if err := IntegrityCheck(ctx, dst); err != nil {
		t.Fatalf("integrity backup: %v", err)
	}

	// Re-running migrate on an already-migrated database is a no-op.
	if err := MigratePath(ctx, src); err != nil {
		t.Fatalf("migrate (idempotent): %v", err)
	}

	// A fresh path gets the full schema; Applied flips false -> true.
	fresh := filepath.Join(dir, "fresh.db")
	pre, err := Open(fresh)
	if err != nil {
		t.Fatalf("open fresh: %v", err)
	}
	if ok, err := migrate.Applied(ctx, pre.DB); err != nil || ok {
		t.Fatalf("fresh Applied = (%v,%v), want (false,nil)", ok, err)
	}
	_ = pre.Close()
	if err := MigratePath(ctx, fresh); err != nil {
		t.Fatalf("MigratePath fresh: %v", err)
	}
	post, err := Open(fresh)
	if err != nil {
		t.Fatalf("reopen fresh: %v", err)
	}
	defer post.Close()
	if ok, err := migrate.Applied(ctx, post.DB); err != nil || !ok {
		t.Fatalf("migrated Applied = (%v,%v), want (true,nil)", ok, err)
	}
}

func TestBackupRejectsBadDestination(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	src := filepath.Join(dir, "acp.db")
	d, err := Open(src)
	if err != nil {
		t.Fatalf("open: %v", err)
	}
	_ = d.Close()

	if err := Backup(ctx, src, ""); err == nil {
		t.Fatal("empty destination accepted")
	}
	if err := Backup(ctx, src, "bad\npath.db"); err == nil {
		t.Fatal("control-character destination accepted")
	}
}
