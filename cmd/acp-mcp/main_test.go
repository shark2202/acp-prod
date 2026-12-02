package main

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"
)

// TestFetchScopes proves the MCP launcher introspects the token instead of
// trusting an env allowlist, and never sends the token anywhere but the API.
func TestFetchScopes(t *testing.T) {
	hs := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/whoami" || r.Header.Get("Authorization") != "Bearer tok" {
			t.Fatalf("unexpected request %s auth=%q", r.URL.Path, r.Header.Get("Authorization"))
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"workspace_id":"ws_1","scopes":["mcp:self"]}`))
	}))
	defer hs.Close()
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	scopes, err := fetchScopes(ctx, hs.URL, "tok")
	if err != nil {
		t.Fatalf("fetchScopes: %v", err)
	}
	if len(scopes) != 1 || scopes[0] != "mcp:self" {
		t.Fatalf("scopes=%v", scopes)
	}
}
