// Package mcpapps implements the MCP Apps bridge for the terminal: L1 safe
// result fallback, L3 registered versioned adapters (pure data mapping, never
// script execution) and the explicit browser handoff hint (L2).
package mcpapps

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"sort"
	"strings"

	"acpprod/internal/genui"
)

// SignatureOf derives the schema signature an adapter is registered under.
func SignatureOf(appID, version, schema string) string {
	sum := sha256.Sum256([]byte(appID + "|" + version + "|" + schema))
	return hex.EncodeToString(sum[:])
}

// Component is a terminal-native component produced by an L3 adapter.
type Component struct {
	Kind  string           `json:"kind"`
	Label string           `json:"label,omitempty"`
	Value string           `json:"value,omitempty"`
	Unit  string           `json:"unit,omitempty"`
	Items []map[string]any `json:"items,omitempty"`
	Lines []string         `json:"lines,omitempty"`
}

// Adapter maps an app's structured payload to terminal components. It only
// reads whitelisted data fields and never executes app scripts.
type Adapter struct {
	AppID     string
	Version   string
	Signature string
	Map       func(st map[string]any) ([]Component, bool)
}

// Registry holds the registered adapters keyed by app id and version.
type Registry struct {
	adapters map[string]Adapter
}

// NewRegistry returns a registry with the built-in example adapter.
func NewRegistry() *Registry {
	r := &Registry{adapters: map[string]Adapter{}}
	r.Register(incidentAdapter())
	return r
}

// Register adds one adapter.
func (r *Registry) Register(a Adapter) {
	r.adapters[a.AppID+"@"+a.Version] = a
}

func (r *Registry) lookup(appID, version string) (Adapter, bool) {
	a, ok := r.adapters[appID+"@"+version]
	return a, ok
}

// View is the resolved terminal view of one tool result.
type View struct {
	Level            string            `json:"level"`
	Mode             string            `json:"mode"`
	CallID           string            `json:"call_id"`
	ResultVersion    int64             `json:"result_version"`
	Components       []Component       `json:"components,omitempty"`
	Structured       map[string]any    `json:"structured,omitempty"`
	Text             string            `json:"text,omitempty"`
	Message          string            `json:"message,omitempty"`
	AppRef           *genui.AppRef     `json:"app_ref,omitempty"`
	HandoffAvailable bool              `json:"handoff_available"`
	HandoffHint      map[string]string `json:"handoff_hint,omitempty"`
}

// Resolve renders a result at the highest level the client can support:
// L3 when a registered adapter matches the app version and signature, else L1
// structured or safe text, else an explicit "cannot display" message.
func Resolve(res genui.Result, reg *Registry, caps genui.Caps) View {
	v := View{CallID: res.CallID, ResultVersion: res.ResultVersion, AppRef: res.AppRef}
	if reg == nil {
		reg = NewRegistry()
	}
	if res.AppRef != nil {
		if adapter, ok := reg.lookup(res.AppRef.AppID, res.AppRef.Version); ok && adapter.Signature == res.AppRef.Signature {
			if comps, ok := adapter.Map(res.Structured); ok {
				v.Level = "L3"
				v.Mode = "adapter"
				v.Components = comps
				return v
			}
		}
	}
	if len(res.Structured) > 0 {
		v.Level = "L1"
		v.Mode = "structured"
		v.Structured = res.Structured
		return v
	}
	if strings.TrimSpace(res.SafeText) != "" {
		v.Level = "L1"
		v.Mode = "text"
		v.Text = res.SafeText
		return v
	}
	v.Level = "L1"
	v.Mode = "unavailable"
	if res.AppRef != nil {
		v.Message = "只有应用资源（" + res.AppRef.AppID + " v" + res.AppRef.Version + "），没有结构化结果或安全摘要，当前终端无法显示"
		if caps.TrustedBridge {
			v.HandoffAvailable = true
			v.HandoffHint = map[string]string{
				"host":   "webui",
				"call":   res.CallID,
				"action": "genui handoff issue",
			}
		} else {
			v.Message += "；当前终端没有可信浏览器交接通道，保留 L1"
		}
	} else {
		v.Message = "(无结果)"
	}
	return v
}

// StructuredLines flattens a structured payload to deterministic key: value
// lines for hosts without a richer component.
func StructuredLines(st map[string]any) []string {
	if len(st) == 0 {
		return nil
	}
	var out []string
	keys := make([]string, 0, len(st))
	for k := range st {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	for _, k := range keys {
		out = append(out, k+": "+valueText(st[k]))
	}
	return out
}

func valueText(v any) string {
	switch t := v.(type) {
	case string:
		return t
	case json.Number:
		return t.String()
	case bool:
		if t {
			return "true"
		}
		return "false"
	case nil:
		return "-"
	default:
		raw, err := json.Marshal(t)
		if err != nil {
			return "-"
		}
		return string(raw)
	}
}

// incidentAdapter is the registered L3 adapter for acme.incident v2.
func incidentAdapter() Adapter {
	const appID, version, schema = "acme.incident", "2", "incident-metrics-v1"
	return Adapter{
		AppID:     appID,
		Version:   version,
		Signature: SignatureOf(appID, version, schema),
		Map: func(st map[string]any) ([]Component, bool) {
			if st == nil {
				return nil, false
			}
			title, _ := st["title"].(string)
			unit, _ := st["unit"].(string)
			items, ok := st["items"].([]any)
			if !ok {
				return nil, false
			}
			var comps []Component
			if title != "" {
				comps = append(comps, Component{Kind: "text", Lines: []string{title}})
			}
			for _, it := range items {
				m, ok := it.(map[string]any)
				if !ok {
					continue
				}
				label, _ := m["label"].(string)
				value := valueText(m["value"])
				if label == "" {
					return nil, false
				}
				comps = append(comps, Component{Kind: "metric", Label: label, Value: value, Unit: unit})
			}
			if len(comps) == 0 {
				return nil, false
			}
			return comps, true
		},
	}
}

// IncidentAppID and IncidentAppVersion expose the registered adapter identity.
const (
	IncidentAppID      = "acme.incident"
	IncidentAppVersion = "2"
)

// ExpectedIncidentSignature is the signature the built-in adapter requires.
func ExpectedIncidentSignature() string {
	return SignatureOf(IncidentAppID, IncidentAppVersion, "incident-metrics-v1")
}
