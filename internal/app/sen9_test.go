package app_test

import (
	"context"
	"net/http"
	"path/filepath"
	"testing"
	"time"

	"acpprod/internal/supervisor"
)

// SEN9 end to end: a supervised session whose policy tightens response_timeout
// to a 1s first-token bound is cancelled by the real supervisor, parked as
// waiting/error through the durable mirror, and then escalated as a blocker by
// the ordinary Sentinel tick. The fake agent delays its first content update,
// so the detection is driven by a real session/prompt round trip.
func TestAppResponseTimeoutEscalates_SEN9(t *testing.T) {
	_, rt, srv := startRuntimeFull(t, filepath.Join(t.TempDir(), "sen9.db"),
		helperArgv("resume=1", "first-token-delay=1500ms"),
		supervisor.Options{CancelGrace: 100 * time.Millisecond}, "")
	sid := createSupervisedSessionHTTP(t, srv)
	putPolicy(t, srv, sid, map[string]any{
		"enabled": true, "classify_after_seconds": 0, "max_nudges": 5, "escalate_on_hard_blocker": true,
		"response_timeout": map[string]any{
			"enabled":              true,
			"first_token_seconds":  1,
			"turn_timeout_seconds": 5,
		},
	})
	// The policy is readable through the admin API with the detector object.
	policy := callJSON(t, authReq(t, "GET", srv.URL+"/v1/sessions/"+sid+"/supervision", nil), http.StatusOK)
	rtPolicy, _ := policy["response_timeout"].(map[string]any)
	if rtPolicy["enabled"] != true || rtPolicy["first_token_seconds"] != float64(1) {
		t.Fatalf("stored response_timeout=%v", rtPolicy)
	}

	callJSON(t, authReq(t, "POST", srv.URL+"/v1/sessions/"+sid+"/turns",
		map[string]any{"text": "slow first token"}), http.StatusAccepted)

	// The supervisor cancels the turn and parks the supervised session; the park
	// is mirrored to agent_session, which is exactly what the Sentinel polls.
	waitAgentSessionStatus(t, rt, sid, "waiting", "error")

	var detected int
	if err := rt.DB.QueryRowContext(context.Background(),
		`SELECT COUNT(*) FROM event WHERE session_id = ? AND type = 'anomaly.detected'
		   AND data LIKE '%"kind":"response_timeout"%' AND data LIKE '%"dimension":"first_token"%'`,
		sid).Scan(&detected); err != nil {
		t.Fatalf("count anomaly events: %v", err)
	}
	if detected != 1 {
		t.Fatalf("first_token anomalies=%d want 1", detected)
	}
	var failed int
	if err := rt.DB.QueryRowContext(context.Background(),
		`SELECT COUNT(*) FROM event WHERE session_id = ? AND type = 'turn.failed'
		   AND data LIKE '%first_token_timeout%'`, sid).Scan(&failed); err != nil {
		t.Fatalf("count turn.failed events: %v", err)
	}
	if failed != 1 {
		t.Fatalf("turn.failed(first_token_timeout) events=%d want 1", failed)
	}

	if _, err := rt.Sentinel.Tick(context.Background(), time.Now().UTC()); err != nil {
		t.Fatalf("tick: %v", err)
	}
	escs := listEscalations(t, srv)
	if len(escs) != 1 || escs[0]["kind"] != "blocker" || escs[0]["session_id"] != sid {
		t.Fatalf("escalations=%v want one blocker for %s", escs, sid)
	}
}
