// Package db provides the single shared SQLite database handle and the
// single-writer transaction primitive for the v1 runtime. Modules depend on
// this package and on ports, never on each other.
//
// The handle is opened with one connection (migrate.Open → SetMaxOpenConns(1)),
// so every Do serializes; combined with WAL + busy_timeout this realizes the
// "single SQLite writer" constraint from layering-and-modules.md §2.
package db

import (
	"context"
	"database/sql"

	"acpprod/internal/platform/migrate"
)

// DB wraps the shared *sql.DB.
type DB struct {
	*sql.DB
}

// Open opens (but does not migrate) the database at dsn.
func Open(dsn string) (*DB, error) {
	d, err := migrate.Open(dsn)
	if err != nil {
		return nil, err
	}
	return &DB{DB: d}, nil
}

// Migrate applies all pending schema migrations.
func (d *DB) Migrate(ctx context.Context) error {
	return migrate.Apply(ctx, d.DB)
}

// Do runs fn inside one transaction: returning an error rolls back.
func (d *DB) Do(ctx context.Context, fn func(tx *sql.Tx) error) error {
	tx, err := d.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	if err := fn(tx); err != nil {
		_ = tx.Rollback()
		return err
	}
	return tx.Commit()
}
