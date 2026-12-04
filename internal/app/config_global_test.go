package app

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func writeGlobalConfig(t *testing.T, dir, body string) {
	t.Helper()
	if err := os.WriteFile(filepath.Join(dir, "acp_prod.json"), []byte(body), 0o644); err != nil {
		t.Fatalf("write acp_prod.json: %v", err)
	}
}

func TestLoadGlobalHotReloadAbsent(t *testing.T) {
	for _, dir := range []string{"", t.TempDir()} {
		got, err := LoadGlobalHotReload(dir)
		if err != nil {
			t.Fatalf("LoadGlobalHotReload(%q): %v", dir, err)
		}
		if got.Enabled != nil || got.DebounceMS != nil || got.PollIntervalSeconds != nil || got.Writeback != nil {
			t.Fatalf("absent file must keep every field unset, got %+v", got)
		}
	}
}

func TestLoadGlobalHotReloadExplicitValues(t *testing.T) {
	dir := t.TempDir()
	writeGlobalConfig(t, dir, `{
		"version": 1,
		"workspace": "ws",
		"environment": "dev",
		"hot_reload": {
			"enabled": false,
			"debounce_ms": 1500,
			"poll_interval_seconds": 2,
			"writeback": "atomic"
		}
	}`)
	got, err := LoadGlobalHotReload(dir)
	if err != nil {
		t.Fatalf("LoadGlobalHotReload: %v", err)
	}
	if got.Enabled == nil || *got.Enabled {
		t.Fatalf("enabled=%v want explicit false", got.Enabled)
	}
	if got.DebounceMS == nil || *got.DebounceMS != 1500 {
		t.Fatalf("debounce_ms=%v want 1500", got.DebounceMS)
	}
	if got.PollIntervalSeconds == nil || *got.PollIntervalSeconds != 2 {
		t.Fatalf("poll_interval_seconds=%v want 2", got.PollIntervalSeconds)
	}
	if got.Writeback == nil || *got.Writeback != "atomic" {
		t.Fatalf("writeback=%v want atomic", got.Writeback)
	}
}

func TestLoadGlobalHotReloadPartialSectionKeepsUnsetFields(t *testing.T) {
	dir := t.TempDir()
	writeGlobalConfig(t, dir, `{"hot_reload":{"enabled":true}}`)
	got, err := LoadGlobalHotReload(dir)
	if err != nil {
		t.Fatalf("LoadGlobalHotReload: %v", err)
	}
	if got.Enabled == nil || !*got.Enabled {
		t.Fatalf("enabled=%v want explicit true", got.Enabled)
	}
	if got.DebounceMS != nil || got.PollIntervalSeconds != nil || got.Writeback != nil {
		t.Fatalf("omitted fields must stay nil: %+v", got)
	}
}

func TestLoadGlobalHotReloadFailsClosed(t *testing.T) {
	cases := []struct {
		name string
		body string
		want string
	}{
		{"malformed", `{"hot_reload":`, "JSON object"},
		{"root array", `[]`, "JSON object"},
		{"null section", `{"hot_reload":null}`, "hot_reload"},
		{"array section", `{"hot_reload":[]}`, "hot_reload"},
		{"enabled string", `{"hot_reload":{"enabled":"true"}}`, "hot_reload.enabled"},
		{"enabled null", `{"hot_reload":{"enabled":null}}`, "hot_reload.enabled"},
		{"debounce below minimum", `{"hot_reload":{"debounce_ms":49}}`, "hot_reload.debounce_ms"},
		{"debounce above maximum", `{"hot_reload":{"debounce_ms":5001}}`, "hot_reload.debounce_ms"},
		{"debounce fractional", `{"hot_reload":{"debounce_ms":500.5}}`, "hot_reload.debounce_ms"},
		{"debounce string", `{"hot_reload":{"debounce_ms":"500"}}`, "hot_reload.debounce_ms"},
		{"debounce null", `{"hot_reload":{"debounce_ms":null}}`, "hot_reload.debounce_ms"},
		{"poll below minimum", `{"hot_reload":{"poll_interval_seconds":0}}`, "hot_reload.poll_interval_seconds"},
		{"poll above maximum", `{"hot_reload":{"poll_interval_seconds":301}}`, "hot_reload.poll_interval_seconds"},
		{"poll string", `{"hot_reload":{"poll_interval_seconds":"2"}}`, "hot_reload.poll_interval_seconds"},
		{"writeback unsupported", `{"hot_reload":{"writeback":"rename"}}`, "hot_reload.writeback"},
		{"writeback number", `{"hot_reload":{"writeback":1}}`, "hot_reload.writeback"},
		{"unknown field", `{"hot_reload":{"interval_ms":5}}`, "hot_reload.interval_ms"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			writeGlobalConfig(t, dir, tc.body)
			_, err := LoadGlobalHotReload(dir)
			if err == nil {
				t.Fatalf("LoadGlobalHotReload(%s) succeeded, want error", tc.body)
			}
			if !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("error %q does not mention %q", err, tc.want)
			}
		})
	}
}
