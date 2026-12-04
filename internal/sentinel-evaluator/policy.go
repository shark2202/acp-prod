package sentinolevaluator

import (
	"context"
	"database/sql"
	"encoding/json"

	"acpprod/internal/ports"
)

// Modules mirrors supervision_policy.modules (config-bundle schema SupervisionPolicy.modules).
type Modules struct {
	Detectors  []string `json:"detectors,omitempty"`
	Classifier string   `json:"classifier,omitempty"`
	Notifiers  []string `json:"notifiers,omitempty"`
	Actions    []string `json:"actions,omitempty"`
}

// PolicySpec is the writable supervision policy (file face / API / tests).
type PolicySpec struct {
	Enabled               bool
	ClassifyAfterSeconds  int
	MaxNudges             int
	EscalateOnHardBlocker bool
	ClassifierEnabled     bool
	ClassifierModel       string
	NudgeAppend           string
	NotifyOrder           []string
	Modules               Modules
}

// UpsertPolicy creates or replaces the per-session supervision policy. A session
// outside env is reported not_found (never revealed). The policy is validated
// before it is written: an unknown module, illegal action or unbounded
// nudge_append fails the whole write (FR-SEN12/16).
func (e *Evaluator) UpsertPolicy(ctx context.Context, env ports.EnvScope, sessionID string, spec PolicySpec) error {
	ws, eid, ok, err := e.sessionScope(ctx, sessionID)
	if err != nil {
		return err
	}
	if !ok || !scopeMatches(env, ws, eid) {
		return ports.ErrNotFound
	}
	keys, err := e.notifierKeys(ctx, env)
	if err != nil {
		return err
	}
	if err := ValidatePolicySpec(spec, keys); err != nil {
		return err
	}
	modules, _ := json.Marshal(spec.Modules)
	order, _ := json.Marshal(spec.NotifyOrder)
	now := nowRFC(e.opt.Now())
	_, err = e.db.ExecContext(ctx, `
		INSERT INTO supervision_policy
		  (id, session_id, workspace_id, environment_id, enabled, classify_after_seconds, max_nudges,
		   escalate_on_hard_blocker, notify_order, modules, classifier_enabled, classifier_model,
		   nudge_append, generation, created_at, updated_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, 1, ?, ?)
		ON CONFLICT(session_id) DO UPDATE SET
		  enabled=excluded.enabled, classify_after_seconds=excluded.classify_after_seconds,
		  max_nudges=excluded.max_nudges, escalate_on_hard_blocker=excluded.escalate_on_hard_blocker,
		  notify_order=excluded.notify_order, modules=excluded.modules,
		  classifier_enabled=excluded.classifier_enabled, classifier_model=excluded.classifier_model,
		  nudge_append=excluded.nudge_append, generation=supervision_policy.generation+1,
		  updated_at=excluded.updated_at`,
		newID("sup_"), sessionID, ws, eid, boolInt(spec.Enabled), spec.ClassifyAfterSeconds,
		spec.MaxNudges, boolInt(spec.EscalateOnHardBlocker), nullableList(order),
		nullableList(modules), boolInt(spec.ClassifierEnabled), nullable(spec.ClassifierModel),
		nullable(spec.NudgeAppend), now, now)
	return err
}

// DeletePolicy removes the per-session supervision policy. It is the rollback
// companion to UpsertPolicy: a runtime policy change that fails after writing
// here must not leave a row behind when none existed before.
func (e *Evaluator) DeletePolicy(ctx context.Context, env ports.EnvScope, sessionID string) error {
	ws, eid, ok, err := e.sessionScope(ctx, sessionID)
	if err != nil {
		return err
	}
	if !ok || !scopeMatches(env, ws, eid) {
		return ports.ErrNotFound
	}
	_, err = e.db.ExecContext(ctx,
		`DELETE FROM supervision_policy WHERE session_id = ? AND workspace_id = ? AND environment_id = ?`,
		sessionID, env.WorkspaceID, env.EnvironmentID)
	return err
}

// GetPolicy reads a per-session policy; ok=false when none is configured.
func (e *Evaluator) GetPolicy(ctx context.Context, env ports.EnvScope, sessionID string) (PolicySpec, bool, error) {
	var (
		spec                   PolicySpec
		enabled, escBlock, clf int
		orderRaw, modRaw, clfM sql.NullString
		nudge                  sql.NullString
	)
	err := e.db.QueryRowContext(ctx, `
		SELECT enabled, classify_after_seconds, max_nudges, escalate_on_hard_blocker,
		       notify_order, modules, classifier_enabled, classifier_model, nudge_append
		  FROM supervision_policy
		 WHERE session_id = ? AND workspace_id = ? AND environment_id = ?`,
		sessionID, env.WorkspaceID, env.EnvironmentID).Scan(
		&enabled, &spec.ClassifyAfterSeconds, &spec.MaxNudges, &escBlock,
		&orderRaw, &modRaw, &clf, &clfM, &nudge)
	if err == sql.ErrNoRows {
		return PolicySpec{}, false, nil
	}
	if err != nil {
		return PolicySpec{}, false, err
	}
	spec.Enabled = enabled != 0
	spec.EscalateOnHardBlocker = escBlock != 0
	spec.ClassifierEnabled = clf != 0
	spec.ClassifierModel = clfM.String
	spec.NudgeAppend = nudge.String
	if orderRaw.Valid && orderRaw.String != "" {
		_ = json.Unmarshal([]byte(orderRaw.String), &spec.NotifyOrder)
	}
	if modRaw.Valid && modRaw.String != "" {
		_ = json.Unmarshal([]byte(modRaw.String), &spec.Modules)
	}
	return spec, true, nil
}

// PutSupervisionPolicy is the access-plane write (PUT /v1/sessions/{id}/supervision).
// It strictly decodes a SupervisionPolicy body, validates modules/nudge_append,
// and upserts the per-session policy. Unknown or illegal values fail closed with
// validation_failed/422 before any row is written. It returns the stored
// projection.
func (e *Evaluator) PutSupervisionPolicy(ctx context.Context, env ports.EnvScope, sessionID string, body map[string]any) (map[string]any, error) {
	keys, err := e.notifierKeys(ctx, env)
	if err != nil {
		return nil, err
	}
	if err := ValidatePolicyBody(body, keys); err != nil {
		return nil, err
	}
	spec := ParsePolicy(body)
	if err := e.UpsertPolicy(ctx, env, sessionID, spec); err != nil {
		return nil, err
	}
	return policyToMap(spec), nil
}

// notifierKeys exposes the registered notifier plugin set to validation. A
// registry failure is fail-closed: the policy write is rejected rather than
// treating an unknown notifier as valid.
func (e *Evaluator) notifierKeys(ctx context.Context, env ports.EnvScope) ([]string, error) {
	if e.opt.NotifierKeys == nil {
		return nil, nil
	}
	keys, err := e.opt.NotifierKeys(ctx, env)
	if err != nil {
		return nil, &ports.Error{
			Code:       "validation_failed",
			Message:    "notifier registry unavailable: " + err.Error(),
			HTTPStatus: 422,
			Pointers:   []string{"/modules/notifiers"},
		}
	}
	return keys, nil
}

// GetSupervisionPolicy is the access-plane read (GET /v1/sessions/{id}/supervision).
// ok=false means no policy row exists yet.
func (e *Evaluator) GetSupervisionPolicy(ctx context.Context, env ports.EnvScope, sessionID string) (map[string]any, bool, error) {
	spec, ok, err := e.GetPolicy(ctx, env, sessionID)
	if err != nil || !ok {
		return nil, ok, err
	}
	return policyToMap(spec), true, nil
}

// policyToMap renders a PolicySpec in the contract's SupervisionPolicy shape.
func policyToMap(spec PolicySpec) map[string]any {
	m := map[string]any{
		"enabled":                  spec.Enabled,
		"classify_after_seconds":   spec.ClassifyAfterSeconds,
		"max_nudges":               spec.MaxNudges,
		"escalate_on_hard_blocker": spec.EscalateOnHardBlocker,
		"classifier_enabled":       spec.ClassifierEnabled,
	}
	if spec.ClassifierModel != "" {
		m["classifier_model"] = spec.ClassifierModel
	}
	if spec.NudgeAppend != "" {
		m["nudge_append"] = spec.NudgeAppend
	}
	if len(spec.NotifyOrder) > 0 {
		m["notify_order"] = spec.NotifyOrder
	}
	mods := map[string]any{}
	if len(spec.Modules.Detectors) > 0 {
		mods["detectors"] = spec.Modules.Detectors
	}
	if spec.Modules.Classifier != "" {
		mods["classifier"] = spec.Modules.Classifier
	}
	if len(spec.Modules.Notifiers) > 0 {
		mods["notifiers"] = spec.Modules.Notifiers
	}
	if len(spec.Modules.Actions) > 0 {
		mods["actions"] = spec.Modules.Actions
	}
	if len(mods) > 0 {
		m["modules"] = mods
	}
	return m
}

// ParsePolicy decodes a JSON policy body (file face or tests) with the schema
// defaults documented in config-bundle.schema.json.
func ParsePolicy(body map[string]any) PolicySpec {
	return PolicySpec{
		Enabled:               boolOf(body["enabled"], false),
		ClassifyAfterSeconds:  intOf(body["classify_after_seconds"], defaultClassifyAfter),
		MaxNudges:             intOf(body["max_nudges"], defaultMaxNudges),
		EscalateOnHardBlocker: boolOf(body["escalate_on_hard_blocker"], true),
		ClassifierEnabled:     boolOf(body["classifier_enabled"], true),
		ClassifierModel:       stringOf(body["classifier_model"]),
		NudgeAppend:           stringOf(body["nudge_append"]),
		NotifyOrder:           stringsOf(body["notify_order"]),
		Modules:               modulesOf(body["modules"]),
	}
}

func nullableList(raw []byte) any {
	if len(raw) == 0 || string(raw) == "null" || string(raw) == "[]" || string(raw) == "{}" {
		return nil
	}
	return string(raw)
}

func boolOf(v any, def bool) bool {
	if b, ok := v.(bool); ok {
		return b
	}
	return def
}

func intOf(v any, def int) int {
	switch n := v.(type) {
	case int:
		return n
	case int64:
		return int(n)
	case float64:
		return int(n)
	}
	return def
}

func stringOf(v any) string {
	if s, ok := v.(string); ok {
		return s
	}
	return ""
}

func stringsOf(v any) []string {
	list, ok := v.([]any)
	if !ok {
		return nil
	}
	out := make([]string, 0, len(list))
	for _, item := range list {
		if s, ok := item.(string); ok {
			out = append(out, s)
		}
	}
	return out
}

func modulesOf(v any) Modules {
	m, ok := v.(map[string]any)
	if !ok {
		return Modules{}
	}
	return Modules{
		Detectors:  stringsOf(m["detectors"]),
		Classifier: stringOf(m["classifier"]),
		Notifiers:  stringsOf(m["notifiers"]),
		Actions:    stringsOf(m["actions"]),
	}
}
