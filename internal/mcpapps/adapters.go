package mcpapps

import (
	"encoding/json"
	"fmt"
	"os"
	"strings"
)

// AdapterConfig is the declarative on-disk adapter registration. Third-party
// apps register by dropping a JSON file and pointing ACP_PROD_GENUI_ADAPTERS
// (or --adapters) at it: no recompilation required. Mapping is declarative and
// reads whitelisted fields only, so an adapter can never execute app scripts.
type AdapterConfig struct {
	AppID       string `json:"app_id"`
	Version     string `json:"version"`
	Signature   string `json:"signature,omitempty"`
	Schema      string `json:"schema,omitempty"`
	Kind        string `json:"kind"` // metrics | keyvalue | list
	TitleField  string `json:"title_field,omitempty"`
	UnitField   string `json:"unit_field,omitempty"`
	ItemsField  string `json:"items_field,omitempty"`
	LabelField  string `json:"label_field,omitempty"`
	ValueField  string `json:"value_field,omitempty"`
	TextField   string `json:"text_field,omitempty"`
	DisplayName string `json:"display_name,omitempty"`
}

type adapterFile struct {
	Adapters []AdapterConfig `json:"adapters"`
}

// LoadAdapters reads one or more adapter config files and registers every
// valid entry on a fresh registry (built-ins included). Invalid files are
// reported so the caller can warn and continue at L1.
func LoadAdapters(paths []string) (*Registry, []string) {
	reg := NewRegistry()
	var warnings []string
	for _, path := range paths {
		path = strings.TrimSpace(path)
		if path == "" {
			continue
		}
		raw, err := os.ReadFile(path)
		if err != nil {
			warnings = append(warnings, fmt.Sprintf("adapter config %s: %v", path, err))
			continue
		}
		var file adapterFile
		if err := json.Unmarshal(raw, &file); err != nil {
			warnings = append(warnings, fmt.Sprintf("adapter config %s: %v", path, err))
			continue
		}
		for i, cfg := range file.Adapters {
			adapter, err := cfg.Build()
			if err != nil {
				warnings = append(warnings, fmt.Sprintf("adapter config %s entry %d: %v", path, i, err))
				continue
			}
			reg.Register(adapter)
		}
	}
	return reg, warnings
}

// AdaptersFromEnv splits ACP_PROD_GENUI_ADAPTERS (os.PathListSeparator) and
// loads the configured adapters.
func AdaptersFromEnv() (*Registry, []string) {
	raw := strings.TrimSpace(os.Getenv("ACP_PROD_GENUI_ADAPTERS"))
	if raw == "" {
		return NewRegistry(), nil
	}
	return LoadAdapters(strings.Split(raw, string(os.PathListSeparator)))
}

func isHex64(s string) bool {
	if len(s) != 64 {
		return false
	}
	for _, c := range s {
		if (c < '0' || c > '9') && (c < 'a' || c > 'f') {
			return false
		}
	}
	return true
}

// Build validates the config and returns the runnable adapter.
func (cfg AdapterConfig) Build() (Adapter, error) {
	if cfg.AppID == "" || cfg.Version == "" {
		return Adapter{}, fmt.Errorf("app_id and version are required")
	}
	sig := strings.ToLower(strings.TrimSpace(cfg.Signature))
	if sig == "" {
		if cfg.Schema == "" {
			return Adapter{}, fmt.Errorf("signature or schema is required")
		}
		sig = SignatureOf(cfg.AppID, cfg.Version, cfg.Schema)
	}
	if !isHex64(sig) {
		return Adapter{}, fmt.Errorf("signature must be a 64-char sha256 hex string")
	}
	switch cfg.Kind {
	case "metrics":
		return metricsAdapter(cfg, sig)
	case "keyvalue":
		return keyvalueAdapter(cfg, sig)
	case "list":
		return listAdapter(cfg, sig)
	default:
		return Adapter{}, fmt.Errorf("unknown adapter kind %q (want metrics|keyvalue|list)", cfg.Kind)
	}
}

func fieldOr(v, def string) string {
	if strings.TrimSpace(v) == "" {
		return def
	}
	return v
}

func metricsAdapter(cfg AdapterConfig, sig string) (Adapter, error) {
	titleField := fieldOr(cfg.TitleField, "title")
	unitField := fieldOr(cfg.UnitField, "unit")
	itemsField := fieldOr(cfg.ItemsField, "items")
	labelField := fieldOr(cfg.LabelField, "label")
	valueField := fieldOr(cfg.ValueField, "value")
	return Adapter{
		AppID: cfg.AppID, Version: cfg.Version, Signature: sig,
		Map: func(st map[string]any) ([]Component, bool) {
			if st == nil {
				return nil, false
			}
			items, ok := st[itemsField].([]any)
			if !ok {
				return nil, false
			}
			unit, _ := st[unitField].(string)
			var comps []Component
			if title, _ := st[titleField].(string); title != "" {
				comps = append(comps, Component{Kind: "text", Lines: []string{title}})
			}
			for _, it := range items {
				m, ok := it.(map[string]any)
				if !ok {
					continue
				}
				label, _ := m[labelField].(string)
				if label == "" {
					return nil, false
				}
				comps = append(comps, Component{Kind: "metric", Label: label, Value: valueText(m[valueField]), Unit: unit})
			}
			if len(comps) == 0 {
				return nil, false
			}
			return comps, true
		},
	}, nil
}

func keyvalueAdapter(cfg AdapterConfig, sig string) (Adapter, error) {
	textField := fieldOr(cfg.TextField, "")
	return Adapter{
		AppID: cfg.AppID, Version: cfg.Version, Signature: sig,
		Map: func(st map[string]any) ([]Component, bool) {
			if st == nil {
				return nil, false
			}
			var comps []Component
			if textField != "" {
				if text, _ := st[textField].(string); text != "" {
					comps = append(comps, Component{Kind: "text", Lines: []string{text}})
				}
			}
			lines := StructuredLines(st)
			if len(lines) == 0 {
				return nil, false
			}
			comps = append(comps, Component{Kind: "list", Lines: lines})
			return comps, true
		},
	}, nil
}

func listAdapter(cfg AdapterConfig, sig string) (Adapter, error) {
	itemsField := fieldOr(cfg.ItemsField, "items")
	titleField := fieldOr(cfg.TitleField, "title")
	labelField := fieldOr(cfg.LabelField, "label")
	return Adapter{
		AppID: cfg.AppID, Version: cfg.Version, Signature: sig,
		Map: func(st map[string]any) ([]Component, bool) {
			if st == nil {
				return nil, false
			}
			items, ok := st[itemsField].([]any)
			if !ok {
				return nil, false
			}
			var lines []string
			if title, _ := st[titleField].(string); title != "" {
				lines = append(lines, title)
			}
			for _, it := range items {
				m, ok := it.(map[string]any)
				if !ok {
					continue
				}
				label, _ := m[labelField].(string)
				if label == "" {
					return nil, false
				}
				lines = append(lines, label)
			}
			if len(lines) == 0 {
				return nil, false
			}
			return []Component{{Kind: "list", Lines: lines}}, true
		},
	}, nil
}
