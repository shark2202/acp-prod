package mcpadapter

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"sort"
	"strings"
	"time"

	"acpprod/internal/ports"
)

const defaultMaxResult = 64 << 10

var scopeRank = map[string]int{"mcp:self": 1, "mcp:operator": 2, "mcp:admin": 3}

// Handler executes a tool against the single resource service (the same /v1
// controllers the HTTP access plane uses). The adapter owns scope, validation,
// bounding and redaction, not resource semantics.
type Handler func(ctx context.Context, p ports.Principal, tool string, args map[string]any) (any, error)

// Options configures the adapter.
type Options struct {
	Handler        Handler
	MaxResultBytes int
	Now            func() time.Time
}

// Adapter implements ports.MCPToolAdapter.
type Adapter struct {
	tools  []Tool
	byName map[string]Tool
	opt    Options
}

var _ ports.MCPToolAdapter = (*Adapter)(nil)

// New builds an adapter over the parsed catalog. Forbidden tools are dropped.
func New(tools []Tool, opt Options) *Adapter {
	if opt.MaxResultBytes <= 0 {
		opt.MaxResultBytes = defaultMaxResult
	}
	if opt.Now == nil {
		opt.Now = time.Now
	}
	idx := make(map[string]Tool, len(tools))
	visible := make([]Tool, 0, len(tools))
	for _, t := range tools {
		if forbiddenTools[t.Name] {
			continue
		}
		idx[t.Name] = t
		visible = append(visible, t)
	}
	return &Adapter{tools: visible, byName: idx, opt: opt}
}

// Generate implements ports.MCPToolAdapter. The OpenAPI document is the single
// generation source (docs/09 §5, catalog §1): a tool exists iff an operation
// carries x-acp-tool with a valid x-acp-scope and x-acp-risk. A tool with no
// backing operation is rejected by ToolsFromSpec, never silently emitted. The
// markdown catalog is reconciled against this set separately (Reconcile).
func (a *Adapter) Generate(_ context.Context, spec ports.ToolSpec) ([]ports.ToolDescriptor, error) {
	// The OpenAPI document is the sole generation source: an empty document is a
	// misconfiguration, not "zero tools". Fail closed so a missing spec can never
	// silently yield an empty (or, worse, hand-maintained) tool set (FR-MCP2).
	if len(bytes.TrimSpace(spec.Raw)) == 0 {
		return nil, &ports.Error{
			Code: "mcp_catalog_mismatch", HTTPStatus: 500,
			Message: "empty OpenAPI document: MCP tools must be generated from operations",
		}
	}
	tools, err := ToolsFromSpec(spec.Raw)
	if err != nil {
		return nil, err
	}
	out := make([]ports.ToolDescriptor, 0, len(tools))
	for _, t := range tools {
		out = append(out, ports.ToolDescriptor{
			Name:          t.Name,
			Description:   "ACP control-plane tool " + t.Name + " (operation " + t.Operation + ")",
			RequiredScope: t.Scope,
			Risk:          t.Risk,
			InputSchema: map[string]any{
				"type":                 "object",
				"additionalProperties": true,
			},
		})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out, nil
}

// Invoke implements ports.MCPToolAdapter: scope-gate, parse args, run the
// handler, then bound and redact the result (MCP3/MCP5/MCP6/A4).
func (a *Adapter) Invoke(ctx context.Context, p ports.Principal, tool string, args []byte) (ports.ToolResult, error) {
	if forbiddenTools[tool] {
		return ports.ToolResult{}, forbidden("tool is not provided over MCP")
	}
	t, ok := a.byName[tool]
	if !ok {
		// Unknown tools are indistinguishable from forbidden ones to the caller.
		return ports.ToolResult{}, forbidden("unknown tool")
	}
	if !scopeCovers(p.Scopes, t.Scope) {
		return ports.ToolResult{}, &ports.Error{
			Code: "insufficient_scope", HTTPStatus: 403,
			Message: "tool " + tool + " requires " + t.Scope,
		}
	}
	var noop map[string]any
	if raw := bytes.TrimSpace(args); len(raw) > 0 {
		if err := json.Unmarshal(raw, &noop); err != nil {
			return ports.ToolResult{}, &ports.Error{
				Code: "validation_failed", HTTPStatus: 422,
				Message: "args must be a JSON object", Pointers: []string{""},
			}
		}
	}
	if a.opt.Handler == nil {
		return ports.ToolResult{}, &ports.Error{Code: "mcp_unavailable", HTTPStatus: 503, Message: "no handler wired"}
	}
	res, err := a.opt.Handler(ctx, p, tool, noop)
	if err != nil {
		var pe *ports.Error
		if errors.As(err, &pe) {
			return ports.ToolResult{IsError: true, Content: mustJSON(map[string]any{"error": pe.Code})}, nil
		}
		// Internal errors are sanitized: no detail, no chain (MCP6 / 09 §5.3).
		return ports.ToolResult{IsError: true, Content: mustJSON(map[string]any{"error": "internal_error"})}, nil
	}
	redacted := redactValue(res)
	raw, _ := json.Marshal(redacted)
	if len(raw) > a.opt.MaxResultBytes {
		raw, _ = json.Marshal(map[string]any{
			"truncated": true,
			"result":    string(raw[:a.opt.MaxResultBytes]),
		})
	}
	return ports.ToolResult{Content: raw}, nil
}

// Visible returns the tool names a principal may invoke (visibility strictly
// tracks scope, MCP3).
func (a *Adapter) Visible(p ports.Principal) []string {
	var names []string
	for _, t := range a.tools {
		if scopeCovers(p.Scopes, t.Scope) {
			names = append(names, t.Name)
		}
	}
	sort.Strings(names)
	return names
}

// ReconcileReport is the MCP2 catalog reconciliation result.
type ReconcileReport struct {
	Missing []string
	Extra   []string
}

// Reconcile compares generated descriptors against the names declared in the
// catalog markdown (excluding forbidden tools). Both empty means FR-MCP2 holds.
func Reconcile(catalogMD []byte, descs []ports.ToolDescriptor) ReconcileReport {
	want := map[string]bool{}
	for _, t := range ParseCatalog(catalogMD) {
		want[t.Name] = true
	}
	got := map[string]bool{}
	for _, d := range descs {
		got[d.Name] = true
	}
	var rep ReconcileReport
	for n := range want {
		if !got[n] {
			rep.Missing = append(rep.Missing, n)
		}
	}
	for n := range got {
		if !want[n] {
			rep.Extra = append(rep.Extra, n)
		}
	}
	sort.Strings(rep.Missing)
	sort.Strings(rep.Extra)
	return rep
}

func forbidden(msg string) *ports.Error {
	return &ports.Error{Code: "forbidden", HTTPStatus: 403, Message: msg}
}

// scopeCovers reports whether the principal's scopes grant at least want.
func scopeCovers(have []string, want string) bool {
	if want == "" {
		return true
	}
	need := scopeRank[want]
	if need == 0 {
		return false
	}
	best := 0
	for _, s := range have {
		if r := scopeRank[s]; r > best {
			best = r
		}
	}
	return best >= need
}

func mustJSON(v any) []byte {
	b, _ := json.Marshal(v)
	return b
}

var sensitiveSubstrings = []string{
	"token", "secret", "password", "authorization", "api_key", "apikey",
	"cookie", "credential", "private_key", "access_key",
}

func sensitiveKey(k string) bool {
	l := strings.ToLower(k)
	for _, s := range sensitiveSubstrings {
		if strings.Contains(l, s) {
			return true
		}
	}
	return false
}

func sensitiveValue(s string) bool {
	l := strings.ToLower(strings.TrimSpace(s))
	if strings.HasPrefix(l, "bearer ") {
		return true
	}
	for _, p := range []string{"sk_", "sk-", "ghp_", "xoxb-", "akia"} {
		if strings.HasPrefix(l, p) {
			return true
		}
	}
	return false
}

// redactValue walks a decoded JSON value, replacing secret-bearing keys and
// secret-shaped string values. It never drops structure (keys stay visible).
func redactValue(v any) any {
	switch x := v.(type) {
	case map[string]any:
		out := make(map[string]any, len(x))
		for k, val := range x {
			if sensitiveKey(k) {
				out[k] = "[REDACTED]"
				continue
			}
			out[k] = redactValue(val)
		}
		return out
	case []any:
		out := make([]any, len(x))
		for i, val := range x {
			out[i] = redactValue(val)
		}
		return out
	case string:
		if sensitiveValue(x) {
			return "[REDACTED]"
		}
		return x
	default:
		return v
	}
}
