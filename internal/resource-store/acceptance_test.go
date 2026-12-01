package resource

import (
	"context"
	"errors"
	"sync"
	"testing"

	platformdb "acpprod/internal/platform/db"
	"acpprod/internal/ports"
)

// SND/R criteria are traced to detailed-design/resource-store.md §8 and
// port-contracts.md P5. These tests are the executable form of A1-S1's PASS.

const (
	critR3  = "R3（FR-ACC2）：同 body 返回原响应、异 body 409；游标分页 {data,has_more,next_cursor}。"
	critP5  = "P5：EventLog.Append 与业务写处于同一事务（ResourceStore.Tx 内调用），测试断言回滚时事件不落库。"
	critA14 = "A1-4：(session_id, idempotency_key) 同键异体冲突；跨环境一律按不存在处理（404）。"
	critR2  = "R2（FR-ACC5）：同一写产生同 generation；并发冲突显式 409/412，不静默覆盖。"
)

func TestAcceptance_A14_CrossEnvironmentIsNotFound(t *testing.T) {
	const criterion = critA14
	db := openMigrated(t)
	store := New(db)
	ctx := context.Background()

	if _, err := store.Put(ctx, ports.Resource{Ref: ref("envA", "session", "s1"), Spec: map[string]any{"x": 1}}, 0); err != nil {
		t.Fatalf("put envA: %v", err)
	}

	_, err := store.Get(ctx, ref("envB", "session", "s1"))
	if !errors.Is(err, ports.ErrNotFound) {
		t.Fatalf("cross-env Get err=%v, want ErrNotFound (404)", err)
	}
	if err := store.Delete(ctx, ref("envB", "session", "s1")); !errors.Is(err, ports.ErrNotFound) {
		t.Fatalf("cross-env Delete err=%v, want ErrNotFound", err)
	}
	// The envA row is untouched.
	if _, err := store.Get(ctx, ref("envA", "session", "s1")); err != nil {
		t.Fatalf("envA Get after cross-env delete: %v", err)
	}
}

func TestAcceptance_R3_IdempotencySameBodyHitDifferentBodyConflict(t *testing.T) {
	const criterion = critR3
	db := openMigrated(t)
	store := New(db)
	ctx := context.Background()

	// (session_id, idempotency_key): model the session as the scope path.
	scope := ports.IdemScope{WorkspaceID: "ws_test", EnvironmentID: "envA", Method: "POST", Path: "sess_1"}

	res, err := store.Begin(ctx, scope, "idem-1", "hash-A")
	if err != nil {
		t.Fatalf("first Begin: %v", err)
	}
	if res.Hit || res.Conflict {
		t.Fatalf("first Begin hit=%v conflict=%v, want both false", res.Hit, res.Conflict)
	}
	if err := store.Complete(ctx, scope, "idem-1", ports.StoredResponse{StatusCode: 201, Body: []byte(`{"ok":true}`)}); err != nil {
		t.Fatalf("Complete: %v", err)
	}

	// Same key + same body -> replay the stored response.
	res, err = store.Begin(ctx, scope, "idem-1", "hash-A")
	if err != nil {
		t.Fatalf("replay Begin: %v", err)
	}
	if !res.Hit {
		t.Fatalf("same body: Hit=%v, want true", res.Hit)
	}
	if res.Stored == nil || res.Stored.StatusCode != 201 || string(res.Stored.Body) != `{"ok":true}` {
		t.Fatalf("same body: Stored=%+v, want the completed response", res.Stored)
	}

	// Same key + different body -> conflict (access layer maps to 409).
	res, err = store.Begin(ctx, scope, "idem-1", "hash-B")
	if err != nil {
		t.Fatalf("conflict Begin: %v", err)
	}
	if !res.Conflict {
		t.Fatalf("different body: Conflict=%v, want true", res.Conflict)
	}

	// Different environment with the same key -> treated as absent.
	otherScope := scope
	otherScope.EnvironmentID = "envB"
	res, err = store.Begin(ctx, otherScope, "idem-1", "hash-B")
	if err != nil {
		t.Fatalf("other-env Begin: %v", err)
	}
	if res.Hit || res.Conflict {
		t.Fatalf("other env hit=%v conflict=%v, want both false (independent scope)", res.Hit, res.Conflict)
	}
}

func TestAcceptance_R3_ListCursorPagination(t *testing.T) {
	const criterion = critR3
	db := openMigrated(t)
	store := New(db)
	ctx := context.Background()

	for _, k := range []string{"a", "b", "c", "d", "e"} {
		if _, err := store.Put(ctx, ports.Resource{Ref: ref("envA", "trigger", k), Spec: map[string]any{"k": k}}, 0); err != nil {
			t.Fatalf("put %s: %v", k, err)
		}
	}

	page1, cursor, err := store.List(ctx, ref("envA", "trigger", ""), "", 2)
	if err != nil {
		t.Fatalf("list page1: %v", err)
	}
	if len(page1) != 2 || page1[0].Ref.Key != "a" || page1[1].Ref.Key != "b" {
		t.Fatalf("page1=%v, want keys [a b]", keysOf(page1))
	}
	if cursor != "b" {
		t.Fatalf("cursor=%q, want %q", cursor, "b")
	}

	page2, cursor2, err := store.List(ctx, ref("envA", "trigger", ""), cursor, 2)
	if err != nil {
		t.Fatalf("list page2: %v", err)
	}
	if len(page2) != 2 || page2[0].Ref.Key != "c" || page2[1].Ref.Key != "d" {
		t.Fatalf("page2=%v, want keys [c d]", keysOf(page2))
	}
	if cursor2 != "d" {
		t.Fatalf("cursor2=%q, want %q", cursor2, "d")
	}
}

func TestAcceptance_CAS_GenerationMonotonic(t *testing.T) {
	db := openMigrated(t)
	store := New(db)
	ctx := context.Background()
	r := ports.Resource{Ref: ref("envA", "agent", "a1"), Spec: map[string]any{"v": 1}}

	if g, err := store.Put(ctx, r, 0); err != nil || g != 1 {
		t.Fatalf("create generation=%d err=%v, want 1", g, err)
	}
	// Same spec, same expected generation -> idempotent no-op, generation unchanged.
	if g, err := store.Put(ctx, r, 1); err != nil || g != 1 {
		t.Fatalf("no-op generation=%d err=%v, want 1", g, err)
	}
	// Changed spec -> generation bump.
	r.Spec = map[string]any{"v": 2}
	if g, err := store.Put(ctx, r, 1); err != nil || g != 2 {
		t.Fatalf("update generation=%d err=%v, want 2", g, err)
	}
	// Stale expected generation -> precondition failed (412), no silent overwrite.
	r.Spec = map[string]any{"v": 3}
	if _, err := store.Put(ctx, r, 1); !errors.Is(err, ports.ErrPrecondition) {
		t.Fatalf("stale CAS err=%v, want ErrPrecondition", err)
	}
	got, err := store.Get(ctx, ref("envA", "agent", "a1"))
	if err != nil {
		t.Fatalf("get: %v", err)
	}
	if got.Generation != 2 || got.Spec["v"].(float64) != 2 {
		t.Fatalf("after stale write got gen=%d spec=%v, want gen=2 spec.v=2", got.Generation, got.Spec)
	}
}

func TestAcceptance_P5_RollbackDropsEvent(t *testing.T) {
	const criterion = critP5
	db := openMigrated(t)
	store := New(db)
	ctx := context.Background()
	res := ports.Resource{Ref: ref("envA", "session", "s1"), Spec: map[string]any{"x": 1}}
	sentinel := errors.New("force rollback")

	err := store.Tx(ctx, func(tx ports.Tx) error {
		if _, err := tx.Put(ctx, res, 0); err != nil {
			t.Fatalf("tx.Put: %v", err)
		}
		if _, err := tx.AppendEvent(ctx, ports.Event{
			WorkspaceID: "ws_test", EnvironmentID: "envA", Type: "session.created",
		}); err != nil {
			t.Fatalf("tx.AppendEvent: %v", err)
		}
		return sentinel
	})
	if !errors.Is(err, sentinel) {
		t.Fatalf("Tx err=%v, want sentinel (fn error must propagate)", err)
	}
	if _, err := store.Get(ctx, res.Ref); !errors.Is(err, ports.ErrNotFound) {
		t.Fatalf("resource after rollback err=%v, want ErrNotFound", err)
	}
	if n := countRows(t, db, `SELECT COUNT(*) FROM event WHERE workspace_id = ?`, "ws_test"); n != 0 {
		t.Fatalf("event rows after rollback=%d, want 0 (P5:事件不落库)", n)
	}
}

func TestAcceptance_TxCommitWritesEventOutboxAuditAtomically(t *testing.T) {
	db := openMigrated(t)
	store := New(db)
	ctx := context.Background()
	res := ports.Resource{Ref: ref("envA", "session", "s2"), Spec: map[string]any{"x": 2}}

	err := store.Tx(ctx, func(tx ports.Tx) error {
		if _, err := tx.Put(ctx, res, 0); err != nil {
			return err
		}
		if _, err := tx.AppendEvent(ctx, ports.Event{
			WorkspaceID: "ws_test", EnvironmentID: "envA", Type: "session.created",
		}); err != nil {
			return err
		}
		// No explicit event id: EnqueueOutbox must link to the just-appended event.
		if err := tx.EnqueueOutbox(ctx, ports.Delivery{
			Kind:           "event",
			SubscriptionID: "sub_1",
			Event:          ports.Event{WorkspaceID: "ws_test", EnvironmentID: "envA"},
		}); err != nil {
			return err
		}
		return tx.AppendAudit(ctx, ports.AuditRecord{
			WorkspaceID: "ws_test", EnvironmentID: "envA",
			Surface: "api", Actor: "user:1", Action: "session.create", Result: "ok",
		})
	})
	if err != nil {
		t.Fatalf("Tx: %v", err)
	}
	if n := countRows(t, db, `SELECT COUNT(*) FROM event`); n != 1 {
		t.Fatalf("event rows=%d, want 1", n)
	}
	if n := countRows(t, db, `SELECT COUNT(*) FROM outbox WHERE event_id IN (SELECT id FROM event)`); n != 1 {
		t.Fatalf("outbox rows with linked event=%d, want 1", n)
	}
	if n := countRows(t, db, `SELECT COUNT(*) FROM audit_log`); n != 1 {
		t.Fatalf("audit rows=%d, want 1", n)
	}
	if _, err := store.Get(ctx, res.Ref); err != nil {
		t.Fatalf("committed resource missing: %v", err)
	}
}

// TestAcceptance_ConcurrentPutSerializes is the G3 negative: two writers race
// with the same expected generation over the shared single-writer handle.
// Exactly one wins; the other sees ErrPrecondition — the writer is serialized
// and nothing was silently overwritten (no lost update).
func TestAcceptance_ConcurrentPutSerializes(t *testing.T) {
	const criterion = critR2
	db := openMigrated(t)
	store := New(db)
	ctx := context.Background()
	base := ports.Resource{Ref: ref("envA", "trigger", "race"), Spec: map[string]any{"v": 0}}
	if g, err := store.Put(ctx, base, 0); err != nil || g != 1 {
		t.Fatalf("seed generation=%d err=%v, want 1", g, err)
	}

	start := make(chan struct{})
	errs := make([]error, 2)
	var wg sync.WaitGroup
	for i := 0; i < 2; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			r := ports.Resource{Ref: base.Ref, Spec: map[string]any{"v": 100 + i}}
			<-start
			_, errs[i] = store.Put(ctx, r, 1) // both expect generation 1
		}(i)
	}
	close(start)
	wg.Wait()

	var ok, precondition int
	for _, err := range errs {
		switch {
		case err == nil:
			ok++
		case errors.Is(err, ports.ErrPrecondition):
			precondition++
		default:
			t.Fatalf("unexpected concurrent Put error: %v", err)
		}
	}
	if ok != 1 || precondition != 1 {
		t.Fatalf("ok=%d precondition=%d, want exactly 1 and 1 (%s)", ok, precondition, criterion)
	}
	if n := countRows(t, db, `SELECT COUNT(*) FROM config_resource WHERE kind = ? AND key = ?`, "trigger", "race"); n != 1 {
		t.Fatalf("rows=%d, want exactly 1 (no duplicate insert)", n)
	}
	got, err := store.Get(ctx, base.Ref)
	if err != nil {
		t.Fatalf("get after race: %v", err)
	}
	if got.Generation != 2 {
		t.Fatalf("final generation=%d, want 2", got.Generation)
	}
}

// TestAcceptance_A14_TurnIdempotencyUniqueAtStorage proves the DDL invariant
// backing A1-4 at the storage layer: turn(session_id, idempotency_key) is
// UNIQUE, so a repeated key cannot create a second turn (same key, other body
// is rejected rather than silently overwritten).
func TestAcceptance_A14_TurnIdempotencyUniqueAtStorage(t *testing.T) {
	const criterion = critA14
	db := openMigrated(t)
	ctx := context.Background()
	now := "2026-12-01T00:00:00Z"

	mustExec(t, db, `INSERT INTO agent (id, key, workspace_id, environment_id, name, adapter, argv, created_at, updated_at)
	                 VALUES ('agt_1','a','ws_test','envA','a','fake','[]',?,?)`, now, now)
	mustExec(t, db, `INSERT INTO agent_session (id, key, workspace_id, environment_id, agent_id, created_at, updated_at)
	                 VALUES ('sess_1','s','ws_test','envA','agt_1',?,?)`, now, now)

	insTurn := `INSERT INTO turn (id, session_id, workspace_id, environment_id, source, trace_id, idempotency_key, queued_at)
	            VALUES (?, 'sess_1', 'ws_test', 'envA', 'api', ?, 'idem-key', ?)`
	mustExec(t, db, insTurn, "turn_1", "tr_1", now)
	if _, err := db.ExecContext(ctx, insTurn, "turn_2", "tr_2", now); err == nil {
		t.Fatalf("second turn with same (session_id, idempotency_key) accepted, want UNIQUE violation (%s)", criterion)
	}
	if n := countRows(t, db, `SELECT COUNT(*) FROM turn WHERE session_id = ?`, "sess_1"); n != 1 {
		t.Fatalf("turn rows=%d, want exactly 1", n)
	}
}

func mustExec(t *testing.T, database *platformdb.DB, query string, args ...any) {
	t.Helper()
	if _, err := database.ExecContext(context.Background(), query, args...); err != nil {
		t.Fatalf("exec %q: %v", query, err)
	}
}

func keysOf(rs []ports.Resource) []string {
	out := make([]string, len(rs))
	for i, r := range rs {
		out[i] = r.Ref.Key
	}
	return out
}
