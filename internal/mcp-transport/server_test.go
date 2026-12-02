package mcptransport

import (
	"bytes"
	"context"
	"encoding/json"
	"strings"
	"testing"

	mcpadapter "acpprod/internal/mcp-adapter"
)

type fakeCaller struct {
	gotTool string
	gotArgs map[string]any
	content string
	isErr   bool
	err     error
}

func (f *fakeCaller) Call(_ context.Context, tool string, args map[string]any) ([]byte, bool, error) {
	f.gotTool, f.gotArgs = tool, args
	if f.err != nil {
		return nil, false, f.err
	}
	return []byte(f.content), f.isErr, nil
}

func TestServeInitializeListCall(t *testing.T) {
	tools := []mcpadapter.Tool{
		{Name: "acp_thing_get", Operation: "getThing", Method: "get", Path: "/v1/things/{thing_id}"},
		{Name: "acp_thing_create", Operation: "createThing", Method: "post", Path: "/v1/things"},
	}
	fc := &fakeCaller{content: `{"ok":true}`}
	srv := NewServer(tools, fc)
	in := strings.Join([]string{
		`{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-03-26","capabilities":{},"clientInfo":{"name":"t","version":"1"}}}`,
		`{"jsonrpc":"2.0","method":"notifications/initialized"}`,
		`{"jsonrpc":"2.0","id":2,"method":"tools/list"}`,
		`{"jsonrpc":"2.0","id":3,"method":"tools/call","params":{"name":"acp_thing_get","arguments":{"thing_id":"abc"}}}`,
		`{"jsonrpc":"2.0","id":4,"method":"no/such"}`,
		`not json`,
	}, "\n") + "\n"
	var out bytes.Buffer
	if err := srv.Serve(context.Background(), strings.NewReader(in), &out); err != nil {
		t.Fatalf("serve: %v", err)
	}
	lines := strings.Split(strings.TrimSpace(out.String()), "\n")
	if len(lines) != 5 {
		t.Fatalf("responses=%d want 5 (notification is silent, parse error is a response): %s", len(lines), out.String())
	}

	init := decode(t, lines[0])
	if got := init["result"].(map[string]any)["protocolVersion"]; got != "2025-03-26" {
		t.Fatalf("protocolVersion=%v want echoed client version", got)
	}

	list := decode(t, lines[1])
	descs := list["result"].(map[string]any)["tools"].([]any)
	if len(descs) != 2 {
		t.Fatalf("tools=%d want 2", len(descs))
	}
	get := descs[0].(map[string]any) // sorted: acp_thing_create then acp_thing_get
	if get["name"] != "acp_thing_create" {
		t.Fatalf("tools not sorted: %v", descs)
	}
	get = descs[1].(map[string]any)
	schema := get["inputSchema"].(map[string]any)
	req, _ := schema["required"].([]any)
	if len(req) != 1 || req[0] != "thing_id" {
		t.Fatalf("inputSchema required=%v want [thing_id]", req)
	}

	call := decode(t, lines[2])
	res := call["result"].(map[string]any)
	if res["isError"] != false {
		t.Fatalf("isError=%v want false", res["isError"])
	}
	content := res["content"].([]any)[0].(map[string]any)["text"]
	if content != `{"ok":true}` {
		t.Fatalf("content=%v", content)
	}
	if fc.gotTool != "acp_thing_get" || fc.gotArgs["thing_id"] != "abc" {
		t.Fatalf("caller got tool=%q args=%v", fc.gotTool, fc.gotArgs)
	}

	unknown := decode(t, lines[3])
	code := int(unknown["error"].(map[string]any)["code"].(float64))
	if code != -32601 {
		t.Fatalf("unknown method code=%d want -32601", code)
	}
	parse := decode(t, lines[4])
	code = int(parse["error"].(map[string]any)["code"].(float64))
	if code != -32700 {
		t.Fatalf("parse error code=%d want -32700", code)
	}
}

func TestServeToolErrorAndCallerFailure(t *testing.T) {
	tools := []mcpadapter.Tool{{Name: "acp_thing_get", Method: "get", Path: "/v1/things/{id}"}}
	fc := &fakeCaller{content: `{"error":"validation_failed"}`, isErr: true}
	srv := NewServer(tools, fc)
	in := `{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"acp_thing_get","arguments":{"id":"x"}}}` + "\n"
	var out bytes.Buffer
	if err := srv.Serve(context.Background(), strings.NewReader(in), &out); err != nil {
		t.Fatal(err)
	}
	res := decode(t, strings.TrimSpace(out.String()))["result"].(map[string]any)
	if res["isError"] != true {
		t.Fatalf("tool error not marked isError: %v", res)
	}

	fc = &fakeCaller{err: context.Canceled}
	srv = NewServer(tools, fc)
	out.Reset()
	if err := srv.Serve(context.Background(), strings.NewReader(in), &out); err != nil {
		t.Fatal(err)
	}
	res = decode(t, strings.TrimSpace(out.String()))["result"].(map[string]any)
	text := res["content"].([]any)[0].(map[string]any)["text"]
	if res["isError"] != true || text != `{"error":"tool_call_failed"}` {
		t.Fatalf("caller failure sanitized=%v content=%v", res["isError"], text)
	}
}

func decode(t *testing.T, line string) map[string]any {
	t.Helper()
	var m map[string]any
	if err := json.Unmarshal([]byte(line), &m); err != nil {
		t.Fatalf("decode %q: %v", line, err)
	}
	return m
}
