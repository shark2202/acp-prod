package secret

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"acpprod/internal/ports"
)

func TestResolveUsesSecretRefPolicy(t *testing.T) {
	t.Setenv("ACP_RESOLVER_TEST_SECRET", " env-secret ")
	dir := t.TempDir()
	path := filepath.Join(dir, "secret")
	if err := os.WriteFile(path, []byte("file-secret\n"), 0o600); err != nil {
		t.Fatalf("write secret file: %v", err)
	}
	r := New()
	ctx := context.Background()

	tests := []struct {
		name       string
		ref        string
		wantSource string
		wantValue  string
	}{
		{name: "env", ref: "env:ACP_RESOLVER_TEST_SECRET", wantSource: "env", wantValue: " env-secret "},
		{name: "file", ref: "file:" + path, wantSource: "file", wantValue: "file-secret\n"},
		{name: "inline", ref: "inline:inline-secret", wantSource: "inline", wantValue: "inline-secret"},
		{name: "literal", ref: "literal:literal-secret", wantSource: "literal", wantValue: "literal-secret"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := r.Resolve(ctx, tt.ref)
			if err != nil {
				t.Fatalf("Resolve(%q): %v", tt.ref, err)
			}
			if got.Source != tt.wantSource || string(got.Value) != tt.wantValue {
				t.Fatalf("Resolve(%q) = source=%q value=%q, want %q/%q",
					tt.ref, got.Source, got.Value, tt.wantSource, tt.wantValue)
			}
		})
	}
}

// TestResolveRejectsBareAndUnresolved is the regression test for the old
// default: branch, which returned the raw reference as the secret value.
func TestResolveRejectsBareAndUnresolved(t *testing.T) {
	const bare = "bare-plaintext-secret"
	r := New()
	ctx := context.Background()
	for _, ref := range []string{bare, "unknown:" + bare, "env:ACP_RESOLVER_TEST_UNSET", "inline:   ", "literal:"} {
		_, err := r.Resolve(ctx, ref)
		if err == nil {
			t.Fatalf("Resolve(%q) succeeded, want secret_unresolved", ref)
		}
		var pe *ports.Error
		if !errors.As(err, &pe) || pe.Code != "secret_unresolved" || pe.HTTPStatus != 422 {
			t.Fatalf("Resolve(%q) error=%v, want secret_unresolved/422", ref, err)
		}
		if strings.Contains(err.Error(), bare) {
			t.Fatalf("Resolve(%q) error leaks the secret: %v", ref, err)
		}
	}
}

func TestPresent(t *testing.T) {
	t.Setenv("ACP_RESOLVER_PRESENT_SECRET", "present")
	r := New()
	ctx := context.Background()

	if ok, err := r.Present(ctx, "env:ACP_RESOLVER_PRESENT_SECRET"); err != nil || !ok {
		t.Fatalf("Present(set env) = %v, %v; want true, nil", ok, err)
	}
	for _, ref := range []string{"env:ACP_RESOLVER_PRESENT_UNSET", "bare-present-value"} {
		ok, err := r.Present(ctx, ref)
		if err != nil || ok {
			t.Fatalf("Present(%q) = %v, %v; want false, nil for unresolved", ref, ok, err)
		}
	}
}
