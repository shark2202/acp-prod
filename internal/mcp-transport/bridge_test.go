package mcptransport

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	mcpadapter "acpprod/internal/mcp-adapter"
)

func TestBridgePathsQueryBodyAuthAndError(t *testing.T) {
	type seen struct{ method, path, query, auth, body string }
	var got seen
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		got.method, got.path, got.query = r.Method, r.URL.Path, r.URL.RawQuery
		got.auth = r.Header.Get("Authorization")
		raw, _ := io.ReadAll(r.Body)
		got.body = string(raw)
		if r.URL.Path == "/v1/things/bad" {
			w.WriteHeader(http.StatusUnprocessableEntity)
			_, _ = w.Write([]byte(`{"code":"validation_failed"}`))
			return
		}
		if r.URL.Path == "/v1/things/badfield" {
			w.Header().Set("Content-Type", "application/problem+json")
			w.WriteHeader(http.StatusUnprocessableEntity)
			_, _ = w.Write([]byte(`{"code":"validation_failed","errors":[{"field":"/nudge_append","code":"invalid"}]}`))
			return
		}
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{"ok":true}`))
	}))
	defer srv.Close()

	tools := []mcpadapter.Tool{
		{Name: "acp_thing_get", Method: "get", Path: "/v1/things/{thing_id}"},
		{Name: "acp_thing_create", Method: "post", Path: "/v1/things"},
	}
	b := NewBridge(srv.URL, "tok", tools)
	ctx := context.Background()

	content, isErr, err := b.Call(ctx, "acp_thing_get", map[string]any{"thing_id": "abc", "q": "1"})
	if err != nil || isErr {
		t.Fatalf("get: err=%v isErr=%v", err, isErr)
	}
	if string(content) != `{"ok":true}` {
		t.Fatalf("get content=%s", content)
	}
	if got.method != "GET" || got.path != "/v1/things/abc" || got.query != "q=1" {
		t.Fatalf("get seen=%+v", got)
	}
	if got.auth != "Bearer tok" {
		t.Fatalf("auth=%q", got.auth)
	}

	_, isErr, err = b.Call(ctx, "acp_thing_create", map[string]any{"name": "x"})
	if err != nil || isErr {
		t.Fatalf("create: err=%v isErr=%v", err, isErr)
	}
	if got.method != "POST" || got.path != "/v1/things" || got.body != `{"name":"x"}` {
		t.Fatalf("create seen=%+v", got)
	}

	content, isErr, err = b.Call(ctx, "acp_thing_get", map[string]any{"thing_id": "bad"})
	if err != nil {
		t.Fatalf("bad: %v", err)
	}
	if !isErr || string(content) != `{"error":"validation_failed"}` {
		t.Fatalf("bad isErr=%v content=%s", isErr, content)
	}

	// A field-level rejection keeps its JSON Pointer in the tool result so the
	// MCP caller can see which argument was refused (FR-SEN16).
	content, isErr, err = b.Call(ctx, "acp_thing_get", map[string]any{"thing_id": "badfield"})
	if err != nil {
		t.Fatalf("badfield: %v", err)
	}
	if !isErr || string(content) != `{"error":"validation_failed","fields":["/nudge_append"]}` {
		t.Fatalf("badfield isErr=%v content=%s", isErr, content)
	}

	if _, _, err := b.Call(ctx, "acp_nope", nil); err == nil || !strings.Contains(err.Error(), "unknown tool") {
		t.Fatalf("unknown tool err=%v", err)
	}
	if _, _, err := b.Call(ctx, "acp_thing_get", map[string]any{}); err == nil || !strings.Contains(err.Error(), "missing path") {
		t.Fatalf("missing path err=%v", err)
	}
}
