package appserver

import (
	"os"
	"reflect"
	"testing"
	"time"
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

// TestParseACPProtocolVersion pins FR-S7 startup selection: empty keeps the
// stable v1 default, 1 and 2 are accepted, and everything else fails startup
// instead of silently falling back.
func TestParseACPProtocolVersion(t *testing.T) {
	cases := []struct {
		raw     string
		want    int
		wantErr bool
	}{
		{raw: "", want: 1},
		{raw: "  ", want: 1},
		{raw: "1", want: 1},
		{raw: "2", want: 2},
		{raw: " 2 ", want: 2},
		{raw: "0", wantErr: true},
		{raw: "3", wantErr: true},
		{raw: "99", wantErr: true},
		{raw: "-1", wantErr: true},
		{raw: "v2", wantErr: true},
	}
	for _, tc := range cases {
		got, err := parseACPProtocolVersion(tc.raw)
		if tc.wantErr {
			if err == nil {
				t.Fatalf("parseACPProtocolVersion(%q)=%d, want error", tc.raw, got)
			}
			continue
		}
		if err != nil {
			t.Fatalf("parseACPProtocolVersion(%q): %v", tc.raw, err)
		}
		if got != tc.want {
			t.Fatalf("parseACPProtocolVersion(%q)=%d want %d", tc.raw, got, tc.want)
		}
	}
}

func boolPtr(v bool) *bool                  { return &v }
func durPtr(v time.Duration) *time.Duration { return &v }
func intPtr(v int) *int                     { return &v }

func TestResolveHotReloadBoolPrecedence(t *testing.T) {
	cases := []struct {
		name   string
		cliSet bool
		cli    bool
		env    *bool
		file   *bool
		def    bool
		want   bool
	}{
		{"built-in default", false, true, nil, nil, true, true},
		{"file false is explicit", false, true, nil, boolPtr(false), true, false},
		{"env wins over file", false, true, boolPtr(true), boolPtr(false), true, true},
		{"cli wins over env and file", true, false, boolPtr(true), boolPtr(true), true, false},
		{"explicit cli false beats built-in true", true, false, nil, nil, true, false},
		{"file true", false, false, nil, boolPtr(true), true, true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := resolveHotReloadBool(tc.cliSet, tc.cli, tc.env, tc.file, tc.def); got != tc.want {
				t.Fatalf("resolveHotReloadBool()=%v want %v", got, tc.want)
			}
		})
	}
}

func TestResolveHotReloadDurationPrecedence(t *testing.T) {
	cases := []struct {
		name   string
		cliSet bool
		cli    time.Duration
		env    *time.Duration
		file   *time.Duration
		def    time.Duration
		want   time.Duration
	}{
		{"built-in default", false, time.Second, nil, nil, 500 * time.Millisecond, 500 * time.Millisecond},
		{"file wins over default", false, time.Second, nil, durPtr(1500 * time.Millisecond), 500 * time.Millisecond, 1500 * time.Millisecond},
		{"env wins over file", false, time.Second, durPtr(2 * time.Second), durPtr(1500 * time.Millisecond), 500 * time.Millisecond, 2 * time.Second},
		{"cli wins over env and file", true, 3 * time.Second, durPtr(2 * time.Second), durPtr(1500 * time.Millisecond), 500 * time.Millisecond, 3 * time.Second},
		{"explicit cli zero is preserved", true, 0, durPtr(2 * time.Second), durPtr(1500 * time.Millisecond), 500 * time.Millisecond, 0},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := resolveHotReloadDuration(tc.cliSet, tc.cli, tc.env, tc.file, tc.def); got != tc.want {
				t.Fatalf("resolveHotReloadDuration()=%v want %v", got, tc.want)
			}
		})
	}
}

func TestHotReloadDurationConversion(t *testing.T) {
	if got := hotReloadDuration(nil, time.Second); got != nil {
		t.Fatalf("nil value must stay nil, got %v", got)
	}
	if got := hotReloadDuration(intPtr(2), time.Second); got == nil || *got != 2*time.Second {
		t.Fatalf("2 seconds = %v", got)
	}
	if got := hotReloadDuration(intPtr(1500), time.Millisecond); got == nil || *got != 1500*time.Millisecond {
		t.Fatalf("1500 ms = %v", got)
	}
}

func TestLookupEnvHelpers(t *testing.T) {
	const (
		boolKey = "ACP_PROD_TEST_HOT_RELOAD_BOOL"
		durKey  = "ACP_PROD_TEST_HOT_RELOAD_DURATION"
	)
	if got := lookupEnvBool(os.Getenv, "ACP_PROD_TEST_HOT_RELOAD_UNSET"); got != nil {
		t.Fatalf("unset bool=%v want nil", got)
	}
	if got := lookupEnvDuration(os.Getenv, "ACP_PROD_TEST_HOT_RELOAD_UNSET"); got != nil {
		t.Fatalf("unset duration=%v want nil", got)
	}
	t.Setenv(boolKey, "0")
	if got := lookupEnvBool(os.Getenv, boolKey); got == nil || *got {
		t.Fatalf("explicit 0 env=%v want false", got)
	}
	t.Setenv(boolKey, "not-a-bool")
	if got := lookupEnvBool(os.Getenv, boolKey); got != nil {
		t.Fatalf("invalid bool env=%v want nil", got)
	}
	t.Setenv(durKey, "2500ms")
	if got := lookupEnvDuration(os.Getenv, durKey); got == nil || *got != 2500*time.Millisecond {
		t.Fatalf("duration env=%v want 2.5s", got)
	}
	t.Setenv(durKey, "not-a-duration")
	if got := lookupEnvDuration(os.Getenv, durKey); got != nil {
		t.Fatalf("invalid duration env=%v want nil", got)
	}
}
