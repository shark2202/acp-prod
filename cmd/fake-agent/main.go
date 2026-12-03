// Command fake-agent runs the scriptable fake ACP agent over stdio.
//
// It exists so tests and local smoke checks can exercise the ACP round-trip
// (initialize → session/new → session/prompt) without a real agent binary.
package main

import (
	"context"
	"fmt"
	"os"

	"acpprod/internal/testkit/fakeagent"
)

func main() {
	srv := fakeagent.New()
	// The standalone acceptance fixture models an ACP agent that accepts the
	// standard mcpServers field on resume/load, so explicit resume can be tested
	// through the real server with MCP injection enabled.
	srv.SupportResume = true
	srv.SupportResumeMCP = true
	srv.SupportLoad = true
	srv.SupportLoadMCP = true
	if err := srv.Serve(context.Background(), os.Stdin, os.Stdout); err != nil {
		fmt.Fprintln(os.Stderr, "fake-agent:", err)
		os.Exit(1)
	}
}
