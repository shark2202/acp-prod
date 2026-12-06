package api

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	authn "acpprod/internal/authn-authz"
	"acpprod/internal/ports"
)

// scopedPrincipal builds a principal with an explicit scope list so a test can
// sit exactly on the boundary the admin gate cares about.
func scopedPrincipal(scopes ...string) ports.Principal {
	return ports.Principal{
		Kind: "api_key", WorkspaceID: "ws_1", EnvironmentID: "env_1",
		Scopes: scopes,
	}
}

// TestC7_CustomPluginWriteRequiresAdmin covers FR-C7 clause "自定义插件仅管理员".
//
// The gate has two layers: requireAdmin checks the plugins:write scope first,
// then hasAdmin. The dangerous half is the second, because a principal that
// already holds plugins:write clears the first check and only the admin check
// stops it. The "rw" row below is exactly that case, and it asserts that the
// rejection names admin:* (not plugins:write). Without that detail a later
// refactor could drop hasAdmin and still look green, because "ro" would keep
// returning the same 403.
//
// All four mutating plugin endpoints are pinned, so the gate cannot be dropped
// from one of them without a red test.
func TestC7_CustomPluginWriteRequiresAdmin(t *testing.T) {
	srv := httptest.NewServer(NewServer(Deps{
		Authenticator: staticAuth{tokens: map[string]ports.Principal{
			"adm":  scopedPrincipal("*"),             // full admin
			"rw":   scopedPrincipal("plugins:write"), // write scope, no admin
			"ro":   scopedPrincipal("plugins:read"),  // neither
			"wild": scopedPrincipal("plugins:*"),     // wildcard write, still not admin
		}},
		Authorizer: authn.NewScopeAuthorizer(),
		MaxBacklog: 16,
	}).Handler())
	defer srv.Close()

	endpoints := []struct{ name, method, path string }{
		{"install", http.MethodPost, "/v1/plugins"},
		{"start", http.MethodPost, "/v1/plugins/x/start"},
		{"stop", http.MethodPost, "/v1/plugins/x/stop"},
		{"upgrade", http.MethodPost, "/v1/plugins/x/upgrade"},
	}

	for _, ep := range endpoints {
		// "rw" must be stopped by the admin layer, and the message must say so.
		if status, code, detail := pluginCall(t, srv.URL+ep.path, ep.method, "rw"); status != http.StatusForbidden ||
			code != "insufficient_scope" || !strings.Contains(detail, "admin:*") {
			t.Errorf("%s with token \"rw\": got status=%d code=%q detail=%q; want 403 insufficient_scope naming admin:*",
				ep.name, status, code, detail)
		}

		// "ro" never reaches the admin layer; it must be stopped by the scope layer.
		if status, code, detail := pluginCall(t, srv.URL+ep.path, ep.method, "ro"); status != http.StatusForbidden ||
			code != "insufficient_scope" || !strings.Contains(detail, "plugins:write") {
			t.Errorf("%s with token \"ro\": got status=%d code=%q detail=%q; want 403 insufficient_scope naming plugins:write",
				ep.name, status, code, detail)
		}

		// A plugins:* wildcard clears the scope layer (prefix match) but must not
		// confer admin. This is the boundary that decides whether a broadly
		// scoped integration credential can install code.
		if status, code, detail := pluginCall(t, srv.URL+ep.path, ep.method, "wild"); status != http.StatusForbidden ||
			code != "insufficient_scope" || !strings.Contains(detail, "admin:*") {
			t.Errorf("%s with token \"wild\" (plugins:*): got status=%d code=%q detail=%q; want 403 insufficient_scope naming admin:*",
				ep.name, status, code, detail)
		}

		// Positive control. Without it this test still passes when the gate
		// denies everybody, which is the classic false green.
		// PluginAdmin is nil here, so a principal that clears the gate lands on
		// the unsupported branch (501). Reaching it proves the gate opened.
		status, code, detail := pluginCall(t, srv.URL+ep.path, ep.method, "adm")
		if status == http.StatusForbidden || code == "insufficient_scope" {
			t.Errorf("%s with token \"adm\": still rejected (status=%d code=%q detail=%q); the gate is a blanket deny",
				ep.name, status, code, detail)
		}
	}
}

// TestC7_UnauthenticatedPluginWriteIs401 pins that a missing credential fails
// at the transport layer, not by falling through to the scope check.
func TestC7_UnauthenticatedPluginWriteIs401(t *testing.T) {
	srv := httptest.NewServer(NewServer(Deps{
		Authenticator: staticAuth{tokens: map[string]ports.Principal{"adm": scopedPrincipal("*")}},
		Authorizer:    authn.NewScopeAuthorizer(),
		MaxBacklog:    16,
	}).Handler())
	defer srv.Close()

	status, code, _ := pluginCall(t, srv.URL+"/v1/plugins", http.MethodPost, "not-a-real-token")
	if status != http.StatusUnauthorized {
		t.Fatalf("status = %d, want 401", status)
	}
	if code != "unauthorized" {
		t.Fatalf("code = %q, want unauthorized", code)
	}
}

func pluginCall(t *testing.T, url, method, token string) (int, string, string) {
	t.Helper()
	req, err := http.NewRequest(method, url, strings.NewReader(`{}`))
	if err != nil {
		t.Fatalf("build request: %v", err)
	}
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("Content-Type", "application/json")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("do %s: %v", url, err)
	}
	defer resp.Body.Close()
	var body struct {
		Code   string `json:"code"`
		Detail string `json:"detail"`
	}
	_ = json.NewDecoder(resp.Body).Decode(&body)
	return resp.StatusCode, body.Code, body.Detail
}
