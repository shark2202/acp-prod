package api

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"testing"

	snd "acpprod/internal/sender-transport"
)

// TestSenderAPIRejectsInvalidSecretRef covers H-09 at the sender API surface.
// A persisted bare/unresolvable secret_ref would let the sender's HMAC signer
// be driven as an oracle, so the write must fail with the platform 422.
func TestSenderAPIRejectsInvalidSecretRef(t *testing.T) {
	d := snd.New(snd.Options{DB: openSenderTestDB(t)})
	ts := newSenderAPIServer(t, d)

	post := func(body map[string]any) (int, []byte) {
		t.Helper()
		raw, err := json.Marshal(body)
		if err != nil {
			t.Fatalf("marshal body: %v", err)
		}
		req, err := http.NewRequest(http.MethodPost, ts.URL+"/v1/senders", bytes.NewReader(raw))
		if err != nil {
			t.Fatalf("request: %v", err)
		}
		req.Header.Set("Authorization", "Bearer tok")
		req.Header.Set("Content-Type", "application/json")
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatalf("POST /v1/senders: %v", err)
		}
		defer resp.Body.Close()
		out, _ := io.ReadAll(resp.Body)
		return resp.StatusCode, out
	}
	body := func(ref string) map[string]any {
		return map[string]any{
			"key": "hook", "type": "webhook",
			"spec": map[string]any{"url": "https://api.example.com/hook", "secret_ref": ref},
		}
	}

	tests := []struct {
		name string
		ref  string
	}{
		{name: "bare", ref: "attacker-controlled-value"},
		{name: "unknown scheme", ref: "secret://h"},
		{name: "env missing", ref: "env:ACP_SENDER_API_TEST_UNSET"},
		{name: "env empty", ref: "env:ACP_SENDER_API_TEST_EMPTY"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if tt.name == "env empty" {
				t.Setenv("ACP_SENDER_API_TEST_EMPTY", "  \t")
			}
			status, raw := post(body(tt.ref))
			if status != http.StatusUnprocessableEntity {
				t.Fatalf("status=%d want 422: %s", status, raw)
			}
			if !bytes.Contains(raw, []byte(`"code":"validation_failed"`)) {
				t.Fatalf("body=%s want validation_failed", raw)
			}
			if !bytes.Contains(raw, []byte(`"/spec/secret_ref"`)) {
				t.Fatalf("body=%s want pointer /spec/secret_ref", raw)
			}
			if tt.name == "bare" && bytes.Contains(raw, []byte(tt.ref)) {
				t.Fatalf("response echoes the secret value: %s", raw)
			}
		})
	}

	t.Setenv("ACP_SENDER_API_TEST_SECRET", "sender-secret-value")
	status, raw := post(body("env:ACP_SENDER_API_TEST_SECRET"))
	if status != http.StatusCreated {
		t.Fatalf("valid env status=%d want 201: %s", status, raw)
	}
	if bytes.Contains(raw, []byte("sender-secret-value")) {
		t.Fatalf("response echoes the secret value: %s", raw)
	}
	var created map[string]any
	if err := json.Unmarshal(raw, &created); err != nil {
		t.Fatalf("decode sender: %v", err)
	}
	spec, _ := created["spec"].(map[string]any)
	if spec["secret_ref"] != "env:ACP_SENDER_API_TEST_SECRET" {
		t.Fatalf("stored secret_ref=%v, want the reference", spec["secret_ref"])
	}
	if _, err := d.GetSender(t.Context(), senderTestEnv, created["id"].(string)); err != nil {
		t.Fatalf("persisted sender not readable: %v", err)
	}
}
