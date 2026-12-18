-- GenUI shared contract: workbench revisions, action idempotency ledger,
-- risk confirmations, browser handoff tickets and scope epochs.
CREATE TABLE genui_workbench (
  workspace_id  TEXT NOT NULL,
  environment_id TEXT NOT NULL,
  workbench     TEXT NOT NULL,
  revision      INTEGER NOT NULL,
  definition_json TEXT NOT NULL,
  plan_json     TEXT NOT NULL,
  digest        TEXT NOT NULL,
  updated_by    TEXT NOT NULL,
  updated_at    TEXT NOT NULL,
  PRIMARY KEY (workspace_id, environment_id, workbench)
);

CREATE TABLE genui_revision (
  workspace_id  TEXT NOT NULL,
  environment_id TEXT NOT NULL,
  workbench     TEXT NOT NULL,
  revision      INTEGER NOT NULL,
  definition_json TEXT NOT NULL,
  digest        TEXT NOT NULL,
  parent_revision INTEGER NOT NULL DEFAULT 0,
  schema_version INTEGER NOT NULL,
  operator      TEXT NOT NULL,
  created_at    TEXT NOT NULL,
  PRIMARY KEY (workspace_id, environment_id, workbench, revision)
);

CREATE TABLE genui_intent (
  workspace_id  TEXT NOT NULL,
  environment_id TEXT NOT NULL,
  intent_id     TEXT NOT NULL,
  operation     TEXT NOT NULL,
  resource_id   TEXT NOT NULL,
  expected_version INTEGER NOT NULL,
  canonical_args TEXT NOT NULL,
  principal_key TEXT NOT NULL,
  receipt_json  TEXT NOT NULL,
  created_at    TEXT NOT NULL,
  PRIMARY KEY (workspace_id, environment_id, intent_id)
);

CREATE TABLE genui_confirmation (
  id            TEXT PRIMARY KEY,
  workspace_id  TEXT NOT NULL,
  environment_id TEXT NOT NULL,
  principal_key TEXT NOT NULL,
  intent_id     TEXT NOT NULL,
  summary_json  TEXT NOT NULL,
  expires_at    TEXT NOT NULL,
  used          INTEGER NOT NULL DEFAULT 0,
  created_at    TEXT NOT NULL
);

CREATE TABLE genui_handoff_ticket (
  id            TEXT PRIMARY KEY,
  workspace_id  TEXT NOT NULL,
  environment_id TEXT NOT NULL,
  principal_key TEXT NOT NULL,
  session_id    TEXT NOT NULL,
  epoch         INTEGER NOT NULL,
  call_id       TEXT NOT NULL,
  result_version INTEGER NOT NULL,
  host          TEXT NOT NULL,
  expires_at    TEXT NOT NULL,
  uses          INTEGER NOT NULL DEFAULT 0,
  issued_for    INTEGER NOT NULL,
  revoked       INTEGER NOT NULL DEFAULT 0,
  created_at    TEXT NOT NULL
);

CREATE TABLE genui_scope_epoch (
  workspace_id  TEXT NOT NULL,
  environment_id TEXT NOT NULL,
  principal_key TEXT NOT NULL,
  session_id    TEXT NOT NULL,
  epoch         INTEGER NOT NULL DEFAULT 0,
  PRIMARY KEY (workspace_id, environment_id, principal_key, session_id)
);

ALTER TABLE approval ADD COLUMN version INTEGER NOT NULL DEFAULT 0;
ALTER TABLE approval ADD COLUMN decision_key TEXT;
