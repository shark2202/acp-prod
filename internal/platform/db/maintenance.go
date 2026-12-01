package db

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"acpprod/internal/platform/migrate"
)

// Backup writes a consistent copy of the database at src to dst using SQLite's
// VACUUM INTO (CLI6). It opens its own connection rather than touching any live
// handle, so it is safe to run alongside the server under WAL.
func Backup(ctx context.Context, src, dst string) error {
	if strings.TrimSpace(dst) == "" {
		return errors.New("db: backup destination is required")
	}
	// The destination is inlined into the VACUUM statement (SQLite does not bind
	// it), so reject control characters and escape single quotes.
	if strings.ContainsAny(dst, "\x00\n\r") {
		return errors.New("db: invalid backup path")
	}
	d, err := migrate.Open(src)
	if err != nil {
		return err
	}
	defer d.Close()
	if err := d.PingContext(ctx); err != nil {
		return err
	}
	stmt := "VACUUM INTO '" + strings.ReplaceAll(dst, "'", "''") + "'"
	_, err = d.ExecContext(ctx, stmt)
	return err
}

// IntegrityCheck runs PRAGMA integrity_check and requires an "ok" result (CLI6).
func IntegrityCheck(ctx context.Context, src string) error {
	d, err := migrate.Open(src)
	if err != nil {
		return err
	}
	defer d.Close()
	var result string
	if err := d.QueryRowContext(ctx, "PRAGMA integrity_check").Scan(&result); err != nil {
		return err
	}
	if result != "ok" {
		return fmt.Errorf("db: integrity_check failed: %s", result)
	}
	return nil
}

// MigratePath opens the database at src and applies every pending migration
// (CLI6). Re-running is idempotent.
func MigratePath(ctx context.Context, src string) error {
	d, err := Open(src)
	if err != nil {
		return err
	}
	defer d.Close()
	return d.Migrate(ctx)
}
