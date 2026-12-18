// Package genui owns the shared GenUI semantic contract: versioned workbench
// definitions, capability negotiation, immutable intent projection, scoped
// action authorization, cross-client approval adjudication and explicit browser
// handoff tickets.
package genui

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"sort"
	"strconv"
)

// SchemaVersion is the only definition schema this build compiles.
const SchemaVersion = 1

// Navigation is the page entry list. Placement is a semantic token ("top" or
// "side"); the client maps it to its own layout.
type Navigation struct {
	Placement string   `json:"placement"`
	Items     []string `json:"items"`
}

// Page names one root node.
type Page struct {
	Root string `json:"root"`
}

// Node is one static component call in the definition tree.
type Node struct {
	Kind      string          `json:"kind"`
	Title     string          `json:"title,omitempty"`
	Label     string          `json:"label,omitempty"`
	Text      string          `json:"text,omitempty"`
	Query     string          `json:"query,omitempty"`
	Action    string          `json:"action,omitempty"`
	Primary   string          `json:"primary,omitempty"`
	Secondary string          `json:"secondary,omitempty"`
	Unit      string          `json:"unit,omitempty"`
	Group     string          `json:"group,omitempty"`
	Content   string          `json:"content,omitempty"`
	Columns   json.RawMessage `json:"columns,omitempty"`
	Children  []string        `json:"children,omitempty"`
}

// ActionDef is a definition-level action reference. Params are pre-bound
// arguments; runtime-bound arguments are added when the intent is submitted.
type ActionDef struct {
	Kind   string         `json:"kind"`
	Page   string         `json:"page,omitempty"`
	Params map[string]any `json:"params,omitempty"`
}

// Definition is the authored workbench definition (proposal format).
type Definition struct {
	Schema     int                  `json:"schema"`
	Base       int64                `json:"base,omitempty"`
	Theme      string               `json:"theme"`
	Home       string               `json:"home"`
	Navigation Navigation           `json:"navigation"`
	Pages      map[string]Page      `json:"pages"`
	Nodes      map[string]Node      `json:"nodes"`
	Queries    map[string]string    `json:"queries"`
	Actions    map[string]ActionDef `json:"actions"`
}

// Plan is a compiled, validated definition bound to one revision.
type Plan struct {
	Schema     int                  `json:"schema"`
	Generation int64                `json:"generation"`
	Theme      string               `json:"theme"`
	Home       string               `json:"home"`
	Navigation Navigation           `json:"navigation"`
	Pages      map[string]Page      `json:"pages"`
	Nodes      map[string]Node      `json:"nodes"`
	Queries    map[string]string    `json:"queries"`
	Actions    map[string]ActionDef `json:"actions"`
	Digest     string               `json:"digest"`
}

// Caps is the client-computed terminal/browser capability set. The model can
// never declare these; the server intersects them with registry requirements.
type Caps struct {
	SchemaVersions    []int    `json:"schema_versions"`
	ComponentKinds    []string `json:"component_kinds"`
	Width             int      `json:"width"`
	Height            int      `json:"height"`
	Interactive       bool     `json:"interactive"`
	Color             bool     `json:"color"`
	Unicode           bool     `json:"unicode"`
	AvailableCommands []string `json:"available_commands"`
	TrustedBridge     bool     `json:"trusted_bridge"`
	Adapters          []string `json:"adapters"`
}

// Intent is one immutable business action proposal.
type Intent struct {
	Operation       string         `json:"operation"`
	ResourceID      string         `json:"resource_id"`
	ExpectedVersion int64          `json:"expected_version"`
	Args            map[string]any `json:"args"`
	CanonicalArgs   string         `json:"canonical_args"`
	IntentID        string         `json:"intent_id"`
}

// FieldError is one compile diagnostic with a JSON pointer.
type FieldError struct {
	Code    string `json:"code"`
	Pointer string `json:"pointer"`
	Message string `json:"message"`
}

// CanonicalJSON renders v with sorted object keys and no insignificant space.
// Maps marshal with sorted keys in encoding/json; numbers arrive as json.Number
// so integral values keep their exact spelling.
func CanonicalJSON(v any) string {
	b, err := json.Marshal(v)
	if err != nil {
		return "null"
	}
	return string(b)
}

// CanonicalArgs validates that args is a JSON object and returns its canonical
// form. Nil becomes "{}".
func CanonicalArgs(args map[string]any) string {
	if args == nil {
		return "{}"
	}
	return CanonicalJSON(args)
}

// IntentID derives the stable idempotency identity from the intent content.
// Same operation, target, expected version and canonical args always produce
// the same id; any difference produces a different one.
func IntentID(scopeKey string, op string, resourceID string, expectedVersion int64, canonicalArgs string) string {
	h := sha256.New()
	for _, part := range []string{scopeKey, op, resourceID, strconv.FormatInt(expectedVersion, 10), canonicalArgs} {
		h.Write([]byte(part))
		h.Write([]byte{0})
	}
	return "int_" + hex.EncodeToString(h.Sum(nil))[:32]
}

// NewIntent builds a canonical intent for one scope.
func NewIntent(scopeKey, op, resourceID string, expectedVersion int64, args map[string]any) Intent {
	canon := CanonicalArgs(args)
	return Intent{
		Operation:       op,
		ResourceID:      resourceID,
		ExpectedVersion: expectedVersion,
		Args:            args,
		CanonicalArgs:   canon,
		IntentID:        IntentID(scopeKey, op, resourceID, expectedVersion, canon),
	}
}

// ScopeKey is the stable partition for one principal in one environment.
func ScopeKey(principal, workspaceID, environmentID string) string {
	return principal + "|" + workspaceID + "|" + environmentID
}

// SortedKeys returns the map keys in stable order.
func SortedKeys[V any](m map[string]V) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

// RegisteredIntent is the projection of one available business action. Both
// clients derive the same triple from the same definition and data snapshot.
type RegisteredIntent struct {
	Operation       string         `json:"operation"`
	ResourceID      string         `json:"resource_id"`
	ExpectedVersion int64          `json:"expected_version"`
	CanonicalArgs   string         `json:"canonical_args"`
	IntentID        string         `json:"intent_id"`
	Risky           bool           `json:"risky"`
	Scope           string         `json:"scope"`
	Args            map[string]any `json:"-"`
}
