package config

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"io/fs"
	"sort"
	"strings"
	"sync"

	"acpprod/internal/ports"
)

// WritableFS is a config media that can also persist whole documents. The core
// package never imports os (detailed-design §6): the assembly layer adapts an
// os-backed directory to this interface, and tests supply an in-memory one.
type WritableFS interface {
	fs.FS
	// WriteFileAtomic replaces the document at the slash-separated name without
	// ever exposing a half-written file (tmp -> fsync -> rename).
	WriteFileAtomic(name string, data []byte) error
}

// FileProvider is the v1 authoritative config source: a tree of JSON documents
// supplied through an injected fs.FS. It never parses references or secrets and
// never emits events — that is the Core's job (config-reconciler.md §1).
type FileProvider struct {
	fsys fs.FS

	mu  sync.Mutex
	gen uint64
}

func NewFileProvider(fsys fs.FS) *FileProvider {
	return &FileProvider{fsys: fsys}
}

func (p *FileProvider) Name() string { return "file" }

// Capabilities reports Writeback only when the injected FS can persist
// documents. Watch is false in v1: the Core applies explicitly instead of on
// filesystem events.
func (p *FileProvider) Capabilities() ports.ConfigCapabilities {
	_, writable := p.fsys.(WritableFS)
	return ports.ConfigCapabilities{Writeback: writable}
}

// Load reads every *.json document under the FS root into a provider-neutral
// snapshot.
func (p *FileProvider) Load(ctx context.Context) (ports.Snapshot, error) {
	if err := ctx.Err(); err != nil {
		return ports.Snapshot{}, err
	}
	if p.fsys == nil {
		return ports.Snapshot{}, ports.ErrUnsupported
	}
	files, err := readFS(ctx, p.fsys)
	if err != nil {
		return ports.Snapshot{}, err
	}
	p.mu.Lock()
	gen := p.gen
	p.mu.Unlock()
	return ports.Snapshot{Generation: gen, Hash: hashSnapshot(files), Files: files}, nil
}

// Watch returns nil because Capabilities().Watch is false in v1: callers must
// apply explicitly rather than watching for filesystem events.
func (p *FileProvider) Watch(context.Context) (<-chan ports.Change, error) {
	return nil, nil
}

// Publish writes the committed snapshot back through the media. It is a no-op
// for read-only media (reported by Capabilities().Writeback=false).
func (p *FileProvider) Publish(ctx context.Context, snap ports.Snapshot) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	w, ok := p.fsys.(WritableFS)
	if !ok {
		return ports.ErrUnsupported
	}
	names := make([]string, 0, len(snap.Files))
	for name := range snap.Files {
		names = append(names, name)
	}
	sort.Strings(names)
	for _, name := range names {
		if err := w.WriteFileAtomic(name, snap.Files[name]); err != nil {
			return err
		}
	}
	p.mu.Lock()
	p.gen++
	p.mu.Unlock()
	return nil
}

func (p *FileProvider) Export(ctx context.Context, _ ports.ExportOptions) (ports.Bundle, error) {
	snap, err := p.Load(ctx)
	if err != nil {
		return ports.Bundle{}, err
	}
	return ports.Bundle{Documents: snap.Files}, nil
}

// readFS walks fsys and returns every *.json document keyed by its
// slash-separated path. Dot-directories (e.g. .acp-prod) are skipped so the
// provider never reads its own writeback metadata.
func readFS(ctx context.Context, fsys fs.FS) (map[string][]byte, error) {
	out := make(map[string][]byte)
	err := fs.WalkDir(fsys, ".", func(path string, d fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		if err := ctx.Err(); err != nil {
			return err
		}
		if d.IsDir() {
			if path != "." && strings.HasPrefix(d.Name(), ".") {
				return fs.SkipDir
			}
			return nil
		}
		if !strings.HasSuffix(d.Name(), ".json") {
			return nil
		}
		raw, err := fs.ReadFile(fsys, path)
		if err != nil {
			return err
		}
		out[path] = raw
		return nil
	})
	if err != nil {
		return nil, err
	}
	return out, nil
}

func hashSnapshot(files map[string][]byte) string {
	keys := make([]string, 0, len(files))
	for k := range files {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	h := sha256.New()
	for _, k := range keys {
		h.Write([]byte(k))
		h.Write([]byte{0})
		h.Write(files[k])
		h.Write([]byte{0})
	}
	return hex.EncodeToString(h.Sum(nil))
}
