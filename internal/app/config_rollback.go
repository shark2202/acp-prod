package app

import (
	"context"
)

// ConfigRollback restores one previously committed config generation through
// the same validation, media-write and projection path as ConfigApply (replace
// mode). The default target is the newest recorded generation older than the
// live one; an explicit to_generation must exist in this workspace/environment.
//
// A rollback that changes the media is itself a new committed generation, so it
// gets a normal history row and a later rollback can return to it. A rollback
// whose content is already live is a no-op: no generation is minted and no
// duplicate snapshot is recorded.
func (r *Runtime) ConfigRollback(ctx context.Context, toGeneration *uint64) (map[string]any, error) {
	r.configApplyMu.Lock()
	defer r.configApplyMu.Unlock()

	if r.configProvider == nil || r.configRec == nil {
		return nil, configUnconfigured()
	}
	current, err := r.configProvider.Load(ctx)
	if err != nil {
		return nil, err
	}
	target, err := r.resolveRollbackSnapshot(ctx, current.Generation, toGeneration)
	if err != nil {
		return nil, err
	}
	out, err := r.configApplyLocked(ctx, target.files, configModeReplace, false)
	if err != nil {
		return nil, err
	}
	out["rollback"] = true
	out["source_generation"] = target.generation
	out["previous_generation"] = current.Generation
	return out, nil
}
