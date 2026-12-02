package cli

import (
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
)

// TestCLI_UsageAndAuditExport covers the two previously planned commands:
// usage show passes every documented filter through to /v1/usage, and audit
// export follows next_cursor with --all, emits NDJSON, filters by action
// (--type), and writes 0600 output with --out.
func TestCLI_UsageAndAuditExport(t *testing.T) {
	var mu sync.Mutex
	var auditQueries []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/v1/usage":
			q := r.URL.Query()
			if q.Get("session_id") != "s1" || q.Get("agent_id") != "ag1" ||
				q.Get("group_by") != "session" || q.Get("from") != "2026-01-01" ||
				q.Get("to") != "2026-01-02" || q.Get("limit") != "5" {
				t.Errorf("usage query=%q", r.URL.RawQuery)
			}
			_, _ = w.Write([]byte(`{"data":[{"group":"session","key":"s1","turns":2}]}`))
		case "/v1/audit":
			mu.Lock()
			auditQueries = append(auditQueries, r.URL.RawQuery)
			mu.Unlock()
			if r.URL.Query().Get("before") == "" {
				_, _ = w.Write([]byte(`{"data":[{"id":"a1"}],"next_cursor":"t1|a1"}`))
			} else {
				_, _ = w.Write([]byte(`{"data":[{"id":"a2"}],"next_cursor":""}`))
			}
		default:
			t.Errorf("unexpected path %s", r.URL.Path)
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srv.Close()
	r := New(srv.URL, "tok")

	code, out, errOut := runCLI(r, "usage", "show", "--session", "s1", "--agent", "ag1",
		"--group-by", "session", "--from", "2026-01-01", "--to", "2026-01-02", "--limit", "5")
	if code != ExitOK {
		t.Fatalf("usage exit=%d stderr=%s", code, errOut)
	}
	if !strings.Contains(out, `"s1"`) {
		t.Fatalf("usage output=%s", out)
	}

	code, out, errOut = runCLI(r, "audit", "export", "--all", "--format", "ndjson",
		"--type", "post /v1/sessions")
	if code != ExitOK {
		t.Fatalf("audit exit=%d stderr=%s", code, errOut)
	}
	if out != "{\"id\":\"a1\"}\n{\"id\":\"a2\"}\n" {
		t.Fatalf("audit ndjson=%q", out)
	}
	mu.Lock()
	if len(auditQueries) != 2 {
		t.Fatalf("audit requests=%d want 2: %v", len(auditQueries), auditQueries)
	}
	if !strings.Contains(auditQueries[0], "action=post+%2Fv1%2Fsessions") {
		t.Fatalf("action filter missing: %q", auditQueries[0])
	}
	if !strings.Contains(auditQueries[1], "before=t1%7Ca1") {
		t.Fatalf("cursor missing: %q", auditQueries[1])
	}
	mu.Unlock()

	outFile := filepath.Join(t.TempDir(), "audit.json")
	code, out, errOut = runCLI(r, "audit", "export", "--out", outFile)
	if code != ExitOK {
		t.Fatalf("audit --out exit=%d stderr=%s", code, errOut)
	}
	if !strings.Contains(out, "wrote 1 rows") {
		t.Fatalf("audit --out stdout=%q", out)
	}
	data, err := os.ReadFile(outFile)
	if err != nil {
		t.Fatalf("read export: %v", err)
	}
	if !strings.Contains(string(data), `"a1"`) {
		t.Fatalf("export body=%s", data)
	}
	info, err := os.Stat(outFile)
	if err != nil {
		t.Fatalf("stat export: %v", err)
	}
	if info.Mode().Perm() != 0o600 {
		t.Fatalf("export mode=%o want 600", info.Mode().Perm())
	}

	if code, _, _ := runCLI(r, "usage", "show", "--group-by", "bogus"); code != ExitUsage {
		t.Fatalf("bad group-by exit=%d want %d", code, ExitUsage)
	}
	if code, _, _ := runCLI(r, "audit", "export", "--format", "xml"); code != ExitUsage {
		t.Fatalf("bad format exit=%d want %d", code, ExitUsage)
	}
}
