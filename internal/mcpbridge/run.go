// Package mcpbridge runs the ACP MCP tool bridge (stdio or Streamable HTTP).
// It is shared by cmd/acp-mcp and the integrated `app mcp` subcommand. stdout
// is reserved for the JSON-RPC wire: diagnostics always go to stderr.
package mcpbridge

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"net/http"
	"os"
	"strings"
	"time"

	mcpadapter "acpprod/internal/mcp-adapter"
	mcptransport "acpprod/internal/mcp-transport"
)

// Run executes the MCP bridge with cmd/acp-mcp flag and env semantics and
// returns the process exit code (0 ok, 1 serve error, 2 usage/config error).
func Run(args []string, stdin io.Reader, stdout, stderr io.Writer, getenv func(string) string) int {
	envOr := func(key, def string) string {
		if v := getenv(key); v != "" {
			return v
		}
		return def
	}
	fs := flag.NewFlagSet("mcp", flag.ContinueOnError)
	fs.SetOutput(stderr)
	spec := fs.String("spec", envOr("ACP_PROD_OPENAPI", ""), "OpenAPI document carrying x-acp-* tools (required)")
	baseURL := fs.String("url", envOr("ACP_PROD_API_URL", "http://127.0.0.1:8080"), "control-plane base URL")
	httpAddr := fs.String("http", "", "serve MCP Streamable HTTP on this address (empty = stdio)")
	if err := fs.Parse(args); err != nil {
		if err == flag.ErrHelp {
			return 0
		}
		return 2
	}
	fail := func(msg string) int {
		fmt.Fprintln(stderr, "acp-mcp:", msg)
		return 2
	}
	if *spec == "" {
		return fail("--spec or ACP_PROD_OPENAPI is required")
	}
	token := getenv("ACP_PROD_MCP_TOKEN")
	if token == "" {
		token = getenv("ACP_PROD_TOKEN")
	}
	if token == "" {
		return fail("ACP_PROD_MCP_TOKEN (or ACP_PROD_TOKEN) is required")
	}
	raw, err := os.ReadFile(*spec)
	if err != nil {
		return fail("read spec: " + err.Error())
	}
	tools, err := mcpadapter.ToolsFromSpec(raw)
	if err != nil {
		return fail("load tools: " + err.Error())
	}
	if len(tools) == 0 {
		return fail("spec contains no x-acp-* tools")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	scopes, err := FetchScopes(ctx, *baseURL, token)
	cancel()
	if err != nil {
		return fail("whoami: " + err.Error())
	}
	srv := mcptransport.NewServer(tools, mcptransport.NewBridge(*baseURL, token, tools))
	srv.Scopes = scopes
	if *httpAddr != "" {
		fmt.Fprintln(stderr, "acp-mcp: MCP HTTP listening on", *httpAddr)
		hs := &http.Server{
			Addr:              *httpAddr,
			Handler:           mcptransport.NewHTTPHandler(srv, token),
			ReadHeaderTimeout: 10 * time.Second,
			IdleTimeout:       120 * time.Second,
		}
		if err := hs.ListenAndServe(); err != nil && err != http.ErrServerClosed {
			return fail(err.Error())
		}
		return 0
	}
	if err := srv.Serve(context.Background(), stdin, stdout); err != nil {
		fmt.Fprintln(stderr, "acp-mcp:", err)
		return 1
	}
	return 0
}

// FetchScopes introspects the token against /v1/whoami so the tool catalog is
// filtered by the server-side scopes (never a local allowlist).
func FetchScopes(ctx context.Context, baseURL, token string) ([]string, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, strings.TrimRight(baseURL, "/")+"/v1/whoami", nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("Accept", "application/json")
	resp, err := (&http.Client{Timeout: 10 * time.Second}).Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("status %d", resp.StatusCode)
	}
	var body struct {
		Scopes []string `json:"scopes"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&body); err != nil {
		return nil, err
	}
	if body.Scopes == nil {
		body.Scopes = []string{}
	}
	return body.Scopes, nil
}
