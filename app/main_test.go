package main

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"acpprod/app/webui"
)

func TestWithUIRoutesAPISurfaces(t *testing.T) {
	api := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = fmt.Fprint(w, r.URL.Path)
	})
	srv := httptest.NewServer(withUI(api))
	defer srv.Close()

	for _, path := range []string{"/v1/whoami", "/hooks/key", "/healthz", "/readyz", "/metrics"} {
		resp, err := http.Get(srv.URL + path)
		if err != nil {
			t.Fatal(err)
		}
		_ = resp.Body.Close()
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("%s status=%d want 200", path, resp.StatusCode)
		}
	}
}

// The no-assets fallback is tested against an explicit empty-asset handler, not
// the workspace: a0 must stay green both before and after scripts/build-app.sh
// stages app/webui/dist (a previously staged tree must not flip this assertion).
func TestWithUIFailsClosedWithoutAssets(t *testing.T) {
	srv := httptest.NewServer(webui.UnavailableHandler())
	defer srv.Close()
	resp, err := http.Get(srv.URL + "/")
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusServiceUnavailable {
		t.Fatalf("status=%d want 503 without appassets", resp.StatusCode)
	}
}

func TestExtractOpen(t *testing.T) {
	args, open := extractOpen([]string{"--listen", "127.0.0.1:0", "--open", "--db", "x"})
	if !open {
		t.Fatal("expected open")
	}
	if len(args) != 4 || args[0] != "--listen" || args[2] != "--db" || args[3] != "x" {
		t.Fatalf("args=%v", args)
	}
	args, open = extractOpen([]string{"--open=false", "--listen", "x"})
	if open || len(args) != 2 {
		t.Fatalf("open=%t args=%v", open, args)
	}
}

func TestUIURL(t *testing.T) {
	cases := map[string]string{
		"127.0.0.1:8080": "http://127.0.0.1:8080/",
		":9090":          "http://127.0.0.1:9090/",
		"0.0.0.0:7000":   "http://127.0.0.1:7000/",
		"localhost:1234": "http://localhost:1234/",
	}
	for in, want := range cases {
		if got := uiURL(in); got != want {
			t.Fatalf("uiURL(%q)=%q want %q", in, got, want)
		}
	}
}

func fakeWorkbenchAPI(t *testing.T) *httptest.Server {
	t.Helper()
	return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/v1/genui/templates":
			_, _ = w.Write([]byte(`{"templates":[{"id":"sessions-approvals","title":"会话与审批","definition":{"schema":1,"theme":"default","home":"sessions","navigation":{"placement":"top","items":["sessions"]},"pages":{"sessions":{"root":"p"}},"nodes":{"p":{"kind":"Section","title":"会话","children":["t"]},"t":{"kind":"Text","text":"ok"}},"queries":{},"actions":{}}}]}`))
		default:
			_, _ = w.Write([]byte(`{"query":"q","result_version":1,"cursor":1,"structured":{"items":[],"count":0}}`))
		}
	}))
}

func TestDispatchTUIOnceRendersWorkbench(t *testing.T) {
	ts := fakeWorkbenchAPI(t)
	defer ts.Close()
	t.Setenv("ACP_PROD_API_URL", ts.URL)
	t.Setenv("ACP_PROD_TOKEN", "tok")
	var out, errb strings.Builder
	handled, code := dispatch([]string{"tui", "--once", "--template", "sessions-approvals", "--color", "never"}, strings.NewReader(""), &out, &errb)
	if !handled || code != 0 {
		t.Fatalf("dispatch tui: handled=%v code=%d stderr=%s", handled, code, errb.String())
	}
	if !strings.Contains(out.String(), "会话与审批") || !strings.Contains(out.String(), "[1] sessions") {
		t.Fatalf("app tui --once did not render the workbench:\n%s", out.String())
	}
}

func TestDispatchMCPStdioKeepsStdoutJSONRPCOnly(t *testing.T) {
	who := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"workspace_id":"ws","scopes":["mcp:self"]}`))
	}))
	defer who.Close()
	spec := filepath.Join(t.TempDir(), "openapi.yaml")
	if err := os.WriteFile(spec, []byte("openapi: 3.0.0\npaths:\n  /v1/things/{thing_id}:\n    get:\n      operationId: getThing\n      x-acp-tool: acp_thing_get\n      x-acp-scope: self\n      x-acp-risk: read\n      responses:\n        '200':\n          description: ok\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("ACP_PROD_API_URL", who.URL)
	t.Setenv("ACP_PROD_MCP_TOKEN", "tok")
	t.Setenv("ACP_PROD_OPENAPI", spec)
	in := strings.Join([]string{
		`{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-03-26","capabilities":{},"clientInfo":{"name":"t","version":"1"}}}`,
		`{"jsonrpc":"2.0","method":"notifications/initialized"}`,
		`{"jsonrpc":"2.0","id":2,"method":"tools/list"}`,
	}, "\n") + "\n"
	var out, errb strings.Builder
	handled, code := dispatch([]string{"mcp"}, strings.NewReader(in), &out, &errb)
	if !handled || code != 0 {
		t.Fatalf("dispatch mcp: handled=%v code=%d stderr=%s", handled, code, errb.String())
	}
	lines := strings.Split(strings.TrimSpace(out.String()), "\n")
	if len(lines) != 2 {
		t.Fatalf("want 2 JSON-RPC responses on stdout, got %d:\n%s\nstderr=%s", len(lines), out.String(), errb.String())
	}
	for _, ln := range lines {
		if !strings.HasPrefix(ln, "{") || !strings.Contains(ln, `"jsonrpc":"2.0"`) {
			t.Fatalf("stdout must be pure JSON-RPC wire, got: %q", ln)
		}
	}
	if strings.Contains(errb.String(), "jsonrpc") {
		t.Fatalf("JSON-RPC leaked to stderr: %s", errb.String())
	}
}

func TestDispatchMCPMissingSpecFailsCleanly(t *testing.T) {
	t.Setenv("ACP_PROD_OPENAPI", "")
	t.Setenv("ACP_PROD_MCP_TOKEN", "tok")
	var out, errb strings.Builder
	handled, code := dispatch([]string{"mcp"}, strings.NewReader(""), &out, &errb)
	if !handled || code != 2 {
		t.Fatalf("handled=%v code=%d want 2", handled, code)
	}
	if out.String() != "" {
		t.Fatalf("stdout must stay empty on config error, got %q", out.String())
	}
	if !strings.Contains(errb.String(), "spec") {
		t.Fatalf("stderr should explain the missing spec: %q", errb.String())
	}
}
