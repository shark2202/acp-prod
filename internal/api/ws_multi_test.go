package api

import (
	"context"
	"encoding/binary"
	"encoding/json"
	"net/http/httptest"
	"testing"
	"time"

	"acpprod/internal/ports"
)

// wsCloseBody builds an RFC 6455 close payload: 2-byte code + UTF-8 reason.
func wsCloseBody(code int, reason string) []byte {
	body := make([]byte, 2+len(reason))
	binary.BigEndian.PutUint16(body[:2], uint16(code))
	copy(body[2:], reason)
	return body
}

// TestWSServer_CloseFrameEcho proves a client close frame is answered with a
// server close frame carrying the received (or sanitized) status code instead
// of a bare TCP EOF.
func TestWSServer_CloseFrameEcho(t *testing.T) {
	cases := []struct {
		name    string
		payload []byte
		want    uint16
	}{
		{name: "echo 1000", payload: wsCloseBody(1000, "normal"), want: 1000},
		{name: "empty defaults to 1000", payload: nil, want: 1000},
		{name: "reserved code sanitized", payload: wsCloseBody(1005, ""), want: 1000},
		{name: "short payload sanitized", payload: []byte{0x03}, want: 1000},
		{name: "private code echoed", payload: wsCloseBody(4400, "bye"), want: 4400},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			srv := newTestServer(newA1Log(), 0)
			defer srv.Close()

			c, closeWS := wsDial(t, srv.URL, "tok")
			defer closeWS()

			if err := c.writeFrame(0x8, tc.payload); err != nil {
				t.Fatalf("write close: %v", err)
			}
			_ = c.conn.SetReadDeadline(time.Now().Add(5 * time.Second))
			op, payload, err := c.readMessage()
			if err != nil {
				t.Fatalf("read close reply: %v (server closed without a close frame)", err)
			}
			if op != 0x8 {
				t.Fatalf("reply opcode=%d want close (8)", op)
			}
			if len(payload) < 2 {
				t.Fatalf("close reply payload=%v want at least a 2-byte code", payload)
			}
			if code := binary.BigEndian.Uint16(payload[:2]); code != tc.want {
				t.Fatalf("reply close code=%d want %d", code, tc.want)
			}
		})
	}
}

// TestWSServer_MultiSubscriptionFanout proves every subscriptions[] item opens
// a real session, gets its own subscribed frame, and receives only its own
// filtered events tagged with the correct subscription_id.
func TestWSServer_MultiSubscriptionFanout(t *testing.T) {
	log := newA1Log()
	srv := newTestServer(log, 0)
	defer srv.Close()

	c, closeWS := wsDial(t, srv.URL, "tok")
	defer closeWS()

	wsSendJSON(t, c, map[string]any{"type": "hello", "payload": map[string]any{}})
	if typ, _ := wsRead(t, c); typ != "welcome" {
		t.Fatalf("expected welcome, got %q", typ)
	}

	wsSendJSON(t, c, map[string]any{
		"type": "subscribe",
		"id":   "sub-multi",
		"payload": map[string]any{"subscriptions": []map[string]any{
			{"id": "sub-a", "filters": map[string]any{"session_id": "sess_a"}},
			{"id": "sub-b", "filters": map[string]any{"session_id": "sess_b"}},
		}},
	})

	type subscribed struct {
		ID     string `json:"id"`
		Cursor uint64 `json:"cursor"`
	}
	var subs []subscribed
	for len(subs) < 2 {
		typ, payload := wsRead(t, c)
		if typ != "subscribed" {
			t.Fatalf("frame %q before both subscribed frames: %s", typ, payload)
		}
		var p subscribed
		if err := json.Unmarshal(payload, &p); err != nil {
			t.Fatalf("subscribed payload: %v", err)
		}
		subs = append(subs, p)
	}
	if subs[0].ID != "sub-a" || subs[1].ID != "sub-b" {
		t.Fatalf("subscribed ids=%v want [sub-a sub-b]", []string{subs[0].ID, subs[1].ID})
	}
	if subs[0].Cursor != 1 || subs[1].Cursor != 1 {
		t.Fatalf("subscribed cursors=%d,%d want 1,1 on an empty log", subs[0].Cursor, subs[1].Cursor)
	}

	if _, err := log.Append(context.Background(), []ports.Event{
		{ID: "evt-a", WorkspaceID: "ws_1", EnvironmentID: "env_1", SessionID: "sess_a", Type: "turn.output"},
		{ID: "evt-b", WorkspaceID: "ws_1", EnvironmentID: "env_1", SessionID: "sess_b", Type: "turn.output"},
	}); err != nil {
		t.Fatalf("append: %v", err)
	}

	type eventPayload struct {
		SubscriptionID string `json:"subscription_id"`
		Event          struct {
			ID        string `json:"id"`
			Seq       uint64 `json:"seq"`
			SessionID string `json:"session_id"`
			Type      string `json:"type"`
		} `json:"event"`
	}
	got := make(map[string]eventPayload, 2)
	for len(got) < 2 {
		typ, payload := wsRead(t, c)
		if typ != "event" {
			t.Fatalf("frame %q before both events: %s", typ, payload)
		}
		var p eventPayload
		if err := json.Unmarshal(payload, &p); err != nil {
			t.Fatalf("event payload: %v", err)
		}
		got[p.SubscriptionID] = p
	}

	a, ok := got["sub-a"]
	if !ok {
		t.Fatalf("no event tagged sub-a: %+v", got)
	}
	if a.Event.ID != "evt-a" || a.Event.SessionID != "sess_a" || a.Event.Type != "turn.output" || a.Event.Seq != 1 {
		t.Fatalf("sub-a event=%+v want evt-a/sess_a/turn.output/seq1", a.Event)
	}
	b, ok := got["sub-b"]
	if !ok {
		t.Fatalf("no event tagged sub-b: %+v", got)
	}
	if b.Event.ID != "evt-b" || b.Event.SessionID != "sess_b" || b.Event.Type != "turn.output" || b.Event.Seq != 2 {
		t.Fatalf("sub-b event=%+v want evt-b/sess_b/turn.output/seq2", b.Event)
	}
}

// TestWSServer_MultiSubscriptionFromSeq proves each item's cursor is honored
// independently: one subscription replays from its own from_seq while another
// starts live.
func TestWSServer_MultiSubscriptionFromSeq(t *testing.T) {
	log := newA1Log()
	if _, err := log.Append(context.Background(), []ports.Event{
		{ID: "a1", SessionID: "sess_a", Type: "turn.output"},
		{ID: "b2", SessionID: "sess_b", Type: "turn.output"},
		{ID: "a3", SessionID: "sess_a", Type: "turn.output"},
	}); err != nil {
		t.Fatalf("seed: %v", err)
	}
	srv := newTestServer(log, 0)
	defer srv.Close()

	c, closeWS := wsDial(t, srv.URL, "tok")
	defer closeWS()

	wsSendJSON(t, c, map[string]any{"type": "hello", "payload": map[string]any{}})
	if typ, _ := wsRead(t, c); typ != "welcome" {
		t.Fatalf("expected welcome, got %q", typ)
	}
	wsSendJSON(t, c, map[string]any{
		"type": "subscribe",
		"payload": map[string]any{"subscriptions": []map[string]any{
			{"id": "sub-a", "filters": map[string]any{"session_id": "sess_a"}, "from_seq": 1},
			{"id": "sub-b", "filters": map[string]any{"session_id": "sess_b"}},
		}},
	})

	cursors := make(map[string]uint64, 2)
	for len(cursors) < 2 {
		typ, payload := wsRead(t, c)
		if typ != "subscribed" {
			t.Fatalf("frame %q before subscribed: %s", typ, payload)
		}
		var p struct {
			ID     string `json:"id"`
			Cursor uint64 `json:"cursor"`
		}
		if err := json.Unmarshal(payload, &p); err != nil {
			t.Fatalf("subscribed payload: %v", err)
		}
		cursors[p.ID] = p.Cursor
	}
	if cursors["sub-a"] != 2 {
		t.Fatalf("sub-a cursor=%d want 2 (from_seq=1 is exclusive)", cursors["sub-a"])
	}
	if cursors["sub-b"] != 4 {
		t.Fatalf("sub-b cursor=%d want 4 (live from head+1)", cursors["sub-b"])
	}

	// sub-a replays the retained events after seq 1: only seq 3 matches its
	// session filter.
	typ, payload := wsRead(t, c)
	if typ != "event" {
		t.Fatalf("frame %q want replayed sub-a event", typ)
	}
	var replay struct {
		SubscriptionID string `json:"subscription_id"`
		Event          struct {
			Seq       uint64 `json:"seq"`
			SessionID string `json:"session_id"`
		} `json:"event"`
	}
	if err := json.Unmarshal(payload, &replay); err != nil {
		t.Fatalf("event payload: %v", err)
	}
	if replay.SubscriptionID != "sub-a" || replay.Event.Seq != 3 || replay.Event.SessionID != "sess_a" {
		t.Fatalf("replay=%+v want sub-a seq3/sess_a", replay)
	}

	// sub-b starts live from seq 4 and sees only its own appended event.
	if _, err := log.Append(context.Background(), []ports.Event{
		{ID: "b4", SessionID: "sess_b", Type: "turn.output"},
	}); err != nil {
		t.Fatalf("append: %v", err)
	}
	for {
		typ, payload = wsRead(t, c)
		if typ != "event" {
			t.Fatalf("frame %q want live sub-b event", typ)
		}
		var live struct {
			SubscriptionID string `json:"subscription_id"`
			Event          struct {
				Seq       uint64 `json:"seq"`
				SessionID string `json:"session_id"`
			} `json:"event"`
		}
		if err := json.Unmarshal(payload, &live); err != nil {
			t.Fatalf("event payload: %v", err)
		}
		if live.SubscriptionID == "sub-b" {
			if live.Event.Seq != 4 || live.Event.SessionID != "sess_b" {
				t.Fatalf("live=%+v want sub-b seq4/sess_b", live)
			}
			break
		}
	}
}

// TestWSServer_MultiSubscriptionRejectsWholeFrame proves one invalid item
// rejects the entire subscribe frame: no session is announced for the valid
// siblings.
func TestWSServer_MultiSubscriptionRejectsWholeFrame(t *testing.T) {
	p := ports.Principal{
		Kind:          "api_key",
		WorkspaceID:   "ws_1",
		EnvironmentID: "env_1",
		Scopes:        []string{"events:read"},
	}
	srv := NewServer(Deps{
		EventLog:      newA1Log(),
		Authenticator: staticAuth{tokens: map[string]ports.Principal{"tok": p}},
		MaxBacklog:    1000,
	})
	ts := httptest.NewServer(srv.Handler())
	defer ts.Close()

	c, closeWS := wsDial(t, ts.URL, "tok")
	defer closeWS()

	wsSendJSON(t, c, map[string]any{
		"type": "subscribe",
		"id":   "sub-multi",
		"payload": map[string]any{"subscriptions": []map[string]any{
			{"id": "sub-a", "filters": map[string]any{"session_id": "sess_a"}},
			{"id": "sub-debug", "filters": map[string]any{"debug": true}},
		}},
	})

	typ, payload := wsRead(t, c)
	if typ != "error" {
		t.Fatalf("frame %q want error for the invalid sibling", typ)
	}
	var problem struct {
		Code string `json:"code"`
	}
	if err := json.Unmarshal(payload, &problem); err != nil {
		t.Fatalf("error payload: %v", err)
	}
	if problem.Code != "insufficient_scope" {
		t.Fatalf("error code=%q want insufficient_scope", problem.Code)
	}

	// The valid first subscription must not have been announced or started.
	_ = c.conn.SetReadDeadline(time.Now().Add(300 * time.Millisecond))
	if op, extra, err := c.readMessage(); err == nil {
		t.Fatalf("unexpected frame after rejected subscribe: op=%d payload=%s", op, extra)
	}
}
