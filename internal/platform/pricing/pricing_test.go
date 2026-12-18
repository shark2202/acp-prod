package pricing

import (
	"errors"
	"os"
	"path/filepath"
	"testing"

	"acpprod/internal/ports"
)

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
	// ACP_PROD_PRICING_FILE is the documented file location that really works.
	dir := t.TempDir()
	file := filepath.Join(dir, "pricing.json")
	if err := os.WriteFile(file, []byte(valid), 0o600); err != nil {
		t.Fatal(err)
	}
	tbl, err := LoadPricing(func(k string) string {
		if k == "ACP_PROD_PRICING_FILE" {
			return file
		}
		return ""
	})
	if err != nil || tbl == nil {
		t.Fatalf("ACP_PROD_PRICING_FILE rejected: %v", err)
	}
	// A pricing.json under the config root must NOT be picked up implicitly:
	// everything under the config root is parsed as platform config.
	root := filepath.Join(dir, "config-root")
	if err := os.MkdirAll(root, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "pricing.json"), []byte(valid), 0o600); err != nil {
		t.Fatal(err)
	}
	if tbl, err := LoadPricing(func(k string) string {
		if k == "ACP_PROD_CONFIG_ROOT" {
			return root
		}
		return ""
	}); err != nil || tbl != nil {
		t.Fatalf("config-root pricing.json must be ignored (not read as pricing): %v %v", tbl, err)
	}
}

func TestAnnotateUsageNeverInventsAmounts(t *testing.T) {
	table := &PricingTable{Entries: map[string]PriceEntry{
		"p/m": {InputPerMTok: 1, OutputPerMTok: 2, Currency: "USD", Source: "s", FetchedAt: "d"},
	}}
	ok := table.AnnotateUsage(ports.Usage{InputTokens: 1_000_000, OutputTokens: 500_000, Reported: true, Provider: "p", Model: "m"}, nil)
	if ok.CostStatus != "ok" || ok.CostUSD != 2.0 || ok.Currency != "USD" {
		t.Fatalf("reported+priced: %+v", ok)
	}
	unreported := table.AnnotateUsage(ports.Usage{Reported: false}, nil)
	if unreported.CostStatus != "unreported_tokens" || unreported.CostUSD != 0 {
		t.Fatalf("unreported: %+v", unreported)
	}
	if got := ((*PricingTable)(nil)).AnnotateUsage(ports.Usage{Reported: true}, nil); got.CostStatus != "no_pricing" {
		t.Fatalf("missing table: %+v", got)
	}
	if got := table.AnnotateUsage(ports.Usage{Reported: true}, errors.New("bad")); got.CostStatus != "invalid_pricing" {
		t.Fatalf("bad table: %+v", got)
	}
	if got := table.AnnotateUsage(ports.Usage{Reported: true, Provider: "x", Model: "y"}, nil); got.CostStatus != "no_pricing" {
		t.Fatalf("unknown model: %+v", got)
	}
}
