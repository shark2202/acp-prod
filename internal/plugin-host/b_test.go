package pluginhost

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"os"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"acpprod/internal/platform/db"
	"acpprod/internal/ports"
)

var testEnv = ports.EnvScope{WorkspaceID: "default", EnvironmentID: "dev"}

const helperArg = "pluginhost-helper"

func openDB(t *testing.T) *db.DB {
	t.Helper()
	database, err := db.Open(":memory:")
	if err != nil {
		t.Fatalf("open db: %v", err)
	}
	if err := database.Migrate(context.Background()); err != nil {
		t.Fatalf("migrate: %v", err)
	}
	t.Cleanup(func() { _ = database.Close() })
	return database
}

// TestHelperProcess is a minimal process-form plugin (JSON-RPC over stdio) that
// the host spawns for the process-form tests. It uses the re-exec pattern so no
// separate binary is needed.
func TestHelperProcess(t *testing.T) {
	if !hasArg(helperArg) {
		return
	}
	crashOnStart := hasArg("crash=1")
	out := bufio.NewWriter(os.Stdout)
	enc := func(v any) {
		b, _ := json.Marshal(v)
		_, _ = out.Write(b)
		_ = out.WriteByte('\n')
		_ = out.Flush()
	}
	sc := bufio.NewScanner(os.Stdin)
	sc.Buffer(make([]byte, 0, 64<<10), 1<<20)
	for sc.Scan() {
		var req rpcRequest
		if json.Unmarshal(sc.Bytes(), &req) != nil {
			continue
		}
		switch req.Method {
		case "hello":
			enc(rpcResponse{JSONRPC: "2.0", ID: req.ID, Result: rawResult(ports.ModuleCapabilities{Inbound: true, Outbound: true})})
		case "start":
			enc(rpcResponse{JSONRPC: "2.0", ID: req.ID, Result: rawResult(map[string]any{})})
			if crashOnStart {
				time.Sleep(20 * time.Millisecond)
				os.Exit(1)
			}
		case "stop":
			enc(rpcResponse{JSONRPC: "2.0", ID: req.ID, Result: rawResult(map[string]any{})})
			os.Exit(0)
		case "send":
			enc(rpcResponse{JSONRPC: "2.0", ID: req.ID, Result: rawResult(ports.DeliveryReceipt{Status: "sent"})})
		case "health":
			enc(rpcResponse{JSONRPC: "2.0", ID: req.ID, Result: rawResult(ports.ModuleHealth{Status: "healthy"})})
		default:
			enc(rpcResponse{JSONRPC: "2.0", ID: req.ID, Error: &rpcError{Code: -32601, Message: "method not found"}})
		}
	}
	os.Exit(0)
}

func rawResult(v any) json.RawMessage {
	b, _ := json.Marshal(v)
	return b
}

func hasArg(want string) bool {
	for _, a := range os.Args {
		if a == want {
			return true
		}
	}
	return false
}

func helperArgv(extra ...string) []string {
	base := []string{os.Args[0], "-test.run=^TestHelperProcess$", "--", helperArg}
	return append(base, extra...)
}

// testModule is an in-process builtin/source module for the host tests.
type testModule struct {
	key      string
	version  string
	helloErr error
	in       chan ports.Inbound

	mu      sync.Mutex
	sent    []ports.Outbound
	started bool
}

func newTestModule(key, version string) *testModule {
	return &testModule{key: key, version: version, in: make(chan ports.Inbound, 16)}
}

func (m *testModule) Manifest() ports.ModuleManifest {
	return ports.ModuleManifest{Key: m.key, Kind: "channel", Integration: "builtin", Version: m.version}
}
func (m *testModule) Hello(context.Context) (ports.ModuleCapabilities, error) {
	if m.helloErr != nil {
		return ports.ModuleCapabilities{}, m.helloErr
	}
	return ports.ModuleCapabilities{Inbound: true, Outbound: true}, nil
}
func (m *testModule) Start(context.Context, ports.BindingConfig) error {
	m.mu.Lock()
	m.started = true
	m.mu.Unlock()
	return nil
}
func (m *testModule) Stop(context.Context, string) error {
	m.mu.Lock()
	m.started = false
	m.mu.Unlock()
	return nil
}
func (m *testModule) Send(_ context.Context, out ports.Outbound) (ports.DeliveryReceipt, error) {
	m.mu.Lock()
	m.sent = append(m.sent, out)
	m.mu.Unlock()
	return ports.DeliveryReceipt{Status: "sent"}, nil
}
func (m *testModule) Subscribe(context.Context, ports.BindingRef) (<-chan ports.Inbound, error) {
	return m.in, nil
}
func (m *testModule) Unsubscribe(context.Context, ports.BindingRef) error { return nil }
func (m *testModule) Health(context.Context) (ports.ModuleHealth, error) {
	return ports.ModuleHealth{Status: "healthy"}, nil
}

type capLog struct {
	mu  sync.Mutex
	evs []ports.Event
}

func (c *capLog) Append(_ context.Context, evs []ports.Event) ([]uint64, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	var seqs []uint64
	for _, e := range evs {
		c.evs = append(c.evs, e)
		seqs = append(seqs, uint64(len(c.evs)))
	}
	return seqs, nil
}
func (c *capLog) Read(context.Context, uint64, int, ports.Filter) ([]ports.Event, uint64, error) {
	return nil, 0, nil
}
func (c *capLog) Subscribe(context.Context, ports.Filter, uint64) (<-chan ports.Event, error) {
	ch := make(chan ports.Event)
	close(ch)
	return ch, nil
}
func (c *capLog) Head(context.Context) (uint64, error) { return 0, nil }
func (c *capLog) count(typ string) int {
	c.mu.Lock()
	defer c.mu.Unlock()
	n := 0
	for _, e := range c.evs {
		if e.Type == typ {
			n++
		}
	}
	return n
}

func waitFor(t *testing.T, d time.Duration, cond func() bool) bool {
	t.Helper()
	deadline := time.Now().Add(d)
	for time.Now().Before(deadline) {
		if cond() {
			return true
		}
		time.Sleep(10 * time.Millisecond)
	}
	return cond()
}

// --- PL1: builtin + source + process co-exist ------------------------------

func TestPL1_ThreeForms(t *testing.T) {
	t.Run("update_notifier", testUpdateNotifierOnlyTouchesNotifierRows)
	database := openDB(t)
	h := New(Options{DB: database, Env: testEnv, RuntimeVersion: "1.0.0"})
	ctx := context.Background()

	h.RegisterBuiltin("bi", func() ports.ChannelModule { return newTestModule("bi", "1.0.0") })
	h.RegisterBuiltin("src", func() ports.ChannelModule { return newTestModule("src", "1.0.0") })

	biID, err := h.Install(ctx, ports.PluginSpec{Key: "bi", Kind: "channel", Integration: "builtin", Version: "1.0.0"})
	if err != nil {
		t.Fatalf("install builtin: %v", err)
	}
	srcID, err := h.Install(ctx, ports.PluginSpec{Key: "src", Kind: "channel", Integration: "source", Version: "1.0.0"})
	if err != nil {
		t.Fatalf("install source: %v", err)
	}
	procID, err := h.Install(ctx, ports.PluginSpec{
		Key: "proc", Kind: "channel", Integration: "process", Version: "1.0.0",
		Entrypoint: helperArgv(), Config: map[string]any{"env_allow": []any{"PATH", "HOME", "TMPDIR"}},
	})
	if err != nil {
		t.Fatalf("install process: %v", err)
	}
	for _, id := range []ports.PluginID{biID, srcID, procID} {
		if err := h.Start(ctx, id); err != nil {
			t.Fatalf("start %s: %v", id, err)
		}
	}
	for _, id := range []ports.PluginID{biID, srcID, procID} {
		mod, ok := h.Module(id)
		if !ok {
			t.Fatalf("module %s not available", id)
		}
		// Every hosted module is managed: the plugin host owns spawn/hello/
		// start/stop, so the channel host must not start it again (FR-C8).
		mm, ok := mod.(interface{ Managed() bool })
		if !ok || !mm.Managed() {
			t.Fatalf("module %s is not marked managed", id)
		}
		hl, err := h.Health(ctx, id)
		if err != nil || hl.Status != "healthy" {
			t.Fatalf("health %s = %+v err=%v", id, hl, err)
		}
	}
	// Duplicate install of the same key conflicts.
	if _, err := h.Install(ctx, ports.PluginSpec{Key: "bi", Kind: "channel", Integration: "builtin", Version: "1.0.0"}); err == nil {
		t.Fatal("expected plugin_name_conflict")
	} else if pe, ok := err.(*ports.Error); !ok || pe.Code != "plugin_name_conflict" {
		t.Fatalf("duplicate code=%v", err)
	}
	_ = h.Stop(ctx, procID, "done")
}

// UpdateNotifier is the plugins.json re-apply path: a kind=notifier row gets
// its version/entrypoint/capabilities rewritten and generation bumped, while a
// non-notifier row still reports plugin_name_conflict (channel/builtin behavior
// is preserved).
func testUpdateNotifierOnlyTouchesNotifierRows(t *testing.T) {
	database := openDB(t)
	h := New(Options{DB: database, Env: testEnv, RuntimeVersion: "1.0.0"})
	ctx := context.Background()
	h.RegisterBuiltin("bi", func() ports.ChannelModule { return newTestModule("bi", "1.0.0") })
	if _, err := h.Install(ctx, ports.PluginSpec{Key: "bi", Kind: "channel", Integration: "builtin", Version: "1.0.0"}); err != nil {
		t.Fatalf("install builtin: %v", err)
	}
	_, err := h.UpdateNotifier(ctx, ports.PluginSpec{
		Key: "bi", Kind: "notifier", Integration: "process", Version: "9.9.9",
		Entrypoint: helperArgv(),
	})
	var pe *ports.Error
	if !errors.As(err, &pe) || pe.Code != "plugin_name_conflict" {
		t.Fatalf("channel row update err=%v want plugin_name_conflict", err)
	}

	key := "ntf.cfg"
	if _, err := h.Install(ctx, ports.PluginSpec{
		Key: key, Kind: "notifier", Integration: "process", Version: "1.0.0",
		Entrypoint: helperArgv(),
	}); err != nil {
		t.Fatalf("install notifier: %v", err)
	}
	if _, err := h.UpdateNotifier(ctx, ports.PluginSpec{
		Key: key, Kind: "notifier", Integration: "process", Version: "2.0.0",
		Entrypoint: helperArgv("v2"), Config: map[string]any{"env_allow": []any{"PATH"}},
	}); err != nil {
		t.Fatalf("update notifier: %v", err)
	}
	var version, caps string
	var generation int
	if err := database.QueryRowContext(ctx,
		`SELECT COALESCE(version,''), COALESCE(capabilities,''), generation FROM plugin WHERE key=?`, key).
		Scan(&version, &caps, &generation); err != nil {
		t.Fatalf("read updated row: %v", err)
	}
	if version != "2.0.0" || generation != 2 {
		t.Fatalf("version/generation=%s/%d want 2.0.0/2", version, generation)
	}
	var cfg map[string]any
	if err := json.Unmarshal([]byte(caps), &cfg); err != nil {
		t.Fatalf("decode capabilities: %v", err)
	}
	if _, ok := cfg["env_allow"]; !ok {
		t.Fatalf("capabilities=%s missing env_allow", caps)
	}
}

// --- PL1: a crashing process is isolated -----------------------------------

func TestPL1_CrashIsolation(t *testing.T) {
	database := openDB(t)
	events := &capLog{}
	h := New(Options{DB: database, Env: testEnv, RuntimeVersion: "1.0.0", Events: events})
	ctx := context.Background()
	h.RegisterBuiltin("bi", func() ports.ChannelModule { return newTestModule("bi", "1.0.0") })

	biID, err := h.Install(ctx, ports.PluginSpec{Key: "bi", Kind: "channel", Integration: "builtin", Version: "1.0.0"})
	if err != nil {
		t.Fatalf("install builtin: %v", err)
	}
	if err := h.Start(ctx, biID); err != nil {
		t.Fatalf("start builtin: %v", err)
	}
	crasherID, err := h.Install(ctx, ports.PluginSpec{
		Key: "crasher", Kind: "channel", Integration: "process", Version: "1.0.0",
		Entrypoint: helperArgv("crash=1"), Config: map[string]any{"env_allow": []any{"PATH", "HOME", "TMPDIR"}},
	})
	if err != nil {
		t.Fatalf("install process: %v", err)
	}
	if err := h.Start(ctx, crasherID); err != nil {
		t.Fatalf("start process: %v", err)
	}
	// The crashed process is reported failed...
	if !waitFor(t, 3*time.Second, func() bool {
		hl, _ := h.Health(ctx, crasherID)
		return hl.Status == "failed"
	}) {
		hl, _ := h.Health(ctx, crasherID)
		t.Fatalf("crashed plugin health=%+v want failed", hl)
	}
	// ...without affecting the builtin plugin or the host.
	if hl, _ := h.Health(ctx, biID); hl.Status != "healthy" {
		t.Fatalf("builtin plugin affected by crash: %+v", hl)
	}
	if list, err := h.List(ctx, 0); err != nil || len(list) != 2 {
		t.Fatalf("host list after crash: n=%d err=%v", len(list), err)
	}
	if !waitFor(t, 2*time.Second, func() bool { return events.count("plugin.crashed") > 0 }) {
		t.Fatal("missing plugin.crashed event")
	}
}

// --- PL4: safe-point upgrade with inbound continuity -----------------------

func TestPL4_SafePointUpgrade(t *testing.T) {
	database := openDB(t)
	var gate atomic.Bool
	var mu sync.Mutex
	var created []*testModule
	h := New(Options{
		DB: database, Env: testEnv, RuntimeVersion: "1.0.0",
		SafePoint: func(context.Context) bool { return gate.Load() },
	})
	ctx := context.Background()
	h.RegisterBuiltin("bi", func() ports.ChannelModule {
		m := newTestModule("bi", "1.0.0")
		mu.Lock()
		created = append(created, m)
		mu.Unlock()
		return m
	})
	id, err := h.Install(ctx, ports.PluginSpec{Key: "bi", Kind: "channel", Integration: "builtin", Version: "1.0.0"})
	if err != nil {
		t.Fatalf("install: %v", err)
	}
	if err := h.Start(ctx, id); err != nil {
		t.Fatalf("start: %v", err)
	}
	mod, _ := h.Module(id)
	ch, err := mod.Subscribe(ctx, ports.BindingRef{BindingID: "b1", ChannelID: "bi"})
	if err != nil {
		t.Fatalf("subscribe: %v", err)
	}
	mu.Lock()
	v1 := created[0]
	mu.Unlock()
	v1.in <- ports.Inbound{Text: "before"}
	select {
	case in := <-ch:
		if in.Text != "before" {
			t.Fatalf("pre-upgrade inbound=%q", in.Text)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("pre-upgrade inbound not bridged")
	}

	// Safe point closed: Upgrade must wait.
	done := make(chan error, 1)
	go func() {
		done <- h.Upgrade(ctx, id, ports.PluginSpec{Key: "bi", Kind: "channel", Integration: "builtin", Version: "2.0.0"})
	}()
	select {
	case <-done:
		t.Fatal("upgrade proceeded before the safe point")
	case <-time.After(150 * time.Millisecond):
	}
	gate.Store(true)
	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("upgrade: %v", err)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("upgrade did not complete after safe point")
	}
	if got := mod.Manifest().Version; got != "2.0.0" {
		t.Fatalf("version after upgrade=%s want 2.0.0", got)
	}
	// The live subscription survives the swap and keeps receiving inbound.
	mu.Lock()
	v2 := created[len(created)-1]
	mu.Unlock()
	if v2 == v1 {
		t.Fatal("factory did not create a new instance")
	}
	v2.in <- ports.Inbound{Text: "after"}
	select {
	case in := <-ch:
		if in.Text != "after" {
			t.Fatalf("post-upgrade inbound=%q want after", in.Text)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("inbound lost across the upgrade")
	}
	if r, _ := h.Get(ctx, string(id)); r["version"] != "2.0.0" {
		t.Fatalf("persisted version=%v", r["version"])
	}
}

// --- PL4: upgrade failure rolls back to the old version --------------------

func TestPL4_UpgradeRollback(t *testing.T) {
	database := openDB(t)
	h := New(Options{DB: database, Env: testEnv, RuntimeVersion: "1.0.0"})
	ctx := context.Background()
	h.RegisterBuiltin("bi", func() ports.ChannelModule { return newTestModule("bi", "1.0.0") })
	id, err := h.Install(ctx, ports.PluginSpec{Key: "bi", Kind: "channel", Integration: "builtin", Version: "1.0.0"})
	if err != nil {
		t.Fatalf("install: %v", err)
	}
	if err := h.Start(ctx, id); err != nil {
		t.Fatalf("start: %v", err)
	}
	mod, _ := h.Module(id)

	// The candidate version fails negotiation.
	h.RegisterBuiltin("bi", func() ports.ChannelModule {
		m := newTestModule("bi", "2.0.0")
		m.helloErr = errors.New("boom")
		return m
	})
	err = h.Upgrade(ctx, id, ports.PluginSpec{Key: "bi", Kind: "channel", Integration: "builtin", Version: "2.0.0"})
	if pe, ok := err.(*ports.Error); !ok || pe.Code != "plugin_upgrade_failed" {
		t.Fatalf("upgrade err=%v want plugin_upgrade_failed", err)
	}
	if got := mod.Manifest().Version; got != "1.0.0" {
		t.Fatalf("rollback failed: version=%s want 1.0.0", got)
	}
	if hl, _ := h.Health(ctx, id); hl.Status != "healthy" {
		t.Fatalf("old version not healthy after rollback: %+v", hl)
	}
	if _, err := mod.Send(ctx, ports.Outbound{Kind: "message", Text: "still works"}); err != nil {
		t.Fatalf("old version unusable after rollback: %v", err)
	}
}

// --- PL3: env allowlist filters the child environment ----------------------

func TestPL3_EnvFilter(t *testing.T) {
	t.Setenv("PLUGIN_ALLOWED", "yes")
	t.Setenv("PLUGIN_SECRET", "no")
	spec := ports.PluginSpec{Config: map[string]any{"env_allow": []any{"PLUGIN_ALLOWED"}}}
	env := filteredEnv(spec)
	var hasAllowed, hasSecret bool
	for _, kv := range env {
		if kv == "PLUGIN_ALLOWED=yes" {
			hasAllowed = true
		}
		if kv == "PLUGIN_SECRET=no" {
			hasSecret = true
		}
	}
	if !hasAllowed {
		t.Fatal("allowed env var not passed")
	}
	if hasSecret {
		t.Fatal("non-allowlisted env var leaked to child")
	}
}
