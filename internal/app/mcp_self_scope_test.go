package app_test

import (
	"net/http"
	"path/filepath"
	"testing"
)

// TestMCP_SelfTokenScopedToOwnTriggers is the A2 confidentiality gate for the
// session-scoped MCP token: a trigger is owned only when its canonical target
// resolves to the token's session. Foreign triggers are 404 (never 403) so
// their existence does not leak, and the list is filtered to owned triggers.
// The webhook surface has no session ownership column, so it is denied whole.
func TestMCP_SelfTokenScopedToOwnTriggers(t *testing.T) {
	_, _, srv := startRuntime(t, filepath.Join(t.TempDir(), "acp.db"), helperArgv())

	ownSID := createSession(t, srv)
	otherSID := createSession(t, srv)

	tok := callJSON(t, authReq(t, "POST", srv.URL+"/v1/mcp-tokens", map[string]any{
		"session_id": ownSID,
		"scope":      "self",
	}), http.StatusCreated)
	token, _ := tok["token"].(string)
	if token == "" {
		t.Fatalf("self token missing: %v", tok)
	}

	// Admin-owned trigger targeting the other session: it must be invisible and
	// untouchable for the self token.
	foreign := callJSON(t, authReq(t, "POST", srv.URL+"/v1/triggers", map[string]any{
		"name":   "foreign",
		"type":   "manual",
		"target": map[string]any{"kind": "session", "session": otherSID},
	}), http.StatusCreated)
	foreignID, _ := foreign["id"].(string)
	if foreignID == "" {
		t.Fatalf("foreign trigger missing id: %v", foreign)
	}

	// Creation must target the token's own session; the canonical target shape
	// without an explicit kind (kind defaults to session) is accepted.
	own := callJSON(t, mcpBearerReq(t, "POST", srv.URL+"/v1/triggers", token, map[string]any{
		"name":   "mine",
		"type":   "manual",
		"target": map[string]any{"session": ownSID},
	}), http.StatusCreated)
	ownID, _ := own["id"].(string)
	if ownID == "" {
		t.Fatalf("self trigger missing id: %v", own)
	}

	// Foreign or missing targets are rejected on create, including an ephemeral
	// target that only materializes a session at run time.
	for name, body := range map[string]map[string]any{
		"foreign":   {"name": "x1", "type": "manual", "target": map[string]any{"kind": "session", "session": otherSID}},
		"missing":   {"name": "x2", "type": "manual"},
		"ephemeral": {"name": "x3", "type": "manual", "target": map[string]any{"kind": "ephemeral", "agent": "fake"}},
		"bad shape": {"name": "x4", "type": "manual", "target": "sess_not_an_object"},
	} {
		status, raw := doRaw(t, mcpBearerReq(t, "POST", srv.URL+"/v1/triggers", token, body))
		if status != http.StatusForbidden {
			t.Fatalf("self create %s status=%d want 403 body=%s", name, status, raw)
		}
	}

	// Own trigger: read, patch, run, runs list and delete all work.
	got := callJSON(t, mcpBearerReq(t, "GET", srv.URL+"/v1/triggers/"+ownID, token, nil), http.StatusOK)
	if got["id"] != ownID {
		t.Fatalf("self get = %v", got)
	}
	patched := callJSON(t, mcpBearerReq(t, "PATCH", srv.URL+"/v1/triggers/"+ownID, token,
		map[string]any{"name": "mine-renamed"}), http.StatusOK)
	if patched["name"] != "mine-renamed" {
		t.Fatalf("self patch = %v", patched)
	}
	// Re-pointing its trigger at another session is refused.
	callJSON(t, mcpBearerReq(t, "PATCH", srv.URL+"/v1/triggers/"+ownID, token,
		map[string]any{"target": map[string]any{"kind": "session", "session": otherSID}}), http.StatusForbidden)
	callJSON(t, mcpBearerReq(t, "POST", srv.URL+"/v1/triggers/"+ownID+"/run", token, nil), http.StatusAccepted)
	callJSON(t, mcpBearerReq(t, "GET", srv.URL+"/v1/triggers/"+ownID+"/runs", token, nil), http.StatusOK)

	// Foreign trigger: get/read, patch, delete, run and run history are not
	// found, exactly like an id that does not exist.
	for _, tc := range []struct {
		method, path string
		body         any
	}{
		{"GET", "/v1/triggers/" + foreignID, nil},
		{"PATCH", "/v1/triggers/" + foreignID, map[string]any{"name": "hijacked"}},
		{"DELETE", "/v1/triggers/" + foreignID, nil},
		{"POST", "/v1/triggers/" + foreignID + "/run", nil},
		{"GET", "/v1/triggers/" + foreignID + "/runs", nil},
		{"GET", "/v1/triggers/trg_does_not_exist", nil},
	} {
		callJSON(t, mcpBearerReq(t, tc.method, srv.URL+tc.path, token, tc.body), http.StatusNotFound)
	}

	// The list exposes only the token's own trigger, never the foreign target id.
	list := callJSON(t, mcpBearerReq(t, "GET", srv.URL+"/v1/triggers", token, nil), http.StatusOK)
	items, _ := list["triggers"].([]any)
	if len(items) != 1 {
		t.Fatalf("self list = %v want only the owned trigger", list["triggers"])
	}
	first, _ := items[0].(map[string]any)
	if first["id"] != ownID {
		t.Fatalf("self list returned %v want %s", first["id"], ownID)
	}
	// The admin view still contains both triggers.
	adminList := callJSON(t, authReq(t, "GET", srv.URL+"/v1/triggers", nil), http.StatusOK)
	if all, _ := adminList["triggers"].([]any); len(all) != 2 {
		t.Fatalf("admin list = %v want 2", adminList["triggers"])
	}

	// Webhooks/deliveries are environment-global: every self request is denied.
	ep := callJSON(t, authReq(t, "POST", srv.URL+"/v1/webhooks", map[string]any{
		"name": "ci", "secret": "admin-secret",
	}), http.StatusCreated)
	epID, _ := ep["id"].(string)
	for _, tc := range []struct {
		method, path string
		body         any
	}{
		{"POST", "/v1/webhooks", map[string]any{"name": "evil", "secret": "s"}},
		{"GET", "/v1/webhooks", nil},
		{"GET", "/v1/webhooks/" + epID, nil},
		{"PATCH", "/v1/webhooks/" + epID, map[string]any{"name": "evil"}},
		{"DELETE", "/v1/webhooks/" + epID, nil},
		{"GET", "/v1/webhook-deliveries", nil},
		{"POST", "/v1/webhook-deliveries/dlv_missing/replay", map[string]any{}},
	} {
		callJSON(t, mcpBearerReq(t, tc.method, srv.URL+tc.path, token, tc.body), http.StatusForbidden)
	}
	// The admin webhook path is unchanged by the boundary.
	callJSON(t, authReq(t, "GET", srv.URL+"/v1/webhooks/"+epID, nil), http.StatusOK)
	callJSON(t, authReq(t, "GET", srv.URL+"/v1/webhook-deliveries", nil), http.StatusOK)

	// Own trigger cleanup is allowed last.
	callJSON(t, mcpBearerReq(t, "DELETE", srv.URL+"/v1/triggers/"+ownID, token, nil), http.StatusNoContent)
}
