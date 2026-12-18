// Command acp-tui is the terminal dashboard for a running acp-prod control
// plane. The integrated delivery binary exposes the same workbench as
// `app tui`; both share internal/tui.RunCLI.
package main

import (
	"os"

	"acpprod/internal/tui"
)

func main() {
	os.Exit(tui.RunCLI(os.Args[1:], os.Stdin, os.Stdout, os.Stderr))
}
