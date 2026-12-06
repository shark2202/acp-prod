package app_test

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"testing"
	"time"

	"acpprod/internal/app"
	channelhost "acpprod/internal/channel-host"
	"acpprod/internal/ports"
)

// startLocalChannel wires Access+Runtime with the real builtin local channel
// module, so the public inbound/outbound data plane runs against real sessions,
// a real fake ACP agent and the durable event log.
func startLocalChannel(t *testing.T) (*app.Runtime, *httptest.Server, *channelhost.LocalModule) {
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
	var mod *channelhost.LocalModule
	rt, err := app.NewRuntime(context.Background(), app.RuntimeConfig{
		DBPath:    filepath.Join(t.TempDir(), "acp.db"),
		AgentKey:  "fake",
		AgentArgv: helperArgv(),
		ChannelModules: map[string]func() ports.ChannelModule{
			"local": func() ports.ChannelModule {
				if mod == nil {
					mod = channelhost.NewLocalModule()
				}
				return mod
			},
		},
		RuntimeVersion: "1.0.0",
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
	return rt, srv, mod
}

func countEventType(t *testing.T, rt *app.Runtime, typ string) int {
	t.Helper()
	evs, _, err := rt.EventLog.Read(context.Background(), 0, 5000, ports.Filter{TypePrefix: typ})
	if err != nil {
		t.Fatalf("read events: %v", err)
	}
	n := 0
	for _, e := range evs {
		if e.Type == typ {
			n++
		}
	}
	return n
}

func listSessionTurns(t *testing.T, srv *httptest.Server, sid string) []map[string]any {
	t.Helper()
	out := callJSON(t, authReq(t, "GET", srv.URL+"/v1/sessions/"+sid+"/turns", nil), http.StatusOK)
	raw, _ := out["data"].([]any)
	turns := make([]map[string]any, 0, len(raw))
	for _, item := range raw {
		if m, ok := item.(map[string]any); ok {
			turns = append(turns, m)
		}
	}
	return turns
}

func problemFieldCodes(t *testing.T, out map[string]any) []string {
	t.Helper()
	raw, _ := out["errors"].([]any)
	var codes []string
	for _, item := range raw {
		if m, ok := item.(map[string]any); ok {
			if f, _ := m["field"].(string); f != "" {
				codes = append(codes, f)
			}
		}
	}
	return codes
}

// TestChannelDataPlaneInboundOutbound closes FR-C3/FR-C5 at the public edge:
// inbound injects one real source=channel turn and dedups; outbound enqueues,
// reaches the local module and emits channel.outbound.
func TestChannelDataPlaneInboundOutbound(t *testing.T) {
	rt, srv, mod := startLocalChannel(t)
	sid := createSession(t, srv)

	ch := callJSON(t, authReq(t, "POST", srv.URL+"/v1/channels", map[string]any{
		"key": "room", "kind": "chat", "plugin": "local", "direction": "bidirectional",
	}), http.StatusCreated)
	chID, _ := ch["id"].(string)
	if chID == "" {
		t.Fatalf("no channel id in %v", ch)
	}
	bind := callJSON(t, authReq(t, "POST", srv.URL+"/v1/channel-bindings", map[string]any{
		"channel": chID, "session": sid, "target": map[string]any{"room": "r1"},
	}), http.StatusCreated)
	bid, _ := bind["id"].(string)
	if bid == "" {
		t.Fatalf("no binding id in %v", bind)
	}
	callJSON(t, authReq(t, "POST", srv.URL+"/v1/channels/"+chID+"/start", nil), http.StatusOK)

	// A foreign/unknown binding id is a 404 before the host is touched.
	notFound := callJSON(t, authReq(t, "POST", srv.URL+"/v1/channel-bindings/cbd_foreign/inbound", map[string]any{
		"platform_message_id": "p0", "text": "hello",
	}), http.StatusNotFound)
	if notFound["code"] != "not_found" {
		t.Fatalf("foreign binding code=%v want not_found", notFound["code"])
	}

	// Inbound: the platform connector feeds the module's subscription.
	if !mod.Push(bid, ports.Inbound{PlatformMessageID: "p1", Text: "hello agent"}) {
		t.Fatal("local module has no subscription for the binding")
	}
	accepted := callJSON(t, authReq(t, "POST", srv.URL+"/v1/channel-bindings/"+bid+"/inbound", map[string]any{
		"platform_message_id": "p1b", "text": "hello from the data plane",
	}), http.StatusAccepted)
	if accepted["status"] != "accepted" || accepted["binding_id"] != bid {
		t.Fatalf("inbound result=%v", accepted)
	}
	if !waitCond(t, 15*time.Second, func() bool { return countEvents(t, rt, sid, "turn.completed") >= 2 }) {
		t.Fatal("data plane inbound did not execute a turn")
	}

	// Duplicate platform_message_id: still 202, but no second turn.
	dup := callJSON(t, authReq(t, "POST", srv.URL+"/v1/channel-bindings/"+bid+"/inbound", map[string]any{
		"platform_message_id": "p1b", "text": "hello from the data plane",
	}), http.StatusAccepted)
	if dup["status"] != "accepted" {
		t.Fatalf("duplicate inbound result=%v", dup)
	}
	time.Sleep(300 * time.Millisecond)
	if n := len(listSessionTurns(t, srv, sid)); n != 2 {
		t.Fatalf("turns after duplicate=%d want 2", n)
	}
	turns := listSessionTurns(t, srv, sid)
	for _, turn := range turns {
		if turn["source"] != "channel" {
			t.Fatalf("turn source=%v want channel (%v)", turn["source"], turn)
		}
	}

	// Outbound: queued through the binding's ordered queue to the module.
	queued := callJSON(t, authReq(t, "POST", srv.URL+"/v1/channel-bindings/"+bid+"/outbound", map[string]any{
		"kind": "message", "text": "outbound from the data plane",
	}), http.StatusAccepted)
	if queued["status"] != "queued" || queued["binding_id"] != bid {
		t.Fatalf("outbound result=%v", queued)
	}
	if !waitCond(t, 5*time.Second, func() bool { return mod.SentCount() == 1 }) {
		t.Fatalf("local module recorded %d outbounds want 1", mod.SentCount())
	}
	if got := mod.Sent()[0]; got.Kind != "message" || got.Text != "outbound from the data plane" {
		t.Fatalf("recorded outbound=%+v", got)
	}
	if !waitCond(t, 5*time.Second, func() bool { return countEventType(t, rt, "channel.outbound") == 1 }) {
		t.Fatalf("channel.outbound events=%d want 1", countEventType(t, rt, "channel.outbound"))
	}

	// Unknown outbound kind is a 422 at /kind and never reaches the module.
	bad := callJSON(t, authReq(t, "POST", srv.URL+"/v1/channel-bindings/"+bid+"/outbound", map[string]any{
		"kind": "bogus", "text": "nope",
	}), http.StatusUnprocessableEntity)
	if bad["code"] != "validation_failed" {
		t.Fatalf("unknown kind code=%v want validation_failed (%v)", bad["code"], bad)
	}
	if fields := problemFieldCodes(t, bad); len(fields) != 1 || fields[0] != "/kind" {
		t.Fatalf("unknown kind fields=%v want [/kind]", fields)
	}
	if mod.SentCount() != 1 {
		t.Fatalf("unknown kind reached the module: sends=%d", mod.SentCount())
	}
}

// TestChannelDataPlaneOneWay pins FR-C5 at the public edge: a one-way channel
// rejects the wrong direction and produces no turn.
func TestChannelDataPlaneOneWay(t *testing.T) {
	rt, srv, _ := startLocalChannel(t)
	sid := createSession(t, srv)

	outCh := callJSON(t, authReq(t, "POST", srv.URL+"/v1/channels", map[string]any{
		"key": "feed", "kind": "feed", "plugin": "local", "direction": "outbound_only",
	}), http.StatusCreated)
	outChID, _ := outCh["id"].(string)
	outBind := callJSON(t, authReq(t, "POST", srv.URL+"/v1/channel-bindings", map[string]any{
		"channel": outChID, "session": sid, "target": map[string]any{"room": "out"},
	}), http.StatusCreated)
	outBID, _ := outBind["id"].(string)
	callJSON(t, authReq(t, "POST", srv.URL+"/v1/channels/"+outChID+"/start", nil), http.StatusOK)

	rejected := callJSON(t, authReq(t, "POST", srv.URL+"/v1/channel-bindings/"+outBID+"/inbound", map[string]any{
		"platform_message_id": "p1", "text": "should not run",
	}), http.StatusUnprocessableEntity)
	if rejected["code"] != "channel_one_way" {
		t.Fatalf("outbound-only inbound code=%v want channel_one_way (%v)", rejected["code"], rejected)
	}
	time.Sleep(300 * time.Millisecond)
	if n := len(listSessionTurns(t, srv, sid)); n != 0 {
		t.Fatalf("outbound-only inbound created %d turns want 0", n)
	}
	if n := countEvents(t, rt, sid, "turn.completed"); n != 0 {
		t.Fatalf("outbound-only inbound completed %d turns want 0", n)
	}

	inCh := callJSON(t, authReq(t, "POST", srv.URL+"/v1/channels", map[string]any{
		"key": "inbox", "kind": "chat", "plugin": "local", "direction": "bidirectional",
	}), http.StatusCreated)
	inChID, _ := inCh["id"].(string)
	inBind := callJSON(t, authReq(t, "POST", srv.URL+"/v1/channel-bindings", map[string]any{
		"channel": inChID, "session": sid, "target": map[string]any{"room": "in"}, "direction": "inbound",
	}), http.StatusCreated)
	inBID, _ := inBind["id"].(string)

	rejected = callJSON(t, authReq(t, "POST", srv.URL+"/v1/channel-bindings/"+inBID+"/outbound", map[string]any{
		"kind": "message", "text": "should not queue",
	}), http.StatusUnprocessableEntity)
	if rejected["code"] != "channel_one_way" {
		t.Fatalf("inbound-only outbound code=%v want channel_one_way (%v)", rejected["code"], rejected)
	}
}
