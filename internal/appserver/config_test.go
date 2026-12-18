package appserver

import (
	"strings"
	"testing"
	"time"
)

func envMap(values map[string]string) func(string) string {
	return func(key string) string { return values[key] }
}

func TestParseConfigDefaultsAndFlags(t *testing.T) {
	cfg, err := ParseConfig([]string{"--listen", "127.0.0.1:0", "--config-watch=false", "--config-debounce", "1s"}, envMap(nil))
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Listen != "127.0.0.1:0" {
		t.Fatalf("listen=%q", cfg.Listen)
	}
	if cfg.ConfigWatch {
		t.Fatal("explicit --config-watch=false was not honored")
	}
	if cfg.ConfigDebounce != time.Second {
		t.Fatalf("debounce=%s", cfg.ConfigDebounce)
	}
	if cfg.MCPAPIURL != "http://127.0.0.1:0" {
		t.Fatalf("mcp api url=%q", cfg.MCPAPIURL)
	}
	if len(cfg.Scopes) != 1 || cfg.Scopes[0] != "admin:*" {
		t.Fatalf("scopes=%v", cfg.Scopes)
	}
}

func TestParseConfigEmptyMCPCommandDisablesInjection(t *testing.T) {
	cfg, err := ParseConfig([]string{"--mcp-command="}, envMap(nil))
	if err != nil {
		t.Fatal(err)
	}
	if cfg.MCPCommand != "" {
		t.Fatalf("mcp command=%q want empty", cfg.MCPCommand)
	}
	if cfg.MCPAPIURL != "" {
		t.Fatalf("mcp api url=%q want empty when MCP injection is disabled", cfg.MCPAPIURL)
	}
}

func TestParseConfigScopesEnv(t *testing.T) {
	cfg, err := ParseConfig([]string{"--listen", "127.0.0.1:0"}, envMap(map[string]string{
		"ACP_PROD_API_SCOPES": "plugins:write, channels:write ",
	}))
	if err != nil {
		t.Fatal(err)
	}
	if len(cfg.Scopes) != 2 || cfg.Scopes[0] != "plugins:write" || cfg.Scopes[1] != "channels:write" {
		t.Fatalf("scopes=%v", cfg.Scopes)
	}
}

func TestParseConfigEnvPrecedence(t *testing.T) {
	cfg, err := ParseConfig(nil, envMap(map[string]string{
		"ACP_PROD_LISTEN":                 "127.0.0.1:9999",
		"ACP_PROD_TOKEN":                  "secret",
		"ACP_PROD_AGENT_KEY":              "fake",
		"ACP_PROD_AGENT_ENV_JSON":         `{"FOO":"bar"}`,
		"ACP_PROD_AGENT_ENV_ALLOW":        "PATH, HOME ,",
		"ACP_PROD_RATE_LIMIT":             "42",
		"ACP_PROD_WORKSPACE_MAX_SESSIONS": "7",
		"ACP_PROD_CONFIG_DEBOUNCE":        "250ms",
	}))
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Listen != "127.0.0.1:9999" || cfg.Token != "secret" || cfg.AgentKey != "fake" {
		t.Fatalf("unexpected config: %+v", cfg)
	}
	if cfg.AgentEnv["FOO"] != "bar" {
		t.Fatalf("agent env=%v", cfg.AgentEnv)
	}
	if len(cfg.AgentAllow) != 2 || cfg.AgentAllow[0] != "PATH" || cfg.AgentAllow[1] != "HOME" {
		t.Fatalf("agent allow=%v", cfg.AgentAllow)
	}
	if cfg.RateLimit != 42 || cfg.MaxSessions != 7 {
		t.Fatalf("limits: rate=%d sessions=%d", cfg.RateLimit, cfg.MaxSessions)
	}
	if cfg.ConfigDebounce != 250*time.Millisecond {
		t.Fatalf("debounce=%s", cfg.ConfigDebounce)
	}
}

func TestParseConfigEventSubBuffer(t *testing.T) {
	cfg, err := ParseConfig(nil, envMap(nil))
	if err != nil {
		t.Fatalf("default: %v", err)
	}
	if cfg.EventSubBuffer != 1024 {
		t.Fatalf("default event sub buffer=%d, want 1024", cfg.EventSubBuffer)
	}

	cfg, err = ParseConfig(nil, envMap(map[string]string{"ACP_PROD_EVENT_SUB_BUFFER": "4"}))
	if err != nil {
		t.Fatalf("env: %v", err)
	}
	if cfg.EventSubBuffer != 4 {
		t.Fatalf("env event sub buffer=%d, want 4", cfg.EventSubBuffer)
	}

	cfg, err = ParseConfig(
		[]string{"--event-sub-buffer", "8"},
		envMap(map[string]string{"ACP_PROD_EVENT_SUB_BUFFER": "16"}),
	)
	if err != nil {
		t.Fatalf("flag: %v", err)
	}
	if cfg.EventSubBuffer != 8 {
		t.Fatalf("flag event sub buffer=%d, want 8 (flag outranks env)", cfg.EventSubBuffer)
	}

	for _, raw := range []string{"0", "-1", "3", "65537", "not-an-int"} {
		if _, err := ParseConfig(nil, envMap(map[string]string{"ACP_PROD_EVENT_SUB_BUFFER": raw})); err == nil {
			t.Fatalf("ACP_PROD_EVENT_SUB_BUFFER=%q accepted, want fail closed", raw)
		}
	}
	if _, err := ParseConfig([]string{"--event-sub-buffer", "0"}, envMap(nil)); err == nil {
		t.Fatal("--event-sub-buffer 0 accepted, want fail closed")
	}
}

func TestParseConfigSenderEmailAddr(t *testing.T) {
	cfg, err := ParseConfig(nil, envMap(map[string]string{
		"ACP_PROD_SENDER_EMAIL_ADDR":    " 127.0.0.1:2525 ",
		"ACP_PROD_ACP_PROTOCOL_VERSION": "2",
	}))
	if err != nil {
		t.Fatal(err)
	}
	if cfg.SenderEmailAddr != "127.0.0.1:2525" {
		t.Fatalf("sender email addr=%q", cfg.SenderEmailAddr)
	}
	if cfg.ACPProtocolVersion != 2 {
		t.Fatalf("acp protocol version=%d", cfg.ACPProtocolVersion)
	}

	cfg, err = ParseConfig([]string{"--sender-email-addr", "mail.example.com:587"}, envMap(nil))
	if err != nil {
		t.Fatal(err)
	}
	if cfg.SenderEmailAddr != "mail.example.com:587" {
		t.Fatalf("flag sender email addr=%q", cfg.SenderEmailAddr)
	}
}

func TestParseConfigSupervisionCallbackURL(t *testing.T) {
	cfg, err := ParseConfig(nil, envMap(map[string]string{
		"ACP_PROD_SUPERVISION_CALLBACK_URL": "  https://callback.example.test/acp  ",
	}))
	if err != nil {
		t.Fatal(err)
	}
	if cfg.SupervisionCallbackURL != "https://callback.example.test/acp" {
		t.Fatalf("env callback url=%q", cfg.SupervisionCallbackURL)
	}

	cfg, err = ParseConfig(
		[]string{"--supervision-callback-url", " https://flag.example.test/hook "},
		envMap(map[string]string{"ACP_PROD_SUPERVISION_CALLBACK_URL": "https://env.example.test/ignored"}),
	)
	if err != nil {
		t.Fatal(err)
	}
	if cfg.SupervisionCallbackURL != "https://flag.example.test/hook" {
		t.Fatalf("flag callback url=%q", cfg.SupervisionCallbackURL)
	}

	cfg, err = ParseConfig(nil, envMap(nil))
	if err != nil {
		t.Fatal(err)
	}
	if cfg.SupervisionCallbackURL != "" {
		t.Fatalf("default callback url=%q want empty (disables callback)", cfg.SupervisionCallbackURL)
	}
}

func TestParseConfigRejectsInvalidAgentEnv(t *testing.T) {
	_, err := ParseConfig(nil, envMap(map[string]string{"ACP_PROD_AGENT_ENV_JSON": `["not","an","object"]`}))
	if err == nil {
		t.Fatal("expected invalid agent env error")
	}
}

func TestParseConfigRejectsUnexpectedArgs(t *testing.T) {
	if _, err := ParseConfig([]string{"extra"}, envMap(nil)); err == nil {
		t.Fatal("expected unexpected argument error")
	}
}

// TestParseConfigProductionGuard pins FR-ENV5: production is opt-in and every
// production requirement fails startup closed, while the dev defaults stay
// untouched.
func TestParseConfigProductionGuard(t *testing.T) {
	const strongToken = "0123456789abcdef0123456789abcdef"

	prodEnv := func(overrides map[string]string) map[string]string {
		env := map[string]string{
			"ACP_PROD_ENV":                    "prod",
			"ACP_PROD_TOKEN":                  strongToken,
			"ACP_PROD_WORKSPACE":              "prod-ws",
			"ACP_PROD_WORKSPACE_MAX_SESSIONS": "8",
			"ACP_PROD_WORKSPACE_DAILY_TURNS":  "200",
		}
		for k, v := range overrides {
			if v == "" {
				delete(env, k)
				continue
			}
			env[k] = v
		}
		return env
	}
	// A token that names production but omits the environment: production must
	// not be inferred from the built-in "dev" default.
	impliedProd := func() map[string]string {
		env := prodEnv(nil)
		delete(env, "ACP_PROD_ENV")
		env["ACP_PROD_IS_PRODUCTION"] = "1"
		return env
	}

	cases := []struct {
		name       string
		env        map[string]string
		wantErr    []string
		wantProd   bool
		wantPolicy string
	}{
		{
			name:     "valid production",
			env:      prodEnv(nil),
			wantProd: true, wantPolicy: "deny-all",
		},
		{
			name:    "production without token",
			env:     prodEnv(map[string]string{"ACP_PROD_TOKEN": ""}),
			wantErr: []string{"ACP_PROD_TOKEN"},
		},
		{
			name:    "production short token",
			env:     prodEnv(map[string]string{"ACP_PROD_TOKEN": strongToken[:31]}),
			wantErr: []string{"ACP_PROD_TOKEN"},
		},
		{
			name:    "production placeholder token",
			env:     prodEnv(map[string]string{"ACP_PROD_TOKEN": "acceptance-token"}),
			wantErr: []string{"ACP_PROD_TOKEN"},
		},
		{
			name:    "production default workspace",
			env:     prodEnv(map[string]string{"ACP_PROD_WORKSPACE": ""}),
			wantErr: []string{"ACP_PROD_WORKSPACE"},
		},
		{
			name:    "production missing quotas",
			env:     prodEnv(map[string]string{"ACP_PROD_WORKSPACE_MAX_SESSIONS": "", "ACP_PROD_WORKSPACE_DAILY_TURNS": ""}),
			wantErr: []string{"ACP_PROD_WORKSPACE_MAX_SESSIONS", "ACP_PROD_WORKSPACE_DAILY_TURNS"},
		},
		{
			name:    "production zero daily turns",
			env:     prodEnv(map[string]string{"ACP_PROD_WORKSPACE_DAILY_TURNS": "0"}),
			wantErr: []string{"ACP_PROD_WORKSPACE_MAX_SESSIONS", "ACP_PROD_WORKSPACE_DAILY_TURNS"},
		},
		{
			name:    "production rejects seed dev",
			env:     prodEnv(map[string]string{"ACP_PROD_SEED_DEV": "1"}),
			wantErr: []string{"ACP_PROD_SEED_DEV"},
		},
		{
			name:    "production rejects allow dev seed",
			env:     prodEnv(map[string]string{"ACP_PROD_ALLOW_DEV_SEED": "1"}),
			wantErr: []string{"ACP_PROD_ALLOW_DEV_SEED"},
		},
		{
			name:    "production implied without ACP_PROD_ENV",
			env:     impliedProd(),
			wantErr: []string{"ACP_PROD_ENV"},
		},
		{
			name:    "production rejects unknown policy",
			env:     prodEnv(map[string]string{"ACP_PROD_DEFAULT_PERMISSION_POLICY": "deny-some"}),
			wantErr: []string{"ACP_PROD_DEFAULT_PERMISSION_POLICY"},
		},
		{
			name:       "production explicit approve-all",
			env:        prodEnv(map[string]string{"ACP_PROD_DEFAULT_PERMISSION_POLICY": "approve-all"}),
			wantProd:   true,
			wantPolicy: "approve-all",
		},
		{
			name:       "production env is case insensitive",
			env:        prodEnv(map[string]string{"ACP_PROD_ENV": " PROD "}),
			wantProd:   true,
			wantPolicy: "deny-all",
		},
		{
			name:       "dev defaults",
			env:        nil,
			wantPolicy: "approve-reads",
		},
		{
			name:       "dev ignores the seed flag",
			env:        map[string]string{"ACP_PROD_SEED_DEV": "1"},
			wantPolicy: "approve-reads",
		},
		{
			name:       "dev accepts an explicit policy",
			env:        map[string]string{"ACP_PROD_DEFAULT_PERMISSION_POLICY": "deny-all"},
			wantPolicy: "deny-all",
		},
		{
			name:    "dev rejects an unknown policy",
			env:     map[string]string{"ACP_PROD_DEFAULT_PERMISSION_POLICY": "deny-some"},
			wantErr: []string{"ACP_PROD_DEFAULT_PERMISSION_POLICY"},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			cfg, err := ParseConfig(nil, envMap(tc.env))
			if len(tc.wantErr) > 0 {
				if err == nil {
					t.Fatalf("ParseConfig() = %+v, want error naming %v", cfg, tc.wantErr)
				}
				for _, want := range tc.wantErr {
					if !strings.Contains(err.Error(), want) {
						t.Fatalf("error %q does not name %s", err, want)
					}
				}
				return
			}
			if err != nil {
				t.Fatalf("ParseConfig(): %v", err)
			}
			if cfg.IsProduction != tc.wantProd {
				t.Fatalf("IsProduction=%v want %v", cfg.IsProduction, tc.wantProd)
			}
			if cfg.DefaultPermissionPolicy != tc.wantPolicy {
				t.Fatalf("DefaultPermissionPolicy=%q want %q", cfg.DefaultPermissionPolicy, tc.wantPolicy)
			}
		})
	}
}

// TestRuntimeConfigRegistersBuiltinLocalChannel proves the headless server
// wires the builtin local channel only outside production: it has no connector
// trust boundary and must not be an arbitrary turn-injection path in prod.
func TestRuntimeConfigRegistersBuiltinLocalChannel(t *testing.T) {
	dev, err := ParseConfig(nil, envMap(nil))
	if err != nil {
		t.Fatal(err)
	}
	factory := runtimeConfig(dev).ChannelModules["local"]
	if factory == nil {
		t.Fatalf("dev runtimeConfig missing local channel module")
	}
	man := factory().Manifest()
	if man.Key != "local" || man.Kind != "channel" || man.Integration != "builtin" {
		t.Fatalf("local manifest=%+v", man)
	}

	prod, err := ParseConfig(nil, envMap(map[string]string{
		"ACP_PROD_ENV":                    "prod",
		"ACP_PROD_TOKEN":                  "0123456789abcdef0123456789abcdef",
		"ACP_PROD_WORKSPACE":              "prod-ws",
		"ACP_PROD_WORKSPACE_MAX_SESSIONS": "1",
		"ACP_PROD_WORKSPACE_DAILY_TURNS":  "1",
	}))
	if err != nil {
		t.Fatalf("prod config: %v", err)
	}
	prodRC := runtimeConfig(prod)
	if _, ok := prodRC.ChannelModules["local"]; ok {
		t.Fatalf("production registered builtin local channel: %v", prodRC.ChannelModules)
	}
	if len(prodRC.ChannelModules) != 0 {
		t.Fatalf("production ChannelModules=%v want empty", prodRC.ChannelModules)
	}
}

// TestRuntimeConfigCarriesProductionPolicy proves the composition root forwards
// the guarded default into supervisor.Options instead of dropping it.
func TestRuntimeConfigCarriesProductionPolicy(t *testing.T) {
	prod, err := ParseConfig(nil, envMap(map[string]string{
		"ACP_PROD_ENV":                    "prod",
		"ACP_PROD_TOKEN":                  "0123456789abcdef0123456789abcdef",
		"ACP_PROD_WORKSPACE":              "prod-ws",
		"ACP_PROD_WORKSPACE_MAX_SESSIONS": "1",
		"ACP_PROD_WORKSPACE_DAILY_TURNS":  "1",
	}))
	if err != nil {
		t.Fatal(err)
	}
	if got := runtimeConfig(prod).Supervisor.DefaultPermissionPolicy; got != "deny-all" {
		t.Fatalf("prod runtime supervisor default=%q want deny-all", got)
	}

	dev, err := ParseConfig(nil, envMap(nil))
	if err != nil {
		t.Fatal(err)
	}
	if got := runtimeConfig(dev).Supervisor.DefaultPermissionPolicy; got != "approve-reads" {
		t.Fatalf("dev runtime supervisor default=%q want approve-reads", got)
	}
}

func TestParseExtraKeys(t *testing.T) {
	keys, err := parseExtraKeys(`[{"token":"tok-b","workspace_id":"ws_b","environment_id":"prod","scopes":["sessions:read","genui:read"]}]`)
	if err != nil {
		t.Fatalf("parse: %v", err)
	}
	if len(keys) != 1 || keys[0].Token != "tok-b" || keys[0].WorkspaceID != "ws_b" || len(keys[0].Scopes) != 2 {
		t.Fatalf("unexpected keys: %+v", keys)
	}
	if _, err := parseExtraKeys(`[{"token":"","workspace_id":"ws_b","environment_id":"prod"}]`); err == nil {
		t.Fatal("missing token must fail")
	}
	if _, err := parseExtraKeys(`not json`); err == nil {
		t.Fatal("invalid JSON must fail")
	}
}
