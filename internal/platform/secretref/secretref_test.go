package secretref

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"acpprod/internal/ports"
)

func TestParse(t *testing.T) {
	t.Setenv("SECRETREF_ENV_OK", " env-value ")
	t.Setenv("SECRETREF_ENV_EMPTY", "")
	t.Setenv("SECRETREF_ENV_WS", "   \t ")

	dir := t.TempDir()
	emptyPath := filepath.Join(dir, "empty")
	if err := os.WriteFile(emptyPath, []byte(" \n\t"), 0o600); err != nil {
		t.Fatalf("write empty file: %v", err)
	}
	okPath := filepath.Join(dir, "ok")
	if err := os.WriteFile(okPath, []byte("file-value\n"), 0o600); err != nil {
		t.Fatalf("write file: %v", err)
	}
	missingPath := filepath.Join(dir, "missing")

	tests := []struct {
		name      string
		ref       string
		wantKind  string
		wantValue string
		wantErr   bool
	}{
		{name: "empty", ref: "", wantErr: true},
		{name: "whitespace only", ref: "   \n\t", wantErr: true},
		{name: "bare value", ref: "bare-secret", wantErr: true},
		{name: "unknown scheme", ref: "cred://thing", wantErr: true},
		{name: "env unset", ref: "env:SECRETREF_ENV_UNSET", wantErr: true},
		{name: "env empty", ref: "env:SECRETREF_ENV_EMPTY", wantErr: true},
		{name: "env whitespace", ref: "env:SECRETREF_ENV_WS", wantErr: true},
		{name: "env missing name", ref: "env:   ", wantErr: true},
		{name: "env ok", ref: "env:SECRETREF_ENV_OK", wantKind: KindEnv, wantValue: " env-value "},
		{name: "file missing", ref: "file:" + missingPath, wantErr: true},
		{name: "file empty", ref: "file:" + emptyPath, wantErr: true},
		{name: "file missing path", ref: "file:   ", wantErr: true},
		{name: "file ok", ref: "file:" + okPath, wantKind: KindFile, wantValue: "file-value\n"},
		{name: "inline empty", ref: "inline:", wantErr: true},
		{name: "inline whitespace", ref: "inline: \t ", wantErr: true},
		{name: "inline ok", ref: "inline:inline-secret", wantKind: KindInline, wantValue: "inline-secret"},
		{name: "inline preserves value bytes", ref: "inline: padded value ", wantKind: KindInline, wantValue: " padded value "},
		{name: "literal empty", ref: "literal:", wantErr: true},
		{name: "literal whitespace", ref: "literal: \t", wantErr: true},
		{name: "literal ok", ref: "literal:literal-secret", wantKind: KindLiteral, wantValue: "literal-secret"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			kind, value, err := Parse(tt.ref)
			if tt.wantErr {
				if err == nil {
					t.Fatalf("Parse(%q) succeeded, want error", tt.ref)
				}
				var pe *ports.Error
				if !errors.As(err, &pe) {
					t.Fatalf("Parse(%q) error type %T, want *ports.Error", tt.ref, err)
				}
				if pe.Code != "secret_unresolved" || pe.HTTPStatus != 422 {
					t.Fatalf("Parse(%q) error = %+v, want secret_unresolved/422", tt.ref, pe)
				}
				if verr := Validate(tt.ref); verr == nil {
					t.Fatalf("Validate(%q) = nil, want error", tt.ref)
				}
				return
			}
			if err != nil {
				t.Fatalf("Parse(%q): %v", tt.ref, err)
			}
			if kind != tt.wantKind {
				t.Fatalf("Parse(%q) kind=%q want %q", tt.ref, kind, tt.wantKind)
			}
			if string(value) != tt.wantValue {
				t.Fatalf("Parse(%q) value=%q want %q", tt.ref, value, tt.wantValue)
			}
			if err := Validate(tt.ref); err != nil {
				t.Fatalf("Validate(%q): %v", tt.ref, err)
			}
		})
	}
}

// TestParseErrorsDoNotLeakValue pins the diagnostic rule: a rejected reference
// must never be reflected in the error text, because a bare ref is itself the
// secret value.
func TestParseErrorsDoNotLeakValue(t *testing.T) {
	const secret = "do-not-echo-this-value"
	refs := []string{
		secret,
		"unknown:" + secret,
		"env:" + secret,
		"file:" + secret,
		"inline:   ",
		"literal: \t",
	}
	for _, ref := range refs {
		_, _, err := Parse(ref)
		if err == nil {
			t.Fatalf("Parse(%q) succeeded, want error", ref)
		}
		if strings.Contains(err.Error(), secret) {
			t.Fatalf("error for %q leaks the secret value: %v", ref, err)
		}
		if verr := Validate(ref); verr == nil || strings.Contains(verr.Error(), secret) {
			t.Fatalf("Validate(%q) = %v, want non-leaking error", ref, verr)
		}
	}
}
