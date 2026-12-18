package genui

import (
	"encoding/json"
	"testing"
)

func TestProjectIntentsPreservesAndFilters(t *testing.T) {
	reg := NewRegistry()
	tpl, _ := TemplateByID("sessions-approvals")
	raw, _ := json.Marshal(tpl.Definition)
	plan, errs := Compile(raw, reg, DefaultLimits())
	if errs != nil {
		t.Fatalf("compile: %+v", errs)
	}
	snaps := map[string]map[string]any{
		"pendingApprovals": {"structured": map[string]any{"items": []map[string]any{
			{"id": "apr_1", "version": int64(2)},
			{"id": "apr_2", "version": int64(0)},
		}}},
	}
	full := Caps{Interactive: true, AvailableCommands: []string{"approval.decide"}}
	got := ProjectIntents("api_key:ws:env:", plan, snaps, full, reg)
	if len(got) != 4 {
		t.Fatalf("want approve+deny for two approvals, got %d: %+v", len(got), got)
	}
	want := NewIntent("api_key:ws:env:", "approval.decide", "apr_1", 2, map[string]any{"approval_id": "apr_1", "decision": "approve"})
	found := false
	for _, it := range got {
		if it.ResourceID == "apr_1" && it.CanonicalArgs == want.CanonicalArgs && it.IntentID == want.IntentID && it.ExpectedVersion == 2 && it.Risky {
			found = true
		}
	}
	if !found {
		t.Fatalf("projection must preserve the canonical intent: %+v", got)
	}
	// A restricted client may only drop intents.
	restricted := ProjectIntents("api_key:ws:env:", plan, snaps, Caps{Interactive: true, AvailableCommands: []string{}}, reg)
	if len(restricted) != 0 {
		t.Fatalf("restricted caps must drop all business intents, got %d", len(restricted))
	}
	nonInteractive := ProjectIntents("api_key:ws:env:", plan, snaps, Caps{Interactive: false}, reg)
	if len(nonInteractive) != 0 {
		t.Fatalf("non-interactive caps must drop business intents, got %d", len(nonInteractive))
	}
}
