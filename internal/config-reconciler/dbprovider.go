package config

import (
	"context"
	"sync"

	"acpprod/internal/ports"
)

// DocStore persists a whole config bundle for the DB provider with compare-and-
// swap generation semantics. The assembly adapts SQLite to this interface; this
// package never imports database/sql (config-reconciler.md §6).
type DocStore interface {
	LoadConfig(ctx context.Context) (files map[string][]byte, generation uint64, err error)
	// SaveConfig replaces the bundle only if expected matches the stored
	// generation, then returns the new generation.
	SaveConfig(ctx context.Context, files map[string][]byte, expected uint64) (uint64, error)
}

// DBProvider is the reserved non-file ConfigProvider (C3). v1 is
// file-authoritative, so it is not wired as the source of truth; it exists to
// carry the file<->db migration (C9) without any dual-write.
type DBProvider struct {
	store DocStore
}

func NewDBProvider(store DocStore) *DBProvider { return &DBProvider{store: store} }

func (p *DBProvider) Name() string { return "db" }

func (p *DBProvider) Capabilities() ports.ConfigCapabilities {
	return ports.ConfigCapabilities{Writeback: true, CAS: true}
}

func (p *DBProvider) Load(ctx context.Context) (ports.Snapshot, error) {
	files, gen, err := p.store.LoadConfig(ctx)
	if err != nil {
		return ports.Snapshot{}, err
	}
	if files == nil {
		files = map[string][]byte{}
	}
	return ports.Snapshot{Generation: gen, Hash: hashSnapshot(files), Files: files}, nil
}

// Watch returns nil: the DB provider is not watched in v1 (capability false).
func (p *DBProvider) Watch(context.Context) (<-chan ports.Change, error) { return nil, nil }

func (p *DBProvider) Publish(ctx context.Context, snap ports.Snapshot) error {
	files := snap.Files
	if files == nil {
		files = map[string][]byte{}
	}
	_, err := p.store.SaveConfig(ctx, files, snap.Generation)
	return err
}

func (p *DBProvider) Export(ctx context.Context, _ ports.ExportOptions) (ports.Bundle, error) {
	files, _, err := p.store.LoadConfig(ctx)
	if err != nil {
		return ports.Bundle{}, err
	}
	out := make(map[string][]byte, len(files))
	for k, v := range files {
		out[k] = append([]byte(nil), v...)
	}
	return ports.Bundle{Documents: out}, nil
}

// MigrateConfig copies every document from one provider into another using
// Export -> Publish (C9). It is directional: only the target changes, so there
// is no dual-write. The target's current generation is the CAS baseline, so a
// concurrent writer surfaces as ports.ErrConflict rather than being overwritten.
func MigrateConfig(ctx context.Context, from, to ports.ConfigProvider) error {
	bundle, err := from.Export(ctx, ports.ExportOptions{})
	if err != nil {
		return err
	}
	target, err := to.Load(ctx)
	if err != nil {
		return err
	}
	return to.Publish(ctx, ports.Snapshot{Generation: target.Generation, Files: bundle.Documents})
}

// MemDocStore is an in-memory DocStore used by tests and as the reserved db
// backing until the DB-authoritative milestone (C3: not accepted in v1).
type MemDocStore struct {
	mu    sync.Mutex
	files map[string][]byte
	gen   uint64
}

func NewMemDocStore() *MemDocStore { return &MemDocStore{files: map[string][]byte{}} }

func (m *MemDocStore) LoadConfig(ctx context.Context) (map[string][]byte, uint64, error) {
	if err := ctx.Err(); err != nil {
		return nil, 0, err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	out := make(map[string][]byte, len(m.files))
	for k, v := range m.files {
		out[k] = append([]byte(nil), v...)
	}
	return out, m.gen, nil
}

func (m *MemDocStore) SaveConfig(ctx context.Context, files map[string][]byte, expected uint64) (uint64, error) {
	if err := ctx.Err(); err != nil {
		return 0, err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if expected != m.gen {
		return 0, ports.ErrConflict
	}
	next := make(map[string][]byte, len(files))
	for k, v := range files {
		next[k] = append([]byte(nil), v...)
	}
	m.files = next
	m.gen++
	return m.gen, nil
}
