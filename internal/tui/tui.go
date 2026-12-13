// Package tui renders the control plane for a terminal: sessions, pending
// approvals and open escalations, plus the turns of the selected session.
//
// It is a *client*: every screen is one existing `acp` CLI command
// (`sessions list`, `approvals list`, `escalations list`, `turns list`), so the
// TUI inherits the CLI's auth, profile and error handling instead of opening a
// second HTTP client. Actions stay in the CLI: the footer prints the exact
// command to copy, so a TUI user never approves something through a keystroke
// they cannot audit.
package tui

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"sort"
	"strings"
	"time"
)

// Runner is the subset of internal/cli.Runner the TUI needs.
type Runner interface {
	Run(ctx context.Context, args []string, stdin io.Reader, stdout, stderr io.Writer) (int, error)
}

// Options configures one TUI session.
type Options struct {
	Once     bool          // render one frame and exit (scriptable/CI)
	Interval time.Duration // refresh interval in interactive mode
}

type screen struct {
	title  string
	cmd    []string
	status string // client-side status filter; the CLI list commands take no filter flag
}

var screens = []screen{
	{"Sessions", []string{"sessions", "list", "--output", "json"}, ""},
	{"Approvals (pending)", []string{"approvals", "list", "--output", "json"}, "pending"},
	{"Escalations (open)", []string{"escalations", "list", "--output", "json"}, "open"},
}

// Run paints the dashboard. It returns nil when the user quits with q/ctrl-c.
func Run(ctx context.Context, r Runner, in io.Reader, out io.Writer, opts Options) error {
	interval := opts.Interval
	if interval <= 0 {
		interval = 2 * time.Second
	}
	cursor := map[int]int{}
	active := 0

	paint := func() error {
		frame, err := render(ctx, r, active, cursor[active])
		if err != nil {
			return err
		}
		if !opts.Once {
			fmt.Fprint(out, "\x1b[H\x1b[2J")
		}
		fmt.Fprint(out, frame)
		return nil
	}
	if err := paint(); err != nil {
		return err
	}
	if opts.Once {
		return nil
	}

	keys := make(chan byte, 8)
	go func() {
		buf := make([]byte, 1)
		for {
			if _, err := in.Read(buf); err != nil {
				close(keys)
				return
			}
			keys <- buf[0]
		}
	}()
	ticker := time.NewTicker(interval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return nil
		case <-ticker.C:
			if err := paint(); err != nil {
				return err
			}
		case k, ok := <-keys:
			if !ok {
				return nil
			}
			switch k {
			case 'q', 3: // q / ctrl-c
				return nil
			case '1', '2', '3':
				active = int(k - '1')
				if err := paint(); err != nil {
					return err
				}
			case 'j':
				cursor[active] = max(cursor[active]+1, 0)
				if err := paint(); err != nil {
					return err
				}
			case 'k':
				cursor[active] = max(cursor[active]-1, 0)
				if err := paint(); err != nil {
					return err
				}
			}
		}
	}
}

func render(ctx context.Context, r Runner, active, cursor int) (string, error) {
	var b strings.Builder
	b.WriteString("ACP Prod · TUI（客户端；动作仍走 CLI，见页脚）\n")
	items, err := fetch(ctx, r, screens[active].cmd, screens[active].status)
	if err != nil {
		return "", err
	}
	if cursor >= len(items) {
		cursor = max(len(items)-1, 0)
	}
	for i, s := range screens {
		mark := " "
		if i == active {
			mark = "▸"
		}
		b.WriteString(fmt.Sprintf("%s [%d] %s\n", mark, i+1, s.title))
	}
	b.WriteString(strings.Repeat("─", 72) + "\n")
	if len(items) == 0 {
		b.WriteString("(无条目)\n")
	}
	for i, it := range items {
		mark := "  "
		if i == cursor {
			mark = "❯ "
		}
		b.WriteString(mark + summarise(active, it) + "\n")
	}
	if len(items) > 0 && active == 0 {
		if turns, err := fetch(ctx, r, []string{"turns", "list", "--session", str(items[cursor]["id"]), "--output", "json"}, ""); err == nil {
			b.WriteString(strings.Repeat("─", 72) + "\n该会话的回合（最近 5 条）:\n")
			for i, t := range lastN(turns, 5) {
				b.WriteString(fmt.Sprintf("  %d. %v  %v\n", i+1, t["status"], t["id"]))
			}
		}
	}
	b.WriteString(strings.Repeat("─", 72) + "\n")
	switch active {
	case 0:
		b.WriteString("动作：acp approvals decide --id <id> --json-file <body.json>\n")
	case 1:
		b.WriteString("动作：acp approvals decide --id <id> --json-file <body.json>\n")
	case 2:
		b.WriteString("动作：acp escalations reply --id <id> --text '<回答>'\n")
	}
	b.WriteString("键位：1/2/3 切屏 · j/k 移动 · q 退出\n")
	return b.String(), nil
}

func summarise(active int, it map[string]any) string {
	switch active {
	case 0:
		return fmt.Sprintf("%-34v %-12v %v", it["id"], it["status"], it["agent_id"])
	case 1:
		return fmt.Sprintf("%-34v %-14v %v", it["id"], it["kind"], it["expires_at"])
	default:
		return fmt.Sprintf("%-34v %-10v %v", it["id"], it["status"], it["reason"])
	}
}

func lastN(items []map[string]any, n int) []map[string]any {
	if len(items) <= n {
		return items
	}
	return items[:n]
}

// fetch runs one CLI command and decodes its JSON envelope ({"data": [...]}).
func fetch(ctx context.Context, r Runner, args []string, status string) ([]map[string]any, error) {
	var out, errb bytes.Buffer
	code, err := r.Run(ctx, args, strings.NewReader(""), &out, &errb)
	if err != nil {
		return nil, err
	}
	if code != 0 {
		return nil, fmt.Errorf("%s: exit %d: %s", strings.Join(args, " "), code, strings.TrimSpace(errb.String()))
	}
	var env struct {
		Data []map[string]any `json:"data"`
	}
	if err := json.Unmarshal(out.Bytes(), &env); err != nil {
		return nil, fmt.Errorf("decode %s: %w", strings.Join(args, " "), err)
	}
	if status != "" {
		kept := env.Data[:0]
		for _, it := range env.Data {
			if fmt.Sprint(it["status"]) == status {
				kept = append(kept, it)
			}
		}
		env.Data = kept
	}
	sort.SliceStable(env.Data, func(i, j int) bool {
		return fmt.Sprint(env.Data[i]["id"]) < fmt.Sprint(env.Data[j]["id"])
	})
	return env.Data, nil
}

func str(v any) string { return fmt.Sprint(v) }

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
