package sentinolevaluator

import "strings"

// nudgeAppendSeparator separates the FR-SEN15 fixed envelope from the rendered
// FR-SEN16 append, so the two stay distinguishable in the injected turn.
const nudgeAppendSeparator = "\n\n"

// nudgeText renders the text injected as a source=supervision turn. The fixed
// envelope is always present; a configured nudge_append is appended after it
// with only the whitelisted {{variable}} references replaced by observable
// acp_prod values (FR-SEN16). Setting an append never changes whether a nudge
// happens, its nudge_count, or which action was chosen — only the wording.
//
// There is deliberately no {{goal}} (and no open-task) variable: acp_prod does
// not own agent-side state (docs/15 §2). A variable whose signal is absent (for
// example {{plan}}, which this runtime never exposes, or {{stop_reason}} after a
// human park) renders empty rather than being guessed.
func nudgeText(c candidate, reason string) string {
	text := defaultNudgeText
	if c.NudgeAppend == "" {
		return text
	}
	appended := renderNudgeAppend(c.NudgeAppend, nudgeVariables(c, reason))
	if strings.TrimSpace(appended) == "" {
		return text
	}
	return text + nudgeAppendSeparator + appended
}

// nudgeVariables builds the closed substitution vocabulary. Every whitelisted
// name is present, so an absent signal substitutes as the empty string.
func nudgeVariables(c candidate, reason string) map[string]string {
	return map[string]string{
		"wait_reason":    c.WaitReason,
		"stop_reason":    c.StopReason,
		"last_assistant": c.LastAssistant,
		"recent_input":   c.RecentInput,
		"plan":           "", // never exposed by acp_prod; no agent-side plan is inferred
		"last_error":     c.LastError,
		"reason":         reason,
	}
}

// renderNudgeAppend performs literal, single-pass substitution of {{name}}. It
// supports no expressions, filters or code: ValidateNudgeAppend rejects those at
// write time, so the runtime cannot see them through the product surface. A
// token outside the whitelist is left visible rather than silently dropped; it
// is unreachable for validated writes and makes a corrupted row obvious instead
// of hiding it.
func renderNudgeAppend(tmpl string, vars map[string]string) string {
	var b strings.Builder
	b.Grow(len(tmpl))
	for i := 0; i < len(tmpl); {
		open := strings.Index(tmpl[i:], "{{")
		if open < 0 {
			b.WriteString(tmpl[i:])
			break
		}
		open += i
		b.WriteString(tmpl[i:open])
		closeRel := strings.Index(tmpl[open+2:], "}}")
		if closeRel < 0 {
			// Unterminated token: preserved verbatim (write-time validation
			// rejects it, so this only defends against external corruption).
			b.WriteString(tmpl[open:])
			break
		}
		end := open + 2 + closeRel
		name := tmpl[open+2 : end]
		if value, ok := vars[name]; ok {
			b.WriteString(value)
		} else {
			b.WriteString(tmpl[open : end+2])
		}
		i = end + 2
	}
	return b.String()
}
