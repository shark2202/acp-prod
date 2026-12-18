package api

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"acpprod/internal/genui"
	"acpprod/internal/platform/db"
	"acpprod/internal/ports"
)

type scopeAuthz struct{}

func (scopeAuthz) Authorize(_ context.Context, p ports.Principal, action ports.Action, _ ports.ResourceRef) error {
	for _, s := range p.Scopes {
		if s == "*" || s == action.Name {
			return nil
		}
	}
	return &ports.Error{Code: "insufficient_scope", Message: "missing scope " + action.Name, HTTPStatus: 403}
}

func genuiTestServer(t *testing.T) (*httptest.Server, *db.DB) {
	t.Helper()
	path := filepath.Join(t.TempDir(), "api-genui.db")
	d, err := db.Open("file:" + path)
	if err != nil {
		t.Fatalf("open: %v", err)
	}
	if err := d.Migrate(context.Background()); err != nil {
		t.Fatalf("migrate: %v", err)
	}
	t.Cleanup(func() { _ = d.Close() })
	now := time.Now().UTC().Format(time.RFC3339)
	if _, err := d.ExecContext(context.Background(), `
		INSERT INTO agent (id, key, workspace_id, environment_id, name, adapter, argv, access_mode, status, created_at, updated_at)
		VALUES ('agt_1','fake','ws_1','env_1','fake','fake','[]','managed','available',?,?)`, now, now); err != nil {
		t.Fatal(err)
	}
	if _, err := d.ExecContext(context.Background(), `
		INSERT INTO agent_session (id, key, workspace_id, environment_id, agent_id, name, status, mode, permission_policy, created_at, updated_at)
		VALUES ('sess_1','sess_1','ws_1','env_1','agt_1','s','idle','managed','approve-reads',?,?)`, now, now); err != nil {
		t.Fatal(err)
	}
	if _, err := d.ExecContext(context.Background(), `
		INSERT INTO approval (id, session_id, workspace_id, environment_id, kind, request, status, expires_at, created_at, version)
		VALUES ('apr_1','sess_1','ws_1','env_1','permission','{"tool":"shell"}','pending',?,?,0)`,
		time.Now().UTC().Add(time.Hour).Format(time.RFC3339), now); err != nil {
		t.Fatal(err)
	}
	svc := genui.New(d, genui.Options{Authz: scopeAuthz{}})
	p := ports.Principal{Kind: "api_key", WorkspaceID: "ws_1", EnvironmentID: "env_1", Scopes: []string{"*"}}
	srv := NewServer(Deps{
		Authenticator: staticAuth{tokens: map[string]ports.Principal{"tok": p}},
		Authorizer:    scopeAuthz{},
		GenUI:         svc,
		ApprovalAdmin: fakeApprovalAdmin{},
	})
	return httptest.NewServer(srv.Handler()), d
}

func call(t *testing.T, ts *httptest.Server, method, path string, body any) (int, map[string]any) {
	t.Helper()
	var rdr io.Reader
	if body != nil {
		raw, _ := json.Marshal(body)
		rdr = bytes.NewReader(raw)
	}
	req, _ := http.NewRequest(method, ts.URL+path, rdr)
	req.Header.Set("Authorization", "Bearer tok")
	req.Header.Set("Content-Type", "application/json")
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("%s %s: %v", method, path, err)
	}
	defer res.Body.Close()
	raw, _ := io.ReadAll(res.Body)
	var out map[string]any
	_ = json.Unmarshal(raw, &out)
	return res.StatusCode, out
}

func callCT(t *testing.T, ts *httptest.Server, method, path string, body any) (int, map[string]any, string) {
	t.Helper()
	var rdr io.Reader
	if body != nil {
		raw, _ := json.Marshal(body)
		rdr = bytes.NewReader(raw)
	}
	req, _ := http.NewRequest(method, ts.URL+path, rdr)
	req.Header.Set("Authorization", "Bearer tok")
	req.Header.Set("Content-Type", "application/json")
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("%s %s: %v", method, path, err)
	}
	defer res.Body.Close()
	raw, _ := io.ReadAll(res.Body)
	var out map[string]any
	_ = json.Unmarshal(raw, &out)
	return res.StatusCode, out, res.Header.Get("Content-Type")
}

func TestGenUIHTTPFlow(t *testing.T) {
	ts, _ := genuiTestServer(t)
	defer ts.Close()

	if code, out := call(t, ts, "GET", "/v1/genui/registry", nil); code != 200 || out["kinds"] == nil {
		t.Fatalf("registry: %d %v", code, out)
	}
	if code, out := call(t, ts, "GET", "/v1/genui/templates", nil); code != 200 || len(out["templates"].([]any)) != 2 {
		t.Fatalf("templates: %d %v", code, out)
	}
	if code, out := call(t, ts, "PUT", "/v1/genui/workbench/ops", map[string]any{"base": 0, "template": "sessions-approvals"}); code != 200 || out["revision"].(float64) != 1 {
		t.Fatalf("publish: %d %v", code, out)
	}
	if code, conflict, ctype := callCT(t, ts, "PUT", "/v1/genui/workbench/ops", map[string]any{"base": 0, "template": "incident-triage"}); code != 409 ||
		conflict["code"] != "revision_conflict" || conflict["current_revision"].(float64) != 1 || conflict["diff"] == nil {
		t.Fatalf("stale publish must be 409 with current revision and diff, got %d %v", code, conflict)
	} else if ctype != "application/problem+json" {
		t.Fatalf("409 conflict content-type=%q want application/problem+json", ctype)
	} else if conflict["type"] != "https://acp.prod/errors/revision_conflict" || conflict["title"] != "Conflict" {
		t.Fatalf("409 problem type/title not normalized: %v", conflict)
	}
	// Team template export/import (G09): structure-only export, scope rebind,
	// and the same 409 conflict contract as publish.
	if code, exp := call(t, ts, "GET", "/v1/genui/workbench/ops/export", nil); code != 200 || exp["format"] != "acp-genui-template" {
		t.Fatalf("export: %d %v", code, exp)
	} else if raw, _ := json.Marshal(exp); bytes.Contains(raw, []byte("ws_1")) || bytes.Contains(raw, []byte("api_key")) {
		t.Fatalf("export leaks tenant/operator: %s", raw)
	}
	code, exp := call(t, ts, "GET", "/v1/genui/workbench/ops/export", nil)
	if code != 200 {
		t.Fatalf("export2: %d", code)
	}
	if code, imp := call(t, ts, "POST", "/v1/genui/workbench/team/import", map[string]any{"base": 0, "template": exp}); code != 200 || imp["revision"].(float64) != 1 {
		t.Fatalf("import: %d %v", code, imp)
	}
	rawExp, _ := json.Marshal(exp)
	var edited map[string]any
	_ = json.Unmarshal(rawExp, &edited)
	edited["definition"].(map[string]any)["theme"] = "compact"
	if code, conflict, ctype := callCT(t, ts, "POST", "/v1/genui/workbench/team/import", map[string]any{"base": 0, "template": edited}); code != 409 || ctype != "application/problem+json" || conflict["diff"] == nil {
		t.Fatalf("stale import must be 409 problem+json with diff, got %d %v %s", code, conflict, ctype)
	}
	if code, _ := call(t, ts, "POST", "/v1/genui/workbench/team/import", map[string]any{"base": 1, "template": map[string]any{"format": "other", "definition": map[string]any{}}}); code != 422 {
		t.Fatalf("unsupported format must be 422, got %d", code)
	}
	if code, got := call(t, ts, "GET", "/v1/approvals/apr_1", nil); code != 200 || got["version"] == nil || got["status"] != "pending" {
		t.Fatalf("get approval: %d %v", code, got)
	}
	if code, _ := call(t, ts, "GET", "/v1/approvals/apr_missing", nil); code != 404 {
		t.Fatalf("unknown approval must be 404, got %d", code)
	}
	if code, out := call(t, ts, "GET", "/v1/genui/workbench?workbench=ops", nil); code != 200 || out["revision"].(float64) != 1 {
		t.Fatalf("get workbench: %d %v", code, out)
	}
	if code, out := call(t, ts, "POST", "/v1/genui/query", map[string]any{"query": "approvals.pending"}); code != 200 || out["result_version"] == nil {
		t.Fatalf("query: %d %v", code, out)
	}

	intent := map[string]any{"operation": "approval.decide", "resource_id": "apr_1", "expected_version": 0,
		"args": map[string]any{"approval_id": "apr_1", "decision": "approve"}}
	if code, _ := call(t, ts, "POST", "/v1/genui/intents", intent); code != 412 {
		t.Fatalf("unconfirmed risk action must be 412, got %d", code)
	}
	code, conf := call(t, ts, "POST", "/v1/genui/intents/confirm", intent)
	if code != 201 {
		t.Fatalf("confirm: %d %v", code, conf)
	}
	intent["confirmation_id"] = conf["confirmation_id"]
	code, rec := call(t, ts, "POST", "/v1/genui/intents", intent)
	if code != 200 || rec["decision"] != "approved" {
		t.Fatalf("submit: %d %v", code, rec)
	}
	code, replay := call(t, ts, "POST", "/v1/genui/intents", intent)
	if code != 200 || replay["replayed"] != true {
		t.Fatalf("replay: %d %v", code, replay)
	}

	if code, out := call(t, ts, "PUT", "/v1/genui/results/call_1", map[string]any{"structured": map[string]any{"value": 2}, "safe_text": "two"}); code != 200 {
		t.Fatalf("put result: %d %v", code, out)
	}
	if code, out := call(t, ts, "GET", "/v1/genui/results/call_1", nil); code != 200 || out["result_version"].(float64) != 1 {
		t.Fatalf("get result: %d %v", code, out)
	}
	code, ticket := call(t, ts, "POST", "/v1/genui/handoff/tickets", map[string]any{"session_id": "sess_1", "call_id": "call_1", "result_version": 1, "host": "webui"})
	if code != 201 {
		t.Fatalf("issue handoff: %d %v", code, ticket)
	}
	code, redeemed := call(t, ts, "POST", "/v1/genui/handoff/tickets/"+ticket["ticket_id"].(string)+"/redeem", map[string]any{"host": "webui"})
	if code != 200 || redeemed["implicit_approval"] != false {
		t.Fatalf("redeem: %d %v", code, redeemed)
	}
	if code, _ := call(t, ts, "POST", "/v1/genui/handoff/tickets/"+ticket["ticket_id"].(string)+"/redeem", nil); code != 412 {
		t.Fatalf("second redeem must be 412, got %d", code)
	}
}

type fakeApprovalAdmin struct{}

func (fakeApprovalAdmin) List(context.Context, ports.EnvScope, string, string, int) ([]map[string]any, error) {
	return nil, nil
}
func (fakeApprovalAdmin) GetAPI(_ context.Context, env ports.EnvScope, id string) (map[string]any, error) {
	if id != "apr_1" || env.WorkspaceID != "ws_1" {
		return nil, ports.ErrNotFound
	}
	return map[string]any{"id": "apr_1", "status": "pending", "version": 0, "kind": "permission", "session_id": "sess_1"}, nil
}
func (fakeApprovalAdmin) RequestAPI(context.Context, ports.EnvScope, map[string]any) (map[string]any, error) {
	return nil, nil
}
func (fakeApprovalAdmin) DecideAPI(context.Context, ports.EnvScope, string, map[string]any) (map[string]any, error) {
	return nil, nil
}
func (fakeApprovalAdmin) ListRules(context.Context, ports.EnvScope, int) ([]ports.ApprovalRule, error) {
	return nil, nil
}
func (fakeApprovalAdmin) DeleteRule(context.Context, ports.EnvScope, string) error { return nil }

func TestAppViewHTTPServesSandboxedHTMLWithoutBearer(t *testing.T) {
	ts, _ := genuiTestServer(t)
	defer ts.Close()
	code, out := call(t, ts, "PUT", "/v1/genui/results/call_app", map[string]any{
		"app_ref":  map[string]any{"app_id": "acme.incident", "version": "2", "mime_type": "text/html"},
		"app_html": `<script>try{parent.document.body.innerHTML="x"}catch(e){}</script><p>app</p>`,
	})
	if code != 200 {
		t.Fatalf("put app result: %d %v", code, out)
	}
	code, ticket := call(t, ts, "POST", "/v1/genui/results/call_app/app-ticket", nil)
	if code != 201 {
		t.Fatalf("app ticket: %d %v", code, ticket)
	}
	path, _ := ticket["path"].(string)
	if !strings.HasPrefix(path, "/app-view/") {
		t.Fatalf("unexpected ticket path: %v", ticket)
	}
	// The iframe loads the app view without any Authorization header.
	req, _ := http.NewRequest("GET", ts.URL+path, nil)
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("app view: %v", err)
	}
	raw, _ := io.ReadAll(res.Body)
	res.Body.Close()
	if res.StatusCode != 200 || !bytes.Contains(raw, []byte("<p>app</p>")) {
		t.Fatalf("app view status=%d body=%s", res.StatusCode, raw)
	}
	csp := res.Header.Get("Content-Security-Policy")
	if !strings.Contains(csp, "sandbox allow-scripts") || strings.Contains(csp, "allow-same-origin") || !strings.Contains(csp, "default-src 'none'") {
		t.Fatalf("app view CSP must be sandboxed without same-origin: %q", csp)
	}
	if res.Header.Get("Cache-Control") != "no-store" {
		t.Fatalf("app view must not be cached: %q", res.Header.Get("Cache-Control"))
	}
	// One-time: replay without auth is 404.
	res2, err := http.Get(ts.URL + path)
	if err != nil {
		t.Fatal(err)
	}
	res2.Body.Close()
	if res2.StatusCode != 404 {
		t.Fatalf("replay status=%d want 404", res2.StatusCode)
	}
	// Unauthenticated ticket issuance stays closed.
	buf, _ := json.Marshal(map[string]any{})
	req3, _ := http.NewRequest("POST", ts.URL+"/v1/genui/results/call_app/app-ticket", bytes.NewReader(buf))
	res3, err := http.DefaultClient.Do(req3)
	if err != nil {
		t.Fatal(err)
	}
	res3.Body.Close()
	if res3.StatusCode != 401 {
		t.Fatalf("unauthenticated ticket status=%d want 401", res3.StatusCode)
	}
}

func TestGenUIQueryEnforcesPerQueryScopeOverHTTP(t *testing.T) {
	path := filepath.Join(t.TempDir(), "api-genui-scope.db")
	d, err := db.Open("file:" + path)
	if err != nil {
		t.Fatalf("open: %v", err)
	}
	if err := d.Migrate(context.Background()); err != nil {
		t.Fatalf("migrate: %v", err)
	}
	t.Cleanup(func() { _ = d.Close() })
	svc := genui.New(d, genui.Options{Authz: scopeAuthz{}})
	limited := ports.Principal{Kind: "api_key", WorkspaceID: "ws_1", EnvironmentID: "env_1",
		Scopes: []string{"genui:read", "sessions:read"}}
	srv := NewServer(Deps{
		Authenticator: staticAuth{tokens: map[string]ports.Principal{"tok": limited}},
		Authorizer:    scopeAuthz{},
		GenUI:         svc,
	})
	ts := httptest.NewServer(srv.Handler())
	defer ts.Close()
	if code, out := call(t, ts, "POST", "/v1/genui/query", map[string]any{"query": "sessions.page"}); code != 200 {
		t.Fatalf("permitted query: %d %v", code, out)
	}
	code, out := call(t, ts, "POST", "/v1/genui/query", map[string]any{"query": "escalations.open"})
	if code != 403 || out["code"] != "insufficient_scope" {
		t.Fatalf("raw query beyond scope must be 403 insufficient_scope, got %d %v", code, out)
	}
}

func TestAppViewHeadDoesNotConsumeTicket(t *testing.T) {
	ts, _ := genuiTestServer(t)
	defer ts.Close()
	code, _ := call(t, ts, "PUT", "/v1/genui/results/call_head", map[string]any{
		"app_ref":  map[string]any{"app_id": "acme.incident", "version": "2", "mime_type": "text/html"},
		"app_html": "<p>head app</p>",
	})
	if code != 200 {
		t.Fatalf("put: %d", code)
	}
	code, ticket := call(t, ts, "POST", "/v1/genui/results/call_head/app-ticket", nil)
	if code != 201 {
		t.Fatalf("ticket: %d %v", code, ticket)
	}
	path, _ := ticket["path"].(string)
	// HEAD is a probe: 200 without consuming the one-time ticket.
	req, _ := http.NewRequest("HEAD", ts.URL+path, nil)
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	res.Body.Close()
	if res.StatusCode != 200 {
		t.Fatalf("HEAD status=%d want 200", res.StatusCode)
	}
	// GET after HEAD still succeeds (ticket not burned).
	res2, err := http.Get(ts.URL + path)
	if err != nil {
		t.Fatal(err)
	}
	res2.Body.Close()
	if res2.StatusCode != 200 {
		t.Fatalf("GET after HEAD status=%d want 200", res2.StatusCode)
	}
	// HEAD on a consumed ticket is 404.
	req3, _ := http.NewRequest("HEAD", ts.URL+path, nil)
	res3, err := http.DefaultClient.Do(req3)
	if err != nil {
		t.Fatal(err)
	}
	res3.Body.Close()
	if res3.StatusCode != 404 {
		t.Fatalf("HEAD on consumed ticket status=%d want 404", res3.StatusCode)
	}
}

func TestGenUIResultReadRequiresDataScope(t *testing.T) {
	path := filepath.Join(t.TempDir(), "api-genui-result-scope.db")
	d, err := db.Open("file:" + path)
	if err != nil {
		t.Fatalf("open: %v", err)
	}
	if err := d.Migrate(context.Background()); err != nil {
		t.Fatalf("migrate: %v", err)
	}
	t.Cleanup(func() { _ = d.Close() })
	svc := genui.New(d, genui.Options{Authz: scopeAuthz{}})
	admin := ports.Principal{Kind: "api_key", WorkspaceID: "ws_1", EnvironmentID: "env_1", Scopes: []string{"*"}}
	if _, err := svc.PutResult(context.Background(), admin, "call_scope", map[string]any{"structured": map[string]any{"value": 1}}); err != nil {
		t.Fatalf("put result: %v", err)
	}
	onlyContract := ports.Principal{Kind: "api_key", WorkspaceID: "ws_1", EnvironmentID: "env_1", Scopes: []string{"genui:read"}}
	srv := NewServer(Deps{
		Authenticator: staticAuth{tokens: map[string]ports.Principal{"contract": onlyContract, "admin": admin}},
		Authorizer:    scopeAuthz{},
		GenUI:         svc,
	})
	ts := httptest.NewServer(srv.Handler())
	defer ts.Close()
	do := func(method, path, token string) (int, map[string]any) {
		req, _ := http.NewRequest(method, ts.URL+path, nil)
		req.Header.Set("Authorization", "Bearer "+token)
		res, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer res.Body.Close()
		raw, _ := io.ReadAll(res.Body)
		var out map[string]any
		_ = json.Unmarshal(raw, &out)
		return res.StatusCode, out
	}
	// Only genui:read (no sessions:read) must not read the business result envelope.
	code, out := do("GET", "/v1/genui/results/call_scope", "contract")
	if code != 403 || out["code"] != "insufficient_scope" {
		t.Fatalf("result read with only genui:read must be 403 insufficient_scope, got %d %v", code, out)
	}
	code, _ = do("POST", "/v1/genui/results/call_scope/app-ticket", "contract")
	if code != 403 {
		t.Fatalf("app-ticket with only genui:read must be 403, got %d", code)
	}
	if code, _ := do("GET", "/v1/genui/results/call_scope", "admin"); code != 200 {
		t.Fatalf("admin result read status=%d want 200", code)
	}
}
