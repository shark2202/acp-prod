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
	"time"

	"acpprod/internal/ports"
)

// Watch polling defaults. The file provider watches by re-hashing the document
// set on a fixed cadence; a change must be stable for one debounce window
// before it is emitted, so a multi-file write or an atomic rename cannot
// surface a half-written snapshot (docs/09 §3.5).
const (
	defaultWatchDebounce = 500 * time.Millisecond
	defaultWatchPoll     = 500 * time.Millisecond
	watchEventBuffer     = 1
)

// FileProviderOptions tunes the polling watcher. Zero values select the
// defaults above; DisableWatch keeps the provider explicit-apply-only even
// when a media is present (hot_reload.enabled=false).
type FileProviderOptions struct {
	Debounce     time.Duration
	PollInterval time.Duration
	DisableWatch bool
}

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

	debounce      time.Duration
	pollInterval  time.Duration
	watchDisabled bool

	mu           sync.Mutex
	gen          uint64
	quietHash    string // media hash written back by Publish/CommitBundle
	pendingQuiet string // hash staged by WriteBundle, promoted on CommitBundle
	knownFiles   map[string]struct{}
}

func NewFileProvider(fsys fs.FS) *FileProvider {
	return NewFileProviderWithOptions(fsys, FileProviderOptions{})
}

// NewFileProviderWithOptions builds a provider with an explicit watch policy.
// The assembly layer passes operator settings; tests use short intervals.
func NewFileProviderWithOptions(fsys fs.FS, opts FileProviderOptions) *FileProvider {
	if opts.Debounce <= 0 {
		opts.Debounce = defaultWatchDebounce
	}
	if opts.PollInterval <= 0 {
		opts.PollInterval = defaultWatchPoll
	}
	return &FileProvider{
		fsys:          fsys,
		debounce:      opts.Debounce,
		pollInterval:  opts.PollInterval,
		watchDisabled: opts.DisableWatch,
		knownFiles:    make(map[string]struct{}),
	}
}

func (p *FileProvider) Name() string { return "file" }

// Capabilities reports Writeback when the injected FS can persist documents and
// Watch when a media is present and the watcher is not disabled. Watch is a
// polling hash comparison, not an OS filesystem-event subscription.
func (p *FileProvider) Capabilities() ports.ConfigCapabilities {
	_, writable := p.fsys.(WritableFS)
	return ports.ConfigCapabilities{
		Watch:     p.fsys != nil && !p.watchDisabled,
		Writeback: writable,
	}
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
	for name := range files {
		p.knownFiles[name] = struct{}{}
	}
	p.mu.Unlock()
	return ports.Snapshot{Generation: gen, Hash: hashSnapshot(files), Files: files}, nil
}

// MissingFiles reports documents this provider has previously loaded but that
// are no longer present in the media. A deleted config document is therefore
// visible as file_missing instead of silently disappearing; the projection
// remains the last good state until an operator resolves the deletion.
func (p *FileProvider) MissingFiles(ctx context.Context) []string {
	if p.fsys == nil {
		return nil
	}
	current, err := readFS(ctx, p.fsys)
	if err != nil {
		return nil
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	out := make([]string, 0)
	for name := range p.knownFiles {
		if _, ok := current[name]; !ok {
			out = append(out, name)
		}
	}
	sort.Strings(out)
	return out
}

// Watch polls the media and emits a single snapshot-level Change once a
// content hash has been stable for the debounce window. Repeated polls with an
// unchanged hash emit nothing; a writeback performed through Publish or a
// committed WriteBundle is adopted silently so the watcher cannot echo its own
// writes. Dot-directories (including .acp-prod/) and temporary files are
// ignored by readFS. The channel closes when ctx is cancelled.
func (p *FileProvider) Watch(ctx context.Context) (<-chan ports.Change, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if p.fsys == nil || p.watchDisabled {
		return nil, nil
	}
	snap, err := p.Load(ctx)
	if err != nil {
		return nil, err
	}
	ch := make(chan ports.Change, watchEventBuffer)
	go p.watchLoop(ctx, snap.Hash, ch)
	return ch, nil
}

func (p *FileProvider) watchLoop(ctx context.Context, initial string, ch chan<- ports.Change) {
	defer close(ch)
	ticker := time.NewTicker(p.pollInterval)
	defer ticker.Stop()

	last := initial
	var candidate string
	var candidateSince time.Time
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
		files, err := readFS(ctx, p.fsys)
		if err != nil {
			// A transient read failure (a file removed mid-walk by an atomic
			// rename) is not a config change; wait for the next stable poll.
			continue
		}
		h := hashSnapshot(files)
		if h == last {
			candidate = ""
			continue
		}
		if h != candidate {
			candidate = h
			candidateSince = time.Now()
			continue
		}
		if time.Since(candidateSince) < p.debounce {
			continue
		}
		last = h
		candidate = ""
		p.mu.Lock()
		echo := h == p.quietHash
		p.mu.Unlock()
		if echo {
			continue
		}
		// A slow consumer already has a pending notification; it re-loads the
		// current snapshot when it processes that one, so this change is not
		// lost and the channel never blocks the poll loop.
		select {
		case ch <- ports.Change{Kind: "update"}:
		default:
		}
	}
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
	// Adopt the post-write media hash so the watcher does not echo an API/MCP
	// writeback back into the apply path (docs/09 §3.5 echo suppression).
	files, hashErr := readFS(ctx, p.fsys)
	p.mu.Lock()
	p.gen++
	if hashErr == nil {
		p.quietHash = hashSnapshot(files)
	}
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
		p.mu.Lock()
		p.pendingQuiet = hashSnapshot(files)
		p.mu.Unlock()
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
	// Stage the committed media hash; CommitBundle promotes it to the quiet
	// hash only after the caller projected the bundle successfully, so a rolled
	// back write still leaves the watcher free to observe the restored state.
	p.mu.Lock()
	p.pendingQuiet = hashSnapshot(files)
	p.mu.Unlock()
	return nil
}

// CommitBundle advances the generation once a written bundle has been projected
// successfully. Keeping it separate from WriteBundle means a failed projection
// can restore the media without minting a generation.
func (p *FileProvider) CommitBundle() {
	p.mu.Lock()
	p.gen++
	if p.pendingQuiet != "" {
		p.quietHash = p.pendingQuiet
		p.pendingQuiet = ""
	}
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
