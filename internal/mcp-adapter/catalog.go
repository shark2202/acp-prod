package mcpadapter

import (
	"regexp"
	"strings"

	"acpprod/internal/ports"
)

// The MCP tool set is generated from OpenAPI: an operation becomes an MCP tool
// when it carries the x-acp-tool/x-acp-scope/x-acp-risk extensions. The catalog
// markdown is the human-facing directory, reconciled against the generated set
// (FR-MCP2). There is deliberately no second hand-written tool list.

var catalogNameRe = regexp.MustCompile("`(acp_[a-z0-9_]+)`")

// forbiddenTools are the explicitly-not-provided tools (catalog §2.6 / FR-MCP5,
// FR-A4): an agent must never decide its own approval or reply to its own
// escalation.
var forbiddenTools = map[string]bool{
	"acp_approval_decide":  true,
	"acp_escalation_reply": true,
}

// Tool is one MCP tool. For OpenAPI-generated tools Operation is the backing
// operationId; for catalog-parsed tools it is unused (the catalog only carries
// documentation metadata for the reconciliation diff).
type Tool struct {
	Name      string
	Scope     string // mcp:self|mcp:operator|mcp:admin
	Risk      string // read|low|medium|high
	Operation string // backing OpenAPI operationId (set by ToolsFromSpec)
	Method    string // backing HTTP method, lower-case (set by ToolsFromSpec)
	Path      string // backing OpenAPI path template (set by ToolsFromSpec)
}

func scopeFromCell(cell string) string {
	s := strings.ToLower(strings.TrimSpace(cell))
	switch s {
	case "self", "mcp:self":
		return "mcp:self"
	case "operator", "mcp:operator":
		return "mcp:operator"
	case "admin", "mcp:admin":
		return "mcp:admin"
	}
	return ""
}

func normalizeRisk(cell string) string {
	r := strings.ToLower(strings.TrimSpace(cell))
	switch r {
	case "read", "low", "medium", "high":
		return r
	}
	return ""
}

func catalogErr(msg string) *ports.Error {
	return &ports.Error{Code: "mcp_catalog_mismatch", HTTPStatus: 500, Message: msg}
}

func unquote(s string) string {
	return strings.Trim(strings.TrimSpace(s), "\"'")
}

// ToolsFromSpec generates the MCP tool set from an OpenAPI document (the single
// generation source, docs/09 §5, catalog §1). An operation is a tool iff it
// declares x-acp-tool; it must then also declare a valid x-acp-scope and
// x-acp-risk, otherwise generation fails closed. Forbidden tools are never
// generated.
func ToolsFromSpec(spec []byte) ([]Tool, error) {
	var tools []Tool
	seen := map[string]bool{}

	var cur Tool
	var curPath, curMethod string
	hasTool := false
	flush := func() error {
		if !hasTool {
			return nil
		}
		if cur.Name == "" || cur.Scope == "" || cur.Risk == "" || cur.Operation == "" {
			return catalogErr("incomplete x-acp metadata for operation " + cur.Operation)
		}
		if cur.Method == "" || cur.Path == "" {
			return catalogErr("operation " + cur.Operation + " has no backing HTTP method/path")
		}
		if seen[cur.Name] {
			return catalogErr("duplicate MCP tool " + cur.Name)
		}
		seen[cur.Name] = true
		if !forbiddenTools[cur.Name] {
			tools = append(tools, cur)
		}
		return nil
	}

	for _, line := range strings.Split(string(spec), "\n") {
		t := strings.TrimSpace(line)
		indent := len(line) - len(strings.TrimLeft(line, " "))
		switch {
		case indent == 2 && strings.HasPrefix(t, "/") && strings.HasSuffix(t, ":"):
			curPath = strings.TrimSuffix(t, ":")
			curMethod = ""
		case indent == 4 && isHTTPMethodLine(t):
			curMethod = strings.TrimSuffix(t, ":")
		case strings.HasPrefix(t, "operationId:"):
			if err := flush(); err != nil {
				return nil, err
			}
			cur = Tool{Operation: unquote(strings.TrimPrefix(t, "operationId:")), Method: curMethod, Path: curPath}
			hasTool = false
		case strings.HasPrefix(t, "x-acp-tool:"):
			cur.Name = unquote(strings.TrimPrefix(t, "x-acp-tool:"))
			hasTool = true
		case strings.HasPrefix(t, "x-acp-scope:"):
			cur.Scope = scopeFromCell(strings.TrimPrefix(t, "x-acp-scope:"))
		case strings.HasPrefix(t, "x-acp-risk:"):
			cur.Risk = normalizeRisk(strings.TrimPrefix(t, "x-acp-risk:"))
		}
	}
	if err := flush(); err != nil {
		return nil, err
	}
	return tools, nil
}

// isHTTPMethodLine reports whether a YAML line is an OpenAPI operation key at
// the path-item indentation (indent 4). The trailing colon is required.
func isHTTPMethodLine(t string) bool {
	if !strings.HasSuffix(t, ":") {
		return false
	}
	switch strings.TrimSuffix(t, ":") {
	case "get", "post", "put", "patch", "delete", "head", "options":
		return true
	}
	return false
}

// ParseCatalog extracts tools from the markdown catalog's §2 tables. A row may
// declare one or two tools (e.g. `acp_trigger_activate` /
// `acp_trigger_deactivate`); each name becomes its own tool with the row's
// scope and risk. Forbidden tools are excluded. The catalog is the
// documentation side of the FR-MCP2 reconciliation; it carries no operations.
func ParseCatalog(md []byte) []Tool {
	var tools []Tool
	seen := map[string]bool{}
	for _, line := range strings.Split(string(md), "\n") {
		t := strings.TrimSpace(line)
		if !strings.HasPrefix(t, "|") {
			continue
		}
		cells := strings.Split(t, "|")
		if len(cells) < 4 {
			continue
		}
		names := catalogNameRe.FindAllStringSubmatch(cells[1], -1)
		if len(names) == 0 {
			continue
		}
		scope := scopeFromCell(cells[2])
		if scope == "" {
			continue
		}
		risk := normalizeRisk(cells[3])
		for _, m := range names {
			name := m[1]
			if forbiddenTools[name] || seen[name] {
				continue
			}
			seen[name] = true
			tools = append(tools, Tool{Name: name, Scope: scope, Risk: risk})
		}
	}
	return tools
}
