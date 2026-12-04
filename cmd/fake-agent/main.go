// Command fake-agent runs the scriptable fake ACP agent over stdio.
//
// It exists so tests and local smoke checks can exercise the ACP round-trip
// (initialize → session/new → session/prompt) without a real agent binary.
package main

import (
	"context"
	"flag"
	"fmt"
	"os"

	"acpprod/internal/testkit/fakeagent"
)

func main() {
	delay := flag.Duration("delay", 0, "delay before each session/prompt response (acceptance timeout/cancel probes)")
	configOptions := flag.Bool("config-options", true, "advertise and accept ACP session/set_config_option")
	flag.Parse()
	srv := fakeagent.New()
	srv.PromptDelay = *delay
	srv.SupportConfigOptions = *configOptions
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
