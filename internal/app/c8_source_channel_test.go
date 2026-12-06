package app_test

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"acpprod/internal/ports"
)

// sourcePluginKey is the source-form channel fixture installed through the
// plugin API.
const sourcePluginKey = "src-echo"

// sourceChannelFactory builds fresh source-form module instances for the
// runtime. It remembers every instance so a test can observe which version
// actually served a send and can feed inbound notifications to the live one.
type sourceChannelFactory struct {
	mu       sync.Mutex
	version  string
	helloErr error
	created  []*sourceChannelModule
}

func newSourceChannelFactory(version string) *sourceChannelFactory {
	return &sourceChannelFactory{version: version}
}

func (f *sourceChannelFactory) New() ports.ChannelModule {
	f.mu.Lock()
	defer f.mu.Unlock()
	m := &sourceChannelModule{
		version:  f.version,
		helloErr: f.helloErr,
		in:       make(chan ports.Inbound, 16),
	}
	// A hello failure is a one-shot knob: the upgrade's build fails, later
	// builds succeed again.
	f.helloErr = nil
	f.created = append(f.created, m)
	return m
}

func (f *sourceChannelFactory) setVersion(v string) {
	f.mu.Lock()
	f.version = v
	f.mu.Unlock()
}

func (f *sourceChannelFactory) failNextHello(err error) {
	f.mu.Lock()
	f.helloErr = err
	f.mu.Unlock()
}

// live returns the most recently built instance (the one the plugin host
// started; assembly also probes the factory once).
func (f *sourceChannelFactory) live() *sourceChannelModule {
	f.mu.Lock()
	defer f.mu.Unlock()
	if len(f.created) == 0 {
		return nil
	}
	return f.created[len(f.created)-1]
}

func (f *sourceChannelFactory) snapshot() []*sourceChannelModule {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]*sourceChannelModule(nil), f.created...)
}

// sourceChannelModule is an in-process source-form channel: its manifest says
// integration=source so the assembly must leave routing to plugin start.
type sourceChannelModule struct {
	version  string
	helloErr error
	in       chan ports.Inbound

	mu   sync.Mutex
	sent []ports.Outbound
}

var _ ports.ChannelModule = (*sourceChannelModule)(nil)

func (m *sourceChannelModule) Manifest() ports.ModuleManifest {
	return ports.ModuleManifest{
		Key: sourcePluginKey, Kind: "channel", Integration: "source",
		Version: m.version, Protocol: "acp-channel/1",
	}
}

func (m *sourceChannelModule) Hello(context.Context) (ports.ModuleCapabilities, error) {
	if m.helloErr != nil {
		return ports.ModuleCapabilities{}, m.helloErr
	}
	return ports.ModuleCapabilities{Inbound: true, Outbound: true, Platforms: []string{"src"}}, nil
}

func (m *sourceChannelModule) Start(context.Context, ports.BindingConfig) error { return nil }
func (m *sourceChannelModule) Stop(context.Context, string) error               { return nil }

func (m *sourceChannelModule) Health(context.Context) (ports.ModuleHealth, error) {
	return ports.ModuleHealth{Status: "healthy"}, nil
}

func (m *sourceChannelModule) Send(_ context.Context, out ports.Outbound) (ports.DeliveryReceipt, error) {
	m.mu.Lock()
	m.sent = append(m.sent, out)
	m.mu.Unlock()
	return ports.DeliveryReceipt{Status: "sent", At: time.Now().UTC()}, nil
}

func (m *sourceChannelModule) Subscribe(context.Context, ports.BindingRef) (<-chan ports.Inbound, error) {
	return m.in, nil
}

func (m *sourceChannelModule) Unsubscribe(context.Context, ports.BindingRef) error { return nil }

func (m *sourceChannelModule) sentTexts() []string {
	m.mu.Lock()
	defer m.mu.Unlock()
	out := make([]string, 0, len(m.sent))
	for _, s := range m.sent {
		out = append(out, s.Text)
	}
	return out
}

func (m *sourceChannelModule) hasSentText(text string) bool {
	for _, got := range m.sentTexts() {
		if got == text {
			return true
		}
	}
	return false
}

// --- source plugin API helpers ----------------------------------------------

func installSourcePlugin(t *testing.T, srv *httptest.Server, version string) string {
	t.Helper()
	inst := callJSON(t, authReq(t, "POST", srv.URL+"/v1/plugins", map[string]any{
		"key": sourcePluginKey, "kind": "channel", "integration": "source", "version": version,
	}), http.StatusCreated)
	pid, _ := inst["plugin_id"].(string)
	if pid == "" {
		t.Fatalf("no plugin_id in %v", inst)
	}
	return pid
}

func startPlugin(t *testing.T, srv *httptest.Server, pid string) {
	t.Helper()
	started := callJSON(t, authReq(t, "POST", srv.URL+"/v1/plugins/"+pid+"/start", nil), http.StatusOK)
	if started["status"] != "running" {
		t.Fatalf("plugin status=%v want running", started["status"])
	}
}

// createChannelAndBinding creates a channel and binding without starting the
// channel, so a test can observe the pre-plugin-start resolution failure.
func createChannelAndBinding(t *testing.T, srv *httptest.Server, sid, key, plugin string) (chID, bID string) {
	t.Helper()
	ch := callJSON(t, authReq(t, "POST", srv.URL+"/v1/channels", map[string]any{
		"key": key, "kind": "chat", "plugin": plugin, "direction": "bidirectional",
	}), http.StatusCreated)
	chID, _ = ch["id"].(string)
	if chID == "" {
		t.Fatalf("no channel id in %v", ch)
	}
	bind := callJSON(t, authReq(t, "POST", srv.URL+"/v1/channel-bindings", map[string]any{
		"channel": chID, "session": sid, "target": map[string]any{"room": key},
	}), http.StatusCreated)
	bID, _ = bind["id"].(string)
	if bID == "" {
		t.Fatalf("no binding id in %v", bind)
	}
	return chID, bID
}

func startChannel(t *testing.T, srv *httptest.Server, chID string) map[string]any {
	t.Helper()
	return callJSON(t, authReq(t, "POST", srv.URL+"/v1/channels/"+chID+"/start", nil), http.StatusOK)
}

// --- C8: source plugin -> lazy registration -> inbound/outbound -> stop -----

func TestC8_SourcePluginChannelLifecycle(t *testing.T) {
	factory := newSourceChannelFactory("1.0.0")
	rt, srv, _, _ := startBWithModules(t, map[string]func() ports.ChannelModule{
		sourcePluginKey: factory.New,
	})
	pid := installSourcePlugin(t, srv, "1.0.0")

	sid := createSession(t, srv)
	chID, bID := createChannelAndBinding(t, srv, sid, "src-room", sourcePluginKey)

	// The source module is a PluginHost factory, not an eagerly registered
	// channel module: before the plugin starts the channel cannot resolve it.
	missing := callJSON(t, authReq(t, "POST", srv.URL+"/v1/channels/"+chID+"/start", nil), http.StatusServiceUnavailable)
	if missing["code"] != "channel_module_missing" {
		t.Fatalf("pre-start channel start code=%v want channel_module_missing (%v)", missing["code"], missing)
	}

	startPlugin(t, srv, pid)
	started := startChannel(t, srv, chID)
	if started["status"] != "running" {
		t.Fatalf("channel status=%v want running", started["status"])
	}
	live := factory.live()
	if live == nil {
		t.Fatal("plugin start built no source module")
	}

	// Outbound reaches the live in-process module.
	deliverOutbound(t, srv, bID, "outbound to source")
	if !waitCond(t, 5*time.Second, func() bool { return live.hasSentText("outbound to source") }) {
		t.Fatal("source module never recorded the outbound send")
	}

	// Its inbound notification becomes a source=channel turn.
	live.in <- ports.Inbound{Kind: "message", Text: "hello from the source module", PlatformMessageID: "pm-src-auto"}
	if !waitCond(t, 20*time.Second, func() bool { return countEvents(t, rt, sid, "turn.completed") >= 1 }) {
		t.Fatal("source module inbound did not execute a turn")
	}
	for _, turn := range listSessionTurns(t, srv, sid) {
		if turn["source"] != "channel" {
			t.Fatalf("turn source=%v want channel (%v)", turn["source"], turn)
		}
	}

	// Stopping the plugin unregisters the module by the plugin row key.
	callJSON(t, authReq(t, "POST", srv.URL+"/v1/plugins/"+pid+"/stop", nil), http.StatusOK)
	missing = callJSON(t, authReq(t, "POST", srv.URL+"/v1/channels/"+chID+"/start", nil), http.StatusServiceUnavailable)
	if missing["code"] != "channel_module_missing" {
		t.Fatalf("post-stop channel start code=%v want channel_module_missing (%v)", missing["code"], missing)
	}
}

// --- C8: three forms in one runtime + source hot upgrade/rollback -----------

func TestC8_ThreeFormsAndSourceHotUpgrade(t *testing.T) {
	factory := newSourceChannelFactory("1.0.0")
	_, srv, local, _ := startBWithModules(t, map[string]func() ports.ChannelModule{
		sourcePluginKey: factory.New,
	})

	// Process form: a real child process (P64 helper).
	procProbe := filepath.Join(t.TempDir(), "proc.jsonl")
	procPID := installProcessPlugin(t, srv, "procx", "1.0.0",
		channelPluginArgv(procProbe, "1.0.0"), []any{"PATH", "HOME", "TMPDIR"})
	startProcessPlugin(t, srv, procPID)

	// Source form: an in-process factory registered through PluginHost.
	srcPID := installSourcePlugin(t, srv, "1.0.0")
	startPlugin(t, srv, srcPID)

	localSID := createSession(t, srv)
	_, localBind := createChannelWithBinding(t, srv, localSID, "local-room", "local")
	srcSID := createSession(t, srv)
	_, srcBind := createChannelWithBinding(t, srv, srcSID, "src-room", sourcePluginKey)
	procSID := createSession(t, srv)
	_, procBind := createChannelWithBinding(t, srv, procSID, "proc-room", "procx")

	// All three forms serve outbound in the same runtime.
	deliverOutbound(t, srv, localBind, "to builtin")
	deliverOutbound(t, srv, srcBind, "to source")
	deliverOutbound(t, srv, procBind, "to process")
	if !waitCond(t, 5*time.Second, func() bool { return local.sentCount() == 1 }) {
		t.Fatalf("builtin sends=%d want 1", local.sentCount())
	}
	srcV1 := factory.live()
	if !waitCond(t, 5*time.Second, func() bool { return srcV1.hasSentText("to source") }) {
		t.Fatal("source form never received the outbound")
	}
	if !waitCond(t, 5*time.Second, func() bool {
		for _, ev := range readChannelProbe(procProbe, "send") {
			if ev.Text == "to process" {
				return true
			}
		}
		return false
	}) {
		t.Fatal("process form never received the outbound")
	}

	// Hot upgrade swaps the source module's inner: the next send reaches the
	// new version and never the old one.
	factory.setVersion("2.0.0")
	up := callJSON(t, authReq(t, "POST", srv.URL+"/v1/plugins/"+srcPID+"/upgrade", map[string]any{
		"key": sourcePluginKey, "kind": "channel", "integration": "source", "version": "2.0.0",
	}), http.StatusOK)
	if up["version"] != "2.0.0" {
		t.Fatalf("version after upgrade=%v want 2.0.0", up["version"])
	}
	srcV2 := factory.live()
	if srcV2 == srcV1 || srcV2.version != "2.0.0" {
		t.Fatalf("upgrade did not build a v2 inner (version=%v)", srcV2.version)
	}
	deliverOutbound(t, srv, srcBind, "after upgrade")
	if !waitCond(t, 5*time.Second, func() bool { return srcV2.hasSentText("after upgrade") }) {
		t.Fatal("v2 source module never received the post-upgrade outbound")
	}
	for _, m := range factory.snapshot() {
		if m.version == "1.0.0" && m.hasSentText("after upgrade") {
			t.Fatal("post-upgrade outbound still went to the v1 source module")
		}
	}

	// A failed upgrade rolls back: the v2 inner keeps serving and the version
	// is unchanged.
	factory.failNextHello(errors.New("v3 refused to negotiate"))
	bad := callJSON(t, authReq(t, "POST", srv.URL+"/v1/plugins/"+srcPID+"/upgrade", map[string]any{
		"key": sourcePluginKey, "kind": "channel", "integration": "source", "version": "3.0.0",
	}), http.StatusBadGateway)
	if bad["code"] != "plugin_upgrade_failed" {
		t.Fatalf("failed upgrade code=%v want plugin_upgrade_failed (%v)", bad["code"], bad)
	}
	after := callJSON(t, authReq(t, "GET", srv.URL+"/v1/plugins/"+srcPID, nil), http.StatusOK)
	if after["version"] != "2.0.0" {
		t.Fatalf("version after failed upgrade=%v want 2.0.0", after["version"])
	}
	deliverOutbound(t, srv, srcBind, "after rollback")
	if !waitCond(t, 5*time.Second, func() bool { return srcV2.hasSentText("after rollback") }) {
		t.Fatal("old source module stopped serving after a failed upgrade")
	}
	if h := callJSON(t, authReq(t, "GET", srv.URL+"/v1/plugins/"+srcPID+"/health", nil), http.StatusOK); h["status"] != "healthy" {
		t.Fatalf("source health after rollback=%v want healthy", h["status"])
	}
}
