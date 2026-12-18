package app

import "testing"

func TestLoadPricingValidationAndCost(t *testing.T) {
	valid := `{"prices":{"*":{"input_per_mtok":1.0,"output_per_mtok":2.0,"cached_input_per_mtok":0.5,"currency":"USD","source":"https://example.test/pricing","fetched_at":"2026-12-18"}}}`
	table, err := LoadPricing(func(k string) string {
		if k == "ACP_PROD_PRICING_JSON" {
			return valid
		}
		return ""
	})
	if err != nil || table == nil {
		t.Fatalf("valid pricing rejected: %v", err)
	}
	entry, ok := table.Lookup("prov", "model")
	if !ok {
		t.Fatal("wildcard entry must match")
	}
	if got := entry.Cost(1_000_000, 500_000, 0); got != 1.0+1.0 {
		t.Fatalf("cost=%v want 2.0", got)
	}
	for name, raw := range map[string]string{
		"missing source": `{"prices":{"*":{"input_per_mtok":1,"output_per_mtok":2,"currency":"USD","fetched_at":"2026-12-18"}}}`,
		"empty":          `{"prices":{}}`,
		"bad json":       `{"prices":`,
		"negative":       `{"prices":{"*":{"input_per_mtok":-1,"output_per_mtok":2,"currency":"USD","source":"x","fetched_at":"d"}}}`,
	} {
		if _, err := LoadPricing(func(k string) string {
			if k == "ACP_PROD_PRICING_JSON" {
				return raw
			}
			return ""
		}); err == nil {
			t.Fatalf("%s: want error, got nil", name)
		}
	}
	if table, err := LoadPricing(func(string) string { return "" }); err != nil || table != nil {
		t.Fatalf("missing config must be (nil,nil), got %v %v", table, err)
	}
}
