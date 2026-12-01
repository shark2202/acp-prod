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
	if err := srv.Serve(context.Background(), os.Stdin, os.Stdout); err != nil {
		fmt.Fprintln(os.Stderr, "fake-agent:", err)
		os.Exit(1)
	}
}
