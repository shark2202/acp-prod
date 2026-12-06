package sender

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"acpprod/internal/ports"
)

// TestUpsertSenderSecretRefPolicy covers H-09 on the sender write path: a bare
// or unresolvable secret_ref must never be persisted, because the outbound
// webhook signer would then MAC attacker-controlled bodies with a value the
// server does not control.
func TestUpsertSenderSecretRefPolicy(t *testing.T) {
	d := New(Options{DB: openDB(t)})
	ctx := context.Background()
	body := func(ref string) map[string]any {
		return map[string]any{
			"key": "hook", "type": "webhook",
			"spec": map[string]any{"url": "https://api.example.com/hook", "secret_ref": ref},
		}
	}

	for _, tt := range []struct {
		name string
		ref  string
	}{
		{name: "bare", ref: "attacker-controlled-value"},
		{name: "empty", ref: ""},
		{name: "unknown scheme", ref: "secret://h"},
		{name: "env missing", ref: "env:ACP_SENDER_TEST_UNSET"},
		{name: "env empty", ref: "env:ACP_SENDER_TEST_EMPTY"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			if tt.name == "env empty" {
				t.Setenv("ACP_SENDER_TEST_EMPTY", "   ")
			}
			_, err := d.UpsertSender(ctx, env, body(tt.ref))
			if err == nil {
				t.Fatalf("UpsertSender(%q) succeeded, want validation failure", tt.ref)
			}
			var pe *ports.Error
			if !errors.As(err, &pe) || pe.Code != "validation_failed" || pe.HTTPStatus != 422 {
				t.Fatalf("error=%v, want validation_failed/422", err)
			}
			if len(pe.Pointers) != 1 || pe.Pointers[0] != "/spec/secret_ref" {
				t.Fatalf("pointers=%v, want /spec/secret_ref", pe.Pointers)
			}
			if tt.name == "bare" && strings.Contains(err.Error(), tt.ref) {
				t.Fatalf("error reflects the secret value: %v", err)
			}
		})
	}
	if list, err := d.ListSenders(ctx, env, 10); err != nil || len(list) != 0 {
		t.Fatalf("senders=%v err=%v, want none after rejected upserts", list, err)
	}

	t.Setenv("ACP_SENDER_TEST_ENV", "sender-secret-value")
	out, err := d.UpsertSender(ctx, env, body("env:ACP_SENDER_TEST_ENV"))
	if err != nil {
		t.Fatalf("valid env secret_ref: %v", err)
	}
	raw, _ := json.Marshal(out)
	if strings.Contains(string(raw), "sender-secret-value") {
		t.Fatalf("response echoes the secret value: %s", raw)
	}
	spec, _ := out["spec"].(map[string]any)
	if spec["secret_ref"] != "env:ACP_SENDER_TEST_ENV" {
		t.Fatalf("stored secret_ref=%v", spec["secret_ref"])
	}
}
