package app

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"acpprod/internal/ports"
)

// Config-conflict persistence (FR-CFG7). Conflicts live beside the runtime
// state under <config_root>/.acp-prod/conflicts, which the file provider skips
// while walking the document tree (provider.readFS ignores dot directories).
//
// Guarantees, stated precisely:
//   - A conflict record preserves the losing file-side snapshot and the
//     committed store-side document; it is written after the failed CAS
//     transaction has rolled back, so it can never make a rejected bundle
//     partially visible.
//   - Recording is not atomic with the apply attempt: a crash between the
//     rollback and the record write leaves no record, which is surfaced as
//     "conflict record failed" while the request still returns 409.
//   - Resolution is not atomic across the media write, the store projection,
//     and the conflict file update. take_file reuses the ordinary apply path
//     (validate -> write -> project -> history -> generation) and only marks
//     the conflict resolved after that path reports success; a crash before the
//     mark leaves the conflict open and a retry is safe.
const (
	configConflictDir       = "conflicts"
	configConflictOpenLimit = 200
)

const (
	configStrategyTakeFile = "take_file"
	configStrategyTakeAPI  = "take_api"
)

// configConflictRecord is the on-disk JSON form. Documents are stored as raw
// config text, never resolved secret values.
type configConflictRecord struct {
	ID                 string            `json:"id"`
	WorkspaceID        string            `json:"workspace_id"`
	EnvironmentID      string            `json:"environment_id"`
	Key                string            `json:"key"`
	Kind               string            `json:"kind"`
	FilePath           string            `json:"file_path"`
	FileHash           string            `json:"file_hash"`
	ExpectedGeneration uint64            `json:"expected_generation"`
	CurrentGeneration  uint64            `json:"current_generation"`
	ProviderGeneration uint64            `json:"provider_generation,omitempty"`
	Conditional        bool              `json:"conditional,omitempty"`
	LosingFiles        map[string]string `json:"losing_files"`
	CurrentDocument    json.RawMessage   `json:"current_document,omitempty"`
	CreatedAt          string            `json:"created_at"`
	Status             string            `json:"status"`
	Strategy           string            `json:"strategy,omitempty"`
	ResolvedAt         string            `json:"resolved_at,omitempty"`
}

// RecordConfigConflict implements config.ConflictRecorder. It persists the
// losing file snapshot and the committed current document for one key. An
// existing open conflict for the same (workspace, environment, kind, key) is
// replaced: the newest lost attempt is the one an operator resolves.
func (r *Runtime) RecordConfigConflict(ctx context.Context, c ports.ConfigConflict) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	dir := r.configConflictStoreDir()
	if dir == "" {
		// No file config media means no file-side CAS can exist; nothing to do.
		return nil
	}
	if c.Key == "" || c.Kind == "" || c.FilePath == "" {
		return errors.New("app: config conflict requires key, kind and file path")
	}
	created := c.CreatedAt
	if created.IsZero() {
		created = time.Now().UTC()
	}
	losing := make(map[string]string, len(c.LosingFiles))
	for name, raw := range c.LosingFiles {
		losing[name] = string(raw)
	}
	rec := configConflictRecord{
		ID:                 "cf_" + newConflictID(),
		WorkspaceID:        r.configEnv.WorkspaceID,
		EnvironmentID:      r.configEnv.EnvironmentID,
		Key:                c.Key,
		Kind:               c.Kind,
		FilePath:           c.FilePath,
		FileHash:           c.FileHash,
		ExpectedGeneration: c.ExpectedGeneration,
		CurrentGeneration:  c.CurrentGeneration,
		ProviderGeneration: c.ProviderGeneration,
		Conditional:        c.Conditional,
		LosingFiles:        losing,
		CurrentDocument:    json.RawMessage(c.CurrentDocument),
		CreatedAt:          created.UTC().Format(time.RFC3339Nano),
		Status:             "open",
	}
	raw, err := json.MarshalIndent(rec, "", "  ")
	if err != nil {
		return fmt.Errorf("app: encode config conflict: %w", err)
	}
	if err := os.MkdirAll(dir, 0o750); err != nil {
		return fmt.Errorf("app: create conflict dir: %w", err)
	}
	return writeStateFileAtomic(filepath.Join(dir, conflictFileName("open", rec)), raw, 0o600)
}

// openConfigConflicts returns the open conflict records, newest first. It is
// the status projection's source: metadata only, never document bodies.
func (r *Runtime) openConfigConflicts(ctx context.Context) ([]configConflictRecord, error) {
	dir := r.configConflictStoreDir()
	if dir == "" {
		return nil, nil
	}
	entries, err := os.ReadDir(dir)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("app: read conflict dir: %w", err)
	}
	byKey := make(map[string]int)
	out := make([]configConflictRecord, 0)
	for _, entry := range entries {
		if entry.IsDir() || !strings.HasPrefix(entry.Name(), "open_") || !strings.HasSuffix(entry.Name(), ".json") {
			continue
		}
		if len(out) >= configConflictOpenLimit {
			break
		}
		raw, err := os.ReadFile(filepath.Join(dir, entry.Name()))
		if err != nil {
			return nil, fmt.Errorf("app: read conflict %s: %w", entry.Name(), err)
		}
		var rec configConflictRecord
		if err := json.Unmarshal(raw, &rec); err != nil {
			return nil, fmt.Errorf("app: decode conflict %s: %w", entry.Name(), err)
		}
		if rec.Status != "open" {
			continue
		}
		// One open conflict per logical key: newest record wins.
		id := rec.Kind + "\x00" + rec.Key
		if i, ok := byKey[id]; ok {
			if rec.CreatedAt > out[i].CreatedAt {
				out[i] = rec
			}
			continue
		}
		byKey[id] = len(out)
		out = append(out, rec)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].CreatedAt > out[j].CreatedAt })
	return out, nil
}

// findOpenConfigConflict returns the newest open conflict for key.
func (r *Runtime) findOpenConfigConflict(ctx context.Context, key string) (configConflictRecord, string, error) {
	dir := r.configConflictStoreDir()
	if dir == "" {
		return configConflictRecord{}, "", nil
	}
	recs, err := r.openConfigConflicts(ctx)
	if err != nil {
		return configConflictRecord{}, "", err
	}
	for _, rec := range recs {
		if rec.Key == key {
			return rec, filepath.Join(dir, conflictFileName("open", rec)), nil
		}
	}
	return configConflictRecord{}, "", nil
}

// markConfigConflictResolved moves the open record to a resolved record. The
// resolved file is written before the open file is removed; if the removal
// fails the caller gets an explicit error and the conflict remains visible.
func (r *Runtime) markConfigConflictResolved(openPath string, rec configConflictRecord, strategy string) error {
	rec.Status = "resolved"
	rec.Strategy = strategy
	rec.ResolvedAt = time.Now().UTC().Format(time.RFC3339Nano)
	raw, err := json.MarshalIndent(rec, "", "  ")
	if err != nil {
		return fmt.Errorf("app: encode resolved conflict: %w", err)
	}
	dir := filepath.Dir(openPath)
	target := filepath.Join(dir, conflictFileName("resolved", rec)+"_"+newConflictID())
	if err := writeStateFileAtomic(target, raw, 0o600); err != nil {
		return err
	}
	if err := os.Remove(openPath); err != nil {
		return fmt.Errorf("app: remove open conflict: %w", err)
	}
	return nil
}

// ConfigResolve settles one open conflict. take_file rewrites the recorded
// file-side document through the normal apply path (so validation, projection,
// history and generation all behave exactly like an operator apply). take_api
// leaves the committed store rows untouched and, when the provider advertises
// writeback, restores the committed document into the media. Both strategies
// refuse with 409 when the resource generation has moved past the recorded
// conflict, so a resolution never silently clobbers a newer write.
func (r *Runtime) ConfigResolve(ctx context.Context, key, strategy string) (map[string]any, error) {
	if key == "" {
		return nil, &ports.Error{Code: "validation_failed", Message: "key is required", HTTPStatus: 422, Pointers: []string{"/key"}}
	}
	if strategy != configStrategyTakeFile && strategy != configStrategyTakeAPI {
		return nil, &ports.Error{Code: "validation_failed", Message: "strategy must be take_file or take_api", HTTPStatus: 422, Pointers: []string{"/strategy"}}
	}
	r.configApplyMu.Lock()
	defer r.configApplyMu.Unlock()

	if r.configProvider == nil || r.configRec == nil {
		return nil, configUnconfigured()
	}
	conflict, openPath, err := r.findOpenConfigConflict(ctx, key)
	if err != nil {
		return nil, err
	}
	if conflict.ID == "" {
		return nil, &ports.Error{
			Code: "not_found", HTTPStatus: 404,
			Message: "no open config conflict for key " + key,
		}
	}
	if conflict.WorkspaceID != r.configEnv.WorkspaceID || conflict.EnvironmentID != r.configEnv.EnvironmentID {
		return nil, &ports.Error{
			Code: "not_found", HTTPStatus: 404,
			Message: "no open config conflict for key " + key,
		}
	}
	if !conflict.Conditional {
		currentGen, err := r.resourceGeneration(ctx, conflict.Kind, conflict.Key)
		if err != nil {
			return nil, err
		}
		if currentGen != conflict.CurrentGeneration {
			return nil, &ports.Error{
				Code: "config_conflict", HTTPStatus: 409,
				Message: fmt.Sprintf("conflict is stale: resource %s/%s is at generation %d, recorded %d; apply or reopen before resolving",
					conflict.Kind, conflict.Key, currentGen, conflict.CurrentGeneration),
			}
		}
	}
	if conflict.ProviderGeneration > 0 {
		snap, err := r.configProvider.Load(ctx)
		if err != nil {
			return nil, err
		}
		if snap.Generation != conflict.ProviderGeneration {
			return nil, &ports.Error{
				Code: "config_conflict", HTTPStatus: 409,
				Message: fmt.Sprintf("conflict is stale: config media is at generation %d, recorded %d",
					snap.Generation, conflict.ProviderGeneration),
			}
		}
	}

	out := map[string]any{"resolved": true, "key": key, "strategy": strategy, "writeback": false}
	switch strategy {
	case configStrategyTakeFile:
		raw, ok := conflict.LosingFiles[conflict.FilePath]
		if !ok {
			return nil, &ports.Error{
				Code: "config_conflict", HTTPStatus: 409,
				Message: "recorded losing version is missing file " + conflict.FilePath,
			}
		}
		applied, err := r.configApplyLocked(ctx, map[string][]byte{conflict.FilePath: []byte(raw)}, configModeMerge, false)
		if err != nil {
			return nil, err
		}
		for k, v := range applied {
			out[k] = v
		}
	case configStrategyTakeAPI:
		if r.configProvider.Capabilities().Writeback && len(conflict.CurrentDocument) > 0 {
			current, err := r.configProvider.Load(ctx)
			if err != nil {
				return nil, err
			}
			merged, err := mergeConflictDocument(current.Files, conflict.FilePath, conflict.CurrentDocument)
			if err != nil {
				return nil, &ports.Error{
					Code: "config_conflict", HTTPStatus: 409,
					Message: "recorded current version is unusable: " + err.Error(),
				}
			}
			writer, ok := r.configProvider.(ports.ConfigBundleWriter)
			if !ok {
				return nil, &ports.Error{
					Code: "service_unavailable", HTTPStatus: 501,
					Message: "config provider advertises writeback but cannot write bundles",
				}
			}
			next := make(map[string][]byte, len(current.Files)+1)
			for name, raw := range current.Files {
				next[name] = raw
			}
			next[conflict.FilePath] = merged
			// Write the winner back without re-running the reconciler: the store
			// already holds the winner for this key, and re-projecting the whole
			// file would also rewrite every other item in it from the file,
			// which is not "keep committed DB state".
			if bytes.Equal(current.Files[conflict.FilePath], merged) {
				// Retry after an earlier writeback: the media already matches.
				// Do not mint another generation for an unchanged snapshot.
				out["applied"] = true
				out["generation"] = current.Generation
				out["hash"] = current.Hash
				out["changed"] = false
				out["writeback"] = true
				break
			}
			if err := writer.WriteBundle(ctx, next); err != nil {
				return nil, err
			}
			if err := r.recordConfigSnapshot(ctx, current.Generation+1, next); err != nil {
				restoreErr := writer.WriteBundle(ctx, current.Files)
				if restoreErr != nil {
					return nil, &ports.Error{
						Code: "config_apply_failed", HTTPStatus: 422,
						Message: "conflict writeback failed and the previous media restore failed: " + restoreErr.Error(),
					}
				}
				return nil, err
			}
			writer.CommitBundle()
			snap, err := r.configProvider.Load(ctx)
			if err != nil {
				return nil, err
			}
			r.setAppliedConfigHash(snap.Hash)
			out["applied"] = true
			out["generation"] = snap.Generation
			out["hash"] = snap.Hash
			out["changed"] = true
			out["writeback"] = true
		} else {
			// No writable media: keep the committed store rows and record the
			// resolution only. Never claim a writeback that did not happen.
			snap, err := r.configProvider.Load(ctx)
			if err != nil {
				return nil, err
			}
			out["applied"] = true
			out["generation"] = snap.Generation
			out["hash"] = snap.Hash
			out["changed"] = false
		}
	}
	if err := r.markConfigConflictResolved(openPath, conflict, strategy); err != nil {
		return nil, err
	}
	return out, nil
}

// resourceGeneration reads the committed generation of one resource. A missing
// row is generation 0, matching the reconciler's create baseline.
func (r *Runtime) resourceGeneration(ctx context.Context, kind, key string) (uint64, error) {
	if r.ResourceStore == nil {
		return 0, nil
	}
	ref := ports.ResourceRef{
		WorkspaceID: r.configEnv.WorkspaceID, EnvironmentID: r.configEnv.EnvironmentID,
		Kind: kind, Key: key,
	}
	res, err := r.ResourceStore.Get(ctx, ref)
	if errors.Is(err, ports.ErrNotFound) {
		return 0, nil
	}
	if err != nil {
		return 0, err
	}
	return res.Generation, nil
}

// mergeConflictDocument folds the committed resource document into the
// recorded file. An ItemsFile keeps its other items and replaces only the
// matching item; a legacy single document is replaced whole. The replacement
// is the full committed document (kind/key/spec/name/labels), so a later
// projection of the file cannot revert fields the API winner changed.
func mergeConflictDocument(files map[string][]byte, filePath string, currentDoc []byte) ([]byte, error) {
	var cur map[string]any
	if err := json.Unmarshal(currentDoc, &cur); err != nil {
		return nil, fmt.Errorf("invalid current document: %w", err)
	}
	key, _ := cur["key"].(string)
	raw, ok := files[filePath]
	if !ok {
		return json.Marshal(cur)
	}
	var probe map[string]json.RawMessage
	if err := json.Unmarshal(raw, &probe); err != nil {
		return nil, fmt.Errorf("invalid file %s: %w", filePath, err)
	}
	if _, hasItems := probe["items"]; hasItems {
		if _, hasKind := probe["kind"]; !hasKind {
			var envelope struct {
				Version int              `json:"version"`
				Items   []map[string]any `json:"items"`
			}
			if err := json.Unmarshal(raw, &envelope); err != nil {
				return nil, fmt.Errorf("invalid items file %s: %w", filePath, err)
			}
			// Items carry no kind; every other committed field is preserved.
			item := make(map[string]any, len(cur))
			for k, v := range cur {
				if k == "kind" {
					continue
				}
				item[k] = v
			}
			found := false
			for i, existing := range envelope.Items {
				if k, _ := existing["key"].(string); k == key {
					envelope.Items[i] = item
					found = true
					break
				}
			}
			if !found {
				envelope.Items = append(envelope.Items, item)
			}
			if envelope.Version == 0 {
				envelope.Version = 1
			}
			return json.Marshal(envelope)
		}
	}
	return json.Marshal(cur)
}

func (r *Runtime) configConflictStoreDir() string {
	if r.configDir == "" {
		return ""
	}
	return filepath.Join(r.configDir, ".acp-prod", configConflictDir)
}

// conflictFileName is stable per logical key: one open record per key.
func conflictFileName(prefix string, rec configConflictRecord) string {
	sum := sha256.Sum256([]byte(rec.WorkspaceID + "\x00" + rec.EnvironmentID + "\x00" + rec.Kind + "\x00" + rec.Key))
	return prefix + "_" + hex.EncodeToString(sum[:8]) + ".json"
}

func newConflictID() string {
	var buf [8]byte
	if _, err := rand.Read(buf[:]); err != nil {
		// crypto/rand failure is not recoverable; the timestamp keeps ids
		// distinct within this process rather than blocking conflict capture.
		return fmt.Sprintf("%d", time.Now().UnixNano())
	}
	return hex.EncodeToString(buf[:])
}

// writeStateFileAtomic writes runtime state outside the config document tree
// without exposing a partial file (tmp -> fsync -> rename).
func writeStateFileAtomic(target string, data []byte, mode os.FileMode) error {
	if err := os.MkdirAll(filepath.Dir(target), 0o750); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(filepath.Dir(target), ".acp-conflict-*.tmp")
	if err != nil {
		return err
	}
	tmpName := tmp.Name()
	defer func() {
		if tmpName != "" {
			_ = os.Remove(tmpName)
		}
	}()
	if _, err := tmp.Write(data); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Chmod(mode); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Sync(); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	if err := os.Rename(tmpName, target); err != nil {
		return err
	}
	tmpName = ""
	return nil
}
