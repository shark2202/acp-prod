package cli

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

// recordedCall is one API request observed by the httptest server.
type recordedCall struct {
	method string
	path   string
	auth   string
	ctype  string
	body   map[string]any
}

func (c recordedCall) files(t *testing.T) map[string]any {
	t.Helper()
	files, ok := c.body["files"].(map[string]any)
	if !ok {
		t.Fatalf("body has no files object: %#v", c.body)
	}
	return files
}

// TestCLI_ConfigValidateApply checks the thin config bundle commands: the raw
// file text is wrapped as {files:{<basename>:text}, mode?, dry_run?}, and the
// server's JSON is printed unchanged.
func TestCLI_ConfigValidateApply(t *testing.T) {
	const tok = "config-secret-token"
	dir := t.TempDir()
	good := filepath.Join(dir, "agents.json")
	bad := filepath.Join(dir, "bad.json")
	text := "{\n  \"agents\": []\n}\n"
	if err := os.WriteFile(good, []byte(text), 0o600); err != nil {
		t.Fatalf("write config: %v", err)
	}
	if err := os.WriteFile(bad, []byte(`{}`), 0o600); err != nil {
		t.Fatalf("write config: %v", err)
	}

	var mu sync.Mutex
	var calls []recordedCall
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body map[string]any
		if raw, _ := io.ReadAll(r.Body); len(raw) > 0 {
			_ = json.Unmarshal(raw, &body)
		}
		mu.Lock()
		calls = append(calls, recordedCall{
			method: r.Method, path: r.URL.Path,
			auth: r.Header.Get("Authorization"), ctype: r.Header.Get("Content-Type"),
			body: body,
		})
		mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		switch {
		case r.URL.Path == "/v1/config/validate" && body != nil && body["files"] != nil &&
			body["files"].(map[string]any)["bad.json"] != nil:
			w.WriteHeader(http.StatusUnprocessableEntity)
			_, _ = w.Write([]byte(`{"title":"config invalid","status":422,"detail":"schema"}`))
		case r.URL.Path == "/v1/config/validate":
			_, _ = w.Write([]byte(`{"valid":true,"errors":[]}`))
		case r.URL.Path == "/v1/config/apply":
			dry, _ := body["dry_run"].(bool)
			if dry {
				_, _ = w.Write([]byte(`{"applied":false,"dry_run":true,"generation":7}`))
			} else {
				_, _ = w.Write([]byte(`{"applied":true,"dry_run":false,"generation":8}`))
			}
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srv.Close()

	r := New(srv.URL, tok)

	code, out, errOut := runCLI(r, "config", "validate", "--file", good, "--mode", "merge")
	if code != ExitOK {
		t.Fatalf("validate exit=%d stderr=%s", code, errOut)
	}
	if !strings.Contains(out, `"valid":true`) {
		t.Fatalf("validate output=%q", out)
	}
	mu.Lock()
	last := calls[len(calls)-1]
	mu.Unlock()
	if last.method != http.MethodPost || last.path != "/v1/config/validate" {
		t.Fatalf("validate call=%s %s", last.method, last.path)
	}
	if last.auth != "Bearer "+tok {
		t.Fatalf("validate auth=%q", last.auth)
	}
	if last.ctype != "application/json" {
		t.Fatalf("validate content-type=%q", last.ctype)
	}
	files := last.files(t)
	if len(files) != 1 || files["agents.json"] != text {
		t.Fatalf("validate files=%#v", files)
	}
	if last.body["mode"] != "merge" {
		t.Fatalf("validate mode=%#v", last.body["mode"])
	}
	if _, ok := last.body["dry_run"]; ok {
		t.Fatalf("validate must not send dry_run: %#v", last.body)
	}

	// --via-api is accepted; this thin client always validates server-side.
	code, _, errOut = runCLI(r, "config", "validate", "--file", good, "--via-api")
	if code != ExitOK {
		t.Fatalf("validate --via-api exit=%d stderr=%s", code, errOut)
	}

	code, out, errOut = runCLI(r, "config", "apply", "--file", good, "--dry-run", "--mode", "replace")
	if code != ExitOK {
		t.Fatalf("apply dry-run exit=%d stderr=%s", code, errOut)
	}
	if !strings.Contains(out, `"dry_run":true`) {
		t.Fatalf("apply dry-run output=%q", out)
	}
	mu.Lock()
	last = calls[len(calls)-1]
	mu.Unlock()
	if last.method != http.MethodPost || last.path != "/v1/config/apply" {
		t.Fatalf("apply call=%s %s", last.method, last.path)
	}
	if last.body["dry_run"] != true || last.body["mode"] != "replace" {
		t.Fatalf("apply body=%#v", last.body)
	}
	if last.files(t)["agents.json"] != text {
		t.Fatalf("apply files=%#v", last.body["files"])
	}

	// A real apply without --dry-run sends dry_run=false and honors --yes.
	code, out, errOut = runCLI(r, "config", "apply", "--file", good, "--yes")
	if code != ExitOK {
		t.Fatalf("apply exit=%d stderr=%s", code, errOut)
	}
	if !strings.Contains(out, `"applied":true`) {
		t.Fatalf("apply output=%q", out)
	}
	mu.Lock()
	last = calls[len(calls)-1]
	mu.Unlock()
	if last.body["dry_run"] != false {
		t.Fatalf("apply dry_run=%#v want false", last.body["dry_run"])
	}

	// Missing file is a local usage error: no request and no token echo.
	before := len(calls)
	code, out, errOut = runCLI(r, "config", "validate", "--file", filepath.Join(dir, "missing.json"))
	if code != ExitUsage {
		t.Fatalf("missing file exit=%d want %d (stderr=%s)", code, ExitUsage, errOut)
	}
	if !strings.Contains(errOut, "read config file") {
		t.Fatalf("missing file stderr=%q", errOut)
	}
	if strings.Contains(out, tok) || strings.Contains(errOut, tok) {
		t.Fatal("token leaked on missing file")
	}
	// Unknown mode is rejected before any request.
	if code, _, _ = runCLI(r, "config", "apply", "--file", good, "--mode", "bogus"); code != ExitUsage {
		t.Fatalf("bad mode exit=%d want %d", code, ExitUsage)
	}
	if code, _, _ = runCLI(r, "config", "apply"); code != ExitUsage {
		t.Fatalf("apply without --file exit=%d want %d", code, ExitUsage)
	}
	mu.Lock()
	if len(calls) != before {
		t.Fatalf("usage errors issued %d requests", len(calls)-before)
	}
	mu.Unlock()

	// Server-side problem JSON goes to stderr with the mapped exit code.
	code, out, errOut = runCLI(r, "config", "validate", "--file", bad)
	if code != ExitUsage {
		t.Fatalf("invalid config exit=%d want %d (stderr=%s)", code, ExitUsage, errOut)
	}
	if !strings.Contains(errOut, "config invalid") {
		t.Fatalf("problem JSON not on stderr: %q", errOut)
	}
	if strings.Contains(out, tok) || strings.Contains(errOut, tok) {
		t.Fatal("token leaked on server error")
	}
}

// TestCLI_MCPTokens checks ls/create/revoke paths, bodies, client-side session
// filtering, and that the one-time token is printed only by create.
func TestCLI_MCPTokens(t *testing.T) {
	const (
		tok    = "mcp-admin-secret-token"
		secret = "mcp-one-time-token-value"
	)
	var mu sync.Mutex
	var calls []recordedCall
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body map[string]any
		if raw, _ := io.ReadAll(r.Body); len(raw) > 0 {
			_ = json.Unmarshal(raw, &body)
		}
		mu.Lock()
		calls = append(calls, recordedCall{
			method: r.Method, path: r.URL.Path,
			auth: r.Header.Get("Authorization"), ctype: r.Header.Get("Content-Type"),
			body: body,
		})
		mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		switch {
		case r.Method == http.MethodPost && r.URL.Path == "/v1/mcp-tokens":
			sid, _ := body["session_id"].(string)
			w.WriteHeader(http.StatusCreated)
			_ = json.NewEncoder(w).Encode(map[string]any{
				"id": "t1", "session_id": sid, "scope": "operator",
				"scopes": []string{"mcp:operator"}, "prefix": "mcp_abc",
				"token": secret,
			})
		case r.Method == http.MethodGet && r.URL.Path == "/v1/mcp-tokens":
			_, _ = w.Write([]byte(`{"data":[{"id":"t1","session_id":"s1","prefix":"a"},{"id":"t2","session_id":"s2","prefix":"b"}]}`))
		case r.Method == http.MethodDelete && r.URL.Path == "/v1/mcp-tokens/missing":
			w.WriteHeader(http.StatusNotFound)
			_, _ = w.Write([]byte(`{"title":"not found","status":404}`))
		case r.Method == http.MethodDelete && strings.HasPrefix(r.URL.Path, "/v1/mcp-tokens/"):
			w.WriteHeader(http.StatusNoContent)
		default:
			w.WriteHeader(http.StatusNotFound)
			_, _ = w.Write([]byte(`{"title":"not found","status":404}`))
		}
	}))
	defer srv.Close()

	r := New(srv.URL, tok)

	start := time.Now()
	code, out, errOut := runCLI(r, "mcp", "tokens", "create", "--session", "s1", "--scope", "operator", "--ttl", "90m")
	if code != ExitOK {
		t.Fatalf("create exit=%d stderr=%s", code, errOut)
	}
	if strings.Count(out, secret) != 1 {
		t.Fatalf("create must print the one-time token exactly once: %q", out)
	}
	if strings.Contains(errOut, secret) {
		t.Fatal("token leaked to stderr")
	}
	mu.Lock()
	last := calls[len(calls)-1]
	mu.Unlock()
	if last.method != http.MethodPost || last.path != "/v1/mcp-tokens" {
		t.Fatalf("create call=%s %s", last.method, last.path)
	}
	if last.auth != "Bearer "+tok {
		t.Fatalf("create auth=%q", last.auth)
	}
	if last.ctype != "application/json" {
		t.Fatalf("create content-type=%q", last.ctype)
	}
	if last.body["session_id"] != "s1" || last.body["scope"] != "operator" {
		t.Fatalf("create body=%#v", last.body)
	}
	expRaw, _ := last.body["expires_at"].(string)
	exp, err := time.Parse(time.RFC3339, expRaw)
	if err != nil {
		t.Fatalf("expires_at=%q: %v", expRaw, err)
	}
	if d := exp.Sub(start); d < 89*time.Minute || d > 91*time.Minute {
		t.Fatalf("ttl not applied: expires_at=%s delta=%s", expRaw, d)
	}
	if _, ok := last.body["token"]; ok {
		t.Fatal("create request must not contain a token")
	}

	// ls without a filter returns the server's list unchanged.
	code, out, errOut = runCLI(r, "mcp", "tokens", "ls")
	if code != ExitOK {
		t.Fatalf("ls exit=%d stderr=%s", code, errOut)
	}
	if !strings.Contains(out, `"t1"`) || !strings.Contains(out, `"t2"`) {
		t.Fatalf("ls output=%q", out)
	}
	mu.Lock()
	last = calls[len(calls)-1]
	mu.Unlock()
	if last.method != http.MethodGet || last.path != "/v1/mcp-tokens" {
		t.Fatalf("ls call=%s %s", last.method, last.path)
	}

	// ls --session filters client-side: no invented query parameter.
	code, out, errOut = runCLI(r, "mcp", "tokens", "ls", "--session", "s1")
	if code != ExitOK {
		t.Fatalf("ls --session exit=%d stderr=%s", code, errOut)
	}
	if !strings.Contains(out, `"t1"`) || strings.Contains(out, `"t2"`) {
		t.Fatalf("client-side filter failed: %q", out)
	}
	mu.Lock()
	last = calls[len(calls)-1]
	mu.Unlock()
	if last.path != "/v1/mcp-tokens" {
		t.Fatalf("ls --session must not add a server query: %q", last.path)
	}

	// revoke accepts a positional id (docs) and --id (house style), and a 204
	// is success with no output.
	code, out, errOut = runCLI(r, "mcp", "tokens", "revoke", "t2", "--yes")
	if code != ExitOK {
		t.Fatalf("revoke exit=%d stderr=%s", code, errOut)
	}
	if out != "" || errOut != "" {
		t.Fatalf("204 must render nothing: out=%q err=%q", out, errOut)
	}
	mu.Lock()
	last = calls[len(calls)-1]
	mu.Unlock()
	if last.method != http.MethodDelete || last.path != "/v1/mcp-tokens/t2" {
		t.Fatalf("revoke call=%s %s", last.method, last.path)
	}
	if last.auth != "Bearer "+tok {
		t.Fatalf("revoke auth=%q", last.auth)
	}

	code, _, errOut = runCLI(r, "mcp", "tokens", "revoke", "--id", "t1")
	if code != ExitOK {
		t.Fatalf("revoke --id exit=%d stderr=%s", code, errOut)
	}

	// A 404 problem goes to stderr with the stable not-found exit.
	code, out, errOut = runCLI(r, "mcp", "tokens", "revoke", "missing")
	if code != ExitNotFound {
		t.Fatalf("revoke 404 exit=%d want %d (stderr=%s)", code, ExitNotFound, errOut)
	}
	if !strings.Contains(errOut, "not found") {
		t.Fatalf("problem JSON not on stderr: %q", errOut)
	}
	if strings.Contains(out, secret) || strings.Contains(errOut, secret) {
		t.Fatal("mcp token leaked on revoke error")
	}

	// Usage errors never reach the server and never echo a token.
	before := len(calls)
	for _, argv := range [][]string{
		{"mcp", "tokens"},
		{"mcp", "tokens", "bogus"},
		{"mcp", "tokens", "create"},
		{"mcp", "tokens", "create", "--session", "s1", "--scope", "root"},
		{"mcp", "tokens", "create", "--session", "s1", "--ttl", "soon"},
		{"mcp", "tokens", "create", "--session", "s1", "--ttl", "-1h"},
		{"mcp", "tokens", "revoke"},
	} {
		code, out, errOut := runCLI(r, argv...)
		if code != ExitUsage {
			t.Fatalf("%v exit=%d want %d", argv, code, ExitUsage)
		}
		if strings.Contains(out, secret) || strings.Contains(errOut, secret) {
			t.Fatalf("%v leaked the token", argv)
		}
	}
	mu.Lock()
	if len(calls) != before {
		t.Fatalf("usage errors issued %d requests", len(calls)-before)
	}
	mu.Unlock()
}

// TestCLI_ConfigRollback checks the thin rollback command: optional
// to_generation is the only body field, --yes is accepted, usage errors never
// reach the server, and a 404/409 maps to the stable exit code.
func TestCLI_ConfigRollback(t *testing.T) {
	const tok = "config-rollback-token"
	var mu sync.Mutex
	var calls []recordedCall
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body map[string]any
		if raw, _ := io.ReadAll(r.Body); len(raw) > 0 {
			_ = json.Unmarshal(raw, &body)
		}
		mu.Lock()
		calls = append(calls, recordedCall{
			method: r.Method, path: r.URL.Path,
			auth: r.Header.Get("Authorization"), ctype: r.Header.Get("Content-Type"),
			body: body,
		})
		mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		switch {
		case r.URL.Path != "/v1/config/rollback":
			w.WriteHeader(http.StatusNotFound)
			_, _ = w.Write([]byte(`{"title":"not found","status":404}`))
		case body["to_generation"] == float64(99):
			w.WriteHeader(http.StatusConflict)
			_, _ = w.Write([]byte(`{"title":"conflict","status":409,"detail":"no previous committed config generation"}`))
		default:
			_, _ = w.Write([]byte(`{"applied":true,"generation":3,"source_generation":1,"changed":true}`))
		}
	}))
	defer srv.Close()

	r := New(srv.URL, tok)

	code, out, errOut := runCLI(r, "config", "rollback", "--yes")
	if code != ExitOK {
		t.Fatalf("rollback exit=%d stderr=%s", code, errOut)
	}
	if !strings.Contains(out, `"source_generation":1`) || !strings.Contains(out, `"generation":3`) {
		t.Fatalf("rollback output=%q", out)
	}
	mu.Lock()
	last := calls[len(calls)-1]
	mu.Unlock()
	if last.method != http.MethodPost || last.path != "/v1/config/rollback" {
		t.Fatalf("rollback call=%s %s", last.method, last.path)
	}
	if last.auth != "Bearer "+tok {
		t.Fatalf("rollback auth=%q", last.auth)
	}
	if len(last.body) != 0 {
		t.Fatalf("default rollback body=%#v want empty", last.body)
	}

	code, _, errOut = runCLI(r, "config", "rollback", "--to", "2")
	if code != ExitOK {
		t.Fatalf("rollback --to exit=%d stderr=%s", code, errOut)
	}
	mu.Lock()
	last = calls[len(calls)-1]
	mu.Unlock()
	if last.body["to_generation"] != float64(2) {
		t.Fatalf("rollback --to body=%#v", last.body)
	}

	before := len(calls)
	for _, argv := range [][]string{
		{"config", "rollback", "--to", "0"},
		{"config", "rollback", "--to", "abc"},
		{"config", "rollback", "--to"},
	} {
		if code, _, _ = runCLI(r, argv...); code != ExitUsage {
			t.Fatalf("%v exit=%d want %d", argv, code, ExitUsage)
		}
	}
	mu.Lock()
	if len(calls) != before {
		t.Fatalf("usage errors issued %d requests", len(calls)-before)
	}
	mu.Unlock()

	code, out, errOut = runCLI(r, "config", "rollback", "--to", "99")
	if code != ExitConflict {
		t.Fatalf("conflict exit=%d want %d (stderr=%s)", code, ExitConflict, errOut)
	}
	if !strings.Contains(errOut, "no previous committed config generation") {
		t.Fatalf("conflict problem not on stderr: %q", errOut)
	}
	if strings.Contains(out, tok) || strings.Contains(errOut, tok) {
		t.Fatal("token leaked")
	}
}
