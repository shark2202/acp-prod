// Command server runs the single-process v1 access plane: it wires the
// access-plane components in internal/app and serves /v1, /healthz, /readyz and
// /metrics. The server API key is read from ACP_PROD_TOKEN, never from argv.
package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"log"
	"net/http"
	"os"
	"os/signal"
	"strconv"
	"strings"
	"syscall"
	"time"

	agent "acpprod/internal/agent-adapter"
	"acpprod/internal/app"
	"acpprod/internal/ports"
)

func main() {
	// FR-S7: the ACP protocol version is selected per connection from this
	// process-wide setting. Empty keeps the stable v1; anything other than 1 or
	// 2 fails startup closed rather than being silently coerced.
	protocolDefault, err := parseACPProtocolVersion(os.Getenv("ACP_PROD_ACP_PROTOCOL_VERSION"))
	if err != nil {
		log.Fatalf("server: %v", err)
	}
	listen := flag.String("listen", envOr("ACP_PROD_LISTEN", "127.0.0.1:8080"), "HTTP listen address")
	objectRoot := flag.String("object-root", envOr("ACP_PROD_OBJECT_ROOT", ".acp-prod/objects"), "object store root directory")
	workspace := flag.String("workspace", envOr("ACP_PROD_WORKSPACE", "default"), "workspace scope of the server token")
	environment := flag.String("env", envOr("ACP_PROD_ENV", "dev"), "environment scope of the server token")
	dbPath := flag.String("db", envOr("ACP_PROD_DB", ".acp-prod/acp.db"), "SQLite database path (runtime core)")
	configRoot := flag.String("config-root", envOr("ACP_PROD_CONFIG_ROOT", ""), "authoritative config directory (empty disables config validate/apply)")
	configWatch := flag.Bool("config-watch", envBool("ACP_PROD_CONFIG_WATCH", true), "hot-reload the file config on change (0 disables)")
	configDebounce := flag.Duration("config-debounce", envDuration("ACP_PROD_CONFIG_DEBOUNCE", 500*time.Millisecond), "how long a changed config file set must stay stable before it is applied")
	configPoll := flag.Duration("config-poll", envDuration("ACP_PROD_CONFIG_POLL", 500*time.Millisecond), "file config watcher scan cadence")
	agentKey := flag.String("agent-key", envOr("ACP_PROD_AGENT_KEY", "claude-acp"), "adapter key sessions are created under")
	acpProtocolVersion := flag.Int("acp-protocol-version", protocolDefault, "ACP protocolVersion requested in initialize (1 stable, 2 preview)")
	// SenderEmailAddr enables real SMTP delivery for email senders. Empty keeps
	// the transport disabled; no credentials are read from argv or logged.
	senderEmailAddr := flag.String("sender-email-addr", envOr("ACP_PROD_SENDER_EMAIL_ADDR", ""), "SMTP host:port for email senders (empty disables)")
	agentCmd := flag.String("agent-cmd", envOr("ACP_PROD_AGENT_CMD", ""), "agent executable (empty uses the adapter's builtin template)")
	agentArgs := flag.String("agent-args", envOr("ACP_PROD_AGENT_ARGS", ""), "space-separated extra agent arguments")
	// The acp_prod MCP server injected into session/new. An empty command
	// disables injection; the URL defaults to this process's listen address.
	mcpCommand := flag.String("mcp-command", envOr("ACP_PROD_MCP_COMMAND", "acp-mcp"), "MCP server executable injected into session/new (empty disables)")
	mcpAPIURL := flag.String("mcp-api-url", envOr("ACP_PROD_MCP_API_URL", ""), "control-plane base URL for the injected MCP server (empty uses http://<listen>)")
	mcpTokenTTL := flag.Duration("mcp-token-ttl", envDuration("ACP_PROD_MCP_TOKEN_TTL", 24*time.Hour), "lifetime of the session-scoped MCP token (1m..168h)")
	// FR-S4 automatic reclaim: suspend an idle session's agent process after the
	// TTL, and/or cap resident processes with LRU eviction. Both default to 0
	// (disabled), preserving prior behavior.
	idleTTL := flag.Duration("idle-ttl", envDuration("ACP_PROD_IDLE_TTL", 15*time.Minute), "suspend an idle session's agent process after this duration (0 disables)")
	maxResident := flag.Int("max-resident-sessions", envInt("ACP_PROD_MAX_RESIDENT_SESSIONS", 0), "max resident agent processes; least-recently-used idle sessions are suspended (0 disables)")
	turnTimeout := flag.Duration("turn-timeout", envDuration("ACP_PROD_TURN_TIMEOUT", 30*time.Minute), "bound on one session/prompt before cancel/fail (FR-T4)")
	reclaimInterval := flag.Duration("reclaim-interval", envDuration("ACP_PROD_RECLAIM_INTERVAL", 30*time.Second), "idle/max-resident reclaim scan cadence")
	flag.Parse()
	if err := agent.ValidateProtocolVersion(*acpProtocolVersion); err != nil {
		log.Fatalf("server: --acp-protocol-version: %v", err)
	}

	// FR-CFG12: hot_reload may be supplied by acp_prod.json. Precedence is
	// CLI flag > environment > file > built-in default; flag.Visit keeps an
	// explicit --config-watch=false distinguishable from an unset flag, and
	// the file parser returns pointers so an omitted field falls through.
	fileReload, err := app.LoadGlobalHotReload(*configRoot)
	if err != nil {
		log.Fatalf("server: %v", err)
	}
	explicitFlags := make(map[string]bool)
	flag.Visit(func(f *flag.Flag) { explicitFlags[f.Name] = true })
	watchSetting := resolveHotReloadBool(
		explicitFlags["config-watch"], *configWatch,
		lookupEnvBool("ACP_PROD_CONFIG_WATCH"),
		fileReload.Enabled, true,
	)
	debounceSetting := resolveHotReloadDuration(
		explicitFlags["config-debounce"], *configDebounce,
		lookupEnvDuration("ACP_PROD_CONFIG_DEBOUNCE"),
		hotReloadDuration(fileReload.DebounceMS, time.Millisecond),
		500*time.Millisecond,
	)
	pollSetting := resolveHotReloadDuration(
		explicitFlags["config-poll"], *configPoll,
		lookupEnvDuration("ACP_PROD_CONFIG_POLL"),
		hotReloadDuration(fileReload.PollIntervalSeconds, time.Second),
		500*time.Millisecond,
	)
	if *configRoot != "" {
		// Redacted startup summary (docs/14 §16): no secrets, only the
		// effective watch policy an operator needs to verify precedence.
		log.Printf("server: config hot_reload enabled=%t debounce=%s poll=%s writeback=atomic",
			watchSetting, debounceSetting, pollSetting)
	}

	// D2 layered limiting, one env var per dimension (requests/minute; 0 disables
	// that layer). The token layer stays at 600/min unless overridden.
	access, err := app.NewAccess(app.AccessConfig{
		ObjectRoot:    *objectRoot,
		APIBaseURL:    "http://" + *listen,
		DBPath:        *dbPath,
		Token:         os.Getenv("ACP_PROD_TOKEN"),
		WorkspaceID:   *workspace,
		EnvironmentID: *environment,
		Scopes:        []string{"admin:*"},
		RateLimit:     envInt("ACP_PROD_RATE_LIMIT", 600),
		RateWindow:    time.Minute,
		WorkspaceRate: ratePerMinute(envInt("ACP_PROD_WORKSPACE_RATE", 0)),
		EndpointRate:  ratePerMinute(envInt("ACP_PROD_ENDPOINT_RATE", 0)),
		SessionRate:   ratePerMinute(envInt("ACP_PROD_SESSION_RATE", 0)),
		// FR-OPS3 workspace hard limits (0 disables each dimension).
		MaxSessions: envInt("ACP_PROD_WORKSPACE_MAX_SESSIONS", 0),
		DailyTurns:  envInt("ACP_PROD_WORKSPACE_DAILY_TURNS", 0),
		LogWriter:   os.Stderr,
	})
	if err != nil {
		log.Fatalf("server: %v", err)
	}
	defer access.Close()

	agentArgv := buildAgentArgv(*agentCmd, *agentArgs)
	agentEnv, err := parseEnvJSON(os.Getenv("ACP_PROD_AGENT_ENV_JSON"))
	if err != nil {
		log.Fatalf("server: ACP_PROD_AGENT_ENV_JSON: %v", err)
	}
	agentEnvAllow := splitPatterns(os.Getenv("ACP_PROD_AGENT_ENV_ALLOW"))
	mcpURL := strings.TrimSpace(*mcpAPIURL)
	if mcpURL == "" {
		mcpURL = "http://" + *listen
	}
	startCtx, cancelStart := context.WithTimeout(context.Background(), 30*time.Second)
	runtime, err := app.NewRuntime(startCtx, app.RuntimeConfig{
		DBPath:              *dbPath,
		ConfigDir:           *configRoot,
		ConfigWatch:         &watchSetting,
		ConfigWatchDebounce: debounceSetting,
		ConfigWatchPoll:     pollSetting,
		AgentKey:            *agentKey,
		AgentArgv:           agentArgv,
		AgentEnv:            agentEnv,
		AgentEnvAllow:       agentEnvAllow,
		ACPProtocolVersion:  *acpProtocolVersion,
		// The reserved acp_prod stdio server is injected into every new session
		// with a per-session mcp:self token (revoked on close/failure/shutdown).
		MCPCommand:  *mcpCommand,
		MCPAPIURL:   mcpURL,
		MCPTokenTTL: *mcpTokenTTL,
		// FR-S4: automatic idle reclaim. Disabled by default; an operator opts
		// in with --idle-ttl / --max-resident-sessions.
		IdleTTL:             *idleTTL,
		MaxResidentSessions: *maxResident,
		ReclaimInterval:     *reclaimInterval,
		TurnTimeout:         *turnTimeout,
		// Outbound event callbacks are HTTPS-only by default; local deployments
		// may explicitly allow private targets (never in production).
		EventCallbackAllowPrivate: os.Getenv("ACP_PROD_EVENT_CALLBACK_ALLOW_PRIVATE") == "1",
		// A3: the optional bounded HTTP classifier (FR-SEN4). URL absent keeps
		// the historical nil classifier: ambiguous parks stay NOOP. The API key
		// is an env:/file: reference, never a flag or log line.
		SupervisionClassifierURL:          os.Getenv("ACP_PROD_CLASSIFIER_URL"),
		SupervisionClassifierModel:        os.Getenv("ACP_PROD_CLASSIFIER_MODEL"),
		SupervisionClassifierAPIKeyRef:    os.Getenv("ACP_PROD_CLASSIFIER_API_KEY"),
		SupervisionClassifierTimeout:      envDuration("ACP_PROD_CLASSIFIER_TIMEOUT", 5*time.Second),
		SupervisionClassifierAllowPrivate: envBool("ACP_PROD_CLASSIFIER_ALLOW_PRIVATE", false),
		SupervisionTickInterval:           5 * time.Second,
		// A3: deny approvals past their deadline on a fixed cadence (fail-closed).
		ApprovalExpireInterval: 30 * time.Second,
		// D2: per-sender outbound dispatch budget (0 disables).
		SenderRate: ratePerMinute(envInt("ACP_PROD_SENDER_RATE", 0)),
		// Real SMTP delivery for email senders; empty leaves transport unavailable.
		SenderEmailAddr: strings.TrimSpace(*senderEmailAddr),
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

// parseEnvJSON decodes a JSON object of KEY:VALUE strings that is injected into
// every agent child process. Empty means "no overlay". Values must be strings;
// anything else is rejected (fail closed) rather than silently coerced.
func parseEnvJSON(raw string) (map[string]string, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return nil, nil
	}
	var out map[string]string
	if err := json.Unmarshal([]byte(raw), &out); err != nil {
		return nil, err
	}
	for k, v := range out {
		if k == "" || strings.ContainsAny(k, "=\x00\r\n") {
			return nil, fmt.Errorf("invalid env key %q", k)
		}
		if strings.ContainsAny(v, "\x00") {
			return nil, fmt.Errorf("invalid NUL in value for %q", k)
		}
	}
	return out, nil
}

// splitPatterns parses a comma-separated env-allow list, trimming spaces and
// dropping empty entries. Empty input yields nil (no adapter-level allowlist).
func splitPatterns(raw string) []string {
	if strings.TrimSpace(raw) == "" {
		return nil
	}
	parts := strings.Split(raw, ",")
	out := make([]string, 0, len(parts))
	for _, p := range parts {
		p = strings.TrimSpace(p)
		if p != "" {
			out = append(out, p)
		}
	}
	return out
}

// parseACPProtocolVersion parses ACP_PROD_ACP_PROTOCOL_VERSION. Empty keeps the
// stable default (v1). Only versions this client speaks are accepted, so an
// operator typo or a not-yet-supported future version fails startup instead of
// silently falling back.
func parseACPProtocolVersion(raw string) (int, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return agent.DefaultProtocolVersion, nil
	}
	v, err := strconv.Atoi(raw)
	if err != nil {
		return 0, fmt.Errorf("ACP_PROD_ACP_PROTOCOL_VERSION=%q: want an integer (1 or 2)", raw)
	}
	if err := agent.ValidateProtocolVersion(v); err != nil {
		return 0, fmt.Errorf("ACP_PROD_ACP_PROTOCOL_VERSION=%q: %w", raw, err)
	}
	return v, nil
}

// envOr returns the environment value for key, or def when unset/empty.
func envOr(key, def string) string {
	if v := os.Getenv(key); v != "" {
		return v
	}
	return def
}

// envInt reads an integer env var, falling back to def on absence or parse error.
func envInt(key string, def int) int {
	if v := os.Getenv(key); v != "" {
		if n, err := strconv.Atoi(strings.TrimSpace(v)); err == nil {
			return n
		}
	}
	return def
}

// envBool reads a boolean env var, falling back to def on absence or parse
// error. Accepts the strconv.ParseBool forms (1/0, true/false, ...).
func envBool(key string, def bool) bool {
	if v := strings.TrimSpace(os.Getenv(key)); v != "" {
		if b, err := strconv.ParseBool(v); err == nil {
			return b
		}
	}
	return def
}

// envDuration reads a Go duration env var, falling back to def on absence or
// parse error. The runtime clamps the token TTL to its documented bounds.
func envDuration(key string, def time.Duration) time.Duration {
	if v := os.Getenv(key); v != "" {
		if d, err := time.ParseDuration(strings.TrimSpace(v)); err == nil {
			return d
		}
	}
	return def
}

// lookupEnvBool reports an explicitly set boolean env var. Unset, empty or
// unparseable values return nil so the next precedence layer applies; a
// present false (0/false) is preserved as an explicit override.
func lookupEnvBool(key string) *bool {
	v := strings.TrimSpace(os.Getenv(key))
	if v == "" {
		return nil
	}
	b, err := strconv.ParseBool(v)
	if err != nil {
		return nil
	}
	return &b
}

// lookupEnvDuration reports an explicitly set duration env var, nil when the
// variable is absent or invalid.
func lookupEnvDuration(key string) *time.Duration {
	v := strings.TrimSpace(os.Getenv(key))
	if v == "" {
		return nil
	}
	d, err := time.ParseDuration(v)
	if err != nil {
		return nil
	}
	return &d
}

// hotReloadDuration converts an optional numeric acp_prod.json hot_reload
// value to a duration, preserving absence as nil.
func hotReloadDuration(value *int, unit time.Duration) *time.Duration {
	if value == nil {
		return nil
	}
	d := time.Duration(*value) * unit
	return &d
}

// resolveHotReloadBool applies the documented precedence for one boolean:
// CLI flag > environment > acp_prod.json > built-in default.
func resolveHotReloadBool(cliSet, cliValue bool, envValue, fileValue *bool, def bool) bool {
	if cliSet {
		return cliValue
	}
	if envValue != nil {
		return *envValue
	}
	if fileValue != nil {
		return *fileValue
	}
	return def
}

// resolveHotReloadDuration applies the same precedence for one duration. A nil
// file value means the field was absent; an explicit zero is returned as zero
// and left to the runtime/provider's documented clamping.
func resolveHotReloadDuration(cliSet bool, cliValue time.Duration, envValue, fileValue *time.Duration, def time.Duration) time.Duration {
	if cliSet {
		return cliValue
	}
	if envValue != nil {
		return *envValue
	}
	if fileValue != nil {
		return *fileValue
	}
	return def
}

// ratePerMinute builds a one-minute RateSpec; n<=0 yields the zero spec, which
// disables that limiting layer.
func ratePerMinute(n int) ports.RateSpec {
	if n <= 0 {
		return ports.RateSpec{}
	}
	return ports.RateSpec{Limit: n, Window: time.Minute}
}
