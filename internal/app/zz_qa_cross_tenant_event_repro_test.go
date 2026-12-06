//go:build qa_repro

package app_test

import (
	"bufio"
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"acpprod/internal/app"
	"acpprod/internal/ports"
)

// TestQA_CrossTenantEventStreamLeak reproduces SEC-01:
// a token bound to ws_b reads events emitted into ws_a through GET /v1/events.
// The endpoint is live-only (From==0 does not replay), so we open the stream
// first and then emit the victim-tenant event.
func TestQA_CrossTenantEventStreamLeak(t *testing.T) {
	root := t.TempDir()
	access, err := app.NewAccess(app.AccessConfig{
		ObjectRoot:    root,
		APIBaseURL:    "http://127.0.0.1",
		Token:         "tok-ws-a",
		WorkspaceID:   "ws_a",
		EnvironmentID: "dev",
		Scopes:        []string{"admin:*"},
		LogWriter:     io.Discard,
		Keys: []app.AccessKey{
			{Token: "tok-ws-b", WorkspaceID: "ws_b", EnvironmentID: "dev", Scopes: []string{"admin:*"}},
		},
	})
	if err != nil {
		t.Fatalf("NewAccess: %v", err)
	}
	rt, err := app.NewRuntime(context.Background(), app.RuntimeConfig{
		DBPath:    filepath.Join(root, "xte.db"),
		AgentKey:  "fake",
		AgentArgv: helperArgv("resume=1"),
	})
	if err != nil {
		t.Fatalf("NewRuntime: %v", err)
	}
	access.AttachRuntime(rt)
	srv := httptest.NewServer(access.Handler())
	t.Cleanup(func() { srv.Close(); rt.Close(); access.Close() })

	ctx := context.Background()
	for _, ws := range []string{"ws_a", "ws_b"} {
		if _, err := rt.DB.ExecContext(ctx,
			`INSERT INTO workspace (id, name, created_at) VALUES (?, ?, ?)`,
			ws, ws, time.Now().UTC().Format(time.RFC3339)); err != nil {
			t.Fatalf("seed workspace %s: %v", ws, err)
		}
	}

	// Open the stream as ws_b first.
	readCtx, cancel := context.WithCancel(ctx)
	defer cancel()
	req, _ := http.NewRequestWithContext(readCtx, http.MethodGet, srv.URL+"/v1/events", nil)
	req.Header.Set("Authorization", "Bearer tok-ws-b")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("GET /v1/events: %v", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("status = %d, want 200", resp.StatusCode)
	}

	// Give the subscription a moment to attach, then emit a ws_a event.
	time.Sleep(200 * time.Millisecond)
	const marker = "WS_A_CONFIDENTIAL_MARKER"
	seqs, err := rt.EventLog.Append(ctx, []ports.Event{{
		WorkspaceID:   "ws_a",
		EnvironmentID: "dev",
		Type:          "session.created",
		OccurredAt:    time.Now().UTC(),
		Data:          map[string]any{"note": marker},
	}})
	if err != nil {
		t.Fatalf("append ws_a event: %v", err)
	}
	t.Logf("appended ws_a event seq=%v", seqs)

	// Read whatever the ws_b stream delivers, bounded by a timeout.
	var body strings.Builder
	done := make(chan struct{})
	go func() {
		sc := bufio.NewScanner(resp.Body)
		sc.Buffer(make([]byte, 0, 64*1024), 1024*1024)
		for sc.Scan() {
			body.WriteString(sc.Text())
			body.WriteString("\n")
		}
		close(done)
	}()
	select {
	case <-done:
	case <-time.After(2 * time.Second):
	}

	got := body.String()
	t.Logf("stream body (%d bytes):\n%s", len(got), got)
	if !strings.Contains(got, marker) {
		t.Fatalf("FALSE NEGATIVE RISK: ws_a event was emitted (seq=%v) but the ws_b stream did not deliver it; "+
			"the repro did not exercise the read path. body=%q", seqs, got)
	}
	t.Fatalf("CROSS-TENANT LEAK CONFIRMED: ws_b token received ws_a event (marker %q). body:\n%s", marker, got)
}
