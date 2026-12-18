package ports

import (
	"encoding/json"
	"testing"
)

// The external JSON contract for usage is snake_case; a field rename or a
// missing tag would silently break the WebUI (it renders — / — for reported
// usage when the wire uses Go field names).
func TestUsageJSONUsesSnakeCase(t *testing.T) {
	raw, err := json.Marshal(Usage{InputTokens: 7, OutputTokens: 3, CachedInputTokens: 1,
		ActiveMinutes: 2, Turns: 1, CostUSD: 0.5, Reported: true, Model: "m", Provider: "p",
		ContextUsed: 10, ContextSize: 100})
	if err != nil {
		t.Fatal(err)
	}
	var doc map[string]any
	if err := json.Unmarshal(raw, &doc); err != nil {
		t.Fatal(err)
	}
	for _, key := range []string{"input_tokens", "output_tokens", "cached_input_tokens", "active_minutes",
		"turns", "cost_usd", "tokens_reported", "model", "provider", "context_used", "context_size"} {
		if _, ok := doc[key]; !ok {
			t.Fatalf("usage json missing %q: %s", key, raw)
		}
	}
	for _, bad := range []string{"InputTokens", "OutputTokens", "Reported", "CostUSD"} {
		if _, ok := doc[bad]; ok {
			t.Fatalf("usage json leaks Go field name %q: %s", bad, raw)
		}
	}
}

// /v1/events and WS frames expose these structs top-level: the contract is
// snake_case, matching session.usage (regression guard for Go field names).
func TestEventAndSnapshotJSONUseSnakeCase(t *testing.T) {
	snap, _ := json.Marshal(SessionSnapshot{SessionID: "s1", Status: "idle", WaitReason: "w", Depth: 2,
		Usage: Usage{InputTokens: 1, OutputTokens: 2, Reported: true, CostStatus: "ok", Currency: "USD"}})
	var sdoc map[string]any
	_ = json.Unmarshal(snap, &sdoc)
	for _, k := range []string{"session_id", "status", "wait_reason", "depth", "usage"} {
		if _, ok := sdoc[k]; !ok {
			t.Fatalf("snapshot json missing %q: %s", k, snap)
		}
	}
	usage, _ := sdoc["usage"].(map[string]any)
	if usage["input_tokens"] == nil || usage["cost_status"] == nil {
		t.Fatalf("snapshot usage not snake_case: %s", snap)
	}
	ev, _ := json.Marshal(Event{ID: "e1", Seq: 3, WorkspaceID: "ws", EnvironmentID: "dev", SessionID: "s1", TurnID: "t1", Type: "turn.completed"})
	var edoc map[string]any
	_ = json.Unmarshal(ev, &edoc)
	for _, k := range []string{"id", "seq", "workspace_id", "environment_id", "session_id", "turn_id", "type"} {
		if _, ok := edoc[k]; !ok {
			t.Fatalf("event json missing %q: %s", k, ev)
		}
	}
	for _, bad := range []string{"SessionID", "TurnID", "WorkspaceID", "InputTokens"} {
		if _, ok := edoc[bad]; ok {
			t.Fatalf("event json leaks Go field %q: %s", bad, ev)
		}
	}
}
