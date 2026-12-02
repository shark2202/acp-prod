// Command acp-mcp serves the generated ACP MCP tool catalog over MCP stdio or
// Streamable HTTP. It is a thin bridge: each tool call becomes the backing /v1
// operation on the local control plane, so authz, validation, audit and
// observability stay in the API.
//
// The token comes from ACP_PROD_MCP_TOKEN (falling back to ACP_PROD_TOKEN) and
// is never written to argv, stdout or logs: stdout is the JSON-RPC wire.
package main

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"net/http"
	"os"
	"strings"
	"time"

	mcpadapter "acpprod/internal/mcp-adapter"
	mcptransport "acpprod/internal/mcp-transport"
)

func main() {
	spec := flag.String("spec", envOr("ACP_PROD_OPENAPI", ""), "OpenAPI document carrying x-acp-* tools (required)")
	baseURL := flag.String("url", envOr("ACP_PROD_API_URL", "http://127.0.0.1:8080"), "control-plane base URL")
	httpAddr := flag.String("http", "", "serve MCP Streamable HTTP on this address (empty = stdio)")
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
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	scopes, err := fetchScopes(ctx, *baseURL, token)
	cancel()
	if err != nil {
		// Fail closed: without token introspection the catalog cannot be filtered.
		fail("whoami: " + err.Error())
	}
	srv := mcptransport.NewServer(tools, mcptransport.NewBridge(*baseURL, token, tools))
	srv.Scopes = scopes
	if *httpAddr != "" {
		fmt.Fprintln(os.Stderr, "acp-mcp: MCP HTTP listening on", *httpAddr)
		hs := &http.Server{
			Addr:              *httpAddr,
			Handler:           mcptransport.NewHTTPHandler(srv, token),
			ReadHeaderTimeout: 10 * time.Second,
			IdleTimeout:       120 * time.Second,
		}
		if err := hs.ListenAndServe(); err != nil && err != http.ErrServerClosed {
			fail(err.Error())
		}
		return
	}
	if err := srv.Serve(context.Background(), os.Stdin, os.Stdout); err != nil {
		fmt.Fprintln(os.Stderr, "acp-mcp:", err)
		os.Exit(1)
	}
}

func fetchScopes(ctx context.Context, baseURL, token string) ([]string, error) {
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
