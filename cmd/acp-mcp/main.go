// Command acp-mcp serves the generated ACP MCP tool catalog over the MCP stdio
// transport. It is a thin bridge: each tool call becomes the backing /v1
// operation on the local control plane, so authz, validation, audit and
// observability stay in the API.
//
// The token comes from ACP_PROD_MCP_TOKEN (falling back to ACP_PROD_TOKEN) and
// is never written to argv, stdout or logs: stdout is the JSON-RPC wire.
package main

import (
	"context"
	"flag"
	"fmt"
	"os"

	mcpadapter "acpprod/internal/mcp-adapter"
	mcptransport "acpprod/internal/mcp-transport"
)

func main() {
	spec := flag.String("spec", envOr("ACP_PROD_OPENAPI", ""), "OpenAPI document carrying x-acp-* tools (required)")
	baseURL := flag.String("url", envOr("ACP_PROD_API_URL", "http://127.0.0.1:8080"), "control-plane base URL")
	flag.Parse()

	if *spec == "" {
		fail("--spec or ACP_PROD_OPENAPI is required")
	}
	token := os.Getenv("ACP_PROD_MCP_TOKEN")
	if token == "" {
		token = os.Getenv("ACP_PROD_TOKEN")
	}
	if token == "" {
		fail("ACP_PROD_MCP_TOKEN (or ACP_PROD_TOKEN) is required")
	}
	raw, err := os.ReadFile(*spec)
	if err != nil {
		fail("read spec: " + err.Error())
	}
	tools, err := mcpadapter.ToolsFromSpec(raw)
	if err != nil {
		fail("load tools: " + err.Error())
	}
	if len(tools) == 0 {
		fail("spec contains no x-acp-* tools")
	}
	srv := mcptransport.NewServer(tools, mcptransport.NewBridge(*baseURL, token, tools))
	if err := srv.Serve(context.Background(), os.Stdin, os.Stdout); err != nil {
		fmt.Fprintln(os.Stderr, "acp-mcp:", err)
		os.Exit(1)
	}
}

func fail(msg string) {
	fmt.Fprintln(os.Stderr, "acp-mcp:", msg)
	os.Exit(2)
}

func envOr(key, def string) string {
	if v := os.Getenv(key); v != "" {
		return v
	}
	return def
}
