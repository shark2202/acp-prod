// Package appserver is the reusable composition root for the ACP Prod runtime
// HTTP server. Both cmd/server (headless) and app (integrated CLI + WebUI)
// build the same Access/Runtime graph here, so the two entrypoints cannot
// drift. A caller may wrap the API handler to add same-origin surfaces.
package appserver

import (
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"strconv"
	"strings"
	"time"

	agent "acpprod/internal/agent-adapter"
	"acpprod/internal/app"
	authn "acpprod/internal/authn-authz"
	event "acpprod/internal/event-bus-outbox"
	"acpprod/internal/ports"
)

// Config is the effective runtime configuration after CLI > env > file >
// default precedence. Token is never a flag; it comes from ACP_PROD_TOKEN.
type Config struct {
	Listen         string
	ObjectRoot     string
	Workspace      string
	Environment    string
	DBPath         string
	ConfigRoot     string
	ConfigWatch    bool
	ConfigDebounce time.Duration
	ConfigPoll     time.Duration

	ACPProtocolVersion int

	AgentKey   string
	AgentCmd   string
	AgentArgs  string
	AgentEnv   map[string]string
	AgentAllow []string

	MCPCommand  string
	MCPAPIURL   string
	MCPTokenTTL time.Duration

	IdleTTL             time.Duration
	MaxResidentSessions int
	TurnTimeout         time.Duration
	ReclaimInterval     time.Duration

	Token  string
	Scopes []string
	// ExtraKeys binds additional bearer tokens to their own tenant scope so one
	// process can serve multiple tenants (ACP_PROD_EXTRA_KEYS JSON array).
	ExtraKeys     []app.AccessKey
	RateLimit     int
	WorkspaceRate ports.RateSpec
	EndpointRate  ports.RateSpec
	SessionRate   ports.RateSpec
	MaxSessions   int
	DailyTurns    int
	SenderRate    ports.RateSpec

	// SenderEmailAddr is the SMTP host:port used by email senders. Empty
	// disables the email transport; credentials are never part of this config.
	SenderEmailAddr string

	EventCallbackAllowPrivate bool

	// EventSubBuffer is the per-subscription event channel capacity (FR-E4).
	// It is resolved from ACP_PROD_EVENT_SUB_BUFFER (default 1024) and must
	// stay within [4,65536]; an explicit out-of-range value fails startup.
	EventSubBuffer int

	ClassifierURL          string
	ClassifierModel        string
	ClassifierAPIKeyRef    string
	ClassifierTimeout      time.Duration
	ClassifierAllowPrivate bool

	// SupervisionCallbackURL is the notifier's outbound webhook target (FR-SEN6).
	// Empty disables the callback channel; the default inbox+callback fan-out then
	// records callback as skipped instead of failing.
	SupervisionCallbackURL string

	// IsProduction reports whether the FR-ENV5 production guard is active. It is
	// set only by an explicit ACP_PROD_ENV=prod (or ACP_PROD_IS_PRODUCTION=1)
	// and every production-only requirement below is enforced at startup: a
	// strong explicit token, a non-default workspace, non-zero quotas, and no
	// dev seed. A half-configured production process fails ParseConfig instead
	// of starting with development defaults.
	IsProduction bool

	// DefaultPermissionPolicy is the session permission policy applied to
	// sessions created without an explicit permission_policy. Non-production
	// defaults to approve-reads; production defaults to deny-all, and an
	// explicit ACP_PROD_DEFAULT_PERMISSION_POLICY must name one of the three
	// documented policies.
	DefaultPermissionPolicy string
}

// ParseConfig parses serve flags with the documented precedence. getenv is
// injected for tests; production callers pass os.Getenv.
func ParseConfig(args []string, getenv func(string) string) (*Config, error) {
	if getenv == nil {
		getenv = func(string) string { return "" }
	}
	fs := flag.NewFlagSet("serve", flag.ContinueOnError)
	fs.SetOutput(io.Discard)

	cfg := &Config{}
	fs.StringVar(&cfg.Listen, "listen", envOr(getenv, "ACP_PROD_LISTEN", "127.0.0.1:8080"), "HTTP listen address")
	fs.StringVar(&cfg.ObjectRoot, "object-root", envOr(getenv, "ACP_PROD_OBJECT_ROOT", ".acp-prod/objects"), "object store root directory")
	fs.StringVar(&cfg.Workspace, "workspace", envOr(getenv, "ACP_PROD_WORKSPACE", "default"), "workspace scope of the server token")
	fs.StringVar(&cfg.Environment, "env", envOr(getenv, "ACP_PROD_ENV", "dev"), "environment scope of the server token")
	fs.StringVar(&cfg.DBPath, "db", envOr(getenv, "ACP_PROD_DB", ".acp-prod/acp.db"), "SQLite database path (runtime core)")
	fs.StringVar(&cfg.ConfigRoot, "config-root", envOr(getenv, "ACP_PROD_CONFIG_ROOT", ""), "authoritative config directory (empty disables config validate/apply)")
	configWatch := fs.Bool("config-watch", envBool(getenv, "ACP_PROD_CONFIG_WATCH", true), "hot-reload the file config on change (0 disables)")
	configDebounce := fs.Duration("config-debounce", envDuration(getenv, "ACP_PROD_CONFIG_DEBOUNCE", 500*time.Millisecond), "how long a changed config file set must stay stable before it is applied")
	configPoll := fs.Duration("config-poll", envDuration(getenv, "ACP_PROD_CONFIG_POLL", 500*time.Millisecond), "file config watcher scan cadence")
	protocolDefault, err := parseACPProtocolVersion(getenv("ACP_PROD_ACP_PROTOCOL_VERSION"))
	if err != nil {
		return nil, err
	}
	fs.IntVar(&cfg.ACPProtocolVersion, "acp-protocol-version", protocolDefault, "ACP protocolVersion requested in initialize (1 stable, 2 preview)")
	subBufferDefault, err := parseEventSubBuffer(getenv("ACP_PROD_EVENT_SUB_BUFFER"))
	if err != nil {
		return nil, err
	}
	fs.IntVar(&cfg.EventSubBuffer, "event-sub-buffer", subBufferDefault, "per-subscription event channel capacity (4..65536; slow consumers get lag/resync)")

	fs.StringVar(&cfg.AgentKey, "agent-key", envOr(getenv, "ACP_PROD_AGENT_KEY", "claude-acp"), "adapter key sessions are created under")
	fs.StringVar(&cfg.AgentCmd, "agent-cmd", envOr(getenv, "ACP_PROD_AGENT_CMD", ""), "agent executable (empty uses the adapter's builtin template)")
	fs.StringVar(&cfg.AgentArgs, "agent-args", envOr(getenv, "ACP_PROD_AGENT_ARGS", ""), "space-separated extra agent arguments")
	fs.StringVar(&cfg.MCPCommand, "mcp-command", envOr(getenv, "ACP_PROD_MCP_COMMAND", "acp-mcp"), "MCP server executable injected into session/new (empty disables)")
	fs.StringVar(&cfg.MCPAPIURL, "mcp-api-url", envOr(getenv, "ACP_PROD_MCP_API_URL", ""), "control-plane base URL for the injected MCP server (empty uses http://<listen>)")
	fs.DurationVar(&cfg.MCPTokenTTL, "mcp-token-ttl", envDuration(getenv, "ACP_PROD_MCP_TOKEN_TTL", 24*time.Hour), "lifetime of the session-scoped MCP token (1m..168h)")
	fs.DurationVar(&cfg.IdleTTL, "idle-ttl", envDuration(getenv, "ACP_PROD_IDLE_TTL", 15*time.Minute), "suspend an idle session's agent process after this duration (0 disables)")
	fs.IntVar(&cfg.MaxResidentSessions, "max-resident-sessions", envInt(getenv, "ACP_PROD_MAX_RESIDENT_SESSIONS", 0), "max resident agent processes; least-recently-used idle sessions are suspended (0 disables)")
	fs.DurationVar(&cfg.TurnTimeout, "turn-timeout", envDuration(getenv, "ACP_PROD_TURN_TIMEOUT", 30*time.Minute), "bound on one session/prompt before cancel/fail (FR-T4)")
	fs.DurationVar(&cfg.ReclaimInterval, "reclaim-interval", envDuration(getenv, "ACP_PROD_RECLAIM_INTERVAL", 30*time.Second), "idle/max-resident reclaim scan cadence")
	fs.StringVar(&cfg.SenderEmailAddr, "sender-email-addr", envOr(getenv, "ACP_PROD_SENDER_EMAIL_ADDR", ""), "SMTP host:port for email senders (empty disables)")
	fs.StringVar(&cfg.SupervisionCallbackURL, "supervision-callback-url", envOr(getenv, "ACP_PROD_SUPERVISION_CALLBACK_URL", ""), "notifier callback webhook URL (https, public; empty disables the callback channel)")

	if err := fs.Parse(args); err != nil {
		return nil, err
	}
	if fs.NArg() > 0 {
		return nil, fmt.Errorf("unexpected argument %q", fs.Arg(0))
	}
	if err := agent.ValidateProtocolVersion(cfg.ACPProtocolVersion); err != nil {
		return nil, fmt.Errorf("--acp-protocol-version: %w", err)
	}
	// The resolved value is always concrete here (env default or flag), so the
	// zero-means-default RuntimeConfig convention must not hide an explicit 0.
	if err := event.ValidateSubBuffer(cfg.EventSubBuffer); err != nil || cfg.EventSubBuffer == 0 {
		if err == nil {
			err = fmt.Errorf("event subscription buffer 0 is not allowed")
		}
		return nil, fmt.Errorf("--event-sub-buffer: %w", err)
	}

	fileReload, err := app.LoadGlobalHotReload(cfg.ConfigRoot)
	if err != nil {
		return nil, err
	}
	explicit := make(map[string]bool)
	fs.Visit(func(f *flag.Flag) { explicit[f.Name] = true })
	cfg.ConfigWatch = resolveHotReloadBool(
		explicit["config-watch"], *configWatch,
		lookupEnvBool(getenv, "ACP_PROD_CONFIG_WATCH"),
		fileReload.Enabled, true,
	)
	cfg.ConfigDebounce = resolveHotReloadDuration(
		explicit["config-debounce"], *configDebounce,
		lookupEnvDuration(getenv, "ACP_PROD_CONFIG_DEBOUNCE"),
		hotReloadDuration(fileReload.DebounceMS, time.Millisecond),
		500*time.Millisecond,
	)
	cfg.ConfigPoll = resolveHotReloadDuration(
		explicit["config-poll"], *configPoll,
		lookupEnvDuration(getenv, "ACP_PROD_CONFIG_POLL"),
		hotReloadDuration(fileReload.PollIntervalSeconds, time.Second),
		500*time.Millisecond,
	)

	cfg.AgentEnv, err = parseEnvJSON(getenv("ACP_PROD_AGENT_ENV_JSON"))
	if err != nil {
		return nil, fmt.Errorf("ACP_PROD_AGENT_ENV_JSON: %w", err)
	}
	cfg.AgentAllow = splitPatterns(getenv("ACP_PROD_AGENT_ENV_ALLOW"))
	cfg.MCPAPIURL = strings.TrimSpace(cfg.MCPAPIURL)
	if cfg.MCPAPIURL == "" && strings.TrimSpace(cfg.MCPCommand) != "" {
		// Only derive the control-plane URL when MCP injection is actually
		// enabled. An explicitly empty --mcp-command disables injection; filling
		// the URL here would re-enable it behind the operator's back.
		cfg.MCPAPIURL = "http://" + cfg.Listen
	}

	cfg.Token = getenv("ACP_PROD_TOKEN")
	cfg.Scopes = splitPatterns(getenv("ACP_PROD_API_SCOPES"))
	if len(cfg.Scopes) == 0 {
		cfg.Scopes = []string{"admin:*"}
	}
	keys, err := parseExtraKeys(getenv("ACP_PROD_EXTRA_KEYS"))
	if err != nil {
		return nil, err
	}
	cfg.ExtraKeys = keys
	cfg.RateLimit = envInt(getenv, "ACP_PROD_RATE_LIMIT", 600)
	cfg.WorkspaceRate = ratePerMinute(envInt(getenv, "ACP_PROD_WORKSPACE_RATE", 0))
	cfg.EndpointRate = ratePerMinute(envInt(getenv, "ACP_PROD_ENDPOINT_RATE", 0))
	cfg.SessionRate = ratePerMinute(envInt(getenv, "ACP_PROD_SESSION_RATE", 0))
	cfg.MaxSessions = envInt(getenv, "ACP_PROD_WORKSPACE_MAX_SESSIONS", 0)
	cfg.DailyTurns = envInt(getenv, "ACP_PROD_WORKSPACE_DAILY_TURNS", 0)
	cfg.SenderRate = ratePerMinute(envInt(getenv, "ACP_PROD_SENDER_RATE", 0))
	cfg.SenderEmailAddr = strings.TrimSpace(cfg.SenderEmailAddr)
	cfg.SupervisionCallbackURL = strings.TrimSpace(cfg.SupervisionCallbackURL)
	cfg.EventCallbackAllowPrivate = getenv("ACP_PROD_EVENT_CALLBACK_ALLOW_PRIVATE") == "1"
	cfg.ClassifierURL = getenv("ACP_PROD_CLASSIFIER_URL")
	cfg.ClassifierModel = getenv("ACP_PROD_CLASSIFIER_MODEL")
	cfg.ClassifierAPIKeyRef = getenv("ACP_PROD_CLASSIFIER_API_KEY")
	cfg.ClassifierTimeout = envDuration(getenv, "ACP_PROD_CLASSIFIER_TIMEOUT", 5*time.Second)
	cfg.ClassifierAllowPrivate = envBool(getenv, "ACP_PROD_CLASSIFIER_ALLOW_PRIVATE", false)

	// FR-ENV5 runs last: every value it constrains (environment, token,
	// workspace, quotas, permission policy) is resolved by now, and a violation
	// must abort startup before any listener, database, or agent process exists.
	if err := resolveProductionGuard(cfg, getenv); err != nil {
		return nil, err
	}

	return cfg, nil
}

// minProdTokenLength is the smallest ACP_PROD_TOKEN accepted in production.
const minProdTokenLength = 32

// devTokenValues never reach production: they are copied from examples, tests,
// and acceptance scripts, and guessing them is trivial.
var devTokenValues = map[string]bool{
	"dev":              true,
	"test":             true,
	"secret":           true,
	"changeme":         true,
	"acceptance-token": true,
}

// resolveProductionGuard applies FR-ENV5. Production is always explicit —
// ACP_PROD_ENV=prod or ACP_PROD_IS_PRODUCTION=1 — never inferred from a
// default. Production then fails closed on a weak token, a default workspace,
// disabled quotas, an unknown permission policy, or an enabled dev seed.
func resolveProductionGuard(cfg *Config, getenv func(string) string) error {
	prod := strings.EqualFold(strings.TrimSpace(cfg.Environment), "prod") ||
		envTruthy(getenv, "ACP_PROD_IS_PRODUCTION")

	policy := strings.TrimSpace(getenv("ACP_PROD_DEFAULT_PERMISSION_POLICY"))
	if policy != "" && !validPermissionPolicy(policy) {
		return fmt.Errorf("ACP_PROD_DEFAULT_PERMISSION_POLICY=%q: must be one of %s, %s, %s",
			policy, authn.PolicyApproveAll, authn.PolicyApproveReads, authn.PolicyDenyAll)
	}

	cfg.IsProduction = prod
	if !prod {
		cfg.DefaultPermissionPolicy = authn.PolicyApproveReads
		if policy != "" {
			cfg.DefaultPermissionPolicy = policy
		}
		return nil
	}

	// A process that says it is production must also name the environment it
	// serves: ACP_PROD_ENV is never implicit, so ACP_PROD_IS_PRODUCTION alone
	// cannot start against the built-in "dev" environment scope.
	if !strings.EqualFold(strings.TrimSpace(cfg.Environment), "prod") {
		return fmt.Errorf("ACP_PROD_ENV=%q: production requires ACP_PROD_ENV=prod set explicitly", cfg.Environment)
	}
	if err := validateProdToken(cfg.Token); err != nil {
		return err
	}
	workspace := strings.TrimSpace(cfg.Workspace)
	if workspace == "" || strings.EqualFold(workspace, "default") {
		return fmt.Errorf("ACP_PROD_WORKSPACE=%q: production requires an explicit workspace other than \"default\"", cfg.Workspace)
	}
	// Quotas are disabled by default (0); production requires both dimensions
	// so a runaway client cannot create unbounded sessions or turns.
	if cfg.MaxSessions <= 0 || cfg.DailyTurns <= 0 {
		return fmt.Errorf("ACP_PROD_WORKSPACE_MAX_SESSIONS=%d ACP_PROD_WORKSPACE_DAILY_TURNS=%d: production requires both quotas > 0",
			cfg.MaxSessions, cfg.DailyTurns)
	}
	// Dev seeding (fixtures, demo rows) is a development-only convenience. Both
	// spellings are rejected so an operator cannot enable it by accident.
	for _, key := range []string{"ACP_PROD_SEED_DEV", "ACP_PROD_ALLOW_DEV_SEED"} {
		if envTruthy(getenv, key) {
			return fmt.Errorf("%s: dev seed is not allowed in production", key)
		}
	}

	cfg.DefaultPermissionPolicy = authn.PolicyDenyAll
	if policy != "" {
		cfg.DefaultPermissionPolicy = policy
	}
	return nil
}

// validateProdToken rejects an absent, short, or placeholder production token.
// The token value itself is never echoed for a real one; only the known
// placeholders are named.
func validateProdToken(token string) error {
	token = strings.TrimSpace(token)
	if token == "" {
		return fmt.Errorf("ACP_PROD_TOKEN: production requires an explicit non-empty token")
	}
	if devTokenValues[strings.ToLower(token)] {
		return fmt.Errorf("ACP_PROD_TOKEN: development placeholder tokens are not allowed in production")
	}
	if len(token) < minProdTokenLength {
		return fmt.Errorf("ACP_PROD_TOKEN: production token must be at least %d characters", minProdTokenLength)
	}
	return nil
}

func validPermissionPolicy(policy string) bool {
	switch policy {
	case authn.PolicyApproveAll, authn.PolicyApproveReads, authn.PolicyDenyAll:
		return true
	}
	return false
}

// envTruthy reports whether an env setting is explicitly enabled (1/true).
func envTruthy(getenv func(string) string, key string) bool {
	raw := strings.TrimSpace(getenv(key))
	if raw == "" {
		return false
	}
	b, err := strconv.ParseBool(raw)
	return err == nil && b
}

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

func parseEventSubBuffer(raw string) (int, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return event.DefaultSubBuffer, nil
	}
	n, err := strconv.Atoi(raw)
	if err != nil {
		return 0, fmt.Errorf("ACP_PROD_EVENT_SUB_BUFFER=%q: want an integer in [%d,%d]", raw, event.MinSubBuffer, event.MaxSubBuffer)
	}
	if err := event.ValidateSubBuffer(n); err != nil || n == 0 {
		if err == nil {
			err = fmt.Errorf("event subscription buffer 0 is not allowed")
		}
		return 0, fmt.Errorf("ACP_PROD_EVENT_SUB_BUFFER=%q: %w", raw, err)
	}
	return n, nil
}

func buildAgentArgv(cmd, args string) []string {
	cmd = strings.TrimSpace(cmd)
	if cmd == "" {
		return nil
	}
	return append([]string{cmd}, strings.Fields(args)...)
}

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
		if strings.Contains(v, "\x00") {
			return nil, fmt.Errorf("invalid NUL in value for %q", k)
		}
	}
	return out, nil
}

func splitPatterns(raw string) []string {
	if strings.TrimSpace(raw) == "" {
		return nil
	}
	parts := strings.Split(raw, ",")
	out := make([]string, 0, len(parts))
	for _, p := range parts {
		if p = strings.TrimSpace(p); p != "" {
			out = append(out, p)
		}
	}
	return out
}

func ratePerMinute(n int) ports.RateSpec {
	if n <= 0 {
		return ports.RateSpec{}
	}
	return ports.RateSpec{Limit: n, Window: time.Minute}
}

func envOr(getenv func(string) string, key, def string) string {
	if v := getenv(key); v != "" {
		return v
	}
	return def
}

func envInt(getenv func(string) string, key string, def int) int {
	if v := getenv(key); v != "" {
		if n, err := strconv.Atoi(strings.TrimSpace(v)); err == nil {
			return n
		}
	}
	return def
}

func envBool(getenv func(string) string, key string, def bool) bool {
	if v := strings.TrimSpace(getenv(key)); v != "" {
		if b, err := strconv.ParseBool(v); err == nil {
			return b
		}
	}
	return def
}

func envDuration(getenv func(string) string, key string, def time.Duration) time.Duration {
	if v := getenv(key); v != "" {
		if d, err := time.ParseDuration(strings.TrimSpace(v)); err == nil {
			return d
		}
	}
	return def
}

func lookupEnvBool(getenv func(string) string, key string) *bool {
	v := strings.TrimSpace(getenv(key))
	if v == "" {
		return nil
	}
	b, err := strconv.ParseBool(v)
	if err != nil {
		return nil
	}
	return &b
}

func lookupEnvDuration(getenv func(string) string, key string) *time.Duration {
	v := strings.TrimSpace(getenv(key))
	if v == "" {
		return nil
	}
	d, err := time.ParseDuration(v)
	if err != nil {
		return nil
	}
	return &d
}

func hotReloadDuration(value *int, unit time.Duration) *time.Duration {
	if value == nil {
		return nil
	}
	d := time.Duration(*value) * unit
	return &d
}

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

// parseExtraKeys decodes ACP_PROD_EXTRA_KEYS: a JSON array of
// {"token","workspace_id","environment_id","scopes"}. Every entry must name a
// tenant and a non-empty token; an empty scopes list defaults to admin:*.
func parseExtraKeys(raw string) ([]app.AccessKey, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return nil, nil
	}
	var in []struct {
		Token         string   `json:"token"`
		WorkspaceID   string   `json:"workspace_id"`
		EnvironmentID string   `json:"environment_id"`
		Scopes        []string `json:"scopes"`
	}
	if err := json.Unmarshal([]byte(raw), &in); err != nil {
		return nil, fmt.Errorf("ACP_PROD_EXTRA_KEYS: invalid JSON: %w", err)
	}
	out := make([]app.AccessKey, 0, len(in))
	for i, k := range in {
		if strings.TrimSpace(k.Token) == "" || strings.TrimSpace(k.WorkspaceID) == "" || strings.TrimSpace(k.EnvironmentID) == "" {
			return nil, fmt.Errorf("ACP_PROD_EXTRA_KEYS[%d]: token, workspace_id and environment_id are required", i)
		}
		scopes := k.Scopes
		if len(scopes) == 0 {
			scopes = []string{"admin:*"}
		}
		out = append(out, app.AccessKey{
			Token: k.Token, WorkspaceID: k.WorkspaceID, EnvironmentID: k.EnvironmentID, Scopes: scopes,
		})
	}
	return out, nil
}
