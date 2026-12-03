package config

import (
	"context"
	"io/fs"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"testing/fstest"
	"time"

	"acpprod/internal/ports"
)

// lockedMapFS is a writable in-memory media safe for the watcher's concurrent
// polls: fstest.MapFS itself is not safe for concurrent read/write.
type lockedMapFS struct {
	mu sync.Mutex
	m  fstest.MapFS
}

func newLockedMapFS() *lockedMapFS { return &lockedMapFS{m: fstest.MapFS{}} }

func (l *lockedMapFS) Open(name string) (fs.File, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.m.Open(name)
}

func (l *lockedMapFS) WriteFileAtomic(name string, data []byte) error {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.m[name] = &fstest.MapFile{Data: append([]byte(nil), data...), Mode: 0o644}
	return nil
}

// TestFileProviderWatchEmitsStableChange exercises the real polling watcher on
// a temp directory: a JSON document change is emitted once after the debounce,
// .acp-prod/ writes and unchanged polls emit nothing, and cancellation closes
// the channel.
func TestFileProviderWatchEmitsStableChange(t *testing.T) {
	dir := t.TempDir()
	write := func(name, body string) {
		t.Helper()
		if err := os.MkdirAll(filepath.Dir(filepath.Join(dir, name)), 0o755); err != nil {
			t.Fatalf("mkdir: %v", err)
		}
		if err := os.WriteFile(filepath.Join(dir, name), []byte(body), 0o644); err != nil {
			t.Fatalf("write %s: %v", name, err)
		}
	}
	write("a.json", `{"version":1,"items":[]}`)

	p := NewFileProviderWithOptions(os.DirFS(dir), FileProviderOptions{
		Debounce:     20 * time.Millisecond,
		PollInterval: 5 * time.Millisecond,
	})
	if !p.Capabilities().Watch {
		t.Fatal("watch-capable media must advertise Watch")
	}

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	ch, err := p.Watch(ctx)
	if err != nil || ch == nil {
		t.Fatalf("Watch: ch=%v err=%v", ch, err)
	}

	// .acp-prod is the server's own writeback/state directory: never a change.
	write(".acp-prod/applied.json", `{"generation":1}`)
	select {
	case c := <-ch:
		t.Fatalf(".acp-prod write emitted a change: %+v", c)
	case <-time.After(100 * time.Millisecond):
	}

	write("triggers.json", `{"version":1,"items":[{"key":"hot","spec":{"type":"manual"}}]}`)
	select {
	case c := <-ch:
		if c.Kind != "update" {
			t.Fatalf("change=%+v want kind update", c)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("watcher did not emit the JSON change")
	}

	// Stable content must not re-emit.
	select {
	case c := <-ch:
		t.Fatalf("unchanged snapshot emitted a duplicate change: %+v", c)
	case <-time.After(100 * time.Millisecond):
	}

	cancel()
	select {
	case _, ok := <-ch:
		if ok {
			t.Fatal("expected channel close after cancellation")
		}
	case <-time.After(2 * time.Second):
		t.Fatal("watcher channel did not close on cancellation")
	}
}

// TestFileProviderWatchSuppressesWriteback proves a Publish writeback does not
// echo through the watcher: the provider adopts the post-write hash silently.
func TestFileProviderWatchSuppressesWriteback(t *testing.T) {
	p := NewFileProviderWithOptions(newLockedMapFS(), FileProviderOptions{
		Debounce:     20 * time.Millisecond,
		PollInterval: 5 * time.Millisecond,
	})
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	ch, err := p.Watch(ctx)
	if err != nil || ch == nil {
		t.Fatalf("Watch: ch=%v err=%v", ch, err)
	}
	if err := p.Publish(ctx, ports.Snapshot{Files: map[string][]byte{
		"triggers.json": []byte(`{"version":1,"items":[]}`),
	}}); err != nil {
		t.Fatalf("publish: %v", err)
	}
	select {
	case c := <-ch:
		t.Fatalf("writeback emitted a watcher echo: %+v", c)
	case <-time.After(150 * time.Millisecond):
	}
}

func TestFileProviderReportsMissingFiles(t *testing.T) {
	p := NewFileProvider(newWritableMapFS())
	ctx := context.Background()
	if err := p.Publish(ctx, ports.Snapshot{Files: map[string][]byte{
		"triggers.json": []byte(`{"version":1,"items":[]}`),
	}}); err != nil {
		t.Fatalf("publish: %v", err)
	}
	if _, err := p.Load(ctx); err != nil {
		t.Fatalf("load: %v", err)
	}
	if got := p.MissingFiles(ctx); len(got) != 0 {
		t.Fatalf("unexpected missing files: %v", got)
	}
	bundle, ok := p.fsys.(BundleFS)
	if !ok {
		t.Fatal("writable test FS is not a BundleFS")
	}
	if err := bundle.Remove("triggers.json"); err != nil {
		t.Fatalf("remove: %v", err)
	}
	got := p.MissingFiles(ctx)
	if len(got) != 1 || got[0] != "triggers.json" {
		t.Fatalf("missing files = %v, want [triggers.json]", got)
	}
}
