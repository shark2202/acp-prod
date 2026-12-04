package resource

import (
	"context"
	"errors"
	"testing"
	"time"

	"acpprod/internal/ports"
)

// quotaFixedNow pins the daily boundary so the retry_after assertion is exact.
var quotaFixedNow = time.Date(2026, 12, 4, 12, 0, 0, 0, time.UTC)

func newQuotaFixture(t *testing.T, limits ports.QuotaLimits) *QuotaStore {
	t.Helper()
	db := openMigrated(t)
	q := NewQuota(db, limits)
	q.now = func() time.Time { return quotaFixedNow }
	return q
}

// insertSession creates one open session row for a workspace. agent(id) is a
// FK target, so a stable agent row is upserted first.
func insertQuotaSession(t *testing.T, q *QuotaStore, ws, env, id, status string) {
	t.Helper()
	agentID := "agt_" + ws + "_" + env
	now := quotaFixedNow.Format(time.RFC3339)
	if _, err := q.db.ExecContext(context.Background(), `
		INSERT INTO agent (id, key, workspace_id, environment_id, name, adapter, argv, created_at, updated_at)
		VALUES (?, 'a', ?, ?, 'a', 'fake', '[]', ?, ?)
		ON CONFLICT(id) DO NOTHING`, agentID, ws, env, now, now); err != nil {
		t.Fatalf("insert agent: %v", err)
	}
	if _, err := q.db.ExecContext(context.Background(), `
		INSERT INTO agent_session (id, key, workspace_id, environment_id, agent_id, status, created_at, updated_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?)`,
		id, id, ws, env, agentID, status, now, now); err != nil {
		t.Fatalf("insert session %s: %v", id, err)
	}
}

func insertQuotaTurn(t *testing.T, q *QuotaStore, ws, env, sessionID, id string, queuedAt time.Time) {
	t.Helper()
	if _, err := q.db.ExecContext(context.Background(), `
		INSERT INTO turn (id, session_id, workspace_id, environment_id, source, trace_id, queued_at)
		VALUES (?, ?, ?, ?, 'api', ?, ?)`,
		id, sessionID, ws, env, "tr_"+id, queuedAt.Format(time.RFC3339)); err != nil {
		t.Fatalf("insert turn %s: %v", id, err)
	}
}

// FR-OPS3: the session limit admits while under, rejects exactly at the limit,
// ignores terminal rows, and is per workspace.
func TestQuotaSessionsUnderAtOverAndIsolated(t *testing.T) {
	q := newQuotaFixture(t, ports.QuotaLimits{MaxSessions: 2})
	ctx := context.Background()
	envA := ports.EnvScope{WorkspaceID: "ws_a", EnvironmentID: "env"}
	envB := ports.EnvScope{WorkspaceID: "ws_b", EnvironmentID: "env"}

	if d, err := q.Check(ctx, envA, ports.QuotaSessions); err != nil || !d.Allowed || d.Remaining != 1 {
		t.Fatalf("empty workspace check=%+v err=%v want allowed remaining=1", d, err)
	}
	insertQuotaSession(t, q, "ws_a", "env", "s1", "idle")
	if d, err := q.Check(ctx, envA, ports.QuotaSessions); err != nil || !d.Allowed || d.Remaining != 0 {
		t.Fatalf("used=1 limit=2 check=%+v err=%v want allowed remaining=0", d, err)
	}
	insertQuotaSession(t, q, "ws_a", "env", "s2", "idle")
	d, err := q.Check(ctx, envA, ports.QuotaSessions)
	if err != nil || d.Allowed || d.RetryAfter <= 0 {
		t.Fatalf("used=2 limit=2 check=%+v err=%v want denied with positive retry", d, err)
	}
	// Over the limit stays denied.
	insertQuotaSession(t, q, "ws_a", "env", "s3", "idle")
	if d, err := q.Check(ctx, envA, ports.QuotaSessions); err != nil || d.Allowed {
		t.Fatalf("used=3 limit=2 check=%+v err=%v want denied", d, err)
	}
	// A different workspace has its own budget.
	if d, err := q.Check(ctx, envB, ports.QuotaSessions); err != nil || !d.Allowed {
		t.Fatalf("other workspace check=%+v err=%v want allowed", d, err)
	}
	// Terminal sessions free capacity; a suspended (open) session still counts.
	if _, err := q.db.ExecContext(ctx, `UPDATE agent_session SET status='closed' WHERE id IN ('s1','s2','s3')`); err != nil {
		t.Fatalf("close sessions: %v", err)
	}
	if d, err := q.Check(ctx, envA, ports.QuotaSessions); err != nil || !d.Allowed {
		t.Fatalf("after closing all check=%+v err=%v want allowed", d, err)
	}
	if _, err := q.db.ExecContext(ctx, `UPDATE agent_session SET status='suspended', closed_at=NULL WHERE id='s1'`); err != nil {
		t.Fatalf("suspend s1: %v", err)
	}
	if _, err := q.db.ExecContext(ctx, `UPDATE agent_session SET status='idle', closed_at=NULL WHERE id='s2'`); err != nil {
		t.Fatalf("reopen s2: %v", err)
	}
	if d, _ := q.Check(ctx, envA, ports.QuotaSessions); d.Allowed {
		t.Fatalf("suspended session should count as open: %+v", d)
	}
}

// FR-OPS3: the daily turn quota counts only the current UTC day, denies at the
// limit with retry_after pointed at the next UTC midnight, and is isolated.
func TestQuotaDailyTurnsUnderAtOverIsolated(t *testing.T) {
	q := newQuotaFixture(t, ports.QuotaLimits{DailyTurns: 2})
	ctx := context.Background()
	envA := ports.EnvScope{WorkspaceID: "ws_a", EnvironmentID: "env"}
	envB := ports.EnvScope{WorkspaceID: "ws_b", EnvironmentID: "env"}
	insertQuotaSession(t, q, "ws_a", "env", "s1", "idle")
	insertQuotaSession(t, q, "ws_b", "env", "s2", "idle")

	// Yesterday's rows do not consume today's budget.
	insertQuotaTurn(t, q, "ws_a", "env", "s1", "y1", quotaFixedNow.AddDate(0, 0, -1))
	if d, err := q.Check(ctx, envA, ports.QuotaDailyTurns); err != nil || !d.Allowed || d.Remaining != 1 {
		t.Fatalf("yesterday-only check=%+v err=%v want allowed remaining=1", d, err)
	}
	insertQuotaTurn(t, q, "ws_a", "env", "s1", "t1", quotaFixedNow.Add(-time.Hour))
	if d, err := q.Check(ctx, envA, ports.QuotaDailyTurns); err != nil || !d.Allowed || d.Remaining != 0 {
		t.Fatalf("used=1 limit=2 check=%+v err=%v want allowed remaining=0", d, err)
	}
	insertQuotaTurn(t, q, "ws_a", "env", "s1", "t2", quotaFixedNow.Add(-time.Minute))
	d, err := q.Check(ctx, envA, ports.QuotaDailyTurns)
	if err != nil || d.Allowed {
		t.Fatalf("used=2 limit=2 check=%+v err=%v want denied", d, err)
	}
	if want := 12 * time.Hour; d.RetryAfter != want {
		t.Fatalf("retry_after=%v want %v (next UTC midnight)", d.RetryAfter, want)
	}
	if d, err := q.Check(ctx, envB, ports.QuotaDailyTurns); err != nil || !d.Allowed {
		t.Fatalf("other workspace check=%+v err=%v want allowed", d, err)
	}
}

// Zero limits disable enforcement entirely: every check admits, including when
// rows already exceed what a limit would have allowed.
func TestQuotaDisabledAlwaysAdmits(t *testing.T) {
	q := newQuotaFixture(t, ports.QuotaLimits{})
	ctx := context.Background()
	env := ports.EnvScope{WorkspaceID: "ws_a", EnvironmentID: "env"}
	insertQuotaSession(t, q, "ws_a", "env", "s1", "idle")
	insertQuotaTurn(t, q, "ws_a", "env", "s1", "t1", quotaFixedNow)

	for _, scope := range []ports.QuotaScope{ports.QuotaSessions, ports.QuotaDailyTurns} {
		d, err := q.Check(ctx, env, scope)
		if err != nil || !d.Allowed || d.Remaining != -1 {
			t.Fatalf("disabled %s check=%+v err=%v want allowed remaining=-1", scope, d, err)
		}
	}
}

// The checker fails closed on cancellation and rejects an unknown scope instead
// of silently allowing it.
func TestQuotaFailsClosed(t *testing.T) {
	q := newQuotaFixture(t, ports.QuotaLimits{MaxSessions: 1, DailyTurns: 1})
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := q.Check(ctx, ports.EnvScope{WorkspaceID: "ws_a", EnvironmentID: "env"}, ports.QuotaSessions); !errors.Is(err, context.Canceled) {
		t.Fatalf("cancelled check err=%v want context.Canceled", err)
	}
	if _, err := q.Check(context.Background(), ports.EnvScope{WorkspaceID: "ws_a", EnvironmentID: "env"}, "bogus"); err == nil {
		t.Fatal("unknown scope admitted; want error")
	}
}
