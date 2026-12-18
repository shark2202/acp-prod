package tui

import (
	"context"
	"flag"
	"io"
	"os"
	"strings"
	"time"

	"acpprod/internal/cli"
)

type runnerAdapter struct{ r *cli.Runner }

func (a runnerAdapter) Run(ctx context.Context, args []string, stdin io.Reader, stdout, stderr io.Writer) (int, error) {
	code, err := a.r.Run(ctx, args, stdin, stdout, stderr)
	return int(code), err
}

// RunCLI parses the terminal workbench flags and runs the dashboard, chat or
// MCP-result mode. It is shared by cmd/acp-tui and the integrated `app tui`
// subcommand so both binaries have identical flag semantics.
func RunCLI(args []string, stdin io.Reader, stdout, stderr io.Writer) int {
	return RunCLIAs("acp-tui", args, stdin, stdout, stderr)
}

// RunCLIAs is RunCLI with an explicit program name for error prefixes, so the
// integrated binary reports "app tui: ..." instead of "acp-tui: ...".
func RunCLIAs(name string, args []string, stdin io.Reader, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("tui", flag.ContinueOnError)
	fs.SetOutput(stderr)
	once := fs.Bool("once", false, "render one frame and exit (scriptable)")
	interval := fs.Duration("interval", 2*time.Second, "refresh interval")
	session := fs.String("session", "", "chat with this session (with --send, or interactively)")
	send := fs.String("send", "", "send one message, print the agent reply, exit")
	template := fs.String("template", "sessions-approvals", "built-in workbench template id")
	workbench := fs.String("workbench", "", "published workbench name (overrides --template)")
	width := fs.Int("width", 0, "display width override (0 = detect)")
	color := fs.String("color", "auto", "color mode: auto|always|never")
	unicodeMode := fs.String("unicode", "auto", "unicode mode: auto|always|never")
	project := fs.Bool("project", false, "print the shared intent projection and exit")
	page := fs.String("page", "", "initial page id override")
	result := fs.String("result", "", "render one MCP Apps result by call id and exit")
	trustedBridge := fs.String("trusted-bridge", "", "configured trusted browser host for explicit handoff (empty = L1 only)")
	printPlan := fs.Bool("plan", false, "print the compiled plan (with digest) and exit")
	adapters := fs.String("adapters", "", "L3 adapter config files (path-list separated); default ACP_PROD_GENUI_ADAPTERS")
	if err := fs.Parse(args); err != nil {
		if err == flag.ErrHelp {
			return 0
		}
		return 2
	}

	runner := cli.New("", "").WithProfiles()
	fail := func(err error) int {
		stderr.Write([]byte(name + ": " + err.Error() + "\n"))
		return 1
	}
	if *result != "" {
		var adapterPaths []string
		if *adapters != "" {
			adapterPaths = strings.Split(*adapters, string(os.PathListSeparator))
		}
		if err := Run(context.Background(), runnerAdapter{runner}, stdin, stdout, Options{
			Result: *result, ResultSession: *session, TrustedBridge: *trustedBridge,
			Width: *width, Color: *color, Unicode: *unicodeMode, ForceInteractive: false,
			Adapters: adapterPaths,
		}); err != nil {
			return fail(err)
		}
		return 0
	}
	if *session != "" {
		var err error
		if *send != "" {
			err = Chat(context.Background(), runnerAdapter{runner}, *session, *send, stdout, 0)
		} else {
			err = ChatLoop(context.Background(), runnerAdapter{runner}, *session, stdin, stdout)
		}
		if err != nil {
			return fail(err)
		}
		return 0
	}
	if err := Run(context.Background(), runnerAdapter{runner}, stdin, stdout, Options{
		Once: *once, Interval: *interval, Template: *template, Workbench: *workbench,
		Width: *width, Color: *color, Unicode: *unicodeMode, Project: *project, Page: *page, PrintPlan: *printPlan,
	}); err != nil {
		return fail(err)
	}
	return 0
}
