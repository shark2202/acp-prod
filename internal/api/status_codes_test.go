package api

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"

	"acpprod/internal/ports"
)

type codeErrAdmin struct{ err error }

func (codeErrAdmin) List(context.Context, ports.EnvScope, string, string, int) ([]map[string]any, error) {
	return nil, nil
}
func (codeErrAdmin) GetAPI(context.Context, ports.EnvScope, string) (map[string]any, error) {
	return nil, ports.ErrNotFound
}
func (a codeErrAdmin) RequestAPI(context.Context, ports.EnvScope, map[string]any) (map[string]any, error) {
	return nil, a.err
}
func (codeErrAdmin) DecideAPI(context.Context, ports.EnvScope, string, map[string]any) (map[string]any, error) {
	return nil, nil
}
func (codeErrAdmin) ListRules(context.Context, ports.EnvScope, int) ([]ports.ApprovalRule, error) {
	return nil, nil
}
func (codeErrAdmin) DeleteRule(context.Context, ports.EnvScope, string) error { return nil }

// TestProblemStatusCodeFallback pins the catalog mapping for errors that carry
// no explicit HTTPStatus: a validation failure must never surface as a 500.
func TestProblemStatusCodeFallback(t *testing.T) {
	cases := []struct {
		name      string
		err       error
		wantCode  string
		wantState int
	}{
		{"missing required field is 400", ports.New("invalid_request", "session_id is required"), "invalid_request", 400},
		{"validation failure is 422", ports.New("validation_failed", "bad field"), "validation_failed", 422},
		{"precondition is 412", ports.New("precondition_failed", "stale"), "precondition_failed", 412},
		{"not_found is 404", ports.New("not_found", "gone"), "not_found", 404},
		{"trigger_not_found is 404", ports.New("trigger_not_found", "gone"), "trigger_not_found", 404},
		{"service_unavailable is 503", ports.New("service_unavailable", "down"), "service_unavailable", 503},
		{"unknown code is 500", ports.New("totally_unknown_code", "boom"), "totally_unknown_code", 500},
	}
	p := ports.Principal{Kind: "api_key", WorkspaceID: "ws", EnvironmentID: "env", Scopes: []string{"*"}}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			srv := NewServer(Deps{
				Authenticator: staticAuth{tokens: map[string]ports.Principal{"tok": p}},
				Authorizer:    scopeAuthz{},
				ApprovalAdmin: codeErrAdmin{err: tc.err},
			})
			ts := httptest.NewServer(srv.Handler())
			defer ts.Close()
			body, _ := json.Marshal(map[string]any{"kind": "permission", "request": map[string]any{"tool": "shell"}})
			req, _ := http.NewRequest("POST", ts.URL+"/v1/approvals", bytes.NewReader(body))
			req.Header.Set("Authorization", "Bearer tok")
			req.Header.Set("Content-Type", "application/json")
			res, err := http.DefaultClient.Do(req)
			if err != nil {
				t.Fatalf("request: %v", err)
			}
			defer res.Body.Close()
			raw, _ := io.ReadAll(res.Body)
			if res.StatusCode != tc.wantState {
				t.Fatalf("status=%d want %d body=%s", res.StatusCode, tc.wantState, raw)
			}
			var doc struct {
				Title  string `json:"title"`
				Code   string `json:"code"`
				Status int    `json:"status"`
			}
			_ = json.Unmarshal(raw, &doc)
			if doc.Code != tc.wantCode || doc.Status != tc.wantState {
				t.Fatalf("doc=%+v want code=%s status=%d", doc, tc.wantCode, tc.wantState)
			}
			if tc.wantState < 500 && doc.Title == "Internal Server Error" {
				t.Fatalf("4xx must not carry Internal Server Error title: %+v", doc)
			}
		})
	}
}
