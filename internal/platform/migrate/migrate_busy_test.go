package migrate

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"path/filepath"
	"testing"
	"time"
)

// TestOpenWaitsForConcurrentWriter pins the busy_timeout-before-WAL ordering in
// Open. A restart can race the previous runtime's last writer; if
// `PRAGMA journal_mode=WAL` runs before `busy_timeout`, it fails immediately with
// SQLITE_BUSY instead of waiting (observed as a 1/30 flake in the A2-3 restart
// test under load).
//
// The database is created in the default rollback-journal mode first: an
// already-WAL database makes `PRAGMA journal_mode=WAL` a no-op, so the ordering
// would not be exercised. Transitioning delete -> WAL needs the exclusive lock
// the holder is holding, which is exactly the restart race.
func TestOpenWaitsForConcurrentWriter(t *testing.T) {
	path := filepath.Join(t.TempDir(), "busy.db")
	seed, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatalf("seed open: %v", err)
	}
	seed.SetMaxOpenConns(1)
	if _, err := seed.ExecContext(context.Background(), "CREATE TABLE seed(x INTEGER)"); err != nil {
		seed.Close()
		t.Fatalf("seed schema: %v", err)
	}
	if err := seed.Close(); err != nil {
		t.Fatalf("seed close: %v", err)
	}

	holder, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatalf("holder open: %v", err)
	}
	defer holder.Close()
	holder.SetMaxOpenConns(1)
	ctx := context.Background()
	if _, err := holder.ExecContext(ctx, "BEGIN EXCLUSIVE"); err != nil {
		t.Fatalf("begin exclusive: %v", err)
	}

	done := make(chan error, 1)
	go func() {
		db, oerr := Open(path)
		if db != nil {
			db.Close()
		}
		done <- oerr
	}()

	// Hold the write lock long enough that a non-waiting WAL pragma would fail,
	// then release it; the second Open must wait rather than error.
	time.Sleep(200 * time.Millisecond)
	if _, err := holder.ExecContext(ctx, "COMMIT"); err != nil {
		t.Fatalf("commit holder: %v", err)
	}

	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("Open during a concurrent writer: %v", err)
		}
	case <-time.After(6 * time.Second):
		t.Fatal("Open did not return within the busy timeout")
	}
}

// TestRetryBusyRetriesLockErrors pins the bounded retry used by Open: a transient
// SQLITE_BUSY must be retried, not surfaced as a startup failure.
func TestRetryBusyRetriesLockErrors(t *testing.T) {
	calls := 0
	err := retryBusy(func() error {
		calls++
		if calls < 3 {
			return fmt.Errorf("step: SQLITE_BUSY (5) database is locked")
		}
		return nil
	})
	if err != nil {
		t.Fatalf("retryBusy: %v", err)
	}
	if calls != 3 {
		t.Fatalf("attempts=%d want 3", calls)
	}
}

// TestRetryBusyStopsOnNonBusy pins that a real configuration error fails fast
// instead of burning the retry budget.
func TestRetryBusyStopsOnNonBusy(t *testing.T) {
	want := errors.New("syntax error")
	calls := 0
	err := retryBusy(func() error {
		calls++
		return want
	})
	if !errors.Is(err, want) {
		t.Fatalf("err=%v want %v", err, want)
	}
	if calls != 1 {
		t.Fatalf("attempts=%d want 1 (non-busy errors must not retry)", calls)
	}
}
