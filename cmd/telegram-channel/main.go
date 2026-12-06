// Command telegram-channel runs the Telegram Bot API channel module in the
// acp-channel/1 process form: newline-delimited JSON-RPC 2.0 on stdin/stdout,
// logs on stderr. The bot token comes from TELEGRAM_BOT_TOKEN, never argv.
package main

import (
	"context"
	"fmt"
	"io"
	"os"

	telegramchannel "acpprod/internal/channel-telegram"
)

func main() {
	if err := run(context.Background(), os.Stdin, os.Stdout, os.Stderr); err != nil {
		fmt.Fprintln(os.Stderr, "telegram-channel:", err)
		os.Exit(1)
	}
}

func run(ctx context.Context, stdin io.Reader, stdout, stderr io.Writer) error {
	srv := telegramchannel.NewServer(telegramchannel.Options{
		In:  stdin,
		Out: stdout,
		Err: stderr,
	})
	return srv.Run(ctx)
}
