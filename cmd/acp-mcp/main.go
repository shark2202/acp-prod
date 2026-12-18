// Command acp-mcp serves the generated ACP MCP tool catalog over MCP stdio or
// Streamable HTTP. The integrated delivery binary exposes the same bridge as
// `app mcp`; both share internal/mcpbridge.
package main

import (
	"context"
	"os"

	"acpprod/internal/mcpbridge"
)

func main() {
	os.Exit(mcpbridge.Run(os.Args[1:], os.Stdin, os.Stdout, os.Stderr, os.Getenv))
}

func fetchScopes(ctx context.Context, baseURL, token string) ([]string, error) {
	return mcpbridge.FetchScopes(ctx, baseURL, token)
}
