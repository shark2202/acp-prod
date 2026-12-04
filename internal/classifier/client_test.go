package classifier_test

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"acpprod/internal/classifier"
	"acpprod/internal/ports"
)

func newClient(t *testing.T, url string, mutate func(*classifier.Options)) *classifier.Client {
	t.Helper()
	opt := classifier.Options{URL: url, AllowPrivate: true, Timeout: 2 * time.Second}
	if mutate != nil {
		mutate(&opt)
	}
	client, err := classifier.New(context.Background(), opt)
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	if client == nil {
		t.Fatal("New returned nil client")
	}
	return client
}

// headerCapture avoids sharing a map across the handler goroutine and the test
// goroutine without synchronization.
type headerCapture struct {
	mu sync.Mutex
	h  http.Header
}

func (c *headerCapture) set(h http.Header) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.h = h.Clone()
}

func (c *headerCapture) get(key string) string {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.h.Get(key)
}

func verdictServer(t *testing.T, body string, gotReq chan<- map[string]any, gotHeader *headerCapture) *httptest.Server {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if gotHeader != nil {
			gotHeader.set(r.Header)
		}
		var req map[string]any
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			t.Errorf("decode request: %v", err)
		}
		if gotReq != nil {
			gotReq <- req
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(body))
	}))
	t.Cleanup(srv.Close)
	return srv
}

func TestClassifyValidVerdictsAndRequest(t *testing.T) {
	for _, verdict := range []string{"continue", "needs_human", "errored"} {
		t.Run(verdict, func(t *testing.T) {
			gotCh := make(chan map[string]any, 1)
			srv := verdictServer(t, `{"kind":"`+verdict+`","reason":"because","confidence":0.75}`, gotCh, nil)
			client := newClient(t, srv.URL, func(o *classifier.Options) {
				o.Model = "small-classifier"
			})
			res, err := client.Classify(context.Background(), ports.ClassifyInput{
				SessionID:      "sess_123",
				LastReport:     "still working",
				WaitingSeconds: 42,
			})
			if err != nil {
				t.Fatalf("Classify: %v", err)
			}
			if res.Kind != verdict || res.Reason != "because" || res.Confidence != 0.75 {
				t.Fatalf("result=%+v want kind=%s reason=because confidence=0.75", res, verdict)
			}
			got := <-gotCh
			if got["model"] != "small-classifier" || got["session_id"] != "sess_123" ||
				got["last_report"] != "still working" || got["waiting_seconds"] != float64(42) {
				t.Fatalf("request body=%v", got)
			}
		})
	}
}

func TestClassifyAuthHeaderFromEnvReference(t *testing.T) {
	const secret = "env-key-do-not-log"
	t.Setenv("ACP_TEST_CLASSIFIER_KEY", secret)
	header := &headerCapture{}
	srv := verdictServer(t, `{"kind":"continue"}`, nil, header)
	client := newClient(t, srv.URL, func(o *classifier.Options) {
		o.APIKeyRef = "env:ACP_TEST_CLASSIFIER_KEY"
	})
	if _, err := client.Classify(context.Background(), ports.ClassifyInput{SessionID: "sess_auth"}); err != nil {
		t.Fatalf("Classify: %v", err)
	}
	if got := header.get("Authorization"); got != "Bearer "+secret {
		t.Fatalf("Authorization=%q want Bearer <env value>", got)
	}
}

func TestClassifyAuthHeaderFromFileReference(t *testing.T) {
	const secret = "file-key-do-not-log"
	path := filepath.Join(t.TempDir(), "classifier.key")
	if err := os.WriteFile(path, []byte(secret+"\n"), 0o600); err != nil {
		t.Fatalf("write key: %v", err)
	}
	header := &headerCapture{}
	srv := verdictServer(t, `{"kind":"needs_human"}`, nil, header)
	client := newClient(t, srv.URL, func(o *classifier.Options) {
		o.APIKeyRef = "file:" + path
	})
	if _, err := client.Classify(context.Background(), ports.ClassifyInput{SessionID: "sess_file"}); err != nil {
		t.Fatalf("Classify: %v", err)
	}
	if got := header.get("Authorization"); got != "Bearer "+secret {
		t.Fatalf("Authorization=%q want Bearer <file value>", got)
	}
}

func TestClassifyNoKeyOmitsAuthorization(t *testing.T) {
	header := &headerCapture{}
	srv := verdictServer(t, `{"kind":"errored"}`, nil, header)
	client := newClient(t, srv.URL, nil)
	if _, err := client.Classify(context.Background(), ports.ClassifyInput{SessionID: "sess_nokey"}); err != nil {
		t.Fatalf("Classify: %v", err)
	}
	if got := header.get("Authorization"); got != "" {
		t.Fatalf("Authorization=%q want empty", got)
	}
}

func TestClassifyTimeoutIsFailSafe(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		time.Sleep(300 * time.Millisecond)
		_, _ = w.Write([]byte(`{"kind":"continue"}`))
	}))
	t.Cleanup(srv.Close)
	client := newClient(t, srv.URL, func(o *classifier.Options) { o.Timeout = 40 * time.Millisecond })
	started := time.Now()
	res, err := client.Classify(context.Background(), ports.ClassifyInput{SessionID: "sess_slow"})
	if err == nil {
		t.Fatal("timeout returned nil error")
	}
	if res.Kind != "errored" {
		t.Fatalf("result=%+v want errored", res)
	}
	if elapsed := time.Since(started); elapsed > time.Second {
		t.Fatalf("timeout took %v, want bounded", elapsed)
	}
}

func TestClassifyFailSafeResponses(t *testing.T) {
	cases := []struct {
		name   string
		status int
		body   string
	}{
		{name: "malformed json", status: 200, body: `{not json`},
		{name: "unknown verdict", status: 200, body: `{"kind":"done"}`},
		{name: "missing verdict", status: 200, body: `{}`},
		{name: "unknown field", status: 200, body: `{"kind":"continue","extra":true}`},
		{name: "trailing data", status: 200, body: `{"kind":"continue"}{"kind":"continue"}`},
		{name: "confidence out of range", status: 200, body: `{"kind":"continue","confidence":1.5}`},
		{name: "upstream 500", status: 500, body: `{"kind":"continue"}`},
		{name: "redirect", status: 302, body: ``},
		{name: "oversized body", status: 200, body: `{"kind":"` + strings.Repeat("a", 70<<10) + `"}`},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.WriteHeader(tc.status)
				_, _ = w.Write([]byte(tc.body))
			}))
			t.Cleanup(srv.Close)
			client := newClient(t, srv.URL, nil)
			res, err := client.Classify(context.Background(), ports.ClassifyInput{SessionID: "sess_bad"})
			if err == nil {
				t.Fatal("fail-safe case returned nil error")
			}
			if res.Kind != "errored" {
				t.Fatalf("result=%+v want errored", res)
			}
		})
	}
}

func TestNewValidationAndDisabled(t *testing.T) {
	if client, err := classifier.New(context.Background(), classifier.Options{}); err != nil || client != nil {
		t.Fatalf("empty URL: client=%v err=%v want nil,nil", client, err)
	}
	if fn := (*classifier.Client)(nil).ClassifyFn(); fn != nil {
		t.Fatal("nil client ClassifyFn must be nil")
	}
	cases := []struct {
		name string
		opt  classifier.Options
	}{
		{name: "http public", opt: classifier.Options{URL: "http://8.8.8.8/classify"}},
		{name: "http private non-loopback", opt: classifier.Options{URL: "http://10.0.0.8/classify", AllowPrivate: true}},
		{name: "url credentials", opt: classifier.Options{URL: "https://user:pass@example.com/classify"}},
		{name: "bad scheme", opt: classifier.Options{URL: "ftp://example.com/classify"}},
		{name: "raw key literal", opt: classifier.Options{URL: "https://8.8.8.8/classify", APIKeyRef: "super-secret"}},
		{name: "empty env key", opt: classifier.Options{URL: "https://8.8.8.8/classify", APIKeyRef: "env:ACP_TEST_EMPTY_KEY"}},
		{name: "missing file key", opt: classifier.Options{URL: "https://8.8.8.8/classify", APIKeyRef: "file:/nonexistent/classifier.key"}},
	}
	t.Setenv("ACP_TEST_EMPTY_KEY", "")
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			client, err := classifier.New(context.Background(), tc.opt)
			if err == nil || client != nil {
				t.Fatalf("New()=%v,%v want error", client, err)
			}
		})
	}
}

func TestKeyNeverAppearsInErrors(t *testing.T) {
	const secret = "key-that-must-not-leak"
	t.Setenv("ACP_TEST_CLASSIFIER_SECRET", secret)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, "denied "+r.Header.Get("Authorization"), http.StatusUnauthorized)
	}))
	t.Cleanup(srv.Close)
	client := newClient(t, srv.URL, func(o *classifier.Options) {
		o.APIKeyRef = "env:ACP_TEST_CLASSIFIER_SECRET"
	})
	_, err := client.Classify(context.Background(), ports.ClassifyInput{SessionID: "sess_secret"})
	if err == nil {
		t.Fatal("401 returned nil error")
	}
	if strings.Contains(err.Error(), secret) {
		t.Fatalf("error leaked the API key: %v", err)
	}
	var pe *ports.Error
	if errors.As(err, &pe) {
		t.Fatalf("client returned a public ports.Error: %v", pe)
	}
}
