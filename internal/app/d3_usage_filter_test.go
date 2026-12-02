package app_test

import (
	"context"
	"net/http"
	"path/filepath"
	"testing"
	"time"
)

// TestD3_UsageSessionAndAgentFilters covers the filters the CLI relies on:
// session_id scopes to one session; agent_id joins agent_session, including
// when grouping by day (not by agent).
func TestD3_UsageSessionAndAgentFilters(t *testing.T) {
	_, rt, srv := startA3Runtime(t, filepath.Join(t.TempDir(), "usage-filter.db"), helperArgv("resume=1"), nil)
	a := createSession(t, srv)
	b := createSession(t, srv)

	ctx := context.Background()
	var ws, env string
	if err := rt.DB.QueryRowContext(ctx,
		`SELECT workspace_id, environment_id FROM agent_session WHERE id = ?`, a).Scan(&ws, &env); err != nil {
		t.Fatalf("scope: %v", err)
	}
	var agentA string
	if err := rt.DB.QueryRowContext(ctx,
		`SELECT agent_id FROM agent_session WHERE id = ?`, a).Scan(&agentA); err != nil {
		t.Fatalf("agent: %v", err)
	}
	otherID := "ag_other"
	now := time.Now().UTC().Format(time.RFC3339)
	if _, err := rt.DB.ExecContext(ctx, `
		INSERT INTO agent (id, key, workspace_id, environment_id, name, adapter, argv,
		                   access_mode, status, created_at, updated_at)
		VALUES (?, 'other-agent', ?, ?, 'other', 'fakeagent', '[]', 'managed', 'available', ?, ?)`,
		otherID, ws, env, now, now); err != nil {
		t.Fatalf("insert agent: %v", err)
	}
	if _, err := rt.DB.ExecContext(ctx,
		`UPDATE agent_session SET agent_id = ? WHERE id = ?`, otherID, b); err != nil {
		t.Fatalf("update agent: %v", err)
	}

	day := time.Now().UTC().Format("2006-01-02")
	insert := func(id string, turns int) {
		if _, err := rt.DB.ExecContext(ctx, `
			INSERT INTO usage_record
			  (id, workspace_id, environment_id, session_id, day, turns,
			   input_tokens, output_tokens, active_minutes, cost_usd,
			   emails, webhooks, channel_messages)
			VALUES (?, ?, ?, ?, ?, ?, 0, 0, 0, 0, 0, 0, 0)`,
			"usg_"+id, ws, env, id, day, turns); err != nil {
			t.Fatalf("insert usage %s: %v", id, err)
		}
	}
	insert(a, 2)
	insert(b, 3)

	usage := func(query string) []map[string]any {
		t.Helper()
		body := callJSON(t, authReq(t, "GET", srv.URL+"/v1/usage?"+query, nil), http.StatusOK)
		rows, _ := body["data"].([]any)
		out := make([]map[string]any, 0, len(rows))
		for _, raw := range rows {
			if m, ok := raw.(map[string]any); ok {
				out = append(out, m)
			}
		}
		return out
	}

	rows := usage("group_by=session&session_id=" + a)
	if len(rows) != 1 || rows[0]["key"] != a || int64Of(rows[0]["turns"]) != 2 {
		t.Fatalf("session filter rows=%v", rows)
	}
	rows = usage("group_by=day&agent_id=" + agentA)
	if len(rows) != 1 || int64Of(rows[0]["turns"]) != 2 {
		t.Fatalf("agent filter (day) rows=%v", rows)
	}
	rows = usage("group_by=agent&agent_id=" + otherID)
	if len(rows) != 1 || rows[0]["key"] != otherID || int64Of(rows[0]["turns"]) != 3 {
		t.Fatalf("agent filter (agent) rows=%v", rows)
	}
	if rows := usage("group_by=session&session_id=sess_missing"); len(rows) != 0 {
		t.Fatalf("unknown session rows=%v", rows)
	}
}
