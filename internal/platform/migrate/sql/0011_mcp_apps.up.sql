-- MCP Apps result registry: structured results, safe text and optional app
-- references that the terminal can resolve locally (L1/L3) or hand off (L2).
CREATE TABLE genui_result (
  workspace_id  TEXT NOT NULL,
  environment_id TEXT NOT NULL,
  call_id       TEXT NOT NULL,
  result_version INTEGER NOT NULL,
  structured_json TEXT,
  safe_text     TEXT,
  app_ref_json  TEXT,
  created_at    TEXT NOT NULL,
  PRIMARY KEY (workspace_id, environment_id, call_id)
);
