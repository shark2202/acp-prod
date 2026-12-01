-- 0001_init up — transcribed from architecture/data-schema.md §2 + §3.
-- PRAGMA journal_mode/foreign_keys are applied by the runner (Open), not here:
-- journal_mode cannot be changed from inside the apply transaction.

-- 身份与租户 --------------------------------------------------------------
CREATE TABLE workspace (
  id            TEXT PRIMARY KEY,
  name          TEXT NOT NULL,
  plan          TEXT NOT NULL DEFAULT 'free',
  data_region   TEXT,
  created_at    TEXT NOT NULL
);

CREATE TABLE environment (
  id            TEXT PRIMARY KEY,
  workspace_id  TEXT NOT NULL REFERENCES workspace(id),
  mode          TEXT NOT NULL,
  name          TEXT NOT NULL,
  is_production INTEGER NOT NULL DEFAULT 0,
  data_region   TEXT,
  status        TEXT NOT NULL DEFAULT 'active',
  created_at    TEXT NOT NULL,
  UNIQUE (workspace_id, mode)
);

CREATE TABLE user_account (
  id            TEXT PRIMARY KEY,
  email         TEXT NOT NULL,
  created_at    TEXT NOT NULL
);

CREATE TABLE membership (
  id            TEXT PRIMARY KEY,
  workspace_id  TEXT NOT NULL REFERENCES workspace(id),
  environment_id TEXT NOT NULL REFERENCES environment(id),
  user_id       TEXT NOT NULL REFERENCES user_account(id),
  role          TEXT NOT NULL,
  created_at    TEXT NOT NULL,
  UNIQUE (workspace_id, user_id)
);

CREATE TABLE api_key (
  id            TEXT PRIMARY KEY,
  workspace_id  TEXT NOT NULL,
  environment_id TEXT NOT NULL,
  prefix        TEXT NOT NULL,
  hash          TEXT NOT NULL,
  scopes        TEXT NOT NULL,
  expires_at    TEXT,
  last_used_at  TEXT,
  created_at    TEXT NOT NULL,
  UNIQUE (prefix)
);

-- Agent 与会话 -------------------------------------------------------------
CREATE TABLE agent (
  id            TEXT PRIMARY KEY,
  key           TEXT NOT NULL,
  workspace_id  TEXT NOT NULL,
  environment_id TEXT NOT NULL,
  name          TEXT NOT NULL,
  adapter       TEXT NOT NULL,
  argv          TEXT NOT NULL,
  cwd           TEXT,
  env_allow     TEXT,
  env_block     TEXT,
  auth_ref      TEXT,
  capabilities  TEXT,
  access_mode   TEXT NOT NULL DEFAULT 'managed',
  status        TEXT NOT NULL DEFAULT 'available',
  last_error    TEXT,
  generation    INTEGER NOT NULL DEFAULT 1,
  created_at    TEXT NOT NULL,
  updated_at    TEXT NOT NULL,
  UNIQUE (workspace_id, environment_id, key)
);

CREATE TABLE plugin (
  id            TEXT PRIMARY KEY,
  key           TEXT NOT NULL,
  workspace_id  TEXT NOT NULL,
  environment_id TEXT NOT NULL,
  kind          TEXT NOT NULL,
  integration   TEXT NOT NULL DEFAULT 'process',
  version       TEXT,
  protocol      TEXT,
  entrypoint    TEXT,
  platforms     TEXT,
  capabilities  TEXT,
  config_schema TEXT,
  limits        TEXT,
  status        TEXT NOT NULL DEFAULT 'available',
  enabled       INTEGER NOT NULL DEFAULT 1,
  generation    INTEGER NOT NULL DEFAULT 1,
  created_at    TEXT NOT NULL,
  updated_at    TEXT NOT NULL,
  UNIQUE (workspace_id, environment_id, key)
);

CREATE TABLE agent_session (
  id            TEXT PRIMARY KEY,
  key           TEXT NOT NULL,
  workspace_id  TEXT NOT NULL,
  environment_id TEXT NOT NULL,
  agent_id      TEXT NOT NULL REFERENCES agent(id),
  name          TEXT,
  status        TEXT NOT NULL DEFAULT 'provisioning',
  mode          TEXT NOT NULL DEFAULT 'managed',
  wait_reason   TEXT,
  runtime_node  TEXT,
  acp_session_id TEXT,
  workdir       TEXT,
  permission_policy TEXT NOT NULL DEFAULT 'approve-reads',
  supervision_enabled INTEGER NOT NULL DEFAULT 0,
  metadata      TEXT,
  usage         TEXT,
  generation    INTEGER NOT NULL DEFAULT 1,
  created_at    TEXT NOT NULL,
  updated_at    TEXT NOT NULL,
  last_active_at TEXT,
  closed_at     TEXT,
  UNIQUE (workspace_id, environment_id, key)
);

CREATE TABLE turn (
  id            TEXT PRIMARY KEY,
  session_id    TEXT NOT NULL REFERENCES agent_session(id),
  workspace_id  TEXT NOT NULL,
  environment_id TEXT NOT NULL,
  status        TEXT NOT NULL DEFAULT 'queued',
  source        TEXT NOT NULL,
  input         TEXT,
  output        TEXT,
  error         TEXT,
  idempotency_key TEXT,
  queue_position INTEGER,
  trace_id      TEXT NOT NULL,
  lease_owner   TEXT,
  lease_expires_at INTEGER,
  queued_at     TEXT NOT NULL,
  started_at    TEXT,
  ended_at      TEXT,
  UNIQUE (session_id, idempotency_key)
);

-- 自动化：Trigger / Webhook -------------------------------------------------
CREATE TABLE trigger (
  id            TEXT PRIMARY KEY,
  key           TEXT NOT NULL,
  workspace_id  TEXT NOT NULL,
  environment_id TEXT NOT NULL,
  name          TEXT,
  type          TEXT NOT NULL,
  target        TEXT NOT NULL,
  schedule      TEXT,
  webhook_filter TEXT,
  prompt_template TEXT,
  payload_mode  TEXT NOT NULL DEFAULT 'template_only',
  enabled       INTEGER NOT NULL DEFAULT 1,
  misfire_policy TEXT NOT NULL DEFAULT 'skip',
  max_runs      INTEGER,
  expires_at    TEXT,
  last_run_at   TEXT,
  next_run_at   TEXT,
  scheduled_for TEXT,
  run_count     INTEGER NOT NULL DEFAULT 0,
  last_error    TEXT,
  completed     INTEGER NOT NULL DEFAULT 0,
  lease_owner   TEXT,
  lease_expires_at INTEGER,
  generation    INTEGER NOT NULL DEFAULT 1,
  created_at    TEXT NOT NULL,
  updated_at    TEXT NOT NULL,
  UNIQUE (workspace_id, environment_id, key)
);

CREATE TABLE trigger_run (
  id            TEXT PRIMARY KEY,
  trigger_id    TEXT NOT NULL REFERENCES trigger(id),
  workspace_id  TEXT NOT NULL,
  environment_id TEXT NOT NULL,
  session_id    TEXT,
  turn_id       TEXT,
  scheduled_for TEXT,
  catch_up      INTEGER NOT NULL DEFAULT 0,
  status        TEXT NOT NULL DEFAULT 'claimed',
  error         TEXT,
  lease_owner   TEXT,
  lease_expires_at INTEGER,
  created_at    TEXT NOT NULL,
  finished_at   TEXT
);

CREATE TABLE webhook_endpoint (
  id            TEXT PRIMARY KEY,
  key           TEXT NOT NULL,
  workspace_id  TEXT NOT NULL,
  environment_id TEXT NOT NULL,
  name          TEXT,
  endpoint_key  TEXT NOT NULL,
  secret_ref    TEXT NOT NULL,
  secret_prev_ref TEXT,
  allowed_methods TEXT,
  max_body_bytes INTEGER NOT NULL DEFAULT 1048576,
  signature_header TEXT NOT NULL DEFAULT 'X-ACP-Signature',
  timestamp_header TEXT NOT NULL DEFAULT 'X-ACP-Timestamp',
  dedup_window_seconds INTEGER NOT NULL DEFAULT 86400,
  rate_limit    TEXT,
  ip_allowlist  TEXT,
  status        TEXT NOT NULL DEFAULT 'active',
  generation    INTEGER NOT NULL DEFAULT 1,
  created_at    TEXT NOT NULL,
  updated_at    TEXT NOT NULL,
  UNIQUE (endpoint_key)
);

CREATE TABLE webhook_delivery (
  id            TEXT PRIMARY KEY,
  endpoint_id   TEXT NOT NULL REFERENCES webhook_endpoint(id),
  workspace_id  TEXT NOT NULL,
  environment_id TEXT NOT NULL,
  status        TEXT NOT NULL DEFAULT 'received',
  dedup_key     TEXT NOT NULL,
  request       TEXT,
  signature_ok  INTEGER NOT NULL DEFAULT 0,
  matched_triggers TEXT,
  error         TEXT,
  received_at   TEXT NOT NULL,
  UNIQUE (endpoint_id, dedup_key)
);

-- Sender / Message ---------------------------------------------------------
CREATE TABLE sender (
  id            TEXT PRIMARY KEY,
  key           TEXT NOT NULL,
  workspace_id  TEXT NOT NULL,
  environment_id TEXT NOT NULL,
  type          TEXT NOT NULL,
  name          TEXT,
  enabled       INTEGER NOT NULL DEFAULT 1,
  daily_limit   INTEGER,
  spec          TEXT NOT NULL,
  status        TEXT NOT NULL DEFAULT 'active',
  last_error    TEXT,
  generation    INTEGER NOT NULL DEFAULT 1,
  created_at    TEXT NOT NULL,
  updated_at    TEXT NOT NULL,
  UNIQUE (workspace_id, environment_id, key)
);

CREATE TABLE sender_pool (
  id            TEXT PRIMARY KEY,
  key           TEXT NOT NULL,
  workspace_id  TEXT NOT NULL,
  environment_id TEXT NOT NULL,
  type          TEXT NOT NULL,
  sender_ids    TEXT NOT NULL,
  policy        TEXT NOT NULL DEFAULT 'round_robin',
  weights       TEXT,
  fallback_sender_id TEXT,
  generation    INTEGER NOT NULL DEFAULT 1,
  created_at    TEXT NOT NULL,
  updated_at    TEXT NOT NULL,
  UNIQUE (workspace_id, environment_id, key)
);

CREATE TABLE message (
  id            TEXT PRIMARY KEY,
  workspace_id  TEXT NOT NULL,
  environment_id TEXT NOT NULL,
  kind          TEXT NOT NULL,
  sender_id     TEXT REFERENCES sender(id),
  pool_id       TEXT REFERENCES sender_pool(id),
  status        TEXT NOT NULL DEFAULT 'accepted',
  target        TEXT NOT NULL,
  conversation_token TEXT,
  provider_message_id TEXT,
  attempts      TEXT,
  idempotency_key TEXT,
  error         TEXT,
  created_at    TEXT NOT NULL,
  updated_at    TEXT NOT NULL,
  UNIQUE (workspace_id, idempotency_key)
);

CREATE TABLE suppression (
  id            TEXT PRIMARY KEY,
  workspace_id  TEXT NOT NULL,
  environment_id TEXT NOT NULL,
  address       TEXT NOT NULL,
  reason        TEXT NOT NULL,
  source        TEXT,
  created_at    TEXT NOT NULL,
  UNIQUE (workspace_id, address)
);

-- Channel ------------------------------------------------------------------
CREATE TABLE channel (
  id            TEXT PRIMARY KEY,
  key           TEXT NOT NULL,
  workspace_id  TEXT NOT NULL,
  environment_id TEXT NOT NULL,
  kind          TEXT NOT NULL,
  name          TEXT,
  plugin        TEXT NOT NULL,
  plugin_version TEXT,
  config        TEXT,
  direction     TEXT NOT NULL DEFAULT 'bidirectional',
  credential_ref TEXT,
  status        TEXT NOT NULL DEFAULT 'stopped',
  health        TEXT,
  capabilities  TEXT,
  generation    INTEGER NOT NULL DEFAULT 1,
  created_at    TEXT NOT NULL,
  updated_at    TEXT NOT NULL,
  UNIQUE (workspace_id, environment_id, key)
);

CREATE TABLE channel_binding (
  id            TEXT PRIMARY KEY,
  workspace_id  TEXT NOT NULL,
  environment_id TEXT NOT NULL,
  channel_id    TEXT NOT NULL REFERENCES channel(id),
  session_id    TEXT NOT NULL REFERENCES agent_session(id),
  target        TEXT NOT NULL,
  direction     TEXT NOT NULL DEFAULT 'both',
  status        TEXT NOT NULL DEFAULT 'active',
  allowlist     TEXT,
  last_inbound_at TEXT,
  last_outbound_at TEXT,
  generation    INTEGER NOT NULL DEFAULT 1,
  created_at    TEXT NOT NULL,
  updated_at    TEXT NOT NULL,
  UNIQUE (channel_id, target)
);

-- 监督与审批 ---------------------------------------------------------------
CREATE TABLE supervision_policy (
  id            TEXT PRIMARY KEY,
  session_id    TEXT NOT NULL REFERENCES agent_session(id),
  workspace_id  TEXT NOT NULL,
  environment_id TEXT NOT NULL,
  enabled       INTEGER NOT NULL DEFAULT 0,
  classify_after_seconds INTEGER NOT NULL DEFAULT 300,
  max_nudges    INTEGER NOT NULL DEFAULT 5,
  escalate_on_hard_blocker INTEGER NOT NULL DEFAULT 1,
  notify_order  TEXT,
  modules       TEXT,
  classifier_enabled INTEGER NOT NULL DEFAULT 1,
  classifier_model TEXT,
  allow_resume_from_reply INTEGER NOT NULL DEFAULT 1,
  quiet_hours   TEXT,
  response_timeout TEXT,
  response_duplicate TEXT,
  nudge_append  TEXT,
  generation    INTEGER NOT NULL DEFAULT 1,
  created_at    TEXT NOT NULL,
  updated_at    TEXT NOT NULL,
  UNIQUE (session_id)
);

CREATE TABLE supervision_state (
  id            TEXT PRIMARY KEY,
  session_id    TEXT NOT NULL REFERENCES agent_session(id),
  workspace_id  TEXT NOT NULL,
  environment_id TEXT NOT NULL,
  held          INTEGER NOT NULL DEFAULT 0,
  episode_id    TEXT,
  nudge_count   INTEGER NOT NULL DEFAULT 0,
  last_report_sig TEXT,
  last_evaluated_at TEXT,
  completed_at  TEXT,
  completed_by  TEXT,
  completion_summary TEXT,
  completion_pending_turn_id TEXT,
  updated_at    TEXT NOT NULL,
  UNIQUE (session_id)
);

CREATE TABLE escalation (
  id            TEXT PRIMARY KEY,
  session_id    TEXT NOT NULL REFERENCES agent_session(id),
  workspace_id  TEXT NOT NULL,
  environment_id TEXT NOT NULL,
  kind          TEXT NOT NULL,
  status        TEXT NOT NULL DEFAULT 'open',
  resolution    TEXT,
  reason        TEXT,
  question      TEXT,
  token         TEXT,
  notifications TEXT,
  reply         TEXT,
  created_at    TEXT NOT NULL,
  updated_at    TEXT NOT NULL,
  resolved_at   TEXT
);

CREATE TABLE escalation_event (
  id            TEXT PRIMARY KEY,
  escalation_id TEXT NOT NULL REFERENCES escalation(id),
  workspace_id  TEXT NOT NULL,
  environment_id TEXT NOT NULL,
  type          TEXT NOT NULL,
  data          TEXT,
  created_at    TEXT NOT NULL
);

CREATE TABLE approval (
  id            TEXT PRIMARY KEY,
  session_id    TEXT NOT NULL REFERENCES agent_session(id),
  turn_id       TEXT,
  workspace_id  TEXT NOT NULL,
  environment_id TEXT NOT NULL,
  kind          TEXT NOT NULL,
  request       TEXT NOT NULL,
  status        TEXT NOT NULL DEFAULT 'pending',
  decided_by    TEXT,
  decided_at    TEXT,
  expires_at    TEXT NOT NULL,
  created_at    TEXT NOT NULL
);

-- 事件 / 订阅 / Outbox -----------------------------------------------------
CREATE TABLE event (
  id            TEXT PRIMARY KEY,
  seq           INTEGER NOT NULL,
  workspace_id  TEXT NOT NULL,
  environment_id TEXT NOT NULL,
  session_id    TEXT,
  turn_id       TEXT,
  type          TEXT NOT NULL,
  occurred_at   TEXT NOT NULL,
  data          TEXT,
  trace_id      TEXT,
  storage_ref   TEXT,
  UNIQUE (workspace_id, seq)
);

CREATE TABLE event_subscription (
  id            TEXT PRIMARY KEY,
  workspace_id  TEXT NOT NULL,
  environment_id TEXT NOT NULL,
  url           TEXT NOT NULL,
  event_types   TEXT NOT NULL,
  secret_ref    TEXT NOT NULL,
  status        TEXT NOT NULL DEFAULT 'active',
  failure_count INTEGER NOT NULL DEFAULT 0,
  last_error    TEXT,
  created_at    TEXT NOT NULL
);

CREATE TABLE outbox (
  id            TEXT PRIMARY KEY,
  workspace_id  TEXT NOT NULL,
  environment_id TEXT NOT NULL,
  kind          TEXT NOT NULL,
  subscription_id TEXT,
  event_id      TEXT NOT NULL,
  attempts      INTEGER NOT NULL DEFAULT 0,
  status        TEXT NOT NULL DEFAULT 'pending',
  next_attempt  INTEGER NOT NULL,
  lease_owner   TEXT,
  lease_expires_at INTEGER,
  created_at    TEXT NOT NULL,
  delivered_at  TEXT
);

-- 横切：幂等 / 审计 / 用量 / 凭据 / MCP ------------------------------------
CREATE TABLE idempotency (
  id            TEXT PRIMARY KEY,
  workspace_id  TEXT NOT NULL,
  environment_id TEXT NOT NULL,
  method        TEXT NOT NULL,
  path          TEXT NOT NULL,
  key           TEXT NOT NULL,
  body_hash     TEXT NOT NULL,
  response      TEXT,
  created_at    TEXT NOT NULL,
  expires_at    TEXT NOT NULL,
  UNIQUE (workspace_id, environment_id, method, path, key)
);

CREATE TABLE audit_log (
  id            TEXT PRIMARY KEY,
  workspace_id  TEXT NOT NULL,
  environment_id TEXT NOT NULL,
  surface       TEXT NOT NULL,
  actor         TEXT NOT NULL,
  action        TEXT NOT NULL,
  resource      TEXT,
  result        TEXT,
  ip            TEXT,
  user_agent    TEXT,
  request_id    TEXT,
  created_at    TEXT NOT NULL
);

CREATE TABLE usage_record (
  id            TEXT PRIMARY KEY,
  workspace_id  TEXT NOT NULL,
  environment_id TEXT NOT NULL,
  session_id    TEXT,
  day           TEXT NOT NULL,
  active_minutes INTEGER NOT NULL DEFAULT 0,
  turns         INTEGER NOT NULL DEFAULT 0,
  input_tokens  INTEGER NOT NULL DEFAULT 0,
  output_tokens INTEGER NOT NULL DEFAULT 0,
  cost_usd      REAL NOT NULL DEFAULT 0,
  emails        INTEGER NOT NULL DEFAULT 0,
  webhooks      INTEGER NOT NULL DEFAULT 0,
  channel_messages INTEGER NOT NULL DEFAULT 0,
  UNIQUE (workspace_id, environment_id, session_id, day)
);

CREATE TABLE credential (
  id            TEXT PRIMARY KEY,
  workspace_id  TEXT NOT NULL,
  environment_id TEXT NOT NULL,
  name          TEXT NOT NULL,
  alg           TEXT NOT NULL,
  key_id        TEXT NOT NULL,
  wrapped_dek   BLOB NOT NULL,
  nonce         BLOB NOT NULL,
  ciphertext    BLOB NOT NULL,
  aad           TEXT NOT NULL,
  version       INTEGER NOT NULL,
  status        TEXT NOT NULL DEFAULT 'active',
  created_at    TEXT NOT NULL,
  rotated_at    TEXT,
  last_used_at  TEXT,
  UNIQUE (workspace_id, environment_id, name, version)
);

CREATE TABLE config_resource (
  id            TEXT PRIMARY KEY,
  workspace_id  TEXT NOT NULL,
  environment_id TEXT NOT NULL,
  kind          TEXT NOT NULL,
  key           TEXT NOT NULL,
  name          TEXT,
  labels        TEXT,
  spec          TEXT NOT NULL,
  generation    INTEGER NOT NULL DEFAULT 1,
  source        TEXT NOT NULL,
  managed_by    TEXT NOT NULL,
  file_path     TEXT,
  file_hash     TEXT,
  updated_at    TEXT NOT NULL,
  UNIQUE (workspace_id, environment_id, kind, key)
);

CREATE TABLE config_snapshot (
  id            TEXT PRIMARY KEY,
  workspace_id  TEXT NOT NULL,
  environment_id TEXT NOT NULL,
  generation    INTEGER NOT NULL,
  hash          TEXT NOT NULL,
  actor         TEXT,
  surface       TEXT,
  applied_at    TEXT NOT NULL,
  UNIQUE (workspace_id, environment_id, generation)
);

CREATE TABLE mcp_token (
  id            TEXT PRIMARY KEY,
  workspace_id  TEXT NOT NULL,
  environment_id TEXT NOT NULL,
  session_id    TEXT NOT NULL,
  scope         TEXT NOT NULL,
  scopes        TEXT NOT NULL,
  expires_at    TEXT NOT NULL,
  created_at    TEXT NOT NULL,
  revoked_at    TEXT
);

-- §3 索引（热路径 / 去重 / 监督 / 审计）------------------------------------
CREATE INDEX idx_turn_queue ON turn (session_id, status, queued_at)
  WHERE status IN ('queued','running');
CREATE INDEX idx_turn_lease ON turn (lease_expires_at) WHERE status = 'running';
CREATE INDEX idx_trigger_due ON trigger (next_run_at) WHERE enabled = 1 AND completed = 0;
CREATE INDEX idx_trigger_lease ON trigger (lease_expires_at);
CREATE INDEX idx_trigger_run_lease ON trigger_run (lease_expires_at);
CREATE INDEX idx_outbox_due ON outbox (status, next_attempt) WHERE status IN ('pending','claimed');

CREATE INDEX idx_event_session_seq ON event (session_id, seq);
CREATE INDEX idx_event_type ON event (workspace_id, type, seq);

CREATE INDEX idx_webhook_dedup ON webhook_delivery (endpoint_id, dedup_key);
CREATE INDEX idx_idem_expiry ON idempotency (expires_at);
CREATE INDEX idx_mcp_token_session ON mcp_token (session_id) WHERE revoked_at IS NULL;

CREATE INDEX idx_escalation_open ON escalation (session_id, status)
  WHERE status IN ('open','notifying','awaiting_reply','nudged');
CREATE INDEX idx_supervision_episode ON supervision_state (session_id);

CREATE INDEX idx_audit_ws_time ON audit_log (workspace_id, created_at);
CREATE INDEX idx_usage_day ON usage_record (workspace_id, day);
