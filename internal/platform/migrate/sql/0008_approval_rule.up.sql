-- FR-A5: a human decision may remember a per-tool rule. Rules are scoped to
-- one workspace+environment and one tool; the UNIQUE key is what makes the
-- upsert in approval-service idempotent. decision is allow|deny only.
CREATE TABLE approval_rule (
  id             TEXT PRIMARY KEY,
  workspace_id   TEXT NOT NULL,
  environment_id TEXT NOT NULL,
  tool           TEXT NOT NULL,
  decision       TEXT NOT NULL CHECK (decision IN ('allow', 'deny')),
  created_at     TEXT NOT NULL,
  UNIQUE (workspace_id, environment_id, tool)
);
