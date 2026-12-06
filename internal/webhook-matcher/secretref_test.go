package webhookmatcher

import (
	"context"
	"errors"
	"slices"
	"strings"
	"testing"
	"time"

	"acpprod/internal/platform/db"
	"acpprod/internal/ports"
)

func storedSecretRef(t *testing.T, d *db.DB, id string) string {
	t.Helper()
	var ref string
	if err := d.QueryRow(`SELECT secret_ref FROM webhook_endpoint WHERE id = ?`, id).Scan(&ref); err != nil {
		t.Fatalf("read secret_ref: %v", err)
	}
	return ref
}

func TestCreateEndpointSecretRefPolicy(t *testing.T) {
	d := openDB(t)
	ing := newIngress(t, d, nil, nil, time.Date(2026, 12, 1, 12, 0, 0, 0, time.UTC))
	ctx := context.Background()

	bad := []struct {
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
			body:    map[string]any{"name": "env", "secret_ref": "env:ACP_WEBHOOK_TEST_UNSET"},
			pointer: "/secret_ref",
			secret:  "ACP_WEBHOOK_TEST_UNSET",
		},
		{
			name:    "unknown scheme",
			body:    map[string]any{"name": "scheme", "secret_ref": "cred://thing"},
			pointer: "/secret_ref",
			secret:  "cred://thing",
		},
		{
			name:    "empty secret",
			body:    map[string]any{"name": "empty", "secret": ""},
			pointer: "/secret",
			secret:  "",
		},
	}
	for _, tt := range bad {
		t.Run(tt.name, func(t *testing.T) {
			_, err := ing.CreateEndpoint(ctx, testEnv, tt.body)
			if err == nil {
				t.Fatal("CreateEndpoint succeeded, want validation failure")
			}
			var pe *ports.Error
			if !errors.As(err, &pe) || pe.Code != "validation_failed" || pe.HTTPStatus != 422 {
				t.Fatalf("error=%v, want validation_failed/422", err)
			}
			if !slices.Contains(pe.Pointers, tt.pointer) {
				t.Fatalf("pointers=%v, want %s", pe.Pointers, tt.pointer)
			}
			if tt.secret != "" && strings.Contains(err.Error(), tt.secret) {
				t.Fatalf("error reflects the secret value: %v", err)
			}
		})
	}
	var count int
	if err := d.QueryRow(`SELECT COUNT(*) FROM webhook_endpoint`).Scan(&count); err != nil {
		t.Fatalf("count endpoints: %v", err)
	}
	if count != 0 {
		t.Fatalf("endpoints=%d, want 0 after rejected creates", count)
	}

	out, err := ing.CreateEndpoint(ctx, testEnv, map[string]any{
		"name": "literal", "secret_ref": "literal:literal-secret",
	})
	if err != nil {
		t.Fatalf("create literal endpoint: %v", err)
	}
	if got := storedSecretRef(t, d, out["id"].(string)); got != "literal:literal-secret" {
		t.Fatalf("stored secret_ref=%q, want literal:literal-secret", got)
	}
	if _, echoed := out["secret"]; echoed {
		t.Fatalf("create response echoes secret: %v", out)
	}

	out, err = ing.CreateEndpoint(ctx, testEnv, map[string]any{
		"name": "plain", "secret": "plain-secret",
	})
	if err != nil {
		t.Fatalf("create secret endpoint: %v", err)
	}
	if got := storedSecretRef(t, d, out["id"].(string)); got != "literal:plain-secret" {
		t.Fatalf("stored secret_ref=%q, want literal:plain-secret", got)
	}
	if _, echoed := out["secret"]; echoed {
		t.Fatalf("create response echoes secret: %v", out)
	}
}

func TestUpdateEndpointSecretRefPolicy(t *testing.T) {
	d := openDB(t)
	ing := newIngress(t, d, nil, nil, time.Date(2026, 12, 1, 12, 0, 0, 0, time.UTC))
	ctx := context.Background()
	out, err := ing.CreateEndpoint(ctx, testEnv, map[string]any{
		"name": "rotate", "secret_ref": "literal:original",
	})
	if err != nil {
		t.Fatalf("create: %v", err)
	}
	id := out["id"].(string)

	for _, tt := range []struct {
		name   string
		secret string
	}{
		{name: "bare secret_ref", secret: "attacker-controlled-value"},
		{name: "env missing", secret: "env:ACP_WEBHOOK_TEST_UNSET"},
		{name: "unknown scheme", secret: "cred://thing"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			_, err := ing.UpdateEndpoint(ctx, testEnv, id, map[string]any{"secret_ref": tt.secret})
			if err == nil {
				t.Fatal("UpdateEndpoint succeeded, want validation failure")
			}
			var pe *ports.Error
			if !errors.As(err, &pe) || pe.Code != "validation_failed" || pe.HTTPStatus != 422 {
				t.Fatalf("error=%v, want validation_failed/422", err)
			}
			if !slices.Contains(pe.Pointers, "/secret_ref") {
				t.Fatalf("pointers=%v, want /secret_ref", pe.Pointers)
			}
			if strings.Contains(err.Error(), tt.secret) {
				t.Fatalf("error reflects the secret value: %v", err)
			}
			if got := storedSecretRef(t, d, id); got != "literal:original" {
				t.Fatalf("stored secret_ref=%q, want unchanged literal:original", got)
			}
		})
	}

	if _, err := ing.UpdateEndpoint(ctx, testEnv, id, map[string]any{"secret_ref": "literal:rotated"}); err != nil {
		t.Fatalf("rotate to literal: %v", err)
	}
	if got := storedSecretRef(t, d, id); got != "literal:rotated" {
		t.Fatalf("stored secret_ref=%q, want literal:rotated", got)
	}
	if _, err := ing.UpdateEndpoint(ctx, testEnv, id, map[string]any{"secret": "rotated-plain"}); err != nil {
		t.Fatalf("rotate to secret: %v", err)
	}
	if got := storedSecretRef(t, d, id); got != "literal:rotated-plain" {
		t.Fatalf("stored secret_ref=%q, want literal:rotated-plain", got)
	}
}
