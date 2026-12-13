// Command acp-tui is the terminal dashboard for a running acp-prod control
// plane. It is a client: every screen is an `acp` CLI command, and write
// actions stay in the CLI so a keystroke can never approve something silently.
package main

import (
	"context"
	"flag"
	"io"
	"os"
	"time"

	"acpprod/internal/cli"
	"acpprod/internal/tui"
)

func main() {
	once := flag.Bool("once", false, "render one frame and exit (scriptable)")
	interval := flag.Duration("interval", 2*time.Second, "refresh interval")
	session := flag.String("session", "", "chat with this session (with --send, or interactively)")
	send := flag.String("send", "", "send one message, print the agent reply, exit")
	flag.Parse()

	runner := cli.New("", "").WithProfiles()
	code := 0
	if *session != "" {
		var err error
		if *send != "" {
			err = tui.Chat(context.Background(), runnerAdapter{runner}, *session, *send, os.Stdout, 0)
		} else {
			err = tui.ChatLoop(context.Background(), runnerAdapter{runner}, *session, os.Stdin, os.Stdout)
		}
		if err != nil {
			os.Stderr.WriteString("acp-tui: " + err.Error() + "\n")
			os.Exit(1)
		}
		os.Exit(0)
	}
	if err := tui.Run(context.Background(), runnerAdapter{runner}, os.Stdin, os.Stdout,
		tui.Options{Once: *once, Interval: *interval}); err != nil {
		os.Stderr.WriteString("acp-tui: " + err.Error() + "\n")
		code = 1
	}
	os.Exit(code)
}

type runnerAdapter struct{ r *cli.Runner }

func (a runnerAdapter) Run(ctx context.Context, args []string, stdin io.Reader, stdout, stderr io.Writer) (int, error) {
	code, err := a.r.Run(ctx, args, stdin, stdout, stderr)
	return int(code), err
}
