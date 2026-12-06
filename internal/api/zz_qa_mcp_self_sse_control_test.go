//go:build qa_repro

package api

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"acpprod/internal/ports"
)

// TestQA_MCPSelfTokenOtherSessionSSEControl is the POSITIVE control for SEC-02:
// the same mcp:self principal that WS lets through must be rejected by SSE.
// This proves the two channels disagree, which is the actual defect.
func TestQA_MCPSelfTokenOtherSessionSSEControl(t *testing.T) {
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

	req, _ := http.NewRequest(http.MethodGet, ts.URL+"/v1/events?session_id=sess_victim", nil)
	req.Header.Set("Authorization", "Bearer tok-self")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("GET: %v", err)
	}
	defer resp.Body.Close()
	t.Logf("SSE status for cross-session mcp:self subscribe = %d", resp.StatusCode)
	if resp.StatusCode != http.StatusNotFound {
		t.Fatalf("SSE control failed: want 404 (not found) for cross-session mcp:self, got %d", resp.StatusCode)
	}
	t.Logf("CONTROL OK: SSE rejects cross-session mcp:self with 404 while WS delivers it -> channels disagree")
}
