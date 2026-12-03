package app_test

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"acpprod/internal/app"
)

// Two fixed tenants share one runtime. Each token is bound to exactly one
// (workspace, environment), so every request is this tenant or that one.
const (
	tenantAToken = "tenant-a-token"
	tenantBToken = "tenant-b-token"
)

// startTenant builds an Access (two tenant keys) + Runtime over httptest.
func startTenant(t *testing.T, argv ...string) (*app.Runtime, *httptest.Server) {
	t.Helper()
	access, err := app.NewAccess(app.AccessConfig{
		ObjectRoot:    t.TempDir(),
		APIBaseURL:    "http://127.0.0.1",
		Token:         tenantAToken,
		WorkspaceID:   "wsA",
		EnvironmentID: "envA",
		Scopes:        []string{"admin:*"},
		LogWriter:     io.Discard,
		Keys: []app.AccessKey{{
			Token:         tenantBToken,
			WorkspaceID:   "wsB",
			EnvironmentID: "envB",
			Scopes:        []string{"admin:*"},
		}},
	})
	if err != nil {
		t.Fatalf("NewAccess: %v", err)
	}
	rt, err := app.NewRuntime(context.Background(), app.RuntimeConfig{
		DBPath:    filepath.Join(t.TempDir(), "tenant.db"),
		AgentKey:  "fake",
		AgentArgv: helperArgv(argv...),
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

// tokReq builds a request authenticated as a specific tenant token.
func tokReq(t *testing.T, token, method, url string, body any) *http.Request {
	t.Helper()
	var rdr io.Reader
	if body != nil {
		raw, err := json.Marshal(body)
		if err != nil {
			t.Fatalf("marshal: %v", err)
		}
		rdr = bytes.NewReader(raw)
	}
	req, err := http.NewRequest(method, url, rdr)
	if err != nil {
		t.Fatalf("request: %v", err)
	}
	req.Header.Set("Authorization", "Bearer "+token)
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	return req
}

// do runs a request and asserts the exact status, returning the JSON body.
func do(t *testing.T, req *http.Request, want int) map[string]any {
	t.Helper()
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("%s %s: %v", req.Method, req.URL, err)
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(resp.Body)
	if resp.StatusCode != want {
		t.Fatalf("%s %s status=%d want %d body=%s", req.Method, req.URL.Path, resp.StatusCode, want, raw)
	}
	var out map[string]any
	if len(raw) > 0 {
		_ = json.Unmarshal(raw, &out)
	}
	return out
}

func newSession(t *testing.T, token, base string) string {
	t.Helper()
	out := do(t, tokReq(t, token, "POST", base+"/v1/sessions", map[string]any{"agent": "fake"}), http.StatusCreated)
	sid, _ := out["session_id"].(string)
	if sid == "" {
		t.Fatalf("no session_id in %v", out)
	}
	return sid
}

func listLen(t *testing.T, m map[string]any, key string) int {
	t.Helper()
	items, _ := m[key].([]any)
	return len(items)
}

// TestTenantIsolation is the D1 matrix: for every resource, a different
// (workspace, environment) sees another tenant's id as 404 (read/list/write) and
// lists only its own rows. No subtest may skip.
func TestTenantIsolation(t *testing.T) {
	t.Run("Sessions", func(t *testing.T) {
		_, srv := startTenant(t)
		a := newSession(t, tenantAToken, srv.URL)
		b := newSession(t, tenantBToken, srv.URL)
		if a == b {
			t.Fatalf("distinct tenants got the same session id %q", a)
		}
		// Same-tenant reads work.
		do(t, tokReq(t, tenantAToken, "GET", srv.URL+"/v1/sessions/"+a+"/snapshot", nil), http.StatusOK)
		do(t, tokReq(t, tenantBToken, "GET", srv.URL+"/v1/sessions/"+b+"/snapshot", nil), http.StatusOK)
		// Cross-tenant reads and control verbs are 404, never leak existence.
		do(t, tokReq(t, tenantBToken, "GET", srv.URL+"/v1/sessions/"+a+"/snapshot", nil), http.StatusNotFound)
		do(t, tokReq(t, tenantAToken, "GET", srv.URL+"/v1/sessions/"+b+"/snapshot", nil), http.StatusNotFound)
		do(t, tokReq(t, tenantBToken, "GET", srv.URL+"/v1/sessions/"+a+"/supervision", nil), http.StatusNotFound)
		do(t, tokReq(t, tenantBToken, "PUT", srv.URL+"/v1/sessions/"+a+"/supervision",
			map[string]any{"enabled": true}), http.StatusNotFound)
		do(t, tokReq(t, tenantBToken, "POST", srv.URL+"/v1/sessions/"+a+"/park",
			map[string]any{"wait_reason": "ask_user"}), http.StatusNotFound)
		do(t, tokReq(t, tenantBToken, "POST", srv.URL+"/v1/sessions/"+a+"/complete",
			map[string]any{"summary": "x"}), http.StatusNotFound)
	})

	t.Run("Turns", func(t *testing.T) {
		rt, srv := startTenant(t)
		a := newSession(t, tenantAToken, srv.URL)
		// A different tenant may not inject work into A's session.
		do(t, tokReq(t, tenantBToken, "POST", srv.URL+"/v1/sessions/"+a+"/turns",
			map[string]any{"text": "evil"}), http.StatusNotFound)
		// Nothing was enqueued for A.
		if n := countEvents(t, rt, a, "turn.queued"); n != 0 {
			t.Fatalf("cross-tenant turn was enqueued: turn.queued=%d", n)
		}
		// The owner still can.
		do(t, tokReq(t, tenantAToken, "POST", srv.URL+"/v1/sessions/"+a+"/turns",
			map[string]any{"text": "ok"}), http.StatusAccepted)
	})

	t.Run("TurnsCancel", func(t *testing.T) {
		rt, srv := startTenant(t, "delay=1500ms")
		a := newSession(t, tenantAToken, srv.URL)
		out := do(t, tokReq(t, tenantAToken, "POST", srv.URL+"/v1/sessions/"+a+"/turns",
			map[string]any{"text": "long"}), http.StatusAccepted)
		tid, _ := out["turn_id"].(string)
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		waitActive(t, ctx, rt, a, tid)
		// A foreign tenant cannot cancel the running turn.
		do(t, tokReq(t, tenantBToken, "POST", srv.URL+"/v1/turns/"+tid+"/cancel", nil), http.StatusNotFound)
		// The owner can.
		do(t, tokReq(t, tenantAToken, "POST", srv.URL+"/v1/turns/"+tid+"/cancel", nil), http.StatusOK)
	})

	t.Run("Triggers", func(t *testing.T) {
		_, srv := startTenant(t)
		a := newSession(t, tenantAToken, srv.URL)
		tr := do(t, tokReq(t, tenantAToken, "POST", srv.URL+"/v1/triggers",
			map[string]any{"name": "tA", "type": "manual",
				"target": map[string]any{"kind": "session", "session": a}}), http.StatusCreated)
		id, _ := tr["id"].(string)
		if id == "" {
			t.Fatalf("no trigger id in %v", tr)
		}
		do(t, tokReq(t, tenantBToken, "GET", srv.URL+"/v1/triggers/"+id, nil), http.StatusNotFound)
		do(t, tokReq(t, tenantBToken, "PATCH", srv.URL+"/v1/triggers/"+id,
			map[string]any{"name": "x"}), http.StatusNotFound)
		do(t, tokReq(t, tenantBToken, "DELETE", srv.URL+"/v1/triggers/"+id, nil), http.StatusNotFound)
		if n := listLen(t, do(t, tokReq(t, tenantBToken, "GET", srv.URL+"/v1/triggers", nil), http.StatusOK), "triggers"); n != 0 {
			t.Fatalf("tenant B sees %d of A's triggers", n)
		}
		if n := listLen(t, do(t, tokReq(t, tenantAToken, "GET", srv.URL+"/v1/triggers", nil), http.StatusOK), "triggers"); n != 1 {
			t.Fatalf("tenant A triggers=%d want 1", n)
		}
		// B's own trigger is invisible to A.
		b := newSession(t, tenantBToken, srv.URL)
		do(t, tokReq(t, tenantBToken, "POST", srv.URL+"/v1/triggers",
			map[string]any{"name": "tB", "type": "manual",
				"target": map[string]any{"kind": "session", "session": b}}), http.StatusCreated)
		if n := listLen(t, do(t, tokReq(t, tenantAToken, "GET", srv.URL+"/v1/triggers", nil), http.StatusOK), "triggers"); n != 1 {
			t.Fatalf("tenant A now sees %d triggers, expected only its own 1", n)
		}
	})

	t.Run("Webhooks", func(t *testing.T) {
		_, srv := startTenant(t)
		ep := do(t, tokReq(t, tenantAToken, "POST", srv.URL+"/v1/webhooks",
			map[string]any{"name": "eA", "secret": "s1"}), http.StatusCreated)
		id, _ := ep["id"].(string)
		if id == "" {
			t.Fatalf("no webhook id in %v", ep)
		}
		do(t, tokReq(t, tenantBToken, "GET", srv.URL+"/v1/webhooks/"+id, nil), http.StatusNotFound)
		do(t, tokReq(t, tenantBToken, "PATCH", srv.URL+"/v1/webhooks/"+id,
			map[string]any{"name": "x"}), http.StatusNotFound)
		do(t, tokReq(t, tenantBToken, "DELETE", srv.URL+"/v1/webhooks/"+id, nil), http.StatusNotFound)
		if n := listLen(t, do(t, tokReq(t, tenantBToken, "GET", srv.URL+"/v1/webhooks", nil), http.StatusOK), "webhooks"); n != 0 {
			t.Fatalf("tenant B sees %d of A's webhooks", n)
		}
		if n := listLen(t, do(t, tokReq(t, tenantAToken, "GET", srv.URL+"/v1/webhooks", nil), http.StatusOK), "webhooks"); n != 1 {
			t.Fatalf("tenant A webhooks=%d want 1", n)
		}
	})

	t.Run("Senders", func(t *testing.T) {
		_, srv := startTenant(t)
		snd := do(t, tokReq(t, tenantAToken, "POST", srv.URL+"/v1/senders",
			map[string]any{"key": "mailA", "type": "email", "spec": map[string]any{"from_email": "bot@acme.test"}}), http.StatusCreated)
		id, _ := snd["id"].(string)
		if id == "" {
			t.Fatalf("no sender id in %v", snd)
		}
		do(t, tokReq(t, tenantBToken, "GET", srv.URL+"/v1/senders/"+id, nil), http.StatusNotFound)
		do(t, tokReq(t, tenantBToken, "DELETE", srv.URL+"/v1/senders/"+id, nil), http.StatusNotFound)
		if n := listLen(t, do(t, tokReq(t, tenantBToken, "GET", srv.URL+"/v1/senders", nil), http.StatusOK), "senders"); n != 0 {
			t.Fatalf("tenant B sees %d of A's senders", n)
		}
		if n := listLen(t, do(t, tokReq(t, tenantAToken, "GET", srv.URL+"/v1/senders", nil), http.StatusOK), "senders"); n != 1 {
			t.Fatalf("tenant A senders=%d want 1", n)
		}
	})

	t.Run("Messages", func(t *testing.T) {
		_, srv := startTenant(t)
		snd := do(t, tokReq(t, tenantAToken, "POST", srv.URL+"/v1/senders",
			map[string]any{"key": "mail", "type": "email", "spec": map[string]any{"from_email": "bot@acme.test"}}), http.StatusCreated)
		senderID, _ := snd["id"].(string)
		if senderID == "" {
			t.Fatalf("no sender id in %v", snd)
		}
		acc := do(t, tokReq(t, tenantAToken, "POST", srv.URL+"/v1/senders/"+senderID+"/messages",
			map[string]any{"to": []string{"human@acme.test"}, "subject": "s", "body": "b"}), http.StatusAccepted)
		msgID, _ := acc["message_id"].(string)
		if msgID == "" {
			t.Fatalf("no message_id in %v", acc)
		}
		// A foreign tenant cannot replay A's message: 404, never 403.
		do(t, tokReq(t, tenantBToken, "POST", srv.URL+"/v1/messages/"+msgID+"/replay", nil), http.StatusNotFound)
		// The owner can, and the response links the new message to the original.
		out := do(t, tokReq(t, tenantAToken, "POST", srv.URL+"/v1/messages/"+msgID+"/replay", nil), http.StatusAccepted)
		if out["message_id"] == msgID || out["replayed_from"] != msgID || out["status"] != "accepted" {
			t.Fatalf("replay=%v original=%s", out, msgID)
		}
	})

	t.Run("Channels", func(t *testing.T) {
		_, srv := startTenant(t)
		ch := do(t, tokReq(t, tenantAToken, "POST", srv.URL+"/v1/channels",
			map[string]any{"key": "chA", "kind": "builtin", "name": "chA"}), http.StatusCreated)
		id, _ := ch["id"].(string)
		if id == "" {
			t.Fatalf("no channel id in %v", ch)
		}
		do(t, tokReq(t, tenantBToken, "GET", srv.URL+"/v1/channels/"+id, nil), http.StatusNotFound)
		do(t, tokReq(t, tenantBToken, "DELETE", srv.URL+"/v1/channels/"+id, nil), http.StatusNotFound)
		if n := listLen(t, do(t, tokReq(t, tenantBToken, "GET", srv.URL+"/v1/channels", nil), http.StatusOK), "channels"); n != 0 {
			t.Fatalf("tenant B sees %d of A's channels", n)
		}
		if n := listLen(t, do(t, tokReq(t, tenantAToken, "GET", srv.URL+"/v1/channels", nil), http.StatusOK), "channels"); n != 1 {
			t.Fatalf("tenant A channels=%d want 1", n)
		}
	})

	t.Run("Escalations", func(t *testing.T) {
		rt, srv := startTenant(t)
		a := newSession(t, tenantAToken, srv.URL)
		do(t, tokReq(t, tenantAToken, "PUT", srv.URL+"/v1/sessions/"+a+"/supervision", map[string]any{
			"enabled": true, "classify_after_seconds": 0, "max_nudges": 5, "escalate_on_hard_blocker": true,
		}), http.StatusOK)
		do(t, tokReq(t, tenantAToken, "POST", srv.URL+"/v1/sessions/"+a+"/park",
			map[string]any{"wait_reason": "ask_user"}), http.StatusOK)
		if _, err := rt.Sentinel.Tick(context.Background(), time.Now().UTC()); err != nil {
			t.Fatalf("sentinel tick: %v", err)
		}
		aEsc := do(t, tokReq(t, tenantAToken, "GET", srv.URL+"/v1/escalations", nil), http.StatusOK)
		if n := listLen(t, aEsc, "data"); n != 1 {
			t.Fatalf("tenant A escalations=%d want 1", n)
		}
		if n := listLen(t, do(t, tokReq(t, tenantBToken, "GET", srv.URL+"/v1/escalations", nil), http.StatusOK), "data"); n != 0 {
			t.Fatalf("tenant B sees %d of A's escalations", n)
		}
		id := aEsc["data"].([]any)[0].(map[string]any)["id"].(string)
		do(t, tokReq(t, tenantBToken, "POST", srv.URL+"/v1/escalations/"+id+"/reply",
			map[string]any{"text": "x"}), http.StatusNotFound)
	})

	t.Run("Approvals", func(t *testing.T) {
		_, srv := startTenant(t)
		a := newSession(t, tenantAToken, srv.URL)
		apr := do(t, tokReq(t, tenantAToken, "POST", srv.URL+"/v1/approvals",
			map[string]any{"session_id": a, "kind": "permission"}), http.StatusCreated)
		id, _ := apr["id"].(string)
		if id == "" {
			t.Fatalf("no approval id in %v", apr)
		}
		if n := listLen(t, do(t, tokReq(t, tenantAToken, "GET", srv.URL+"/v1/approvals", nil), http.StatusOK), "data"); n != 1 {
			t.Fatalf("tenant A approvals=%d want 1", n)
		}
		if n := listLen(t, do(t, tokReq(t, tenantBToken, "GET", srv.URL+"/v1/approvals", nil), http.StatusOK), "data"); n != 0 {
			t.Fatalf("tenant B sees %d of A's approvals", n)
		}
		do(t, tokReq(t, tenantBToken, "POST", srv.URL+"/v1/approvals/"+id+"/decide",
			map[string]any{"decision": "approve"}), http.StatusNotFound)
	})

	t.Run("Audit", func(t *testing.T) {
		_, srv := startTenant(t)
		// Tenant A performs two audited writes: create a session, then a turn.
		a := newSession(t, tenantAToken, srv.URL)
		do(t, tokReq(t, tenantAToken, "POST", srv.URL+"/v1/sessions/"+a+"/turns",
			map[string]any{"text": "x"}), http.StatusAccepted)
		aCount := pollAudit(t, tenantAToken, srv.URL, 2)
		// Audit rows carry the actor and action, not just a count.
		aRows := do(t, tokReq(t, tenantAToken, "GET", srv.URL+"/v1/audit", nil), http.StatusOK)["data"].([]any)
		sawSessionCreate := false
		for _, r := range aRows {
			m := r.(map[string]any)
			actor, _ := m["actor"].(string)
			action, _ := m["action"].(string)
			if !strings.HasPrefix(actor, "api_key:") || action == "" {
				t.Fatalf("audit row missing actor/action: %v", m)
			}
			if strings.Contains(action, "post /v1/sessions") {
				sawSessionCreate = true
			}
		}
		if !sawSessionCreate {
			t.Fatalf("audit rows do not record the session create: %v", aRows)
		}
		// Tenant B, having written nothing, sees an empty audit log.
		if n := listLen(t, do(t, tokReq(t, tenantBToken, "GET", srv.URL+"/v1/audit", nil), http.StatusOK), "data"); n != 0 {
			t.Fatalf("tenant B sees %d of A's audit rows", n)
		}
		// B's own write is audited under B and never appears in A's log.
		newSession(t, tenantBToken, srv.URL)
		if n := pollAudit(t, tenantBToken, srv.URL, 1); n < 1 {
			t.Fatalf("tenant B audit rows=%d want >=1", n)
		}
		if n := listLen(t, do(t, tokReq(t, tenantAToken, "GET", srv.URL+"/v1/audit", nil), http.StatusOK), "data"); n != aCount {
			t.Fatalf("tenant A audit grew to %d after B's write (want %d)", n, aCount)
		}
	})

	t.Run("Usage", func(t *testing.T) {
		_, srv := startTenant(t)
		a := newSession(t, tenantAToken, srv.URL)
		do(t, tokReq(t, tenantAToken, "POST", srv.URL+"/v1/sessions/"+a+"/turns",
			map[string]any{"text": "x"}), http.StatusAccepted)
		// A completed turn folds into a durable usage_record bucket.
		if n := pollUsage(t, tenantAToken, srv.URL, 1); n < 1 {
			t.Fatalf("tenant A usage rows=%d want >=1", n)
		}
		// B ran no turns, so B's usage report is empty (no cross-tenant leak).
		if n := listLen(t, do(t, tokReq(t, tenantBToken, "GET", srv.URL+"/v1/usage", nil), http.StatusOK), "data"); n != 0 {
			t.Fatalf("tenant B sees %d of A's usage rows", n)
		}
	})
}

// pollAudit polls the audit list until it has at least want rows (the append is
// asynchronous relative to the client returning) and returns the count.
func pollAudit(t *testing.T, token, base string, want int) int {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for {
		n := listLen(t, do(t, tokReq(t, token, "GET", base+"/v1/audit", nil), http.StatusOK), "data")
		if n >= want || time.Now().After(deadline) {
			return n
		}
		time.Sleep(20 * time.Millisecond)
	}
}

// pollUsage polls the usage report until it has at least want rows.
func pollUsage(t *testing.T, token, base string, want int) int {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for {
		n := listLen(t, do(t, tokReq(t, token, "GET", base+"/v1/usage", nil), http.StatusOK), "data")
		if n >= want || time.Now().After(deadline) {
			return n
		}
		time.Sleep(20 * time.Millisecond)
	}
}
