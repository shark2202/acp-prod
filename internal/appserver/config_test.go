package appserver

import (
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
