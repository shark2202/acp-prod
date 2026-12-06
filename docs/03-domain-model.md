---
type: Domain Model
title: "03 · 领域模型"
description: "资源模型、状态机、事件分类与存储模型"
tags: [architecture, domain]
status: stable
---

# 03 · 领域模型

## 1. 资源总览

```mermaid
erDiagram
    WORKSPACE ||--o{ USER : has
    WORKSPACE ||--o{ API_KEY : has
    WORKSPACE ||--o{ ENVIRONMENT : stages
    WORKSPACE ||--o{ AGENT : registers
    WORKSPACE ||--o{ SESSION : owns
    AGENT ||--o{ SESSION : instantiates
    SESSION ||--o{ TURN : runs
    AGENT |o--o{ TRIGGER : targets
    SESSION |o--o{ TRIGGER : schedules
    SESSION ||--o{ CHANNEL_BINDING : binds
    SESSION ||--o| SUPERVISION : supervises
    SESSION ||--o{ APPROVAL : requests
    TRIGGER }o--|| WEBHOOK_ENDPOINT : "may consume"
    WEBHOOK_ENDPOINT ||--o{ WEBHOOK_DELIVERY : receives
    SUPERVISION ||--o{ ESCALATION : opens
    ESCALATION ||--o{ ESCALATION_EVENT : records
    SENDER_POOL ||--o{ SENDER : contains
    SENDER ||--o{ MESSAGE : emits
    CHANNEL ||--o{ CHANNEL_BINDING : serves
    WORKSPACE ||--o{ EVENT_SUBSCRIPTION : configures
    WORKSPACE ||--o{ EVENT : emits
```

每个资源都带 `workspace_id` **和 `environment_id`**（运行模式：dev/test/uat/prod）；对外 ID 使用带前缀的 ULID（如 `sess_01J...`），内部路径与自增键不暴露。ER 图为可读性省略 `environment` 边，但所有资源查询都强制双作用域过滤。v1 基线为单机 **file + SQLite**：JSON 文件承载声明式定义，SQLite（WAL）承载资源记录、事件与 outbox；Postgres 是规模化形态的等价后端，资源语义不变。

## 2. 身份与租户

### Workspace

| 字段 | 类型 | 说明 |
| --- | --- | --- |
| `id` | `ws_...` | 租户边界；所有查询强制过滤 |
| `name` | string | 展示名 |
| `plan` | enum | `free / pro / enterprise` |
| `data_region` | string | 数据驻留（企业版） |
| `created_at` | timestamp | |

### Environment（运行模式隔离边界）

| 字段 | 类型 | 说明 |
| --- | --- | --- |
| `id` | `env_...` | 环境边界 |
| `workspace_id` | `ws_...` | |
| `mode` | enum | `dev / test / uat / prod`（可扩展） |
| `name` | string | 展示名 |
| `is_production` | bool | prod 守卫：更严默认、独立凭据、额外审批 |
| `data_region` | string? | 可覆盖 workspace |
| `status` | enum | `active / archived` |
| `created_at` | timestamp | |

隔离规则（**硬边界**）：

- 每个资源同时属于一个 `(workspace_id, environment_id)`；所有查询强制双过滤，跨环境访问返回 **404**（不泄露存在性）。
- 环境之间**不共享**：数据库行/分区、对象存储前缀、密钥命名空间、runtime 节点池、API Key、MCP token、Webhook endpoint key、config root、generation 计数与 `applied.json`。
- API Key 与 MCP token 绑定到单一环境；dev 的 key 不能读 prod。
- 会话只在所属环境的 runtime 节点上运行，永不跨环境迁移或被接管。
- 默认部署即“一环境一部署”（见 [02-architecture.md](02-architecture.md) §11.3）；单实例托管多环境是可选形态，但逻辑隔离完全一致。
- 跨环境**提升**只通过显式 `config/export` + `config/apply`（dry-run + diff）进行；运行态（会话、回合、投递、消息、升级）**不提升**。

### User / Membership

| 角色 | 权限 |
| --- | --- |
| `owner` | 全部，含计费、删除工作区、管理成员 |
| `admin` | 管理资源、API Key、通道、发件器 |
| `operator` | 会话、触发器、Webhook、审批、升级处理 |
| `viewer` | 只读 |

### APIKey

| 字段 | 说明 |
| --- | --- |
| `id` | `key_...` |
| `prefix` | 前 8 位，用于展示与识别 |
| `hash` | Argon2id；明文只在创建时返回一次 |
| `scopes` | `sessions:read/write`, `triggers:*`, `webhooks:*`, `senders:*`, `messages:write`, `channels:*`, `supervision:*`, `events:read`, `admin:*` |
| `expires_at` | 可空 |
| `last_used_at` | 审计 |

交互式 CLI/TUI 登录使用 OIDC/邮箱魔法链接，换取短期 Bearer token；不使用浏览器 cookie。API 同样用 Bearer。两者共用同一授权模型。

## 3. Agent 与 Session

### Agent（注册项，不是进程）

| 字段 | 类型 | 说明 |
| --- | --- | --- |
| `id` | `agent_...` | |
| `key` | string | workspace 内稳定标识；配置文件用 `target.agent` 引用；不可变 |
| `name` | string | `claude`、`codex`、内部别名 |
| `adapter` | string | 内置 registry key 或自定义 |
| `argv` | string[] | 仅管理员可写；API 调用方不能传任意 argv |
| `cwd` | string | 默认工作目录（可被会话覆盖，但必须在允许根内） |
| `env_allow` | string[] | 允许继承/注入的环境变量名 |
| `env_block` | string[] | 显式屏蔽 |
| `auth_ref` | string | 凭据引用（加密存储），不在响应中返回明文 |
| `capabilities` | object | 最近一次握手探测到的能力快照 |
| `access_mode` | enum | `managed / gateway / both`；会话接入方式，默认 `managed`（见 [02 §3.7](02-architecture.md)） |
| `status` | enum | `available / unavailable / misconfigured` |
| `last_error` | string? | 最近一次启动/握手错误 |

**Agent Registry** 内置常见适配器的 argv 模板（`claude-acp`、`codex-acp`、`gemini`、`opencode`、`hermes acp`、`pi-acp`），但“内置”只表示名字与模板存在，不代表已安装或已认证。

#### Plugin（注册项，管理员维护）

| 字段 | 说明 |
| --- | --- |
| `key` | 唯一名；`Channel.plugin` 与 `SupervisionPolicy.modules.notifiers` 引用它 |
| `kind` | `channel / notifier`（Sentinel 只有 Notifier 可外部化） |
| `integration` | `builtin / source / process`（默认 `process`） |
| `version` | 语义版本（`builtin` 随二进制） |
| `protocol` | `process` 必填：`acp-channel/1` 或 `acp-sentinel-notifier/1` |
| `entrypoint` | `process` 的启动 argv（仅管理员可写） |
| `platforms` | channel 支持的平台 |
| `capabilities` | 能力声明（channel：inbound/outbound/threads/…；notifier：send/receive） |
| `config_schema` | 插件配置 schema 引用（不含 secret） |
| `limits` | `timeout_ms` / `max_memory_mb` |
| `status` | `available / unavailable / misconfigured` |
| `enabled` | 是否启用 |

模块有三种集成形态：`builtin`（随二进制）、`source`（Go 源码包构建期链接）、`process`（外置可执行进程）。三者都只允许管理员安装/注册；**MCP/agent 不能安装、卸载或改 `entrypoint`**，只能在已注册模块内通过 `supervision.json` 选择。

边界：Plugin 只承载两类外部实现——Channel，以及 Sentinel 的 **Notifier**（消息发/收）。detector/classifier/action 是 Kernel 内建模块，不是 Provider；只有 Notifier 跨越 Kernel 边界，接收有界 Notification 信封并返回 Delivery/Reply，无 DB/session 直连。详见 [05-mechanisms.md](05-mechanisms.md) §5.12。

### AgentSession（常驻会话）

| 字段 | 类型 | 说明 |
| --- | --- | --- |
| `id` | `sess_...` | 对外主键 |
| `key` | string | workspace 内稳定标识；配置文件（triggers/senders/bindings）用它引用会话；不可变 |
| `workspace_id` | `ws_...` | |
| `agent_id` | `agent_...` | |
| `name` | string | 用户可读名称 |
| `status` | enum | `provisioning / idle / running / waiting / suspended / failed / closed` |
| `mode` | enum | `managed / gateway`；会话起源——acp_prod 发起 `session/new` 或经 ACP 网关接管外部 client 的会话 |
| `wait_reason` | enum? | `ask_user / permission / channel_reply / supervision / empty` |
| `runtime_node` | string? | 当前持有进程的节点（不对外暴露） |
| `acp_session_id` | string? | agent 返回的 session id（内部） |
| `workdir` | string | 会话根目录（逻辑路径，不暴露宿主机绝对路径） |
| `permission_policy` | enum | `approve-all / approve-reads / deny-all` + per-tool 规则；默认 `approve-reads`（ephemeral 默认 `deny-all`） |
| `supervision_enabled` | bool | |
| `supervision_state` | object | 每会话监督 episode 状态（`held` / `nudge_count` / `last_report_sig` / `completed_at` 等，见 §7）；`completed_at` 非空表示当前 episode 已完成，完成**不是** `status` 值 |
| `metadata` | object | 调用方自定义，≤ 4 KiB |
| `usage` | object | tokens / cost / turns（最近一次快照） |
| `created_at / updated_at / last_active_at` | timestamp | |
| `closed_at` | timestamp? | |

**session_id 不外泄**：通道、邮件、第三方平台只拿 conversation token / thread anchor；它们不能直接寻址内部会话。

**声明与所有权（重要）**：AgentSession 是 acp_prod 的**托管句柄**，不是会话状态本体。底层 ACP 会话由 agent 创建并持有（`acp_session_id` 只是指针），对话/记忆在 agent 侧（[10 §14.2](10-acp-capabilities.md)：历史保留由实现决定）；acp_prod 持久化的是托管关系、生命周期、元数据与事件。**acp_prod 从不创建会话**：`mode=managed` 时向 agent 发起 `session/new` 请求（声明式来源 `sessions.json`，[14 §1](14-config-reference.md)：声明有而 DB 无则请求 session/new）；`mode=gateway` 时由外部 ACP client 经 ACP 网关发起、acp_prod 透传并托管（[02 §3.7](02-architecture.md)）。复用/恢复走 `session/resume`，失败明确报错不静默新建（[02 §3.3](02-architecture.md)）。`agent` 一经绑定不可热切。

### Turn

| 字段 | 类型 | 说明 |
| --- | --- | --- |
| `id` | `turn_...` | |
| `session_id` | `sess_...` | |
| `status` | enum | `queued / running / succeeded / failed / cancelled` |
| `source` | enum | `api / web / trigger / webhook / channel / email / supervision / supervision_reply / approval_reply` |
| `input` | object | `text` + 可选 `resources`（文件/图片引用） |
| `output` | string \| object | 最终 assistant 文本；历史/结构化输出可为 object（含 stop_reason、usage 等摘要） |
| `error` | object? | 类型化错误 |
| `idempotency_key` | string? | 唯一约束 `(session_id, idempotency_key)` |
| `queued_at / started_at / ended_at` | timestamp | |
| `trace_id` | string | 贯穿事件与日志 |

状态机简单：`queued → running → succeeded | failed | cancelled`。`waiting` 是**会话**状态，不是回合状态；一个回合结束后会话可以进入等待输入。

## 4. 自动化资源

### Trigger

| 字段 | 类型 | 说明 |
| --- | --- | --- |
| `id` | `trg_...` | |
| `target` | object | 执行目标：`{kind:"session", session:<key>}` 复用既有会话；`{kind:"ephemeral", agent:<key>, …}` 每次触发新建一次性会话（见下方目标语义） |
| `name` | string | |
| `type` | enum | `schedule / webhook / manual` |
| `schedule` | object? | `cron` / `interval_seconds` / `at` / `delay`（四选一）、`one_shot`、`concurrency`、`timezone`（仅展示） |
| `webhook_filter` | object? | 按 endpoint、path、method、JSONPath 条件过滤 |
| `prompt_template` | string | 注入的任务指令；服务端模板，不执行代码 |
| `payload_mode` | enum | `json_block / template_only / raw` |
| `enabled` | bool | |
| `misfire_policy` | enum | `skip / run_once / run_all`（`at` / `delay` 不允许 `run_all`） |
| `limits` | object | `max_runs`、`expires_at` |
| `state` | object | `last_run_at`、`next_run_at`、`scheduled_for`、`run_count`、`last_error`、`completed` |

Trigger 状态由 `enabled` + `state` 推导，不单独维护复杂状态机；一次性触发器执行后 `enabled=false` 且 `state.completed=true`。

**目标语义（`target`，二选一）**：

- `kind=session`：`session` 指向既有会话 key；每次触发向该会话注入一个回合，**会话持续存在**、受其 FIFO 单活跃限制。即“绑会话复用”。
- `kind=ephemeral`：`agent` 指向已注册 Agent 的 key；**每次触发**都 `session/new` 拉起一个全新一次性会话 → `session/prompt` → 按 `close_on_complete`（默认 `true`）`session/close`，跑完即弃、**不 resume**。可选 `workdir`（缺省取 agent `cwd`）、`permission_policy`（默认 `deny-all`，非交互 fail-closed）、`session_ttl_seconds`（默认 1800）、`retention_seconds`（默认 0，即随会话删除）。适合 webhook/批处理这类无状态单次任务。
- ephemeral 每次触发新建一个 agent 子进程，受 workspace 最大会话数、`max_resident_sessions` 与 trigger `concurrency`/`max_runs` 约束；超限按 `queue/skip/replace` 处理或返回 `429 quota_exceeded`/`queue_full`。
- ephemeral 会话默认不进入 Sentinel（短命无监督价值）；其事件仍带 `source=trigger` 与 ephemeral 标记。需要多轮或等待回复（channel、审批）的场景必须用 `kind=session`。

**时间调度语义（`schedule`，四选一）**：

- `cron`：5/6/7 字段，统一 UTC；周期触发。
- `interval_seconds`：固定间隔，> 0；首次等待一个间隔，不立即执行。
- `at`：一次性日历时间点，RFC 3339 UTC 到秒（如 `2026-12-01T09:00:00Z`）；**创建/更新时**必须是未来时间；apply 时 `state.next_run_at = state.scheduled_for = at`。启动对账遇到已过去的 `at` 不回滚配置，按 `misfire_policy` 处理。
- `delay`：一次性延迟（`90s` / `30m` / `2h` / `7d`，1s–365d，`d`=24h）；apply 提交时换算 `next_run_at = scheduled_for = now(UTC) + delay`，截到秒；**不因重启或重复 apply 重算**（同一 schedule 保持同一 `scheduled_for`）。
- `at` / `delay` 隐含 `one_shot=true`：执行一次后 `enabled=false`、`state.completed=true`；显式 `one_shot=false` 或 `misfire_policy=run_all` → 422 `invalid_schedule`。
- 错过：`skip`（默认）或 `run_once`；一次性触发不补跑多次。已完成的 one-shot 是终态；要再次执行就新建 trigger，或在触发前 `PATCH` `at` / `delay` 重新定时。

### WebhookEndpoint

| 字段 | 类型 | 说明 |
| --- | --- | --- |
| `id` | `whk_...` | |
| `name` | string | |
| `key` | string | URL 中的随机标识（32 bytes base62） |
| `secret` | string | 只写；创建/轮换时返回一次；存加密哈希/密文 |
| `allowed_methods` | string[] | 默认 `["POST"]` |
| `max_body_bytes` | int | 默认 1 MiB，上限 10 MiB |
| `signature_header` | string | 默认 `X-ACP-Signature` |
| `timestamp_header` | string | 默认 `X-ACP-Timestamp` |
| `dedup_window_seconds` | int | 默认 24h |
| `rate_limit` | object | 每 endpoint 每秒/每分钟 |
| `ip_allowlist` | string[]? | 可选 |
| `status` | enum | `active / paused / disabled` |

### WebhookDelivery

| 字段 | 说明 |
| --- | --- |
| `id` (`whd_...`) | 一次接收 |
| `endpoint_id` | |
| `status` | `received / verified / rejected / duplicate / matched / no_match / failed` |
| `request` | method、path、headers（脱敏）、query、body 摘要 + 原文引用 |
| `signature_ok` | bool |
| `matched_triggers` | string[] |
| `error` | 类型化错误 |
| `received_at` | |

唯一键：`(endpoint_id, idempotency_key)` 或 `(endpoint_id, provider_delivery_id)`，窗口内重复返回原 delivery。

## 5. Sender（出站投递）

Sender 是**出站投递抽象**，不只做邮件。v1 支持两类端点：

- `type=email`：通过 SMTP / ESP 发邮件，能接收回复并接回会话。
- `type=webhook`：向固定的外部 HTTPS 端点投递签名 JSON（客户系统、内部网关、告警平台）。这是“发出去”的通用出口，与入站 `WebhookEndpoint` 方向相反。

两类共享同一套幂等、配额、状态机、重试与审计；差异只在 `spec`。运行时只认 `Message`，由 Sender 决定怎么投递，因此新增投递类型是加一个 `type`，不是加一条执行路径。

### Sender

| 字段 | 说明 |
| --- | --- |
| `id` (`snd_...`) | |
| `type` | `email / webhook` |
| `name` | 展示名 |
| `enabled` | |
| `daily_limit` | 每发件器日配额（两类都适用） |
| `spec` | 按 `type` 取值，见下 |
| `status` | `active / verified / failed / disabled` |
| `last_error` | |

`spec`（type=email）：

| 字段 | 说明 |
| --- | --- |
| `provider` | `smtp / ses / sendgrid / mailgun / postmark / resend` |
| `from_email` / `from_name` | |
| `reply_to` | 可空 |
| `verified` | 域名/地址验证状态（SPF/DKIM/DMARC） |
| `can_receive` | 是否能处理回复（provider webhook / IMAP） |
| `credential_ref` | 加密凭据引用 |

`spec`（type=webhook）：

| 字段 | 说明 |
| --- | --- |
| `url` | 目标 HTTPS URL；创建后**固定**，改 URL 视为新端点（防 agent 中途改地址外传数据） |
| `method` | 默认 `POST` |
| `content_type` | 默认 `application/json` |
| `headers` | 静态头（如 `X-Env`），不含机密；机密走 `secret_ref` |
| `secret_ref` | 出站 HMAC 签名密钥引用；签名头 `X-ACP-Signature` |
| `timeout_seconds` | 默认 10，范围 1–60 |
| `retry_policy` | `{ max_attempts, backoff: exponential, retry_on: [timeout, 5xx, 429] }` |
| `allow_private_ip` | 默认 `false`；`true` 仅限单机/受信内网 |
| `expected_status` | 视为成功的状态码集合，默认 `2xx` |

### SenderPool

| 字段 | 说明 |
| --- | --- |
| `id` (`pool_...`) | |
| `type` | 池内 sender 必须同 `type`；不能把 email 与 webhook 混在一个池 |
| `sender_ids` | string[] |
| `policy` | `round_robin / weighted / least_used`（主要用于 email 配额分摊） |
| `weights` | 可选 |
| `fallback_sender_id` | 可选，必须同 `type` |

### Message（出站消息）

一张表承载两类投递；`kind` 与发送方 `type` 必须一致（在 API/MCP 层校验）。

| 字段 | 说明 |
| --- | --- |
| `id` (`msg_...`) | |
| `kind` | `email / webhook` |
| `sender_id` / `pool_id` | 二选一 |
| `status` | `accepted / reserved / sending / sent / delivered / retrying / failed / suppressed / duplicate / quota_exceeded / bounced / complained` |
| `target` | 按 `kind` 取值，见下 |
| `conversation_token` | 仅 email：回复路由用，不对收件人暴露内部 ID |
| `provider_message_id` | 投递方回执（email message id / 目标系统请求 id） |
| `attempts` | `[{ attempt, status, response_code, error, started_at, finished_at }]` |
| `idempotency_key` | `(workspace, idempotency_key)` 唯一 |
| `error` | 类型化错误 |
| `created_at / updated_at` | |

`target`（kind=email）：`to / cc / bcc`、`subject`、`html / text`（至少一个）、`attachments`（对象存储引用）。

`target`（kind=webhook）：`payload`（任意 JSON，≤ 256 KiB）、`headers`（每次覆写，可空）。

> 说明：`delivered` 对 email 表示 provider 确认送达；对 webhook 表示目标返回 2xx。`bounced / complained` 只对 email 有意义。webhook 的“回复”不经过 Sender 拉回，而是走入站 `WebhookEndpoint` → Trigger，天然复用 M2 的链路。

### Suppression

仅作用于 **email 目标地址**：`address`、`reason`（`hard_bounce / complaint / manual / unsubscribe`）、`created_at`、`source`。发送前强制检查；只有 `manual` 可被 API 显式移除。

webhook 端点的“抑制”是另一回事：它不是收件人名单，而是 **Sender 级出站策略**（固定 URL、`allow_private_ip`、域名 allowlist、SSRF 拒绝），见 [07-security-ops.md](07-security-ops.md)。

## 6. Channel

### Channel（账号/插件实例）

| 字段 | 说明 |
| --- | --- |
| `id` (`chn_...`) | |
| `kind` | `telegram / slack / discord / wecom / lark / web` 或自定义 |
| `name` | |
| `plugin` | 内置或自定义插件 key；自定义需管理员在 `plugins.json` 注册 |
| `plugin_version` | 期望插件版本（默认 `latest`；不兼容则 `failed`） |
| `config` | 插件非机密配置（结构由插件 `config_schema` 约束） |
| `direction` | `bidirectional / outbound_only` |
| `credential_ref` | 加密凭据 |
| `status` | `running / stopped / failed` |
| `health` | 最近一次心跳、错误 |
| `capabilities` | `attachments / threads / reactions / edit` 等 |

### ChannelBinding

| 字段 | 说明 |
| --- | --- |
| `id` (`cbd_...`) | |
| `channel_id` | |
| `session_id` | |
| `target` | 平台目标（chat_id / channel / thread），结构由 channel kind 决定 |
| `direction` | `inbound / outbound / both` |
| `status` | `active / paused / error` |
| `allowlist` | 允许的发送者（入站） |
| `last_inbound_at / last_outbound_at` | |

一个会话可以绑定多个通道（例如 Web + Slack）；一个通道目标同一时刻只绑定一个会话，避免“一条消息进两个 agent”。

## 7. 监督

### SupervisionPolicy（per session）

| 字段 | 默认 | 说明 |
| --- | --- | --- |
| `enabled` | false | 是否启用 |
| `classify_after_seconds` | 300 | 空闲多久后评估 |
| `max_nudges` | 5 | 催办上限，超过转升级 |
| `escalate_on_hard_blocker` | true | 硬阻塞立即升级 |
| `notify_order` | `["inbox", "callback"]` | 通知路由顺序：内置 notifier 名或已注册的 `kind=notifier` key |
| `modules` | 内置 | Sentinel 模块选择：`detectors[]` / `classifier` / `actions[]` 只能取内置名；`notifiers[]` 可为内置名或 `kind=notifier` key |
| `classifier_enabled` | true | 是否允许 LLM 分类 |
| `classifier_model` | 继承 | 可选独立小模型 |
| `allow_resume_from_reply` | true | 回复是否唤醒会话 |
| `quiet_hours` | null | 可选的免打扰窗口（升级仍记录，不发送） |
| `response_timeout` | 见下 | 响应超时识别：首 token 阈值、整回合阈值、动作 |
| `response_duplicate` | 见下 | 响应重复识别：相似度阈值、连续次数、动作 |

> **完成不是策略字段。** `SupervisionPolicy` 不包含完成开关；完成由显式声明（agent 经 `acp_session_complete`，或人经 API/CLI）产生，运行时写 `supervision_state` 并发 `supervision.completed`（见本节 Completion、[15 §7.1](15-pause-vs-done.md)）。`enabled` / `max_nudges` / `modules.actions` 只影响自动 nudge/escalate 判定。

### SupervisionState（per session，运行态）

| 字段 | 类型 | 说明 |
| --- | --- | --- |
| `held` | bool | 是否已暂停自动决策 |
| `episode_id` | string? | 当前监督 episode 的稳定 ID；新外部回合生成新 ID |
| `nudge_count` | int | 当前 episode 已提醒次数 |
| `last_report_sig` | string? | `hash(wait_reason + 归一化最后 assistant 文本)`，窗口去重 |
| `last_evaluated_at` | timestamp? | 上次评估时间 |
| `completed_at` | timestamp? | agent 声明完成的时间；非空表示当前 episode 已完成 |
| `completed_by` | enum? | `agent`（MCP 声明）/ `human`（API/CLI 声明） |
| `completion_summary` | string? | agent 提供的完成摘要（脱敏，≤ 2 KiB；入审计与事件摘要，不入通知） |
| `completion_pending_turn_id` | string? | 回合内声明、待该回合成功结束时应用的完成 |

约束：

- **episode 边界**：任何**外部来源**的新回合（`source ∈ {api, web, trigger, webhook, channel, email, supervision_reply, approval_reply}`）开启新 episode，清空 `completed_at` / `completion_pending_turn_id` / `nudge_count` / `last_report_sig`；`source=supervision` 的 nudge 回合不开启新 episode。
- **完成幂等**：同一 episode 内重复声明返回同一完成结果，不重复发事件。
- **完成不关闭会话**：完成的是当前监督 episode，不是 `AgentSession`。
- **运行态不入文件**：`supervision_state` 只落 DB，不写回 `sessions.json` / `supervision.json`（[14 §1/§10](14-config-reference.md)）。

### Anomaly（内嵌异常识别）

Sentinel 内建两类**确定性**异常检测，不依赖 LLM，作为 `session.parked` 之外的唤醒源：

| `kind` | 检测依据 | 默认阈值 | 默认动作 |
| --- | --- | --- | --- |
| `response_timeout` | 回合内首个内容增量耗时；或整回合墙钟耗时 | 首 token `first_token_seconds=120`；整回合 `turn_timeout_seconds=900`（检测阈值，须 ≤ supervisor `turn_timeout` = 30 min） | `session/cancel` + `escalate(blocker)` |
| `response_duplicate` | 本回合最终 assistant 文本与上一回合归一化后的相似度；或连续相同的工具调用序列 | `similarity_threshold=0.95`、`consecutive=2`、`max_repeats=3` | 先 `nudge`；超过 `max_repeats` 仍重复 → `escalate(loop)` |

阈值与动作落在 `SupervisionPolicy`；`enabled=false` 时只记事件不动作。命中产生 `anomaly.detected`，后续回合恢复正常产生 `anomaly.resolved`。

### Escalation

| 字段 | 说明 |
| --- | --- |
| `id` (`esc_...`) | |
| `session_id` | |
| `kind` | `blocker / heartbeat / loop / question / permission`（完成不是 escalation，见下方 Completion） |
| `status` | `open / notifying / awaiting_reply / nudged / resolved / expired / cancelled` |
| `resolution` | 解决原因：`completed`（agent 声明完成）/ `superseded`（新判定取代）/ …；仅在 `status=resolved / expired / cancelled` 时有值 |
| `reason` | 分类器/确定性规则的结论 |
| `question` | 对人展示的问题 |
| `token` | HMAC 短 token，用于回复关联；不出现在平台消息里超过必要范围 |
| `notifications` | 每个通知通道的投递记录与 thread anchor |
| `reply` | 人的回复（脱敏后） |
| `created_at / updated_at / resolved_at` | |

### Completion（agent 声明）

完成不是 Sentinel 的判定结果，也不是会话状态；它只来自显式完成声明（agent 经 MCP / 人经 API/CLI）。

- **完成声明入口**：MCP 工具 `acp_session_complete`（`surface=mcp`，scope `self`，风险 `low`，无 Approval）；等价 API `POST /v1/sessions/{id}/complete`（scope `supervision:*`，人可经 API/CLI 声明）。
- **只作用于本会话**：token 绑定 session；越权 404。
- **回合内声明**：记录 `completion_pending_turn_id`；该回合以 `succeeded` 结束时应用，`failed` / `cancelled` 时丢弃 pending，不完成。
- **非回合内声明**：会话为 `waiting` / `idle` 时立即应用。
- **应用动作**：写 `completed_at` / `completed_by`，发 `supervision.completed`（可带 `summary`），关闭当前 episode 的 open escalation（`resolution=completed`），不再 nudge/escalate。
- **与审批**：若 open escalation 是 `permission`（绑定 Approval），返回 `409 approval_pending`，不完成——完成声明不能代替审批。
- **不关闭会话**：完成的是当前监督 episode；下一次外部输入开启新 episode。
- **幂等**：同一 episode 重复调用返回同一结果，不重复发事件。
- **不可推断**：运行时不得从 `stop_reason=end_turn`、plan 未暴露、分类器输出或 NOOP 推断完成（[15 §0/§10](15-pause-vs-done.md)）。

### Approval

| 字段 | 说明 |
| --- | --- |
| `id` (`apr_...`) | |
| `session_id` / `turn_id` | |
| `kind` | `permission / escalation_decision / destructive_action` |
| `request` | 工具名、参数摘要、风险级别、agent 原始请求引用 |
| `status` | `pending / approved / denied / expired / cancelled` |
| `decided_by` / `decided_at` | 用户或系统策略 |
| `expires_at` | 默认 5 min |

## 8. 事件与订阅

### Event 信封

```json
{
  "id": "evt_01JABCD...",
  "seq": 918273,
  "workspace_id": "ws_01J...",
  "session_id": "sess_01J...",
  "turn_id": "turn_01J...",
  "type": "turn.output.delta",
  "occurred_at": "2026-11-30T10:31:22.123Z",
  "data": { "text": "…", "index": 42 },
  "trace_id": "tr_01J..."
}
```

- `seq` 在 workspace 内单调递增；SSE 的 `id:` 与 WS 的 `resume_from` 都是它（共用游标，可跨协议续传）。
- `data` 因类型而异；完整目录见 [contracts/event-catalog.md](../contracts/event-catalog.md)。
- 大对象（转录全文、附件、原始 JSON-RPC）不入事件，只放 `storage_ref`。
- 完成信号是 `supervision.completed`（`by=agent|human`），不是 `AgentSession.status`；完整目录见 [contracts/event-catalog.md](../contracts/event-catalog.md)。

### EventSubscription（客户回调）

| 字段 | 说明 |
| --- | --- |
| `id` (`sub_...`) | |
| `url` | HTTPS 回调地址 |
| `event_types` | 订阅的类型或前缀（如 `turn.*`） |
| `secret` | SecretResolver 引用（`env:`/`file:`），只写；响应只回引用，不落明文 |
| `status` | `active / paused / disabled` |
| `failure_count` / `last_error` | 连续失败进入死信 |

## 9. 审计与用量

- **AuditLog**：谁（user/api key）、对什么资源、做了什么、结果、IP、UA、request_id。只追加，可按 workspace 导出。
- **UsageRecord**：按 workspace / session / day 聚合活跃会话分钟、回合数、tokens、邮件数、webhook 投递数、通道消息数。计费与配额共用。
- **Quota**：workspace 级硬限制（最大会话、每日回合、每日邮件、最大并发）。超限返回 `429 quota_exceeded`，并给出 `retry_after`。

## 10. 关键不变量

1. 任何资源都属于且只属于一个 workspace；跨租户查询一律 404。
2. 任何回合都属于一个会话；任何会话同一时刻最多一个 active turn。
3. 任何通道绑定同一时刻只能指向一个会话；一个目标重复绑定会替换旧绑定并产生审计。
4. 任何升级记录在解决前保持 `open/awaiting_reply`；通知失败不回滚升级。
5. 任何 webhook delivery 都有唯一键；重复请求不产生第二个 delivery。
6. 任何出站消息（email/webhook）都在投递前完成配额预留（email 另查抑制名单、webhook 另查 URL 策略）；失败释放配额。
7. 对外永不暴露内部 session_id、宿主机路径、agent 原始 argv 中的密钥、完整环境变量。
8. 完成只由显式完成声明（MCP/API/CLI）产生；运行时不得从 `end_turn`、plan、分类器或 NOOP 推断完成。
9. 被监督方不能回复自己的升级、不能修改自己的监督策略；完成声明不能批准 permission。
8. 事件顺序只在会话内保证；跨会话消费者必须自己处理乱序。
