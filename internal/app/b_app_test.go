package app_test

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"reflect"
	"sync"
	"testing"
	"time"

	"acpprod/internal/app"
	"acpprod/internal/ports"
)

// fakeEmailTransport records sends so the app-level sender test can confirm the
// dispatcher actually invoked the transport.
type fakeEmailTransport struct {
	mu    sync.Mutex
	sends int
}

func (f *fakeEmailTransport) Type() string                               { return "email" }
func (f *fakeEmailTransport) Verify(context.Context, ports.Sender) error { return nil }
func (f *fakeEmailTransport) Send(context.Context, ports.Message) (ports.DeliveryReceipt, error) {
	f.mu.Lock()
	f.sends++
	f.mu.Unlock()
	return ports.DeliveryReceipt{ID: "m1", Status: "sent", ProviderMessageID: "m1", At: time.Now().UTC()}, nil
}
func (f *fakeEmailTransport) count() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.sends
}

// appTestChannel is a builtin bidirectional channel used to drive the real
// inbound -> binding -> turn path through the assembled runtime.
type appTestChannel struct {
	in chan ports.Inbound

	mu   sync.Mutex
	sent []ports.Outbound
}

func newAppTestChannel() *appTestChannel {
	return &appTestChannel{in: make(chan ports.Inbound, 16)}
}
func (c *appTestChannel) Manifest() ports.ModuleManifest {
	return ports.ModuleManifest{Key: "local", Kind: "channel", Integration: "builtin", Version: "1.0.0"}
}
func (c *appTestChannel) Hello(context.Context) (ports.ModuleCapabilities, error) {
	return ports.ModuleCapabilities{Inbound: true, Outbound: true}, nil
}
func (c *appTestChannel) Start(context.Context, ports.BindingConfig) error { return nil }
func (c *appTestChannel) Stop(context.Context, string) error               { return nil }
func (c *appTestChannel) Send(_ context.Context, out ports.Outbound) (ports.DeliveryReceipt, error) {
	c.mu.Lock()
	c.sent = append(c.sent, out)
	c.mu.Unlock()
	return ports.DeliveryReceipt{Status: "sent"}, nil
}
func (c *appTestChannel) Subscribe(context.Context, ports.BindingRef) (<-chan ports.Inbound, error) {
	return c.in, nil
}
func (c *appTestChannel) Unsubscribe(context.Context, ports.BindingRef) error { return nil }
func (c *appTestChannel) Health(context.Context) (ports.ModuleHealth, error) {
	return ports.ModuleHealth{Status: "healthy"}, nil
}

// startB wires Access+Runtime with B dependencies injected (real fake ACP agent,
// fake email transport, one builtin channel module).
func startB(t *testing.T) (*app.Runtime, *httptest.Server, *appTestChannel, *fakeEmailTransport) {
	t.Helper()
	return startBWithModules(t, nil)
}

// startBWithModules is startB plus extra channel-module factories (e.g. a
// source-form fixture). The builtin "local" module is always present.
func startBWithModules(t *testing.T, extra map[string]func() ports.ChannelModule) (*app.Runtime, *httptest.Server, *appTestChannel, *fakeEmailTransport) {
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
	var mod *appTestChannel
	modules := map[string]func() ports.ChannelModule{
		"local": func() ports.ChannelModule {
			c := newAppTestChannel()
			if mod == nil {
				mod = c
			}
			return c
		},
	}
	for key, factory := range extra {
		modules[key] = factory
	}
	rt, err := app.NewRuntime(context.Background(), app.RuntimeConfig{
		DBPath:           filepath.Join(t.TempDir(), "acp.db"),
		AgentKey:         "fake",
		AgentArgv:        helperArgv(),
		SenderTransports: map[string]ports.SenderTransport{"email": mail},
		ChannelModules:   modules,
		RuntimeVersion:   "1.0.0",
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
	return rt, srv, mod, mail
}

func countEvents(t *testing.T, rt *app.Runtime, sid, typ string) int {
	t.Helper()
	evs, _, err := rt.EventLog.Read(context.Background(), 0, 1000, ports.Filter{SessionID: sid})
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

func waitCond(t *testing.T, d time.Duration, cond func() bool) bool {
	t.Helper()
	deadline := time.Now().Add(d)
	for time.Now().Before(deadline) {
		if cond() {
			return true
		}
		time.Sleep(20 * time.Millisecond)
	}
	return cond()
}

// --- B-1: email send -> delivered -> reply routes to the same session --------

func TestB1_AppEmailSendDeliveredReply(t *testing.T) {
	rt, srv, _, mail := startB(t)
	sid := createSession(t, srv)

	snd := callJSON(t, authReq(t, "POST", srv.URL+"/v1/senders", map[string]any{
		"key": "mail", "type": "email", "spec": map[string]any{"from_email": "bot@acme.test"},
	}), http.StatusCreated)
	senderID, _ := snd["id"].(string)
	if senderID == "" {
		t.Fatalf("no sender id in %v", snd)
	}

	acc := callJSON(t, authReq(t, "POST", srv.URL+"/v1/senders/"+senderID+"/messages", map[string]any{
		"to": []string{"human@acme.test"}, "subject": "status", "body": "build green",
		"session_id": sid, "idempotency_key": "k1",
	}), http.StatusAccepted)
	msgID, _ := acc["message_id"].(string)
	if msgID == "" {
		t.Fatalf("no message_id in %v", acc)
	}
	if s, _ := acc["status"].(string); s == "duplicate" {
		t.Fatalf("unexpected duplicate: %v", acc)
	}

	// Idempotent replay does not create a second message.
	dup := callJSON(t, authReq(t, "POST", srv.URL+"/v1/senders/"+senderID+"/messages", map[string]any{
		"to": []string{"human@acme.test"}, "subject": "status", "body": "build green",
		"session_id": sid, "idempotency_key": "k1",
	}), http.StatusAccepted)
	if dup["status"] != "duplicate" || dup["message_id"] != msgID {
		t.Fatalf("idempotent replay: %v", dup)
	}

	processed := callJSON(t, authReq(t, "POST", srv.URL+"/v1/messages/"+msgID+"/process", nil), http.StatusOK)
	if processed["status"] != "sent" {
		t.Fatalf("after process status=%v want sent", processed["status"])
	}
	if mail.count() != 1 {
		t.Fatalf("transport sends=%d want 1", mail.count())
	}

	callJSON(t, authReq(t, "POST", srv.URL+"/v1/messages/"+msgID+"/delivered", nil), http.StatusOK)
	got := callJSON(t, authReq(t, "GET", srv.URL+"/v1/messages/"+msgID, nil), http.StatusOK)
	if got["status"] != "delivered" {
		t.Fatalf("status=%v want delivered", got["status"])
	}
	token, _ := got["conversation_token"].(string)
	if token == "" {
		t.Fatalf("no conversation_token in %v", got)
	}

	// An inbound email reply routes back to the same session (injects a turn).
	reply := callJSON(t, authReq(t, "POST", srv.URL+"/v1/replies", map[string]any{
		"conversation_token": token, "from": "human@acme.test", "text": "ship it",
	}), http.StatusAccepted)
	if reply["session_id"] != sid {
		t.Fatalf("reply session=%v want %s", reply["session_id"], sid)
	}
	if !waitCond(t, 10*time.Second, func() bool { return countEvents(t, rt, sid, "turn.completed") >= 1 }) {
		t.Fatal("reply did not execute a turn in the session")
	}
}

// --- B-2: real inbound -> turn, duplicate not re-executed --------------------

func TestB2_AppChannelInbound(t *testing.T) {
	rt, srv, mod, _ := startB(t)
	if mod == nil {
		t.Fatal("channel module not constructed")
	}
	sid := createSession(t, srv)

	ch := callJSON(t, authReq(t, "POST", srv.URL+"/v1/channels", map[string]any{
		"key": "room", "kind": "chat", "plugin": "local", "direction": "bidirectional",
	}), http.StatusCreated)
	chID, _ := ch["id"].(string)
	if chID == "" {
		t.Fatalf("no channel id in %v", ch)
	}
	bind := callJSON(t, authReq(t, "POST", srv.URL+"/v1/bindings", map[string]any{
		"channel": chID, "session": sid, "target": map[string]any{"room": "r1"},
	}), http.StatusCreated)
	if bid, _ := bind["id"].(string); bid == "" {
		t.Fatalf("no binding id in %v", bind)
	}
	callJSON(t, authReq(t, "POST", srv.URL+"/v1/channels/"+chID+"/start", nil), http.StatusOK)

	// Inbound from the platform module runs a real turn.
	mod.in <- ports.Inbound{PlatformMessageID: "p1", Text: "hello agent"}
	if !waitCond(t, 15*time.Second, func() bool { return countEvents(t, rt, sid, "turn.completed") >= 1 }) {
		t.Fatal("inbound did not execute a turn")
	}
	// The same platform message id is not re-executed.
	mod.in <- ports.Inbound{PlatformMessageID: "p1", Text: "hello agent"}
	time.Sleep(400 * time.Millisecond)
	if n := countEvents(t, rt, sid, "turn.completed"); n != 1 {
		t.Fatalf("duplicate inbound re-executed: turn.completed=%d want 1", n)
	}
}

// --- B-5: manual message replay ---------------------------------------------

func TestB5_AppMessageReplay(t *testing.T) {
	rt, srv, _, _ := startB(t)

	snd := callJSON(t, authReq(t, "POST", srv.URL+"/v1/senders", map[string]any{
		"key": "mail", "type": "email", "spec": map[string]any{"from_email": "bot@acme.test"},
	}), http.StatusCreated)
	senderID, _ := snd["id"].(string)
	if senderID == "" {
		t.Fatalf("no sender id in %v", snd)
	}
	orig := callJSON(t, authReq(t, "POST", srv.URL+"/v1/senders/"+senderID+"/messages", map[string]any{
		"to": []string{"human@acme.test"}, "subject": "status", "body": "build green",
		"headers": map[string]any{"X-Trace": "t1"}, "session_id": "sess_1",
		"idempotency_key": "orig-1",
	}), http.StatusAccepted)
	origID, _ := orig["message_id"].(string)
	if origID == "" {
		t.Fatalf("no message_id in %v", orig)
	}

	replay := callJSON(t, authReq(t, "POST", srv.URL+"/v1/messages/"+origID+"/replay", nil), http.StatusAccepted)
	newID, _ := replay["message_id"].(string)
	if newID == "" || newID == origID {
		t.Fatalf("replay id=%q original=%q want a new message", newID, origID)
	}
	if replay["status"] != "accepted" || replay["kind"] != "email" || replay["replayed_from"] != origID {
		t.Fatalf("replay result=%v", replay)
	}

	origMsg := callJSON(t, authReq(t, "GET", srv.URL+"/v1/messages/"+origID, nil), http.StatusOK)
	newMsg := callJSON(t, authReq(t, "GET", srv.URL+"/v1/messages/"+newID, nil), http.StatusOK)
	if newMsg["sender_id"] != origMsg["sender_id"] || newMsg["kind"] != origMsg["kind"] {
		t.Fatalf("replay sender/kind=%v/%v want %v/%v", newMsg["sender_id"], newMsg["kind"], origMsg["sender_id"], origMsg["kind"])
	}
	ot, _ := origMsg["target"].(map[string]any)
	nt, _ := newMsg["target"].(map[string]any)
	for _, key := range []string{"subject", "body", "session_id"} {
		if nt[key] != ot[key] {
			t.Fatalf("replay target[%s]=%v want %v", key, nt[key], ot[key])
		}
	}
	if !reflect.DeepEqual(nt["to"], ot["to"]) || !reflect.DeepEqual(nt["headers"], ot["headers"]) {
		t.Fatalf("replay target=%v want original target=%v", nt, ot)
	}

	// A repeated replay points at the same new message and does not insert.
	dup := callJSON(t, authReq(t, "POST", srv.URL+"/v1/messages/"+origID+"/replay", nil), http.StatusAccepted)
	if dup["status"] != "duplicate" || dup["message_id"] != newID || dup["replayed_from"] != origID {
		t.Fatalf("duplicate replay=%v want duplicate id=%s", dup, newID)
	}
	var rows int
	if err := rt.DB.QueryRowContext(context.Background(), `SELECT COUNT(*) FROM message`).Scan(&rows); err != nil {
		t.Fatalf("count messages: %v", err)
	}
	if rows != 2 {
		t.Fatalf("message rows=%d want 2 (original + one replay)", rows)
	}

	// Unknown ids are 404, never a replay of an arbitrary message.
	callJSON(t, authReq(t, "POST", srv.URL+"/v1/messages/msg_missing/replay", nil), http.StatusNotFound)

	// The replay is audited once, linked back to the original.
	evs, _, err := rt.EventLog.Read(context.Background(), 0, 1000, ports.Filter{TypePrefix: "message.replayed"})
	if err != nil {
		t.Fatalf("read events: %v", err)
	}
	if len(evs) != 1 {
		t.Fatalf("message.replayed events=%d want 1", len(evs))
	}
	if evs[0].Data["message_id"] != newID || evs[0].Data["replayed_from"] != origID {
		t.Fatalf("message.replayed data=%v", evs[0].Data)
	}

	// A malformed persisted target is a validation error, not a panic.
	orig2 := callJSON(t, authReq(t, "POST", srv.URL+"/v1/senders/"+senderID+"/messages", map[string]any{
		"to": []string{"human@acme.test"}, "subject": "s", "body": "b", "idempotency_key": "orig-2",
	}), http.StatusAccepted)
	orig2ID, _ := orig2["message_id"].(string)
	if _, err := rt.DB.ExecContext(context.Background(), `UPDATE message SET target='{not json' WHERE id=?`, orig2ID); err != nil {
		t.Fatalf("corrupt target: %v", err)
	}
	callJSON(t, authReq(t, "POST", srv.URL+"/v1/messages/"+orig2ID+"/replay", nil), http.StatusUnprocessableEntity)

	// A persisted email target with no recipients is also rejected.
	if _, err := rt.DB.ExecContext(context.Background(),
		`UPDATE message SET target='{"subject":"s","body":"b","request_hash":"h"}' WHERE id=?`, orig2ID); err != nil {
		t.Fatalf("clear recipients: %v", err)
	}
	callJSON(t, authReq(t, "POST", srv.URL+"/v1/messages/"+orig2ID+"/replay", nil), http.StatusUnprocessableEntity)

	// A legacy message row can outlive its sender (the sender delete is blocked
	// by FK while messages exist); replay must fail validation, not panic.
	if _, err := rt.DB.ExecContext(context.Background(), `PRAGMA foreign_keys=OFF`); err != nil {
		t.Fatalf("disable fk: %v", err)
	}
	if _, err := rt.DB.ExecContext(context.Background(), `DELETE FROM sender WHERE id=?`, senderID); err != nil {
		t.Fatalf("delete sender: %v", err)
	}
	if _, err := rt.DB.ExecContext(context.Background(), `PRAGMA foreign_keys=ON`); err != nil {
		t.Fatalf("restore fk: %v", err)
	}
	callJSON(t, authReq(t, "POST", srv.URL+"/v1/messages/"+origID+"/replay", nil), http.StatusUnprocessableEntity)
}

// --- B-4: plugin admin endpoints are wired ----------------------------------

func TestB4_AppPluginAdmin(t *testing.T) {
	_, srv, _, _ := startB(t)

	inst := callJSON(t, authReq(t, "POST", srv.URL+"/v1/plugins", map[string]any{
		"key": "local", "kind": "channel", "integration": "builtin", "version": "1.0.0",
	}), http.StatusCreated)
	pid, _ := inst["plugin_id"].(string)
	if pid == "" {
		t.Fatalf("no plugin_id in %v", inst)
	}
	started := callJSON(t, authReq(t, "POST", srv.URL+"/v1/plugins/"+pid+"/start", nil), http.StatusOK)
	if started["status"] != "running" {
		t.Fatalf("plugin status=%v want running", started["status"])
	}
	health := callJSON(t, authReq(t, "GET", srv.URL+"/v1/plugins/"+pid+"/health", nil), http.StatusOK)
	if health["status"] != "healthy" {
		t.Fatalf("plugin health=%v", health["status"])
	}
	list := callJSON(t, authReq(t, "GET", srv.URL+"/v1/plugins", nil), http.StatusOK)
	items, _ := list["plugins"].([]any)
	if len(items) != 1 {
		t.Fatalf("plugin list=%v", list["plugins"])
	}
}
