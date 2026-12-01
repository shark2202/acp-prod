package cli

import (
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"
)

// flakyTransport records the idempotency key of every attempt and fails the
// first `failures` attempts before delegating to the real transport.
type flakyTransport struct {
	mu       sync.Mutex
	failures int
	seen     []string
	base     http.RoundTripper
}

func (f *flakyTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	f.mu.Lock()
	f.seen = append(f.seen, req.Header.Get("Idempotency-Key"))
	fail := f.failures > 0
	if fail {
		f.failures--
	}
	f.mu.Unlock()
	if fail {
		return nil, errors.New("transient network failure")
	}
	return f.base.RoundTrip(req)
}

func (f *flakyTransport) keys() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]string(nil), f.seen...)
}

// CLI4: an in-flight retry after a transport failure reuses the same key.
func TestCLI4RetryReusesKeyOnTransportError(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusCreated)
		_, _ = io.WriteString(w, `{"session_id":"sess_1"}`)
	}))
	defer srv.Close()

	tr := &flakyTransport{failures: 1, base: http.DefaultTransport}
	r := NewWithClient(srv.URL, "tok", &http.Client{Transport: tr, Timeout: 5 * time.Second})

	code, out, errOut := runCLI(r, "sessions", "create", "--agent", "a")
	if code != ExitOK {
		t.Fatalf("exit=%d stderr=%s", code, errOut)
	}
	keys := tr.keys()
	if len(keys) != 2 {
		t.Fatalf("attempts=%d want 2 (original + one retry)", len(keys))
	}
	if keys[0] == "" || keys[0] != keys[1] {
		t.Fatalf("retry must reuse the same idempotency key, got %q", keys)
	}
	if !strings.Contains(out, "sess_1") {
		t.Fatalf("success body not rendered: %q", out)
	}
}

// CLI4: a 5xx retry also reuses the same key.
func TestCLI4RetryReusesKeyOnServerError(t *testing.T) {
	var mu sync.Mutex
	var keys []string
	calls := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		keys = append(keys, r.Header.Get("Idempotency-Key"))
		calls++
		n := calls
		mu.Unlock()
		if n == 1 {
			w.WriteHeader(http.StatusServiceUnavailable)
			return
		}
		w.WriteHeader(http.StatusCreated)
		_, _ = io.WriteString(w, `{"session_id":"sess_1"}`)
	}))
	defer srv.Close()

	r := NewWithClient(srv.URL, "tok", &http.Client{Timeout: 5 * time.Second})
	code, _, errOut := runCLI(r, "sessions", "create", "--agent", "a")
	if code != ExitOK {
		t.Fatalf("exit=%d stderr=%s", code, errOut)
	}
	mu.Lock()
	defer mu.Unlock()
	if len(keys) != 2 {
		t.Fatalf("calls=%d want 2 (original + one retry)", len(keys))
	}
	if keys[0] == "" || keys[0] != keys[1] {
		t.Fatalf("retry must reuse the same idempotency key, got %q", keys)
	}
}

// exitForStatus keeps the script-facing code set stable: 400/422 are usage.
func TestExitForStatusStableSet(t *testing.T) {
	cases := map[int]int{
		200: 0, 400: 2, 422: 2, 401: 3, 403: 3, 404: 4, 409: 5, 412: 5, 429: 6, 500: 1,
	}
	for status, want := range cases {
		if got := int(exitForStatus(status)); got != want {
			t.Errorf("status %d -> exit %d want %d", status, got, want)
		}
	}
}
