// Command fake-agent runs the scriptable fake ACP agent over stdio.
//
// It exists so tests and local smoke checks can exercise the ACP round-trip
// (initialize → session/new → session/prompt) without a real agent binary.
// The probe/fault flags are explicit black-box acceptance modes: they make the
// agent record what the supervisor sends on the wire and inject controlled
// stdio faults without importing any product package.
package main

import (
	"context"
	"flag"
	"fmt"
	"os"
	"strings"

	"acpprod/internal/testkit/fakeagent"
)

func main() {
	delay := flag.Duration("delay", 0, "delay before each session/prompt response (acceptance timeout/cancel probes)")
	firstTokenDelay := flag.Duration("first-token-delay", 0, "delay before the first content session/update of each prompt (response_timeout first-token probe)")
	configOptions := flag.Bool("config-options", true, "advertise and accept ACP session/set_config_option")
	protocolVersion := flag.Int("protocol-version", fakeagent.DefaultProtocolVersion, "ACP protocolVersion reported in initialize (2 models a v2 Preview agent)")
	initializeUnknownFields := flag.Bool("initialize-unknown-fields", false, "add unknown top-level/agentCapabilities fields to the initialize result (forward-compatibility probe)")
	captureFrames := flag.String("capture-frames", "", "append every inbound frame as one JSON line (requires --require-ndjson)")
	probeClient := flag.String("probe-client", "", "on the first session/prompt, probe unsupported client methods and record each -32601 reply")
	requireNDJSON := flag.Bool("require-ndjson", false, "accept only newline-delimited JSON frames (one JSON value per line)")
	stderrFlood := flag.Int("stderr-flood-bytes", 0, "on a prompt containing STDERR_FLOOD, write this many bytes to stderr before answering")
	faultOnPrompt := flag.String("fault-on-prompt", "", "on a prompt containing FAULT, inject a wire fault: malformed|oversized")
	oversizedBytes := flag.Int("oversized-bytes", 0, "oversized fault notification payload size in bytes (default 4MiB)")
	repeatScript := flag.Bool("repeat-script", false, "repeat the last scripted response after the script is exhausted (response_duplicate probe)")
	echoPrompt := flag.Bool("echo-prompt", false, "answer with the prompt text instead of the scripted output (tool-loop probe)")
	toolSeq := flag.String("tool-seq", "", "comma-separated tool titles emitted as tool_call updates before each answer")
	flag.Parse()
	srv := fakeagent.New()
	srv.PromptDelay = *delay
	srv.FirstTokenDelay = *firstTokenDelay
	srv.SupportConfigOptions = *configOptions
	srv.ProtocolVersion = *protocolVersion
	srv.InitializeUnknownFields = *initializeUnknownFields
	srv.CaptureFramesPath = *captureFrames
	srv.ProbeClientPath = *probeClient
	srv.RequireNDJSON = *requireNDJSON
	srv.Stderr = os.Stderr
	srv.StderrFloodBytes = *stderrFlood
	srv.FaultOnPrompt = *faultOnPrompt
	srv.OversizedBytes = *oversizedBytes
	srv.RepeatScript = *repeatScript
	srv.EchoPrompt = *echoPrompt
	if *toolSeq != "" {
		srv.ToolSequence = strings.Split(*toolSeq, ",")
	}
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
