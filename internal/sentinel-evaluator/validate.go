package sentinolevaluator

import (
	"errors"
	"fmt"
	"strings"
	"unicode"
	"unicode/utf8"

	"acpprod/internal/ports"
)

// Sentinel module vocabulary (docs/05 §5.11, docs/14 §10.2). Detectors,
// classifier and actions are Kernel built-ins and can never name a plugin;
// notifiers may additionally name a registered kind=notifier plugin.
var (
	builtinDetectors = map[string]struct{}{
		"response_timeout":   {},
		"response_duplicate": {},
	}
	builtinClassifier = map[string]struct{}{
		"builtin": {},
	}
	builtinActions = map[string]struct{}{
		"nudge":    {},
		"cancel":   {},
		"escalate": {},
		"resolve":  {},
	}
	builtinNotifiers = map[string]struct{}{
		"inbox":    {},
		"callback": {},
		"email":    {},
		"channel":  {},
	}
)

// nudgeAppendVars is the only substitution vocabulary nudge_append may use
// (FR-SEN16). There is deliberately no goal/open-task variable: acp_prod does
// not own agent-side state.
var nudgeAppendVars = map[string]struct{}{
	"wait_reason":    {},
	"stop_reason":    {},
	"last_assistant": {},
	"recent_input":   {},
	"plan":           {},
	"last_error":     {},
	"reason":         {},
}

// validationError is the fail-closed 422 shape shared by the API and config
// projection. pointer is a JSON Pointer relative to the policy object.
func validationError(pointer, format string, args ...any) *ports.Error {
	return &ports.Error{
		Code:       "validation_failed",
		Message:    fmt.Sprintf(format, args...),
		HTTPStatus: 422,
		Pointers:   []string{pointer},
	}
}

// ValidatePolicyBody strictly validates a writable SupervisionPolicy object.
// Unknown module group/value, an illegal action (approval.decide), a malformed
// or unbounded nudge_append, or a bad value type is rejected rather than
// silently coerced by ParsePolicy. notifierPlugins is the set of registered
// kind=notifier plugin keys allowed in modules.notifiers / notify_order.
//
// Documented fields this build does not consume (quiet_hours,
// allow_resume_from_reply, ...) are left to the config schema.
func ValidatePolicyBody(body map[string]any, notifierPlugins []string) error {
	if err := validateOptionalBool(body, "enabled"); err != nil {
		return err
	}
	if err := validateOptionalBool(body, "escalate_on_hard_blocker"); err != nil {
		return err
	}
	if err := validateOptionalBool(body, "classifier_enabled"); err != nil {
		return err
	}
	if err := validateOptionalNonNegativeInt(body, "classify_after_seconds"); err != nil {
		return err
	}
	if err := validateOptionalNonNegativeInt(body, "max_nudges"); err != nil {
		return err
	}
	if v, ok := body["classifier_model"]; ok {
		if _, ok := v.(string); !ok {
			return validationError("/classifier_model", "classifier_model must be a string")
		}
	}
	if v, ok := body["nudge_append"]; ok {
		s, ok := v.(string)
		if !ok {
			return validationError("/nudge_append", "nudge_append must be a string")
		}
		if err := ValidateNudgeAppend(s); err != nil {
			return err
		}
	}
	if v, ok := body["notify_order"]; ok {
		list, err := strictStringList(v, "/notify_order")
		if err != nil {
			return err
		}
		for i, name := range list {
			if err := checkNotifier(name, notifierPlugins); err != nil {
				var pe *ports.Error
				if errors.As(err, &pe) {
					pe.Pointers = []string{fmt.Sprintf("/notify_order/%d", i)}
				}
				return err
			}
		}
	}
	if v, ok := body["modules"]; ok {
		m, ok := v.(map[string]any)
		if !ok {
			return validationError("/modules", "modules must be an object")
		}
		if err := validateModulesMap(m, notifierPlugins); err != nil {
			return err
		}
	}
	if v, ok := body["response_duplicate"]; ok {
		m, ok := v.(map[string]any)
		if !ok {
			return validationError("/response_duplicate", "response_duplicate must be an object")
		}
		if err := validateResponseDuplicateMap(m); err != nil {
			return err
		}
	}
	if v, ok := body["response_timeout"]; ok {
		m, ok := v.(map[string]any)
		if !ok {
			return validationError("/response_timeout", "response_timeout must be an object")
		}
		if err := validateResponseTimeoutMap(m); err != nil {
			return err
		}
	}
	return nil
}

// ValidatePolicySpec validates the typed projection used by internal callers
// (the file face parses through ValidatePolicyBody first). It is the invariant
// UpsertPolicy enforces, so no caller can persist an unknown module.
func ValidatePolicySpec(spec PolicySpec, notifierPlugins []string) error {
	if spec.ClassifyAfterSeconds < 0 {
		return validationError("/classify_after_seconds", "classify_after_seconds must be >= 0")
	}
	if spec.MaxNudges < 0 {
		return validationError("/max_nudges", "max_nudges must be >= 0")
	}
	if err := ValidateNudgeAppend(spec.NudgeAppend); err != nil {
		return err
	}
	if err := validateResponseDuplicateSpec(normalizedResponseDuplicate(spec.ResponseDuplicate)); err != nil {
		return err
	}
	if err := validateResponseTimeoutSpec(normalizedResponseTimeout(spec.ResponseTimeout)); err != nil {
		return err
	}
	return validateModules(spec.Modules, notifierPlugins)
}

// validateResponseTimeoutMap validates the writable response_timeout object
// strictly. A threshold may be 0 (that dimension is off) but never negative
// and never above the supervisor's 1800s turn_timeout.
func validateResponseTimeoutMap(m map[string]any) error {
	for key := range m {
		switch key {
		case "enabled", "first_token_seconds", "turn_timeout_seconds":
		default:
			return validationError("/response_timeout/"+escapeJSONPointer(key),
				"unknown response_timeout field %q", key)
		}
	}
	if v, ok := m["enabled"]; ok {
		if _, ok := v.(bool); !ok {
			return validationError("/response_timeout/enabled", "response_timeout.enabled must be a boolean")
		}
	}
	for _, field := range []string{"first_token_seconds", "turn_timeout_seconds"} {
		v, ok := m[field]
		if !ok {
			continue
		}
		n, ok := integerOf(v)
		if !ok {
			return validationError("/response_timeout/"+field,
				"response_timeout.%s must be an integer between 0 and %d", field, maxResponseTimeoutSeconds)
		}
		if n < 0 || n > maxResponseTimeoutSeconds {
			return validationError("/response_timeout/"+field,
				"response_timeout.%s must be between 0 and %d", field, maxResponseTimeoutSeconds)
		}
	}
	return nil
}

// validateResponseTimeoutSpec is the typed invariant behind UpsertPolicy.
func validateResponseTimeoutSpec(spec ResponseTimeoutSpec) error {
	if spec.FirstTokenSeconds < 0 || spec.FirstTokenSeconds > maxResponseTimeoutSeconds {
		return validationError("/response_timeout/first_token_seconds",
			"response_timeout.first_token_seconds must be between 0 and %d", maxResponseTimeoutSeconds)
	}
	if spec.TurnSeconds < 0 || spec.TurnSeconds > maxResponseTimeoutSeconds {
		return validationError("/response_timeout/turn_timeout_seconds",
			"response_timeout.turn_timeout_seconds must be between 0 and %d", maxResponseTimeoutSeconds)
	}
	return nil
}

// validateResponseDuplicateMap validates the writable response_duplicate object
// strictly: unknown keys, wrong types and out-of-range values fail the whole
// policy write before anything is persisted.
func validateResponseDuplicateMap(m map[string]any) error {
	for key := range m {
		switch key {
		case "enabled", "similarity_threshold", "consecutive", "max_repeats", "action":
		default:
			return validationError("/response_duplicate/"+key,
				"unknown response_duplicate field %q", key)
		}
	}
	if v, ok := m["enabled"]; ok {
		if _, ok := v.(bool); !ok {
			return validationError("/response_duplicate/enabled", "response_duplicate.enabled must be a boolean")
		}
	}
	if v, ok := m["similarity_threshold"]; ok {
		n, ok := numberOf(v)
		if !ok {
			return validationError("/response_duplicate/similarity_threshold",
				"response_duplicate.similarity_threshold must be a number")
		}
		if n < 0 || n > 1 {
			return validationError("/response_duplicate/similarity_threshold",
				"response_duplicate.similarity_threshold must be between 0 and 1")
		}
	}
	if v, ok := m["consecutive"]; ok {
		n, ok := integerOf(v)
		if !ok || n < 2 {
			return validationError("/response_duplicate/consecutive",
				"response_duplicate.consecutive must be an integer >= 2")
		}
	}
	if v, ok := m["max_repeats"]; ok {
		n, ok := integerOf(v)
		if !ok || n < 2 {
			return validationError("/response_duplicate/max_repeats",
				"response_duplicate.max_repeats must be an integer >= 2")
		}
	}
	if v, ok := m["action"]; ok {
		s, ok := v.(string)
		if !ok || (s != "nudge" && s != "cancel" && s != "escalate") {
			return validationError("/response_duplicate/action",
				"response_duplicate.action must be nudge, cancel or escalate")
		}
	}
	return nil
}

// validateResponseDuplicateSpec is the typed invariant behind UpsertPolicy.
func validateResponseDuplicateSpec(spec ResponseDuplicateSpec) error {
	if spec.SimilarityThreshold < 0 || spec.SimilarityThreshold > 1 {
		return validationError("/response_duplicate/similarity_threshold",
			"response_duplicate.similarity_threshold must be between 0 and 1")
	}
	if spec.Consecutive < 2 {
		return validationError("/response_duplicate/consecutive",
			"response_duplicate.consecutive must be >= 2")
	}
	if spec.MaxRepeats < 2 {
		return validationError("/response_duplicate/max_repeats",
			"response_duplicate.max_repeats must be >= 2")
	}
	switch spec.Action {
	case "nudge", "cancel", "escalate":
	default:
		return validationError("/response_duplicate/action",
			"response_duplicate.action must be nudge, cancel or escalate")
	}
	return nil
}

func numberOf(v any) (float64, bool) {
	switch n := v.(type) {
	case float64:
		return n, true
	case int:
		return float64(n), true
	case int64:
		return float64(n), true
	}
	return 0, false
}

func integerOf(v any) (int, bool) {
	switch n := v.(type) {
	case float64:
		if n != float64(int(n)) {
			return 0, false
		}
		return int(n), true
	case int:
		return n, true
	case int64:
		return int(n), true
	}
	return 0, false
}

// ValidateNudgeAppend enforces the FR-SEN16 write-time contract: at most 2 KiB,
// valid UTF-8, no control characters other than newline/tab, no template
// expressions, and only whitelisted {{variable}} references. The runtime never
// truncates a stored append.
func ValidateNudgeAppend(s string) error {
	if s == "" {
		return nil
	}
	if len(s) > maxNudgeTextBytes {
		return validationError("/nudge_append",
			"nudge_append must be at most %d bytes (got %d)", maxNudgeTextBytes, len(s))
	}
	if !utf8.ValidString(s) {
		return validationError("/nudge_append", "nudge_append must be valid UTF-8")
	}
	for _, r := range s {
		if r == '\n' || r == '\t' {
			continue
		}
		if unicode.IsControl(r) {
			return validationError("/nudge_append", "nudge_append must not contain control characters")
		}
	}
	if strings.Contains(s, "{%") || strings.Contains(s, "%}") {
		return validationError("/nudge_append", "nudge_append does not support expressions or control blocks")
	}
	return validateNudgeAppendVariables(s)
}

func validateNudgeAppendVariables(s string) error {
	for i := 0; i < len(s); {
		open := strings.Index(s[i:], "{{")
		closeIdx := strings.Index(s[i:], "}}")
		if closeIdx >= 0 && (open < 0 || closeIdx < open) {
			return validationError("/nudge_append", `nudge_append contains an unmatched "}}"`)
		}
		if open < 0 {
			return nil
		}
		open += i
		relEnd := strings.Index(s[open+2:], "}}")
		if relEnd < 0 {
			return validationError("/nudge_append", `nudge_append contains an unterminated "{{"`)
		}
		end := open + 2 + relEnd
		name := s[open+2 : end]
		if _, ok := nudgeAppendVars[name]; !ok {
			return validationError("/nudge_append",
				"unknown nudge_append variable %q; allowed: {{wait_reason}}, {{stop_reason}}, {{last_assistant}}, {{recent_input}}, {{plan}}, {{last_error}}, {{reason}}",
				"{{"+name+"}}")
		}
		i = end + 2
	}
	return nil
}

func validateModules(m Modules, notifierPlugins []string) error {
	for i, name := range m.Detectors {
		if _, ok := builtinDetectors[name]; !ok {
			return validationError(fmt.Sprintf("/modules/detectors/%d", i),
				"unknown detector %q; only built-in detectors are allowed (response_timeout, response_duplicate)", name)
		}
	}
	if m.Classifier != "" {
		if _, ok := builtinClassifier[m.Classifier]; !ok {
			return validationError("/modules/classifier",
				"unknown classifier %q; the classifier is built-in and not pluggable", m.Classifier)
		}
	}
	for i, name := range m.Notifiers {
		if err := checkNotifier(name, notifierPlugins); err != nil {
			var pe *ports.Error
			if errors.As(err, &pe) {
				pe.Pointers = []string{fmt.Sprintf("/modules/notifiers/%d", i)}
			}
			return err
		}
	}
	for i, name := range m.Actions {
		if name == "approval.decide" {
			return validationError(fmt.Sprintf("/modules/actions/%d", i),
				"action %q is never permitted; actions are nudge, cancel, escalate, resolve", name)
		}
		if _, ok := builtinActions[name]; !ok {
			return validationError(fmt.Sprintf("/modules/actions/%d", i),
				"unknown action %q; actions are nudge, cancel, escalate, resolve", name)
		}
	}
	return nil
}

func validateModulesMap(m map[string]any, notifierPlugins []string) error {
	for key := range m {
		switch key {
		case "detectors", "classifier", "notifiers", "actions":
		default:
			return validationError("/modules/"+escapeJSONPointer(key), "unknown module group %q", key)
		}
	}
	var mods Modules
	if v, ok := m["detectors"]; ok {
		list, err := strictStringList(v, "/modules/detectors")
		if err != nil {
			return err
		}
		mods.Detectors = list
	}
	if v, ok := m["classifier"]; ok {
		s, ok := v.(string)
		if !ok {
			return validationError("/modules/classifier", "modules.classifier must be a string")
		}
		if s == "" {
			return validationError("/modules/classifier", "modules.classifier must be builtin")
		}
		mods.Classifier = s
	}
	if v, ok := m["notifiers"]; ok {
		list, err := strictStringList(v, "/modules/notifiers")
		if err != nil {
			return err
		}
		mods.Notifiers = list
	}
	if v, ok := m["actions"]; ok {
		list, err := strictStringList(v, "/modules/actions")
		if err != nil {
			return err
		}
		mods.Actions = list
	}
	return validateModules(mods, notifierPlugins)
}

func checkNotifier(name string, notifierPlugins []string) error {
	if _, ok := builtinNotifiers[name]; ok {
		return nil
	}
	for _, key := range notifierPlugins {
		if name == key {
			return nil
		}
	}
	return validationError("/modules/notifiers", "unknown notifier %q; use a built-in notifier (inbox, callback, email, channel) or a registered kind=notifier plugin", name)
}

func strictStringList(v any, pointer string) ([]string, error) {
	switch list := v.(type) {
	case []string:
		return append([]string(nil), list...), nil
	case []any:
		out := make([]string, 0, len(list))
		for i, item := range list {
			s, ok := item.(string)
			if !ok {
				return nil, validationError(fmt.Sprintf("%s/%d", pointer, i), "%s[%d] must be a string", strings.TrimPrefix(pointer, "/"), i)
			}
			out = append(out, s)
		}
		return out, nil
	default:
		return nil, validationError(pointer, "%s must be an array of strings", strings.TrimPrefix(pointer, "/"))
	}
}

func validateOptionalBool(body map[string]any, field string) error {
	v, ok := body[field]
	if !ok {
		return nil
	}
	if _, ok := v.(bool); !ok {
		return validationError("/"+field, "%s must be a boolean", field)
	}
	return nil
}

func validateOptionalNonNegativeInt(body map[string]any, field string) error {
	v, ok := body[field]
	if !ok {
		return nil
	}
	switch n := v.(type) {
	case int:
		if n < 0 {
			return validationError("/"+field, "%s must be >= 0", field)
		}
	case int64:
		if n < 0 {
			return validationError("/"+field, "%s must be >= 0", field)
		}
	case float64:
		if n < 0 || n != float64(int64(n)) {
			return validationError("/"+field, "%s must be an integer >= 0", field)
		}
	default:
		return validationError("/"+field, "%s must be an integer >= 0", field)
	}
	return nil
}

func escapeJSONPointer(s string) string {
	s = strings.ReplaceAll(s, "~", "~0")
	return strings.ReplaceAll(s, "/", "~1")
}
