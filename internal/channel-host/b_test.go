package channelhost

import (
	"context"
	"sync"
	"testing"
	"time"

	"acpprod/internal/platform/db"
	"acpprod/internal/ports"
)

var testEnv = ports.EnvScope{WorkspaceID: "default", EnvironmentID: "dev"}

// --- harness ----------------------------------------------------------------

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

type fakeInjector struct {
	mu    sync.Mutex
	calls []struct {
		sid string
		in  ports.TurnInput
	}
	err error
}

func (f *fakeInjector) Prompt(_ context.Context, sid string, in ports.TurnInput) (ports.TurnID, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.err != nil {
		return "", f.err
	}
	f.calls = append(f.calls, struct {
		sid string
		in  ports.TurnInput
	}{sid, in})
	return ports.TurnID("turn_1"), nil
}

func (f *fakeInjector) count() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return len(f.calls)
}

func (f *fakeInjector) last() (string, ports.TurnInput, bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if len(f.calls) == 0 {
		return "", ports.TurnInput{}, false
	}
	c := f.calls[len(f.calls)-1]
	return c.sid, c.in, true
}

// fakeIdem is a minimal durable-style IdempotencyStore for the dedup tests.
type fakeIdem struct {
	mu   sync.Mutex
	seen map[string]string // scope|key -> bodyHash
}

func (f *fakeIdem) key(s ports.IdemScope, k string) string {
	return s.WorkspaceID + "|" + s.EnvironmentID + "|" + s.Method + "|" + s.Path + "|" + k
}
func (f *fakeIdem) Begin(_ context.Context, s ports.IdemScope, k, bodyHash string) (ports.IdemResult, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.seen == nil {
		f.seen = map[string]string{}
	}
	key := f.key(s, k)
	if prev, ok := f.seen[key]; ok {
		if prev != bodyHash {
			return ports.IdemResult{Conflict: true}, nil
		}
		return ports.IdemResult{Hit: true}, nil
	}
	f.seen[key] = bodyHash
	return ports.IdemResult{}, nil
}
func (f *fakeIdem) Complete(context.Context, ports.IdemScope, string, ports.StoredResponse) error {
	return nil
}
func (f *fakeIdem) Abandon(_ context.Context, s ports.IdemScope, k string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	delete(f.seen, f.key(s, k))
	return nil
}

// fakeChannelModule is a controllable ChannelModule. It can record sent
// outbounds, gate/block Send per call, and fail Send per binding.
type fakeChannelModule struct {
	key         string
	integration string

	mu    sync.Mutex
	hello int
	start int
	stop  int
	sent  []ports.Outbound

	sub    chan ports.Inbound
	sendFn func(ctx context.Context, out ports.Outbound) (ports.DeliveryReceipt, error)
}

func (m *fakeChannelModule) Manifest() ports.ModuleManifest {
	return ports.ModuleManifest{Key: m.key, Kind: "channel", Integration: m.integration, Version: "1.0.0", Protocol: "acp-channel/1"}
}
func (m *fakeChannelModule) Hello(context.Context) (ports.ModuleCapabilities, error) {
	m.mu.Lock()
	m.hello++
	m.mu.Unlock()
	return ports.ModuleCapabilities{Inbound: true, Outbound: true}, nil
}
func (m *fakeChannelModule) Start(context.Context, ports.BindingConfig) error {
	m.mu.Lock()
	m.start++
	m.mu.Unlock()
	return nil
}
func (m *fakeChannelModule) Stop(context.Context, string) error {
	m.mu.Lock()
	m.stop++
	m.mu.Unlock()
	return nil
}
func (m *fakeChannelModule) Send(ctx context.Context, out ports.Outbound) (ports.DeliveryReceipt, error) {
	if m.sendFn != nil {
		return m.sendFn(ctx, out)
	}
	m.record(out)
	return ports.DeliveryReceipt{Status: "sent", At: time.Now().UTC()}, nil
}
func (m *fakeChannelModule) record(out ports.Outbound) {
	m.mu.Lock()
	m.sent = append(m.sent, out)
	m.mu.Unlock()
}
func (m *fakeChannelModule) sendCount() int {
	m.mu.Lock()
	defer m.mu.Unlock()
	return len(m.sent)
}
func (m *fakeChannelModule) sentKinds() []string {
	m.mu.Lock()
	defer m.mu.Unlock()
	out := make([]string, len(m.sent))
	for i, o := range m.sent {
		out[i] = o.Kind
	}
	return out
}
func (m *fakeChannelModule) Subscribe(context.Context, ports.BindingRef) (<-chan ports.Inbound, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.sub == nil {
		m.sub = make(chan ports.Inbound, 16)
	}
	return m.sub, nil
}
func (m *fakeChannelModule) Unsubscribe(context.Context, ports.BindingRef) error { return nil }
func (m *fakeChannelModule) Health(context.Context) (ports.ModuleHealth, error) {
	return ports.ModuleHealth{Status: "healthy"}, nil
}

func waitFor(t *testing.T, d time.Duration, cond func() bool) bool {
	t.Helper()
	deadline := time.Now().Add(d)
	for time.Now().Before(deadline) {
		if cond() {
			return true
		}
		time.Sleep(5 * time.Millisecond)
	}
	return cond()
}

// seedSession inserts the agent + agent_session rows a binding requires.
func seedSession(t *testing.T, database *db.DB, ws, env, id string) {
	t.Helper()
	now := "2026-12-01T00:00:00Z"
	agentID := "agt_" + id
	if _, err := database.Exec(
		`INSERT INTO agent (id,key,workspace_id,environment_id,name,adapter,argv,created_at,updated_at)
		 VALUES (?,?,?,?,?,?,?,?,?)`,
		agentID, agentID, ws, env, "agent", "fake", "[]", now, now); err != nil {
		t.Fatalf("seed agent: %v", err)
	}
	if _, err := database.Exec(
		`INSERT INTO agent_session (id,key,workspace_id,environment_id,agent_id,status,created_at,updated_at)
		 VALUES (?,?,?,?,?,?,?,?)`,
		id, id, ws, env, agentID, "ready", now, now); err != nil {
		t.Fatalf("seed session: %v", err)
	}
}

func mustChannel(t *testing.T, h *Host, env ports.EnvScope, body map[string]any) string {
	t.Helper()
	ch, err := h.CreateChannel(context.Background(), env, body)
	if err != nil {
		t.Fatalf("create channel: %v", err)
	}
	return ch["id"].(string)
}

func mustBinding(t *testing.T, h *Host, env ports.EnvScope, body map[string]any) string {
	t.Helper()
	b, err := h.CreateBinding(context.Background(), env, body)
	if err != nil {
		t.Fatalf("create binding: %v", err)
	}
	return b["id"].(string)
}

// --- B-2: inbound -> turn, duplicate not re-executed ------------------------

func TestB2_InboundToTurn(t *testing.T) {
	database := openDB(t)
	events := &capLog{}
	inj := &fakeInjector{}
	mod := &fakeChannelModule{key: "chat", integration: "builtin"}
	h := New(Options{DB: database, Events: events, Injector: inj})
	t.Cleanup(h.Close)
	if err := h.Register(context.Background(), mod); err != nil {
		t.Fatalf("register: %v", err)
	}
	seedSession(t, database, testEnv.WorkspaceID, testEnv.EnvironmentID, "sess_1")

	chID := mustChannel(t, h, testEnv, map[string]any{"key": "chat-room", "kind": "chat", "plugin": "chat"})
	mustBinding(t, h, testEnv, map[string]any{
		"channel": chID, "session": "sess_1", "target": map[string]any{"room": "r1"}, "direction": "both",
	})
	if err := h.Start(context.Background(), chID); err != nil {
		t.Fatalf("start: %v", err)
	}

	// Inbound arrives from the platform module via its subscription.
	mod.sub <- ports.Inbound{PlatformMessageID: "p1", Text: "hello agent", Meta: map[string]any{"sender": "human"}}
	if !waitFor(t, 2*time.Second, func() bool { return inj.count() == 1 }) {
		t.Fatalf("inbound did not inject a turn (calls=%d)", inj.count())
	}
	sid, in, _ := inj.last()
	if sid != "sess_1" || in.Text != "hello agent" || in.Source != "channel" {
		t.Fatalf("injected turn=%q src=%q sid=%q", in.Text, in.Source, sid)
	}
	if got := events.count("channel.inbound"); got != 1 {
		t.Fatalf("channel.inbound events=%d want 1", got)
	}

	// Duplicate platform message id must not re-execute the turn (C2).
	mod.sub <- ports.Inbound{PlatformMessageID: "p1", Text: "hello agent"}
	time.Sleep(80 * time.Millisecond)
	if got := inj.count(); got != 1 {
		t.Fatalf("duplicate inbound re-executed turn: calls=%d want 1", got)
	}
}

// --- B-2: 5 ordered outbound kinds ------------------------------------------

func TestB2_OrderedOutboundKinds(t *testing.T) {
	database := openDB(t)
	events := &capLog{}
	mod := &fakeChannelModule{key: "chat", integration: "builtin"}
	h := New(Options{DB: database, Events: events})
	t.Cleanup(h.Close)
	if err := h.Register(context.Background(), mod); err != nil {
		t.Fatalf("register: %v", err)
	}
	seedSession(t, database, testEnv.WorkspaceID, testEnv.EnvironmentID, "sess_1")
	chID := mustChannel(t, h, testEnv, map[string]any{"key": "chat-room", "kind": "chat", "plugin": "chat"})
	bID := mustBinding(t, h, testEnv, map[string]any{
		"channel": chID, "session": "sess_1", "target": map[string]any{"room": "r1"}, "direction": "both",
	})
	if err := h.Start(context.Background(), chID); err != nil {
		t.Fatalf("start: %v", err)
	}

	want := []string{"message", "question", "error", "files", "idle"}
	for i, k := range want {
		err := h.Deliver(context.Background(), ports.Outbound{
			BindingRef: ports.BindingRef{BindingID: bID, ChannelID: chID},
			Kind:       k,
			Text:       "out-" + k,
		})
		if err != nil {
			t.Fatalf("deliver %d (%s): %v", i, k, err)
		}
	}
	if !waitFor(t, 2*time.Second, func() bool { return mod.sendCount() == len(want) }) {
		t.Fatalf("delivered=%d want %d", mod.sendCount(), len(want))
	}
	got := mod.sentKinds()
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("outbound order=%v want %v", got, want)
		}
	}
	if n := events.count("channel.outbound"); n != len(want) {
		t.Fatalf("channel.outbound events=%d want %d", n, len(want))
	}
}

// --- C3: bounded queue drops oldest, never blocks ---------------------------

func TestC3_BoundedQueueDropsOldest(t *testing.T) {
	database := openDB(t)
	events := &capLog{}
	mod := &fakeChannelModule{key: "chat", integration: "builtin"}
	entered := make(chan struct{}, 1)
	release := make(chan struct{})
	var once sync.Once
	mod.sendFn = func(ctx context.Context, out ports.Outbound) (ports.DeliveryReceipt, error) {
		once.Do(func() { close(entered) })
		select {
		case <-release:
		case <-ctx.Done():
			return ports.DeliveryReceipt{}, ctx.Err()
		}
		mod.record(out)
		return ports.DeliveryReceipt{Status: "sent"}, nil
	}
	h := New(Options{DB: database, Events: events, QueueSize: 2})
	t.Cleanup(h.Close)
	if err := h.Register(context.Background(), mod); err != nil {
		t.Fatalf("register: %v", err)
	}
	seedSession(t, database, testEnv.WorkspaceID, testEnv.EnvironmentID, "sess_1")
	chID := mustChannel(t, h, testEnv, map[string]any{"key": "chat-room", "kind": "chat", "plugin": "chat"})
	bID := mustBinding(t, h, testEnv, map[string]any{
		"channel": chID, "session": "sess_1", "target": map[string]any{"room": "r1"}, "direction": "both",
	})

	deliver := func(text string) {
		if err := h.Deliver(context.Background(), ports.Outbound{
			BindingRef: ports.BindingRef{BindingID: bID, ChannelID: chID}, Kind: "message", Text: text,
		}); err != nil {
			t.Fatalf("deliver %s: %v", text, err)
		}
	}
	deliver("m1") // worker pops m1 and blocks in Send
	select {
	case <-entered:
	case <-time.After(2 * time.Second):
		t.Fatal("worker did not start sending m1")
	}
	// While blocked, enqueue 4 more; queue holds 2, so two are dropped (oldest).
	for _, s := range []string{"m2", "m3", "m4", "m5"} {
		deliver(s)
	}
	if !waitFor(t, time.Second, func() bool { return events.count("channel.dropped") == 2 }) {
		t.Fatalf("channel.dropped events=%d want 2", events.count("channel.dropped"))
	}
	close(release)
	// Worker drains m1 then the two survivors (m4, m5).
	if !waitFor(t, 2*time.Second, func() bool { return mod.sendCount() == 3 }) {
		t.Fatalf("sent=%d want 3", mod.sendCount())
	}
	mod.mu.Lock()
	texts := make([]string, len(mod.sent))
	for i, o := range mod.sent {
		texts[i] = o.Text
	}
	mod.mu.Unlock()
	want := []string{"m1", "m4", "m5"}
	for i := range want {
		if texts[i] != want[i] {
			t.Fatalf("delivered texts=%v want %v (drop-oldest)", texts, want)
		}
	}
}

// --- C1: builtin/source/process share one interface -------------------------

func TestC1_ModuleForms(t *testing.T) {
	database := openDB(t)
	forms := []struct{ key, integration string }{
		{"builtin_ch", "builtin"},
		{"source_ch", "source"},
		{"process_ch", "process"},
	}
	mods := make([]*fakeChannelModule, len(forms))
	h := New(Options{DB: database})
	t.Cleanup(h.Close)
	for i, f := range forms {
		m := &fakeChannelModule{key: f.key, integration: f.integration}
		mods[i] = m
		if err := h.Register(context.Background(), m); err != nil {
			t.Fatalf("register %s: %v", f.key, err)
		}
	}
	for i, f := range forms {
		chID := mustChannel(t, h, testEnv, map[string]any{"key": f.key + "-c", "kind": "chat", "plugin": f.key})
		if err := h.Start(context.Background(), chID); err != nil {
			t.Fatalf("start %s: %v", f.key, err)
		}
		ch, err := h.GetChannel(context.Background(), testEnv, chID)
		if err != nil || ch["status"] != "running" {
			t.Fatalf("%s status=%v err=%v", f.key, ch["status"], err)
		}
		m := mods[i]
		m.mu.Lock()
		hello, start := m.hello, m.start
		m.mu.Unlock()
		if hello != 1 || start != 1 {
			t.Fatalf("%s hello=%d start=%d want 1/1", f.key, hello, start)
		}
	}
}

// --- C2: durable dedup hit and conflict ------------------------------------

func TestC2_DurableDedupAndConflict(t *testing.T) {
	database := openDB(t)
	inj := &fakeInjector{}
	idem := &fakeIdem{}
	h := New(Options{DB: database, Injector: inj, Idempotency: idem})
	t.Cleanup(h.Close)
	mod := &fakeChannelModule{key: "chat", integration: "builtin"}
	_ = h.Register(context.Background(), mod)
	seedSession(t, database, testEnv.WorkspaceID, testEnv.EnvironmentID, "sess_1")
	chID := mustChannel(t, h, testEnv, map[string]any{"key": "chat-room", "kind": "chat", "plugin": "chat"})
	bID := mustBinding(t, h, testEnv, map[string]any{
		"channel": chID, "session": "sess_1", "target": map[string]any{"room": "r1"},
	})
	ref := ports.BindingRef{BindingID: bID, ChannelID: chID}
	ctx := context.Background()

	// Same id + same body: second is a hit, not re-executed.
	if err := h.Ingest(ctx, ports.Inbound{BindingRef: ref, PlatformMessageID: "p1", Text: "hi"}); err != nil {
		t.Fatalf("ingest1: %v", err)
	}
	if err := h.Ingest(ctx, ports.Inbound{BindingRef: ref, PlatformMessageID: "p1", Text: "hi"}); err != nil {
		t.Fatalf("ingest2 (hit): %v", err)
	}
	if inj.count() != 1 {
		t.Fatalf("injected=%d want 1 (dedup hit)", inj.count())
	}
	// Same id + different body: conflict surfaced as channel_conflict.
	err := h.Ingest(ctx, ports.Inbound{BindingRef: ref, PlatformMessageID: "p1", Text: "different"})
	if err == nil {
		t.Fatal("expected channel_conflict")
	}
	if pe, ok := err.(*ports.Error); !ok || pe.Code != "channel_conflict" {
		t.Fatalf("conflict code=%v", err)
	}
}

// --- C5: one-way channels rejected at the wrong edge ------------------------

func TestC5_OneWayChannels(t *testing.T) {
	database := openDB(t)
	inj := &fakeInjector{}
	h := New(Options{DB: database, Injector: inj})
	t.Cleanup(h.Close)
	_ = h.Register(context.Background(), &fakeChannelModule{key: "chat"})
	seedSession(t, database, testEnv.WorkspaceID, testEnv.EnvironmentID, "sess_1")

	// outbound_only channel must reject inbound.
	outCh := mustChannel(t, h, testEnv, map[string]any{"key": "feed", "kind": "feed", "plugin": "chat", "direction": "outbound_only"})
	outB := mustBinding(t, h, testEnv, map[string]any{
		"channel": outCh, "session": "sess_1", "target": map[string]any{"t": "x"},
	})
	err := h.Ingest(context.Background(), ports.Inbound{BindingRef: ports.BindingRef{BindingID: outB}, Text: "x", PlatformMessageID: "p1"})
	if pe, ok := err.(*ports.Error); !ok || pe.Code != "channel_one_way" {
		t.Fatalf("outbound_only ingest code=%v want channel_one_way", err)
	}

	// inbound-only binding must reject outbound.
	biCh := mustChannel(t, h, testEnv, map[string]any{"key": "inbox", "kind": "chat", "plugin": "chat"})
	biB := mustBinding(t, h, testEnv, map[string]any{
		"channel": biCh, "session": "sess_1", "target": map[string]any{"t": "y"}, "direction": "inbound",
	})
	err = h.Deliver(context.Background(), ports.Outbound{BindingRef: ports.BindingRef{BindingID: biB}, Kind: "message", Text: "x"})
	if pe, ok := err.(*ports.Error); !ok || pe.Code != "channel_one_way" {
		t.Fatalf("inbound-only deliver code=%v want channel_one_way", err)
	}
}

// --- C8: a failing/slow channel does not spread ----------------------------

func TestC8_ChannelIsolation(t *testing.T) {
	database := openDB(t)
	events := &capLog{}
	blockA := make(chan struct{})
	var releaseOnce sync.Once
	release := func() { releaseOnce.Do(func() { close(blockA) }) }

	slow := &fakeChannelModule{key: "slow"}
	slowEntered := make(chan struct{}, 1)
	slow.sendFn = func(ctx context.Context, out ports.Outbound) (ports.DeliveryReceipt, error) {
		select {
		case slowEntered <- struct{}{}:
		default:
		}
		select {
		case <-blockA:
		case <-ctx.Done():
			return ports.DeliveryReceipt{}, ctx.Err()
		}
		slow.record(out)
		return ports.DeliveryReceipt{Status: "sent"}, nil
	}
	fast := &fakeChannelModule{key: "fast"}

	h := New(Options{DB: database, Events: events})
	t.Cleanup(h.Close)
	t.Cleanup(release)
	_ = h.Register(context.Background(), slow)
	_ = h.Register(context.Background(), fast)
	seedSession(t, database, testEnv.WorkspaceID, testEnv.EnvironmentID, "sess_1")

	slowCh := mustChannel(t, h, testEnv, map[string]any{"key": "a", "kind": "chat", "plugin": "slow"})
	slowB := mustBinding(t, h, testEnv, map[string]any{"channel": slowCh, "session": "sess_1", "target": map[string]any{"t": "a"}})
	fastCh := mustChannel(t, h, testEnv, map[string]any{"key": "b", "kind": "chat", "plugin": "fast"})
	fastB := mustBinding(t, h, testEnv, map[string]any{"channel": fastCh, "session": "sess_1", "target": map[string]any{"t": "b"}})

	// Slow channel's worker blocks in Send.
	if err := h.Deliver(context.Background(), ports.Outbound{BindingRef: ports.BindingRef{BindingID: slowB}, Kind: "message", Text: "slow"}); err != nil {
		t.Fatalf("deliver slow: %v", err)
	}
	select {
	case <-slowEntered:
	case <-time.After(2 * time.Second):
		t.Fatal("slow channel did not start sending")
	}
	// The fast channel still completes while the slow one is stuck.
	if err := h.Deliver(context.Background(), ports.Outbound{BindingRef: ports.BindingRef{BindingID: fastB}, Kind: "message", Text: "fast"}); err != nil {
		t.Fatalf("deliver fast: %v", err)
	}
	if !waitFor(t, 2*time.Second, func() bool { return fast.sendCount() == 1 }) {
		t.Fatalf("fast channel blocked by slow one (sent=%d)", fast.sendCount())
	}
	release()
	if !waitFor(t, 2*time.Second, func() bool { return slow.sendCount() == 1 }) {
		t.Fatalf("slow channel never completed after release (sent=%d)", slow.sendCount())
	}
}

// --- validation -------------------------------------------------------------

func TestDeliver_RejectsUnknownKind(t *testing.T) {
	database := openDB(t)
	h := New(Options{DB: database})
	t.Cleanup(h.Close)
	_ = h.Register(context.Background(), &fakeChannelModule{key: "chat"})
	seedSession(t, database, testEnv.WorkspaceID, testEnv.EnvironmentID, "sess_1")
	chID := mustChannel(t, h, testEnv, map[string]any{"key": "chat-room", "kind": "chat", "plugin": "chat"})
	bID := mustBinding(t, h, testEnv, map[string]any{"channel": chID, "session": "sess_1", "target": map[string]any{"t": "z"}})
	err := h.Deliver(context.Background(), ports.Outbound{BindingRef: ports.BindingRef{BindingID: bID}, Kind: "bogus", Text: "x"})
	if pe, ok := err.(*ports.Error); !ok || pe.Code != "validation_failed" {
		t.Fatalf("unknown kind code=%v want validation_failed", err)
	}
}
