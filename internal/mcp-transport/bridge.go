// Package mcptransport serves the generated ACP MCP tool catalog over the MCP
// stdio transport. Each tool call is bridged to its backing /v1 operation over
// HTTP (the same handlers the access plane uses), so the transport never
// reimplements resource semantics and the wire behavior is the API's behavior.
package mcptransport

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"

	mcpadapter "acpprod/internal/mcp-adapter"
)

const maxResponseBytes = 1 << 20

// Bridge maps one MCP tool name to a live /v1 request.
type Bridge struct {
	baseURL string
	token   string
	client  *http.Client
	tools   []mcpadapter.Tool
	byName  map[string]mcpadapter.Tool
}

// NewBridge builds a bridge. The token is sent as a Bearer credential and is
// never logged. The base URL is operator-configured (local control plane by
// default); this is not a tenant-controlled outbound target.
func NewBridge(baseURL, token string, tools []mcpadapter.Tool) *Bridge {
	idx := make(map[string]mcpadapter.Tool, len(tools))
	for _, t := range tools {
		idx[t.Name] = t
	}
	return &Bridge{
		baseURL: strings.TrimRight(baseURL, "/"),
		token:   token,
		client:  &http.Client{Timeout: 15 * time.Second},
		tools:   tools,
		byName:  idx,
	}
}

// Tools returns the catalog the bridge was built from.
func (b *Bridge) Tools() []mcpadapter.Tool { return b.tools }

// Call invokes one tool. Path parameters are substituted from args; for
// GET/DELETE the remaining args become the query string, otherwise they become
// the JSON body. A non-2xx response is a tool error carrying the problem code,
// not a transport failure.
func (b *Bridge) Call(ctx context.Context, tool string, args map[string]any) ([]byte, bool, error) {
	t, ok := b.byName[tool]
	if !ok {
		return nil, false, fmt.Errorf("unknown tool %q", tool)
	}
	path := t.Path
	used := map[string]bool{}
	for _, p := range pathParams(path) {
		v, ok := args[p]
		if !ok || v == nil {
			return nil, false, fmt.Errorf("missing path parameter %q", p)
		}
		path = strings.ReplaceAll(path, "{"+p+"}", url.PathEscape(fmt.Sprint(v)))
		used[p] = true
	}
	rest := make(map[string]any, len(args))
	for k, v := range args {
		if !used[k] {
			rest[k] = v
		}
	}
	u := b.baseURL + path
	method := strings.ToUpper(t.Method)
	var body io.Reader
	switch method {
	case http.MethodGet, http.MethodDelete, http.MethodHead:
		q := url.Values{}
		for k, v := range rest {
			if list, ok := v.([]any); ok {
				for _, item := range list {
					q.Add(k, fmt.Sprint(item))
				}
				continue
			}
			q.Set(k, fmt.Sprint(v))
		}
		if len(q) > 0 {
			u += "?" + q.Encode()
		}
	default:
		if len(rest) > 0 {
			raw, err := json.Marshal(rest)
			if err != nil {
				return nil, false, err
			}
			body = bytes.NewReader(raw)
		}
	}
	req, err := http.NewRequestWithContext(ctx, method, u, body)
	if err != nil {
		return nil, false, err
	}
	req.Header.Set("Authorization", "Bearer "+b.token)
	req.Header.Set("X-ACP-Surface", "mcp")
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := b.client.Do(req)
	if err != nil {
		return nil, false, err
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(io.LimitReader(resp.Body, maxResponseBytes))
	if resp.StatusCode >= 200 && resp.StatusCode < 300 {
		if len(raw) == 0 {
			raw = []byte(`{"ok":true}`)
		}
		return raw, false, nil
	}
	code := "http_" + resp.Status
	var problem struct {
		Code   string `json:"code"`
		Errors []struct {
			Field string `json:"field"`
		} `json:"errors"`
	}
	if json.Unmarshal(raw, &problem) == nil && problem.Code != "" {
		code = problem.Code
	}
	payload := map[string]any{"error": code}
	// Carry the structured JSON Pointers of a field-level rejection through the
	// tool result, so an MCP caller sees which argument was refused instead of
	// only the problem code (FR-SEN16 acp_supervision_set field rejection).
	var fields []string
	for _, e := range problem.Errors {
		if e.Field != "" {
			fields = append(fields, e.Field)
		}
	}
	if len(fields) > 0 {
		payload["fields"] = fields
	}
	out, _ := json.Marshal(payload)
	return out, true, nil
}

// pathParams returns the {name} parameters of an OpenAPI path template.
func pathParams(path string) []string {
	var out []string
	for {
		i := strings.IndexByte(path, '{')
		if i < 0 {
			return out
		}
		j := strings.IndexByte(path[i:], '}')
		if j < 0 {
			return out
		}
		out = append(out, path[i+1:i+j])
		path = path[i+j+1:]
	}
}
