---
type: Reference
title: "14 · 配置项与环境变量全量参考"
description: "配置项与环境变量全量参考"
tags: [config, reference]
status: stable
---

# 14 · 配置项与环境变量全量参考

> 本文是**配置文件字段**与**环境变量**的穷举清单，回答“到底有哪些配置项、默认值是什么、从哪里读”。
> 三层事实源：结构以 [contracts/config-bundle.schema.json](../contracts/config-bundle.schema.json) 为准（机器可校验）；语义与冲突处理以 [09-config-and-mcp.md](09-config-and-mcp.md) 为准；接入口径以 [12-access-plane.md](12-access-plane.md) 为准。三者冲突时：**结构看 schema，语义看 09，接入看 12**。

约定：

- 文件名 snake_case 字段、严格 JSON（v1 不支持 YAML/TOML）；文件只放 `secret_ref` / `credential_ref` 引用，**永不出现明文密钥**。
- `version: 1` 是每个文件的必填版本位；升级走新版本号 + 迁移，不在原位改名。
- 一个 `environment`（dev / test / uat / prod）对应一份 `config_root`；跨环境只经 `config/export` + `config/apply`。

## 1. 文件清单与 schema 映射

| 文件 | schema `$def` | 承载资源 | 权威 | 说明 |
| --- | --- | --- | --- | --- |
| `acp_prod.json` | `GlobalConfig` | 全局默认 | 是（`file` provider） | workspace / environment / authority / deletion_policy / hot_reload / 运行时默认 |
| `agents.json` | `ItemsFile` → `AgentSpec` | Agent | 是（可选） | 管理员维护的 adapter 定义：`adapter` / `argv` / `cwd` / `access_mode` / `env_allow` / `env_block` / `auth_ref`；`id` / `status` 等运行态字段不入文件 |
| `senders.json` | `ItemsFile` → `EmailSenderSpec` \| `WebhookSenderSpec` | Sender | 是 | 出站投递抽象：email 与 outbound webhook |
| `sender-pools.json` | `ItemsFile` → `SenderPoolSpec` | SenderPool | 是 | 发件器池、选择策略、兜底 |
| `triggers.json` | `ItemsFile` → `TriggerSpec` | Trigger | 是 | schedule / webhook / manual 三类触发 |
| `webhooks.json` | `ItemsFile` → `WebhookEndpointSpec` | WebhookEndpoint | 是 | 入站 webhook 端点（与 Sender 的出站方向对称） |
| `channels.json` | `ItemsFile` → `ChannelSpec` | Channel | 是 | 通道实例（插件 + 凭据引用 + 方向） |
| `bindings.json` | `ItemsFile` → `ChannelBindingSpec` | ChannelBinding | 是 | 通道 ↔ 会话 ↔ 平台目标 |
| `plugins.json` | `PluginsFile` → `PluginSpec` | Plugin | 是（管理员） | 插件注册：channel 与 Sentinel 模块（detector/classifier/notifier/action）；不对 agent 暴露 |
| `supervision.json` | `SupervisionFile` | SupervisionPolicy | 是 | 默认策略 + per-session 覆盖（Sentinel） |
| `sessions.json` | `ItemsFile` → `SessionSpec` | AgentSession（托管句柄） | 是（可选） | 声明要托管的 **managed** 会话（agent 绑定 + 固有配置）；底层 ACP 会话由 agent 持有；gateway 会话运行时产生、不入本文件 |

运行时事实（delivery、escalation、message、event、turn、audit、`supervision_state`）**不在文件里**，只落 SQLite/对象存储。

- **可选与缺失**：除 `acp_prod.json` 外，所有文件均可缺失；缺失或 `"items": []` 表示该资源集合为空，不报错。
- **权限**：含 `secret_ref` / `credential_ref` / `auth_ref` 的文件 0600，其余 0644；目录 0750。

### `sessions.json`（`SessionSpec`）

声明**要托管的会话**，而不是会话状态本身——底层 ACP 会话由 agent 创建并持有，acp_prod 只持久化托管句柄（`acp_session_id` 指针、生命周期、元数据、事件）。`agent` 是绑定，不可热切（换 agent = 另一个 acp-server，原底层会话不存在，必丢上下文 → `config_conflict`；agent 不可热切）。

| 字段 | 类型 / 枚举 | 默认 | 必填 | 说明 |
| --- | --- | --- | --- | --- |
| `agent` | Key | — | 是 | 绑定的 Agent key（须已注册） |
| `workdir` | string | — | 否 | 工作目录；API 缺省取服务进程绝对 cwd（真实 ACP 要求非空绝对路径） |
| `permission_policy` | `approve-all` \| `approve-reads` \| `deny-all` | `approve-reads` | 否 | 会话权限**基线**；per-tool 细规则经 API 设置，不在声明式文件里 |
| `supervision.enabled` | boolean | `false` | 否 | 是否纳入 Sentinel（默认关）；生效需与 `supervision.json` 的 `enabled` 同时为 true |
| `supervision.policy_ref` | Key | — | 否 | 引用 `supervision.json` 的 per-session key；缺省用 `defaults` |
| `enabled` | boolean | `true` | 否 | `false`：应不存在，reconciler 关闭会话（`closed`），保留记录与审计 |
| `metadata` | object | — | 否 | 调用方自定义 |

运行态（`id`/`status`/`usage`/`acp_session_id`/`supervision_state`（含 `completed_at`）/转录）**不入本文件**，由运行时写入 DB 且不写回。本文件**只声明 managed 会话**；`gateway` 模式（外部 ACP client 经网关创建，见 [02 §3.7](02-architecture.md)）的会话在运行时产生、**不出现在本文件**。acp_prod **从不创建会话**——reconciler `ensure`：声明有而 DB 无 → 向绑定的 agent 发起 `session/new` 请求（会话由 agent 创建并持有，acp_prod 只托管句柄）；属性漂移 → `workdir`/`permission_policy` 在安全点更新，`agent` 变更报 `config_conflict`；声明删除 / `enabled=false` → 关闭会话。

## 2. 通用信封与 Item

所有 `ItemsFile`：

| 字段 | 类型 | 必填 | 说明 |
| --- | --- | --- | --- |
| `version` | const `1` | 是 | 文件格式版本 |
| `items` | array\<Item\> | 是 | 资源数组 |

每个 `Item`：

| 字段 | 类型 | 必填 | 说明 |
| --- | --- | --- | --- |
| `key` | string | 是 | workspace 内唯一、不可变的稳定标识；文件间用它互引；`^[a-z0-9][a-z0-9._-]{0,62}$` |
| `name` | string | 否 | 展示名，可改 |
| `labels` | object\<string,string\> | 否 | 选择器 / 分组 |
| `spec` | object | 是 | 资源定义，字段与 API 请求体一致（snake_case） |

## 3. `acp_prod.json`（GlobalConfig）全量

| 字段 | 类型 / 枚举 | 默认 | 必填 | 说明 |
| --- | --- | --- | --- | --- |
| `version` | const `1` | — | 是 | 文件版本 |
| `workspace` | string | — | 否 | 工作区标识（与部署一致） |
| `environment` | `dev` \| `test` \| `uat` \| `prod` | — | 否 | 本 config_root 所属环境；一环境一份 |
| `authority` | `file_authoritative` \| `db_authoritative` | `file_authoritative` | 否 | 选择 ConfigProvider 预设（`file` / `db`）；能力见 [02 §5.2.6](02-architecture.md)（与运行环境无关） |
| `deletion_policy` | `orphan` \| `delete` | `orphan` | 否 | 文件删除 item 时的默认行为 |
| `hot_reload.enabled` | boolean | `true` | 否 | 运行中应用配置变更；`false` 时 file provider 不 Watch，仅显式 apply 生效 |
| `hot_reload.debounce_ms` | integer 50–5000 | `500` | 否 | 文件监听防抖 |
| `hot_reload.poll_interval_seconds` | integer 1–300 | `30` | 否 | 规模化模式 worker 收敛兜底轮询 |
| `hot_reload.writeback` | const `atomic` | `atomic` | 否 | `file` provider 下的回写策略 |
| `defaults` | object | `{}` | 否 | 运行时默认值，见 §3.1 |

### 3.1 `defaults.*` 运行时默认（v1 规范集合）

这些值不在 schema 里逐字段约束（`defaults` 允许扩展），但被 supervisor / ingress / ws / retention 读取；等价环境变量见 §13。

| `defaults` 键 | 默认 | 说明 |
| --- | --- | --- |
| `supervisor.idle_ttl_seconds` | `900` | 空闲回收进程；会话记录/句柄保留可 resume（底层对话状态在 agent 侧） |
| `supervisor.max_lifetime_seconds` | `43200` | 最长存活；到期在回合间重建 |
| `supervisor.max_resident_sessions` | 节点配置 | 超过后按 LRU 淘汰空闲会话 |
| `supervisor.max_queue_depth` | `32` | 会话级队列上限 |
| `supervisor.turn_timeout_seconds` | `1800` | 单回合上限（Sentinel 的 `turn_timeout_seconds=900` 须 ≤ 此值） |
| `supervisor.cancel_grace_seconds` | `5` | cancel 后等待 stop reason |
| `supervisor.initialize_timeout_seconds` | `15` | ACP 握手 |
| `supervisor.session_setup_timeout_seconds` | `30` | `session/new` / `resume` / `load` |
| `supervisor.crash_backoff_initial_ms` | `1000` | 连续崩溃退避起点 |
| `supervisor.crash_backoff_max_ms` | `60000` | 连续崩溃退避上限 |
| `events.retention_days` | `30` | 事件日志保留 |
| `outbox.purge_after_hours` | `168` | 已投递 outbox 清理窗口 |
| `idempotency.ttl_hours` | `24` | 幂等键窗口 |
| `ingress.max_body_bytes` | `1048576` | webhook body 上限（可被 endpoint 覆盖） |
| `ingress.timestamp_tolerance_seconds` | `300` | 入站时间戳容差（±5 min） |
| `ingress.default_rate_per_second` | `50` | 每 endpoint 默认限流 |
| `ws.max_buffer_events` | `2000` | 每连接出站缓冲（条） |
| `ws.max_buffer_bytes` | `4194304` | 每连接出站缓冲（字节） |
| `ws.replay_window_seconds` | `300` | 断线续传回放窗口 |
| `ws.replay_max_events` | `10000` | 续传回放上限，超出发 `resync` |
| `ws.heartbeat_seconds` | `15` | 心跳间隔 |
| `ws.pong_timeout_seconds` | `30` | 无 pong 摘除连接 |
| `ws.inbound_cmd_rate_per_second` | `50` | 每连接入站命令限速 |
| `http.rate_limit_per_second` | `100` | 每凭据 HTTP 限流 |
| `pagination.default_limit` | `20` | 列表默认 |
| `pagination.max_limit` | `100` | 列表上限 |

### 3.2 `agents.json`（可选，管理员维护）

Agent 是注册项，不是进程；文件用统一 `ItemsFile` 信封，`Item.key` 即 Agent key（`target.agent` / `sessions.agent` 引用它）。`argv` 只允许管理员写；API 调用方不能传任意 argv。完整资源字段见 [03-domain-model.md](03-domain-model.md) §3。

```json
{
  "version": 1,
  "items": [
    {
      "key": "claude",
      "name": "Claude Code",
      "spec": {
        "adapter": "claude-acp",
        "argv": ["claude-code-acp"],
        "cwd": "/workspaces",
        "access_mode": "managed",
        "env_allow": ["PATH", "HOME"],
        "env_block": ["AWS_*"],
        "auth_ref": "env:CLAUDE_API_KEY"
      }
    }
  ]
}
```

| 字段 | 类型 / 枚举 | 默认 | 必填 | 说明 |
| --- | --- | --- | --- | --- |
| `key`（Item） | Key | — | 是 | Agent key；workspace 内唯一、不可变 |
| `name`（Item） | string | — | 否 | 展示名（claude / codex / …） |
| `spec.adapter` | string | — | 是 | 内置 registry key 或自定义 |
| `spec.argv` | string[] | — | 是 | 启动命令；受 `env_allow` / `env_block` 约束 |
| `spec.cwd` | string | — | 否 | 默认工作目录（须在允许根内） |
| `spec.access_mode` | `managed` \| `gateway` \| `both` | `managed` | 否 | 会话接入方式；含 `gateway` 才对外暴露 ACP 网关端点（[02 §3.7](02-architecture.md)） |
| `spec.env_allow` | string[] | — | 否 | 允许继承/注入的环境变量名 |
| `spec.env_block` | string[] | — | 否 | 显式屏蔽 |
| `spec.auth_ref` | SecretRef | — | 否 | 凭据引用（不返回明文） |

`id`（`agent_...`）、`capabilities`、`status`、`last_error` 是服务端/运行态字段，由运行时维护，**不入文件**（[03 §3](03-domain-model.md)）。

## 4. `senders.json`

### 4.1 `EmailSenderSpec`（`type=email`）

| 字段 | 类型 / 枚举 | 默认 | 必填 | 说明 |
| --- | --- | --- | --- | --- |
| `type` | const `email` | — | 是 | 判别位 |
| `provider` | `smtp` \| `ses` \| `sendgrid` \| `mailgun` \| `postmark` \| `resend` | — | 否 | 投递通道 |
| `from_email` | string(email) | — | 否 | 发件地址 |
| `from_name` | string | — | 否 | 发件显示名 |
| `reply_to` | string(email) | — | 否 | 回复地址 |
| `credential_ref` | SecretRef | — | 否 | 供应商凭据引用（见 §11） |
| `daily_limit` | integer ≥0 | — | 否 | 每日发送上限 |
| `can_receive` | boolean | `false` | 否 | 是否接收入站回复 |

### 4.2 `WebhookSenderSpec`（`type=webhook`，出站方向）

| 字段 | 类型 / 枚举 | 默认 | 必填 | 说明 |
| --- | --- | --- | --- | --- |
| `type` | const `webhook` | — | 是 | 判别位 |
| `url` | string(uri, `https://`) | — | 是 | 出站端点 |
| `method` | `POST` \| `PUT` \| `PATCH` | `POST` | 否 | 请求方法 |
| `content_type` | string | `application/json` | 否 | 内容类型 |
| `headers` | object\<string,string\> | — | 否 | 静态头（不含机密） |
| `secret_ref` | SecretRef | — | 是 | 出站 HMAC 签名密钥引用 |
| `timeout_seconds` | integer 1–60 | `10` | 否 | 请求超时 |
| `retry_policy` | RetryPolicy | — | 否 | 见 §4.3 |
| `allow_private_ip` | boolean | `false` | 否 | 仅受信内网 / 单机可开 |
| `expected_status` | integer[100–599] | 2xx | 否 | 视为成功的状态码集合 |

### 4.3 `RetryPolicy`

| 字段 | 类型 / 枚举 | 默认 | 说明 |
| --- | --- | --- | --- |
| `max_attempts` | integer 1–20 | `5` | 最大尝试 |
| `backoff` | `exponential` \| `linear` | `exponential` | 退避方式 |
| `retry_on` | (`timeout` \| `5xx` \| `429`)[] | — | 可重试条件 |

## 5. `sender-pools.json`（`SenderPoolSpec`）

| 字段 | 类型 / 枚举 | 默认 | 必填 | 说明 |
| --- | --- | --- | --- | --- |
| `type` | `email` \| `webhook` | — | 是 | 池内 type 必须一致 |
| `sender_keys` | Key[] (min 1) | — | 是 | 池内 sender 的 key |
| `policy` | `round_robin` \| `weighted` \| `least_used` | `round_robin` | 否 | 选择策略 |
| `weights` | object\<Key, number≥0\> | — | 否 | `weighted` 时的权重 |
| `fallback_sender_key` | Key | — | 否 | 兜底 sender |

## 6. `triggers.json`（`TriggerSpec`）

| 字段 | 类型 / 枚举 | 默认 | 必填 | 说明 |
| --- | --- | --- | --- | --- |
| `target.kind` | `session` \| `ephemeral` | — | 是 | 复用会话 / 每次 new 一次性会话 |
| `target.session` | Key | — | 条件 | `kind=session` 必填：既有会话 key |
| `target.agent` | Key | — | 条件 | `kind=ephemeral` 必填：Agent key |
| `target.workdir` | string | — | 否 | ephemeral 工作目录；缺省取 agent `cwd` |
| `target.permission_policy` | `approve-all` \| `approve-reads` \| `deny-all` | `deny-all` | 否 | ephemeral 权限；非交互默认拒绝 |
| `target.session_ttl_seconds` | integer ≥1 | `1800` | 否 | ephemeral 存活上限 |
| `target.close_on_complete` | boolean | `true` | 否 | ephemeral 跑完即关闭 |
| `target.retention_seconds` | integer ≥0 | `0` | 否 | 关闭后保留时长 |
| `type` | `schedule` \| `webhook` \| `manual` | — | 是 | 触发来源 |
| `schedule.cron` | string | — | 条件 | 与 `interval_seconds` / `at` / `delay` 四选一 |
| `schedule.interval_seconds` | integer ≥1 | — | 条件 | 与 `cron` / `at` / `delay` 四选一 |
| `schedule.at` | string（RFC 3339 UTC，秒） | — | 条件 | 一次性时间点（如 `2026-12-01T09:00:00Z`）；必须为未来时间 |
| `schedule.delay` | string（`1s`–`365d`，`d`=24h） | — | 条件 | 一次性延迟（`90s` / `30m` / `2h` / `7d`）；apply 时换算成 UTC `next_run_at` |
| `schedule.one_shot` | boolean | `false` | 否 | 一次性；`at` / `delay` 隐含 `true`，显式 `false` 非法 |
| `schedule.concurrency` | `queue` \| `skip` \| `replace` | `queue` | 否 | 会话忙时策略 |
| `schedule.misfire_policy` | `skip` \| `run_once` \| `run_all` | `skip` | 否 | 错过策略（`at` / `delay` 仅允许 `skip` / `run_once`） |
| `schedule.timezone` | string（IANA） | `UTC` | 否 | 仅用于展示下次时间；调度计算始终 UTC |
| `webhook_filter.endpoint` | Key | — | 条件 | 指向 `webhooks.json` 的 endpoint key |
| `webhook_filter.method` | string | — | 否 | 方法过滤 |
| `webhook_filter.conditions[]` | {`path`, `equals`} | — | 否 | JSONPath 等值过滤 |
| `prompt_template` | string | — | 是 | 注入回合的模板 |
| `payload_mode` | `json_block` \| `template_only` \| `raw` | `json_block` | 否 | payload 注入方式 |
| `limits.max_runs` | integer ≥1 | `1000`（agent 自建时） | 否 | 最大运行次数；agent 自建不可无限 |
| `limits.expires_at` | string(date-time) | `now+30d`（agent 自建时） | 否 | 过期时间；agent 自建不可无限 |
| `enabled` | boolean | `true` | 否 | 是否启用 |

> **一次性调度（`at` / `delay`）**：`at` 存 UTC 时间点到秒，创建/更新时必须是未来；`delay` 在 apply 提交时物化为 `state.scheduled_for = state.next_run_at = now(UTC) + delay`，截到秒，**不因重启或重复 apply 重算**。启动对账遇到已过去的 `at` 按 `misfire_policy` 处理，不回滚配置。两者执行一次后 `enabled=false`、`state.completed=true`；已完成的 one-shot 是终态，要再次执行就新建 trigger 或提前 `PATCH` 重新定时。

> **自建触发器预算**：通过 MCP/API 由 agent 创建的 trigger 由服务端填充 `max_runs` / `expires_at` 默认值；连续自触发达到预算后自动停用并发 `trigger.paused_budget`，需 operator 重新启用。`acp_trigger_run` 受每会话自触发速率限制（默认 30 次/分钟，超限 429 `rate_limited`；[09 §5.4](09-config-and-mcp.md)、[08 R31](08-risks-and-decisions.md)）。

## 7. `webhooks.json`（`WebhookEndpointSpec`）

| 字段 | 类型 / 枚举 | 默认 | 必填 | 说明 |
| --- | --- | --- | --- | --- |
| `allowed_methods` | string[] | `["POST"]` | 否 | 允许的方法 |
| `secret_ref` | SecretRef | — | 是 | 入站 HMAC 校验密钥引用 |
| `dedup_window_seconds` | integer ≥0 | `86400` | 否 | 去重窗口 |
| `rate_limit.per_second` | integer ≥1 | — | 否 | 每 endpoint 限流 |
| `max_body_bytes` | integer ≥0 | `1048576` | 否 | body 上限，超限 413 |
| `enabled` | boolean | `true` | 否 | 是否启用 |

## 8. `channels.json`（`ChannelSpec`）

| 字段 | 类型 / 枚举 | 默认 | 必填 | 说明 |
| --- | --- | --- | --- | --- |
| `kind` | string | — | 是 | 平台类型（slack / telegram / discord / matrix / web …；开放字符串） |
| `plugin` | string | — | 否 | 插件 key（默认按 kind 选择内置插件；见 §10.2） |
| `plugin_version` | string | `latest` | 否 | 期望插件版本；不兼容则 channel `failed` |
| `config` | object | — | 否 | 插件非机密配置（结构由插件 `config_schema` 约束） |
| `credential_ref` | SecretRef | — | 否 | 平台凭据引用（见 §13.9） |
| `direction` | `bidirectional` \| `outbound_only` | `bidirectional` | 否 | 不支持入站的平台显式标 `outbound_only` |

## 9. `bindings.json`（`ChannelBindingSpec`）

| 字段 | 类型 / 枚举 | 默认 | 必填 | 说明 |
| --- | --- | --- | --- | --- |
| `channel` | Key | — | 是 | 指向 `channels.json` |
| `session` | Key | — | 是 | 绑定的会话 |
| `target` | object | — | 是 | 平台目标（chat_id / channel / thread），结构由 channel kind 决定 |
| `direction` | `inbound` \| `outbound` \| `both` | `both` | 否 | 绑定方向 |
| `allowlist` | string[] | — | 否 | 允许访问的用户/群标识 |

## 10. `supervision.json`（`SupervisionFile` / `SupervisionPolicy`）

文件级：

| 字段 | 类型 | 必填 | 说明 |
| --- | --- | --- | --- |
| `version` | const `1` | 是 | 文件版本 |
| `defaults` | SupervisionPolicy | 否 | 默认策略 |
| `sessions` | object\<Key, SupervisionPolicy\> | 否 | per-session 覆盖 |

`SupervisionPolicy`：

| 字段 | 类型 / 枚举 | 默认 | 说明 |
| --- | --- | --- | --- |
| `enabled` | boolean | `false` | 是否启用 Sentinel（默认关，显式开启） |
| `classify_after_seconds` | integer ≥0 | `300` | park 后多久进入分类 |
| `max_nudges` | integer ≥0 | `5` | 最大提醒次数 |
| `escalate_on_hard_blocker` | boolean | `true` | 硬阻塞是否立即升级 |
| `notify_order` | string[]（内置名或 `kind=notifier` key） | `["inbox","callback"]` | 通知路由顺序；未知项 apply 拒绝 |
| `modules` | object | 内置 | Sentinel 模块选择：`detectors[]` / `classifier` / `actions[]` 仅内置，`notifiers[]` 可含插件（见 §10.2）；未知或非法模块整份拒绝 |
| `nudge_append` | string | 空 | 固定信封后追加文本；仅白名单变量纯替换、无表达式/代码、UTF-8 ≤2 KiB；未知变量/超长/控制字符写入拒绝 |
| `classifier_enabled` | boolean | `true` | 是否允许 LLM 分类（关闭则模糊停车一律 NOOP） |
| `classifier_model` | string | 继承 | 可选独立小模型；缺省复用会话模型 |
| `allow_resume_from_reply` | boolean | `true` | 人的回复是否唤醒会话 |
| `quiet_hours` | object \| null | `null` | 免打扰窗口 `{start,end,timezone}`（`HH:MM`、IANA 时区）；升级仍记录不发送，窗口结束后汇总发送 |
| `response_timeout.enabled` | boolean | `true` | 响应超时识别（确定性，不调 LLM） |
| `response_timeout.first_token_seconds` | integer ≥1 | `120` | 首内容增量超时 |
| `response_timeout.turn_timeout_seconds` | integer ≥1 | `900` | 整回合超时（≤ supervisor `turn_timeout`） |
| `response_timeout.action` | `notify` \| `cancel` \| `escalate` | `escalate` | 命中动作 |
| `response_duplicate.enabled` | boolean | `true` | 响应重复识别（确定性，不调 LLM） |
| `response_duplicate.similarity_threshold` | number 0–1 | `0.95` | 相似度阈值 |
| `response_duplicate.consecutive` | integer ≥2 | `2` | 连续重复次数 |
| `response_duplicate.max_repeats` | integer ≥2 | `3` | 最大重复 |
| `response_duplicate.action` | `nudge` \| `cancel` \| `escalate` | `escalate` | 命中动作 |

> **完成不是配置项。** `supervision.json` 没有 completion 开关；完成由显式声明（agent 经 MCP 工具 `acp_session_complete`，或人经 API/CLI `POST /v1/sessions/{id}/complete`）产生，运行时写 `supervision_state.completed_at` 并发 `supervision.completed`。完成声明独立于分类器与 `modules.actions`；`enabled` / `max_nudges` 只影响自动 nudge/escalate。

### 10.1 完成声明（运行时状态，非配置）

| 项 | 说明 |
| --- | --- |
| MCP 工具 | `acp_session_complete`（scope `self`，风险 `low`，无 Approval） |
| API | `POST /v1/sessions/{id}/complete`（scope `supervision:*`） |
| 持久化 | `supervision_state.episode_id` / `completed_at` / `completed_by` / `completion_summary` / `completion_pending_turn_id` |
| 事件 | `supervision.completed`（`by=agent` 或 `human`，可带 `summary`） |
| 与策略 | 不是 Sentinel 的自动判定；不受 `modules.actions`、分类器影响；`enabled` / `max_nudges` 只管自动 nudge/escalate |
| 与 escalation | 应用时关闭当前 episode 的 open escalation（`resolution=completed`）；open `permission` 升级返回 `409 approval_pending` |
| 与状态 | 不是 `AgentSession.status` 值；不关闭会话，下一次外部输入开启新 episode |
| 文件面 | 运行态字段不入 `supervision.json`，也不写回文件（[03 §7](03-domain-model.md)、[15 §7.1](15-pause-vs-done.md)） |

### 10.2 模块注册（`plugins.json`）与 Sentinel 模块

`plugins.json`（管理员维护；agent 不可安装/卸载/改 `entrypoint`）：

| 字段 | 类型 | 必填 | 说明 |
| --- | --- | --- | --- |
| `version` | const `1` | 是 | 文件版本 |
| `plugins[]` | PluginSpec[] | 是 | 插件注册项 |

`PluginSpec`：

| 字段 | 类型 / 枚举 | 必填 | 说明 |
| --- | --- | --- | --- |
| `key` | string | 是 | 唯一名；`channels.json.plugin` 或 `supervision.modules.notifiers` 引用 |
| `kind` | `channel` \| `notifier` | 是 | 模块类型（Sentinel 只有 notifier 可外部化） |
| `integration` | `builtin` \| `source` \| `process` | 否 | 集成形态，默认 `process`；`builtin` 随二进制、`source` 为 Go 源码包、`process` 为外置进程 |
| `name` | string | 否 | 展示名 |
| `version` | string | 是 | 语义版本（`builtin` 随二进制） |
| `min_runtime_version` | string | 否 | 运行时最低版本；不满足时模块 `failed` |
| `protocol` | string | `process` 必填 | `acp-channel/1` 或 `acp-sentinel-notifier/1` |
| `entrypoint` | string[] | `process` 必填 | 启动 argv（管理员写；API/agent 不可改）；`builtin`/`source` 忽略 |
| `platforms` | string[] | 否 | channel 支持的平台 |
| `capabilities` | object | 否 | 能力声明（inbound/outbound/threads/…；notifier 另含 `send`/`receive`） |
| `config_schema` | string | 否 | 插件配置 schema 引用（不含 secret） |
| `limits.timeout_ms` | integer | 否 | 单次调用超时 |
| `limits.max_memory_mb` | integer | 否 | 进程内存上限 |
| `enabled` | boolean | 否 | 默认 `true` |

Sentinel `modules`（写在 `SupervisionPolicy`）：

| 键 | 类型 | 默认 | 说明 |
| --- | --- | --- | --- |
| `detectors` | string[] | `["response_timeout","response_duplicate"]` | 内置确定性检测器；**只接受内置名** |
| `classifier` | string | `builtin` | 内置分类器；**不接受插件**，仅模型可配 |
| `notifiers` | string[] | `["inbox","callback"]` | 通知器；内置名或 `plugins.json` 的 `kind=notifier` 插件 |
| `actions` | string[] | `["nudge","cancel","escalate","resolve"]` | 内置动作；**不允许**包含 `approval.decide`，不接受插件 |

规则：模块 `key` 用点分隔命名空间（如 `acme.oncall`），须符合 `^[a-z0-9][a-z0-9._-]{0,62}$`（**不含冒号**）；`supervision.modules.*` 的值必须等于某个内置名，`notifiers` 另可等于 `plugins.json` 的 `kind=notifier` key；`detectors`/`classifier`/`actions` 引用未知或插件名 → apply 时整份拒绝；`entrypoint` 只能管理员配置且仅 `integration=process` 使用；`builtin`/`source` 与 Kernel 同进程，只有 `process` 需要进程隔离。

#### Sentinel Notifier 端口契约（Kernel / Notifier）

Kernel 拥有策略/状态/执行；**唯一外部端口是 notifier**——消息发/收。完整语义见 [05-mechanisms.md](05-mechanisms.md) §5.12。只有 `kind=notifier` 的插件接受此契约：

| `kind` | `protocol` | 出站 | 入站 | 出站返回 | 约束 |
| --- | --- | --- | --- | --- | --- |
| `notifier` | `acp-sentinel-notifier/1` | `Send(Notification)` | `ReplySink(Reply)`（notifier 主动交给 Kernel） | `Delivery{status,provider_message_id?,thread_anchor?,error?}` | `notification_id` 幂等、只收发、不改状态 |

`Notification` 信封字段（详见 §5.12.4）：`notification_id`、`escalation_id`、`text`（≤4KiB）、`target`、`reply_token?`、`thread_anchor?`、`created_at`；总大小 ≤16 KiB，**不含** `session_id`/密钥/绝对路径。

补充规则：

- `process` notifier 的 `capabilities` 应声明 `send`/`receive` 与支持的 `envelope_schema_version`；握手不匹配 → 模块 `failed`。`builtin`/`source` 的 `capabilities` 在编译期/构造时确定，无需握手。
- **配置分层**：`SupervisionPolicy`（阈值、`modules` 选择、`notify_order`）是 Kernel 配置；notifier 插件 `config` 是传输配置，按该插件 `config_schema` 校验、不含 secret（secret 走 `SecretRef`）。
- Notifier 无状态、无 DB/session 直连、不解释 `reply_token`；超时/失败统一走 fail-safe（见 [05-mechanisms.md](05-mechanisms.md) §5.12.5）。

## 10.1 `pricing.json`（用量定价表，可选）

用途：把 agent 上报的 token 用量换算成货币成本。**未上报 token 或未配置单价时不给金额**（返回 `cost_status=unreported_tokens|no_pricing|invalid_pricing`，`cost_usd=null`），绝不把“未上报”记成 0 或编造金额。

配置位置（二选一，均**不在** `ACP_PROD_CONFIG_ROOT` 之下）：

- `ACP_PROD_PRICING_JSON`：内联 JSON，或以 `{` 开头以外的值视为文件路径；
- `ACP_PROD_PRICING_FILE`：价目表文件的绝对/相对路径（推荐）。

> 不要把 `pricing.json` 放进 `ACP_PROD_CONFIG_ROOT`：该目录下所有文件都会被当作平台配置文档解析，会以 `config_invalid: missing kind` 启动失败（已由测试覆盖：`LoadPricing` 明确不读取 config root）。

schema：

```json
{
  "prices": {
    "provider/model": {
      "input_per_mtok": 1.0,
      "output_per_mtok": 2.0,
      "cached_input_per_mtok": 0.5,
      "currency": "USD",
      "source": "https://provider.example/pricing",
      "fetched_at": "2026-12-18"
    },
    "*": { "input_per_mtok": 0, "output_per_mtok": 0, "currency": "USD", "source": "internal", "fetched_at": "2026-12-18" }
  }
}
```

- 查表顺序：`provider/model` → `model` → `*`。
- 校验：单价不得为负；`currency`、`source`、`fetched_at` 必填；非法 JSON/缺字段 → `cost_status=invalid_pricing` 并带 `pricing_error`（读取降级，不崩溃）。
- `context_tokens` 来自 ACP `usage_update`（上下文占用），与计费 token 分开记录，不参与金额计算。

## 11. `SecretRef` 语法与解析

配置文件、API 负载、导出与 MCP 响应里**永不出现明文密钥**；只出现对密钥的**引用**。`secret_ref`（webhook HMAC / 签名等密钥）与 `credential_ref`（sender / channel 供应商凭据）共用同一 `#/$defs/SecretRef` 语法。

### 11.1 语法

| 形如 | 值从哪里来 | 约束 |
| --- | --- | --- |
| `env:NAME` | 运行时进程环境变量 `NAME` | `NAME` 匹配 `[A-Za-z_][A-Za-z0-9_]*` |
| `file:/abs/path` | 绝对路径文件的内容 | 绝对路径、无空白；必须是常规文件；权限 0600（group/other 位为 0）；属主为运行时 uid |
| `cred://<credential_id>` | 加密凭据库（DB） | `credential_id` 匹配 `[A-Za-z0-9._-]+` |

- 三种形态**自描述、互斥**：解析严格按 scheme 进行，不靠“猜后端”。文件内容即密钥本身（UTF-8，去末尾换行），不做 JSON / 多字段解析。
- `secret_ref` 与 `credential_ref` 是同一机制的两种命名，区别只在语义（前者通常是 HMAC/签名密钥，后者通常是供应商/平台凭据）。

### 11.2 解析后端与 `ACP_PROD_SECRET_BACKEND`

- `env:` / `file:` / `cred://` 的**读取**始终按各自 scheme，不需要额外配置。
- `ACP_PROD_SECRET_BACKEND`（默认 `auto`）只决定**系统自管密钥**（系统生成、或经 API 以明文一次性提交、需要落盘的）默认存到哪里：
  - `auto`：单机（未设 `ACP_PROD_POSTGRES_DSN`）→ `file`，写到 `<$ACP_PROD_STATE_DIR>/secrets/<credential_id>`（0600）；规模化 → `cred`。
  - `file` / `cred`：显式指定自管后端。
  - `env`：不自管、不落盘；要求调用方只提供 `env:` 引用；若某功能必须由系统生成密钥，则**显式失败**并提示改用 `file`/`cred`（不把密钥塞进进程环境）。
- 切换后端**不影响已有引用的解析**（旧引用继续按自身 scheme 可读），只影响新写入。

### 11.3 `cred://` 加密凭据库

- 存放：`credentials` 表（见 [12-access-plane.md](12-access-plane.md) §5.3），一行一个凭据版本；只存**密文 + 元数据**，永不存明文。
- **信封加密**：每个凭据一个随机 DEK（AES-256-GCM）；DEK 由 KEK 包裹后存储——单机 KEK 为本地主密钥文件 `<$ACP_PROD_STATE_DIR>/master.key`（0600，首次启动生成）；规模化/托管 KEK 为 KMS，密钥由 `ACP_PROD_KMS_KEY_ID` 指定。
- 密文 AEAD 的 AAD 绑定 `workspace_id | environment_id | credential_id | version`，防止密文跨租户 / 跨环境 / 跨版本被掉包复用。
- 字段：`id, workspace_id, environment_id, name, alg, key_id, wrapped_dek, nonce, ciphertext, aad, version, status, created_at, rotated_at, last_used_at`。
- 写入：只接受**明文一次**（创建 / 轮换时），立即加密落库；此后所有读路径（API / MCP / 导出）只返回元数据与布尔 `present`（当前是否存在可解析的值：`true` 表示有 `status=active` 且可解密的密文，`false` 表示缺失 / 已销毁 / 解密失败），不回明文。
- 轮换：写新 `version`（新 DEK + 新 nonce，`status=active`），旧版本转 `retiring`，保留到双密钥窗口结束再 `destroy`；读取总取 active（与 [07](07-security-ops.md) §2.3 的双密钥 / “新增后停用旧值”一致）。

### 11.4 解析生命周期与失败语义

- 解析发生在**使用点**（验签、发信、通道登录、token 签名），不在加载配置时全量解引用。
- 缓存：进程内按引用缓存已解析值，TTL 默认 60s；收到 `config.applied` 的 generation 递增或凭据轮换事件时立即失效重建。
- 失败 = **fail closed**：
  - `env:` 变量缺失 / 为空、`file:` 不存在 / 非常规文件 / 权限过宽、`cred://` 不存在 / 已销毁 / 解密失败 → 该操作显式失败；错误只报**引用名**（如 `secret_unresolved: env:FOO`），绝不回落明文、空串或默认值。
  - 启动即需要的密钥（如 `ACP_PROD_TOKEN_SIGNING_KEY`）解析失败 → 拒绝启动（fail closed），打印引用名与原因。
  - 运行期按需密钥（如某 endpoint 的验签 secret）失败 → 该请求 / 投递失败并记事件与审计，服务其余部分继续。

### 11.5 两条注入路径

- **仅运行时**（webhook HMAC、SMTP、sender 签名、通道凭据）：只在服务进程内解析使用，**永不进入 agent 进程**。
- **agent 凭据**：在 `session/new` 前解析，经 `ACP_AGENT_ENV_JSON` / 进程环境注入 agent 子进程。值会进入 agent 的环境，必须排除在 argv、日志、事件之外，并在适配矩阵里说明“agent 及其工具可读自身 env”。这与禁用 ACP 认证方法一致（[08 ADR-024](08-risks-and-decisions.md)）。

### 11.6 不泄漏不变量

- 明文密钥不进 argv、日志、事件、WS/SSE、outbox、导出、错误信息。
- API / MCP 对引用只返回值**是否存在**（即 §11.3 的布尔 `present`）与元数据（backend、version、`last_used_at`、`status`），不返回值。
- 系统生成的 webhook HMAC secret **只在创建 / 轮换时返回一次**；此后文件与 API 只见 `secret_ref`。
- `config/export` 默认脱敏；`include_secret_refs=true` 也只导出引用名（仍不含值）。
- 含引用的配置文件权限 0600、目录 0750；引用本身也视作敏感（泄露前缀与命名可推断拓扑）。
- `env:` 的固有弱点：同 uid 进程可读 `/proc/<pid>/environ` 或等价机制，故敏感部署优先 `file:`（0600）或 `cred://`。

## 12. 引用关系与校验

| 引用方 | 字段 | 目标 |
| --- | --- | --- |
| Trigger | `target.session`（复用）/ `target.agent`（ephemeral） | 会话 key / Agent key |
| Trigger | `webhook_filter.endpoint` | `webhooks.json` item key |
| ChannelBinding | `channel` | `channels.json` item key |
| ChannelBinding | `session` | Session key |
| SenderPool | `sender_keys[]` / `fallback_sender_key` | `senders.json` item key |
| SupervisionFile | `sessions.<key>` | Session key |

apply 时做**引用完整性校验**：悬空引用整份拒绝（进 `.rejected/`）；文件删除 item 后，被引用方按 `deletion_policy` 处理（默认 `orphan` + `file_missing`）。

## 13. 环境变量全量清单

### 13.0 规则与优先级

- 优先级：**CLI flag > 环境变量 > profile > `acp_prod.json` 的 `defaults` > 内置默认**。
- 环境变量只用于**引导、部署差异、非普适开关**；凡是 per-resource 的配置放文件/API，不放 env。
- 机密**不直接写进配置文件**；文件用 `secret_ref` 的 `env:NAME` 指向本节的凭据变量，运行时按需读取。
- 命名：运行时统一 `ACP_PROD_*`；供应商/平台凭据沿用其原生名（如 `SLACK_BOT_TOKEN`），通过 `secret_ref`/`credential_ref` 引用。
- 未知 `ACP_PROD_*` 变量：忽略并记一次告警；已废弃变量见发布说明。

### 13.1 运行时与进程

| 变量 | 默认 | 说明 |
| --- | --- | --- |
| `ACP_PROD_CONFIG_ROOT` | 空（未配置；v1 `cmd/server`） | 配置文件目录（含 `*.json` 与 `.acp-prod/`）；空时读取 `configured=false`，validate/apply 返回 501 |
| `ACP_PROD_ENV` | 取自 `acp_prod.json.environment` | `dev`/`test`/`uat`/`prod`，必须与 token 绑定一致 |
| `ACP_PROD_WORKSPACE` | 取自配置 | 工作区 |
| `ACP_PROD_AUTHORITY` | `file_authoritative` | 覆盖 ConfigProvider 预设（谨慎） |
| `ACP_PROD_LISTEN` | `127.0.0.1:8080` | API / WS 监听地址（单机默认只回环） |
| `ACP_PROD_DATA_DIR` | `${ACP_PROD_CONFIG_ROOT}/.acp-prod/data` | 转录 / 附件根 |
| `ACP_PROD_STATE_DIR` | `${ACP_PROD_CONFIG_ROOT}/.acp-prod` | `applied.json`、`file_hash`、`conflicts/`、`rejected/` |
| `ACP_PROD_PID_FILE` | 无 | 守护进程 PID 文件 |
| `ACP_PROD_LOG_LEVEL` | `info` | `debug`/`info`/`warn`/`error` |
| `ACP_PROD_LOG_FORMAT` | `json` | `json`/`text` |
| `ACP_PROD_TZ` | `UTC` | 仅展示；cron 计算仍以 UTC 为准 |
| `ACP_PROD_GRACEFUL_SHUTDOWN_SECONDS` | `30` | 排空等待 |

### 13.2 存储

| 变量 | 默认 | 说明 |
| --- | --- | --- |
| `ACP_PROD_DB` | `.acp-prod/acp.db`（相对 cwd） | SQLite 文件（`-wal`/`-shm` 同目录） |
| `ACP_PROD_DB_BUSY_TIMEOUT_MS` | `5000` | 忙等待 |
| `ACP_PROD_DB_JOURNAL_MODE` | `wal` | 固定 WAL（只读，勿改） |
| `ACP_PROD_DB_SYNCHRONOUS` | `full` | 固定 `full`（只读，勿改） |
| `ACP_PROD_POSTGRES_DSN` | 无 | 规模化模式启用 Postgres |
| `ACP_PROD_OBJECT_STORAGE_URL` | 无 | 转录/附件/审计对象存储 |
| `ACP_PROD_OBJECT_STORAGE_BUCKET` | 无 | 桶名 |

### 13.3 认证与密钥

| 变量 | 默认 | 说明 |
| --- | --- | --- |
| `ACP_PROD_BOOTSTRAP_ADMIN_TOKEN` | 无 | 首次启动创建 owner 的一次性引导 token；启动后应清除 |
| `ACP_PROD_TOKEN_SIGNING_KEY` | 无 | 短期 token / ticket 签名（`secret_ref: env:`） |
| `ACP_PROD_API_SCOPES` | `admin:*` | 服务端主 token 的 scopes（逗号分隔）；自定义插件安装/启动仍要求 admin |
| `ACP_PROD_SECRET_BACKEND` | `auto` | 系统自管凭据存放后端（`env`/`file`/`cred`/`auto`；已有引用按 scheme 解析、不受影响，见 §11.2） |
| `ACP_PROD_KMS_KEY_ID` | 无 | 凭据库 KEK 的 KMS 密钥（规模化/托管；见 §11.3；单机用本地主密钥文件） |

API Key 本身在运行时经 API 管理，**不**由环境变量预置（引导 token 除外）。

> 以上是 ACP Prod 自身 API / 接入面的认证。ACP 协议内的 agent 认证方法（`authenticate` / `auth/login` / `logout` / `auth/logout`）**禁用**；agent 凭据经 `ACP_AGENT_ENV_JSON` 注入（[08 ADR-024](08-risks-and-decisions.md)）。

### 13.4 ACP agent 启动

| 变量 | 默认 | 说明 |
| --- | --- | --- |
| `ACP_AGENT_COMMAND` | 无 | agent 可执行文件 |
| `ACP_AGENT_ARGS` | 无 | 启动参数（空格分隔或 JSON 数组） |
| `ACP_AGENT_CWD` | 会话工作目录 | agent 进程工作目录 |
| `ACP_AGENT_PROTOCOL_VERSION` | `auto` | `1` / `2` / `auto`（按能力协商） |
| `ACP_AGENT_STDERR_BUFFER_BYTES` | `1048576` | stderr 环形缓冲 |
| `ACP_AGENT_ENV_JSON` | 无 | 透传给 agent 的环境变量（JSON 对象，禁止密钥明文外泄到日志） |
| `ACP_PROD_AGENT_ENV_JSON` | 无 | v1 `cmd/server` 实际读取：显式覆盖到 agent 子进程的环境变量（JSON 对象，值必须为字符串；显式值优先于继承值且不受 env_block 过滤） |
| `ACP_PROD_AGENT_ENV_ALLOW` | 空 | v1 `cmd/server` 实际读取：从服务端进程继承给 agent 子进程的环境变量模式（逗号分隔，支持 `PREFIX_*`）；凭据可只保留在父进程环境中 |
| `ACP_PROD_SUPERVISION_CALLBACK_URL` | 空 | escalation callback 的 HTTPS 目标；空则 callback 渠道 `skipped`；必须通过 `netpolicy` SSRF 校验 |
| `ACP_PROD_SENDER_EMAIL_ADDR` | 空 | email sender 的 SMTP `host:port`；空禁用 email transport；密码/凭据不在此变量 |
| `ACP_PROD_EVENT_CALLBACK_ALLOW_PRIVATE` | `0` | v1 `cmd/server` 实际读取：`1` 允许出站事件回调解析到私网/环回地址（仅本地/测试；生产保持 `0`） |
| `ACP_PROD_EVENT_SUB_BUFFER` | `1024` | v1 `cmd/server` 实际读取：每个 EventLog 订阅通道的事件缓冲上限（4..65536）；慢消费者溢出时跳过缺口并发出 `resync{reason:"lag"}`，不阻塞写者；≤0 或越界启动失败 |

> v1 服务端二进制读取 `ACP_PROD_AGENT_KEY` / `ACP_PROD_AGENT_CMD` / `ACP_PROD_AGENT_ARGS` / `ACP_PROD_AGENT_ENV_JSON` / `ACP_PROD_AGENT_ENV_ALLOW`；表中其余键是库级 `RuntimeConfig` / `Supervisor.Options` 的部署映射，由上层部署配置落实。

ACP Prod 不实现 ACP 认证方法：agent 凭据应经 `ACP_AGENT_ENV_JSON`（或 `secret_ref`）注入；不认证就无法工作的 agent 在握手后明确失败（`session.failed`），不回退到协议认证（[08 ADR-024](08-risks-and-decisions.md)）。

### 13.5 MCP 服务端

| 变量 | 默认 | 说明 |
| --- | --- | --- |
| `ACP_PROD_MCP_TOKEN` | 无 | 独立 `acp-mcp` 的 Bearer；`ACP_PROD_TOKEN` 为回退；只经 env，不进 argv/stdout |
| `ACP_PROD_OPENAPI` | 无 | `--spec` 的回退：生成工具的 OpenAPI 文档 |
| `ACP_PROD_API_URL` | `http://127.0.0.1:8080` | `--url` 的回退：控制面 base URL |

> v1 的 MCP server 是独立二进制 `acp-mcp`：`--http` 开关提供 Streamable HTTP（不读 `ACP_PROD_MCP_TRANSPORT`/`ACP_PROD_MCP_HTTP_ADDR`）；scopes 由启动时 `GET /v1/whoami` 获取，不读 `ACP_PROD_MCP_SCOPE`。`mcp_token` 的 create/list/revoke 与动态 Bearer 鉴权已接线；supervisor 在 `session/new` 注入 `acp_prod` 并自动签发/撤销会话 token，`resume`/`load` 重新注入已实现（[18 §3.1](18-acceptance-checklist.md)）；注入清单中的保留名仍是 `acp_prod` server。

### 13.6 HTTP / Ingress / WebSocket

| 变量 | 默认 | 说明 |
| --- | --- | --- |
| `ACP_PROD_INGRESS_HOST` | 无 | 入站 webhook 对外 host |
| `ACP_PROD_INGRESS_ADDR` | 同 `ACP_PROD_LISTEN` | 独立 ingress 监听（规模化） |
| `ACP_PROD_PUBLIC_BASE_URL` | 无 | 生成回调 URL 用 |
| `ACP_PROD_WEBHOOK_TIMESTAMP_TOLERANCE_SECONDS` | `300` | 入站时间戳容差 |
| `ACP_PROD_WEBHOOK_MAX_BODY_BYTES` | `1048576` | 入站 body 默认上限 |
| `ACP_PROD_SSRF_ALLOWLIST` | 空 | 出站允许的私有网段（逗号分隔，仅受信部署） |
| `ACP_PROD_RATE_LIMIT_RPS` | `100` | 每凭据 HTTP 限流 |
| `ACP_PROD_WS_HEARTBEAT_SECONDS` | `15` | WS 心跳 |
| `ACP_PROD_WS_PONG_TIMEOUT_SECONDS` | `30` | 无 pong 摘除 |
| `ACP_PROD_WS_MAX_BUFFER_EVENTS` | `2000` | 每连接缓冲条数 |
| `ACP_PROD_WS_MAX_BUFFER_BYTES` | `4194304` | 每连接缓冲字节 |
| `ACP_PROD_WS_REPLAY_WINDOW_SECONDS` | `300` | 续传回放窗口 |
| `ACP_PROD_GATEWAY_ADDR` | 无 | ACP 网关 HTTP 监听（如 `127.0.0.1:8081`）；不设则 HTTP 网关关闭；仅对 `access_mode` 含 `gateway` 的 agent 暴露 `/acp/agents/{key}` |
| `ACP_PROD_GATEWAY_MTLS_CA` | 无 | 可选：启用 mTLS 时校验客户端证书的 CA；不设则用 Bearer |
| `ACP_PROD_GATEWAY_MAX_CONNECTIONS` | `1024` | 网关并发连接上限 |

stdio 传输无监听地址：由 TUI/IDE 作为 agent 条目拉起 `acp-prod gateway --agent <key>`（薄桥接到 runtime），见 [02 §3.7](02-architecture.md)。

### 13.7 Supervisor / 队列 / 保留

| 变量 | 默认 | 说明 |
| --- | --- | --- |
| `ACP_PROD_IDLE_TTL` | `15m` | 空闲回收（`--idle-ttl`；0 禁用） |
| `ACP_PROD_MAX_LIFETIME` | `12h` | 最长存活 |
| `ACP_PROD_MAX_RESIDENT_SESSIONS` | `0` | 常驻上限（`--max-resident-sessions`；0 禁用）；超出后仅淘汰 idle，活跃会话为软上限 |
| `ACP_PROD_RECLAIM_INTERVAL` | `30s` | 空闲/常驻回收扫描周期（`--reclaim-interval`） |
| `ACP_PROD_WORKSPACE_MAX_SESSIONS` | `0` | workspace 最大非终态会话数（FR-OPS3；0 关闭） |
| `ACP_PROD_WORKSPACE_DAILY_TURNS` | `0` | workspace 每 UTC 日最大回合数（FR-OPS3；0 关闭，超限 429 `quota_exceeded` + `Retry-After`） |
| `ACP_PROD_TURN_TIMEOUT` | `30m` | 单次 session/prompt 上限；到点 cancel 并标记 `turn_timeout`（FR-T4） |
| `ACP_PROD_ACP_PROTOCOL_VERSION` | `1` | ACP `initialize.protocolVersion`（1 稳定 / 2 预览）；其他值启动拒绝 |
| `ACP_PROD_CLASSIFIER_URL` | 空 | Sentinel 分类器 HTTP 端点；空=不启用（nil classifier，模糊停车 NOOP） |
| `ACP_PROD_CLASSIFIER_MODEL` | 空 | 分类请求中的模型名；空则由 provider 默认 |
| `ACP_PROD_CLASSIFIER_TIMEOUT` | `5s` | 单次分类请求上限；超时按 `errored` fail-safe |
| `ACP_PROD_CLASSIFIER_API_KEY` | 空 | 仅接受 `env:NAME`/`file:/path` 引用；明文拒绝，不写 argv/日志 |
| `ACP_PROD_CLASSIFIER_ALLOW_PRIVATE` | `false` | 允许 loopback 明文 HTTP（仅本地 sidecar） |
| `ACP_PROD_CONFIG_WATCH` | `true` | 文件配置热 reload（`--config-watch`；0 禁用）；CLI/env 优先于 `acp_prod.json` 的 `hot_reload.enabled` |
| `ACP_PROD_CONFIG_DEBOUNCE` | `500ms` | 文件配置稳定防抖（`--config-debounce`）；CLI/env 优先于 `hot_reload.debounce_ms` |
| `ACP_PROD_CONFIG_POLL` | `500ms` | 文件 watcher 扫描周期（`--config-poll`）；CLI/env 优先于 `hot_reload.poll_interval_seconds`（文件值按秒） |
| `ACP_PROD_MAX_QUEUE_DEPTH` | `32` | 会话队列上限 |
| `ACP_PROD_CANCEL_GRACE` | `5s` | cancel 宽限 |
| `ACP_PROD_INIT_TIMEOUT` | `15s` | ACP 握手 |
| `ACP_PROD_SESSION_SETUP_TIMEOUT` | `30s` | session 建立 |
| `ACP_PROD_CRASH_BACKOFF_INITIAL_MS` | `1000` | 崩溃退避起点 |
| `ACP_PROD_CRASH_BACKOFF_MAX_MS` | `60000` | 崩溃退避上限 |
| `ACP_PROD_EVENT_RETENTION_DAYS` | `30` | 事件保留 |
| `ACP_PROD_OUTBOX_PURGE_AFTER_HOURS` | `168` | 已投递 outbox 清理 |
| `ACP_PROD_IDEMPOTENCY_TTL_HOURS` | `24` | 幂等窗口 |

### 13.8 邮件 / Sender 凭据（经 `secret_ref` 引用）

| 变量 | 说明 |
| --- | --- |
| `ACP_SMTP_HOST` / `ACP_SMTP_PORT` | SMTP 主机 / 端口 |
| `ACP_SMTP_USERNAME` / `ACP_SMTP_PASSWORD` | SMTP 凭据 |
| `ACP_SMTP_TLS` | `none` / `starttls` / `tls` |
| `ACP_EMAIL_FROM` / `ACP_EMAIL_REPLY_TO` | 默认发件 / 回复地址 |
| `AWS_ACCESS_KEY_ID` / `AWS_SECRET_ACCESS_KEY` / `AWS_REGION` / `AWS_SES_CONFIGURATION_SET` | SES |
| `SENDGRID_API_KEY` | SendGrid |
| `MAILGUN_API_KEY` / `MAILGUN_DOMAIN` | Mailgun |
| `POSTMARK_SERVER_TOKEN` | Postmark |
| `RESEND_API_KEY` | Resend |

### 13.9 通道凭据（经 `credential_ref` 引用）

| 变量 | 平台 |
| --- | --- |
| `SLACK_BOT_TOKEN` / `SLACK_APP_TOKEN` / `SLACK_SIGNING_SECRET` | Slack |
| `TELEGRAM_BOT_TOKEN` / `TELEGRAM_WEBHOOK_SECRET_TOKEN` | Telegram |
| `DISCORD_BOT_TOKEN` | Discord |
| `MATRIX_HOMESERVER_URL` / `MATRIX_ACCESS_TOKEN` | Matrix |

### 13.10 入站 / 出站 Webhook secret（示例，按部署命名）

| 变量 | 说明 |
| --- | --- |
| `GITHUB_WEBHOOK_SECRET` | 示例：入站 endpoint 的 `secret_ref` |
| `ACP_OUTBOUND_SECRET` | 示例：出站 sender 的 `secret_ref`（HMAC 签名） |

> 这类变量名由部署方自定；文件里只写 `env:<NAME>`，不写值。

### 13.11 可观测性

| 变量 | 默认 | 说明 |
| --- | --- | --- |
| `ACP_PROD_METRICS_ENABLED` | `true` | Prometheus 指标 |
| `ACP_PROD_METRICS_ADDR` | `127.0.0.1:9090` | 指标监听 |
| `ACP_PROD_OTEL_EXPORTER_OTLP_ENDPOINT` | 无 | OTLP endpoint |
| `ACP_PROD_OTEL_SERVICE_NAME` | `acp-prod` | 服务名 |
| `ACP_PROD_TRACE_SAMPLE_RATIO` | `0.1` | 采样率 |
| `ACP_PROD_AUDIT_SINK` | `db` | `db`/`file`/`object` |
| `ACP_PROD_LOG_SINK` | `stdout` | 日志去向 |

### 13.12 CLI 客户端

| 变量 | 默认 | 说明 |
| --- | --- | --- |
| `ACP_PROD_API_URL` | profile 中的 `api_url` | API 基址 |
| `ACP_PROD_PROFILE` | `default` | profile 名 |
| `ACP_PROD_CONFIG` | `~/.config/acp-prod/config.json` | profile 文件路径 |
| `ACP_PROD_TOKEN` | 无 | 无交互/CI 用；不建议，优先 0600 token_file/profile |
| `ACP_PROD_OUTPUT` | `json`（非 tty） | `json`/`table`/`yaml` |
| `ACP_PROD_TIMEOUT` | `30s` | 请求超时 |

### 13.13 测试 / 开发（禁止用于生产）

| 变量 | 说明 |
| --- | --- |
| `ACP_PROD_FAKE_AGENT` | 使用 fake ACP agent（契约测试） |
| `ACP_PROD_DEBUG` | 打开调试端点/详细日志；生产禁用 |

## 14. 安全与禁止项

- 配置文件永不出现明文密钥；只写 `secret_ref`（`env:` / `file:` / `cred://`）。
- 密钥不进 argv、不进日志、不进事件、不进导出（默认脱敏）；进程环境可读者即可见，敏感部署优先 `file:` 0600 或 `cred://`。
- 多环境用不同 secret（如 `env:PROD_SLACK_TOKEN` 与 `env:DEV_SLACK_TOKEN`），禁止复用；`config_root` 建议放在 agent 工作目录之外或只读挂载。
- `ACP_PROD_DEBUG`、`allow_private_ip`、`ACP_PROD_SSRF_ALLOWLIST` 只允许在受信内网 / 单机开启，并留审计。

## 15. 验收

- `contracts/config-bundle.schema.json` 的每个字段都在 §3–§10 出现，且默认值一致；CI 做 schema ↔ 本文对账。
- 每个环境变量在 §13 有默认值、必填性与“是否敏感”标记；未知 `ACP_PROD_*` 被忽略并告警。
- 启动时打印**脱敏**配置摘要（generation、provider/authority、environment、hot_reload、监听地址），不打印任何 secret。
- 用一份“全字段样例配置”跑 `config validate` 通过；逐项删除必填字段应失败并给出字段路径。
