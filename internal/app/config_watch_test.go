package app

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"testing"
	"time"

	"acpprod/internal/ports"
)

// TestRuntimeConfigWatchHotReload proves the runtime consumes the file
// provider's watcher: a triggers.json edit is projected without an explicit
// ApplyConfig, a malformed edit keeps the previous projection and does not
// crash, an unchanged snapshot is not applied twice, and Close stops the
// watcher.
func TestRuntimeConfigWatchHotReload(t *testing.T) {
	dir := t.TempDir()
	writeTriggers := func(key string) {
		t.Helper()
		body := fmt.Sprintf(`{"version":1,"items":[{"key":%q,"name":"watched","spec":{"type":"manual","target":{"kind":"session","session":"sess_watch"}}}]}`, key)
		if err := os.WriteFile(filepath.Join(dir, "triggers.json"), []byte(body), 0o644); err != nil {
			t.Fatalf("write triggers.json: %v", err)
		}
	}
	writeTriggers("watch-a")

	watch := true
	rt, err := NewRuntime(context.Background(), RuntimeConfig{
		DBPath:              filepath.Join(t.TempDir(), "acp.db"),
		AgentKey:            "fake",
		AgentArgv:           []string{"/bin/true"},
		ConfigDir:           dir,
		ConfigWatch:         &watch,
		ConfigWatchDebounce: 20 * time.Millisecond,
		ConfigWatchPoll:     5 * time.Millisecond,
	})
	if err != nil {
		t.Fatalf("NewRuntime: %v", err)
	}
	closed := false
	defer func() {
		if !closed {
			rt.Close()
		}
	}()
	env := ports.EnvScope{WorkspaceID: "default", EnvironmentID: "dev"}

	waitTrigger := func(key string) map[string]any {
		t.Helper()
		deadline := time.Now().Add(5 * time.Second)
		for time.Now().Before(deadline) {
			rows, err := rt.Scheduler.ListTriggers(context.Background(), env, 20)
			if err != nil {
				t.Fatalf("list triggers: %v", err)
			}
			for _, row := range rows {
				if row["key"] == key {
					return row
				}
			}
			time.Sleep(10 * time.Millisecond)
		}
		t.Fatalf("trigger %q was not projected by the watcher", key)
		return nil
	}
	generation := func(row map[string]any) int64 {
		switch v := row["generation"].(type) {
		case int64:
			return v
		case int:
			return int64(v)
		case float64:
			return int64(v)
		default:
			t.Fatalf("unexpected generation type %T", row["generation"])
			return 0
		}
	}

	waitTrigger("watch-a")
	writeTriggers("watch-b")
	projected := waitTrigger("watch-b")
	gen := generation(projected)

	// No duplicate apply: the stable snapshot is projected exactly once.
	time.Sleep(200 * time.Millisecond)
	rows, err := rt.Scheduler.ListTriggers(context.Background(), env, 20)
	if err != nil {
		t.Fatalf("list after stable: %v", err)
	}
	for _, row := range rows {
		if row["key"] == "watch-b" && generation(row) != gen {
			t.Fatalf("trigger generation moved %d -> %d without a file change", gen, generation(row))
		}
	}

	// A malformed document must not crash the server or replace the previous
	// projection.
	if err := os.WriteFile(filepath.Join(dir, "triggers.json"), []byte(`{"version":1,`), 0o644); err != nil {
		t.Fatalf("write malformed triggers.json: %v", err)
	}
	time.Sleep(200 * time.Millisecond)
	if err := rt.DBPing(context.Background()); err != nil {
		t.Fatalf("runtime unhealthy after malformed config: %v", err)
	}
	rows, err = rt.Scheduler.ListTriggers(context.Background(), env, 20)
	if err != nil {
		t.Fatalf("list after malformed: %v", err)
	}
	found := false
	for _, row := range rows {
		if row["key"] == "watch-b" {
			found = true
			if generation(row) != gen {
				t.Fatalf("malformed file changed the previous projection: gen %d -> %d", gen, generation(row))
			}
		}
	}
	if !found {
		t.Fatal("previous trigger projection was lost after a malformed file")
	}

	rt.Close()
	closed = true
	select {
	case <-rt.configWatchDone:
	case <-time.After(2 * time.Second):
		t.Fatal("watcher goroutine did not stop on Close")
	}
}
