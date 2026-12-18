package migrate

import (
	"context"
	"database/sql"
	"sort"
	"strings"
	"testing"
)

// specTables is the exact table set from data-schema.md §1 (34 tables) plus the
// FR-A5 approval_rule table (0008) and the shared GenUI contract tables (0010).
var specTables = []string{
	"agent", "agent_session", "api_key", "approval", "approval_rule", "audit_log",
	"channel", "channel_binding", "config_resource", "config_snapshot", "credential",
	"environment", "escalation", "escalation_event", "event", "event_subscription",
	"genui_confirmation", "genui_handoff_ticket", "genui_intent", "genui_revision",
	"genui_app_ticket", "genui_result", "genui_scope_epoch", "genui_workbench",
	"idempotency", "mcp_token", "membership", "message", "outbox",
	"plugin", "sender", "sender_pool", "supervision_policy", "supervision_state",
	"suppression", "trigger", "trigger_run", "turn", "usage_record",
	"user_account", "webhook_delivery", "webhook_endpoint", "workspace",
}

func openMemory(t *testing.T) *sql.DB {
	t.Helper()
	db, err := Open(":memory:")
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	t.Cleanup(func() { db.Close() })
	return db
}

func mustApply(t *testing.T, db *sql.DB) {
	t.Helper()
	if err := Apply(context.Background(), db); err != nil {
		t.Fatalf("Apply: %v", err)
	}
}

func tableSet(t *testing.T, db *sql.DB) map[string]bool {
	t.Helper()
	names, err := TableNames(context.Background(), db)
	if err != nil {
		t.Fatalf("TableNames: %v", err)
	}
	set := make(map[string]bool, len(names))
	for _, n := range names {
		set[n] = true
	}
	return set
}

// A0-4 / D5: apply → rollback → apply is idempotent and reversible.
func TestApplyRollbackApply(t *testing.T) {
	db := openMemory(t)
	ctx := context.Background()

	mustApply(t, db)
	if got := len(tableSet(t, db)); got != len(specTables) {
		t.Fatalf("after apply: %d tables, want %d", got, len(specTables))
	}

	// re-apply on an already-migrated DB must be a no-op (D5 idempotent).
	mustApply(t, db)
	if got := len(tableSet(t, db)); got != len(specTables) {
		t.Fatalf("after re-apply: %d tables, want %d", got, len(specTables))
	}

	if err := Rollback(ctx, db); err != nil {
		t.Fatalf("Rollback: %v", err)
	}
	if got := len(tableSet(t, db)); got != 0 {
		t.Fatalf("after rollback: %d tables, want 0", got)
	}

	mustApply(t, db)
	if got := len(tableSet(t, db)); got != len(specTables) {
		t.Fatalf("after re-apply post-rollback: %d tables, want %d", got, len(specTables))
	}
}

// D1: the physical table set equals data-schema.md §1 exactly.
func TestTableSetMatchesSpec(t *testing.T) {
	db := openMemory(t)
	mustApply(t, db)
	got := tableSet(t, db)

	want := append([]string(nil), specTables...)
	sort.Strings(want)
	gotSorted := make([]string, 0, len(got))
	for n := range got {
		gotSorted = append(gotSorted, n)
	}
	sort.Strings(gotSorted)

	if strings.Join(gotSorted, ",") != strings.Join(want, ",") {
		t.Fatalf("table set mismatch\n got: %v\nwant: %v", gotSorted, want)
	}
}

func cols(t *testing.T, db *sql.DB, table string) map[string]bool {
	t.Helper()
	names, err := Columns(context.Background(), db, table)
	if err != nil {
		t.Fatalf("Columns(%s): %v", table, err)
	}
	set := make(map[string]bool, len(names))
	for _, n := range names {
		set[n] = true
	}
	return set
}

// D2: every runtime resource table carries workspace_id + environment_id.
// workspace/user_account are tenant/identity, and environment IS the environment
// dimension (carries workspace_id only) — these three are the documented exceptions.
func TestDualScopeColumns(t *testing.T) {
	db := openMemory(t)
	mustApply(t, db)

	exceptions := map[string]bool{"workspace": true, "user_account": true, "environment": true}
	for _, table := range specTables {
		if exceptions[table] {
			continue
		}
		c := cols(t, db, table)
		if !c["workspace_id"] || !c["environment_id"] {
			t.Errorf("%s missing dual-scope columns (workspace_id=%v environment_id=%v)",
				table, c["workspace_id"], c["environment_id"])
		}
	}
	if !cols(t, db, "environment")["workspace_id"] {
		t.Error("environment must carry workspace_id")
	}
}

// D3: lease columns on queue/schedule tables; event.seq with UNIQUE(workspace_id,seq).
func TestLeaseAndEventSerial(t *testing.T) {
	db := openMemory(t)
	mustApply(t, db)

	for _, table := range []string{"turn", "trigger", "trigger_run", "outbox"} {
		c := cols(t, db, table)
		if !c["lease_owner"] || !c["lease_expires_at"] {
			t.Errorf("%s missing lease columns", table)
		}
	}
	if !cols(t, db, "event")["seq"] {
		t.Error("event missing seq column")
	}

	var ddl string
	err := db.QueryRow(
		`SELECT sql FROM sqlite_master WHERE type='table' AND name='event'`).Scan(&ddl)
	if err != nil {
		t.Fatalf("event DDL: %v", err)
	}
	if !strings.Contains(strings.ToUpper(ddl), "UNIQUE (WORKSPACE_ID, SEQ)") &&
		!strings.Contains(strings.ToUpper(ddl), "UNIQUE(WORKSPACE_ID, SEQ)") {
		t.Errorf("event missing UNIQUE(workspace_id, seq); DDL=%q", ddl)
	}
}

// D4: the schema applies to a fresh in-memory DB with zero errors (also covered
// by every other test's mustApply), and indexes exist.
func TestIndexesPresent(t *testing.T) {
	t.Run("escalation_token_hash_migration", testEscalationTokenHashMigration)
	db := openMemory(t)
	mustApply(t, db)
	rows, err := db.Query(`SELECT name FROM sqlite_master WHERE type='index' AND name LIKE 'idx_%' ORDER BY name`)
	if err != nil {
		t.Fatalf("index query: %v", err)
	}
	defer rows.Close()
	var names []string
	for rows.Next() {
		var n string
		if err := rows.Scan(&n); err != nil {
			t.Fatal(err)
		}
		names = append(names, n)
	}
	want := []string{
		"idx_audit_ws_time", "idx_escalation_open", "idx_escalation_token_hash", "idx_event_session_seq", "idx_event_type",
		"idx_idem_expiry", "idx_mcp_token_hash", "idx_mcp_token_session", "idx_outbox_due", "idx_supervision_episode",
		"idx_trigger_due", "idx_trigger_lease", "idx_trigger_run_lease", "idx_turn_lease",
		"idx_turn_queue", "idx_usage_day", "idx_webhook_dedup",
	}
	got := strings.Join(names, ",")
	if got != strings.Join(want, ",") {
		t.Fatalf("index set mismatch\n got: %v\nwant: %v", names, want)
	}
}

// The 0006 upgrade stores the raw document bundle beside the generation
// metadata; existing rows default to an empty bundle, and a full rollback
// removes the column with the table.
func TestConfigSnapshotFilesMigration(t *testing.T) {
	db := openMemory(t)
	ctx := context.Background()
	mustApply(t, db)

	if !cols(t, db, "config_snapshot")["files"] {
		t.Fatal("config_snapshot missing files column")
	}
	if _, err := db.ExecContext(ctx,
		`INSERT INTO config_snapshot
		   (id, workspace_id, environment_id, generation, hash, applied_at)
		 VALUES ('snap_legacy', 'ws', 'env', 1, 'h', '2026-01-01T00:00:00Z')`); err != nil {
		t.Fatalf("insert legacy snapshot: %v", err)
	}
	var files string
	if err := db.QueryRowContext(ctx,
		`SELECT files FROM config_snapshot WHERE id='snap_legacy'`).Scan(&files); err != nil {
		t.Fatalf("read default files: %v", err)
	}
	if files != "{}" {
		t.Fatalf("legacy snapshot files=%q want {}", files)
	}

	if err := Rollback(ctx, db); err != nil {
		t.Fatalf("Rollback: %v", err)
	}
	if tableSet(t, db)["config_snapshot"] {
		t.Fatal("config_snapshot survived rollback")
	}
	mustApply(t, db)
	if !cols(t, db, "config_snapshot")["files"] {
		t.Fatal("config_snapshot files column missing after re-apply")
	}
}

// The 0007 upgrade adds optional structured audit detail. Existing rows keep
// NULL and the full rollback/re-apply cycle restores the column.
func TestAuditDetailMigration(t *testing.T) {
	db := openMemory(t)
	ctx := context.Background()
	mustApply(t, db)

	if !cols(t, db, "audit_log")["detail"] {
		t.Fatal("audit_log missing detail column")
	}
	if _, err := db.ExecContext(ctx,
		`INSERT INTO audit_log
		   (id, workspace_id, environment_id, surface, actor, action, created_at)
		 VALUES ('aud_legacy', 'ws', 'env', 'http', 'api_key:legacy', 'post /v1/sessions',
		         '2026-01-01T00:00:00Z')`); err != nil {
		t.Fatalf("insert legacy audit row: %v", err)
	}
	var detail sql.NullString
	if err := db.QueryRowContext(ctx,
		`SELECT detail FROM audit_log WHERE id='aud_legacy'`).Scan(&detail); err != nil {
		t.Fatalf("read legacy detail: %v", err)
	}
	if detail.Valid {
		t.Fatalf("legacy audit detail=%q want NULL", detail.String)
	}

	if err := Rollback(ctx, db); err != nil {
		t.Fatalf("Rollback: %v", err)
	}
	if tableSet(t, db)["audit_log"] {
		t.Fatal("audit_log survived rollback")
	}
	mustApply(t, db)
	if !cols(t, db, "audit_log")["detail"] {
		t.Fatal("audit_log detail column missing after re-apply")
	}
}

// The 0009 upgrade stores only the SHA-256 digest of a reply token plus a short
// digest prefix. Legacy rows keep a NULL hash and their plaintext token, so the
// migration is safe on a populated database; full rollback/re-apply restores the
// columns and the lookup index.
func testEscalationTokenHashMigration(t *testing.T) {
	db := openMemory(t)
	ctx := context.Background()
	mustApply(t, db)

	c := cols(t, db, "escalation")
	if !c["token_hash"] || !c["token_prefix"] {
		t.Fatalf("escalation missing token_hash/token_prefix: %v", c)
	}
	var n int
	if err := db.QueryRowContext(ctx,
		`SELECT count(*) FROM sqlite_master WHERE type='index' AND name='idx_escalation_token_hash'`).Scan(&n); err != nil {
		t.Fatalf("index query: %v", err)
	}
	if n != 1 {
		t.Fatalf("idx_escalation_token_hash missing")
	}

	if err := Rollback(ctx, db); err != nil {
		t.Fatalf("Rollback: %v", err)
	}
	if tableSet(t, db)["escalation"] {
		t.Fatal("escalation survived rollback")
	}
	mustApply(t, db)
	if c := cols(t, db, "escalation"); !c["token_hash"] || !c["token_prefix"] {
		t.Fatalf("escalation columns missing after re-apply: %v", c)
	}
}

// The MCP token migration stores only a SHA-256 hash plus a display prefix.
// Legacy rows may keep a NULL hash; two new rows can never share one.
func TestMCPTokenSecretMigration(t *testing.T) {
	db := openMemory(t)
	ctx := context.Background()
	mustApply(t, db)

	c := cols(t, db, "mcp_token")
	if !c["token_hash"] || !c["prefix"] {
		t.Fatalf("mcp_token missing token_hash/prefix: %v", c)
	}

	insert := func(id string, hash any, prefix string) error {
		_, err := db.ExecContext(ctx,
			`INSERT INTO mcp_token
			   (id, workspace_id, environment_id, session_id, scope, scopes,
			    expires_at, created_at, token_hash, prefix)
			 VALUES (?, 'ws', 'env', 'sess', 'mcp:self', '["mcp:self"]',
			         '2099-01-01T00:00:00Z', '2026-01-01T00:00:00Z', ?, ?)`,
			id, hash, prefix)
		return err
	}
	if err := insert("tok_1", "abc123", "mcp_abcd1234"); err != nil {
		t.Fatalf("insert token_hash: %v", err)
	}
	if err := insert("tok_2", "abc123", "mcp_abcd5678"); err == nil {
		t.Fatal("duplicate token_hash accepted; unique index missing")
	}
	// NULL hashes are the legacy state and must not collide with each other.
	if err := insert("tok_3", nil, ""); err != nil {
		t.Fatalf("insert legacy NULL hash: %v", err)
	}
	if err := insert("tok_4", nil, ""); err != nil {
		t.Fatalf("insert second legacy NULL hash: %v", err)
	}

	// down: the whole schema rolls back, including the 0005 columns/index.
	if err := Rollback(ctx, db); err != nil {
		t.Fatalf("Rollback: %v", err)
	}
	if tableSet(t, db)["mcp_token"] {
		t.Fatal("mcp_token survived rollback")
	}
	mustApply(t, db)
	if c := cols(t, db, "mcp_token"); !c["token_hash"] || !c["prefix"] {
		t.Fatalf("mcp_token columns missing after re-apply: %v", c)
	}
}

// The 0008 upgrade adds the FR-A5 per-tool rule table. Scope+tool is unique,
// the decision is constrained to allow|deny, and down removes the table.
func TestApprovalRuleMigration(t *testing.T) {
	db := openMemory(t)
	ctx := context.Background()
	mustApply(t, db)

	c := cols(t, db, "approval_rule")
	for _, col := range []string{"id", "workspace_id", "environment_id", "tool", "decision", "created_at"} {
		if !c[col] {
			t.Fatalf("approval_rule missing %s: %v", col, c)
		}
	}
	insert := func(id, decision string) error {
		_, err := db.ExecContext(ctx,
			`INSERT INTO approval_rule
			   (id, workspace_id, environment_id, tool, decision, created_at)
			 VALUES (?, 'ws', 'env', 'write', ?, '2026-01-01T00:00:00Z')`,
			id, decision)
		return err
	}
	if err := insert("rul_1", "allow"); err != nil {
		t.Fatalf("insert rule: %v", err)
	}
	if err := insert("rul_2", "deny"); err == nil {
		t.Fatal("duplicate (workspace, environment, tool) accepted")
	}
	if err := insert("rul_3", "maybe"); err == nil {
		t.Fatal("invalid decision accepted")
	}

	if err := Rollback(ctx, db); err != nil {
		t.Fatalf("Rollback: %v", err)
	}
	if tableSet(t, db)["approval_rule"] {
		t.Fatal("approval_rule survived rollback")
	}
	mustApply(t, db)
	if !cols(t, db, "approval_rule")["decision"] {
		t.Fatal("approval_rule missing after re-apply")
	}
}
