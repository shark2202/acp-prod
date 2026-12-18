package pricing

import (
	"encoding/json"
	"fmt"
	"os"
	"strings"

	"acpprod/internal/ports"
)

// PriceEntry is one provider/model price row. Prices are per one million
// tokens in the stated currency. Source/FetchedAt make a currency conclusion
// auditable; without them the row is rejected instead of guessed.
type PriceEntry struct {
	InputPerMTok  float64 `json:"input_per_mtok"`
	OutputPerMTok float64 `json:"output_per_mtok"`
	CachedPerMTok float64 `json:"cached_input_per_mtok,omitempty"`
	Currency      string  `json:"currency"`
	Source        string  `json:"source"`
	FetchedAt     string  `json:"fetched_at"`
}

// PricingTable maps "provider/model" (or "model", or "*") to a price entry.
type PricingTable struct {
	Entries map[string]PriceEntry
}

// LoadPricing reads ACP_PROD_PRICING_JSON (inline JSON or a file path) or the
// file named by ACP_PROD_PRICING_FILE. It deliberately never reads a pricing
// file from ACP_PROD_CONFIG_ROOT: everything under the config root is parsed as
// platform configuration, so a pricing.json there fails startup with
// config_invalid ("missing kind"). Missing configuration yields (nil,nil):
// cost is then "not computable", never zero.
func LoadPricing(getenv func(string) string) (*PricingTable, error) {
	raw := strings.TrimSpace(getenv("ACP_PROD_PRICING_JSON"))
	if raw == "" {
		path := strings.TrimSpace(getenv("ACP_PROD_PRICING_FILE"))
		if path == "" {
			return nil, nil
		}
		data, err := os.ReadFile(path)
		if err != nil {
			return nil, fmt.Errorf("pricing file: %w", err)
		}
		raw = string(data)
	} else if !strings.HasPrefix(raw, "{") {
		data, err := os.ReadFile(raw)
		if err != nil {
			return nil, fmt.Errorf("pricing file: %w", err)
		}
		raw = string(data)
	}
	var doc struct {
		Prices map[string]PriceEntry `json:"prices"`
	}
	if err := json.Unmarshal([]byte(raw), &doc); err != nil {
		return nil, fmt.Errorf("pricing json: %w", err)
	}
	if len(doc.Prices) == 0 {
		return nil, fmt.Errorf("pricing json: prices is empty")
	}
	for k, e := range doc.Prices {
		if e.InputPerMTok < 0 || e.OutputPerMTok < 0 || e.CachedPerMTok < 0 {
			return nil, fmt.Errorf("pricing %q: negative price", k)
		}
		if e.Currency == "" || e.Source == "" || e.FetchedAt == "" {
			return nil, fmt.Errorf("pricing %q: currency, source and fetched_at are required", k)
		}
	}
	return &PricingTable{Entries: doc.Prices}, nil
}

// Lookup resolves provider/model, then model, then "*".
func (p *PricingTable) Lookup(provider, model string) (PriceEntry, bool) {
	if p == nil {
		return PriceEntry{}, false
	}
	keys := []string{}
	if provider != "" && model != "" {
		keys = append(keys, provider+"/"+model)
	}
	if model != "" {
		keys = append(keys, model)
	}
	keys = append(keys, "*")
	for _, k := range keys {
		if e, ok := p.Entries[k]; ok {
			return e, true
		}
	}
	return PriceEntry{}, false
}

// Cost converts reported tokens to money using the entry's per-million prices.
func (e PriceEntry) Cost(input, output, cached int64) float64 {
	return (float64(input)*e.InputPerMTok + float64(output)*e.OutputPerMTok + float64(cached)*e.CachedPerMTok) / 1_000_000
}

// AnnotateUsage fills the cost fields of a usage snapshot from a pricing table.
// It never invents an amount: unreported tokens, missing prices and invalid
// pricing tables all produce an explicit status with a null amount.
func (p *PricingTable) AnnotateUsage(u ports.Usage, pricingErr error) ports.Usage {
	if !u.Reported {
		u.CostStatus = "unreported_tokens"
		u.CostUSD = 0
		return u
	}
	if pricingErr != nil {
		u.CostStatus = "invalid_pricing"
		return u
	}
	if p == nil {
		u.CostStatus = "no_pricing"
		return u
	}
	entry, ok := p.Lookup(u.Provider, u.Model)
	if !ok {
		u.CostStatus = "no_pricing"
		return u
	}
	u.CostUSD = entry.Cost(u.InputTokens, u.OutputTokens, u.CachedInputTokens)
	u.Currency = entry.Currency
	u.CostStatus = "ok"
	return u
}
