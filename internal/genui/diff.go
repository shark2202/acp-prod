package genui

import (
	"encoding/json"
	"fmt"
	"sort"
)

// FieldDiff is one structural difference between two workbench definitions.
// Only structure and symbols are compared; definitions never hold business data.
type FieldDiff struct {
	Pointer string `json:"pointer"`
	Kind    string `json:"kind"` // added | removed | changed
	Before  any    `json:"before,omitempty"`
	After   any    `json:"after,omitempty"`
}

const maxDiffEntries = 256

// RevisionConflict is returned when a publish base does not match the current
// revision. It carries the current revision and a field-level diff so the
// client can show what changed without guessing.
type RevisionConflict struct {
	Base            int64       `json:"base"`
	CurrentRevision int64       `json:"current_revision"`
	CurrentDigest   string      `json:"current_digest,omitempty"`
	Diff            []FieldDiff `json:"diff"`
	Message         string      `json:"detail"`
}

func (e *RevisionConflict) Error() string { return e.Message }

// ConflictBody is the JSON body written for a 409 revision conflict. It keeps
// the problem fields (code/status/detail) and adds the diff payload.
func (e *RevisionConflict) ConflictBody() map[string]any {
	return map[string]any{
		"type":             "https://acp.prod/errors/revision_conflict",
		"title":            "Conflict",
		"status":           409,
		"code":             "revision_conflict",
		"detail":           e.Message,
		"base":             e.Base,
		"current_revision": e.CurrentRevision,
		"current_digest":   e.CurrentDigest,
		"diff":             e.Diff,
	}
}

func flattenDefinition(raw []byte, prefix string, out map[string]any) {
	if len(raw) == 0 {
		return
	}
	var doc any
	if err := json.Unmarshal(raw, &doc); err != nil {
		return
	}
	flattenValue(doc, prefix, out)
}

func flattenValue(v any, prefix string, out map[string]any) {
	if m, ok := v.(map[string]any); ok {
		if len(m) == 0 {
			out[prefix] = map[string]any{}
			return
		}
		for _, k := range SortedKeys(m) {
			flattenValue(m[k], prefix+"/"+k, out)
		}
		return
	}
	out[prefix] = v
}

// DiffDefinitions returns the structural/symbol field differences between two
// definition documents as JSON-pointer entries.
func DiffDefinitions(before, after []byte) []FieldDiff {
	b := map[string]any{}
	a := map[string]any{}
	flattenDefinition(before, "", b)
	flattenDefinition(after, "", a)
	keys := map[string]bool{}
	for k := range a {
		keys[k] = true
	}
	for k := range b {
		keys[k] = true
	}
	ordered := make([]string, 0, len(keys))
	for k := range keys {
		ordered = append(ordered, k)
	}
	sort.Strings(ordered)
	var diff []FieldDiff
	for _, k := range ordered {
		bv, bok := b[k]
		av, aok := a[k]
		ptr := k
		if ptr == "" {
			ptr = "/"
		}
		switch {
		case !bok && aok:
			diff = append(diff, FieldDiff{Pointer: ptr, Kind: "added", After: av})
		case bok && !aok:
			diff = append(diff, FieldDiff{Pointer: ptr, Kind: "removed", Before: bv})
		case CanonicalJSON(bv) != CanonicalJSON(av):
			diff = append(diff, FieldDiff{Pointer: ptr, Kind: "changed", Before: bv, After: av})
		}
		if len(diff) >= maxDiffEntries {
			break
		}
	}
	return diff
}

func conflictMessage(base, current int64) string {
	return fmt.Sprintf("base %d does not match current revision %d", base, current)
}
