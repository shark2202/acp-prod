package app

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"time"

	config "acpprod/internal/config-reconciler"
	"acpprod/internal/ports"
)

// configSnapshotRecord is one durable committed generation: the metadata row in
// config_snapshot plus the raw document bundle stored in its files column.
type configSnapshotRecord struct {
	id         string
	generation uint64
	hash       string
	files      map[string][]byte
}

// recordConfigSnapshot persists the raw documents of a committed generation.
// It is called after projection succeeds but before CommitBundle mints the
// generation, so a history failure can still restore the previous media without
// leaving a snapshot row for a generation that never became live. Documents are
// stored verbatim (config text), never resolved secrets.
func (r *Runtime) recordConfigSnapshot(ctx context.Context, generation uint64, files map[string][]byte) error {
	if r.DB == nil {
		return errors.New("app: config snapshot store unavailable")
	}
	text := make(map[string]string, len(files))
	for name, raw := range files {
		text[name] = string(raw)
	}
	blob, err := json.Marshal(text)
	if err != nil {
		return fmt.Errorf("app: encode config snapshot: %w", err)
	}
	_, err = r.DB.ExecContext(ctx,
		`INSERT INTO config_snapshot
		   (id, workspace_id, environment_id, generation, hash, actor, surface, applied_at, files)
		 VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		configSnapshotID(r.configEnv, generation),
		r.configEnv.WorkspaceID, r.configEnv.EnvironmentID,
		generation, config.HashSnapshot(files), "", "api",
		time.Now().UTC().Format(time.RFC3339), string(blob))
	if err != nil {
		return fmt.Errorf("app: record config snapshot: %w", err)
	}
	return nil
}

// seedConfigGeneration restores the in-memory generation floor from durable
// history. Without it a restart would mint generation 1 again and collide with
// an already recorded snapshot.
func (r *Runtime) seedConfigGeneration(ctx context.Context) error {
	p, ok := r.configProvider.(*config.FileProvider)
	if !ok || r.DB == nil {
		return nil
	}
	var max sql.NullInt64
	err := r.DB.QueryRowContext(ctx,
		`SELECT MAX(generation) FROM config_snapshot
		  WHERE workspace_id = ? AND environment_id = ?`,
		r.configEnv.WorkspaceID, r.configEnv.EnvironmentID).Scan(&max)
	if err != nil {
		return fmt.Errorf("app: seed config generation: %w", err)
	}
	if max.Valid && max.Int64 > 0 {
		p.SeedGeneration(uint64(max.Int64))
	}
	return nil
}

// resolveRollbackSnapshot selects the source generation: an explicit target
// must exist in this workspace/environment, while the default is the newest
// recorded generation strictly older than the live one. The stored bundle is
// re-hashed before use so a tampered snapshot cannot be projected.
func (r *Runtime) resolveRollbackSnapshot(ctx context.Context, current uint64, toGeneration *uint64) (configSnapshotRecord, error) {
	if r.DB == nil {
		return configSnapshotRecord{}, &ports.Error{
			Code: "config_rollback_unavailable", Message: "config history is unavailable",
			HTTPStatus: 500,
		}
	}
	query := `SELECT id, generation, hash, files FROM config_snapshot
	           WHERE workspace_id = ? AND environment_id = ?`
	args := []any{r.configEnv.WorkspaceID, r.configEnv.EnvironmentID}
	if toGeneration != nil {
		query += ` AND generation = ?`
		args = append(args, *toGeneration)
	} else {
		if current == 0 {
			return configSnapshotRecord{}, configRollbackUnavailable()
		}
		query += ` AND generation < ? ORDER BY generation DESC LIMIT 1`
		args = append(args, current)
	}

	var rec configSnapshotRecord
	var blob string
	err := r.DB.QueryRowContext(ctx, query, args...).
		Scan(&rec.id, &rec.generation, &rec.hash, &blob)
	if errors.Is(err, sql.ErrNoRows) {
		if toGeneration != nil {
			return configSnapshotRecord{}, configSnapshotNotFound(*toGeneration)
		}
		return configSnapshotRecord{}, configRollbackUnavailable()
	}
	if err != nil {
		return configSnapshotRecord{}, err
	}
	var text map[string]string
	if err := json.Unmarshal([]byte(blob), &text); err != nil {
		return configSnapshotRecord{}, configSnapshotCorrupt(rec.generation)
	}
	files := make(map[string][]byte, len(text))
	for name, body := range text {
		files[name] = []byte(body)
	}
	if config.HashSnapshot(files) != rec.hash {
		return configSnapshotRecord{}, configSnapshotCorrupt(rec.generation)
	}
	rec.files = files
	return rec, nil
}

func configSnapshotID(env ports.EnvScope, generation uint64) string {
	return "snap_" + env.WorkspaceID + "_" + env.EnvironmentID + "_" + strconv.FormatUint(generation, 10)
}

func configSnapshotNotFound(generation uint64) error {
	return &ports.Error{
		Code:       "config_snapshot_not_found",
		Message:    fmt.Sprintf("config snapshot generation %d not found", generation),
		HTTPStatus: 404,
	}
}

func configRollbackUnavailable() error {
	return &ports.Error{
		Code:       "config_rollback_unavailable",
		Message:    "no previous committed config generation to roll back to",
		HTTPStatus: 409,
	}
}

func configSnapshotCorrupt(generation uint64) error {
	return &ports.Error{
		Code:       "config_snapshot_corrupt",
		Message:    fmt.Sprintf("config snapshot generation %d does not match its recorded content", generation),
		HTTPStatus: 409,
	}
}
