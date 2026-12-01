package db

import (
	"context"
	"database/sql"
	"errors"
	"testing"
)

// The tx primitive must persist on commit and discard on rollback — the basis
// for A0/P5 ("回滚时事件不落库") once events ride the same transaction.
func TestDoCommitAndRollback(t *testing.T) {
	d, err := Open(":memory:")
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	defer d.Close()
	ctx := context.Background()
	if err := d.Migrate(ctx); err != nil {
		t.Fatalf("Migrate: %v", err)
	}

	const ins = `INSERT INTO workspace(id,name,created_at) VALUES(?,?,?)`
	count := func() int {
		var n int
		if err := d.QueryRow(`SELECT count(*) FROM workspace`).Scan(&n); err != nil {
			t.Fatalf("count: %v", err)
		}
		return n
	}

	if err := d.Do(ctx, func(tx *sql.Tx) error {
		_, e := tx.ExecContext(ctx, ins, "ws_1", "n", "2026-01-01T00:00:00Z")
		return e
	}); err != nil {
		t.Fatalf("commit: %v", err)
	}
	if got := count(); got != 1 {
		t.Fatalf("after commit want 1, got %d", got)
	}

	boom := errors.New("boom")
	err = d.Do(ctx, func(tx *sql.Tx) error {
		_, _ = tx.ExecContext(ctx, ins, "ws_2", "n", "2026-01-01T00:00:00Z")
		return boom
	})
	if !errors.Is(err, boom) {
		t.Fatalf("want boom, got %v", err)
	}
	if got := count(); got != 1 {
		t.Fatalf("after rollback want 1, got %d", got)
	}
}
