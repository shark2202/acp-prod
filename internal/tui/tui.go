// Package tui renders the control plane for a terminal: sessions, pending
// approvals and open escalations, plus the turns of the selected session.
//
// It is a *client*: every screen is one existing `acp` CLI command, so the TUI
// inherits the CLI's auth, profile and error handling instead of opening a
// second HTTP client. Actions stay in the CLI: the footer prints the exact
// command to copy, so a TUI user never approves something through a keystroke
// they cannot audit. The workbench layout is loaded from a shared GenUI
// definition and rendered according to the terminal's own capabilities.
package tui

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"strings"
	"time"
)

// Runner is the subset of internal/cli.Runner the TUI needs.
type Runner interface {
	Run(ctx context.Context, args []string, stdin io.Reader, stdout, stderr io.Writer) (int, error)
}

// Options configures one TUI session.
type Options struct {
	Once             bool          // render one frame and exit (scriptable/CI)
	Interval         time.Duration // refresh interval in interactive mode
	Template         string        // built-in template id (default sessions-approvals)
	Workbench        string        // published workbench name; overrides Template when set
	Width            int           // display columns override (0 = detect)
	Color            string        // auto|always|never
	Unicode          string        // auto|always|never
	ForceInteractive bool          // treat stdin as a terminal (tests)
	Project          bool          // print the shared intent projection and exit
	ScopeKey         string        // scope key used for intent ids (default "client")
	Page             string        // initial page id override (default definition home)
	Result           string        // render one MCP Apps result by call id and exit
	ResultSession    string        // session id used for the explicit handoff hint
	TrustedBridge    string        // configured trusted browser host (empty = L1 only)
	PrintPlan        bool          // print the compiled plan (with digest) and exit
	Adapters         []string      // adapter config files (L3); empty uses ACP_PROD_GENUI_ADAPTERS
}

// Chat sends one turn to a resident session and follows it to a terminal state,
// printing the agent's reply. A conversation is just repeated Chat calls on the
// same session: turns are the single execution primitive, the session is what
// stays warm, so there is no separate "chat session" concept to keep in sync.
func Chat(ctx context.Context, r Runner, session string, text string, out io.Writer, poll time.Duration) error {
	if poll <= 0 {
		poll = 200 * time.Millisecond
	}
	var sendOut, sendErr bytes.Buffer
	code, err := r.Run(ctx, []string{"turns", "create", "--session", session, "--text", text, "--output", "json"}, strings.NewReader(""), &sendOut, &sendErr)
	if err != nil {
		return err
	}
	if code != 0 {
		return fmt.Errorf("turns create: exit %d: %s", code, strings.TrimSpace(sendErr.String()))
	}
	var created struct {
		TurnID string `json:"turn_id"`
	}
	if err := json.Unmarshal(sendOut.Bytes(), &created); err != nil || created.TurnID == "" {
		return fmt.Errorf("turns create: no turn_id in %q", strings.TrimSpace(sendOut.String()))
	}
	fmt.Fprintf(out, "you › %s\n", text)

	deadline := time.Now().Add(2 * time.Minute)
	for {
		var gotOut, gotErr bytes.Buffer
		code, err := r.Run(ctx, []string{"turns", "get", "--id", created.TurnID, "--output", "json"}, strings.NewReader(""), &gotOut, &gotErr)
		if err != nil {
			return err
		}
		if code != 0 {
			return fmt.Errorf("turns get: exit %d: %s", code, strings.TrimSpace(gotErr.String()))
		}
		var turn map[string]any
		if err := json.Unmarshal(gotOut.Bytes(), &turn); err != nil {
			return fmt.Errorf("turns get: %w", err)
		}
		status := fmt.Sprint(turn["status"])
		if status == "succeeded" || status == "failed" || status == "cancelled" {
			// The terminal status can be visible one read before the projection carries
			// the output text, so re-read a few times instead of printing an empty reply.
			for i := 0; i < 10 && (turn["output"] == nil || fmt.Sprint(turn["output"]) == ""); i++ {
				select {
				case <-ctx.Done():
					break
				case <-time.After(50 * time.Millisecond):
				}
				var again bytes.Buffer
				if code, _ := r.Run(ctx, []string{"turns", "get", "--id", created.TurnID, "--output", "json"}, strings.NewReader(""), &again, io.Discard); code == 0 {
					var re map[string]any
					if json.Unmarshal(again.Bytes(), &re) == nil {
						turn = re
					}
				}
			}
			reply := fmt.Sprint(turn["output"])
			if reply == "" || reply == "<nil>" {
				reply = "(" + status + ")"
			}
			fmt.Fprintf(out, "agent › %s\n", reply)
			if status != "succeeded" {
				return fmt.Errorf("turn %s ended %s", created.TurnID, status)
			}
			return nil
		}
		if time.Now().After(deadline) {
			return fmt.Errorf("turn %s did not finish in 2m (last status %q)", created.TurnID, status)
		}
		select {
		case <-ctx.Done():
			return nil
		case <-time.After(poll):
		}
	}
}

// ChatLoop is the interactive form: one line per message, empty line to leave.
func ChatLoop(ctx context.Context, r Runner, session string, in io.Reader, out io.Writer) error {
	fmt.Fprintf(out, "会话 %s · 输入一行回车发送，空行退出\n", session)
	sc := bufio.NewScanner(in)
	sc.Buffer(make([]byte, 0, 64*1024), 1<<20)
	for {
		fmt.Fprint(out, "you › ")
		if !sc.Scan() {
			return sc.Err()
		}
		text := strings.TrimSpace(sc.Text())
		if text == "" {
			return nil
		}
		if err := Chat(ctx, r, session, text, out, 0); err != nil {
			fmt.Fprintf(out, "错误：%v\n", err)
		}
	}
}
