package cli

import (
	"bytes"
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"acpprod/internal/ports"
)

// a1Implemented 在 A1 实现后置 true。
const a1Implemented = true

func runCLI(r *Runner, args ...string) (ports.ExitCode, string, string) {
	var out, errb bytes.Buffer
	code, _ := r.Run(context.Background(), args, strings.NewReader(""), &out, &errb)
	return code, out.String(), errb.String()
}

func TestAcceptance_CLI4(t *testing.T) {
	const criterion = "CLI4（FR-CLI4）：退出码稳定且可脚本依赖；幂等写不重复。"
	if !a1Implemented {
		t.Skipf("A0-6 deferred: criterion %s", criterion)
	}

	var mu sync.Mutex
	seen := map[string]string{}
	keys := []string{}
	created := 0

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer tok" {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		switch {
		case r.Method == http.MethodPost && r.URL.Path == "/v1/sessions":
			key := r.Header.Get("Idempotency-Key")
			mu.Lock()
			defer mu.Unlock()
			keys = append(keys, key)
			if id, ok := seen[key]; ok {
				w.WriteHeader(http.StatusOK)
				_, _ = w.Write([]byte(`{"session_id":"` + id + `"}`))
				return
			}
			created++
			seen[key] = "sess_1"
			w.WriteHeader(http.StatusCreated)
			_, _ = w.Write([]byte(`{"session_id":"sess_1"}`))
		case r.Method == http.MethodGet && strings.HasSuffix(r.URL.Path, "/snapshot"):
			switch {
			case strings.Contains(r.URL.Path, "s401"):
				w.WriteHeader(http.StatusUnauthorized)
			case strings.Contains(r.URL.Path, "s404"):
				w.WriteHeader(http.StatusNotFound)
			case strings.Contains(r.URL.Path, "s409"):
				w.WriteHeader(http.StatusConflict)
			case strings.Contains(r.URL.Path, "s429"):
				w.WriteHeader(http.StatusTooManyRequests)
			case strings.Contains(r.URL.Path, "s500"):
				w.WriteHeader(http.StatusInternalServerError)
			default:
				w.WriteHeader(http.StatusOK)
				_, _ = w.Write([]byte(`{"status":"running"}`))
			}
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srv.Close()

	r := New(srv.URL, "tok")

	// Same idempotency key twice: success both times, one resource created.
	if code, _, errOut := runCLI(r, "sessions", "create", "--agent", "a", "--idempotency-key", "k1"); code != ExitOK {
		t.Fatalf("create#1 exit=%d stderr=%s", code, errOut)
	}
	if code, _, errOut := runCLI(r, "sessions", "create", "--agent", "a", "--idempotency-key", "k1"); code != ExitOK {
		t.Fatalf("create#2 exit=%d stderr=%s", code, errOut)
	}
	mu.Lock()
	if created != 1 {
		t.Fatalf("idempotent create duplicated: created=%d", created)
	}
	if len(keys) != 2 || keys[0] != "k1" || keys[1] != "k1" {
		t.Fatalf("idempotency key not reused across retries: %v", keys)
	}
	mu.Unlock()

	// Stable exit-code mapping from HTTP status.
	cases := []struct {
		id   string
		want ports.ExitCode
	}{
		{"s401", ExitAuth},
		{"s404", ExitNotFound},
		{"s409", ExitConflict},
		{"s429", ExitRateLimited},
		{"s500", ExitError},
		{"s200", ExitOK},
	}
	for _, c := range cases {
		code, _, _ := runCLI(r, "sessions", "snapshot", "--id", c.id)
		if code != c.want {
			t.Fatalf("status %s -> exit %d want %d", c.id, code, c.want)
		}
	}

	// Usage error is a local, stable code.
	if code, _, _ := runCLI(r, "bogus"); code != ExitUsage {
		t.Fatalf("unknown command exit=%d want %d", code, ExitUsage)
	}

	// Transport failure maps to the network/timeout code.
	closed := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {}))
	deadURL := closed.URL
	closed.Close()
	if code, _, _ := runCLI(New(deadURL, "tok"), "sessions", "snapshot", "--id", "x"); code != ExitNetwork {
		t.Fatalf("network failure exit=%d want %d", code, ExitNetwork)
	}
}

// Missing token fails closed before any request is attempted.
func TestNoTokenExitsAuth(t *testing.T) {
	r := New("http://127.0.0.1:1", "")
	// Isolate the token sources so a developer machine's env/token file cannot
	// make this nondeterministic.
	r.getenv = func(string) string { return "" }
	r.tokenFile = "/nonexistent/acp-prod-token"
	if code, _, _ := runCLI(r, "sessions", "snapshot", "--id", "x"); code != ExitAuth {
		t.Fatalf("missing token exit=%d want %d", code, ExitAuth)
	}
}
