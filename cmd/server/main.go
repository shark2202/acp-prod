// Command server runs the single-process v1 access plane: it wires the
// access-plane components in internal/app and serves /v1, /healthz, /readyz and
// /metrics. The server API key is read from ACP_PROD_TOKEN, never from argv.
package main

import (
	"context"
	"errors"
	"flag"
	"log"
	"net/http"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"

	"acpprod/internal/app"
)

func main() {
	listen := flag.String("listen", envOr("ACP_PROD_LISTEN", "127.0.0.1:8080"), "HTTP listen address")
	objectRoot := flag.String("object-root", envOr("ACP_PROD_OBJECT_ROOT", ".acp-prod/objects"), "object store root directory")
	workspace := flag.String("workspace", envOr("ACP_PROD_WORKSPACE", "default"), "workspace scope of the server token")
	environment := flag.String("env", envOr("ACP_PROD_ENV", "dev"), "environment scope of the server token")
	dbPath := flag.String("db", envOr("ACP_PROD_DB", ".acp-prod/acp.db"), "SQLite database path (runtime core)")
	agentKey := flag.String("agent-key", envOr("ACP_PROD_AGENT_KEY", "claude-acp"), "adapter key sessions are created under")
	agentCmd := flag.String("agent-cmd", envOr("ACP_PROD_AGENT_CMD", ""), "agent executable (empty uses the adapter's builtin template)")
	agentArgs := flag.String("agent-args", envOr("ACP_PROD_AGENT_ARGS", ""), "space-separated extra agent arguments")
	flag.Parse()

	access, err := app.NewAccess(app.AccessConfig{
		ObjectRoot:    *objectRoot,
		APIBaseURL:    "http://" + *listen,
		DBPath:        *dbPath,
		Token:         os.Getenv("ACP_PROD_TOKEN"),
		WorkspaceID:   *workspace,
		EnvironmentID: *environment,
		Scopes:        []string{"admin:*"},
		RateLimit:     600,
		RateWindow:    time.Minute,
		LogWriter:     os.Stderr,
	})
	if err != nil {
		log.Fatalf("server: %v", err)
	}
	defer access.Close()

	agentArgv := buildAgentArgv(*agentCmd, *agentArgs)
	startCtx, cancelStart := context.WithTimeout(context.Background(), 30*time.Second)
	runtime, err := app.NewRuntime(startCtx, app.RuntimeConfig{
		DBPath:    *dbPath,
		AgentKey:  *agentKey,
		AgentArgv: agentArgv,
		// A3: poll parked sessions on a fixed cadence. No classifier is wired in
		// the MVP, so only the deterministic paths (hard blocker / budget /
		// wait_reason map) act; a missing classifier is fail-safe by design.
		SupervisionTickInterval: 5 * time.Second,
		// A3: deny approvals past their deadline on a fixed cadence (fail-closed).
		ApprovalExpireInterval: 30 * time.Second,
	})
	cancelStart()
	if err != nil {
		log.Fatalf("server: %v", err)
	}
	defer runtime.Close()

	// Build the handler first: HandlerWith registers the runtime db/migrations/
	// plugins readiness probes, so the initial Check reflects real dependencies
	// rather than only the object-store probe (OB4).
	handler := access.HandlerWith(runtime)
	if report, _ := access.Health.Check(context.Background()); report.Status != "up" {
		log.Printf("server: readiness %s %v", report.Status, report.Checks)
	}

	srv := &http.Server{
		Addr:              *listen,
		Handler:           handler,
		ReadHeaderTimeout: 5 * time.Second,
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	go func() {
		if err := srv.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
			log.Fatalf("server: %v", err)
		}
	}()
	log.Printf("acp-prod server listening on %s (db=%s agent=%s)", *listen, *dbPath, *agentKey)

	<-ctx.Done()
	shutdownCtx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if err := srv.Shutdown(shutdownCtx); err != nil {
		log.Printf("server: shutdown: %v", err)
	}
}

// buildAgentArgv combines the executable and its space-separated arguments into
// the adapter argv template. Empty cmd means "use the builtin template".
func buildAgentArgv(cmd, args string) []string {
	cmd = strings.TrimSpace(cmd)
	if cmd == "" {
		return nil
	}
	argv := append([]string{cmd}, strings.Fields(args)...)
	return argv
}

func envOr(key, def string) string {
	if v := os.Getenv(key); v != "" {
		return v
	}
	return def
}
