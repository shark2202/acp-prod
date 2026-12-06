package api

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"acpprod/internal/platform/db"
	"acpprod/internal/ports"
	wh "acpprod/internal/webhook-matcher"
)

func newWebhookAPIServer(t *testing.T) *httptest.Server {
	t.Helper()
	database, err := db.Open(":memory:")
	if err != nil {
		t.Fatalf("open db: %v", err)
	}
	if err := database.Migrate(context.Background()); err != nil {
		t.Fatalf("migrate: %v", err)
	}
	t.Cleanup(func() { _ = database.Close() })
	ing := wh.New(database, wh.Options{})
	t.Cleanup(ing.Close)
	srv := NewServer(Deps{
		Authenticator: staticAuth{tokens: map[string]ports.Principal{"tok": testPrincipal()}},
		WebhookStore:  ing,
	})
	ts := httptest.NewServer(srv.Handler())
	t.Cleanup(ts.Close)
	return ts
}

func webhookAPIRequest(t *testing.T, ts *httptest.Server, method, path string, body map[string]any) (int, []byte) {
	t.Helper()
	raw, err := json.Marshal(body)
	if err != nil {
		t.Fatalf("marshal body: %v", err)
	}
	req, err := http.NewRequest(method, ts.URL+path, bytes.NewReader(raw))
	if err != nil {
		t.Fatalf("request: %v", err)
	}
	req.Header.Set("Authorization", "Bearer tok")
	req.Header.Set("Content-Type", "application/json")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("%s %s: %v", method, path, err)
	}
	defer resp.Body.Close()
	out, _ := io.ReadAll(resp.Body)
	return resp.StatusCode, out
}

// TestWebhookAPIRejectsInvalidSecretRef covers H-09 at the access plane: the
// API must return the platform policy's 422 (never persist a bare reference or
// an unset env target) and must not reflect the supplied value back.
func TestWebhookAPIRejectsInvalidSecretRef(t *testing.T) {
	ts := newWebhookAPIServer(t)

	tests := []struct {
		name    string
		body    map[string]any
		pointer string
		secret  string
	}{
		{
			name:    "bare secret_ref",
			body:    map[string]any{"name": "bare", "secret_ref": "attacker-controlled-value"},
			pointer: "/secret_ref",
			secret:  "attacker-controlled-value",
		},
		{
			name:    "env missing",
			body:    map[string]any{"name": "env", "secret_ref": "env:ACP_WEBHOOK_API_TEST_UNSET"},
			pointer: "/secret_ref",
			secret:  "ACP_WEBHOOK_API_TEST_UNSET",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			status, raw := webhookAPIRequest(t, ts, http.MethodPost, "/v1/webhook-endpoints", tt.body)
			if status != http.StatusUnprocessableEntity {
				t.Fatalf("status=%d want 422: %s", status, raw)
			}
			if !bytes.Contains(raw, []byte(`"code":"validation_failed"`)) {
				t.Fatalf("body=%s want validation_failed", raw)
			}
			if !bytes.Contains(raw, []byte(`"`+tt.pointer+`"`)) {
				t.Fatalf("body=%s want pointer %s", raw, tt.pointer)
			}
			if bytes.Contains(raw, []byte(tt.secret)) {
				t.Fatalf("response echoes the secret value: %s", raw)
			}
		})
	}

	status, raw := webhookAPIRequest(t, ts, http.MethodPost, "/v1/webhook-endpoints", map[string]any{
		"name": "literal", "secret_ref": "literal:literal-secret",
	})
	if status != http.StatusCreated {
		t.Fatalf("valid literal status=%d want 201: %s", status, raw)
	}
	if bytes.Contains(raw, []byte("literal-secret")) {
		t.Fatalf("create response echoes the secret: %s", raw)
	}
	var created map[string]any
	if err := json.Unmarshal(raw, &created); err != nil {
		t.Fatalf("decode created endpoint: %v", err)
	}
	id, _ := created["id"].(string)
	if id == "" {
		t.Fatalf("created endpoint has no id: %s", raw)
	}

	status, raw = webhookAPIRequest(t, ts, http.MethodPost, "/v1/webhook-endpoints", map[string]any{
		"name": "plain", "secret": "plain-secret",
	})
	if status != http.StatusCreated {
		t.Fatalf("valid secret status=%d want 201: %s", status, raw)
	}
	if bytes.Contains(raw, []byte("plain-secret")) {
		t.Fatalf("create response echoes the secret: %s", raw)
	}

	// Rotation uses the same policy as create.
	status, raw = webhookAPIRequest(t, ts, http.MethodPatch, "/v1/webhook-endpoints/"+id, map[string]any{
		"secret_ref": "attacker-rotated-value",
	})
	if status != http.StatusUnprocessableEntity {
		t.Fatalf("bare rotation status=%d want 422: %s", status, raw)
	}
	if bytes.Contains(raw, []byte("attacker-rotated-value")) {
		t.Fatalf("rotation response echoes the secret: %s", raw)
	}
	status, raw = webhookAPIRequest(t, ts, http.MethodPatch, "/v1/webhook-endpoints/"+id, map[string]any{
		"secret_ref": "env:ACP_WEBHOOK_API_TEST_UNSET",
	})
	if status != http.StatusUnprocessableEntity {
		t.Fatalf("unset env rotation status=%d want 422: %s", status, raw)
	}
	status, raw = webhookAPIRequest(t, ts, http.MethodPatch, "/v1/webhook-endpoints/"+id, map[string]any{
		"secret_ref": "literal:rotated-secret",
	})
	if status != http.StatusOK {
		t.Fatalf("valid rotation status=%d want 200: %s", status, raw)
	}
	if bytes.Contains(raw, []byte("rotated-secret")) {
		t.Fatalf("rotation response echoes the secret: %s", raw)
	}
	if !strings.Contains(string(raw), id) {
		t.Fatalf("rotation response missing id: %s", raw)
	}
}
