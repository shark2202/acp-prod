package app_test

import (
	"context"
	"net/http"
	"net/url"
	"path/filepath"
	"testing"
)

// TestSessionListCursorAndFilters covers GET /v1/sessions: rowid pagination
// (no duplicate or skipped rows), agent filter, and the 422 invalid-cursor
// contract.
func TestSessionListCursorAndFilters(t *testing.T) {
	_, rt, srv := startA3Runtime(t, filepath.Join(t.TempDir(), "sessions.db"), helperArgv("resume=1"), nil)
	want := map[string]bool{}
	for i := 0; i < 3; i++ {
		want[createSession(t, srv)] = true
	}

	seen := map[string]bool{}
	cursor := ""
	for page := 0; page < 20; page++ {
		u := srv.URL + "/v1/sessions?limit=1"
		if cursor != "" {
			u += "&after=" + url.QueryEscape(cursor)
		}
		body := callJSON(t, authReq(t, "GET", u, nil), http.StatusOK)
		rows, _ := body["data"].([]any)
		for _, raw := range rows {
			row, _ := raw.(map[string]any)
			id, _ := row["id"].(string)
			if id == "" {
				t.Fatalf("session row missing id: %v", row)
			}
			if seen[id] {
				t.Fatalf("duplicate session %s across pages", id)
			}
			seen[id] = true
		}
		next, _ := body["next_cursor"].(string)
		hasMore, _ := body["has_more"].(bool)
		if !hasMore || next == "" {
			break
		}
		cursor = next
	}
	for id := range want {
		if !seen[id] {
			t.Fatalf("session %s missing from the paged list", id)
		}
	}

	var agentID string
	if err := rt.DB.QueryRowContext(context.Background(),
		`SELECT agent_id FROM agent_session WHERE id = ?`, firstKey(want)).Scan(&agentID); err != nil {
		t.Fatalf("read agent_id: %v", err)
	}
	body := callJSON(t, authReq(t, "GET", srv.URL+"/v1/sessions?agent_id="+url.QueryEscape(agentID)+"&limit=100", nil), http.StatusOK)
	rows, _ := body["data"].([]any)
	if len(rows) < 3 {
		t.Fatalf("agent filter rows=%d want >=3", len(rows))
	}

	bad := callJSON(t, authReq(t, "GET", srv.URL+"/v1/sessions?after=not-a-cursor", nil), http.StatusUnprocessableEntity)
	if bad["code"] != "validation_failed" {
		t.Fatalf("invalid cursor code=%v want validation_failed", bad["code"])
	}
}

func firstKey(m map[string]bool) string {
	for k := range m {
		return k
	}
	return ""
}
