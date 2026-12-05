package db

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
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

// CLI6: VACUUM compacts in place, and the shell executes exactly one read-only
// statement on a connection that cannot write even if validation is bypassed.
func TestVacuumAndReadOnlyShell(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	src := filepath.Join(dir, "acp.db")

	live, err := Open(src)
	if err != nil {
		t.Fatalf("open: %v", err)
	}
	if err := live.Migrate(ctx); err != nil {
		t.Fatalf("migrate: %v", err)
	}
	if _, err := live.ExecContext(ctx, `INSERT INTO workspace (id, name, created_at) VALUES ('ws_cli6', 'CLI6', '2026-12-05T00:00:00Z')`); err != nil {
		t.Fatalf("seed workspace: %v", err)
	}
	// Keep the writable connection open (the runtime's WAL handle) while the
	// shell connects read-only: that is the production coexistence shape.
	_ = live.PingContext(ctx)

	res, err := QueryReadOnlyPath(ctx, src, "SELECT id, name FROM workspace ORDER BY id")
	if err != nil {
		t.Fatalf("QueryReadOnlyPath select: %v", err)
	}
	if got, want := strings.Join(res.Columns, ","), "id,name"; got != want {
		t.Fatalf("columns=%q want %q", got, want)
	}
	if len(res.Rows) != 1 || len(res.Rows[0]) != 2 || res.Rows[0][0] != "ws_cli6" || res.Rows[0][1] != "CLI6" {
		t.Fatalf("rows=%v", res.Rows)
	}

	// PRAGMA reads are allowed; assignments are rejected before execution.
	if _, err := QueryReadOnlyPath(ctx, src, "PRAGMA table_info(workspace)"); err != nil {
		t.Fatalf("read-only PRAGMA: %v", err)
	}
	if _, err := QueryReadOnlyPath(ctx, src, "PRAGMA user_version=7"); err == nil {
		t.Fatal("PRAGMA assignment accepted")
	}
	// The connection itself is query_only even though the file is writable.
	pragma, err := QueryReadOnlyPath(ctx, src, "PRAGMA query_only")
	if err != nil {
		t.Fatalf("query_only: %v", err)
	}
	if len(pragma.Rows) != 1 || len(pragma.Rows[0]) != 1 || fmt.Sprint(pragma.Rows[0][0]) != "1" {
		t.Fatalf("query_only=%v want 1", pragma.Rows)
	}

	for _, write := range []string{
		"DELETE FROM workspace",
		"INSERT INTO workspace (id, name, created_at) VALUES ('evil', 'evil', 'x')",
		"UPDATE workspace SET name = 'evil'",
		"SELECT 1; DELETE FROM workspace",
	} {
		if _, err := QueryReadOnlyPath(ctx, src, write); err == nil {
			t.Fatalf("write statement accepted: %q", write)
		}
	}
	res, err = QueryReadOnlyPath(ctx, src, "SELECT COUNT(*) AS n FROM workspace")
	if err != nil {
		t.Fatalf("count after writes: %v", err)
	}
	if len(res.Rows) != 1 || fmt.Sprint(res.Rows[0][0]) != "1" {
		t.Fatalf("workspace mutated: %v", res.Rows)
	}

	// VACUUM needs the write lock; release the simulated runtime handle first.
	_ = live.Close()
	if err := VacuumPath(ctx, src); err != nil {
		t.Fatalf("VacuumPath: %v", err)
	}
	if err := IntegrityCheck(ctx, src); err != nil {
		t.Fatalf("integrity after vacuum: %v", err)
	}
	res, err = QueryReadOnlyPath(ctx, src, "SELECT COUNT(*) AS n FROM workspace")
	if err != nil {
		t.Fatalf("count after vacuum: %v", err)
	}
	if len(res.Rows) != 1 || fmt.Sprint(res.Rows[0][0]) != "1" {
		t.Fatalf("vacuum lost data: %v", res.Rows)
	}
}
