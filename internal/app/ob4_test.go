package app

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"acpprod/internal/platform/db"
)

// OB4 + C exit: readyz reflects db/migrations/plugins; when a dependency is
// down, readyz is 503 and writes are rejected with 503 before reaching auth.
func TestOB4_ReadyzReflectsRuntimeAndGatesWrites(t *testing.T) {
	dir := t.TempDir()
	objRoot := filepath.Join(dir, "objects")
	if err := os.MkdirAll(objRoot, 0o755); err != nil {
		t.Fatalf("mkdir objects: %v", err)
	}
	dbPath := filepath.Join(dir, "acp.db")
	database, err := db.Open(dbPath)
	if err != nil {
		t.Fatalf("open db: %v", err)
	}
	if err := database.Migrate(context.Background()); err != nil {
		t.Fatalf("migrate: %v", err)
	}

	acc, err := NewAccess(AccessConfig{ObjectRoot: objRoot, APIBaseURL: "http://unused"})
	if err != nil {
		t.Fatalf("NewAccess: %v", err)
	}
	defer acc.Close()

	rt := &Runtime{DB: database}
	srv := httptest.NewServer(acc.HandlerWith(rt))
	defer srv.Close()

	// Healthy: readyz 200 and every runtime probe up.
	status, body := getStatus(t, srv.URL+"/readyz")
	if status != http.StatusOK {
		t.Fatalf("readyz up status=%d body=%s", status, body)
	}
	for _, want := range []string{`"object_store":"up"`, `"db":"up"`, `"migrations":"up"`, `"plugins":"up"`} {
		if !strings.Contains(body, want) {
			t.Fatalf("readyz body missing %s: %s", want, body)
		}
	}

	// Take the database down: db + migrations fail, readiness flips, writes 503.
	if err := database.Close(); err != nil {
		t.Fatalf("close db: %v", err)
	}
	status, _ = getStatus(t, srv.URL+"/readyz")
	if status != http.StatusServiceUnavailable {
		t.Fatalf("readyz down status=%d want 503", status)
	}
	resp, err := http.Post(srv.URL+"/v1/triggers", "application/json", strings.NewReader(`{}`))
	if err != nil {
		t.Fatalf("POST while down: %v", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusServiceUnavailable {
		t.Fatalf("write while down status=%d want 503", resp.StatusCode)
	}
	if ct := resp.Header.Get("Content-Type"); ct != "application/problem+json" {
		t.Fatalf("write-while-down content-type=%q", ct)
	}

	// Metrics stays available even while not ready.
	status, body = getStatus(t, srv.URL+"/metrics")
	if status != http.StatusOK || !strings.Contains(body, "acp_observer_dropped_total") {
		t.Fatalf("metrics status=%d body=%s", status, body)
	}
}

func getStatus(t *testing.T, url string) (int, string) {
	t.Helper()
	resp, err := http.Get(url)
	if err != nil {
		t.Fatalf("GET %s: %v", url, err)
	}
	defer resp.Body.Close()
	data, _ := io.ReadAll(resp.Body)
	return resp.StatusCode, string(data)
}
