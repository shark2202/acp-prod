package api

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"acpprod/internal/ports"
)

type fakePluginAdmin struct{ calls int }

func (f *fakePluginAdmin) Install(context.Context, ports.PluginSpec) (ports.PluginID, error) {
	f.calls++
	return "plg_1", nil
}
func (f *fakePluginAdmin) Start(context.Context, ports.PluginID) error { f.calls++; return nil }
func (f *fakePluginAdmin) Stop(context.Context, ports.PluginID, string) error {
	f.calls++
	return nil
}
func (f *fakePluginAdmin) Upgrade(context.Context, ports.PluginID, ports.PluginSpec) error {
	f.calls++
	return nil
}
func (f *fakePluginAdmin) Health(context.Context, ports.PluginID) (ports.ModuleHealth, error) {
	return ports.ModuleHealth{Status: "healthy"}, nil
}
func (f *fakePluginAdmin) Get(context.Context, string) (map[string]any, error) {
	return map[string]any{
		"id": "plg_1", "key": "local", "kind": "channel", "integration": "builtin",
		"version": "1.0.0", "status": "running",
	}, nil
}
func (f *fakePluginAdmin) List(context.Context, int) ([]map[string]any, error) { return nil, nil }
func (f *fakePluginAdmin) Module(ports.PluginID) (ports.ChannelModule, bool) {
	return nil, false
}

type fakeNotifierAdmin struct {
	calls int
	err   error
}

func (f *fakeNotifierAdmin) RefreshNotifiers(context.Context) error {
	f.calls++
	return f.err
}

func pluginAdminTestServer(pa PluginAdmin, na NotifierAdmin) *httptest.Server {
	principal := ports.Principal{
		Kind: "api_key", WorkspaceID: "ws_1", EnvironmentID: "env_1",
		Scopes: []string{"admin:*"},
	}
	return httptest.NewServer(NewServer(Deps{
		PluginAdmin:   pa,
		NotifierAdmin: na,
		Authenticator: staticAuth{tokens: map[string]ports.Principal{"tok": principal}},
	}).Handler())
}

func pluginAdminRequest(t *testing.T, method, url string, body any) map[string]any {
	t.Helper()
	var raw []byte
	if body != nil {
		var err error
		raw, err = json.Marshal(body)
		if err != nil {
			t.Fatalf("marshal body: %v", err)
		}
	}
	req, err := http.NewRequest(method, url, strings.NewReader(string(raw)))
	if err != nil {
		t.Fatalf("%s %s: %v", method, url, err)
	}
	req.Header.Set("Authorization", "Bearer tok")
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("%s %s: %v", method, url, err)
	}
	defer resp.Body.Close()
	var out map[string]any
	_ = json.NewDecoder(resp.Body).Decode(&out)
	if resp.StatusCode != http.StatusOK && resp.StatusCode != http.StatusCreated {
		t.Fatalf("%s %s status=%d body=%v", method, url, resp.StatusCode, out)
	}
	return out
}

// Every successful admin plugin mutation refreshes the process notifier set.
// A refresh failure is surfaced in the response instead of rolling back the
// already-committed plugin operation.
func testPluginAdminRefreshNotifiersAndSurfacesError(t *testing.T) {
	pa := &fakePluginAdmin{}
	na := &fakeNotifierAdmin{err: errors.New("refresh boom")}
	srv := pluginAdminTestServer(pa, na)
	defer srv.Close()

	ops := []struct {
		name   string
		method string
		path   string
		body   map[string]any
		status int
	}{
		{"install", http.MethodPost, "/v1/plugins", map[string]any{
			"key": "local", "kind": "channel", "integration": "builtin", "version": "1.0.0",
		}, http.StatusCreated},
		{"start", http.MethodPost, "/v1/plugins/plg_1/start", nil, http.StatusOK},
		{"stop", http.MethodPost, "/v1/plugins/plg_1/stop", map[string]any{"reason": "test"}, http.StatusOK},
		{"upgrade", http.MethodPost, "/v1/plugins/plg_1/upgrade", map[string]any{
			"key": "local", "kind": "channel", "integration": "builtin", "version": "1.1.0",
		}, http.StatusOK},
	}
	for i, op := range ops {
		out := pluginAdminRequest(t, op.method, srv.URL+op.path, op.body)
		if out["notifier_refresh_error"] != "refresh boom" {
			t.Fatalf("%s response=%v want notifier_refresh_error", op.name, out)
		}
		if na.calls != i+1 {
			t.Fatalf("%s refresh calls=%d want %d", op.name, na.calls, i+1)
		}
	}
	if pa.calls != len(ops) {
		t.Fatalf("plugin ops=%d want %d", pa.calls, len(ops))
	}
}

// A nil NotifierAdmin degrades gracefully: plugin operations still succeed and
// no refresh field is invented.
func testPluginAdminRefreshNilDegrades(t *testing.T) {
	pa := &fakePluginAdmin{}
	srv := pluginAdminTestServer(pa, nil)
	defer srv.Close()

	out := pluginAdminRequest(t, http.MethodPost, srv.URL+"/v1/plugins", map[string]any{
		"key": "local", "kind": "channel", "integration": "builtin", "version": "1.0.0",
	})
	if _, ok := out["notifier_refresh_error"]; ok {
		t.Fatalf("nil NotifierAdmin produced refresh field: %v", out)
	}
	if out["plugin_id"] != "plg_1" || pa.calls != 1 {
		t.Fatalf("install=%v calls=%d want plg_1/1", out, pa.calls)
	}
}
