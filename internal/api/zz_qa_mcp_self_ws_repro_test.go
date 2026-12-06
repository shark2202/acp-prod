//go:build qa_repro

package api

import (
	"context"
	"encoding/json"
	"net/http/httptest"
	"testing"

	"acpprod/internal/ports"
)

// TestQA_MCPSelfTokenReadsOtherSessionWS reproduces SEC-02:
// an mcp:self-scoped token bound to sess_self subscribes to sess_victim over
// the WebSocket channel and receives the victim's events. SSE enforces
// mcpSelfScoped; WS does not.
func TestQA_MCPSelfTokenReadsOtherSessionWS(t *testing.T) {
	log := newA1Log()
	srv := NewServer(Deps{
		EventLog: log,
		Authenticator: staticAuth{tokens: map[string]ports.Principal{
			"tok-self": {
				Kind:          "mcp_token",
				WorkspaceID:   "ws_1",
				EnvironmentID: "env_1",
				SessionID:     "sess_self",
				Scopes:        []string{ports.MCPPresetSelf},
			},
		}},
		MaxBacklog: 0,
	})
	ts := httptest.NewServer(srv.Handler())
	defer ts.Close()

	c, closeWS := wsDial(t, ts.URL, "tok-self")
	defer closeWS()

	wsSendJSON(t, c, map[string]any{"type": "hello", "payload": map[string]any{}})
	if typ, _ := wsRead(t, c); typ != "welcome" {
		t.Fatalf("expected welcome, got %q", typ)
	}

	// Subscribe to a session that is NOT ours.
	wsSendJSON(t, c, map[string]any{
		"type": "subscribe",
		"id":   "sub-1",
		"payload": map[string]any{"subscriptions": []map[string]any{
			{"id": "sub-victim", "filters": map[string]any{"session_id": "sess_victim"}},
		}},
	})

	typ, payload := wsRead(t, c)
	t.Logf("subscribe reply: type=%q payload=%s", typ, payload)
	if typ == "error" {
		t.Logf("SEC-02 NOT REPRODUCED: server rejected cross-session subscribe: %s", payload)
		return
	}

	// Emit a victim-session event; a correctly scoped server must not deliver it.
	const marker = "VICTIM_SESSION_SECRET"
	if _, err := log.Append(context.Background(), []ports.Event{{
		ID:            "evt-victim",
		WorkspaceID:   "ws_1",
		EnvironmentID: "env_1",
		SessionID:     "sess_victim",
		Type:          "turn.output",
		Data:          map[string]any{"note": marker},
	}}); err != nil {
		t.Fatalf("append: %v", err)
	}

	typ2, payload2 := wsRead(t, c)
	t.Logf("event frame: type=%q payload=%s", typ2, payload2)
	var ep struct {
		Event struct {
			SessionID string         `json:"session_id"`
			Data      map[string]any `json:"data"`
		} `json:"event"`
	}
	_ = json.Unmarshal(payload2, &ep)
	if ep.Event.SessionID == "sess_victim" {
		t.Fatalf("SEC-02 CONFIRMED: mcp:self token bound to sess_self received sess_victim event. payload=%s", payload2)
	}
	t.Logf("no cross-session delivery observed")
}
