package config

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io/fs"
	"path"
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

// BundleFS is a WritableFS that can also remove documents. Whole-bundle replace
// semantics (the supplied set is the snapshot) require removal, and error
// compensation needs it to undo a newly created document.
type BundleFS interface {
	WritableFS
	Remove(name string) error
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

// WriteBundle commits a whole candidate document set to the media. Every write
// goes through WritableFS.WriteFileAtomic, so no reader ever observes a
// half-written document. Replace semantics are exact: documents present on the
// media but absent from files are removed. If any write or removal fails, the
// documents already touched are restored to their prior bytes before the error
// is returned. Generation advances only via CommitBundle after the caller has
// projected the bundle successfully.
func (p *FileProvider) WriteBundle(ctx context.Context, files map[string][]byte) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	w, ok := p.fsys.(BundleFS)
	if !ok {
		return ports.ErrUnsupported
	}
	for name := range files {
		if !validDocumentPath(name) {
			return &ports.Error{Code: "config_invalid", Message: "invalid config document path " + name, HTTPStatus: 422}
		}
	}
	prev, err := readFS(ctx, p.fsys)
	if err != nil {
		return err
	}
	if sameFiles(prev, files) {
		return nil
	}

	names := make([]string, 0, len(files))
	for name := range files {
		names = append(names, name)
	}
	sort.Strings(names)
	removals := make([]string, 0)
	for name := range prev {
		if _, keep := files[name]; !keep {
			removals = append(removals, name)
		}
	}
	sort.Strings(removals)

	written := make([]string, 0, len(names))
	for _, name := range names {
		if err := ctx.Err(); err != nil {
			return p.failBundle(w, err, prev, written, nil)
		}
		if old, existed := prev[name]; existed && bytes.Equal(old, files[name]) {
			continue
		}
		if err := w.WriteFileAtomic(name, files[name]); err != nil {
			return p.failBundle(w, err, prev, written, nil)
		}
		written = append(written, name)
	}
	removed := make([]string, 0, len(removals))
	for _, name := range removals {
		if err := ctx.Err(); err != nil {
			return p.failBundle(w, err, prev, written, removed)
		}
		if err := w.Remove(name); err != nil {
			return p.failBundle(w, err, prev, written, removed)
		}
		removed = append(removed, name)
	}
	return nil
}

// CommitBundle advances the generation once a written bundle has been projected
// successfully. Keeping it separate from WriteBundle means a failed projection
// can restore the media without minting a generation.
func (p *FileProvider) CommitBundle() {
	p.mu.Lock()
	p.gen++
	p.mu.Unlock()
}

// SeedGeneration raises the provider's generation floor. The in-memory counter
// starts at zero on every process start; the runtime calls this after loading
// durable config history so a restart cannot mint a generation that already
// belongs to a recorded snapshot.
func (p *FileProvider) SeedGeneration(gen uint64) {
	p.mu.Lock()
	if gen > p.gen {
		p.gen = gen
	}
	p.mu.Unlock()
}

// failBundle restores every document touched by the failed commit and returns a
// stable error. Restore is best effort: if it also fails, the returned error
// says so instead of hiding the partial state.
func (p *FileProvider) failBundle(w BundleFS, cause error, prev map[string][]byte, written, removed []string) error {
	var restoreErrs []error
	for _, name := range written {
		if old, existed := prev[name]; existed {
			if err := w.WriteFileAtomic(name, old); err != nil {
				restoreErrs = append(restoreErrs, err)
			}
			continue
		}
		if err := w.Remove(name); err != nil && !errors.Is(err, fs.ErrNotExist) {
			restoreErrs = append(restoreErrs, err)
		}
	}
	for _, name := range removed {
		if err := w.WriteFileAtomic(name, prev[name]); err != nil {
			restoreErrs = append(restoreErrs, err)
		}
	}
	msg := "config media write failed; previous documents restored"
	if len(restoreErrs) > 0 {
		msg = "config media write failed; restore incomplete"
	}
	return &ports.Error{Code: "config_apply_failed", Message: msg + ": " + cause.Error(), HTTPStatus: 500}
}

func sameFiles(a, b map[string][]byte) bool {
	if len(a) != len(b) {
		return false
	}
	for name, want := range b {
		got, ok := a[name]
		if !ok || !bytes.Equal(got, want) {
			return false
		}
	}
	return true
}

// validDocumentPath accepts a slash-separated relative *.json path with no
// empty, dot, traversal or hidden segments. The provider only reads such
// documents, so a write outside this set would be a silent no-op.
func validDocumentPath(name string) bool {
	if name == "" || strings.HasPrefix(name, "/") || strings.Contains(name, "\\") {
		return false
	}
	if path.Clean(name) != name || !strings.HasSuffix(name, ".json") {
		return false
	}
	for _, seg := range strings.Split(name, "/") {
		if seg == "" || seg == "." || seg == ".." || strings.HasPrefix(seg, ".") {
			return false
		}
	}
	return true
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

// HashSnapshot exposes the snapshot content hash to assembly-layer history
// stores. Persisted bundles are re-hashed before rollback so a tampered or
// truncated snapshot is rejected instead of applied.
func HashSnapshot(files map[string][]byte) string {
	return hashSnapshot(files)
}
