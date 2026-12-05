package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"acpprod/internal/ports"
)

// CLI1: every networked command maps to a public /v1 path; nothing reaches a
// private backend surface. db subcommands are local maintenance, not HTTP.
func TestAcceptance_CLI1_CommandsMapToV1(t *testing.T) {
	var mu sync.Mutex
	var paths []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		paths = append(paths, r.URL.Path)
		mu.Unlock()
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{}`))
	}))
	defer srv.Close()
	r := New(srv.URL, "tok")

	cfgFile := filepath.Join(t.TempDir(), "config.json")
	if err := os.WriteFile(cfgFile, []byte(`{}`), 0o600); err != nil {
		t.Fatalf("write config: %v", err)
	}

	cmds := [][]string{
		{"sessions", "create", "--agent", "a"},
		{"sessions", "snapshot", "--id", "s"},
		{"sessions", "complete", "--id", "s"},
		{"sessions", "park", "--id", "s"},
		{"turns", "create", "--session", "s", "--text", "hi"},
		{"turns", "cancel", "--id", "t1"},
		{"triggers", "list"},
		{"triggers", "get", "--id", "x"},
		{"triggers", "create", "--data", `{"key":"k"}`},
		{"triggers", "update", "--id", "x", "--data", `{}`},
		{"triggers", "delete", "--id", "x"},
		{"triggers", "run", "--id", "x"},
		{"webhooks", "list"},
		{"webhooks", "get", "--id", "x"},
		{"webhooks", "create", "--data", `{}`},
		{"webhooks", "update", "--id", "x", "--data", `{}`},
		{"webhooks", "delete", "--id", "x"},
		{"webhook-deliveries", "list"},
		{"webhook-deliveries", "replay", "--id", "x"},
		{"senders", "list"},
		{"senders", "get", "--id", "x"},
		{"senders", "create", "--data", `{}`},
		{"senders", "delete", "--id", "x"},
		{"messages", "list"},
		{"messages", "get", "--id", "x"},
		{"messages", "send", "--id", "x", "--data", `{}`},
		{"messages", "process", "--id", "x"},
		{"messages", "replay", "--id", "x"},
		{"suppressions", "list"},
		{"suppressions", "add", "--data", `{}`},
		{"channels", "list"},
		{"channels", "get", "--id", "x"},
		{"channels", "create", "--data", `{}`},
		{"channels", "delete", "--id", "x"},
		{"channels", "start", "--id", "x"},
		{"channels", "stop", "--id", "x"},
		{"bindings", "list"},
		{"bindings", "create", "--data", `{}`},
		{"bindings", "delete", "--id", "x"},
		{"plugins", "list"},
		{"plugins", "get", "--id", "x"},
		{"plugins", "install", "--data", `{}`},
		{"plugins", "start", "--id", "x"},
		{"plugins", "stop", "--id", "x"},
		{"plugins", "upgrade", "--id", "x", "--data", `{}`},
		{"plugins", "health", "--id", "x"},
		{"supervision", "get", "--session", "s"},
		{"supervision", "set", "--session", "s", "--data", `{}`},
		{"escalations", "list"},
		{"escalations", "reply", "--id", "x", "--data", `{}`},
		{"approvals", "list"},
		{"approvals", "request", "--data", `{}`},
		{"approvals", "decide", "--id", "x", "--data", `{}`},
		{"usage", "show"},
		{"audit", "export"},
		{"events", "subscriptions", "list"},
		{"events", "subscriptions", "get", "--id", "x"},
		{"events", "subscriptions", "create", "--data", `{}`},
		{"events", "subscriptions", "update", "--id", "x", "--data", `{}`},
		{"events", "subscriptions", "delete", "--id", "x"},
		{"events", "subscriptions", "test", "--id", "x"},
		{"events", "subscriptions", "deliveries", "--id", "x"},
		{"agents", "ls"},
		{"agents", "get", "--id", "x"},
		{"agents", "catalog"},
		{"agents", "register", "--name", "n", "--command", "/bin/true"},
		{"agents", "update", "--id", "x", "--data", `{}`},
		{"agents", "delete", "--id", "x"},
		{"agents", "probe", "--id", "x"},
		{"config", "validate", "--file", cfgFile},
		{"config", "apply", "--file", cfgFile, "--dry-run"},
		{"mcp", "tokens", "ls"},
		{"mcp", "tokens", "create", "--session", "s"},
		{"mcp", "tokens", "revoke", "--id", "t1"},
	}
	for _, argv := range cmds {
		if code, _, errOut := runCLI(r, argv...); code != ExitOK {
			t.Fatalf("%v exit=%d stderr=%s", argv, code, errOut)
		}
	}
	mu.Lock()
	defer mu.Unlock()
	if len(paths) != len(cmds) {
		t.Fatalf("requests=%d want %d", len(paths), len(cmds))
	}
	for _, p := range paths {
		if !strings.HasPrefix(p, "/v1/") {
			t.Fatalf("command bypassed /v1: %q", p)
		}
	}
	// Unknown command is a local usage error, no request.
	if code, _, _ := runCLI(r, "nonsense", "verb"); code != ExitUsage {
		t.Fatalf("unknown command exit=%d want %d", code, ExitUsage)
	}
}

// CLI2: --env/--workspace/--output take effect and override defaults; the token
// is supplied via --token-stdin (stdin, never argv — CLI3).
func TestAcceptance_CLI2_GlobalFlags(t *testing.T) {
	var mu sync.Mutex
	var got http.Header
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		got = r.Header.Clone()
		mu.Unlock()
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{"a":{"b":1}}`))
	}))
	defer srv.Close()

	r := New(srv.URL, "default-token")
	code, out, errOut := runCLI(r, "triggers", "list", "--env", "prod", "--workspace", "ws1", "--output", "json")
	if code != ExitOK {
		t.Fatalf("exit=%d stderr=%s", code, errOut)
	}
	mu.Lock()
	auth := got.Get("Authorization")
	env := got.Get("X-Environment-Id")
	ws := got.Get("X-Workspace-Id")
	mu.Unlock()
	if auth != "Bearer default-token" {
		t.Fatalf("configured token not used: %q", auth)
	}
	if env != "prod" {
		t.Fatalf("--env not applied: %q", env)
	}
	if ws != "ws1" {
		t.Fatalf("--workspace not applied: %q", ws)
	}
	if !strings.Contains(out, "\n  \"a\"") {
		t.Fatalf("--output json did not pretty-print: %q", out)
	}

	// --token-stdin supplies the token without it appearing in argv or output.
	r2 := New(srv.URL, "")
	r2.getenv = func(string) string { return "" }
	var out2, errb2 bytes.Buffer
	code2, _ := r2.Run(context.Background(), []string{"triggers", "list", "--token-stdin"},
		strings.NewReader("stitok\n"), &out2, &errb2)
	if code2 != ExitOK {
		t.Fatalf("--token-stdin exit=%d stderr=%s", code2, errb2.String())
	}
	mu.Lock()
	auth = got.Get("Authorization")
	mu.Unlock()
	if auth != "Bearer stitok" {
		t.Fatalf("--token-stdin not used: %q", auth)
	}
	if strings.Contains(out2.String(), "stitok") || strings.Contains(errb2.String(), "stitok") {
		t.Fatal("token leaked into CLI output")
	}
}

// CLI3: token is read from a 0600 file, rejected if loose, and never echoed.
func TestAcceptance_CLI3_TokenFile(t *testing.T) {
	var mu sync.Mutex
	var auth []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		auth = append(auth, r.Header.Get("Authorization"))
		mu.Unlock()
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{}`))
	}))
	defer srv.Close()

	path := filepath.Join(t.TempDir(), "token")
	if err := os.WriteFile(path, []byte("filetok\n"), 0o600); err != nil {
		t.Fatalf("write token: %v", err)
	}

	r := New(srv.URL, "") // no configured token
	r.getenv = func(string) string { return "" }
	r.WithTokenFile(path)

	code, out, errOut := runCLI(r, "triggers", "list")
	if code != ExitOK {
		t.Fatalf("exit=%d stderr=%s", code, errOut)
	}
	mu.Lock()
	got := auth[len(auth)-1]
	mu.Unlock()
	if got != "Bearer filetok" {
		t.Fatalf("token file not used: %q", got)
	}
	if strings.Contains(out, "filetok") || strings.Contains(errOut, "filetok") {
		t.Fatal("token leaked into CLI output")
	}

	// A group/other-readable token file is refused, not silently used.
	if err := os.Chmod(path, 0o644); err != nil {
		t.Fatalf("chmod: %v", err)
	}
	code, out, errOut = runCLI(r, "triggers", "list")
	if code != ExitAuth {
		t.Fatalf("loose token file exit=%d want %d", code, ExitAuth)
	}
	if !strings.Contains(errOut, "chmod 600") {
		t.Fatalf("expected chmod guidance, got: %q", errOut)
	}
	if strings.Contains(out, "filetok") || strings.Contains(errOut, "filetok") {
		t.Fatal("token leaked when rejected")
	}
}

// CLI3 argv: a token must never be accepted on the command line (it would be
// visible in `ps` and shell history). Both `--token X` and `--token=X` are a
// usage error and the value must never reach the server or any output.
func TestAcceptance_CLI3_TokenInArgvRejected(t *testing.T) {
	var calls int
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls++
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{}`))
	}))
	defer srv.Close()

	const secret = "argv-secret-xyz"
	for _, argv := range [][]string{
		{"triggers", "list", "--token", secret},
		{"triggers", "list", "--token=" + secret},
	} {
		r := New(srv.URL, "")
		code, out, errOut := runCLI(r, argv...)
		if code != ExitUsage {
			t.Fatalf("%v exit=%d want %d (stderr=%s)", argv, code, ExitUsage, errOut)
		}
		if !strings.Contains(errOut, "--token-stdin") {
			t.Fatalf("%v: expected guidance to --token-stdin, got %q", argv, errOut)
		}
		if strings.Contains(out, secret) || strings.Contains(errOut, secret) {
			t.Fatalf("%v: token leaked into output", argv)
		}
	}
	if calls != 0 {
		t.Fatalf("argv token reached the server %d times; must be rejected before dispatch", calls)
	}
}

// CLI5: --follow resumes from the last seen id; reconnects do not replay and do
// not drop events.
func TestAcceptance_CLI5_FollowCursorResume(t *testing.T) {
	var mu sync.Mutex
	var cursors []string
	var delivered []string

	writeEvent := func(w http.ResponseWriter, fl http.Flusher, id int) {
		fmt.Fprintf(w, "id: %d\nevent: turn.completed\ndata: {\"n\":%d}\n\n", id, id)
		if fl != nil {
			fl.Flush()
		}
	}

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		cur := r.URL.Query().Get("last_event_id")
		if cur == "" {
			cur = r.Header.Get("Last-Event-ID")
		}
		mu.Lock()
		cursors = append(cursors, cur)
		mu.Unlock()
		fl, _ := w.(http.Flusher)
		switch cur {
		case "", "0":
			for i := 1; i <= 3; i++ {
				mu.Lock()
				delivered = append(delivered, strconv.Itoa(i))
				mu.Unlock()
				writeEvent(w, fl, i)
			}
			return // simulate a disconnect after the backlog
		case "3":
			mu.Lock()
			delivered = append(delivered, "4")
			mu.Unlock()
			writeEvent(w, fl, 4)
			<-r.Context().Done() // hold open until the client cancels
		default:
			<-r.Context().Done()
		}
	}))
	defer srv.Close()

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	cw := &countingWriter{limit: 4, onLimit: cancel}
	var errb bytes.Buffer

	r := New(srv.URL, "tok")
	r.backoff = func(time.Duration) {}

	done := make(chan portsExit, 1)
	go func() {
		code, _ := r.Run(ctx, []string{"events", "tail", "--session", "s", "--follow"}, nil, cw, &errb)
		done <- portsExit(code)
	}()

	var code portsExit
	select {
	case code = <-done:
	case <-time.After(5 * time.Second):
		t.Fatalf("follow did not terminate; stdout=%q cursors=%v", cw.String(), cursors)
	}
	if int(code) != int(ExitOK) {
		t.Fatalf("follow exit=%d want %d stderr=%s", int(code), int(ExitOK), errb.String())
	}

	out := cw.String()
	for i := 1; i <= 4; i++ {
		if strings.Count(out, fmt.Sprintf(`"n":%d`, i)) != 1 {
			t.Fatalf("event %d delivered %d times; out=%q", i, strings.Count(out, fmt.Sprintf(`"n":%d`, i)), out)
		}
	}
	mu.Lock()
	defer mu.Unlock()
	if len(cursors) < 2 {
		t.Fatalf("expected a reconnect, cursors=%v", cursors)
	}
	if cursors[0] != "" && cursors[0] != "0" {
		t.Fatalf("first connection must start live, got cursor %q", cursors[0])
	}
	if cursors[1] != "3" {
		t.Fatalf("reconnect must resume from last id 3, got %q (all=%v)", cursors[1], cursors)
	}
}

// CLI5 regression: if the connection drops between an event's id/data lines and
// its terminating blank line, the resume cursor must NOT have advanced (the
// event was never rendered), so the reconnect re-delivers it exactly once
// instead of skipping it.
func TestAcceptance_CLI5_NoCursorAdvanceBeforeDispatch(t *testing.T) {
	var mu sync.Mutex
	var cursors []string
	var skipped []string

	writeFull := func(w http.ResponseWriter, fl http.Flusher, n int) {
		fmt.Fprintf(w, "id: %d\nevent: turn.completed\ndata: {\"n\":%d}\n\n", n, n)
		if fl != nil {
			fl.Flush()
		}
	}

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		cur := r.URL.Query().Get("last_event_id")
		if cur == "" {
			cur = r.Header.Get("Last-Event-ID")
		}
		mu.Lock()
		cursors = append(cursors, cur)
		mu.Unlock()
		fl, _ := w.(http.Flusher)
		switch cur {
		case "", "0":
			writeFull(w, fl, 1)
			// Begin event 2 but reset before its terminating blank line.
			fmt.Fprintf(w, "id: 2\nevent: turn.completed\ndata: {\"n\":2}\n")
			return
		case "1":
			// Correct resume: event 2 is re-sent and completed.
			writeFull(w, fl, 2)
			<-r.Context().Done()
		case "2":
			// Buggy resume (cursor advanced too early) would skip event 2.
			mu.Lock()
			skipped = append(skipped, "2")
			mu.Unlock()
			writeFull(w, fl, 3)
			<-r.Context().Done()
		default:
			<-r.Context().Done()
		}
	}))
	defer srv.Close()

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	cw := &countingWriter{limit: 2, onLimit: cancel} // two rendered events -> stop
	var errb bytes.Buffer

	r := New(srv.URL, "tok")
	r.backoff = func(time.Duration) {}

	done := make(chan portsExit, 1)
	go func() {
		code, _ := r.Run(ctx, []string{"events", "tail", "--session", "s", "--follow"}, nil, cw, &errb)
		done <- portsExit(code)
	}()

	var code portsExit
	select {
	case code = <-done:
	case <-time.After(5 * time.Second):
		t.Fatalf("follow did not terminate; out=%q cursors=%v", cw.String(), cursors)
	}
	if int(code) != int(ExitOK) {
		t.Fatalf("exit=%d want %d stderr=%s", int(code), int(ExitOK), errb.String())
	}

	out := cw.String()
	if strings.Count(out, `"n":1`) != 1 {
		t.Fatalf("event 1 must appear once: %q", out)
	}
	if strings.Count(out, `"n":2`) != 1 {
		t.Fatalf("event 2 must be re-delivered exactly once (not lost): %q", out)
	}
	if strings.Contains(out, `"n":3`) {
		t.Fatalf("client skipped event 2 and advanced to 3: %q", out)
	}
	mu.Lock()
	defer mu.Unlock()
	if len(cursors) < 2 {
		t.Fatalf("expected a reconnect, cursors=%v", cursors)
	}
	if cursors[1] != "1" {
		t.Fatalf("reconnect must resume from committed cursor 1, got %q (all=%v)", cursors[1], cursors)
	}
	if len(skipped) != 0 {
		t.Fatalf("client incorrectly resumed past event 2: %v", skipped)
	}
}

type portsExit int

// countingWriter counts newline-delimited rendered events and fires onLimit.
type countingWriter struct {
	mu      sync.Mutex
	buf     bytes.Buffer
	lines   int
	limit   int
	onLimit func()
}

func (c *countingWriter) Write(p []byte) (int, error) {
	c.mu.Lock()
	c.buf.Write(p)
	c.lines += bytes.Count(p, []byte("\n"))
	hit := c.limit > 0 && c.lines >= c.limit
	f := c.onLimit
	c.mu.Unlock()
	if hit && f != nil {
		f()
	}
	return len(p), nil
}

func (c *countingWriter) String() string {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.buf.String()
}

// CLI6: db backup/check/migrate dispatch to the injected local maintenance
// entry points with stable exit codes.
func TestAcceptance_CLI6_DBMaintenance(t *testing.T) {
	var backedTo string
	r := New("http://127.0.0.1:1", "tok").WithMaintenance(DBMaintenance{
		Backup: func(_ context.Context, dst string) error {
			backedTo = dst
			return nil
		},
		Check:   func(context.Context) error { return nil },
		Migrate: func(context.Context) error { return nil },
	})

	if code, _, errOut := runCLI(r, "db", "backup", "--to", "/tmp/acp-backup.db"); code != ExitOK {
		t.Fatalf("db backup exit=%d stderr=%s", code, errOut)
	}
	if backedTo != "/tmp/acp-backup.db" {
		t.Fatalf("backup destination not forwarded: %q", backedTo)
	}
	if code, _, _ := runCLI(r, "db", "backup"); code != ExitUsage {
		t.Fatalf("db backup without --to must be usage error")
	}
	if code, _, _ := runCLI(r, "db", "check"); code != ExitOK {
		t.Fatalf("db check exit != ok")
	}
	if code, _, _ := runCLI(r, "db", "migrate"); code != ExitOK {
		t.Fatalf("db migrate exit != ok")
	}

	failing := New("http://127.0.0.1:1", "tok").WithMaintenance(DBMaintenance{
		Check: func(context.Context) error { return errors.New("corrupt") },
	})
	if code, _, errOut := runCLI(failing, "db", "check"); code != ExitError {
		t.Fatalf("failing check exit=%d want %d (%s)", code, ExitError, errOut)
	}

	// No maintenance wired: refuse rather than claim success.
	if code, _, _ := runCLI(New("http://127.0.0.1:1", "tok"), "db", "check"); code != ExitUsage {
		t.Fatalf("unconfigured db check must be usage error")
	}
}

// runCLIWithStdin is runCLI with an explicit stdin payload for `db shell`.
func runCLIWithStdin(r *Runner, stdin string, args ...string) (ports.ExitCode, string, string) {
	var out, errb bytes.Buffer
	code, _ := r.Run(context.Background(), args, strings.NewReader(stdin), &out, &errb)
	return code, out.String(), errb.String()
}

// CLI6: vacuum dispatches locally; the read-only shell requires --read-only,
// rejects writes before opening the database, bounds stdin, and prints
// deterministic columnar JSON for exactly one read-only statement.
func TestAcceptance_CLI6_VacuumAndShellReadOnly(t *testing.T) {
	var vacuumed bool
	var shellSQL string
	r := New("http://127.0.0.1:1", "tok").WithMaintenance(DBMaintenance{
		Vacuum: func(context.Context) error {
			vacuumed = true
			return nil
		},
		ShellReadOnly: func(_ context.Context, sql string) (DBQueryResult, error) {
			shellSQL = sql
			return DBQueryResult{Columns: []string{"n"}, Rows: [][]any{{int64(1)}}}, nil
		},
	})

	if code, out, errOut := runCLI(r, "db", "vacuum"); code != ExitOK || !vacuumed {
		t.Fatalf("db vacuum exit=%d vacuumed=%t stderr=%s", code, vacuumed, errOut)
	} else if !strings.Contains(out, "db vacuum: ok") {
		t.Fatalf("db vacuum output=%q", out)
	}

	// Missing --read-only is a usage error and must not reach the database.
	if code, _, errOut := runCLIWithStdin(r, "SELECT 1", "db", "shell"); code != ExitUsage {
		t.Fatalf("db shell without --read-only exit=%d want %d (%s)", code, ExitUsage, errOut)
	} else if !strings.Contains(errOut, "--read-only") {
		t.Fatalf("db shell usage err=%q", errOut)
	}
	if shellSQL != "" {
		t.Fatalf("unflagged shell reached the database: %q", shellSQL)
	}

	code, out, errOut := runCLIWithStdin(r, "SELECT 1 AS n\n", "db", "shell", "--read-only")
	if code != ExitOK {
		t.Fatalf("db shell exit=%d stderr=%s", code, errOut)
	}
	var got DBQueryResult
	if err := json.Unmarshal([]byte(out), &got); err != nil {
		t.Fatalf("db shell output is not JSON: %v (%q)", err, out)
	}
	if len(got.Columns) != 1 || got.Columns[0] != "n" || len(got.Rows) != 1 || fmt.Sprint(got.Rows[0][0]) != "1" {
		t.Fatalf("db shell result=%+v", got)
	}
	if shellSQL != "SELECT 1 AS n" {
		t.Fatalf("shell SQL=%q", shellSQL)
	}

	// Every write form is a usage error and never reaches the database.
	shellSQL = ""
	for _, write := range []string{
		"DELETE FROM workspace",
		"UPDATE workspace SET name = 'x'",
		"INSERT INTO workspace (id, name, created_at) VALUES ('x','x','x')",
		"SELECT 1; DELETE FROM workspace",
		"WITH x AS (SELECT 1) DELETE FROM workspace",
	} {
		if code, _, _ := runCLIWithStdin(r, write, "db", "shell", "--read-only"); code != ExitUsage {
			t.Fatalf("write %q exit=%d want %d", write, code, ExitUsage)
		}
	}
	if shellSQL != "" {
		t.Fatalf("write statement reached the database: %q", shellSQL)
	}

	// Empty and oversized stdin are usage errors.
	if code, _, _ := runCLIWithStdin(r, "   \n", "db", "shell", "--read-only"); code != ExitUsage {
		t.Fatalf("empty shell stdin exit=%d", code)
	}
	if code, _, _ := runCLIWithStdin(r, "SELECT '"+strings.Repeat("x", maxShellSQLBytes)+"'", "db", "shell", "--read-only"); code != ExitUsage {
		t.Fatalf("oversized shell stdin exit=%d", code)
	}

	// No maintenance wired: refuse rather than claim success.
	if code, _, _ := runCLIWithStdin(New("http://127.0.0.1:1", "tok"), "SELECT 1", "db", "shell", "--read-only"); code != ExitUsage {
		t.Fatalf("unconfigured db shell must be usage error")
	}
}
