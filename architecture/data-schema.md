---
type: Architecture
title: "架构 · 持久化数据 schema"
description: "SQLite（WAL）DDL：表、列、索引、租约与迁移；映射 03 领域模型"
tags: [architecture, schema, sql]
status: stable
---

# 架构 · 持久化数据 schema

> 本文把 [03-domain-model.md](../docs/03-domain-model.md) 的资源实体落成 **SQLite（WAL）DDL**，作为 v1 单机默认持久层的可执行定义。规模化后端（Postgres）保持同表同列语义，仅替换类型与并发原语（[02 §10](../docs/02-architecture.md)）。DDL 是「资源 + 事件 + outbox + 队列租约」的单一写者模型：所有写入经 [resource-store.md](../detailed-design/resource-store.md) 的单事务串行化。

## 0. 约定

- **双作用域**：所有运行态资源表同时带 `workspace_id` 与 `environment_id`，查询强制双过滤；跨环境访问在存储层返回 `not_found`（不泄露存在性，[03 §2](../docs/03-domain-model.md)）。
- **标准列**：`id TEXT PRIMARY KEY`（带前缀 ULID，如 `sess_01J…`）、`workspace_id TEXT NOT NULL`、`environment_id TEXT NOT NULL`、`created_at`/`updated_at`（RFC 3339 文本，UTC）。
- **generation**：声明式资源（trigger/webhook/sender/channel/binding/session/pool）带 `generation INTEGER NOT NULL DEFAULT 1`，每次写递增，用于 CAS（[02 §5.2](../docs/02-architecture.md)）。
- **租约列**：队列/调度/outbox 表带 `lease_owner TEXT`、`lease_expires_at INTEGER`（Unix 秒），实现单写者下的「抢占 + 过期回收」（[05 §1](../docs/05-mechanisms.md)）。SQLite 用 `BEGIN IMMEDIATE`；Postgres 换 `SKIP LOCKED`，列语义不变。
- **时间**：统一存 UTC；`next_run_at`/`scheduled_for` 为 RFC 3339 文本以便按字典序比较。
- **大对象**：转录全文、附件、原始 JSON-RPC 只存 `storage_ref`（对象存储键），不进事件表（[03 §8](../docs/03-domain-model.md)）。
- **v1 只支持严格 JSON 配置**；SQLite 是本地持久层、非公共接口（[FR-ACC4](../docs/11-prd.md)）。

## 1. 实体 → 表映射

下表把 [03 §1](../docs/03-domain-model.md) 资源总览的每个实体映射到物理表；每张表在 §2 有对应 `CREATE TABLE`。

| 03 实体 | 表 | 主键/唯一键 | 备注 |
| --- | --- | --- | --- |
| WORKSPACE | `workspace` | id | 租户边界 |
| ENVIRONMENT | `environment` | id；unique(workspace_id, mode) | 运行模式隔离 |
| USER | `user_account` | id | 身份 |
| MEMBERSHIP | `membership` | unique(workspace_id, user_id) | 角色 |
| API_KEY | `api_key` | id；unique(prefix) | 只存哈希 |
| AGENT | `agent` | id；unique(workspace_id, environment_id, key) | 注册项 |
| PLUGIN | `plugin` | id；unique(workspace_id, environment_id, key) | 模块注册 |
| SESSION | `agent_session` | id；unique(workspace_id, environment_id, key) | 托管句柄 |
| TURN | `turn` | id；unique(session_id, idempotency_key) | 回合 |
| TRIGGER | `trigger` | id；unique(workspace_id, environment_id, key) | 触发器 |
| TRIGGER_RUN | `trigger_run` | id | 运行记录 |
| WEBHOOK_ENDPOINT | `webhook_endpoint` | id；unique(endpoint_key) | 入站端点 |
| WEBHOOK_DELIVERY | `webhook_delivery` | id；unique(endpoint_id, dedup_key) | 投递去重 |
| SENDER | `sender` | id；unique(workspace_id, environment_id, key) | 出站端点 |
| SENDER_POOL | `sender_pool` | id；unique(workspace_id, environment_id, key) | 池 |
| MESSAGE | `message` | id；unique(workspace_id, idempotency_key) | 出站消息 |
| SUPPRESSION | `suppression` | unique(workspace_id, address) | 邮件抑制 |
| CHANNEL | `channel` | id；unique(workspace_id, environment_id, key) | 通道 |
| CHANNEL_BINDING | `channel_binding` | id；unique(channel_id, target) | 绑定 |
| SUPERVISION_POLICY | `supervision_policy` | id；unique(session_id) | 监督策略 |
| SUPERVISION_STATE | `supervision_state` | unique(session_id) | 运行态 episode |
| ESCALATION | `escalation` | id；索引(session_id, status) | 升级 |
| ESCALATION_EVENT | `escalation_event` | id | 升级事件流 |
| APPROVAL | `approval` | id | 审批 |
| EVENT_SUBSCRIPTION | `event_subscription` | id | 客户回调 |
| EVENT | `event` | id；unique(workspace_id, seq) | 事件日志 |
| OUTBOX | `outbox` | id | 可靠外发 |
| IDEMPOTENCY | `idempotency` | unique(workspace_id, environment_id, method, path, key) | 幂等 |
| AUDIT_LOG | `audit_log` | id | 审计 |
| USAGE_RECORD | `usage_record` | unique(workspace_id, environment_id, session_id, day) | 用量 |
| CREDENTIAL | `credential` | id；unique(workspace_id, environment_id, name, version) | cred:// 密文 |
| CONFIG_RESOURCE | `config_resource` | unique(workspace_id, environment_id, kind, key) | db provider |
| CONFIG_SNAPSHOT | `config_snapshot` | unique(workspace_id, environment_id, generation) | db provider |
| MCP_TOKEN | `mcp_token` | id | 会话级 MCP token |

## 2. DDL

> 下面是有序迁移 `0001_init.sql` 的主体。每张运行态表都带 `workspace_id` + `environment_id`。

```sql
PRAGMA journal_mode = WAL;
PRAGMA foreign_keys = ON;

-- 身份与租户 --------------------------------------------------------------
CREATE TABLE workspace (
  id            TEXT PRIMARY KEY,          -- ws_...
  name          TEXT NOT NULL,
  plan          TEXT NOT NULL DEFAULT 'free', -- free|pro|enterprise
  data_region   TEXT,
  created_at    TEXT NOT NULL
);

CREATE TABLE environment (
  id            TEXT PRIMARY KEY,          -- env_...
  workspace_id  TEXT NOT NULL REFERENCES workspace(id),
  mode          TEXT NOT NULL,             -- dev|test|uat|prod
  name          TEXT NOT NULL,
  is_production INTEGER NOT NULL DEFAULT 0,
  data_region   TEXT,
  status        TEXT NOT NULL DEFAULT 'active', -- active|archived
  created_at    TEXT NOT NULL,
  UNIQUE (workspace_id, mode)
);

CREATE TABLE user_account (
  id            TEXT PRIMARY KEY,          -- usr_...
  email         TEXT NOT NULL,
  created_at    TEXT NOT NULL
);

CREATE TABLE membership (
  id            TEXT PRIMARY KEY,
  workspace_id  TEXT NOT NULL REFERENCES workspace(id),
  environment_id TEXT NOT NULL REFERENCES environment(id),
  user_id       TEXT NOT NULL REFERENCES user_account(id),
  role          TEXT NOT NULL,             -- owner|admin|operator|viewer
  created_at    TEXT NOT NULL,
  UNIQUE (workspace_id, user_id)
);

CREATE TABLE api_key (
  id            TEXT PRIMARY KEY,          -- key_...
  workspace_id  TEXT NOT NULL,
  environment_id TEXT NOT NULL,
  prefix        TEXT NOT NULL,             -- 展示前缀（前 8 位）
  hash          TEXT NOT NULL,             -- Argon2id
  scopes        TEXT NOT NULL,             -- JSON 数组
  expires_at    TEXT,
  last_used_at  TEXT,
  created_at    TEXT NOT NULL,
  UNIQUE (prefix)
);

-- Agent 与会话 -------------------------------------------------------------
CREATE TABLE agent (
  id            TEXT PRIMARY KEY,          -- agent_...
  key           TEXT NOT NULL,
  workspace_id  TEXT NOT NULL,
  environment_id TEXT NOT NULL,
  name          TEXT NOT NULL,
  adapter       TEXT NOT NULL,
  argv          TEXT NOT NULL,             -- JSON 数组
  cwd           TEXT,
  env_allow     TEXT,                      -- JSON 数组
  env_block     TEXT,                      -- JSON 数组
  auth_ref      TEXT,                      -- SecretRef
  capabilities  TEXT,                      -- JSON：最近握手快照
  access_mode   TEXT NOT NULL DEFAULT 'managed', -- managed|gateway|both
  status        TEXT NOT NULL DEFAULT 'available', -- available|unavailable|misconfigured
  last_error    TEXT,
  generation    INTEGER NOT NULL DEFAULT 1,
  created_at    TEXT NOT NULL,
  updated_at    TEXT NOT NULL,
  deleted_at    TEXT,                      -- P3 软删；保留 agent_session 历史
  UNIQUE (workspace_id, environment_id, key)
);

CREATE TABLE plugin (
  id            TEXT PRIMARY KEY,
  key           TEXT NOT NULL,
  workspace_id  TEXT NOT NULL,
  environment_id TEXT NOT NULL,
  kind          TEXT NOT NULL,             -- channel|notifier
  integration   TEXT NOT NULL DEFAULT 'process', -- builtin|source|process
  version       TEXT,
  protocol      TEXT,                      -- acp-channel/1 | acp-sentinel-notifier/1
  entrypoint    TEXT,                      -- JSON 数组
  platforms     TEXT,                      -- JSON 数组
  capabilities  TEXT,                      -- JSON
  config_schema TEXT,
  limits        TEXT,                      -- JSON
  status        TEXT NOT NULL DEFAULT 'available',
  enabled       INTEGER NOT NULL DEFAULT 1,
  generation    INTEGER NOT NULL DEFAULT 1,
  created_at    TEXT NOT NULL,
  updated_at    TEXT NOT NULL,
  UNIQUE (workspace_id, environment_id, key)
);

CREATE TABLE agent_session (
  id            TEXT PRIMARY KEY,          -- sess_...
  key           TEXT NOT NULL,
  workspace_id  TEXT NOT NULL,
  environment_id TEXT NOT NULL,
  agent_id      TEXT NOT NULL REFERENCES agent(id),
  name          TEXT,
  status        TEXT NOT NULL DEFAULT 'provisioning', -- provisioning|idle|running|waiting|suspended|failed|closed
  mode          TEXT NOT NULL DEFAULT 'managed',       -- managed|gateway
  wait_reason   TEXT,                                   -- ask_user|permission|channel_reply|supervision|empty
  runtime_node  TEXT,
  acp_session_id TEXT,
  workdir       TEXT,
  permission_policy TEXT NOT NULL DEFAULT 'approve-reads',
  supervision_enabled INTEGER NOT NULL DEFAULT 0,
  metadata      TEXT,                      -- JSON ≤ 4 KiB
  usage         TEXT,                      -- JSON 快照
  generation    INTEGER NOT NULL DEFAULT 1,
  created_at    TEXT NOT NULL,
  updated_at    TEXT NOT NULL,
  last_active_at TEXT,
  closed_at     TEXT,
  UNIQUE (workspace_id, environment_id, key)
);

CREATE TABLE turn (
  id            TEXT PRIMARY KEY,          -- turn_...
  session_id    TEXT NOT NULL REFERENCES agent_session(id),
  workspace_id  TEXT NOT NULL,
  environment_id TEXT NOT NULL,
  status        TEXT NOT NULL DEFAULT 'queued', -- queued|running|succeeded|failed|cancelled
  source        TEXT NOT NULL,             -- api|web|trigger|webhook|channel|email|supervision|supervision_reply|approval_reply
  input         TEXT,                      -- JSON {text, resources}
  output        TEXT,                      -- JSON {summary, stop_reason, usage}
  error         TEXT,                      -- JSON typed error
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
  id            TEXT PRIMARY KEY,          -- trg_...
  key           TEXT NOT NULL,
  workspace_id  TEXT NOT NULL,
  environment_id TEXT NOT NULL,
  name          TEXT,
  type          TEXT NOT NULL,             -- schedule|webhook|manual
  target        TEXT NOT NULL,             -- JSON {kind, session|agent, …}
  schedule      TEXT,                      -- JSON {cron|interval_seconds|at|delay, one_shot, concurrency}
  webhook_filter TEXT,                     -- JSON {endpoint, method, conditions[]}
  prompt_template TEXT,
  payload_mode  TEXT NOT NULL DEFAULT 'template_only',
  enabled       INTEGER NOT NULL DEFAULT 1,
  misfire_policy TEXT NOT NULL DEFAULT 'skip', -- skip|run_once|run_all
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
  id            TEXT PRIMARY KEY,          -- run_...
  trigger_id    TEXT NOT NULL REFERENCES trigger(id),
  workspace_id  TEXT NOT NULL,
  environment_id TEXT NOT NULL,
  session_id    TEXT,
  turn_id       TEXT,
  scheduled_for TEXT,
  catch_up      INTEGER NOT NULL DEFAULT 0,
  status        TEXT NOT NULL DEFAULT 'claimed', -- claimed|injected|succeeded|failed|skipped
  error         TEXT,
  lease_owner   TEXT,
  lease_expires_at INTEGER,
  created_at    TEXT NOT NULL,
  finished_at   TEXT
);

CREATE TABLE webhook_endpoint (
  id            TEXT PRIMARY KEY,          -- whk_...
  key           TEXT NOT NULL,
  workspace_id  TEXT NOT NULL,
  environment_id TEXT NOT NULL,
  name          TEXT,
  endpoint_key  TEXT NOT NULL,             -- URL 随机标识 32 bytes base62
  secret_ref    TEXT NOT NULL,             -- SecretRef（HMAC 密钥）
  secret_prev_ref TEXT,                    -- 轮换双读窗口：旧密钥（0002）
  secret_rotated_at TEXT,                  -- 轮换时间（0002）
  secret_prev_until TEXT,                  -- 旧密钥宽限截止，过期后仅新密钥（0002）
  allowed_methods TEXT,                    -- JSON 数组，默认 ["POST"]
  max_body_bytes INTEGER NOT NULL DEFAULT 1048576,
  signature_header TEXT NOT NULL DEFAULT 'X-ACP-Signature',
  timestamp_header TEXT NOT NULL DEFAULT 'X-ACP-Timestamp',
  dedup_window_seconds INTEGER NOT NULL DEFAULT 86400,
  rate_limit    TEXT,                      -- JSON
  ip_allowlist  TEXT,                      -- JSON 数组
  status        TEXT NOT NULL DEFAULT 'active', -- active|paused|disabled
  generation    INTEGER NOT NULL DEFAULT 1,
  created_at    TEXT NOT NULL,
  updated_at    TEXT NOT NULL,
  UNIQUE (endpoint_key)
);

CREATE TABLE webhook_delivery (
  id            TEXT PRIMARY KEY,          -- whd_...
  endpoint_id   TEXT NOT NULL REFERENCES webhook_endpoint(id),
  workspace_id  TEXT NOT NULL,
  environment_id TEXT NOT NULL,
  status        TEXT NOT NULL DEFAULT 'received', -- received|verified|rejected|duplicate|matched|no_match|failed
  dedup_key     TEXT NOT NULL,             -- X-ACP-Delivery > Idempotency-Key > sha256(body)
  request       TEXT,                      -- JSON（脱敏）method/path/headers/query/body 摘要
  signature_ok  INTEGER NOT NULL DEFAULT 0,
  matched_triggers TEXT,                   -- JSON 数组
  error         TEXT,
  received_at   TEXT NOT NULL,
  UNIQUE (endpoint_id, dedup_key)
);

-- Sender / Message ---------------------------------------------------------
CREATE TABLE sender (
  id            TEXT PRIMARY KEY,          -- snd_...
  key           TEXT NOT NULL,
  workspace_id  TEXT NOT NULL,
  environment_id TEXT NOT NULL,
  type          TEXT NOT NULL,             -- email|webhook
  name          TEXT,
  enabled       INTEGER NOT NULL DEFAULT 1,
  daily_limit   INTEGER,
  used_today    INTEGER NOT NULL DEFAULT 0, -- 日配额已用量（0003，行锁预留/补偿）
  reset_at      TEXT,                       -- 配额重置时刻（UTC 次日零点，0003）
  spec          TEXT NOT NULL,             -- JSON（含 credential_ref/secret_ref）
  status        TEXT NOT NULL DEFAULT 'active', -- active|verified|failed|disabled
  last_error    TEXT,
  generation    INTEGER NOT NULL DEFAULT 1,
  created_at    TEXT NOT NULL,
  updated_at    TEXT NOT NULL,
  UNIQUE (workspace_id, environment_id, key)
);

CREATE TABLE sender_pool (
  id            TEXT PRIMARY KEY,          -- pool_...
  key           TEXT NOT NULL,
  workspace_id  TEXT NOT NULL,
  environment_id TEXT NOT NULL,
  type          TEXT NOT NULL,
  sender_ids    TEXT NOT NULL,             -- JSON 数组
  policy        TEXT NOT NULL DEFAULT 'round_robin',
  weights       TEXT,
  fallback_sender_id TEXT,
  generation    INTEGER NOT NULL DEFAULT 1,
  created_at    TEXT NOT NULL,
  updated_at    TEXT NOT NULL,
  UNIQUE (workspace_id, environment_id, key)
);

CREATE TABLE message (
  id            TEXT PRIMARY KEY,          -- msg_...
  workspace_id  TEXT NOT NULL,
  environment_id TEXT NOT NULL,
  kind          TEXT NOT NULL,             -- email|webhook
  sender_id     TEXT REFERENCES sender(id),
  pool_id       TEXT REFERENCES sender_pool(id),
  status        TEXT NOT NULL DEFAULT 'accepted',
  target        TEXT NOT NULL,             -- JSON（按 kind）
  conversation_token TEXT,                 -- 仅 email
  provider_message_id TEXT,
  attempts      TEXT,                      -- JSON 数组 [{attempt,status,code,started_at,finished_at}]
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
  reason        TEXT NOT NULL,             -- hard_bounce|complaint|manual|unsubscribe
  source        TEXT,
  created_at    TEXT NOT NULL,
  UNIQUE (workspace_id, address)
);

-- Channel ------------------------------------------------------------------
CREATE TABLE channel (
  id            TEXT PRIMARY KEY,          -- chn_...
  key           TEXT NOT NULL,
  workspace_id  TEXT NOT NULL,
  environment_id TEXT NOT NULL,
  kind          TEXT NOT NULL,             -- telegram|slack|discord|wecom|lark|web|...
  name          TEXT,
  plugin        TEXT NOT NULL,
  plugin_version TEXT,
  config        TEXT,                      -- JSON（非机密）
  direction     TEXT NOT NULL DEFAULT 'bidirectional', -- bidirectional|outbound_only
  credential_ref TEXT,                     -- SecretRef
  status        TEXT NOT NULL DEFAULT 'stopped', -- running|stopped|failed
  health        TEXT,                      -- JSON
  capabilities  TEXT,                      -- JSON
  generation    INTEGER NOT NULL DEFAULT 1,
  created_at    TEXT NOT NULL,
  updated_at    TEXT NOT NULL,
  UNIQUE (workspace_id, environment_id, key)
);

CREATE TABLE channel_binding (
  id            TEXT PRIMARY KEY,          -- cbd_...
  workspace_id  TEXT NOT NULL,
  environment_id TEXT NOT NULL,
  channel_id    TEXT NOT NULL REFERENCES channel(id),
  session_id    TEXT NOT NULL REFERENCES agent_session(id),
  target        TEXT NOT NULL,             -- JSON（平台目标）
  direction     TEXT NOT NULL DEFAULT 'both', -- inbound|outbound|both
  status        TEXT NOT NULL DEFAULT 'active', -- active|paused|error
  allowlist     TEXT,                      -- JSON 数组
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
  notify_order  TEXT,                      -- JSON 数组
  modules       TEXT,                      -- JSON {detectors[],classifier,actions[],notifiers[]}
  classifier_enabled INTEGER NOT NULL DEFAULT 1,
  classifier_model TEXT,
  allow_resume_from_reply INTEGER NOT NULL DEFAULT 1,
  quiet_hours   TEXT,
  response_timeout TEXT,                   -- JSON
  response_duplicate TEXT,                 -- JSON
  nudge_append  TEXT,                      -- ≤ 2 KiB，白名单变量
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
  completed_by  TEXT,                      -- agent|human
  completion_summary TEXT,                 -- ≤ 2 KiB
  completion_pending_turn_id TEXT,
  updated_at    TEXT NOT NULL,
  UNIQUE (session_id)
);

CREATE TABLE escalation (
  id            TEXT PRIMARY KEY,          -- esc_...
  session_id    TEXT NOT NULL REFERENCES agent_session(id),
  workspace_id  TEXT NOT NULL,
  environment_id TEXT NOT NULL,
  kind          TEXT NOT NULL,             -- blocker|heartbeat|loop|question|permission
  status        TEXT NOT NULL DEFAULT 'open', -- open|notifying|awaiting_reply|nudged|resolved|expired|cancelled
  resolution    TEXT,                      -- completed|superseded|expired|cancelled|resolved
  reason        TEXT,
  question      TEXT,
  token         TEXT,                      -- HMAC 短 token
  notifications TEXT,                      -- JSON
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
  type          TEXT NOT NULL,             -- opened|notified|notify_failed|replied|resolved|expired
  data          TEXT,                      -- JSON
  created_at    TEXT NOT NULL
);

CREATE TABLE approval (
  id            TEXT PRIMARY KEY,          -- apr_...
  session_id    TEXT NOT NULL REFERENCES agent_session(id),
  turn_id       TEXT,
  workspace_id  TEXT NOT NULL,
  environment_id TEXT NOT NULL,
  kind          TEXT NOT NULL,             -- permission|escalation_decision|destructive_action
  request       TEXT NOT NULL,             -- JSON 工具名/参数摘要/风险/原始请求引用
  status        TEXT NOT NULL DEFAULT 'pending', -- pending|approved|denied|expired|cancelled
  decided_by    TEXT,
  decided_at    TEXT,
  expires_at    TEXT NOT NULL,             -- 默认 now+5min
  created_at    TEXT NOT NULL
);

-- 事件 / 订阅 / Outbox -----------------------------------------------------
CREATE TABLE event (
  id            TEXT PRIMARY KEY,          -- evt_...
  seq           INTEGER NOT NULL,          -- workspace 内单调
  workspace_id  TEXT NOT NULL,
  environment_id TEXT NOT NULL,
  session_id    TEXT,
  turn_id       TEXT,
  type          TEXT NOT NULL,
  occurred_at   TEXT NOT NULL,
  data          TEXT,                      -- JSON
  trace_id      TEXT,
  storage_ref   TEXT,
  UNIQUE (workspace_id, seq)
);

CREATE TABLE event_subscription (
  id            TEXT PRIMARY KEY,          -- sub_...
  workspace_id  TEXT NOT NULL,
  environment_id TEXT NOT NULL,
  url           TEXT NOT NULL,
  event_types   TEXT NOT NULL,             -- JSON 数组（精确/前缀）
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
  kind          TEXT NOT NULL,             -- callback|websocket|…
  subscription_id TEXT,
  event_id      TEXT NOT NULL,
  attempts      INTEGER NOT NULL DEFAULT 0,
  status        TEXT NOT NULL DEFAULT 'pending', -- pending|claimed|delivered|dead
  next_attempt  INTEGER NOT NULL,          -- Unix 秒（退避）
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
  response      TEXT,                      -- JSON 已存响应
  created_at    TEXT NOT NULL,
  expires_at    TEXT NOT NULL,
  UNIQUE (workspace_id, environment_id, method, path, key)
);

CREATE TABLE audit_log (
  id            TEXT PRIMARY KEY,
  workspace_id  TEXT NOT NULL,
  environment_id TEXT NOT NULL,
  surface       TEXT NOT NULL,             -- file|api|mcp|cli|ws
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
  day           TEXT NOT NULL,             -- YYYY-MM-DD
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
  alg           TEXT NOT NULL,             -- AES-256-GCM
  key_id        TEXT NOT NULL,
  wrapped_dek   BLOB NOT NULL,
  nonce         BLOB NOT NULL,
  ciphertext    BLOB NOT NULL,
  aad           TEXT NOT NULL,
  version       INTEGER NOT NULL,
  status        TEXT NOT NULL DEFAULT 'active', -- active|retiring|destroyed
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
  labels        TEXT,                      -- JSON
  spec          TEXT NOT NULL,             -- JSON
  generation    INTEGER NOT NULL DEFAULT 1,
  source        TEXT NOT NULL,             -- file|api|mcp
  managed_by    TEXT NOT NULL,             -- file|api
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
  scope         TEXT NOT NULL,             -- self|operator|admin
  scopes        TEXT NOT NULL,             -- JSON 数组
  expires_at    TEXT NOT NULL,
  created_at    TEXT NOT NULL,
  revoked_at    TEXT
);
```

## 3. 索引

```sql
-- 队列与调度热路径
CREATE INDEX idx_turn_queue ON turn (session_id, status, queued_at)
  WHERE status IN ('queued','running');
CREATE INDEX idx_turn_lease ON turn (lease_expires_at) WHERE status = 'running';
CREATE INDEX idx_trigger_due ON trigger (next_run_at) WHERE enabled = 1 AND completed = 0;
CREATE INDEX idx_trigger_lease ON trigger (lease_expires_at);
CREATE INDEX idx_trigger_run_lease ON trigger_run (lease_expires_at);
CREATE INDEX idx_outbox_due ON outbox (status, next_attempt) WHERE status IN ('pending','claimed');

-- 事件与读取游标
CREATE INDEX idx_event_session_seq ON event (session_id, seq);
CREATE INDEX idx_event_type ON event (workspace_id, type, seq);

-- 去重与唯一
CREATE INDEX idx_webhook_dedup ON webhook_delivery (endpoint_id, dedup_key);
CREATE INDEX idx_idem_expiry ON idempotency (expires_at);
CREATE INDEX idx_mcp_token_session ON mcp_token (session_id) WHERE revoked_at IS NULL;

-- 监督与升级
CREATE INDEX idx_escalation_open ON escalation (session_id, status)
  WHERE status IN ('open','notifying','awaiting_reply','nudged');
CREATE INDEX idx_supervision_episode ON supervision_state (session_id);

-- 审计 / 用量
CREATE INDEX idx_audit_ws_time ON audit_log (workspace_id, created_at);
CREATE INDEX idx_usage_day ON usage_record (workspace_id, day);
```

## 4. 迁移

- **线性编号**：`0001_init.sql`、`0002_xxx.sql`…；`schema_migrations(version INTEGER PRIMARY KEY, applied_at TEXT)` 记录已应用版本（[FR-ACC4](../docs/11-prd.md)：迁移门控，可回滚）。
- **只做加法**：新增列/表/索引；破坏性变更走新表 + 回填 + 切换，保留旧列 ≥ 1 个版本；对应 `/v2` 保留期（[11 §6.6](../docs/11-prd.md)）。
- **回滚**：每个迁移附 `-- rollback` 段或成对 down 迁移；`db migrate` 加锁、`db check` 校验完整性。
- **与配置对齐**：`file` provider 额外对账 `applied.json`（`key → {file_hash, generation, applied_at}`，见 [02 §5.2](../docs/02-architecture.md)）；`db` provider 的 `config_resource`/`config_snapshot` 即 §2 定义。

## 5. 关键不变量（对应 [03 §10](../docs/03-domain-model.md)）

- 唯一性由 DDL 保证：`turn(session_id, idempotency_key)`、`webhook_delivery(endpoint_id, dedup_key)`、`message(workspace_id, idempotency_key)`、`event(workspace_id, seq)`、`channel_binding(channel_id, target)`、`escalation` 同会话 open 唯一（部分索引 + 应用层校验）。
- 单活跃回合：`turn` 上对同一 `session_id` 至多一行 `status IN ('queued','running')` 的 `running`（应用层 + `BEGIN IMMEDIATE` 串行化）。
- 完成只经声明：`supervision_state.completed_at` 仅由完成声明写，`agent_session.status` 不变（[FR-SEN18](../docs/11-prd.md)）。
- 环境双过滤：每张运行态表都带 `environment_id`；存储层构造的 `WHERE` 永远含 `workspace_id = ? AND environment_id = ?`。

## 6. 验收判据

- **D1**：§1 映射表列出的每张表在 §2 有且仅有一个 `CREATE TABLE`。
- **D2**：所有运行态资源表（除 `workspace`/`user_account`）都含 `workspace_id` 和 `environment_id` 列。
- **D3**：`turn`/`trigger`/`trigger_run`/`outbox` 含 `lease_owner` + `lease_expires_at`；`event` 含 `seq` 且 `UNIQUE(workspace_id, seq)`。
- **D4**：每张高频查询表在 §3 有覆盖索引；`sqlite3 :memory: < 0001_init.sql` 零错误。
- **D5**：迁移线性可重放；在已迁移库上重复运行 `db migrate` 幂等（`schema_migrations` 去重）。
- **D6**：03 §10 的每条不变量在 §5 有落表映射（唯一键/部分索引/应用层校验）。
