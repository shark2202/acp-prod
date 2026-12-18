package genui

// ProjectIntents derives the immutable business intents both clients may offer
// for one definition and data snapshot. A restricted client can only drop
// intents (capability filtering); it can never substitute an operation, change
// its canonical arguments or widen its scope.
func ProjectIntents(scopeKey string, plan *Plan, snapshots map[string]map[string]any, caps Caps, reg *Registry) []RegisteredIntent {
	if plan == nil {
		return nil
	}
	if reg == nil {
		reg = NewRegistry()
	}
	if !caps.Interactive {
		return nil
	}
	allowed := func(op string) bool {
		if caps.AvailableCommands == nil {
			return true
		}
		for _, c := range caps.AvailableCommands {
			if c == op {
				return true
			}
		}
		return false
	}
	var out []RegisteredIntent
	for _, name := range SortedKeys(plan.Actions) {
		def := plan.Actions[name]
		spec, ok := reg.Action(def.Kind)
		if !ok || spec.Local {
			continue
		}
		if !allowed(def.Kind) {
			continue
		}
		switch def.Kind {
		case "approval.decide":
			decision, _ := def.Params["decision"].(string)
			rows := snapshotItems(snapshots, plan, "approvals.pending")
			for _, row := range rows {
				id, _ := row["id"].(string)
				if id == "" {
					continue
				}
				version, _ := asInt(row["version"])
				args := map[string]any{"approval_id": id, "decision": decision}
				intent := NewIntent(scopeKey, def.Kind, id, version, args)
				out = append(out, RegisteredIntent{
					Operation: intent.Operation, ResourceID: intent.ResourceID,
					ExpectedVersion: intent.ExpectedVersion, CanonicalArgs: intent.CanonicalArgs,
					IntentID: intent.IntentID, Risky: spec.Risky, Scope: spec.Scope, Args: args,
				})
			}
		}
	}
	return out
}

// snapshotItems returns the rows of the first query binding in the plan that
// maps to the given registered query name.
func snapshotItems(snapshots map[string]map[string]any, plan *Plan, registered string) []map[string]any {
	for _, binding := range SortedKeys(plan.Queries) {
		if plan.Queries[binding] != registered {
			continue
		}
		snap := snapshots[binding]
		if snap == nil {
			continue
		}
		structured, _ := snap["structured"].(map[string]any)
		if structured == nil {
			continue
		}
		switch items := structured["items"].(type) {
		case []map[string]any:
			return items
		case []any:
			out := make([]map[string]any, 0, len(items))
			for _, it := range items {
				if m, ok := it.(map[string]any); ok {
					out = append(out, m)
				}
			}
			return out
		}
	}
	return nil
}
