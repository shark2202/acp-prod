package mcptransport

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"io"
	"sort"

	mcpadapter "acpprod/internal/mcp-adapter"
)

const (
	protocolVersion = "2025-06-18"
	serverName      = "acp-prod-mcp"
	serverVersion   = "1.0.0"
	maxLineBytes    = 4 << 20
)

// Caller executes one tool. isError marks a tool-level failure (bad args, API
// rejection); a non-nil error is a protocol-level failure and is sanitized.
type Caller interface {
	Call(ctx context.Context, tool string, args map[string]any) (content []byte, isError bool, err error)
}

// Server speaks newline-delimited JSON-RPC 2.0 on a reader/writer pair (the MCP
// stdio transport). It has no globals and no logging: stdout is the protocol.
type Server struct {
	Tools   []mcpadapter.Tool
	Caller  Caller
	Name    string
	Version string
	// Scopes is the token's granted scope set (mcp:self/operator/admin). nil
	// keeps the historical "all tools" behavior for in-process tests; an empty
	// non-nil slice exposes none. cmd/acp-mcp always sets it from /v1/whoami.
	Scopes []string
}

// NewServer builds a server over the generated catalog; stdio and
// Streamable HTTP share it.
func NewServer(tools []mcpadapter.Tool, caller Caller) *Server {
	return &Server{Tools: tools, Caller: caller, Name: serverName, Version: serverVersion}
}

// Serve reads JSON-RPC messages until EOF or context cancellation. Notifications
// (no id) produce no response.
func (s *Server) Serve(ctx context.Context, in io.Reader, out io.Writer) error {
	sc := bufio.NewScanner(in)
	sc.Buffer(make([]byte, 64<<10), maxLineBytes)
	enc := json.NewEncoder(out)
	for sc.Scan() {
		if err := ctx.Err(); err != nil {
			return err
		}
		line := bytes.TrimSpace(sc.Bytes())
		if len(line) == 0 {
			continue
		}
		var req rpcRequest
		if err := json.Unmarshal(line, &req); err != nil {
			if err := enc.Encode(rpcResponse{JSONRPC: "2.0", Error: &rpcError{Code: -32700, Message: "parse error"}}); err != nil {
				return err
			}
			continue
		}
		if len(req.ID) == 0 {
			continue // notification
		}
		if err := enc.Encode(s.handle(ctx, req)); err != nil {
			return err
		}
	}
	return sc.Err()
}

func (s *Server) handle(ctx context.Context, req rpcRequest) rpcResponse {
	switch req.Method {
	case "initialize":
		version := protocolVersion
		var p struct {
			ProtocolVersion string `json:"protocolVersion"`
		}
		if json.Unmarshal(req.Params, &p) == nil && p.ProtocolVersion != "" {
			version = p.ProtocolVersion
		}
		return okResponse(req.ID, map[string]any{
			"protocolVersion": version,
			"capabilities":    map[string]any{"tools": map[string]any{"listChanged": false}},
			"serverInfo":      map[string]string{"name": s.Name, "version": s.Version},
		})
	case "ping":
		return okResponse(req.ID, map[string]any{})
	case "tools/list":
		return okResponse(req.ID, map[string]any{"tools": s.descriptors()})
	case "tools/call":
		var p struct {
			Name      string         `json:"name"`
			Arguments map[string]any `json:"arguments"`
		}
		if err := json.Unmarshal(req.Params, &p); err != nil || p.Name == "" {
			return errorResponse(req.ID, -32602, "invalid params")
		}
		if !s.toolAllowed(p.Name) {
			return errorResponse(req.ID, -32601, "method not found")
		}
		if s.Caller == nil {
			return errorResponse(req.ID, -32603, "no caller")
		}
		content, isErr, err := s.Caller.Call(ctx, p.Name, p.Arguments)
		if err != nil {
			// Sanitize: no internal detail or argument values on the wire.
			return okResponse(req.ID, toolResult([]byte(`{"error":"tool_call_failed"}`), true))
		}
		return okResponse(req.ID, toolResult(content, isErr))
	default:
		return errorResponse(req.ID, -32601, "method not found")
	}
}

// scopeAllows applies the MCP preset hierarchy: admin implies operator implies
// self; "*" and admin:* are administrator scopes. A nil Scopes slice keeps the
// historical in-process "all tools" behavior.
func (s *Server) scopeAllows(required string) bool {
	if s.Scopes == nil {
		return true
	}
	if required == "" {
		return true
	}
	for _, granted := range s.Scopes {
		switch granted {
		case "*", "admin:*", "mcp:admin":
			return true
		case "mcp:operator":
			if required == "mcp:self" || required == "mcp:operator" {
				return true
			}
		case "mcp:self":
			if required == "mcp:self" {
				return true
			}
		default:
			if granted == required {
				return true
			}
		}
	}
	return false
}

func (s *Server) toolAllowed(name string) bool {
	for _, t := range s.Tools {
		if t.Name == name {
			return s.scopeAllows(t.Scope)
		}
	}
	return false
}

// descriptors renders tools/list. Path parameters are advertised as required
// strings; the backing operation may accept more (additionalProperties keeps
// query/body arguments expressible without a hand-written second schema).
func (s *Server) descriptors() []map[string]any {
	tools := append([]mcpadapter.Tool(nil), s.Tools...)
	sort.Slice(tools, func(i, j int) bool { return tools[i].Name < tools[j].Name })
	out := make([]map[string]any, 0, len(tools))
	for _, t := range tools {
		if !s.scopeAllows(t.Scope) {
			continue
		}
		props := map[string]any{}
		var required []string
		for _, p := range pathParams(t.Path) {
			props[p] = map[string]any{"type": "string"}
			required = append(required, p)
		}
		schema := map[string]any{"type": "object", "properties": props, "additionalProperties": true}
		if len(required) > 0 {
			schema["required"] = required
		}
		out = append(out, map[string]any{
			"name":        t.Name,
			"description": "ACP control-plane tool " + t.Name + " (operation " + t.Operation + ")",
			"inputSchema": schema,
		})
	}
	return out
}

func toolResult(content []byte, isError bool) map[string]any {
	return map[string]any{
		"content": []map[string]string{{"type": "text", "text": string(content)}},
		"isError": isError,
	}
}

type rpcRequest struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id"`
	Method  string          `json:"method"`
	Params  json.RawMessage `json:"params"`
}

type rpcResponse struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id,omitempty"`
	Result  any             `json:"result,omitempty"`
	Error   *rpcError       `json:"error,omitempty"`
}

type rpcError struct {
	Code    int    `json:"code"`
	Message string `json:"message"`
}

func okResponse(id json.RawMessage, result any) rpcResponse {
	return rpcResponse{JSONRPC: "2.0", ID: id, Result: result}
}

func errorResponse(id json.RawMessage, code int, msg string) rpcResponse {
	return rpcResponse{JSONRPC: "2.0", ID: id, Error: &rpcError{Code: code, Message: msg}}
}
