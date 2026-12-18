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
