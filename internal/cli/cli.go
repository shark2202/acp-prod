package cli

import (
	"bufio"
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"acpprod/internal/ports"
)

// Stable exit codes are a script-facing contract (cli.md §3/§7, CLI4).
const (
	ExitOK          ports.ExitCode = 0
	ExitError       ports.ExitCode = 1
	ExitUsage       ports.ExitCode = 2
	ExitAuth        ports.ExitCode = 3
	ExitNotFound    ports.ExitCode = 4
	ExitConflict    ports.ExitCode = 5
	ExitRateLimited ports.ExitCode = 6
	ExitNetwork     ports.ExitCode = 7
)

const maxRespBytes = 4 << 20

// DBMaintenance holds the local operational entry points for `acp db ...`
// (CLI6). The assembly injects them because this package must not import the
// storage layer.
type DBMaintenance struct {
	Backup  func(ctx context.Context, dst string) error
	Check   func(ctx context.Context) error
	Migrate func(ctx context.Context) error
	Vacuum  func(ctx context.Context) error
	// ShellReadOnly executes one read-only statement and returns its columns
	// and rows. The storage implementation must open the database read-only.
	ShellReadOnly func(ctx context.Context, sql string) (DBQueryResult, error)
}

// DBQueryResult is the deterministic shell output shape. Rows is non-nil even
// for zero rows so JSON encodes [] rather than null.
type DBQueryResult struct {
	Columns []string `json:"columns"`
	Rows    [][]any  `json:"rows"`
}

// Runner is a thin client: every command maps to a public /v1 endpoint, never
// a private backend path. `acp db ...` is the only local path (maintenance).
type Runner struct {
	baseURL  string
	token    string
	http     *http.Client
	stdin    io.Reader // set per Run; source for --token-stdin
	randHex  func() string
	backoff  func(time.Duration)
	maint    DBMaintenance
	getenv   func(string) string
	readFile func(string) ([]byte, error)
	statFile func(string) (os.FileMode, error)
	// tokenFile overrides the token file path; empty falls back to
	// ACP_PROD_TOKEN_FILE then the selected profile's token_file then
	// ~/.config/acp-prod/token.
	tokenFile string
	// profiles enables the config.json profile surface (CLI3). The acp binary
	// turns it on; library constructors stay hermetic by default.
	profiles bool
	// configPath pins the profile file path (tests).
	configPath string
}

// New builds a runner against baseURL. token may be empty and resolved from the
// environment or a 0600 token file at request time (CLI3).
func New(baseURL, token string) *Runner {
	return &Runner{
		baseURL:  strings.TrimRight(baseURL, "/"),
		token:    token,
		http:     &http.Client{Timeout: 30 * time.Second},
		backoff:  time.Sleep,
		getenv:   os.Getenv,
		readFile: os.ReadFile,
		statFile: func(p string) (os.FileMode, error) {
			fi, err := os.Stat(p)
			if err != nil {
				return 0, err
			}
			return fi.Mode(), nil
		},
		randHex: func() string {
			var b [12]byte
			if _, err := rand.Read(b[:]); err != nil {
				return "fallback"
			}
			return hex.EncodeToString(b[:])
		},
	}
}

// NewWithClient is the test seam for a custom HTTP client.
func NewWithClient(baseURL, token string, hc *http.Client) *Runner {
	r := New(baseURL, token)
	if hc != nil {
		r.http = hc
	}
	return r
}

// WithMaintenance attaches the local db maintenance entry points (CLI6).
func (c *Runner) WithMaintenance(m DBMaintenance) *Runner {
	c.maint = m
	return c
}

// WithTokenFile pins the token file path (tests and explicit configuration).
func (c *Runner) WithTokenFile(path string) *Runner {
	c.tokenFile = path
	return c
}

type parsed struct {
	flags map[string]string
	pos   []string
}

func parseArgs(argv []string) (*parsed, error) {
	p := &parsed{flags: make(map[string]string)}
	for i := 0; i < len(argv); i++ {
		a := argv[i]
		switch {
		case strings.HasPrefix(a, "--"):
			name := a[2:]
			if name == "follow" || name == "token-stdin" || name == "all" ||
				name == "dry-run" || name == "yes" || name == "via-api" ||
				name == "read-only" {
				p.flags[name] = "true"
				continue
			}
			// A token in argv is visible in `ps` and shell history. Reject it here
			// so it can never be silently accepted, and point at the safe path (CLI3).
			if name == "token" || strings.HasPrefix(name, "token=") {
				return nil, errUsage("--token is not accepted; use --token-stdin (or ACP_PROD_TOKEN / a 0600 token file) so the token never enters argv")
			}
			if eq := strings.IndexByte(name, '='); eq >= 0 {
				p.flags[name[:eq]] = name[eq+1:]
				continue
			}
			if i+1 >= len(argv) {
				return nil, errUsage("missing value for --" + name)
			}
			i++
			p.flags[name] = argv[i]
		case strings.HasPrefix(a, "-"):
			return nil, errUsage("unknown flag " + a)
		default:
			p.pos = append(p.pos, a)
		}
	}
	return p, nil
}

type usageError struct{ msg string }

func (e *usageError) Error() string { return e.msg }
func errUsage(msg string) error     { return &usageError{msg} }

// globalOpts are the flags that apply to every command (CLI2). apiURL and
// tokenFile are the effective values after flag > env > profile > built-in
// resolution.
type globalOpts struct {
	tokenStdin bool
	env        string
	workspace  string
	output     string
	apiURL     string
	tokenFile  string
}

func globals(p *parsed) globalOpts {
	out := p.flags["output"]
	if out == "" {
		out = "raw"
	}
	return globalOpts{
		tokenStdin: p.flags["token-stdin"] == "true",
		env:        p.flags["env"],
		workspace:  p.flags["workspace"],
		output:     out,
	}
}

// effectiveGlobals applies the documented precedence: CLI flag > environment
// > selected profile > built-in default. A non-empty baseURL from New is
// treated as explicit (test/library seam) and outranks env and profile.
func (c *Runner) effectiveGlobals(p *parsed, g globalOpts, prof resolvedProfile) globalOpts {
	api := p.flags["api"]
	if api == "" {
		api = c.baseURL
	}
	if api == "" {
		api = c.getenvValue("ACP_PROD_API_URL")
	}
	if api == "" {
		api = prof.APIURL
	}
	if api == "" {
		api = defaultAPIURL
	}
	g.apiURL = strings.TrimRight(api, "/")

	if g.env == "" {
		g.env = c.getenvValue("ACP_PROD_ENV")
	}
	if g.env == "" {
		g.env = prof.Env
	}
	if g.workspace == "" {
		g.workspace = c.getenvValue("ACP_PROD_WORKSPACE")
	}
	if g.workspace == "" {
		g.workspace = prof.Workspace
	}

	// Token file: explicit WithTokenFile > ACP_PROD_TOKEN_FILE > profile.
	// ACP_PROD_TOKEN itself is checked first inside resolveToken.
	tf := c.tokenFile
	if tf == "" {
		tf = c.getenvValue("ACP_PROD_TOKEN_FILE")
	}
	if tf == "" {
		tf = prof.TokenFile
	}
	g.tokenFile = tf
	return g
}

var errNoToken = errors.New("no token: pass --token-stdin, set ACP_PROD_TOKEN, or a 0600 token file")

// resolveToken applies the documented precedence (docs/16 §2/§6): --token-stdin
// (read from stdin, never argv) > configured token > env > 0600 file. A token is
// never written to argv, stdout, stderr or logs (CLI3).
func (c *Runner) resolveToken(g globalOpts) (string, error) {
	if g.tokenStdin {
		if c.stdin == nil {
			return "", errNoToken
		}
		data, err := io.ReadAll(io.LimitReader(c.stdin, 64<<10))
		if err != nil {
			return "", errNoToken
		}
		if tok := strings.TrimSpace(string(data)); tok != "" {
			return tok, nil
		}
		return "", errNoToken
	}
	if c.token != "" {
		return c.token, nil
	}
	if c.getenv != nil {
		if v := c.getenv("ACP_PROD_TOKEN"); v != "" {
			return v, nil
		}
	}
	path := g.tokenFile
	if path == "" {
		if home, err := os.UserHomeDir(); err == nil {
			path = filepath.Join(home, ".config", "acp-prod", "token")
		}
	}
	if path == "" {
		return "", errNoToken
	}
	data, err := c.readFile(path)
	if err != nil {
		return "", errNoToken
	}
	mode, err := c.statFile(path)
	if err != nil {
		return "", errNoToken
	}
	if mode.Perm()&0o077 != 0 {
		return "", errors.New("token file " + path + " is group/other readable; chmod 600 it")
	}
	if tok := strings.TrimSpace(string(data)); tok != "" {
		return tok, nil
	}
	return "", errNoToken
}

// Run implements ports.CLI.
func (c *Runner) Run(ctx context.Context, argv []string, stdin io.Reader, stdout, stderr io.Writer) (ports.ExitCode, error) {
	c.stdin = stdin
	p, err := parseArgs(argv)
	if err != nil {
		_, _ = io.WriteString(stderr, err.Error()+"\n")
		return ExitUsage, nil
	}
	if len(p.pos) < 1 {
		_, _ = io.WriteString(stderr, "usage: acp <resource> <verb> [flags]\n")
		return ExitUsage, nil
	}
	g := globals(p)
	cmd := strings.Join(p.pos[:min(2, len(p.pos))], " ")

	// `acp db ...` is local maintenance and intentionally independent of the
	// remote profile (a broken config must not block backup/check).
	var prof resolvedProfile
	if c.profiles && !strings.HasPrefix(cmd, "db ") {
		var perr error
		prof, perr = c.loadProfile(p.flags["profile"], p.flags["config"])
		if perr != nil {
			_, _ = io.WriteString(stderr, perr.Error()+"\n")
			return ExitUsage, nil
		}
	}
	g = c.effectiveGlobals(p, g, prof)

	switch cmd {
	// --- sessions / turns / events --------------------------------------------
	case "sessions create":
		agent := p.flags["agent"]
		if agent == "" {
			_, _ = io.WriteString(stderr, "usage: sessions create --agent <key>\n")
			return ExitUsage, nil
		}
		body := map[string]any{"agent": agent}
		copyOpt(body, p, "name", "name")
		copyOpt(body, p, "workdir", "workdir")
		copyOpt(body, p, "permission-policy", "permission_policy")
		copyOpt(body, p, "env", "environment_id")
		copyOpt(body, p, "workspace", "workspace_id")
		return c.write(ctx, g, p, http.MethodPost, "/v1/sessions", body, stdout, stderr)

	case "sessions list":
		return c.read(ctx, g, "/v1/sessions", stdout, stderr)
	case "sessions get":
		return c.getByFlag(ctx, g, p, "id", "/v1/sessions/", "", stdout, stderr)

	case "sessions snapshot":
		return c.getByFlag(ctx, g, p, "id", "/v1/sessions/", "/snapshot", stdout, stderr)
	case "sessions complete":
		return c.postByFlag(ctx, g, p, "id", "/v1/sessions/", "/complete", nil, stdout, stderr)
	case "sessions park":
		return c.postByFlag(ctx, g, p, "id", "/v1/sessions/", "/park", nil, stdout, stderr)

	case "turns create":
		sid, text := p.flags["session"], p.flags["text"]
		if sid == "" || text == "" {
			_, _ = io.WriteString(stderr, "usage: turns create --session <id> --text <text>\n")
			return ExitUsage, nil
		}
		body := map[string]any{"text": text}
		return c.write(ctx, g, p, http.MethodPost, "/v1/sessions/"+esc(sid)+"/turns", body, stdout, stderr)

	case "turns list":
		sid := p.flags["session"]
		if sid == "" {
			_, _ = io.WriteString(stderr, "usage: turns list --session <id> [--limit N]\n")
			return ExitUsage, nil
		}
		return c.read(ctx, g, "/v1/sessions/"+esc(sid)+"/turns", stdout, stderr)
	case "turns get":
		return c.getByFlag(ctx, g, p, "id", "/v1/turns/", "", stdout, stderr)

	case "turns cancel":
		return c.postByFlag(ctx, g, p, "id", "/v1/turns/", "/cancel", nil, stdout, stderr)

	case "events tail":
		sid := p.flags["session"]
		if sid == "" {
			_, _ = io.WriteString(stderr, "usage: events tail --session <id> [--follow] [--limit N] [--resume-from N]\n")
			return ExitUsage, nil
		}
		follow := p.flags["follow"] == "true"
		limit := 0
		if v := p.flags["limit"]; v != "" {
			if n, err := strconv.Atoi(v); err == nil && n > 0 {
				limit = n
			}
		}
		if !follow && limit == 0 {
			limit = 100 // bound a non-following tail
		}
		start := p.flags["resume-from"]
		return c.stream(ctx, g, "/v1/sessions/"+esc(sid)+"/events", follow, limit, start, stdout, stderr)

	case "events subscriptions":
		verb := ""
		if len(p.pos) > 2 {
			verb = p.pos[2]
		}
		switch verb {
		case "list":
			return c.read(ctx, g, "/v1/event-subscriptions", stdout, stderr)
		case "get":
			return c.getByFlag(ctx, g, p, "id", "/v1/event-subscriptions/", "", stdout, stderr)
		case "create":
			return c.writeBody(ctx, g, p, http.MethodPost, "/v1/event-subscriptions", stdout, stderr)
		case "update":
			return c.writeBodyByFlag(ctx, g, p, "id", "/v1/event-subscriptions/", http.MethodPatch, stdout, stderr)
		case "delete":
			return c.deleteByFlag(ctx, g, p, "id", "/v1/event-subscriptions/", stdout, stderr)
		case "test":
			return c.postByFlag(ctx, g, p, "id", "/v1/event-subscriptions/", "/test", nil, stdout, stderr)
		case "deliveries":
			return c.getByFlag(ctx, g, p, "id", "/v1/event-subscriptions/", "/deliveries", stdout, stderr)
		default:
			_, _ = io.WriteString(stderr, "usage: events subscriptions <list|get|create|update|delete|test|deliveries> [--id <id>] [--data <json>]\n")
			return ExitUsage, nil
		}

	case "config get":
		return c.read(ctx, g, "/v1/config", stdout, stderr)
	case "config status":
		return c.read(ctx, g, "/v1/config/status", stdout, stderr)
	case "config export":
		return c.read(ctx, g, "/v1/config/export", stdout, stderr)
	case "config validate":
		return c.configBundle(ctx, g, p, "/v1/config/validate",
			"usage: config validate --file <path> [--mode merge|replace] [--via-api]", false, stdout, stderr)
	case "config apply":
		return c.configBundle(ctx, g, p, "/v1/config/apply",
			"usage: config apply --file <path> [--dry-run] [--mode merge|replace] [--yes]", true, stdout, stderr)
	case "config resolve":
		return c.configResolve(ctx, g, p, stdout, stderr)
	case "config rollback":
		return c.configRollback(ctx, g, p, stdout, stderr)

	// --- mcp tokens -----------------------------------------------------------
	case "mcp tokens":
		verb := ""
		if len(p.pos) > 2 {
			verb = p.pos[2]
		}
		switch verb {
		case "ls":
			return c.mcpTokensList(ctx, g, p, stdout, stderr)
		case "create":
			return c.mcpTokensCreate(ctx, g, p, stdout, stderr)
		case "revoke":
			return c.mcpTokensRevoke(ctx, g, p, stdout, stderr)
		default:
			return usageErr(stderr, "usage: mcp tokens <ls|create|revoke> [--session <id>] [--scope self|operator|admin] [--ttl <dur>] [--id <id>] [--yes]")
		}

	case "agents ls":
		return c.read(ctx, g, "/v1/agents", stdout, stderr)
	case "agents get":
		return c.getByFlag(ctx, g, p, "id", "/v1/agents/", "", stdout, stderr)
	case "agents catalog":
		return c.read(ctx, g, "/v1/agent-catalog", stdout, stderr)
	case "agents register":
		name, command := p.flags["name"], p.flags["command"]
		if name == "" || command == "" {
			return usageErr(stderr, "usage: agents register --name <n> --command <cmd> [--args <a>] [--cwd <dir>]")
		}
		argv := []string{command}
		if args := strings.TrimSpace(p.flags["args"]); args != "" {
			argv = append(argv, strings.Fields(args)...)
		}
		body := map[string]any{"name": name, "adapter": "custom", "argv": argv}
		copyOpt(body, p, "cwd", "cwd")
		return c.write(ctx, g, p, http.MethodPost, "/v1/agents", body, stdout, stderr)
	case "agents update":
		return c.writeBodyByFlag(ctx, g, p, "id", "/v1/agents/", http.MethodPatch, stdout, stderr)
	case "agents delete":
		return c.deleteByFlag(ctx, g, p, "id", "/v1/agents/", stdout, stderr)
	case "agents probe":
		return c.writeBodyByFlag(ctx, g, p, "id", "/v1/agents/", http.MethodPost, stdout, stderr, "probe")

	// --- triggers -------------------------------------------------------------
	case "triggers list":
		return c.read(ctx, g, "/v1/triggers", stdout, stderr)
	case "triggers get":
		return c.getByFlag(ctx, g, p, "id", "/v1/triggers/", "", stdout, stderr)
	case "triggers create":
		return c.writeBody(ctx, g, p, http.MethodPost, "/v1/triggers", stdout, stderr)
	case "triggers update":
		return c.writeBodyByFlag(ctx, g, p, "id", "/v1/triggers/", http.MethodPatch, stdout, stderr)
	case "triggers delete":
		return c.deleteByFlag(ctx, g, p, "id", "/v1/triggers/", stdout, stderr)
	case "triggers run":
		return c.postByFlag(ctx, g, p, "id", "/v1/triggers/", "/run", bodyOrNil(p), stdout, stderr)

	// --- webhooks (aliases: webhooks / webhook-endpoints) ---------------------
	case "webhooks list", "webhook-endpoints list":
		return c.read(ctx, g, "/v1/webhooks", stdout, stderr)
	case "webhooks get", "webhook-endpoints get":
		return c.getByFlag(ctx, g, p, "id", "/v1/webhooks/", "", stdout, stderr)
	case "webhooks create", "webhook-endpoints create":
		return c.writeBody(ctx, g, p, http.MethodPost, "/v1/webhooks", stdout, stderr)
	case "webhooks update", "webhook-endpoints update":
		return c.writeBodyByFlag(ctx, g, p, "id", "/v1/webhooks/", http.MethodPatch, stdout, stderr)
	case "webhooks delete", "webhook-endpoints delete":
		return c.deleteByFlag(ctx, g, p, "id", "/v1/webhooks/", stdout, stderr)
	case "webhook-deliveries list":
		return c.read(ctx, g, "/v1/webhook-deliveries", stdout, stderr)
	case "webhook-deliveries replay":
		return c.postByFlag(ctx, g, p, "id", "/v1/webhook-deliveries/", "/replay", nil, stdout, stderr)

	// --- senders / messages / suppressions ------------------------------------
	case "senders list":
		return c.read(ctx, g, "/v1/senders", stdout, stderr)
	case "senders get":
		return c.getByFlag(ctx, g, p, "id", "/v1/senders/", "", stdout, stderr)
	case "senders create":
		return c.writeBody(ctx, g, p, http.MethodPost, "/v1/senders", stdout, stderr)
	case "senders delete":
		return c.deleteByFlag(ctx, g, p, "id", "/v1/senders/", stdout, stderr)
	case "messages list":
		return c.read(ctx, g, "/v1/messages", stdout, stderr)
	case "messages get":
		return c.getByFlag(ctx, g, p, "id", "/v1/messages/", "", stdout, stderr)
	case "messages send":
		return c.writeBodyByFlag(ctx, g, p, "id", "/v1/senders/", http.MethodPost, stdout, stderr, "/messages")
	case "messages process":
		return c.postByFlag(ctx, g, p, "id", "/v1/messages/", "/process", nil, stdout, stderr)
	case "messages replay":
		return c.postByFlag(ctx, g, p, "id", "/v1/messages/", "/replay", nil, stdout, stderr)
	case "suppressions list":
		return c.read(ctx, g, "/v1/suppressions", stdout, stderr)
	case "suppressions add":
		return c.writeBody(ctx, g, p, http.MethodPost, "/v1/suppressions", stdout, stderr)

	// --- channels / bindings --------------------------------------------------
	case "channels list":
		return c.read(ctx, g, "/v1/channels", stdout, stderr)
	case "channels get":
		return c.getByFlag(ctx, g, p, "id", "/v1/channels/", "", stdout, stderr)
	case "channels create":
		return c.writeBody(ctx, g, p, http.MethodPost, "/v1/channels", stdout, stderr)
	case "channels delete":
		return c.deleteByFlag(ctx, g, p, "id", "/v1/channels/", stdout, stderr)
	case "channels start":
		return c.postByFlag(ctx, g, p, "id", "/v1/channels/", "/start", nil, stdout, stderr)
	case "channels stop":
		return c.postByFlag(ctx, g, p, "id", "/v1/channels/", "/stop", nil, stdout, stderr)
	case "bindings list":
		return c.read(ctx, g, "/v1/bindings", stdout, stderr)
	case "bindings create":
		return c.writeBody(ctx, g, p, http.MethodPost, "/v1/bindings", stdout, stderr)
	case "bindings delete":
		return c.deleteByFlag(ctx, g, p, "id", "/v1/bindings/", stdout, stderr)

	// --- plugins --------------------------------------------------------------
	case "plugins list":
		return c.read(ctx, g, "/v1/plugins", stdout, stderr)
	case "plugins get":
		return c.getByFlag(ctx, g, p, "id", "/v1/plugins/", "", stdout, stderr)
	case "plugins install":
		return c.writeBody(ctx, g, p, http.MethodPost, "/v1/plugins", stdout, stderr)
	case "plugins start":
		return c.postByFlag(ctx, g, p, "id", "/v1/plugins/", "/start", nil, stdout, stderr)
	case "plugins stop":
		return c.postByFlag(ctx, g, p, "id", "/v1/plugins/", "/stop", nil, stdout, stderr)
	case "plugins upgrade":
		return c.writeBodyByFlag(ctx, g, p, "id", "/v1/plugins/", http.MethodPost, stdout, stderr, "/upgrade")
	case "plugins health":
		return c.getByFlag(ctx, g, p, "id", "/v1/plugins/", "/health", stdout, stderr)

	// --- supervision / escalations / approvals --------------------------------
	case "supervision get":
		return c.getByFlag(ctx, g, p, "session", "/v1/sessions/", "/supervision", stdout, stderr)
	case "supervision set":
		return c.putByFlag(ctx, g, p, "session", "/v1/sessions/", "/supervision", stdout, stderr)
	case "escalations list":
		return c.read(ctx, g, "/v1/escalations", stdout, stderr)
	case "escalations reply":
		return c.writeBodyByFlag(ctx, g, p, "id", "/v1/escalations/", http.MethodPost, stdout, stderr, "/reply")
	case "approvals list":
		return c.read(ctx, g, "/v1/approvals", stdout, stderr)
	case "approvals request":
		return c.writeBody(ctx, g, p, http.MethodPost, "/v1/approvals", stdout, stderr)
	case "approvals get":
		return c.getByFlag(ctx, g, p, "id", "/v1/approvals/", "", stdout, stderr)
	case "approvals decide":
		return c.writeBodyByFlag(ctx, g, p, "id", "/v1/approvals/", http.MethodPost, stdout, stderr, "/decide")

	// --- usage / audit export -------------------------------------------------
	case "usage show":
		return c.usageShow(ctx, g, p, stdout, stderr)
	case "audit export":
		return c.auditExport(ctx, g, p, stdout, stderr)

	// --- shared GenUI semantic contract ----------------------------------------
	case "genui registry":
		return c.read(ctx, g, "/v1/genui/registry", stdout, stderr)
	case "genui templates":
		return c.read(ctx, g, "/v1/genui/templates", stdout, stderr)
	case "genui workbench":
		wb := p.flags["workbench"]
		if wb == "" {
			wb = "default"
		}
		return c.read(ctx, g, "/v1/genui/workbench?workbench="+url.QueryEscape(wb), stdout, stderr)
	case "genui publish":
		wb := p.flags["workbench"]
		if wb == "" {
			return usageErr(stderr, "usage: genui publish --workbench <name> --file <definition.json>")
		}
		return c.writeBody(ctx, g, p, http.MethodPut, "/v1/genui/workbench/"+esc(wb), stdout, stderr)
	case "genui export":
		wb := p.flags["workbench"]
		if wb == "" {
			return usageErr(stderr, "usage: genui export --workbench <name> [--output json] > template.json")
		}
		return c.read(ctx, g, "/v1/genui/workbench/"+esc(wb)+"/export", stdout, stderr)
	case "genui import":
		wb := p.flags["workbench"]
		if wb == "" {
			return usageErr(stderr, "usage: genui import --workbench <name> --file <template.json> [--base N]")
		}
		raw, err := loadBody(p)
		if err != nil || raw == nil {
			_, _ = io.WriteString(stderr, "usage: genui import --workbench <name> --file <template.json> [--base N]\n")
			return ExitUsage, nil
		}
		body := map[string]any{}
		if b := p.flags["base"]; b != "" {
			n, err := strconv.ParseInt(b, 10, 64)
			if err != nil || n < 0 {
				_, _ = io.WriteString(stderr, "--base must be a non-negative integer\n")
				return ExitUsage, nil
			}
			body["base"] = n
		} else {
			body["base"] = 0
		}
		if raw["format"] == "acp-genui-template" || raw["definition"] != nil {
			body["template"] = raw
		} else {
			body["definition"] = raw
		}
		return c.write(ctx, g, p, http.MethodPost, "/v1/genui/workbench/"+esc(wb)+"/import", body, stdout, stderr)
	case "genui rollback":
		wb := p.flags["workbench"]
		if wb == "" {
			return usageErr(stderr, "usage: genui rollback --workbench <name> --data '{\"to_revision\":N}'")
		}
		return c.writeBody(ctx, g, p, http.MethodPost, "/v1/genui/workbench/"+esc(wb)+"/rollback", stdout, stderr)
	case "genui query":
		if q := p.flags["query"]; q != "" {
			body := map[string]any{"query": q}
			if raw := p.flags["args"]; raw != "" {
				var args map[string]any
				if err := json.Unmarshal([]byte(raw), &args); err != nil {
					_, _ = io.WriteString(stderr, "--args must be a JSON object\n")
					return ExitUsage, nil
				}
				body["args"] = args
			}
			return c.write(ctx, g, p, http.MethodPost, "/v1/genui/query", body, stdout, stderr)
		}
		return c.writeBody(ctx, g, p, http.MethodPost, "/v1/genui/query", stdout, stderr)
	case "genui confirm":
		return c.writeBody(ctx, g, p, http.MethodPost, "/v1/genui/intents/confirm", stdout, stderr)
	case "genui act":
		return c.writeBody(ctx, g, p, http.MethodPost, "/v1/genui/intents", stdout, stderr)
	case "genui handoff":
		verb := ""
		if len(p.pos) > 2 {
			verb = p.pos[2]
		}
		switch verb {
		case "issue":
			return c.writeBody(ctx, g, p, http.MethodPost, "/v1/genui/handoff/tickets", stdout, stderr)
		case "redeem":
			id := p.flags["id"]
			if id == "" {
				return usageErr(stderr, "usage: genui handoff redeem --id <ticket> [--data '{\"host\":\"webui\"}']")
			}
			return c.write(ctx, g, p, http.MethodPost, "/v1/genui/handoff/tickets/"+esc(id)+"/redeem", bodyOrNil(p), stdout, stderr)
		case "revoke":
			id := p.flags["id"]
			if id == "" {
				return usageErr(stderr, "usage: genui handoff revoke --id <ticket>")
			}
			return c.write(ctx, g, p, http.MethodDelete, "/v1/genui/handoff/tickets/"+esc(id), nil, stdout, stderr)
		default:
			_, _ = io.WriteString(stderr, "usage: genui handoff <issue|redeem|revoke> [--id <ticket>] [--file <body.json>]\n")
			return ExitUsage, nil
		}
	case "genui epoch":
		return c.writeBody(ctx, g, p, http.MethodPost, "/v1/genui/epoch/switch", stdout, stderr)
	case "genui result":
		verb := ""
		if len(p.pos) > 2 {
			verb = p.pos[2]
		}
		switch verb {
		case "put":
			id := p.flags["id"]
			if id == "" {
				return usageErr(stderr, "usage: genui result put --id <call_id> --file <result.json>")
			}
			return c.writeBodyByFlag(ctx, g, p, "id", "/v1/genui/results/", http.MethodPut, stdout, stderr)
		case "get":
			return c.getByFlag(ctx, g, p, "id", "/v1/genui/results/", "", stdout, stderr)
		default:
			_, _ = io.WriteString(stderr, "usage: genui result <put|get> --id <call_id> [--file <result.json>]\n")
			return ExitUsage, nil
		}

	// --- local db maintenance (CLI6) ------------------------------------------
	case "db backup":
		return c.dbBackup(ctx, p, stdout, stderr)
	case "db check":
		return c.dbSimple(ctx, "check", c.maint.Check, stdout, stderr)
	case "db migrate":
		return c.dbSimple(ctx, "migrate", c.maint.Migrate, stdout, stderr)
	case "db vacuum":
		return c.dbSimple(ctx, "vacuum", c.maint.Vacuum, stdout, stderr)
	case "db shell":
		return c.dbShell(ctx, p, stdout, stderr)

	default:
		_, _ = io.WriteString(stderr, "unknown command: "+cmd+"\n")
		return ExitUsage, nil
	}
}

func min(a, b int) int {
	if a < b {
		return a
	}
	return b
}

func esc(s string) string { return url.PathEscape(s) }

func copyOpt(dst map[string]any, p *parsed, flag, field string) {
	if v := p.flags[flag]; v != "" {
		dst[field] = v
	}
}

// bodyOrNil loads a request body from --file/--data when present.
func bodyOrNil(p *parsed) map[string]any {
	b, err := loadBody(p)
	if err != nil {
		return nil
	}
	return b
}

// loadBody resolves a JSON object body from --file (path) or --data (inline).
func loadBody(p *parsed) (map[string]any, error) {
	var raw []byte
	if f := p.flags["file"]; f != "" {
		data, err := os.ReadFile(f)
		if err != nil {
			return nil, err
		}
		raw = data
	} else if d := p.flags["data"]; d != "" {
		raw = []byte(d)
	} else {
		return nil, nil
	}
	var body map[string]any
	if err := json.Unmarshal(raw, &body); err != nil {
		return nil, errUsage("body must be a JSON object: " + err.Error())
	}
	return body, nil
}

func (c *Runner) idempotencyKey(p *parsed) string {
	if k := p.flags["idempotency-key"]; k != "" {
		return k
	}
	return "idem_" + c.randHex()
}

// --- command helpers ---------------------------------------------------------

func (c *Runner) getByFlag(ctx context.Context, g globalOpts, p *parsed, flag, prefix, suffix string, stdout, stderr io.Writer) (ports.ExitCode, error) {
	id := p.flags[flag]
	if id == "" {
		return usageErr(stderr, "missing --"+flag)
	}
	return c.read(ctx, g, prefix+esc(id)+suffix, stdout, stderr)
}

func (c *Runner) deleteByFlag(ctx context.Context, g globalOpts, p *parsed, flag, prefix string, stdout, stderr io.Writer) (ports.ExitCode, error) {
	id := p.flags[flag]
	if id == "" {
		return usageErr(stderr, "missing --"+flag)
	}
	return c.write(ctx, g, p, http.MethodDelete, prefix+esc(id), nil, stdout, stderr)
}

func (c *Runner) postByFlag(ctx context.Context, g globalOpts, p *parsed, flag, prefix, suffix string, body map[string]any, stdout, stderr io.Writer) (ports.ExitCode, error) {
	id := p.flags[flag]
	if id == "" {
		return usageErr(stderr, "missing --"+flag)
	}
	return c.write(ctx, g, p, http.MethodPost, prefix+esc(id)+suffix, body, stdout, stderr)
}

func (c *Runner) putByFlag(ctx context.Context, g globalOpts, p *parsed, flag, prefix, suffix string, stdout, stderr io.Writer) (ports.ExitCode, error) {
	id := p.flags[flag]
	if id == "" {
		return usageErr(stderr, "missing --"+flag)
	}
	body, err := loadBody(p)
	if err != nil {
		_, _ = io.WriteString(stderr, err.Error()+"\n")
		return ExitUsage, nil
	}
	return c.write(ctx, g, p, http.MethodPut, prefix+esc(id)+suffix, body, stdout, stderr)
}

func (c *Runner) writeBody(ctx context.Context, g globalOpts, p *parsed, method, path string, stdout, stderr io.Writer) (ports.ExitCode, error) {
	body, err := loadBody(p)
	if err != nil {
		_, _ = io.WriteString(stderr, err.Error()+"\n")
		return ExitUsage, nil
	}
	return c.write(ctx, g, p, method, path, body, stdout, stderr)
}

// writeBodyByFlag builds path prefix+id+suffix from --<flag> and sends method
// with a --file/--data body.
func (c *Runner) writeBodyByFlag(ctx context.Context, g globalOpts, p *parsed, flag, prefix, method string, stdout, stderr io.Writer, suffix ...string) (ports.ExitCode, error) {
	id := p.flags[flag]
	if id == "" {
		return usageErr(stderr, "missing --"+flag)
	}
	body, err := loadBody(p)
	if err != nil {
		_, _ = io.WriteString(stderr, err.Error()+"\n")
		return ExitUsage, nil
	}
	tail := ""
	if len(suffix) > 0 {
		tail = suffix[0]
	}
	return c.write(ctx, g, p, method, prefix+esc(id)+tail, body, stdout, stderr)
}

func (c *Runner) read(ctx context.Context, g globalOpts, path string, stdout, stderr io.Writer) (ports.ExitCode, error) {
	return c.request(ctx, g, http.MethodGet, path, nil, "", stdout, stderr)
}

// usageShow maps usage flags onto GET /v1/usage. The server validates the
// group-by value; the CLI rejects an obviously bad one before any request.
func (c *Runner) usageShow(ctx context.Context, g globalOpts, p *parsed, stdout, stderr io.Writer) (ports.ExitCode, error) {
	if gb := p.flags["group-by"]; gb != "" && gb != "day" && gb != "session" && gb != "agent" {
		return usageErr(stderr, "usage: --group-by must be day|session|agent")
	}
	q := url.Values{}
	for flag, param := range map[string]string{
		"session": "session_id", "agent": "agent_id", "from": "from",
		"to": "to", "group-by": "group_by", "limit": "limit",
	} {
		if v := p.flags[flag]; v != "" {
			q.Set(param, v)
		}
	}
	path := "/v1/usage"
	if len(q) > 0 {
		path += "?" + q.Encode()
	}
	return c.read(ctx, g, path, stdout, stderr)
}

// auditExport pages GET /v1/audit and writes JSON or NDJSON. --all follows
// next_cursor; without it exactly one page is exported. --type filters the
// action field (audit rows have no separate type column).
func (c *Runner) auditExport(ctx context.Context, g globalOpts, p *parsed, stdout, stderr io.Writer) (ports.ExitCode, error) {
	format := p.flags["format"]
	if format == "" {
		format = "json"
	}
	if format != "json" && format != "ndjson" {
		return usageErr(stderr, "usage: --format must be json|ndjson")
	}
	all := p.flags["all"] == "true"
	base := url.Values{}
	for flag, param := range map[string]string{
		"from": "from", "to": "to", "limit": "limit",
		"actor": "actor", "resource": "resource",
	} {
		if v := p.flags[flag]; v != "" {
			base.Set(param, v)
		}
	}
	if v := p.flags["type"]; v != "" {
		base.Set("action", v)
	}
	token, err := c.resolveToken(g)
	if err != nil {
		_, _ = io.WriteString(stderr, err.Error()+"\n")
		return ExitAuth, nil
	}

	var rows []json.RawMessage
	cursor := ""
	for page := 0; page < 10000; page++ {
		q := cloneValues(base)
		if cursor != "" {
			q.Set("before", cursor)
		}
		path := "/v1/audit"
		if len(q) > 0 {
			path += "?" + q.Encode()
		}
		status, data, err := c.doWithRetry(ctx, token, g, http.MethodGet, path, nil, "")
		if err != nil {
			_, _ = io.WriteString(stderr, "request failed: "+err.Error()+"\n")
			return ExitNetwork, nil
		}
		if status != http.StatusOK {
			_, _ = stderr.Write(data)
			if len(data) > 0 && data[len(data)-1] != '\n' {
				_, _ = io.WriteString(stderr, "\n")
			}
			return exitForStatus(status), nil
		}
		var resp struct {
			Data []json.RawMessage `json:"data"`
			Next string            `json:"next_cursor"`
		}
		if err := json.Unmarshal(data, &resp); err != nil {
			_, _ = io.WriteString(stderr, "invalid audit response: "+err.Error()+"\n")
			return ExitError, nil
		}
		rows = append(rows, resp.Data...)
		if !all || resp.Next == "" || resp.Next == cursor {
			break
		}
		cursor = resp.Next
	}

	var buf bytes.Buffer
	if format == "ndjson" {
		for _, row := range rows {
			buf.Write(row)
			buf.WriteByte('\n')
		}
	} else {
		out, _ := json.Marshal(map[string]any{"data": rows})
		buf.Write(out)
		buf.WriteByte('\n')
	}
	outPath := p.flags["out"]
	if outPath != "" && outPath != "-" {
		if err := os.WriteFile(outPath, buf.Bytes(), 0o600); err != nil {
			_, _ = io.WriteString(stderr, "write "+outPath+": "+err.Error()+"\n")
			return ExitError, nil
		}
		_, _ = io.WriteString(stdout, "wrote "+strconv.Itoa(len(rows))+" rows to "+outPath+"\n")
		return ExitOK, nil
	}
	_, _ = stdout.Write(buf.Bytes())
	return ExitOK, nil
}

// configBundle sends one raw config document to the validate/apply endpoint.
// The bundle key is the file's basename and the value its raw UTF-8 text; the
// server adds the schema/reconciler semantics. --via-api is accepted for
// compatibility but has no local counterpart: this CLI is a thin client, so
// validation is always performed by the server.
func (c *Runner) configBundle(ctx context.Context, g globalOpts, p *parsed, path, usage string, apply bool, stdout, stderr io.Writer) (ports.ExitCode, error) {
	file := p.flags["file"]
	if file == "" && len(p.pos) > 2 {
		file = p.pos[2]
	}
	if file == "" {
		return usageErr(stderr, usage)
	}
	mode := p.flags["mode"]
	if mode != "" && mode != "merge" && mode != "replace" {
		return usageErr(stderr, "usage: --mode must be merge|replace")
	}
	read := c.readFile
	if read == nil {
		read = os.ReadFile
	}
	data, err := read(file)
	if err != nil {
		return usageErr(stderr, "read config file "+file+": "+err.Error())
	}
	body := map[string]any{"files": map[string]string{filepath.Base(file): string(data)}}
	if mode != "" {
		body["mode"] = mode
	}
	if apply {
		body["dry_run"] = p.flags["dry-run"] == "true"
	}
	return c.write(ctx, g, p, http.MethodPost, path, body, stdout, stderr)
}

// configResolve settles one preserved file/API conflict. The CLI maps the
// operator-friendly --take file|api to the API's take_file|take_api; it is a
// thin POST and never chooses a side without an explicit key.
func (c *Runner) configResolve(ctx context.Context, g globalOpts, p *parsed, stdout, stderr io.Writer) (ports.ExitCode, error) {
	key := p.flags["key"]
	if key == "" && len(p.pos) > 2 {
		key = p.pos[2]
	}
	take := p.flags["take"]
	strategy := ""
	switch take {
	case "file":
		strategy = "take_file"
	case "api":
		strategy = "take_api"
	default:
		return usageErr(stderr, "usage: config resolve --key <k> --take file|api [--yes]")
	}
	if key == "" {
		return usageErr(stderr, "usage: config resolve --key <k> --take file|api [--yes]")
	}
	return c.write(ctx, g, p, http.MethodPost, "/v1/config/resolve", map[string]any{"key": key, "strategy": strategy}, stdout, stderr)
}

// configRollback rewinds the live file config to a recorded generation. The
// server owns history selection, validation and projection; this is a thin
// POST. Without --to the server chooses the previous committed generation.
func (c *Runner) configRollback(ctx context.Context, g globalOpts, p *parsed, stdout, stderr io.Writer) (ports.ExitCode, error) {
	body := map[string]any{}
	if raw := p.flags["to"]; raw != "" {
		generation, err := strconv.ParseUint(raw, 10, 64)
		if err != nil || generation == 0 {
			return usageErr(stderr, "usage: config rollback [--to <generation>] [--yes]")
		}
		body["to_generation"] = generation
	}
	return c.write(ctx, g, p, http.MethodPost, "/v1/config/rollback", body, stdout, stderr)
}

// mcpTokensList reads GET /v1/mcp-tokens. The endpoint has no session filter,
// so --session filters the returned rows client-side without inventing a
// server query.
func (c *Runner) mcpTokensList(ctx context.Context, g globalOpts, p *parsed, stdout, stderr io.Writer) (ports.ExitCode, error) {
	want := p.flags["session"]
	if want == "" {
		return c.read(ctx, g, "/v1/mcp-tokens", stdout, stderr)
	}
	token, err := c.resolveToken(g)
	if err != nil {
		_, _ = io.WriteString(stderr, err.Error()+"\n")
		return ExitAuth, nil
	}
	status, data, err := c.doWithRetry(ctx, token, g, http.MethodGet, "/v1/mcp-tokens", nil, "")
	if err != nil {
		_, _ = io.WriteString(stderr, "request failed: "+err.Error()+"\n")
		return ExitNetwork, nil
	}
	if status < http.StatusOK || status >= http.StatusMultipleChoices {
		_, _ = stderr.Write(data)
		if len(data) > 0 && data[len(data)-1] != '\n' {
			_, _ = io.WriteString(stderr, "\n")
		}
		return exitForStatus(status), nil
	}
	var resp struct {
		Data []json.RawMessage `json:"data"`
	}
	if err := json.Unmarshal(data, &resp); err != nil {
		_, _ = io.WriteString(stderr, "invalid mcp tokens response: "+err.Error()+"\n")
		return ExitError, nil
	}
	filtered := make([]json.RawMessage, 0, len(resp.Data))
	for _, raw := range resp.Data {
		var row struct {
			SessionID string `json:"session_id"`
		}
		if json.Unmarshal(raw, &row) == nil && row.SessionID == want {
			filtered = append(filtered, raw)
		}
	}
	out, _ := json.Marshal(map[string]any{"data": filtered})
	c.render(g, out, stdout)
	return ExitOK, nil
}

// mcpTokensCreate mints a session-bound dynamic MCP token. The plaintext token
// appears only in the create response; it is never put in argv, an error, or a
// log line by this CLI.
func (c *Runner) mcpTokensCreate(ctx context.Context, g globalOpts, p *parsed, stdout, stderr io.Writer) (ports.ExitCode, error) {
	sid := p.flags["session"]
	if sid == "" {
		return usageErr(stderr, "usage: mcp tokens create --session <id> [--scope self|operator|admin] [--ttl <dur>]")
	}
	scope := p.flags["scope"]
	if scope != "" && scope != "self" && scope != "operator" && scope != "admin" {
		return usageErr(stderr, "usage: --scope must be self|operator|admin")
	}
	body := map[string]any{"session_id": sid}
	if scope != "" {
		body["scope"] = scope
	}
	if ttl := p.flags["ttl"]; ttl != "" {
		d, err := time.ParseDuration(ttl)
		if err != nil || d <= 0 {
			return usageErr(stderr, "usage: --ttl must be a positive duration (for example 24h)")
		}
		body["expires_at"] = time.Now().Add(d).UTC().Format(time.RFC3339)
	}
	return c.write(ctx, g, p, http.MethodPost, "/v1/mcp-tokens", body, stdout, stderr)
}

// mcpTokensRevoke deletes one token. A 2xx (including 204 No Content) is
// success; the server's problem JSON is forwarded to stderr otherwise.
func (c *Runner) mcpTokensRevoke(ctx context.Context, g globalOpts, p *parsed, stdout, stderr io.Writer) (ports.ExitCode, error) {
	id := p.flags["id"]
	if id == "" && len(p.pos) > 3 {
		id = p.pos[3]
	}
	if id == "" {
		return usageErr(stderr, "usage: mcp tokens revoke <id> [--yes]")
	}
	return c.write(ctx, g, p, http.MethodDelete, "/v1/mcp-tokens/"+esc(id), nil, stdout, stderr)
}

func cloneValues(v url.Values) url.Values {
	out := url.Values{}
	for k, vs := range v {
		out[k] = append([]string(nil), vs...)
	}
	return out
}

func (c *Runner) write(ctx context.Context, g globalOpts, p *parsed, method, path string, body map[string]any, stdout, stderr io.Writer) (ports.ExitCode, error) {
	return c.request(ctx, g, method, path, body, c.idempotencyKey(p), stdout, stderr)
}

func usageErr(stderr io.Writer, msg string) (ports.ExitCode, error) {
	_, _ = io.WriteString(stderr, msg+"\n")
	return ExitUsage, nil
}

// request performs one API call and renders its response.
func (c *Runner) request(ctx context.Context, g globalOpts, method, path string, body map[string]any, idem string, stdout, stderr io.Writer) (ports.ExitCode, error) {
	token, err := c.resolveToken(g)
	if err != nil {
		_, _ = io.WriteString(stderr, err.Error()+"\n")
		return ExitAuth, nil
	}
	var payload []byte
	if body != nil {
		payload, _ = json.Marshal(body)
	}

	status, data, err := c.doWithRetry(ctx, token, g, method, path, payload, idem)
	if err != nil {
		_, _ = io.WriteString(stderr, "request failed: "+err.Error()+"\n")
		return ExitNetwork, nil
	}
	code := exitForStatus(status)
	if code == ExitOK {
		c.render(g, data, stdout)
		return ExitOK, nil
	}
	_, _ = stderr.Write(data)
	if len(data) > 0 && data[len(data)-1] != '\n' {
		_, _ = io.WriteString(stderr, "\n")
	}
	return code, nil
}

// render writes a body honoring --output: "json" pretty-prints, anything else
// writes through unchanged (CLI2).
func (c *Runner) render(g globalOpts, data []byte, stdout io.Writer) {
	if g.output == "json" {
		var v any
		if json.Unmarshal(data, &v) == nil {
			if pretty, err := json.MarshalIndent(v, "", "  "); err == nil {
				data = pretty
			}
		}
	}
	_, _ = stdout.Write(data)
	if len(data) > 0 && data[len(data)-1] != '\n' {
		_, _ = io.WriteString(stdout, "\n")
	}
}

// doWithRetry retries transport errors and 5xx responses a bounded number of
// times, always with the SAME idempotency key, so a retried write cannot
// double-apply (CLI4).
func (c *Runner) doWithRetry(ctx context.Context, token string, g globalOpts, method, path string, payload []byte, idem string) (int, []byte, error) {
	const attempts = 3
	var lastErr error
	var lastStatus int
	var lastData []byte
	for attempt := 0; attempt < attempts; attempt++ {
		status, data, err := c.do(ctx, token, g, method, path, payload, idem)
		if err == nil && status < http.StatusInternalServerError {
			return status, data, nil
		}
		lastStatus, lastData, lastErr = status, data, err
		if attempt == attempts-1 || ctx.Err() != nil {
			break
		}
	}
	if lastErr != nil {
		return 0, nil, lastErr
	}
	return lastStatus, lastData, nil
}

func (c *Runner) do(ctx context.Context, token string, g globalOpts, method, path string, payload []byte, idem string) (int, []byte, error) {
	var rdr io.Reader
	if payload != nil {
		rdr = bytes.NewReader(payload)
	}
	req, err := http.NewRequestWithContext(ctx, method, g.apiURL+path, rdr)
	if err != nil {
		return 0, nil, err
	}
	c.setCommonHeaders(req, token, g)
	if payload != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	if idem != "" {
		req.Header.Set("Idempotency-Key", idem)
	}
	resp, err := c.http.Do(req)
	if err != nil {
		return 0, nil, err
	}
	defer resp.Body.Close()
	data, err := io.ReadAll(io.LimitReader(resp.Body, maxRespBytes))
	if err != nil {
		return 0, nil, err
	}
	return resp.StatusCode, data, nil
}

// setCommonHeaders applies auth and the global --env/--workspace scope (CLI2).
// The server re-checks these against the token's scope; the CLI never widens.
func (c *Runner) setCommonHeaders(req *http.Request, token string, g globalOpts) {
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("Accept", "application/json")
	if g.env != "" {
		req.Header.Set("X-Environment-Id", g.env)
	}
	if g.workspace != "" {
		req.Header.Set("X-Workspace-Id", g.workspace)
	}
}

func exitForStatus(status int) ports.ExitCode {
	switch {
	case status >= 200 && status < 300:
		return ExitOK
	case status == http.StatusBadRequest, status == http.StatusUnprocessableEntity:
		// Server-side filter/validation errors are usage errors for scripts.
		return ExitUsage
	case status == http.StatusUnauthorized, status == http.StatusForbidden:
		return ExitAuth
	case status == http.StatusNotFound:
		return ExitNotFound
	case status == http.StatusConflict, status == http.StatusPreconditionFailed:
		return ExitConflict
	case status == http.StatusTooManyRequests:
		return ExitRateLimited
	default:
		return ExitError
	}
}

// --- --follow SSE ------------------------------------------------------------

var errResync = errors.New("cursor too old; resubscribe from snapshot")

// stream consumes Server-Sent Events. With follow it reconnects on disconnect
// using the last seen id as the resume cursor, so no event is replayed or lost
// (CLI5). Without follow it stops after limit events or when the stream ends.
func (c *Runner) stream(ctx context.Context, g globalOpts, path string, follow bool, limit int, startCursor string, stdout, stderr io.Writer) (ports.ExitCode, error) {
	token, err := c.resolveToken(g)
	if err != nil {
		_, _ = io.WriteString(stderr, err.Error()+"\n")
		return ExitAuth, nil
	}
	cursor := startCursor
	remaining := limit
	for {
		if ctx.Err() != nil {
			return ExitOK, nil
		}
		n, last, status, err := c.streamOnce(ctx, token, g, path, cursor, remaining, stdout, stderr)
		if last != "" && last != "0" {
			cursor = last
		}
		if remaining > 0 {
			remaining -= n
			if remaining <= 0 {
				return ExitOK, nil
			}
		}
		if status != 0 && status != http.StatusOK {
			return exitForStatus(status), nil
		}
		if err != nil {
			if ctx.Err() != nil {
				return ExitOK, nil
			}
			if errors.Is(err, errResync) {
				return ExitError, nil
			}
			if !follow {
				_, _ = io.WriteString(stderr, "stream ended: "+err.Error()+"\n")
				return ExitNetwork, nil
			}
		} else if !follow {
			return ExitOK, nil
		}
		// Reconnect with the advanced cursor. A short guard prevents a hot loop
		// when the server closes immediately.
		if c.backoff != nil {
			c.backoff(100 * time.Millisecond)
		}
	}
}

// streamOnce reads one SSE connection. It returns the number of events
// rendered, the last seen id, the HTTP status and a read error (nil on clean
// EOF). A resync frame is surfaced as errResync.
func (c *Runner) streamOnce(ctx context.Context, token string, g globalOpts, path, cursor string, remaining int, stdout, stderr io.Writer) (int, string, int, error) {
	u := g.apiURL + path
	if cursor != "" && cursor != "0" {
		q := url.Values{}
		q.Set("last_event_id", cursor)
		u += "?" + q.Encode()
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
	if err != nil {
		return 0, cursor, 0, err
	}
	c.setCommonHeaders(req, token, g)
	req.Header.Set("Accept", "text/event-stream")
	if cursor != "" && cursor != "0" {
		req.Header.Set("Last-Event-ID", cursor)
	}

	// Streaming must not inherit the 30s request timeout.
	resp, err := (&http.Client{}).Do(req)
	if err != nil {
		return 0, cursor, 0, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		data, _ := io.ReadAll(io.LimitReader(resp.Body, maxRespBytes))
		if len(data) > 0 {
			_, _ = stderr.Write(data)
		}
		return 0, cursor, resp.StatusCode, nil
	}

	sc := bufio.NewScanner(resp.Body)
	sc.Buffer(make([]byte, 0, 64*1024), 1<<20)

	// last is the committed resume cursor: it only advances after an event has
	// actually been rendered. pending holds the id of the event currently being
	// assembled; committing it before the blank-line dispatch would skip an event
	// that is interrupted between its data and its terminating blank line (CLI5).
	last := cursor
	pending := cursor
	delivered := 0
	eventName := ""
	var dataLines []string
	for sc.Scan() {
		line := sc.Text()
		switch {
		case strings.HasPrefix(line, "id: "):
			pending = strings.TrimSpace(line[len("id: "):])
		case strings.HasPrefix(line, "event: "):
			eventName = strings.TrimSpace(line[len("event: "):])
		case strings.HasPrefix(line, "data: "):
			dataLines = append(dataLines, line[len("data: "):])
		case line == "":
			if len(dataLines) == 0 {
				eventName = ""
				continue
			}
			payload := strings.Join(dataLines, "\n")
			dataLines = nil
			if eventName == "resync" {
				_, _ = io.WriteString(stderr, "resync: "+payload+"\n")
				return delivered, last, http.StatusOK, errResync
			}
			c.render(g, []byte(payload), stdout)
			delivered++
			last = pending // commit only after the event is dispatched
			eventName = ""
			if remaining > 0 && delivered >= remaining {
				return delivered, last, http.StatusOK, nil
			}
		default:
			// comment/keepalive line (": ...") — ignore
		}
	}
	if err := sc.Err(); err != nil {
		return delivered, last, http.StatusOK, err
	}
	return delivered, last, http.StatusOK, nil
}

// --- local db maintenance (CLI6) ---------------------------------------------

func (c *Runner) dbBackup(ctx context.Context, p *parsed, stdout, stderr io.Writer) (ports.ExitCode, error) {
	dst := p.flags["to"]
	if dst == "" {
		return usageErr(stderr, "usage: db backup --to <path>")
	}
	if c.maint.Backup == nil {
		_, _ = io.WriteString(stderr, "db maintenance is not configured on this build\n")
		return ExitUsage, nil
	}
	if err := c.maint.Backup(ctx, dst); err != nil {
		_, _ = io.WriteString(stderr, "db backup failed: "+err.Error()+"\n")
		return ExitError, nil
	}
	_, _ = io.WriteString(stdout, "backup written to "+dst+"\n")
	return ExitOK, nil
}

func (c *Runner) dbSimple(ctx context.Context, verb string, fn func(context.Context) error, stdout, stderr io.Writer) (ports.ExitCode, error) {
	if fn == nil {
		_, _ = io.WriteString(stderr, "db maintenance is not configured on this build\n")
		return ExitUsage, nil
	}
	if err := fn(ctx); err != nil {
		_, _ = io.WriteString(stderr, "db "+verb+" failed: "+err.Error()+"\n")
		return ExitError, nil
	}
	_, _ = io.WriteString(stdout, "db "+verb+": ok\n")
	return ExitOK, nil
}

// maxShellSQLBytes bounds the statement read from stdin so `db shell` cannot
// be used to buffer an unbounded document in memory.
const maxShellSQLBytes = 64 << 10

// dbShell is the local read-only SQL shell (CLI6). --read-only is mandatory:
// without it the command is a usage error before any database is opened. SQL
// arrives on stdin, is bounded, and must be one SELECT/PRAGMA/EXPLAIN; output
// is deterministic columnar JSON.
func (c *Runner) dbShell(ctx context.Context, p *parsed, stdout, stderr io.Writer) (ports.ExitCode, error) {
	const usage = "usage: db shell --read-only (SQL on stdin: one SELECT, PRAGMA or EXPLAIN statement)"
	if p.flags["read-only"] != "true" {
		return usageErr(stderr, usage)
	}
	if c.maint.ShellReadOnly == nil {
		_, _ = io.WriteString(stderr, "db maintenance is not configured on this build\n")
		return ExitUsage, nil
	}
	if c.stdin == nil {
		return usageErr(stderr, usage+": SQL must be provided on stdin")
	}
	data, err := io.ReadAll(io.LimitReader(c.stdin, maxShellSQLBytes+1))
	if err != nil {
		_, _ = io.WriteString(stderr, "db shell: read stdin: "+err.Error()+"\n")
		return ExitError, nil
	}
	if len(data) > maxShellSQLBytes {
		return usageErr(stderr, "db shell: SQL on stdin exceeds 65536 bytes")
	}
	sqlText := strings.TrimSpace(string(data))
	if sqlText == "" {
		return usageErr(stderr, "db shell: SQL on stdin is empty")
	}
	if err := validateShellSQL(sqlText); err != nil {
		return usageErr(stderr, "db shell: "+err.Error())
	}
	res, err := c.maint.ShellReadOnly(ctx, sqlText)
	if err != nil {
		_, _ = io.WriteString(stderr, "db shell failed: "+err.Error()+"\n")
		return ExitError, nil
	}
	out, err := json.Marshal(res)
	if err != nil {
		_, _ = io.WriteString(stderr, "db shell: encode result: "+err.Error()+"\n")
		return ExitError, nil
	}
	_, _ = stdout.Write(out)
	_, _ = io.WriteString(stdout, "\n")
	return ExitOK, nil
}

var errShellSQL = errors.New("expected exactly one read-only SELECT, PRAGMA or EXPLAIN statement")

// validateShellSQL mirrors the storage-layer check so obvious misuse exits 2
// without opening the database. The db package repeats it as the boundary.
func validateShellSQL(query string) error {
	stmt := strings.TrimSpace(query)
	for {
		if strings.HasPrefix(stmt, "--") {
			nl := strings.IndexByte(stmt, '\n')
			if nl < 0 {
				return errShellSQL
			}
			stmt = strings.TrimSpace(stmt[nl+1:])
			continue
		}
		if strings.HasPrefix(stmt, "/*") {
			end := strings.Index(stmt[2:], "*/")
			if end < 0 {
				return errShellSQL
			}
			stmt = strings.TrimSpace(stmt[2+end+2:])
			continue
		}
		break
	}
	if stmt == "" {
		return errShellSQL
	}
	trimmed := strings.TrimRight(stmt, " 	\r\n")
	if strings.HasSuffix(trimmed, ";") {
		trimmed = strings.TrimRight(trimmed[:len(trimmed)-1], " 	\r\n")
	}
	if shellStatementSeparator(trimmed) {
		return errShellSQL
	}
	switch shellFirstKeyword(trimmed) {
	case "SELECT", "EXPLAIN":
		return nil
	case "PRAGMA":
		if strings.Contains(trimmed, "=") {
			return errors.New("PRAGMA assignments are not allowed in the read-only shell")
		}
		return nil
	default:
		return errShellSQL
	}
}

// shellFirstKeyword returns the first alphabetic token, skipping leading
// punctuation such as an opening parenthesis.
func shellFirstKeyword(s string) string {
	i := 0
	for i < len(s) && !shellAlpha(s[i]) {
		i++
	}
	j := i
	for j < len(s) && shellAlpha(s[j]) {
		j++
	}
	return strings.ToUpper(s[i:j])
}

func shellAlpha(c byte) bool {
	return c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z'
}

// shellStatementSeparator reports whether a ; appears outside quoted text and
// comments. Unterminated quotes/comments are treated as unsafe.
func shellStatementSeparator(s string) bool {
	var quote byte
	for i := 0; i < len(s); i++ {
		c := s[i]
		if quote != 0 {
			if c == quote {
				if i+1 < len(s) && s[i+1] == quote {
					i++
					continue
				}
				quote = 0
			}
			continue
		}
		switch c {
		case '\'', '"', '`':
			quote = c
		case '[':
			quote = ']'
		case '-':
			if i+1 < len(s) && s[i+1] == '-' {
				for i < len(s) && s[i] != '\n' {
					i++
				}
			}
		case '/':
			if i+1 < len(s) && s[i+1] == '*' {
				end := strings.Index(s[i+2:], "*/")
				if end < 0 {
					return true
				}
				i += end + 3
			}
		case ';':
			return true
		}
	}
	return quote != 0
}
