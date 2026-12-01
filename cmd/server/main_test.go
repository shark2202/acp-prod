package main

import (
	"reflect"
	"testing"
)

// TestParseEnvJSON pins the ACP_PROD_AGENT_ENV_JSON contract: a JSON object of
// string values becomes the explicit child env overlay; malformed input or
// non-string values fail closed instead of being coerced.
func TestParseEnvJSON(t *testing.T) {
	cases := []struct {
		name    string
		raw     string
		want    map[string]string
		wantErr bool
	}{
		{name: "empty means no overlay", raw: "  ", want: nil},
		{
			name: "object",
			raw:  `{"OPCTEAM_CODE_USE_OPCTEAM":"1","X":"y=z"}`,
			want: map[string]string{"OPCTEAM_CODE_USE_OPCTEAM": "1", "X": "y=z"},
		},
		{name: "non-string value rejected", raw: `{"A":1}`, wantErr: true},
		{name: "bad json rejected", raw: `{`, wantErr: true},
		{name: "invalid key rejected", raw: `{"A=B":"x"}`, wantErr: true},
		{name: "NUL value rejected", raw: "{\"A\":\"x\\u0000\"}", wantErr: true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, err := parseEnvJSON(tc.raw)
			if tc.wantErr {
				if err == nil {
					t.Fatalf("parseEnvJSON(%q) = %v, want error", tc.raw, got)
				}
				return
			}
			if err != nil {
				t.Fatalf("parseEnvJSON(%q): %v", tc.raw, err)
			}
			if !reflect.DeepEqual(got, tc.want) {
				t.Fatalf("parseEnvJSON(%q) = %v, want %v", tc.raw, got, tc.want)
			}
		})
	}
}

// TestSplitPatterns pins the ACP_PROD_AGENT_ENV_ALLOW parsing: comma-separated
// patterns, spaces trimmed, empty entries dropped, empty input = nil.
func TestSplitPatterns(t *testing.T) {
	cases := []struct {
		raw  string
		want []string
	}{
		{"", nil},
		{"   ", nil},
		{"OPCTEAM_*", []string{"OPCTEAM_*"}},
		{" A , B_* ,, ", []string{"A", "B_*"}},
	}
	for _, tc := range cases {
		if got := splitPatterns(tc.raw); !reflect.DeepEqual(got, tc.want) {
			t.Fatalf("splitPatterns(%q) = %v, want %v", tc.raw, got, tc.want)
		}
	}
}
