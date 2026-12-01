package pluginhost

import (
	"strings"
	"testing"

	"acpprod/internal/ports"
)

// TestD6_PluginEnvDefaultsClosed is the regression for a fail-open allowlist: a
// plugin that omits env_allow must inherit only the minimal base environment,
// never the server's unrelated (possibly secret-bearing) variables.
func TestD6_PluginEnvDefaultsClosed(t *testing.T) {
	t.Setenv("ACP_PLUGIN_SECRET_TOKEN", "leak")
	t.Setenv("PATH", "/usr/bin:/bin")

	env := filteredEnv(ports.PluginSpec{Key: "p"}) // no Config, no env_allow
	joined := strings.Join(env, "\n")
	if strings.Contains(joined, "ACP_PLUGIN_SECRET_TOKEN=") {
		t.Fatalf("plugin env inherited an undeclared secret: %v", env)
	}
	if !strings.Contains(joined, "PATH=/usr/bin:/bin") {
		t.Fatalf("plugin env missing the base PATH: %v", env)
	}
}

// TestD6_PluginEnvExplicitAllowlist proves an explicit list still passes the
// named variables and nothing else.
func TestD6_PluginEnvExplicitAllowlist(t *testing.T) {
	t.Setenv("ACP_PLUGIN_ALLOWED", "ok")
	t.Setenv("ACP_PLUGIN_SECRET_TOKEN", "leak")

	env := filteredEnv(ports.PluginSpec{
		Key:    "p",
		Config: map[string]any{"env_allow": []any{"ACP_PLUGIN_ALLOWED"}},
	})
	joined := strings.Join(env, "\n")
	if !strings.Contains(joined, "ACP_PLUGIN_ALLOWED=ok") {
		t.Fatalf("allow-listed var missing: %v", env)
	}
	if strings.Contains(joined, "ACP_PLUGIN_SECRET_TOKEN=") {
		t.Fatalf("non-allow-listed secret present: %v", env)
	}
}
