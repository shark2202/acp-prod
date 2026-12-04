package app

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"path/filepath"
	"sort"
	"strconv"
	"strings"

	"acpprod/internal/ports"
	sentinolevaluator "acpprod/internal/sentinel-evaluator"
)

const (
	configModeMerge   = "merge"
	configModeReplace = "replace"
)

// configPlan is one validated candidate bundle plus the diff against the
// currently committed media snapshot.
type configPlan struct {
	mode      string
	current   ports.Snapshot
	candidate map[string][]byte
	files     []string
	changes   configChanges
}

type configChanges struct {
	added   []string
	updated []string
	removed []string
}

func (c configChanges) any() bool {
	return len(c.added)+len(c.updated)+len(c.removed) > 0
}

func (c configChanges) asMap() map[string]any {
	return map[string]any{
		"added":   c.added,
		"updated": c.updated,
		"removed": c.removed,
	}
}

func configUnconfigured() error {
	return &ports.Error{
		Code:       "service_unavailable",
		Message:    "config is not configured",
		HTTPStatus: 501,
	}
}

func normalizeConfigMode(mode string) (string, error) {
	switch mode {
	case "":
		return configModeMerge, nil
	case configModeMerge, configModeReplace:
		return mode, nil
	default:
		return "", &ports.Error{
			Code:       "validation_failed",
			Message:    "mode must be merge or replace",
			HTTPStatus: 422,
			Pointers:   []string{"/mode"},
		}
	}
}

// ConfigValidate validates a candidate bundle without writing. The candidate
// is the supplied files overlaid on the current snapshot for merge, or exactly
// the supplied set for replace. It returns the current generation, not a new
// one: nothing is committed.
func (r *Runtime) ConfigValidate(ctx context.Context, files map[string][]byte, mode string) (map[string]any, error) {
	r.configApplyMu.Lock()
	defer r.configApplyMu.Unlock()

	plan, err := r.planConfigChange(ctx, files, mode)
	if err != nil {
		return nil, err
	}
	return map[string]any{
		"valid":        true,
		"mode":         plan.mode,
		"files":        plan.files,
		"generation":   plan.current.Generation,
		"would_change": plan.changes.any(),
		"changes":      plan.changes.asMap(),
	}, nil
}

// ConfigApply validates and, unless dryRun is set, commits the candidate bundle
// through the provider's writable media and projects it with ApplyConfig. If
// projection fails the previous bundle is restored and re-projected before the
// error is returned. On success a durable history row for the new generation is
// written before the generation is minted, so every live generation has a
// rollback point.
func (r *Runtime) ConfigApply(ctx context.Context, files map[string][]byte, mode string, dryRun bool) (map[string]any, error) {
	return r.ConfigApplyIf(ctx, files, mode, dryRun, nil)
}

// ConfigApplyIf is ConfigApply with an optional optimistic-write generation.
// The generation is checked under configApplyMu after the candidate snapshot is
// loaded, so a concurrent writer that already advanced the snapshot loses with
// a preserved config_conflict instead of silently overwriting it.
func (r *Runtime) ConfigApplyIf(ctx context.Context, files map[string][]byte, mode string, dryRun bool, expectedGeneration *uint64) (map[string]any, error) {
	r.configApplyMu.Lock()
	defer r.configApplyMu.Unlock()
	return r.configApplyLockedIf(ctx, files, mode, dryRun, expectedGeneration)
}

// configApplyLocked is ConfigApply under an already-held configApplyMu. The
// rollback path uses it so selecting a source generation and applying it are
// one critical section.
func (r *Runtime) configApplyLocked(ctx context.Context, files map[string][]byte, mode string, dryRun bool) (map[string]any, error) {
	return r.configApplyLockedIf(ctx, files, mode, dryRun, nil)
}

func (r *Runtime) configApplyLockedIf(ctx context.Context, files map[string][]byte, mode string, dryRun bool, expectedGeneration *uint64) (map[string]any, error) {
	plan, err := r.planConfigChange(ctx, files, mode)
	if err != nil {
		return nil, err
	}
	if expectedGeneration != nil && plan.current.Generation != *expectedGeneration {
		if err := r.recordGenerationConflict(ctx, plan, *expectedGeneration); err != nil {
			return nil, err
		}
		return nil, &ports.Error{
			Code:       "config_conflict",
			Message:    fmt.Sprintf("config generation is %d, expected %d", plan.current.Generation, *expectedGeneration),
			HTTPStatus: 409,
		}
	}
	preview := map[string]any{
		"valid":        true,
		"dry_run":      dryRun,
		"mode":         plan.mode,
		"files":        plan.files,
		"generation":   plan.current.Generation,
		"would_change": plan.changes.any(),
		"changes":      plan.changes.asMap(),
	}
	if dryRun {
		preview["applied"] = false
		return preview, nil
	}

	writer, ok := r.configProvider.(ports.ConfigBundleWriter)
	if !ok {
		return nil, &ports.Error{
			Code:       "service_unavailable",
			Message:    "config provider does not support bundle writes",
			HTTPStatus: 501,
		}
	}
	if !plan.changes.any() {
		// Same snapshot: ApplyConfig is idempotent, no generation is minted.
		if err := r.ApplyConfig(ctx); err != nil {
			return nil, err
		}
		snap, err := r.configProvider.Load(ctx)
		if err != nil {
			return nil, err
		}
		return map[string]any{
			"applied":      true,
			"valid":        true,
			"dry_run":      false,
			"mode":         plan.mode,
			"files":        plan.files,
			"generation":   snap.Generation,
			"hash":         snap.Hash,
			"changed":      false,
			"would_change": false,
			"changes":      plan.changes.asMap(),
		}, nil
	}

	if err := writer.WriteBundle(ctx, plan.candidate); err != nil {
		return nil, err
	}
	if err := r.ApplyConfig(ctx); err != nil {
		// Compensate: restore the previous document set and re-project it. The
		// file media is all-or-nothing; projection side effects are re-driven
		// through the same reconciler path.
		restoreErr := writer.WriteBundle(ctx, plan.current.Files)
		var reprojectErr error
		if restoreErr == nil {
			reprojectErr = r.ApplyConfig(ctx)
		}
		return nil, configApplyFailed(err, restoreErr, reprojectErr)
	}
	// Persist the history row before minting the generation. A failed insert is
	// compensated like a failed projection, so a reported success always has a
	// rollback point and a failed one never leaves a partial generation.
	if err := r.recordConfigSnapshot(ctx, plan.current.Generation+1, plan.candidate); err != nil {
		restoreErr := writer.WriteBundle(ctx, plan.current.Files)
		var reprojectErr error
		if restoreErr == nil {
			reprojectErr = r.ApplyConfig(ctx)
		}
		return nil, configApplyFailed(err, restoreErr, reprojectErr)
	}
	writer.CommitBundle()

	snap, err := r.configProvider.Load(ctx)
	if err != nil {
		return nil, err
	}
	return map[string]any{
		"applied":      true,
		"valid":        true,
		"dry_run":      false,
		"mode":         plan.mode,
		"files":        plan.files,
		"generation":   snap.Generation,
		"hash":         snap.Hash,
		"changed":      true,
		"would_change": true,
		"changes":      plan.changes.asMap(),
	}, nil
}

func configApplyFailed(cause, restoreErr, reprojectErr error) error {
	msg := "config apply failed; previous bundle restored"
	if restoreErr != nil {
		msg = "config apply failed; previous bundle restore failed"
	}
	if reprojectErr != nil {
		msg += "; re-projection failed"
	}
	return &ports.Error{
		Code:       "config_apply_failed",
		Message:    msg + ": " + cause.Error(),
		HTTPStatus: 422,
	}
}

// planConfigChange loads the committed snapshot, builds the candidate, and
// validates it before any media write. Callers hold configApplyMu.
func (r *Runtime) planConfigChange(ctx context.Context, files map[string][]byte, mode string) (*configPlan, error) {
	if r.configProvider == nil || r.configRec == nil {
		return nil, configUnconfigured()
	}
	normalized, err := normalizeConfigMode(mode)
	if err != nil {
		return nil, err
	}
	current, err := r.configProvider.Load(ctx)
	if err != nil {
		return nil, err
	}
	candidate := make(map[string][]byte, len(current.Files)+len(files))
	if normalized == configModeMerge {
		for name, raw := range current.Files {
			candidate[name] = raw
		}
	}
	for name, raw := range files {
		candidate[name] = raw
	}
	if err := r.validateConfigCandidate(ctx, candidate); err != nil {
		return nil, err
	}
	names := make([]string, 0, len(candidate))
	for name := range candidate {
		names = append(names, name)
	}
	sort.Strings(names)
	return &configPlan{
		mode:      normalized,
		current:   current,
		candidate: candidate,
		files:     names,
		changes:   diffConfigFiles(current.Files, candidate),
	}, nil
}

// validateConfigCandidate runs the generic schema/reference pipeline over the
// resource documents and validates the projection-only documents with the same
// envelope shapes ApplyConfig consumes. Trigger schedules are semantic checks
// the SchemaRegistry does not cover, so they are parsed by the scheduler's own
// rules before anything is written.
func (r *Runtime) validateConfigCandidate(ctx context.Context, files map[string][]byte) error {
	notifierPlugins := notifierKeysFromPluginsDoc(files)
	if r != nil {
		if keys, err := r.registeredNotifierKeys(ctx); err != nil {
			return err
		} else {
			notifierPlugins = append(notifierPlugins, keys...)
		}
	}
	resourceFiles := make(map[string][]byte, len(files))
	for name, raw := range files {
		base := filepath.Base(name)
		if configGlobalFiles[base] {
			// Startup-only global settings (FR-CFG12) are not resources and
			// are parsed by cmd/server before the runtime exists.
			continue
		}
		if configProjectionOnlyFiles[base] {
			if err := r.validateProjectionDocument(name, raw, notifierPlugins); err != nil {
				return err
			}
			continue
		}
		resourceFiles[name] = raw
	}
	if err := r.configRec.ValidateSnapshot(ctx, resourceFiles); err != nil {
		return err
	}
	for name, raw := range files {
		if filepath.Base(name) == "triggers.json" {
			if err := r.validateTriggerFile(name, raw); err != nil {
				return err
			}
		}
	}
	return nil
}

type triggerDef struct {
	Key  string         `json:"key"`
	Name string         `json:"name"`
	Spec map[string]any `json:"spec"`
}

func (r *Runtime) validateTriggerFile(name string, raw []byte) error {
	if r.Scheduler == nil {
		return nil
	}
	var probe map[string]json.RawMessage
	if err := json.Unmarshal(raw, &probe); err != nil {
		return configDocumentInvalid(name, "invalid JSON: "+err.Error(), "")
	}
	var defs []triggerDef
	itemsMode := false
	if _, ok := probe["items"]; ok {
		itemsMode = true
		var envelope struct {
			Items []triggerDef `json:"items"`
		}
		if err := json.Unmarshal(raw, &envelope); err != nil {
			return configDocumentInvalid(name, "invalid JSON: "+err.Error(), "")
		}
		defs = envelope.Items
	} else {
		var doc triggerDef
		if err := json.Unmarshal(raw, &doc); err != nil {
			return configDocumentInvalid(name, "invalid JSON: "+err.Error(), "")
		}
		defs = []triggerDef{doc}
	}
	for i, def := range defs {
		body := make(map[string]any, len(def.Spec)+2)
		for k, v := range def.Spec {
			body[k] = v
		}
		body["key"] = def.Key
		if def.Name != "" {
			body["name"] = def.Name
		}
		if err := r.Scheduler.ValidateTrigger(body); err != nil {
			base := "/files/" + escapeJSONPointer(name)
			if itemsMode {
				base += "/items/" + strconv.Itoa(i)
			}
			return prefixConfigInvalid(err, base)
		}
	}
	return nil
}

// validateProjectionDocument checks documents that never reach the generic
// reconciler. The shapes mirror the projections in ApplyConfig and docs/14.
// notifierPlugins is the union of already-registered kind=notifier keys and
// plugins declared by the same candidate bundle.
func (r *Runtime) validateProjectionDocument(name string, raw []byte, notifierPlugins []string) error {
	switch filepath.Base(name) {
	case "supervision.json":
		var doc struct {
			Version  *int                      `json:"version"`
			Defaults map[string]any            `json:"defaults"`
			Sessions map[string]map[string]any `json:"sessions"`
		}
		if err := json.Unmarshal(raw, &doc); err != nil {
			return configDocumentInvalid(name, "invalid JSON: "+err.Error(), "")
		}
		if doc.Version == nil || *doc.Version != 1 {
			return configDocumentInvalid(name, "version must be 1", "/version")
		}
		if doc.Defaults != nil {
			if err := sentinolevaluator.ValidatePolicyBody(doc.Defaults, notifierPlugins); err != nil {
				return prefixConfigInvalid(err, "/files/"+escapeJSONPointer(name)+"/defaults")
			}
		}
		for sid, policy := range doc.Sessions {
			if policy == nil {
				return configDocumentInvalid(name, "session policy must be an object",
					"/sessions/"+escapeJSONPointer(sid))
			}
			if err := sentinolevaluator.ValidatePolicyBody(policy, notifierPlugins); err != nil {
				return prefixConfigInvalid(err,
					"/files/"+escapeJSONPointer(name)+"/sessions/"+escapeJSONPointer(sid))
			}
		}
		return nil
	case "plugins.json":
		var doc struct {
			Version *int             `json:"version"`
			Plugins []map[string]any `json:"plugins"`
		}
		if err := json.Unmarshal(raw, &doc); err != nil {
			return configDocumentInvalid(name, "invalid JSON: "+err.Error(), "")
		}
		if doc.Version == nil || *doc.Version != 1 {
			return configDocumentInvalid(name, "version must be 1", "/version")
		}
		if doc.Plugins == nil {
			return configDocumentInvalid(name, "plugins must be an array", "/plugins")
		}
		for i, plugin := range doc.Plugins {
			base := "/plugins/" + strconv.Itoa(i)
			if plugin == nil {
				return configDocumentInvalid(name, "plugin must be an object", base)
			}
			if key, _ := plugin["key"].(string); key == "" {
				return configDocumentInvalid(name, "key must be a non-empty string", base+"/key")
			}
			if kind, _ := plugin["kind"].(string); kind == "" {
				return configDocumentInvalid(name, "kind must be a non-empty string", base+"/kind")
			}
			integration, _ := plugin["integration"].(string)
			if integration == "" {
				integration = "process"
			}
			switch integration {
			case "builtin", "source", "process":
			default:
				return configDocumentInvalid(name, "integration must be builtin|source|process", base+"/integration")
			}
			if integration == "process" {
				entry, _ := plugin["entrypoint"].([]any)
				if len(entry) == 0 {
					return configDocumentInvalid(name, "process plugin requires entrypoint argv", base+"/entrypoint")
				}
			}
		}
		return nil
	case "bindings.json":
		var doc struct {
			Version *int `json:"version"`
			Items   []struct {
				Key  string         `json:"key"`
				Name string         `json:"name"`
				Spec map[string]any `json:"spec"`
			} `json:"items"`
		}
		if err := json.Unmarshal(raw, &doc); err != nil {
			return configDocumentInvalid(name, "invalid JSON: "+err.Error(), "")
		}
		if doc.Version == nil || *doc.Version != 1 {
			return configDocumentInvalid(name, "version must be 1", "/version")
		}
		if doc.Items == nil {
			return configDocumentInvalid(name, "items must be an array", "/items")
		}
		for i, item := range doc.Items {
			base := "/items/" + strconv.Itoa(i)
			if item.Key == "" {
				return configDocumentInvalid(name, "key must be a non-empty string", base+"/key")
			}
			if item.Spec == nil {
				return configDocumentInvalid(name, "spec must be an object", base+"/spec")
			}
			if channel, _ := item.Spec["channel"].(string); channel == "" {
				return configDocumentInvalid(name, "spec.channel is required", base+"/spec/channel")
			}
			if session, _ := item.Spec["session"].(string); session == "" {
				return configDocumentInvalid(name, "spec.session is required", base+"/spec/session")
			}
		}
		return nil
	}
	return nil
}

// notifierKeysFromPluginsDoc extracts kind=notifier keys declared by the
// candidate plugins.json, so a bundle may reference a plugin it also installs.
func notifierKeysFromPluginsDoc(files map[string][]byte) []string {
	var keys []string
	for name, raw := range files {
		if filepath.Base(name) != "plugins.json" {
			continue
		}
		var doc struct {
			Plugins []map[string]any `json:"plugins"`
		}
		if json.Unmarshal(raw, &doc) != nil {
			continue // the plugins document validator reports the syntax error
		}
		for _, plugin := range doc.Plugins {
			if kind, _ := plugin["kind"].(string); kind != "notifier" {
				continue
			}
			if key, _ := plugin["key"].(string); key != "" {
				keys = append(keys, key)
			}
		}
	}
	return keys
}

// registeredNotifierKeys reads the installed kind=notifier plugin registry for
// the runtime's own scope.
func (r *Runtime) registeredNotifierKeys(ctx context.Context) ([]string, error) {
	if r == nil || r.DB == nil {
		return nil, nil
	}
	rows, err := r.DB.QueryContext(ctx,
		`SELECT key FROM plugin WHERE workspace_id = ? AND environment_id = ? AND kind = 'notifier' ORDER BY key`,
		r.configEnv.WorkspaceID, r.configEnv.EnvironmentID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var keys []string
	for rows.Next() {
		var key string
		if err := rows.Scan(&key); err != nil {
			return nil, err
		}
		keys = append(keys, key)
	}
	return keys, rows.Err()
}

// configDocumentInvalid builds a config_invalid(422) with a JSON Pointer that
// names both the submitted file and the failing field.
func configDocumentInvalid(name, msg, pointer string) error {
	return &ports.Error{
		Code:       "config_invalid",
		Message:    msg,
		HTTPStatus: 422,
		Pointers:   []string{"/files/" + escapeJSONPointer(name) + pointer},
	}
}

// prefixConfigInvalid re-codes a validation error as config_invalid(422) and
// rebases its pointers under base, matching the reconciler's apply surface.
func prefixConfigInvalid(err error, base string) error {
	var pe *ports.Error
	if !errors.As(err, &pe) {
		return &ports.Error{Code: "config_invalid", Message: err.Error(), HTTPStatus: 422, Pointers: []string{base}}
	}
	out := *pe
	out.Code = "config_invalid"
	out.HTTPStatus = 422
	if len(pe.Pointers) == 0 {
		out.Pointers = []string{base}
	} else {
		pts := make([]string, len(pe.Pointers))
		for i, p := range pe.Pointers {
			pts[i] = base + p
		}
		out.Pointers = pts
	}
	return &out
}

func escapeJSONPointer(s string) string {
	s = strings.ReplaceAll(s, "~", "~0")
	return strings.ReplaceAll(s, "/", "~1")
}

func diffConfigFiles(current, candidate map[string][]byte) configChanges {
	changes := configChanges{added: []string{}, updated: []string{}, removed: []string{}}
	for name, raw := range candidate {
		old, ok := current[name]
		switch {
		case !ok:
			changes.added = append(changes.added, name)
		case !bytes.Equal(old, raw):
			changes.updated = append(changes.updated, name)
		}
	}
	for name := range current {
		if _, ok := candidate[name]; !ok {
			changes.removed = append(changes.removed, name)
		}
	}
	sort.Strings(changes.added)
	sort.Strings(changes.updated)
	sort.Strings(changes.removed)
	return changes
}

// configKindForFile mirrors the reconciler's file-kind mapping for the
// optimistic-write conflict record. The record is written only after the
// conditional apply has been rejected, so it can never make the rejected
// candidate visible.
var configKindForFile = map[string]string{
	"agents.json":       "agent",
	"senders.json":      "sender",
	"sender-pools.json": "sender_pool",
	"triggers.json":     "trigger",
	"webhooks.json":     "webhook",
	"channels.json":     "channel",
	"bindings.json":     "binding",
	"sessions.json":     "session",
}

func (r *Runtime) recordGenerationConflict(ctx context.Context, plan *configPlan, expected uint64) error {
	changed := append(append([]string{}, plan.changes.added...), plan.changes.updated...)
	for _, name := range changed {
		candidateRaw := plan.candidate[name]
		kind := configKindForFile[filepath.Base(name)]
		if kind == "" {
			continue
		}
		keys := configItemKeys(candidateRaw)
		if len(keys) == 0 {
			// Legacy single-document files carry their key at the top level.
			if key := configTopLevelKey(candidateRaw); key != "" {
				keys = []string{key}
			}
		}
		for _, key := range keys {
			currentRaw := configItemRaw(plan.current.Files[name], key)
			hash := sha256.Sum256(candidateRaw)
			if err := r.RecordConfigConflict(ctx, ports.ConfigConflict{
				Key:                key,
				Kind:               kind,
				FilePath:           name,
				FileHash:           hex.EncodeToString(hash[:]),
				ExpectedGeneration: expected,
				CurrentGeneration:  plan.current.Generation,
				ProviderGeneration: plan.current.Generation,
				Conditional:        true,
				LosingFiles:        cloneConfigFiles(plan.candidate),
				CurrentDocument:    currentRaw,
			}); err != nil {
				return err
			}
		}
	}
	return nil
}

// configPlanResourceGeneration returns the resource-level generation for the
// first changed key in a plan. The provider snapshot generation is global and
// is intentionally not used as the optimistic-write token: resource rows are
// the unit exposed by the config API.
func (r *Runtime) configPlanResourceGeneration(ctx context.Context, plan *configPlan) (uint64, error) {
	changed := append(append([]string{}, plan.changes.added...), plan.changes.updated...)
	for _, name := range changed {
		kind := configKindForFile[filepath.Base(name)]
		if kind == "" {
			continue
		}
		keys := configItemKeys(plan.candidate[name])
		if len(keys) == 0 {
			if key := configTopLevelKey(plan.candidate[name]); key != "" {
				keys = []string{key}
			}
		}
		if len(keys) > 0 {
			return r.resourceGeneration(ctx, kind, keys[0])
		}
	}
	return plan.current.Generation, nil
}

func configTopLevelKey(raw []byte) string {
	var doc struct {
		Key string `json:"key"`
	}
	if json.Unmarshal(raw, &doc) != nil {
		return ""
	}
	return doc.Key
}

func configItemKeys(raw []byte) []string {
	var doc struct {
		Items []json.RawMessage `json:"items"`
	}
	if json.Unmarshal(raw, &doc) != nil || doc.Items == nil {
		return nil
	}
	keys := make([]string, 0, len(doc.Items))
	for _, item := range doc.Items {
		var row struct {
			Key string `json:"key"`
		}
		if json.Unmarshal(item, &row) == nil && row.Key != "" {
			keys = append(keys, row.Key)
		}
	}
	return keys
}

func configItemRaw(raw []byte, key string) []byte {
	var doc struct {
		Items []json.RawMessage `json:"items"`
	}
	if json.Unmarshal(raw, &doc) != nil {
		return nil
	}
	for _, item := range doc.Items {
		var row struct {
			Key string `json:"key"`
		}
		if json.Unmarshal(item, &row) == nil && row.Key == key {
			return item
		}
	}
	return nil
}

func cloneConfigFiles(files map[string][]byte) map[string][]byte {
	out := make(map[string][]byte, len(files))
	for name, raw := range files {
		out[name] = append([]byte(nil), raw...)
	}
	return out
}
