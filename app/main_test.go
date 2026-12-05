package main

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"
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

func TestWithUIFailsClosedWithoutAssets(t *testing.T) {
	api := http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusOK)
	})
	srv := httptest.NewServer(withUI(api))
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
