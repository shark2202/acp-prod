package app_test

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"

	"acpprod/internal/app"
	"acpprod/internal/ports"
)

func writeConfigFile(t *testing.T, dir, name string, doc any) {
	t.Helper()
	raw, err := json.Marshal(doc)
	if err != nil {
		t.Fatalf("marshal %s: %v", name, err)
	}
	if err := os.WriteFile(filepath.Join(dir, name), raw, 0o644); err != nil {
		t.Fatalf("write %s: %v", name, err)
	}
}

func startBConfig(t *testing.T, cfgDir string) (*app.Runtime, *httptest.Server) {
	t.Helper()
	access, err := app.NewAccess(app.AccessConfig{
		ObjectRoot:    t.TempDir(),
		APIBaseURL:    "http://127.0.0.1",
		Token:         apiToken,
		WorkspaceID:   "default",
		EnvironmentID: "dev",
		Scopes:        []string{"admin:*"},
		LogWriter:     io.Discard,
	})
	if err != nil {
		t.Fatalf("NewAccess: %v", err)
	}
	mail := &fakeEmailTransport{}
	rt, err := app.NewRuntime(context.Background(), app.RuntimeConfig{
		DBPath:           filepath.Join(t.TempDir(), "acp.db"),
		AgentKey:         "fake",
		AgentArgv:        helperArgv(),
		SenderTransports: map[string]ports.SenderTransport{"email": mail},
		ChannelModules: map[string]func() ports.ChannelModule{
			"local": func() ports.ChannelModule { return newAppTestChannel() },
		},
		RuntimeVersion: "1.0.0",
		ConfigDir:      cfgDir,
	})
	if err != nil {
		t.Fatalf("NewRuntime: %v", err)
	}
	access.AttachRuntime(rt)
	if _, err := access.Health.Check(context.Background()); err != nil {
		t.Fatalf("health check: %v", err)
	}
	srv := httptest.NewServer(access.Handler())
	t.Cleanup(func() {
		srv.Close()
		rt.Close()
		access.Close()
	})
	return rt, srv
}

func itemsWithKey(t *testing.T, srv *httptest.Server, path, envelope, key string) []map[string]any {
	t.Helper()
	out := callJSON(t, authReq(t, "GET", srv.URL+path, nil), http.StatusOK)
	raw, _ := out[envelope].([]any)
	var hits []map[string]any
	for _, r := range raw {
		if m, ok := r.(map[string]any); ok && m["key"] == key {
			hits = append(hits, m)
		}
	}
	return hits
}

// TestB_ConfigFileFace proves the config-bundle file face projects Sender/Channel
// (+ Plugin and Binding) items into the operational tables, idempotently.
func TestB_ConfigFileFace(t *testing.T) {
	cfgDir := t.TempDir()
	writeConfigFile(t, cfgDir, "senders.json", map[string]any{
		"version": 1,
		"items": []any{map[string]any{
			"key":  "mail",
			"name": "Primary mail",
			"spec": map[string]any{"type": "email", "from_email": "bot@acme.test"},
		}},
	})
	writeConfigFile(t, cfgDir, "channels.json", map[string]any{
		"version": 1,
		"items": []any{map[string]any{
			"key":  "room",
			"spec": map[string]any{"kind": "chat", "plugin": "local", "direction": "bidirectional"},
		}},
	})
	writeConfigFile(t, cfgDir, "plugins.json", map[string]any{
		"version": 1,
		"plugins": []any{map[string]any{
			"key": "local", "kind": "channel", "integration": "builtin", "version": "1.0.0",
		}},
	})

	rt, srv := startBConfig(t, cfgDir)

	if got := itemsWithKey(t, srv, "/v1/senders", "senders", "mail"); len(got) != 1 {
		t.Fatalf("sender not projected from senders.json: %v", got)
	}
	// channel projections expose kind/plugin, not the config key.
	chans := callJSON(t, authReq(t, "GET", srv.URL+"/v1/channels", nil), http.StatusOK)
	rawChans, _ := chans["channels"].([]any)
	nChat := 0
	for _, r := range rawChans {
		if m, ok := r.(map[string]any); ok && m["kind"] == "chat" && m["plugin"] == "local" {
			nChat++
		}
	}
	if nChat != 1 {
		t.Fatalf("channel not projected from channels.json: %v", chans["channels"])
	}
	if got := itemsWithKey(t, srv, "/v1/plugins", "plugins", "local"); len(got) != 1 {
		t.Fatalf("plugin not projected from plugins.json: %v", got)
	}

	// Re-applying the same bundle is idempotent: no duplicate operational rows.
	if err := rt.ApplyConfig(context.Background()); err != nil {
		t.Fatalf("re-apply config: %v", err)
	}
	if got := itemsWithKey(t, srv, "/v1/senders", "senders", "mail"); len(got) != 1 {
		t.Fatalf("sender duplicated on re-apply: %v", got)
	}
	chans2 := callJSON(t, authReq(t, "GET", srv.URL+"/v1/channels", nil), http.StatusOK)
	rawChans2, _ := chans2["channels"].([]any)
	if len(rawChans2) != 1 {
		t.Fatalf("channel duplicated on re-apply: %v", chans2["channels"])
	}

	// bindings.json references an operational session; project once it exists.
	sid := createSession(t, srv)
	writeConfigFile(t, cfgDir, "bindings.json", map[string]any{
		"version": 1,
		"items": []any{map[string]any{
			"key": "b1",
			"spec": map[string]any{
				"channel": "room", "session": sid, "target": map[string]any{"room": "r1"},
			},
		}},
	})
	if err := rt.ApplyConfig(context.Background()); err != nil {
		t.Fatalf("apply bindings: %v", err)
	}
	binds := callJSON(t, authReq(t, "GET", srv.URL+"/v1/bindings", nil), http.StatusOK)
	rawBinds, _ := binds["bindings"].([]any)
	if len(rawBinds) != 1 {
		t.Fatalf("binding not projected from bindings.json: %v", binds["bindings"])
	}
	if b, _ := rawBinds[0].(map[string]any); b["session_id"] != sid {
		t.Fatalf("binding session=%v want %s", rawBinds[0], sid)
	}

	// A binding pointing at a missing session is skipped, not fatal.
	writeConfigFile(t, cfgDir, "bindings.json", map[string]any{
		"version": 1,
		"items": []any{
			map[string]any{"key": "b1", "spec": map[string]any{
				"channel": "room", "session": sid, "target": map[string]any{"room": "r1"},
			}},
			map[string]any{"key": "b2", "spec": map[string]any{
				"channel": "room", "session": "ghost-session", "target": map[string]any{"room": "r2"},
			}},
		},
	})
	if err := rt.ApplyConfig(context.Background()); err != nil {
		t.Fatalf("apply bindings with dangling session should skip, got: %v", err)
	}
}
