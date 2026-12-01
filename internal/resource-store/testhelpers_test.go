package resource

import (
	"context"
	"path/filepath"
	"testing"

	platformdb "acpprod/internal/platform/db"
	"acpprod/internal/ports"
)

// openMigrated returns a fresh, fully-migrated database handle from the single
// shared platform/db entry point (one connection → serialized writer).
func openMigrated(t *testing.T) *platformdb.DB {
	t.Helper()
	database, err := platformdb.Open("file:" + filepath.Join(t.TempDir(), "a1s1.db"))
	if err != nil {
		t.Fatalf("db.Open: %v", err)
	}
	if err := database.Migrate(context.Background()); err != nil {
		t.Fatalf("db.Migrate: %v", err)
	}
	t.Cleanup(func() { _ = database.Close() })
	return database
}

func countRows(t *testing.T, database *platformdb.DB, query string, args ...any) int {
	t.Helper()
	var n int
	if err := database.QueryRow(query, args...).Scan(&n); err != nil {
		t.Fatalf("count query %q: %v", query, err)
	}
	return n
}

func ref(env, kind, key string) ports.ResourceRef {
	return ports.ResourceRef{WorkspaceID: "ws_test", EnvironmentID: env, Kind: kind, Key: key}
}
