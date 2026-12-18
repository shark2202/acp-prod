// Command app is the integrated ACP Prod delivery binary: one process serves
// the runtime API and the embedded WebUI on the same origin, and exposes the
// full `acp` CLI as subcommands. See app/README.md.
package main

import (
	"context"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"os"
	"os/exec"
	"runtime"
	"strings"
	"time"

	"acpprod/app/webui"
	"acpprod/internal/appserver"
	"acpprod/internal/cli"
	"acpprod/internal/mcpbridge"
	"acpprod/internal/platform/db"
	"acpprod/internal/tui"
)

var version = "dev"

func main() {
	logger := log.New(os.Stderr, "app: ", log.LstdFlags)
	args := os.Args[1:]
	if len(args) == 0 {
		usage(os.Stderr)
		os.Exit(int(cli.ExitUsage))
	}
	if handled, code := dispatch(args, os.Stdin, os.Stdout, os.Stderr); handled {
		os.Exit(code)
	}
	switch args[0] {
	case "serve":
		runServe(args[1:], logger)
	case "doctor":
		runDoctor(args[1:])
	default:
		runCLI(args)
	}
}

// dispatch handles the subcommands that are fully in-process (no runtime
// startup): the terminal workbench (app tui), the MCP tool bridge (app mcp),
// version and help. It returns handled=false for serve/doctor/CLI commands.
func dispatch(args []string, stdin io.Reader, stdout, stderr io.Writer) (bool, int) {
	switch args[0] {
	case "tui":
		return true, tui.RunCLIAs("app tui", args[1:], stdin, stdout, stderr)
	case "mcp":
		return true, mcpbridge.Run(args[1:], stdin, stdout, stderr, os.Getenv)
	case "version", "--version", "-v":
		fmt.Fprintln(stdout, version)
		return true, 0
	case "help", "--help", "-h":
		usage(stdout)
		return true, 0
	}
	return false, 0
}

func runServe(args []string, logger *log.Logger) {
	args, open := extractOpen(args)
	cfg, err := appserver.ParseConfig(args, os.Getenv)
	if err != nil {
		logger.Printf("serve: %v", err)
		usage(os.Stderr)
		os.Exit(int(cli.ExitUsage))
	}
	if strings.TrimSpace(cfg.Token) == "" {
		logger.Print("serve: ACP_PROD_TOKEN is required; the integrated UI authenticates with a Bearer token")
		os.Exit(int(cli.ExitAuth))
	}
	if !webui.Available() {
		logger.Print("serve: WebUI assets are not embedded. Next step: run scripts/build-app.sh, then start ./app/dist/app serve (or stage webui/dist into app/webui/dist and rebuild with: CGO_ENABLED=0 go build -o bin/app ./app)")
		os.Exit(int(cli.ExitError))
	}

	url := uiURL(cfg.Listen)
	if open {
		go func() {
			if waitReady(url+"healthz", 10*time.Second) {
				if err := openBrowser(url); err != nil {
					logger.Printf("serve: open browser: %v", err)
				}
			}
		}()
	}
	logger.Printf("WebUI: %s", url)
	logger.Printf("API:   %s/v1", strings.TrimRight(url, "/"))
	if err := appserver.Run(context.Background(), cfg, withUI, logger); err != nil {
		logger.Printf("serve: %v", err)
		os.Exit(int(cli.ExitError))
	}
}

// withUI mounts the API on its documented paths and the SPA everywhere else.
// Both surfaces share one origin, so the browser uses Authorization on REST
// and fetch-SSE without CORS or a reverse proxy.
func withUI(api http.Handler) http.Handler {
	mux := http.NewServeMux()
	mux.Handle("/v1/", api)
	mux.Handle("/hooks/", api)
	mux.Handle("/app-view/", api)
	mux.Handle("/healthz", api)
	mux.Handle("/readyz", api)
	mux.Handle("/metrics", api)
	mux.Handle("/", webui.NewHandler())
	return mux
}

func runCLI(args []string) {
	runner := cli.New("", "").WithProfiles()
	if dbPath := os.Getenv("ACP_PROD_DB"); dbPath != "" {
		runner = runner.WithMaintenance(cli.DBMaintenance{
			Backup: func(ctx context.Context, dst string) error {
				return db.Backup(ctx, dbPath, dst)
			},
			Check: func(ctx context.Context) error {
				return db.IntegrityCheck(ctx, dbPath)
			},
			Migrate: func(ctx context.Context) error {
				return db.MigratePath(ctx, dbPath)
			},
			Vacuum: func(ctx context.Context) error {
				return db.VacuumPath(ctx, dbPath)
			},
			ShellReadOnly: func(ctx context.Context, query string) (cli.DBQueryResult, error) {
				res, err := db.QueryReadOnlyPath(ctx, dbPath, query)
				if err != nil {
					return cli.DBQueryResult{}, err
				}
				return cli.DBQueryResult{Columns: res.Columns, Rows: res.Rows}, nil
			},
		})
	}
	code, _ := runner.Run(context.Background(), args, os.Stdin, os.Stdout, os.Stderr)
	os.Exit(int(code))
}

func runDoctor(args []string) {
	if len(args) > 0 && (args[0] == "help" || args[0] == "--help" || args[0] == "-h") {
		fmt.Fprintln(os.Stdout, "usage: app doctor")
		return
	}
	fmt.Fprintf(os.Stdout, "version:       %s\n", version)
	fmt.Fprintf(os.Stdout, "ui embedded:   %t\n", webui.Available())
	fmt.Fprintf(os.Stdout, "listen:        %s\n", envOr("ACP_PROD_LISTEN", "127.0.0.1:8080"))
	fmt.Fprintf(os.Stdout, "db:            %s\n", envOr("ACP_PROD_DB", ".acp-prod/acp.db"))
	fmt.Fprintf(os.Stdout, "config root:   %s\n", envOr("ACP_PROD_CONFIG_ROOT", "(disabled)"))
	fmt.Fprintf(os.Stdout, "agent key:     %s\n", envOr("ACP_PROD_AGENT_KEY", "claude-acp"))
	fmt.Fprintf(os.Stdout, "agent cmd:     %s\n", envOr("ACP_PROD_AGENT_CMD", "(builtin template)"))
	fmt.Fprintf(os.Stdout, "token set:     %t (value never printed)\n", os.Getenv("ACP_PROD_TOKEN") != "")
	if !webui.Available() {
		fmt.Fprintln(os.Stdout, "warning:       UI assets are not embedded; run scripts/build-app.sh, then start ./app/dist/app serve")
	} else {
		fmt.Fprintln(os.Stdout, "ui serve:      ready (run `app serve`)")
	}
	fmt.Fprintln(os.Stdout, "tui:           available (app tui --once | app tui)")
	fmt.Fprintln(os.Stdout, "mcp bridge:    available (app mcp --spec <openapi.yaml> [--http ADDR]; needs ACP_PROD_MCP_TOKEN or ACP_PROD_TOKEN)")
}

func uiURL(listen string) string {
	host, port, err := net.SplitHostPort(listen)
	if err != nil {
		return "http://" + listen + "/"
	}
	if host == "" || host == "0.0.0.0" || host == "::" {
		host = "127.0.0.1"
	}
	return "http://" + net.JoinHostPort(host, port) + "/"
}

func waitReady(url string, timeout time.Duration) bool {
	client := &http.Client{Timeout: 500 * time.Millisecond}
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		resp, err := client.Get(url)
		if err == nil {
			_ = resp.Body.Close()
			if resp.StatusCode == http.StatusOK {
				return true
			}
		}
		time.Sleep(100 * time.Millisecond)
	}
	return false
}

func openBrowser(url string) error {
	var cmd *exec.Cmd
	switch runtime.GOOS {
	case "darwin":
		cmd = exec.Command("open", url)
	case "windows":
		cmd = exec.Command("rundll32", "url.dll,FileProtocolHandler", url)
	default:
		cmd = exec.Command("xdg-open", url)
	}
	return cmd.Start()
}

// extractOpen removes app-only flags before appserver.ParseConfig sees them.
func extractOpen(args []string) ([]string, bool) {
	out := make([]string, 0, len(args))
	open := false
	for _, arg := range args {
		switch arg {
		case "--open":
			open = true
		case "--no-open":
			open = false
		default:
			if strings.HasPrefix(arg, "--open=") {
				open = arg == "--open=true" || arg == "--open=1"
				continue
			}
			out = append(out, arg)
		}
	}
	return out, open
}

func usage(w io.Writer) {
	fmt.Fprint(w, `Usage:
  app serve [flags]     start the runtime API + embedded WebUI (same origin)
  app tui [flags]       terminal workbench (same flags as acp-tui: --once --template --workbench --width --color --unicode --page --plan --project --result --trusted-bridge --adapters --session --send --interval)
  app mcp [flags]       MCP tool bridge over stdio or --http ADDR (--spec/ACP_PROD_OPENAPI; token from ACP_PROD_MCP_TOKEN or ACP_PROD_TOKEN; stdout is JSON-RPC only)
  app <cli command>     run the acp-compatible CLI against ACP_PROD_API_URL
  app doctor            print configuration, embedded-UI and subcommand status
  app version           print the build version

serve flags:
  --listen ADDR               HTTP listen address (env ACP_PROD_LISTEN, default 127.0.0.1:8080)
  --db PATH                   SQLite database path (env ACP_PROD_DB)
  --config-root DIR           authoritative config directory (env ACP_PROD_CONFIG_ROOT)
  --agent-key KEY             adapter key (env ACP_PROD_AGENT_KEY)
  --acp-protocol-version N    ACP initialize protocolVersion: 1 stable (default) or 2 preview
  --agent-cmd CMD             agent executable (env ACP_PROD_AGENT_CMD)
  --agent-args ARGS           extra agent arguments (env ACP_PROD_AGENT_ARGS)
  --open                      open the WebUI in a browser after readiness
  ...                         see docs/14-config-reference.md for the full set

Authentication:
  ACP_PROD_TOKEN is required for serve; it is never accepted as a flag.

Examples:
  ACP_PROD_TOKEN=secret app serve
  ACP_PROD_TOKEN=secret app serve --listen 127.0.0.1:8080 --open
  ACP_PROD_API_URL=http://127.0.0.1:8080 ACP_PROD_TOKEN=secret app sessions ls
  ACP_PROD_API_URL=http://127.0.0.1:8080 ACP_PROD_TOKEN=secret app tui --once --template sessions-approvals
  ACP_PROD_MCP_TOKEN=secret ACP_PROD_API_URL=http://127.0.0.1:8080 app mcp --spec contracts/openapi.yaml
`)
}

func envOr(key, def string) string {
	if v := os.Getenv(key); v != "" {
		return v
	}
	return def
}
