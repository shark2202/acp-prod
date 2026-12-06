// Package agent implements the ACP AgentAdapter port
// (detailed-design/agent-adapter.md).
//
// It builds argv/env for an agent process (never through a shell), performs the
// `initialize` capability negotiation with a clientCapabilities object that
// deliberately omits fs/*, terminal/* and auth, and selects session/resume →
// session/load → session_not_resumable without ever silently creating a new
// session.
package agent

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"sort"
	"strconv"
	"strings"

	"acpprod/internal/ports"
)

// SupportedProtocolVersions are the ACP protocol versions this client speaks.
// v1 is the stable baseline; v2 is an opt-in Preview.
var SupportedProtocolVersions = []int{1, 2}

// DefaultProtocolVersion is requested when no per-connection version is
// configured. Production stays on the stable ACP v1 unless an operator
// explicitly opts into v2.
const DefaultProtocolVersion = 1

// ValidateProtocolVersion rejects versions this client cannot speak. Startup
// calls it so a typo or an unknown future version fails closed instead of
// silently negotiating something else.
func ValidateProtocolVersion(v int) error {
	if supportedVersion(v) {
		return nil
	}
	return &ports.Error{
		Code:    "agent_protocol_unsupported",
		Message: fmt.Sprintf("ACP protocol version %d is not supported (supported: 1, 2)", v),
	}
}

// AuthResolver injects credential-derived environment for an AgentSpec. The
// SecretResolver module provides the real implementation; here the adapter only
// asks for already-resolved KEY=VALUE pairs and never puts them in argv/logs.
type AuthResolver interface {
	ResolveEnv(ctx context.Context, spec ports.AgentSpec) ([]string, error)
}

// Adapter is one registry entry bound to a single Key().
type Adapter struct {
	key      string
	template []string
	auth     AuthResolver
	envSet   map[string]string
	envAllow []string
	// protocolVersion is the ACP protocolVersion requested in initialize for
	// this connection. Zero means DefaultProtocolVersion.
	protocolVersion int
}

var _ ports.AgentAdapter = (*Adapter)(nil)

// NewAdapter builds an adapter for key with the given argv template.
func NewAdapter(key string, template []string) *Adapter {
	return &Adapter{key: key, template: template, protocolVersion: DefaultProtocolVersion}
}

// WithProtocolVersion selects the ACP protocolVersion this adapter requests on
// initialize. Callers that accept operator input must validate first with
// ValidateProtocolVersion; Negotiate also rejects an unsupported value rather
// than sending it on the wire.
func (a *Adapter) WithProtocolVersion(v int) *Adapter {
	a.protocolVersion = v
	return a
}

// WithAuthResolver sets the credential-to-env resolver.
func (a *Adapter) WithAuthResolver(r AuthResolver) *Adapter {
	a.auth = r
	return a
}

// WithEnv sets static KEY=VALUE pairs passed to every child process. Explicit
// values win over inherited ones and survive EnvBlock: they are administrator
// configuration, not inherited environment. This is how an agent that needs a
// fixed switch (e.g. OPCTEAM_CODE_USE_OPCTEAM=1) is launched without widening
// the inherited allowlist.
func (a *Adapter) WithEnv(vars map[string]string) *Adapter {
	if len(vars) == 0 {
		return a
	}
	if a.envSet == nil {
		a.envSet = make(map[string]string, len(vars))
	}
	for k, v := range vars {
		a.envSet[k] = v
	}
	return a
}

// Key identifies the adapter template.
func (a *Adapter) Key() string { return a.key }

// Registry maps builtin adapter keys to argv templates. Being "builtin" only
// means the name/template exists; it does not imply the binary is installed.
type Registry struct {
	templates map[string][]string
}

// Builtins returns the standard adapter templates.
func Builtins() map[string][]string {
	return map[string][]string{
		"claude-acp": {"claude-code-acp"},
		"codex-acp":  {"codex-acp"},
		"gemini":     {"gemini-acp"},
		"opencode":   {"opencode", "acp"},
		"hermes":     {"hermes-acp"},
		"pi-acp":     {"pi-acp"},
	}
}

// CatalogEntry is one builtin adapter template and whether its executable is
// resolvable on this host. Availability is a command-path check, not an ACP
// handshake.
type CatalogEntry struct {
	Key          string
	Argv         []string
	Available    bool
	ResolvedPath string
}

// Catalog lists the builtin adapter templates with local availability.
func Catalog() []CatalogEntry {
	templates := Builtins()
	keys := make([]string, 0, len(templates))
	for k := range templates {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	out := make([]CatalogEntry, 0, len(keys))
	for _, k := range keys {
		argv := append([]string(nil), templates[k]...)
		e := CatalogEntry{Key: k, Argv: argv}
		if len(argv) > 0 {
			if path, err := exec.LookPath(argv[0]); err == nil {
				e.Available, e.ResolvedPath = true, path
			}
		}
		out = append(out, e)
	}
	return out
}

// NewRegistry builds a registry with the builtin templates.
func NewRegistry() *Registry {
	return &Registry{templates: Builtins()}
}

// For returns the adapter for key, or agent_not_found.
func (r *Registry) For(key string) (*Adapter, error) {
	tmpl, ok := r.templates[key]
	if !ok {
		return nil, errAgentNotFound(key)
	}
	return NewAdapter(key, append([]string(nil), tmpl...)), nil
}

// Command resolves argv and validates it. It never invokes a shell: the result
// is passed straight to exec.Command(argv[0], argv[1:]...), so shell
// metacharacters inside arguments are inert data.
func (a *Adapter) Command(spec ports.AgentSpec) ([]string, error) {
	if spec.Adapter != "" && spec.Adapter != a.key {
		return nil, errAgentNotFound(spec.Adapter)
	}
	argv := a.template
	if len(spec.Argv) > 0 {
		argv = spec.Argv // explicit administrator override
	}
	if err := validateArgv(argv); err != nil {
		return nil, err
	}
	return append([]string(nil), argv...), nil
}

func validateArgv(argv []string) error {
	if len(argv) == 0 || argv[0] == "" {
		return errCode("agent_unavailable", "adapter argv is empty")
	}
	for _, arg := range argv {
		if strings.IndexByte(arg, 0) >= 0 || strings.ContainsAny(arg, "\r\n") {
			return errCode("agent_unavailable", "argv contains control characters")
		}
	}
	return nil
}

// baseEnv is the minimal inherited environment. Everything else is opt-in via
// AgentSpec.EnvAllow.
var baseEnv = map[string]bool{
	"PATH": true, "HOME": true, "TMPDIR": true, "TMP": true, "TEMP": true,
	"LANG": true, "LC_ALL": true, "LC_CTYPE": true, "USER": true, "LOGNAME": true,
	"SHELL": true, "TERM": true,
}

// WithEnvAllow adds adapter-level allow patterns to the inherited environment,
// on top of the per-spec AgentSpec.EnvAllow. Operators use it to pass a real
// agent's credential variables (e.g. OPCTEAM_API_KEY) from the parent process
// without copying secrets into a second configuration value.
func (a *Adapter) WithEnvAllow(patterns ...string) *Adapter {
	a.envAllow = append(a.envAllow, patterns...)
	return a
}

// Environment builds the child process environment: base whitelist, plus
// EnvAllow matches, minus EnvBlock matches (prefix `PREFIX_*` supported), plus
// explicit administrator-set values, plus any credential env from the
// AuthResolver.
func (a *Adapter) Environment(ctx context.Context, spec ports.AgentSpec) ([]string, error) {
	env := make(map[string]string)
	for _, kv := range os.Environ() {
		k, v, ok := strings.Cut(kv, "=")
		if !ok {
			continue
		}
		if baseEnv[k] || matchAny(spec.EnvAllow, k) || matchAny(a.envAllow, k) {
			env[k] = v
		}
	}
	for _, pat := range spec.EnvBlock {
		for k := range env {
			if matchEnvPattern(pat, k) {
				delete(env, k)
			}
		}
	}
	// Administrator-set values are explicit configuration: they win over inherited
	// values and are not subject to EnvBlock (which only filters inheritance).
	for k, v := range a.envSet {
		env[k] = v
	}
	if a.auth != nil && spec.AuthRef != "" {
		extra, err := a.auth.ResolveEnv(ctx, spec)
		if err != nil {
			return nil, err
		}
		for _, kv := range extra {
			k, v, ok := strings.Cut(kv, "=")
			if !ok {
				continue
			}
			env[k] = v
		}
	}
	keys := make([]string, 0, len(env))
	for k := range env {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	out := make([]string, 0, len(keys))
	for _, k := range keys {
		out = append(out, k+"="+env[k])
	}
	return out, nil
}

func matchAny(patterns []string, key string) bool {
	for _, p := range patterns {
		if matchEnvPattern(p, key) {
			return true
		}
	}
	return false
}

func matchEnvPattern(pattern, key string) bool {
	if strings.HasSuffix(pattern, "*") {
		return strings.HasPrefix(key, strings.TrimSuffix(pattern, "*"))
	}
	return pattern == key
}

type initResult struct {
	ProtocolVersion   int `json:"protocolVersion"`
	AgentCapabilities struct {
		LoadSession   bool `json:"loadSession"`
		ResumeSession bool `json:"resumeSession"`
		MCP           bool `json:"mcp"`
		ConfigOptions bool `json:"configOptions"`
		Elicitation   bool `json:"elicitation"`
	} `json:"agentCapabilities"`
}

// Negotiate performs `initialize`. clientCapabilities is an empty object so the
// wire request provably lacks fs.*, terminal and auth.terminal (FR-S9). The
// request carries this connection's selected protocolVersion; the agent's reply
// must select the exact same version (an agent may not downgrade or upgrade a
// connection behind the runtime's back).
func (a *Adapter) Negotiate(ctx context.Context, conn ports.ACPConn) (ports.AgentCapabilities, error) {
	requested := a.protocolVersion
	if requested == 0 {
		requested = DefaultProtocolVersion
	}
	if err := ValidateProtocolVersion(requested); err != nil {
		return ports.AgentCapabilities{}, err
	}
	params := map[string]any{
		"protocolVersion":    requested,
		"clientCapabilities": map[string]any{},
	}
	var res json.RawMessage
	if err := conn.Call(ctx, "initialize", params, &res); err != nil {
		return ports.AgentCapabilities{}, errCodeWrap("agent_handshake_failed", 502, "initialize", err)
	}
	var parsed initResult
	if len(res) > 0 {
		if err := json.Unmarshal(res, &parsed); err != nil {
			return ports.AgentCapabilities{}, errCodeWrap("agent_handshake_failed", 502, "initialize result", err)
		}
	}
	if parsed.ProtocolVersion != requested {
		return ports.AgentCapabilities{}, &ports.Error{
			Code:       "agent_protocol_mismatch",
			HTTPStatus: 502,
			Message: fmt.Sprintf("agent selected protocol version %d; requested %d",
				parsed.ProtocolVersion, requested),
		}
	}
	var raw map[string]any
	_ = json.Unmarshal(res, &raw)
	return ports.AgentCapabilities{
		ProtocolVersion: strconv.Itoa(parsed.ProtocolVersion),
		Resume:          parsed.AgentCapabilities.ResumeSession,
		LoadSession:     parsed.AgentCapabilities.LoadSession,
		MCP:             parsed.AgentCapabilities.MCP,
		ConfigOptions:   parsed.AgentCapabilities.ConfigOptions,
		Elicitation:     parsed.AgentCapabilities.Elicitation,
		Raw:             raw,
	}, nil
}

func supportedVersion(v int) bool {
	for _, sv := range SupportedProtocolVersions {
		if sv == v {
			return true
		}
	}
	return false
}

// Resume prefers session/resume; when the agent reports it as unsupported it
// falls back to session/load (v1). If neither is available it returns
// session_not_resumable — it never creates a new session.
func (a *Adapter) Resume(ctx context.Context, conn ports.ACPConn, acpSessionID string, cwd string, from uint64) error {
	params := map[string]any{"sessionId": acpSessionID}
	if cwd != "" {
		params["cwd"] = cwd
	}
	if from > 0 {
		params["replayFrom"] = from
	}
	err := conn.Call(ctx, "session/resume", params, nil)
	if err == nil {
		return nil
	}
	if isMethodNotFound(err) {
		if loadErr := a.Load(ctx, conn, acpSessionID, cwd); loadErr == nil {
			return nil
		} else if isMethodNotFound(loadErr) {
			return errCode("session_not_resumable", "agent supports neither session/resume nor session/load")
		} else {
			return loadErr
		}
	}
	return errCodeWrap("session_not_resumable", 409, "session/resume", err)
}

// Load requests session/load directly.
func (a *Adapter) Load(ctx context.Context, conn ports.ACPConn, acpSessionID string, cwd string) error {
	params := map[string]any{"sessionId": acpSessionID}
	if cwd != "" {
		params["cwd"] = cwd
	}
	err := conn.Call(ctx, "session/load", params, nil)
	if err == nil {
		return nil
	}
	if isMethodNotFound(err) {
		return errCode("session_not_resumable", "agent does not support session/load")
	}
	return errCodeWrap("session_not_resumable", 409, "session/load", err)
}

// mcpServerList normalizes the injected set to a JSON array. A nil slice would
// marshal as null; agents expect the ACP mcpServers array even when it is empty.
func mcpServerList(servers []map[string]any) []any {
	out := make([]any, 0, len(servers))
	for _, srv := range servers {
		out = append(out, srv)
	}
	return out
}

// ResumeWithMCP prefers session/resume with the supplied mcpServers and falls
// back to session/load with the same set. It never falls back to a resume/load
// request without servers: a missing method or rejected field is a typed
// session_not_resumable error, so a session that must carry acp_prod cannot be
// silently resumed without it.
func (a *Adapter) ResumeWithMCP(ctx context.Context, conn ports.ACPConn, acpSessionID string, cwd string, from uint64, servers []map[string]any) error {
	params := map[string]any{"sessionId": acpSessionID, "mcpServers": mcpServerList(servers)}
	if cwd != "" {
		params["cwd"] = cwd
	}
	if from > 0 {
		params["replayFrom"] = from
	}
	err := conn.Call(ctx, "session/resume", params, nil)
	if err == nil {
		return nil
	}
	if isMethodNotFound(err) {
		if loadErr := a.loadWithMCP(ctx, conn, acpSessionID, cwd, servers); loadErr == nil {
			return nil
		} else if isMethodNotFound(loadErr) {
			return errCode("session_not_resumable", "agent supports neither session/resume nor session/load with mcpServers")
		} else {
			return errCodeWrap("session_not_resumable", 409, "session/load", loadErr)
		}
	}
	return errCodeWrap("session_not_resumable", 409, "session/resume", err)
}

// LoadWithMCP requests session/load with the supplied mcpServers set.
func (a *Adapter) LoadWithMCP(ctx context.Context, conn ports.ACPConn, acpSessionID string, cwd string, servers []map[string]any) error {
	err := a.loadWithMCP(ctx, conn, acpSessionID, cwd, servers)
	if err == nil {
		return nil
	}
	if isMethodNotFound(err) {
		return errCode("session_not_resumable", "agent does not support session/load")
	}
	return errCodeWrap("session_not_resumable", 409, "session/load", err)
}

func (a *Adapter) loadWithMCP(ctx context.Context, conn ports.ACPConn, acpSessionID string, cwd string, servers []map[string]any) error {
	params := map[string]any{
		"sessionId":  acpSessionID,
		"mcpServers": mcpServerList(servers),
	}
	if cwd != "" {
		params["cwd"] = cwd
	}
	return conn.Call(ctx, "session/load", params, nil)
}

var _ ports.MCPResumeAdapter = (*Adapter)(nil)

// methodNotFounder is satisfied by the supervisor's JSON-RPC error type; using
// a structural interface keeps this module free of any cross-module import.
type methodNotFounder interface{ IsMethodNotFound() bool }

func isMethodNotFound(err error) bool {
	var mn methodNotFounder
	if errors.As(err, &mn) {
		return mn.IsMethodNotFound()
	}
	// Tolerate transports that surface the JSON-RPC text without a typed error.
	return strings.Contains(strings.ToLower(err.Error()), "method not found")
}

func errCode(code, msg string) *ports.Error {
	return &ports.Error{Code: code, Message: msg}
}

func errCodeWrap(code string, status int, what string, cause error) *ports.Error {
	return &ports.Error{Code: code, HTTPStatus: status, Message: what + ": " + cause.Error()}
}

func errAgentNotFound(key string) *ports.Error {
	return &ports.Error{Code: "agent_not_found", HTTPStatus: 404, Message: "unknown adapter " + key}
}
