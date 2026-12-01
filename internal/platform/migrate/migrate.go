// Package migrate applies the SQLite schema (architecture/data-schema.md) with
// a single writer. It is the A0 persistence baseline: ordered, idempotent
// apply/rollback over an embedded, versioned set of migrations.
package migrate

import (
	"context"
	"database/sql"
	"embed"
	"fmt"
	"io/fs"
	"path"
	"sort"
	"strconv"
	"strings"
	"time"

	_ "modernc.org/sqlite" // pure-Go driver (CGO_ENABLED=0)
)

//go:embed sql/*.sql
var sqlFS embed.FS

type migration struct {
	version int
	name    string
	up      string
	down    string
}

// Open opens a SQLite database with WAL, foreign keys and a busy timeout.
// A single connection serializes writes (BEGIN IMMEDIATE model).
//
// busy_timeout is applied first and every pragma is retried on SQLITE_BUSY:
// a restart can race the previous runtime's last writer, and with the timeout
// set only after journal_mode=WAL the first pragma would fail immediately
// (observed as a rare reopen flake, not a data error).
func Open(dsn string) (*sql.DB, error) {
	db, err := sql.Open("sqlite", dsn)
	if err != nil {
		return nil, err
	}
	db.SetMaxOpenConns(1)
	for _, pragma := range []string{
		"PRAGMA busy_timeout=5000",
		"PRAGMA journal_mode=WAL",
		"PRAGMA foreign_keys=ON",
	} {
		if err := execPragma(db, pragma); err != nil {
			db.Close()
			return nil, fmt.Errorf("migrate.Open %q: %w", pragma, err)
		}
	}
	return db, nil
}

const (
	busyRetries = 5
	busyBackoff = 100 * time.Millisecond
)

// execPragma applies one pragma, retrying transient SQLITE_BUSY lock errors with
// a bounded backoff. busy_timeout normally makes these wait, but a connection
// closing mid-checkpoint can still surface BUSY before the timeout is armed.
func execPragma(db *sql.DB, pragma string) error {
	return retryBusy(func() error {
		_, err := db.Exec(pragma)
		return err
	})
}

// retryBusy runs fn until it succeeds, returns a non-busy error, or the bounded
// retry budget is exhausted.
func retryBusy(fn func() error) error {
	var err error
	for attempt := 0; attempt < busyRetries; attempt++ {
		if err = fn(); err == nil {
			return nil
		}
		if !isBusyError(err) {
			return err
		}
		if attempt < busyRetries-1 {
			time.Sleep(busyBackoff)
		}
	}
	return err
}

func isBusyError(err error) bool {
	if err == nil {
		return false
	}
	s := err.Error()
	return strings.Contains(s, "SQLITE_BUSY") || strings.Contains(s, "database is locked")
}

// loadMigrations reads sql/NNNN_name.up.sql and matching .down.sql, sorted asc.
func loadMigrations() ([]migration, error) {
	ups, err := fs.Glob(sqlFS, "sql/*.up.sql")
	if err != nil {
		return nil, err
	}
	out := make([]migration, 0, len(ups))
	for _, upPath := range ups {
		base := path.Base(upPath)
		// NNNN_name.up.sql → version, name
		trimmed := strings.TrimSuffix(base, ".up.sql")
		underscore := strings.IndexByte(trimmed, '_')
		if underscore < 0 {
			return nil, fmt.Errorf("migrate: bad migration name %q", base)
		}
		version, err := strconv.Atoi(trimmed[:underscore])
		if err != nil {
			return nil, fmt.Errorf("migrate: bad version in %q: %w", base, err)
		}
		upSQL, err := sqlFS.ReadFile(upPath)
		if err != nil {
			return nil, err
		}
		downPath := path.Join("sql", trimmed+".down.sql")
		downSQL, err := sqlFS.ReadFile(downPath)
		if err != nil {
			return nil, fmt.Errorf("migrate: missing down for %q: %w", base, err)
		}
		out = append(out, migration{
			version: version,
			name:    trimmed[underscore+1:],
			up:      string(upSQL),
			down:    string(downSQL),
		})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].version < out[j].version })
	return out, nil
}

func ensureTable(ctx context.Context, db *sql.DB) error {
	_, err := db.ExecContext(ctx,
		`CREATE TABLE IF NOT EXISTS schema_migrations (
		   version    INTEGER PRIMARY KEY,
		   applied_at TEXT NOT NULL
		 )`)
	return err
}

func appliedSet(ctx context.Context, db *sql.DB) (map[int]bool, error) {
	rows, err := db.QueryContext(ctx, `SELECT version FROM schema_migrations`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	set := make(map[int]bool)
	for rows.Next() {
		var v int
		if err := rows.Scan(&v); err != nil {
			return nil, err
		}
		set[v] = true
	}
	return set, rows.Err()
}

// withImmediateTx runs fn inside a single-writer BEGIN IMMEDIATE transaction.
func withImmediateTx(ctx context.Context, db *sql.DB, fn func(conn *sql.Conn) error) error {
	conn, err := db.Conn(ctx)
	if err != nil {
		return err
	}
	defer conn.Close()
	if _, err := conn.ExecContext(ctx, "BEGIN IMMEDIATE"); err != nil {
		return err
	}
	if err := fn(conn); err != nil {
		_, _ = conn.ExecContext(ctx, "ROLLBACK")
		return err
	}
	if _, err := conn.ExecContext(ctx, "COMMIT"); err != nil {
		_, _ = conn.ExecContext(ctx, "ROLLBACK")
		return err
	}
	return nil
}

func now() string { return time.Now().UTC().Format(time.RFC3339) }

// Apply applies every pending up-migration in version order. Re-running is a
// no-op for already-applied versions (idempotent).
func Apply(ctx context.Context, db *sql.DB) error {
	if err := ensureTable(ctx, db); err != nil {
		return err
	}
	applied, err := appliedSet(ctx, db)
	if err != nil {
		return err
	}
	ms, err := loadMigrations()
	if err != nil {
		return err
	}
	for _, m := range ms {
		if applied[m.version] {
			continue
		}
		m := m
		err := withImmediateTx(ctx, db, func(conn *sql.Conn) error {
			if _, err := conn.ExecContext(ctx, m.up); err != nil {
				return fmt.Errorf("migrate: apply %04d_%s: %w", m.version, m.name, err)
			}
			_, err := conn.ExecContext(ctx,
				`INSERT INTO schema_migrations(version, applied_at) VALUES (?, ?)`,
				m.version, now())
			return err
		})
		if err != nil {
			return err
		}
	}
	return nil
}

// Applied reports whether every embedded migration is recorded as applied. It
// is the readiness probe for OB4: a node that has not finished migrating (or
// whose schema_migrations table is missing) must report down rather than serve
// writes against a half-built schema.
func Applied(ctx context.Context, db *sql.DB) (bool, error) {
	var hasTable int
	if err := db.QueryRowContext(ctx,
		`SELECT count(*) FROM sqlite_master WHERE type='table' AND name='schema_migrations'`).
		Scan(&hasTable); err != nil {
		return false, err
	}
	if hasTable == 0 {
		return false, nil
	}
	applied, err := appliedSet(ctx, db)
	if err != nil {
		return false, err
	}
	ms, err := loadMigrations()
	if err != nil {
		return false, err
	}
	for _, m := range ms {
		if !applied[m.version] {
			return false, nil
		}
	}
	return true, nil
}

// Rollback reverts applied migrations in reverse order (down files).
func Rollback(ctx context.Context, db *sql.DB) error {
	if err := ensureTable(ctx, db); err != nil {
		return err
	}
	applied, err := appliedSet(ctx, db)
	if err != nil {
		return err
	}
	ms, err := loadMigrations()
	if err != nil {
		return err
	}
	for i := len(ms) - 1; i >= 0; i-- {
		m := ms[i]
		if !applied[m.version] {
			continue
		}
		err := withImmediateTx(ctx, db, func(conn *sql.Conn) error {
			if _, err := conn.ExecContext(ctx, m.down); err != nil {
				return fmt.Errorf("migrate: rollback %04d_%s: %w", m.version, m.name, err)
			}
			_, err := conn.ExecContext(ctx,
				`DELETE FROM schema_migrations WHERE version = ?`, m.version)
			return err
		})
		if err != nil {
			return err
		}
	}
	return nil
}

// TableNames lists user tables (excluding sqlite internals and schema_migrations).
func TableNames(ctx context.Context, db *sql.DB) ([]string, error) {
	rows, err := db.QueryContext(ctx,
		`SELECT name FROM sqlite_master
		  WHERE type='table' AND name NOT LIKE 'sqlite_%' AND name <> 'schema_migrations'
		  ORDER BY name`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var names []string
	for rows.Next() {
		var n string
		if err := rows.Scan(&n); err != nil {
			return nil, err
		}
		names = append(names, n)
	}
	return names, rows.Err()
}

// Columns returns the column names of a table via PRAGMA table_info.
func Columns(ctx context.Context, db *sql.DB, table string) ([]string, error) {
	rows, err := db.QueryContext(ctx, "SELECT name FROM pragma_table_info(?)", table)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var cols []string
	for rows.Next() {
		var c string
		if err := rows.Scan(&c); err != nil {
			return nil, err
		}
		cols = append(cols, c)
	}
	return cols, rows.Err()
}
