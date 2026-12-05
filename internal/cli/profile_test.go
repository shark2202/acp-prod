package cli

import (
	"bytes"
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
)

type profileCall struct {
	path      string
	auth      string
	env       string
	workspace string
}

func recordingServer(t *testing.T) (*httptest.Server, func() []profileCall) {
	t.Helper()
	var mu sync.Mutex
	var calls []profileCall
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		calls = append(calls, profileCall{
			path:      r.URL.Path,
			auth:      r.Header.Get("Authorization"),
			env:       r.Header.Get("X-Environment-Id"),
			workspace: r.Header.Get("X-Workspace-Id"),
		})
		mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"data":[]}`))
	}))
	t.Cleanup(srv.Close)
	return srv, func() []profileCall {
		mu.Lock()
		defer mu.Unlock()
		return append([]profileCall(nil), calls...)
	}
}

// writeProfileConfig writes the profile file and its relative token file. The
// token file is deliberately 0600; the config itself carries no token value.
func writeProfileConfig(t *testing.T, dir, name, apiURL, envName, workspace string) (cfgPath, tokenPath string) {
	t.Helper()
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatalf("mkdir config dir: %v", err)
	}
	tokenPath = filepath.Join(dir, "dev.token")
	if err := os.WriteFile(tokenPath, []byte("profile-token-value\n"), 0o600); err != nil {
		t.Fatalf("write token: %v", err)
	}
	cfgPath = filepath.Join(dir, "config.json")
	cfg := `{"profiles":{"` + name + `":{"api_url":"` + apiURL + `","env":"` + envName +
		`","workspace":"` + workspace + `","token_file":"dev.token"}}}`
	if err := os.WriteFile(cfgPath, []byte(cfg), 0o600); err != nil {
		t.Fatalf("write config: %v", err)
	}
	return cfgPath, tokenPath
}

func TestProfileSelectionUsesProfileAPIEnvWorkspaceAndTokenFile(t *testing.T) {
	dir := t.TempDir()
	srv, calls := recordingServer(t)
	cfgPath, _ := writeProfileConfig(t, dir, "dev", srv.URL, "dev", "ws-from-profile")

	r := New("", "")
	r.getenv = func(key string) string {
		if key == "ACP_PROD_CONFIG" {
			return cfgPath
		}
		return ""
	}
	r.WithProfiles()

	code, out, errOut := runCLI(r, "triggers", "list", "--profile", "dev")
	if code != ExitOK {
		t.Fatalf("exit=%d stderr=%s", code, errOut)
	}
	got := calls()
	if len(got) != 1 {
		t.Fatalf("requests=%d want 1", len(got))
	}
	if got[0].path != "/v1/triggers" {
		t.Fatalf("path=%q", got[0].path)
	}
	if got[0].auth != "Bearer profile-token-value" {
		t.Fatalf("profile token_file not used: auth=%q", got[0].auth)
	}
	if got[0].env != "dev" || got[0].workspace != "ws-from-profile" {
		t.Fatalf("profile scope not applied: env=%q workspace=%q", got[0].env, got[0].workspace)
	}
	if strings.Contains(out, "profile-token-value") || strings.Contains(errOut, "profile-token-value") {
		t.Fatal("token leaked into CLI output")
	}
}

func TestProfilePrecedenceFlagThenEnvOverProfile(t *testing.T) {
	dir := t.TempDir()
	srvProfile, profileCalls := recordingServer(t)
	srvFlag, flagCalls := recordingServer(t)
	srvEnv, envCalls := recordingServer(t)
	cfgPath, _ := writeProfileConfig(t, dir, "dev", srvProfile.URL, "dev", "ws-profile")

	r := New("", "")
	r.getenv = func(key string) string {
		if key == "ACP_PROD_CONFIG" {
			return cfgPath
		}
		return ""
	}
	r.WithProfiles()

	// Explicit flags outrank the profile for every field.
	code, _, errOut := runCLI(r, "triggers", "list", "--profile", "dev",
		"--api", srvFlag.URL, "--env", "uat", "--workspace", "ws-flag")
	if code != ExitOK {
		t.Fatalf("flag override exit=%d stderr=%s", code, errOut)
	}
	got := flagCalls()
	if len(got) != 1 || got[0].env != "uat" || got[0].workspace != "ws-flag" {
		t.Fatalf("flag override not applied: %#v", got)
	}
	if got[0].auth != "Bearer profile-token-value" {
		t.Fatalf("flag override lost the profile token: %q", got[0].auth)
	}

	// Environment outranks the profile when no flag is set.
	r.getenv = func(key string) string {
		switch key {
		case "ACP_PROD_CONFIG":
			return cfgPath
		case "ACP_PROD_API_URL":
			return srvEnv.URL
		case "ACP_PROD_ENV":
			return "test"
		case "ACP_PROD_WORKSPACE":
			return "ws-env"
		case "ACP_PROD_PROFILE":
			return "dev"
		}
		return ""
	}
	code, _, errOut = runCLI(r, "triggers", "list")
	if code != ExitOK {
		t.Fatalf("env override exit=%d stderr=%s", code, errOut)
	}
	got = envCalls()
	if len(got) != 1 || got[0].env != "test" || got[0].workspace != "ws-env" {
		t.Fatalf("env override not applied: %#v", got)
	}
	if len(profileCalls()) != 0 {
		t.Fatalf("profile API URL was used despite ACP_PROD_API_URL: %#v", profileCalls())
	}

	// ACP_PROD_TOKEN outranks the profile token_file; --token-stdin outranks
	// ACP_PROD_TOKEN.
	r.getenv = func(key string) string {
		switch key {
		case "ACP_PROD_CONFIG":
			return cfgPath
		case "ACP_PROD_TOKEN":
			return "env-token-value"
		}
		return ""
	}
	code, _, errOut = runCLI(r, "triggers", "list", "--profile", "dev")
	if code != ExitOK {
		t.Fatalf("env token exit=%d stderr=%s", code, errOut)
	}
	got = profileCalls()
	if last := got[len(got)-1]; last.auth != "Bearer env-token-value" {
		t.Fatalf("ACP_PROD_TOKEN not used: %q", last.auth)
	}

	r.stdin = strings.NewReader("stdin-token-value\n")
	var outBuf, errBuf bytes.Buffer
	code, _ = r.Run(context.Background(), []string{"triggers", "list", "--profile", "dev", "--token-stdin"},
		strings.NewReader("stdin-token-value\n"), &outBuf, &errBuf)
	if code != ExitOK {
		t.Fatalf("token-stdin exit=%d stderr=%s", code, errBuf.String())
	}
	got = profileCalls()
	if last := got[len(got)-1]; last.auth != "Bearer stdin-token-value" {
		t.Fatalf("--token-stdin not used: %q", last.auth)
	}
}

func TestProfileTokenFilePermissionsAndConfigErrors(t *testing.T) {
	dir := t.TempDir()
	srv, calls := recordingServer(t)
	cfgPath, tokenPath := writeProfileConfig(t, dir, "dev", srv.URL, "dev", "ws-dev")

	r := New("", "")
	r.getenv = func(key string) string {
		if key == "ACP_PROD_CONFIG" {
			return cfgPath
		}
		return ""
	}
	r.WithProfiles()

	// A group/other-readable token file is refused before any request.
	if err := os.Chmod(tokenPath, 0o644); err != nil {
		t.Fatalf("chmod: %v", err)
	}
	code, out, errOut := runCLI(r, "triggers", "list", "--profile", "dev")
	if code != ExitAuth {
		t.Fatalf("loose token file exit=%d want %d (stderr=%s)", code, ExitAuth, errOut)
	}
	if !strings.Contains(errOut, "chmod 600") {
		t.Fatalf("expected chmod guidance, got %q", errOut)
	}
	if len(calls()) != 0 {
		t.Fatalf("loose token file still issued %d request(s)", len(calls()))
	}
	if strings.Contains(out, "profile-token-value") || strings.Contains(errOut, "profile-token-value") {
		t.Fatal("token leaked when the token file was rejected")
	}

	// Missing profile is a stable usage error and never reaches the network.
	if err := os.Chmod(tokenPath, 0o600); err != nil {
		t.Fatalf("chmod: %v", err)
	}
	code, out, errOut = runCLI(r, "triggers", "list", "--profile", "missing")
	if code != ExitUsage {
		t.Fatalf("missing profile exit=%d want %d", code, ExitUsage)
	}
	if !strings.Contains(errOut, `profile "missing" not found in `+cfgPath) {
		t.Fatalf("missing profile stderr=%q", errOut)
	}
	if len(calls()) != 0 || strings.Contains(out, "profile-token-value") || strings.Contains(errOut, "profile-token-value") {
		t.Fatalf("missing profile leaked or called the API: calls=%d out=%q err=%q", len(calls()), out, errOut)
	}

	// A profile file that stores a token value is rejected: only token_file is
	// an accepted credential reference.
	leakCfg := filepath.Join(dir, "leaky.json")
	if err := os.WriteFile(leakCfg,
		[]byte(`{"profiles":{"dev":{"api_url":"`+srv.URL+`","token":"inline-secret-value"}}}`), 0o600); err != nil {
		t.Fatalf("write leaky config: %v", err)
	}
	code, out, errOut = runCLI(r, "triggers", "list", "--config", leakCfg, "--profile", "dev")
	if code != ExitUsage {
		t.Fatalf("inline token exit=%d want %d (stderr=%s)", code, ExitUsage, errOut)
	}
	if !strings.Contains(errOut, "token_file") {
		t.Fatalf("inline token stderr=%q", errOut)
	}
	if strings.Contains(out, "inline-secret-value") || strings.Contains(errOut, "inline-secret-value") {
		t.Fatal("inline token leaked into output")
	}

	// Malformed config is a stable config/usage error, not a network attempt.
	badCfg := filepath.Join(dir, "bad.json")
	if err := os.WriteFile(badCfg, []byte("{not json"), 0o600); err != nil {
		t.Fatalf("write bad config: %v", err)
	}
	code, _, errOut = runCLI(r, "triggers", "list", "--config", badCfg)
	if code != ExitUsage {
		t.Fatalf("malformed config exit=%d want %d", code, ExitUsage)
	}
	if !strings.Contains(errOut, "config "+badCfg) {
		t.Fatalf("malformed config stderr=%q", errOut)
	}
	if len(calls()) != 0 {
		t.Fatalf("malformed config issued %d request(s)", len(calls()))
	}
}

func TestProfileConfigDirEnvAndDefaultSelection(t *testing.T) {
	dir := t.TempDir()
	srv, calls := recordingServer(t)
	cfgDir := filepath.Join(dir, "acp-prod")
	cfgPath, _ := writeProfileConfig(t, cfgDir, "default", srv.URL, "prod", "ws-default")

	// ACP_PROD_CONFIG_DIR is the directory form; with no --profile the
	// documented default profile name is selected.
	r := New("", "")
	r.getenv = func(key string) string {
		if key == "ACP_PROD_CONFIG_DIR" {
			return cfgDir
		}
		if key == "ACP_PROD_CONFIG" {
			return ""
		}
		return ""
	}
	r.WithProfiles()

	code, _, errOut := runCLI(r, "triggers", "list")
	if code != ExitOK {
		t.Fatalf("exit=%d stderr=%s", code, errOut)
	}
	got := calls()
	if len(got) != 1 || got[0].auth != "Bearer profile-token-value" {
		t.Fatalf("default profile not used: %#v (config=%s)", got, cfgPath)
	}
}
