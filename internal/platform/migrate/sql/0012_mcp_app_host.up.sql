-- G10 MCP Apps isolated host: app HTML resource + one-time short-lived app
-- view tickets (loaded by the sandboxed iframe without the parent bearer).
ALTER TABLE genui_result ADD COLUMN app_html TEXT;

CREATE TABLE genui_app_ticket (
  id            TEXT PRIMARY KEY,
  ticket_hash   TEXT NOT NULL UNIQUE,
  workspace_id  TEXT NOT NULL,
  environment_id TEXT NOT NULL,
  principal_key TEXT NOT NULL,
  call_id       TEXT NOT NULL,
  result_version INTEGER NOT NULL,
  expires_at    TEXT NOT NULL,
  uses          INTEGER NOT NULL DEFAULT 0,
  created_at    TEXT NOT NULL
);
