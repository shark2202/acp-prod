package channelhost

import (
	"context"
	"testing"
	"time"

	"acpprod/internal/ports"
)

// managedFake is a fakeChannelModule whose spawn/hello/start/stop lifecycle is
// owned by another host (the plugin host in production).
type managedFake struct {
	*fakeChannelModule
	healthStatus string
	healthCalls  int
}

func (m *managedFake) Managed() bool { return true }

func (m *managedFake) Health(context.Context) (ports.ModuleHealth, error) {
	m.mu.Lock()
	m.healthCalls++
	st := m.healthStatus
	m.mu.Unlock()
	if st == "" {
		st = "healthy"
	}
	return ports.ModuleHealth{Status: st}, nil
}

func (m *managedFake) lifecycleCalls() (hello, start, stop, health int) {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.hello, m.start, m.stop, m.healthCalls
}

// TestC8_ManagedModuleNotRenegotiated proves ChannelHost.Start attaches routing
// to an already-started process/plugin module without calling Hello/Start again
// (a second Start would spawn a second child process).
func TestC8_ManagedModuleNotRenegotiated(t *testing.T) {
	database := openDB(t)
	events := &capLog{}
	inj := &fakeInjector{}
	base := &fakeChannelModule{key: "proc", integration: "process"}
	mod := &managedFake{fakeChannelModule: base}
	h := New(Options{DB: database, Events: events, Injector: inj})
	t.Cleanup(h.Close)
	if err := h.Register(context.Background(), mod); err != nil {
		t.Fatalf("register: %v", err)
	}
	seedSession(t, database, testEnv.WorkspaceID, testEnv.EnvironmentID, "sess_1")
	chID := mustChannel(t, h, testEnv, map[string]any{"key": "proc-room", "kind": "chat", "plugin": "proc"})
	bID := mustBinding(t, h, testEnv, map[string]any{
		"channel": chID, "session": "sess_1", "target": map[string]any{"room": "r1"},
	})

	if err := h.Start(context.Background(), chID); err != nil {
		t.Fatalf("start: %v", err)
	}
	hello, start, _, health := mod.lifecycleCalls()
	if hello != 0 || start != 0 {
		t.Fatalf("managed module renegotiated: hello=%d start=%d want 0/0", hello, start)
	}
	if health == 0 {
		t.Fatal("managed module health was not checked")
	}
	ch, err := h.GetChannel(context.Background(), testEnv, chID)
	if err != nil || ch["status"] != "running" {
		t.Fatalf("channel status=%v err=%v want running", ch["status"], err)
	}

	// Routing is live: an inbound from the module's subscription is injected.
	base.sub <- ports.Inbound{BindingRef: ports.BindingRef{BindingID: bID}, Text: "hi"}
	if !waitFor(t, 2*time.Second, func() bool { return inj.count() >= 1 }) {
		t.Fatal("managed module inbound never reached the injector")
	}

	// Stopping the channel detaches routing but leaves the plugin-owned process
	// running for the next channel.
	if err := h.Stop(context.Background(), chID, "test"); err != nil {
		t.Fatalf("stop channel: %v", err)
	}
	if _, _, stopped, _ := mod.lifecycleCalls(); stopped != 0 {
		t.Fatalf("managed module stopped by ChannelHost: stop=%d want 0", stopped)
	}

	// A module that disappeared (plugin stopped) makes the next start fail
	// closed with 503 instead of panicking.
	h.Unregister("proc")
	err = h.Start(context.Background(), chID)
	pe, ok := err.(*ports.Error)
	if !ok || pe.Code != "channel_module_missing" || pe.HTTPStatus != 503 {
		t.Fatalf("start after unregister err=%v want channel_module_missing/503", err)
	}
}

// TestC8_ManagedUnhealthyFailsStart proves a process whose health reports failed
// cannot be started as a channel.
func TestC8_ManagedUnhealthyFailsStart(t *testing.T) {
	database := openDB(t)
	mod := &managedFake{fakeChannelModule: &fakeChannelModule{key: "proc", integration: "process"}, healthStatus: "failed"}
	h := New(Options{DB: database})
	t.Cleanup(h.Close)
	if err := h.Register(context.Background(), mod); err != nil {
		t.Fatalf("register: %v", err)
	}
	seedSession(t, database, testEnv.WorkspaceID, testEnv.EnvironmentID, "sess_1")
	chID := mustChannel(t, h, testEnv, map[string]any{"key": "proc-room", "kind": "chat", "plugin": "proc"})

	err := h.Start(context.Background(), chID)
	pe, ok := err.(*ports.Error)
	if !ok || pe.Code != "channel_start_failed" || pe.HTTPStatus != 502 {
		t.Fatalf("start unhealthy err=%v want channel_start_failed/502", err)
	}
	if hello, start, _, _ := mod.lifecycleCalls(); hello != 0 || start != 0 {
		t.Fatalf("unhealthy module negotiated: hello=%d start=%d", hello, start)
	}
	ch, _ := h.GetChannel(context.Background(), testEnv, chID)
	if ch["status"] != "failed" {
		t.Fatalf("channel status=%v want failed", ch["status"])
	}
}

// TestC8_UnregisterRunningChannelFailsSendNotCrash proves Unregister leaves a
// running worker alive: its next outbound records channel_module_missing and the
// host keeps serving.
func TestC8_UnregisterRunningChannelFailsSendNotCrash(t *testing.T) {
	database := openDB(t)
	events := &capLog{}
	mod := &managedFake{fakeChannelModule: &fakeChannelModule{key: "proc", integration: "process"}}
	h := New(Options{DB: database, Events: events})
	t.Cleanup(h.Close)
	if err := h.Register(context.Background(), mod); err != nil {
		t.Fatalf("register: %v", err)
	}
	seedSession(t, database, testEnv.WorkspaceID, testEnv.EnvironmentID, "sess_1")
	chID := mustChannel(t, h, testEnv, map[string]any{"key": "proc-room", "kind": "chat", "plugin": "proc"})
	bID := mustBinding(t, h, testEnv, map[string]any{
		"channel": chID, "session": "sess_1", "target": map[string]any{"room": "r1"},
	})
	if err := h.Start(context.Background(), chID); err != nil {
		t.Fatalf("start: %v", err)
	}
	ref := ports.BindingRef{BindingID: bID, ChannelID: chID}
	if err := h.Deliver(context.Background(), ports.Outbound{BindingRef: ref, Kind: "message", Text: "before"}); err != nil {
		t.Fatalf("deliver before: %v", err)
	}
	if !waitFor(t, 2e9, func() bool { return mod.sendCount() == 1 }) {
		t.Fatal("first outbound never reached the module")
	}

	h.Unregister("proc")
	if err := h.Deliver(context.Background(), ports.Outbound{BindingRef: ref, Kind: "message", Text: "after"}); err != nil {
		t.Fatalf("deliver after: %v", err)
	}
	if !waitFor(t, 2e9, func() bool { return events.count("channel.error") >= 1 }) {
		t.Fatal("missing channel.error after module disappeared")
	}
	if mod.sendCount() != 1 {
		t.Fatalf("outbound reached an unregistered module: sends=%d want 1", mod.sendCount())
	}
	ch, err := h.GetChannel(context.Background(), testEnv, chID)
	if err != nil || ch["status"] != "running" {
		t.Fatalf("host state after unregister: status=%v err=%v", ch["status"], err)
	}
}
