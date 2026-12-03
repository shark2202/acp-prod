package app

import (
	"context"
	"sort"

	"acpprod/internal/ports"
)

// ConfigInventory returns the provider-neutral configuration inventory. It
// deliberately exposes file paths/sizes, not file contents or secret values.
func (r *Runtime) ConfigInventory(ctx context.Context) (map[string]any, error) {
	if r.configProvider == nil {
		return map[string]any{
			"provider":   "none",
			"configured": false,
			"generation": 0,
			"hash":       "",
			"files":      []any{},
		}, nil
	}
	snap, err := r.configProvider.Load(ctx)
	if err != nil {
		return nil, err
	}
	names := make([]string, 0, len(snap.Files))
	for name := range snap.Files {
		names = append(names, name)
	}
	sort.Strings(names)
	files := make([]map[string]any, 0, len(names))
	for _, name := range names {
		files = append(files, map[string]any{"path": name, "bytes": len(snap.Files[name])})
	}
	return map[string]any{
		"provider":   r.configProvider.Name(),
		"configured": true,
		"generation": snap.Generation,
		"hash":       snap.Hash,
		"files":      files,
	}, nil
}

// ConfigExport returns the provider's documents as UTF-8 JSON text. It is a
// read-only export of the config media; secret values are not resolved.
func (r *Runtime) ConfigExport(ctx context.Context) (map[string]any, error) {
	if r.configProvider == nil {
		return map[string]any{
			"provider": "none", "configured": false, "files": map[string]string{},
		}, nil
	}
	bundle, err := r.configProvider.Export(ctx, ports.ExportOptions{
		WorkspaceID: r.configEnv.WorkspaceID, EnvironmentID: r.configEnv.EnvironmentID,
	})
	if err != nil {
		return nil, err
	}
	files := make(map[string]string, len(bundle.Documents))
	for name, raw := range bundle.Documents {
		files[name] = string(raw)
	}
	return map[string]any{
		"provider": r.configProvider.Name(), "configured": true, "files": files,
	}, nil
}

// ConfigStatus is the bounded config health projection (generation, provider
// capabilities, conflicts/writeback placeholders). v1 has no conflict store in
// the runtime, so those lists are explicitly empty rather than invented.
func (r *Runtime) ConfigStatus(ctx context.Context) (map[string]any, error) {
	inventory, err := r.ConfigInventory(ctx)
	if err != nil {
		return nil, err
	}
	caps := map[string]any{"watch": false, "writeback": false, "cas": false, "namespaces": false}
	if r.configProvider != nil {
		c := r.configProvider.Capabilities()
		caps = map[string]any{
			"watch": c.Watch, "writeback": c.Writeback, "cas": c.CAS,
			"namespaces": c.Namespaces,
		}
	}
	files, _ := inventory["files"].([]map[string]any)
	missing := make([]any, 0)
	if reporter, ok := r.configProvider.(interface {
		MissingFiles(context.Context) []string
	}); ok {
		for _, name := range reporter.MissingFiles(ctx) {
			missing = append(missing, name)
		}
	}
	return map[string]any{
		"provider":          inventory["provider"],
		"configured":        inventory["configured"],
		"generation":        inventory["generation"],
		"hash":              inventory["hash"],
		"file_count":        len(files),
		"capabilities":      caps,
		"conflicts":         []any{},
		"file_missing":      missing,
		"writeback_pending": false,
		"last_error":        "",
		"authoritative":     r.configProvider != nil,
	}, nil
}
