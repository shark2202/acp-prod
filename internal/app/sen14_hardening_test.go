package app_test

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"testing"
	"time"

	"acpprod/internal/app"
	"acpprod/internal/notifier"
	"acpprod/internal/ports"
)

// A process row that claims a channel already bound by a compiled-in source
// notifier must be rejected, not replace the source implementation: exactly one
// binding wins and it is the source form.
func testAppSEN14SourceBindingWinsDuplicateProcess(t *testing.T) {
	capturePath := filepath.Join(t.TempDir(), "duplicate-process.json")
	var sourceCalls int
	_, rt, srv := startA3RuntimeWith(t, filepath.Join(t.TempDir(), "sen14-dup.db"), helperArgv("resume=1"), nil, "", func(cfg *app.RuntimeConfig) {
		cfg.SourceNotifiers = map[string]func() ports.Notifier{
			"dup.notify": func() ports.Notifier {
				return notifier.FuncNotifier(func(context.Context, ports.NotificationEnvelope) (ports.DeliveryReceipt, error) {
					sourceCalls++
					return ports.DeliveryReceipt{ID: "ntf_source", Status: "delivered", At: time.Now().UTC()}, nil
				})
			},
		}
	})
	sid := createSession(t, srv)
	park(t, rt, sid, "ask_user")

	spec := ports.PluginSpec{
		Key: "dup.notify", Kind: "notifier", Integration: "process", Version: "1.0.0",
		Entrypoint: sen14NotifierArgv("capture=" + capturePath),
		Config:     map[string]any{"env_allow": []any{"PATH", "HOME", "TMPDIR"}},
	}
	if _, err := rt.Plugin.Install(context.Background(), spec); err != nil {
		t.Fatalf("install duplicate process notifier: %v", err)
	}
	if err := rt.RefreshNotifiers(context.Background()); err != nil {
		t.Fatalf("refresh notifiers: %v", err)
	}

	rc, err := rt.Notifier.Send(context.Background(), ports.NotificationEnvelope{
		NotificationID: "ntf_dup", EscalationID: "esc_dup", Channel: "dup.notify",
		Text: "duplicate", ReplyToken: "tok_dup", CreatedAt: time.Now().UTC(),
	})
	if err != nil {
		t.Fatalf("send to duplicate channel: %v", err)
	}
	if rc.Status != "delivered" || sourceCalls != 1 {
		t.Fatalf("receipt=%+v sourceCalls=%d want delivered/1", rc, sourceCalls)
	}
	if _, err := os.Stat(capturePath); !os.IsNotExist(err) {
		t.Fatalf("process child received the envelope despite losing the binding (stat err=%v)", err)
	}
	var status string
	if err := rt.DB.QueryRowContext(context.Background(),
		`SELECT status FROM plugin WHERE workspace_id='default' AND environment_id='dev' AND key='dup.notify'`).
		Scan(&status); err != nil {
		t.Fatalf("read duplicate plugin status: %v", err)
	}
	if status == "running" {
		t.Fatalf("duplicate process row is running; the source binding must win")
	}
}

// An API-installed process notifier row goes live without a restart: the admin
// handler refreshes the dispatch registry and the child serves the next Send.
func testAppSEN14AdminInstallGoesLive(t *testing.T) {
	capturePath := filepath.Join(t.TempDir(), "admin-process.json")
	_, rt, srv := startA3Runtime(t, filepath.Join(t.TempDir(), "sen14-admin.db"), helperArgv("resume=1"), nil)

	body := map[string]any{
		"key": "proc.api", "kind": "notifier", "integration": "process", "version": "1.0.0",
		"entrypoint": sen14NotifierArgv("capture=" + capturePath),
		"config":     map[string]any{"env_allow": []any{"PATH", "HOME", "TMPDIR"}},
	}
	out := callJSON(t, authReq(t, http.MethodPost, srv.URL+"/v1/plugins", body), http.StatusCreated)
	id, _ := out["plugin_id"].(string)
	if id == "" {
		t.Fatalf("install response=%v want plugin_id", out)
	}
	if msg, ok := out["notifier_refresh_error"]; ok {
		t.Fatalf("install refresh error=%v", msg)
	}
	var status string
	if err := rt.DB.QueryRowContext(context.Background(),
		`SELECT status FROM plugin WHERE workspace_id='default' AND environment_id='dev' AND key='proc.api'`).
		Scan(&status); err != nil {
		t.Fatalf("read plugin status: %v", err)
	}
	if status != "running" {
		t.Fatalf("plugin status=%q want running without restart", status)
	}

	rc, err := rt.Notifier.Send(context.Background(), ports.NotificationEnvelope{
		NotificationID: "ntf_api", EscalationID: "esc_api", Channel: "proc.api",
		Text: "api install", ReplyToken: "tok_api", CreatedAt: time.Now().UTC(),
	})
	if err != nil {
		t.Fatalf("send after API install: %v", err)
	}
	if rc.Status != "delivered" {
		t.Fatalf("receipt=%+v want delivered", rc)
	}
	raw, err := os.ReadFile(capturePath)
	if err != nil {
		t.Fatalf("read process capture: %v", err)
	}
	var captured map[string]any
	if err := json.Unmarshal(raw, &captured); err != nil {
		t.Fatalf("decode process capture: %v", err)
	}
	if captured["channel"] != "proc.api" {
		t.Fatalf("captured channel=%v want proc.api", captured["channel"])
	}

	// Stop through the admin API removes the dispatch binding; the post-stop
	// refresh must not immediately respawn the child.
	callJSON(t, authReq(t, http.MethodPost, srv.URL+"/v1/plugins/"+id+"/stop", map[string]any{"reason": "test"}), http.StatusOK)
	if err := rt.DB.QueryRowContext(context.Background(),
		`SELECT status FROM plugin WHERE workspace_id='default' AND environment_id='dev' AND key='proc.api'`).
		Scan(&status); err != nil {
		t.Fatalf("read stopped plugin status: %v", err)
	}
	if status != "stopped" {
		t.Fatalf("plugin status=%q want stopped", status)
	}
	_, err = rt.Notifier.Send(context.Background(), ports.NotificationEnvelope{
		NotificationID: "ntf_api2", EscalationID: "esc_api2", Channel: "proc.api",
		Text: "after stop", ReplyToken: "tok_api2", CreatedAt: time.Now().UTC(),
	})
	var pe *ports.Error
	if !errors.As(err, &pe) || pe.Code != "notifier_unavailable" {
		t.Fatalf("send after admin stop err=%v want notifier_unavailable", err)
	}
}

// Re-applying plugins.json updates an existing notifier row (version, argv,
// config) and respawns the child with the new fingerprint; it is not skipped as
// a name conflict. A channel row keeps the historical skip behavior.
func testAppSEN14PluginsFileReapplyUpdatesNotifier(t *testing.T) {
	cfgDir := t.TempDir()
	oldCapture := filepath.Join(t.TempDir(), "old.json")
	writeConfigFile(t, cfgDir, "plugins.json", map[string]any{
		"version": 1,
		"plugins": []any{map[string]any{
			"key": "proc.cfg", "kind": "notifier", "integration": "process", "version": "1.0.0",
			"entrypoint":   sen14NotifierArgv("capture=" + oldCapture),
			"capabilities": map[string]any{"env_allow": []any{"PATH", "HOME", "TMPDIR"}},
		}},
	})
	rt, _ := startBConfig(t, cfgDir)

	var version string
	var generation int
	if err := rt.DB.QueryRowContext(context.Background(),
		`SELECT COALESCE(version,''), generation FROM plugin WHERE workspace_id='default' AND environment_id='dev' AND key='proc.cfg'`).
		Scan(&version, &generation); err != nil {
		t.Fatalf("read initial plugin: %v", err)
	}
	if version != "1.0.0" || generation != 1 {
		t.Fatalf("initial version/generation=%s/%d want 1.0.0/1", version, generation)
	}

	newCapture := filepath.Join(t.TempDir(), "new.json")
	writeConfigFile(t, cfgDir, "plugins.json", map[string]any{
		"version": 1,
		"plugins": []any{map[string]any{
			"key": "proc.cfg", "kind": "notifier", "integration": "process", "version": "2.0.0",
			"entrypoint":   sen14NotifierArgv("capture=" + newCapture),
			"capabilities": map[string]any{"env_allow": []any{"PATH", "HOME", "TMPDIR"}},
		}},
	})
	if err := rt.ApplyConfig(context.Background()); err != nil {
		t.Fatalf("re-apply plugins.json: %v", err)
	}
	if err := rt.DB.QueryRowContext(context.Background(),
		`SELECT COALESCE(version,''), generation FROM plugin WHERE workspace_id='default' AND environment_id='dev' AND key='proc.cfg'`).
		Scan(&version, &generation); err != nil {
		t.Fatalf("read updated plugin: %v", err)
	}
	if version != "2.0.0" || generation < 2 {
		t.Fatalf("updated version/generation=%s/%d want 2.0.0/>=2", version, generation)
	}

	if _, err := rt.Notifier.Send(context.Background(), ports.NotificationEnvelope{
		NotificationID: "ntf_cfg", EscalationID: "esc_cfg", Channel: "proc.cfg",
		Text: "reapplied", ReplyToken: "tok_cfg", CreatedAt: time.Now().UTC(),
	}); err != nil {
		t.Fatalf("send after plugins.json update: %v", err)
	}
	raw, err := os.ReadFile(newCapture)
	if err != nil {
		t.Fatalf("new process capture missing (child not respawned): %v", err)
	}
	var captured map[string]any
	if err := json.Unmarshal(raw, &captured); err != nil {
		t.Fatalf("decode new capture: %v", err)
	}
	if captured["channel"] != "proc.cfg" {
		t.Fatalf("captured channel=%v want proc.cfg", captured["channel"])
	}
}
