package sentinolevaluator

import (
	"context"
	"database/sql"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"acpprod/internal/platform/db"
	"acpprod/internal/ports"
)

const (
	testWS  = "ws_test"
	testEnv = "dev"
)

var testScope = ports.EnvScope{WorkspaceID: testWS, EnvironmentID: testEnv}

// newTestDB opens a fresh, migrated SQLite database on disk so restart tests can
// reopen the same file.
func newTestDB(t *testing.T) (*db.DB, string) {
	t.Helper()
	path := filepath.Join(t.TempDir(), "sentinel.db")
	d, err := db.Open("file:" + path)
	if err != nil {
		t.Fatalf("open db: %v", err)
	}
	if err := d.Migrate(context.Background()); err != nil {
		t.Fatalf("migrate: %v", err)
	}
	t.Cleanup(func() { _ = d.Close() })
	return d, path
}

// seedWaitingSession inserts an agent + a waiting session with a wait_reason.
func seedWaitingSession(t *testing.T, d *db.DB, sid, waitReason string) {
	t.Helper()
	ctx := context.Background()
	now := time.Now().UTC().Format(time.RFC3339)
	agentID := "agt_" + sid
	if _, err := d.ExecContext(ctx, `
		INSERT INTO agent (id, key, workspace_id, environment_id, name, adapter, argv, access_mode, status, created_at, updated_at)
		VALUES (?, ?, ?, ?, ?, 'fake', '[]', 'managed', 'available', ?, ?)`,
		agentID, sid, testWS, testEnv, sid, now, now); err != nil {
		t.Fatalf("seed agent: %v", err)
	}
	var wr any
	if waitReason != "" {
		wr = waitReason
	}
	if _, err := d.ExecContext(ctx, `
		INSERT INTO agent_session
		  (id, key, workspace_id, environment_id, agent_id, name, status, mode, wait_reason,
		   permission_policy, supervision_enabled, created_at, updated_at)
		VALUES (?, ?, ?, ?, ?, ?, 'waiting', 'managed', ?, 'approve-reads', 1, ?, ?)`,
		sid, sid, testWS, testEnv, agentID, sid, wr, now, now); err != nil {
		t.Fatalf("seed session: %v", err)
	}
}

// policy builds an enabled policy with the given knobs and sensible defaults.
func policy(classifyAfter, maxNudges int, escOnBlocker bool) PolicySpec {
	return PolicySpec{
		Enabled:               true,
		ClassifyAfterSeconds:  classifyAfter,
		MaxNudges:             maxNudges,
		EscalateOnHardBlocker: escOnBlocker,
		ClassifierEnabled:     true,
	}
}

func mustUpsert(t *testing.T, e *Evaluator, sid string, spec PolicySpec) {
	t.Helper()
	if err := e.UpsertPolicy(context.Background(), testScope, sid, spec); err != nil {
		t.Fatalf("upsert policy: %v", err)
	}
}

func classifyAs(kind string) ports.ClassifyFn {
	return func(context.Context, ports.ClassifyInput) (ports.ClassifyResult, error) {
		return ports.ClassifyResult{Kind: kind}, nil
	}
}

func classifyErr(err error) ports.ClassifyFn {
	return func(context.Context, ports.ClassifyInput) (ports.ClassifyResult, error) {
		return ports.ClassifyResult{}, err
	}
}

func mustTick(t *testing.T, e *Evaluator, sid string) ports.EvaluationResult {
	t.Helper()
	res, err := e.Evaluate(context.Background(), sid, e.opt.Now())
	if err != nil {
		t.Fatalf("evaluate: %v", err)
	}
	return res
}

func escalations(t *testing.T, e *Evaluator) []map[string]any {
	t.Helper()
	out, err := e.ListEscalations(context.Background(), testScope, "", "", 50)
	if err != nil {
		t.Fatalf("list escalations: %v", err)
	}
	return out
}

func stateCompleted(t *testing.T, d *db.DB, sid string) bool {
	t.Helper()
	var completed sql.NullString
	if err := d.QueryRowContext(context.Background(),
		`SELECT completed_at FROM supervision_state WHERE session_id = ?`, sid).Scan(&completed); err != nil {
		t.Fatalf("read completed_at: %v", err)
	}
	return completed.Valid && completed.String != ""
}

// countingNotifier records how many Send calls happened, to prove no duplicate
// notification across re-evaluation (A3-3).
type countingNotifier struct {
	mu    sync.Mutex
	sends int
}

func (c *countingNotifier) Send(context.Context, ports.NotificationEnvelope) (ports.DeliveryReceipt, error) {
	c.mu.Lock()
	c.sends++
	c.mu.Unlock()
	return ports.DeliveryReceipt{ID: newID("ntf_"), Status: "delivered", At: time.Now().UTC()}, nil
}

func (c *countingNotifier) count() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.sends
}
