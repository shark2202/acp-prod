---
type: API Contract
title: "04 · API 契约"
description: "API 设计规范、资源端点、请求响应示例、SSE 与回调"
tags: [api, contract]
status: stable
---

# 04 · API 契约

API 是本产品唯一的控制面契约。TUI、CLI、SDK、第三方集成都调用同一套 `/v1`；没有“内部接口”。核心 runtime 无自带特权 UI，`app` 集成 WebUI/CLI 也只是公开 API 客户端。

## 1. 通用约定

### 1.1 基础

| 项 | 约定 |
| --- | --- |
| Base URL | `https://<host>/v1` |
| Webhook 入口 | `https://<host>/hooks/{endpoint_key}`（不带 `/v1`） |
| 内容类型 | 请求/响应 `application/json`；SSE `text/event-stream`；附件走对象存储签名 URL |
| 字符集 | UTF-8 |
| 时间 | RFC 3339 UTC（`2026-11-30T10:31:22.123Z`） |
| ID | 带前缀 ULID，如 `sess_01JABCD...`；调用方不得解析其内部结构 |
| 请求追踪 | 客户端可传 `X-Request-ID`；服务端总会在响应回显 `request_id` |

### 1.2 认证

| 客户端 | 方式 |
| --- | --- |
| 第三方 API | `Authorization: Bearer <api_key>`；key 绑定 `(workspace, environment)` 与 scopes；跨环境返回 404 |
| 交互式 CLI/TUI | OIDC 登录换取短期 Bearer token（仍走 `/v1`；不使用 cookie） |
| Webhook 入口 | endpoint 自己的 HMAC 签名，不使用 Bearer |
| 出站回调 | 我们签名，客户端校验 |

Scopes 采用 `resource:action`：`sessions:read`、`sessions:write`、`turns:write`、`triggers:*`、`webhooks:*`、`senders:*`、`messages:write`、`channels:*`、`supervision:*`、`events:read`、`usage:read`、`admin:*`。缺失 scope 返回 `403 insufficient_scope`。部署主 key 的 scopes 可用 `ACP_PROD_API_SCOPES`（逗号分隔）配置，默认 `admin:*`；自定义插件安装/启动仍要求 admin，非管理员即使有 `plugins:write` 也返回 403。

### 1.3 幂等

- 所有会产生副作用的 `POST` 接受 `Idempotency-Key`（建议 UUIDv7）。
- 作用域：`(workspace_id, method, path, key)`；保留 24 小时。
- 相同 key + 相同请求体 → 返回首次响应（含相同资源 ID）。
- 相同 key + 不同请求体 → `409 idempotency_conflict`。
- Webhook delivery、出站消息、触发器运行另有天然唯一键，不依赖该头。

### 1.4 分页、过滤、排序

- 列表统一游标分页：`limit`（默认 20，最大 100）、`after`（上一页 `next_cursor`）。
- 响应：`{"data": [...], "has_more": true, "next_cursor": "..."}`。
- 过滤：`status`、`session_id`、`type`、`created_after`、`created_before`；未知过滤参数返回 `400 invalid_filter`。
- 默认按 `created_at desc`；事件按 `seq asc`。

### 1.5 异步与状态

- 长操作（回合、发送、触发执行、通道启动）返回 `202 Accepted` + 资源 ID。
- 结果通过三种方式获得：WS/SSE、轮询资源、出站回调。
- 每个异步资源都有明确终态；不存在“永远 running”的资源。

### 1.6 错误（RFC 9457）

```json
{
  "type": "https://acp.prod/errors/queue_full",
  "title": "Session queue is full",
  "status": 429,
  "detail": "Session sess_01J... has 32 queued turns (max 32).",
  "code": "queue_full",
  "request_id": "req_01J...",
  "retry_after": 15,
  "errors": [
    { "field": "input.text", "code": "required", "detail": "text is required" }
  ]
}
```

`Content-Type: application/problem+json`。完整错误码见 [contracts/error-catalog.md](../contracts/error-catalog.md)。

### 1.7 限流

- 响应头：`RateLimit-Limit`、`RateLimit-Remaining`、`RateLimit-Reset`。
- 超限 `429 rate_limited` + `Retry-After`。
- 分层：workspace、API key、endpoint（webhook）、session（turn 队列）。
- Webhook ingress 的限流发生在鉴权之前，避免被无效请求打满。

### 1.8 并发控制

- 可变资源返回 `ETag`；更新支持 `If-Match`，不匹配返回 `412 precondition_failed`。
- 会话回合用队列而不是乐观锁；触发器更新用 `If-Match` 防止覆盖。

### 1.9 版本与弃用

- 只做加法：新增字段、新增端点、新增事件类型不升版本。
- 破坏性变更走 `/v2`，`/v1` 至少保留 6 个月。
- 弃用通过 `Deprecation`、`Sunset`、`Link: <...>; rel="deprecation"` 响应头宣告。

## 2. 资源端点

> 本节的端点是**目标面全量**；`contracts/openapi.yaml` 是**部分骨架**（核心资源 + 部分机制资源），不是完整实现契约。两者以本节为准、以 openapi 为可校验子集。

### 2.1 Agents

| 方法 | 路径 | 说明 | Scope |
| --- | --- | --- | --- |
| GET | `/v1/agents` | 列出已注册 agent | `sessions:read` |
| POST | `/v1/agents` | 注册 agent（argv 仅管理员） | `admin:*` 或 `agents:write` |
| GET | `/v1/agents/{agent_id}` | 详情与能力快照 | `sessions:read` |
| PATCH | `/v1/agents/{agent_id}` | 更新配置 | `agents:write` |
| DELETE | `/v1/agents/{agent_id}` | 软删（`deleted_at`）；有活跃会话时 409 | `agents:write` |
| POST | `/v1/agents/{agent_id}/probe` | 解析命令并检查可执行文件（不启动进程；ACP 握手探测未做） | `agents:write` |
| GET | `/v1/agent-catalog` | 内置适配器模板与命令可用性 | `sessions:read` |

### 2.2 Sessions

| 方法 | 路径 | 说明 |
| --- | --- | --- |
| POST | `/v1/sessions` | 创建常驻会话 |
| GET | `/v1/sessions` | 列表，支持 `status`、`agent_id` |
| GET | `/v1/sessions/{session_id}` | 详情 |
| PATCH | `/v1/sessions/{session_id}` | 改名、metadata、`permission_policy`、`supervision.enabled`；`supervision` 需 `supervision:write`，`mcp:self` 不可 |
| DELETE | `/v1/sessions/{session_id}` | 关闭并回收进程 |
| POST | `/v1/sessions/{session_id}/suspend` | 回收 agent 进程，会话保持可恢复；运行中回合 409 |
| POST | `/v1/sessions/{session_id}/resume` | 显式恢复被回收/失败的会话；不创建新 ACP 会话 |
| PATCH | `/v1/sessions/{session_id}/config` | 设置 ACP session config option（body `{config_id,value}`）；不支持/非法选项 422，不关闭会话 |
| GET | `/v1/sessions/{session_id}/snapshot` | 客户端首屏快照：状态、最近回合、待审批、usage |
| GET | `/v1/sessions/{session_id}/events` | SSE 实时事件 |
| GET | `/v1/sessions/{session_id}/events/history` | 历史事件（分页） |
| GET | `/v1/sessions/{session_id}/transcript` | 归一转录（分页） |

### 2.3 Turns

| 方法 | 路径 | 说明 |
| --- | --- | --- |
| POST | `/v1/sessions/{session_id}/turns` | 入队一个回合，202 |
| GET | `/v1/sessions/{session_id}/turns` | 会话回合列表 |
| GET | `/v1/turns/{turn_id}` | 回合详情（含 stop_reason / usage / error） |
| POST | `/v1/turns/{turn_id}/cancel` | 取消排队中或进行中的回合 |

### 2.4 Approvals

| 方法 | 路径 | 说明 |
| --- | --- | --- |
| GET | `/v1/approvals?status=pending&session_id=` | 待处理审批 |
| GET | `/v1/approvals/{approval_id}` | 详情（含工具、参数摘要、风险） |
| POST | `/v1/approvals/{approval_id}/decide` | `approve` / `deny`，可带布尔 `remember` |
| GET | `/v1/approval-rules` | 当前 `(workspace, environment)` 生效的 per-tool 规则（含 scope/tool/decision） |
| DELETE | `/v1/approval-rules/{tool}` | 撤销当前 scope 的 per-tool 规则；不存在 404 |

`decide` 带 `remember=true` 时，仅在该决定真正落为 `approved`/`denied` 后，把规则写入审批行所属的 `(workspace, environment, tool)`：approve 存 `allow`，deny 存 `deny`；`request.tool` 为空则 422 且不改变审批状态。后续同 scope、同 tool 的审批在创建时就按规则自动 `approved`/`denied`（`decided_by=rule`），不再产生人工 pending；allow 规则与人工批准一样触发动作应用。规则严格按 workspace/environment/tool 三元组隔离，可通过 `GET /v1/approval-rules` 查看、`DELETE /v1/approval-rules/{tool}` 撤销；撤销后同 tool 的审批恢复 pending。

### 2.5 Triggers

| 方法 | 路径 | 说明 |
| --- | --- | --- |
| POST | `/v1/triggers` | 创建触发器（schedule / webhook / manual）；`schedule` 在 `cron` / `interval_seconds` / `at` / `delay` 中四选一（`at` / `delay` 为一次性）；body `target` 选 `kind=session`（复用会话，`session` 用会话 key）或 `kind=ephemeral`（每次触发新建一次性会话，`agent` 用 Agent key） |
| GET | `/v1/triggers` | 列出（可按 `?session=<key>` 或 `?agent=<key>` 过滤） |
| GET | `/v1/triggers/{trigger_id}` | 详情（含 `next_run_at`、`scheduled_for`、`completed`、`target`） |
| PATCH | `/v1/triggers/{trigger_id}` | 更新任务/计划/过滤条件/target |
| DELETE | `/v1/triggers/{trigger_id}` | 删除 |
| POST | `/v1/triggers/{trigger_id}/activate` | 启用 |
| POST | `/v1/triggers/{trigger_id}/deactivate` | 停用 |
| POST | `/v1/triggers/{trigger_id}/run` | 立即执行一次（可带 `payload`） |
| GET | `/v1/triggers/{trigger_id}/runs` | 运行记录（ephemeral 每次一次性会话的 run 与结果引用） |

### 2.6 Webhook

| 方法 | 路径 | 说明 |
| --- | --- | --- |
| POST | `/v1/webhook-endpoints` | 创建入口，返回 `key` 与一次性 `secret` |
| GET | `/v1/webhook-endpoints` | 列出 |
| GET | `/v1/webhook-endpoints/{endpoint_id}` | 详情（不返回 secret） |
| PATCH | `/v1/webhook-endpoints/{endpoint_id}` | 更新配置/状态 |
| DELETE | `/v1/webhook-endpoints/{endpoint_id}` | 删除 |
| POST | `/v1/webhook-endpoints/{endpoint_id}/rotate-secret` | 轮换，返回新 secret 与旧 secret 失效时间 |
| GET | `/v1/webhook-endpoints/{endpoint_id}/deliveries` | 投递列表 |
| GET | `/v1/webhook-deliveries/{delivery_id}` | 单次投递详情（请求摘要、匹配结果） |
| POST | `/v1/webhook-deliveries/{delivery_id}/replay` | 重放（重新匹配触发器，不重新验签） |
| — | `POST /hooks/{endpoint_key}` | 外部入口（见 3.2） |

### 2.7 Senders / Messages

`Sender` 是出站投递端点（`type=email|webhook`）；`Message` 是经它发出的一条消息。两者分离，便于按类型复用同一套幂等、配额、状态机与审计。

| 方法 | 路径 | 说明 |
| --- | --- | --- |
| POST | `/v1/senders` | 创建发件器（`type=email` 走 SMTP/ESP，`type=webhook` 走外部 HTTPS） |
| GET | `/v1/senders` | 列表（含 `type`、配额使用） |
| GET | `/v1/senders/{sender_id}` | 详情 |
| PATCH | `/v1/senders/{sender_id}` | 更新（webhook 的 `url` 不可变，改 URL 需新建） |
| DELETE | `/v1/senders/{sender_id}` | 删除（有发送记录时软删） |
| POST | `/v1/senders/{sender_id}/verify` | email：域名/地址验证；webhook：连通性与签名自检 |
| POST | `/v1/sender-pools` | 创建发件池（池内 `type` 一致） |
| GET | `/v1/sender-pools` | 列表 |
| PATCH | `/v1/sender-pools/{pool_id}` | 更新策略 |
| DELETE | `/v1/sender-pools/{pool_id}` | 删除 |
| POST | `/v1/messages` | 发送出站消息（email 或 webhook），202 |
| POST | `/v1/senders/{sender_id}/messages` | 以指定 sender 接受出站消息；复用同一 `MessageCreate` / 幂等语义，202 |
| POST | `/v1/replies` | provider webhook 形状的入站 email 回复：用 `conversation_token` 路由回原 session 并注入 turn，202；未知 token 404 `reply_unroutable` |
| GET | `/v1/messages/{message_id}` | 状态、尝试记录与投递事件 |
| POST | `/v1/messages/{message_id}/process` | 执行发送前 reserve（URL/抑制/幂等/日配额）并投递；配额耗尽 `429 quota_exceeded`，消息行保留 `failed/quota_exceeded`，其他失败为 200 投影 |
| POST | `/v1/messages/{message_id}/replay` | 人工重投：以原 `message_id` 派生幂等键重发，复用审计关联 |
| GET | `/v1/suppressions` | 抑制名单（email 目标地址） |
| POST | `/v1/suppressions` | 添加 |
| DELETE | `/v1/suppressions/{address}` | 移除（仅 manual/source 允许） |

### 2.8 Channels

| 方法 | 路径 | 说明 |
| --- | --- | --- |
| POST | `/v1/channels` | 创建通道账号/插件实例 |
| GET | `/v1/channels` | 列表与状态 |
| GET | `/v1/channels/{channel_id}` | 详情与健康 |
| PATCH | `/v1/channels/{channel_id}` | 更新配置/凭据引用 |
| DELETE | `/v1/channels/{channel_id}` | 删除（先解绑） |
| POST | `/v1/channels/{channel_id}/start` | 启动插件 |
| POST | `/v1/channels/{channel_id}/stop` | 停止插件 |
| GET | `/v1/channels/{channel_id}/health` | 心跳/最近错误 |
| POST | `/v1/channel-bindings` | 绑定会话与平台目标 |
| GET | `/v1/channel-bindings` | 列表（按 channel / session） |
| POST | `/v1/channel-bindings/{binding_id}/inbound` | 平台入站：按 `platform_message_id` 去重并注入 `source=channel` 回合，202 |
| POST | `/v1/channel-bindings/{binding_id}/outbound` | 出站入队：5 类有序有界，202（不等待平台发送） |
| PATCH | `/v1/channel-bindings/{binding_id}` | 更新 allowlist/方向/状态 |
| DELETE | `/v1/channel-bindings/{binding_id}` | 解绑 |

### 2.9 Supervision / Escalations

| 方法 | 路径 | 说明 |
| --- | --- | --- |
| GET | `/v1/sessions/{session_id}/supervision` | 读取策略 |
| PUT | `/v1/sessions/{session_id}/supervision` | 设置策略（**MCP self 不可调用**；agent 不能修改自己的监督策略） |
| POST | `/v1/sessions/{session_id}/complete` | **完成声明**：agent 声明当前监督 episode 完成；不是审批，不关闭会话（[15 §7.1](15-pause-vs-done.md)） |
| POST | `/v1/sessions/{session_id}/park` | **显式 park**：置会话 `status=waiting` + `wait_reason`，使其成为 Sentinel 候选（human/policy-only；运行中回合拒绝 409）。与受监督会话回合结束自动 park 共同构成生产 park 源 |
| GET | `/v1/escalations?status=open` | 升级收件箱 |
| GET | `/v1/escalations/{escalation_id}` | 详情（含通知记录、thread anchor） |
| POST | `/v1/escalations/{escalation_id}/resolve` | 人工标记解决 |
| POST | `/v1/escalations/{escalation_id}/reply` | 以人的身份回复并唤醒会话（**MCP 不暴露 reply**） |
| POST | `/v1/escalations/{escalation_id}/reopen` | 重新打开（可选） |

### 2.10 Events / Callbacks / Usage / Audit

| 方法 | 路径 | 说明 |
| --- | --- | --- |
| GET | `/v1/events` | 按 `type`、`session_id`、`after` 查询 |
| POST | `/v1/event-subscriptions` | 创建出站回调订阅 |
| GET | `/v1/event-subscriptions` | 列表 |
| GET | `/v1/event-subscriptions/{subscription_id}` | 详情 |
| PATCH | `/v1/event-subscriptions/{subscription_id}` | 更新 |
| DELETE | `/v1/event-subscriptions/{subscription_id}` | 删除 |
| POST | `/v1/event-subscriptions/{subscription_id}/test` | 发送测试事件 |
| POST | `/v1/event-subscriptions/{subscription_id}/replay` | 重放一条 dead 投递：body `delivery_id`；重置为 pending 并恢复订阅 active |
| GET | `/v1/event-subscriptions/{subscription_id}/deliveries` | 投递记录（含死信） |
| GET | `/v1/usage` | 用量与配额（`session_id`/`agent_id` 过滤） |
| GET | `/v1/audit` | 审计导出（游标分页；`action` 子串过滤） |

`/v1/audit` 响应含 `next_cursor`（不透明 `created_at|id`）；下一页传 `?before=<next_cursor>`，同一秒内的多行不会丢或重。非法游标返回 422 `validation_failed`（pointer `/before`）。每行 `detail` 是可选的 JSON 对象文本；config export/apply 行含 `operator`、`source_environment`、`target_environment` 与 diff 摘要（文件路径/数量/摘要 hash，不含文档正文或 secret）。`/v1/usage` 是有界聚合，无游标。

### 2.11 身份（Identity）

| 方法 | 路径 | 说明 |
| --- | --- | --- |
| GET | `/v1/whoami` | Token 自省：当前 `workspace_id` / `environment_id` / `scopes` / `kind` / `session_id`；不返回 token 或过期时间 |
| GET | `/v1/keys` | 列出 API Key（不返回明文 secret；`admin:*`） |
| POST | `/v1/keys` | 创建 API Key，返回一次性明文 secret 并绑定 `(workspace, environment)`；`admin:*` |
| DELETE | `/v1/keys/{key_id}` | 吊销 API Key；`admin:*` |
| POST | `/v1/mcp-tokens` | 创建会话级 MCP token；返回**一次性**明文，DB 只存 hash；`admin:*` |
| GET | `/v1/mcp-tokens` | 列表；只返回 id/prefix/scope/scopes/过期/撤销，不返回明文或 hash |
| DELETE | `/v1/mcp-tokens/{id}` | 撤销；立即失效 |

### 2.12 配置面（Config）

| 方法 | 路径 | 说明 |
| --- | --- | --- |
| GET | `/v1/config` | provider、generation、hash 与文件清单（只返回路径/字节数，不返回文件内容或 secret） |
| GET | `/v1/config/export` | 导出配置文档为 UTF-8 JSON（`files` 路径→文本；不解析/返回明文 secret） |
| GET | `/v1/config/status` | provider capabilities、generation、冲突/缺失/回写状态的**有界**投影；v1 的冲突/回写列表为空而不是伪造 |
| POST | `/v1/config/validate` | 校验候选 bundle（`files` + `mode`），不写盘；成功返回 `valid/files/generation/would_change/changes` |
| POST | `/v1/config/apply` | 校验并应用 bundle；`dry_run=true` 只预览；`mode=merge\|replace`；可选 `expected_generation`/`If-Match` 条件写，stale 409 `config_conflict`；成功生成新 generation；需 `config:write`；可选 `X-ACP-Source-Environment` 记录跨环境提升来源 |
| POST | `/v1/config/rollback` | 回滚到已提交 generation（默认上一代）；生成新的可审计 generation |
| POST | `/v1/config/resolve` | 解决一个保留的 file/API 配置冲突：`{key, strategy: take_file\|take_api}`；未知 key 404、非法 strategy 422、stale 409 |

> 未配置 `ConfigDir` 时，读取端点仍返回 `configured=false` / `provider=none` 的稳定 200；`validate/apply` 返回稳定 501，不伪造成功。配置文档从不解析或返回明文 secret。

## 3. 关键请求/响应示例

### 3.1 托管会话并跑一个回合

```http
POST /v1/sessions
Authorization: Bearer sk_live_...
Content-Type: application/json
Idempotency-Key: 01JABCD...

{
  "key": "ci-fixer",
  "agent_id": "agent_claude",
  "name": "CI fixer",
  "workdir": "/workspaces/acme/ci-fixer",
  "permission_policy": "approve-reads",
  "supervision": { "enabled": true },
  "metadata": { "team": "platform" }
}
```

```json
{
  "id": "sess_01JABCD...",
  "key": "ci-fixer",
  "status": "provisioning",
  "mode": "managed",
  "agent_id": "agent_claude",
  "created_at": "2026-11-30T10:00:00Z"
}
```

> 会话是 acp_prod 的**托管句柄**：此调用等价于对 `sessions.json` 一条托管声明的即时应用；底层 ACP 会话由 agent 创建并持有，`acp_session_id` 只是指针。声明式定义与 API 托管走同一 reconciler `ensure`——acp_prod 仅向 agent 发起 `session/new` 请求、不创建会话（`agent` 不可热切，见 [14](14-config-reference.md) §1）。
>
> `key` 可选，缺省自动生成，workspace 内唯一且不可变，供 triggers/senders/bindings 引用；经本端点创建恒为 `mode=managed`（`mode=gateway` 的会话由网关建立，不走此路径）；`acp_session_id` 是内部指针，不回传。

```http
POST /v1/sessions/sess_01JABCD.../turns
Content-Type: application/json
Idempotency-Key: 01JEFGH...

{
  "input": {
    "text": "Read the failing CI log and propose a patch. Do not commit.",
    "resources": [
      { "type": "file", "uri": "s3://acme-logs/ci/8812.log" }
    ]
  }
}
```

```json
{
  "turn_id": "turn_01J...",
  "status": "queued",
  "queue_position": 0
}
```

SSE：

```text
id: 918273
event: turn.started
data: {"turn_id":"turn_01J...","session_id":"sess_01J...","source":"api"}

id: 918274
event: turn.output.delta
data: {"turn_id":"turn_01J...","index":0,"text":"I found the failing test in "}

id: 918290
event: turn.tool.started
data: {"turn_id":"turn_01J...","tool":"read_file","input_summary":{"path":"src/app.test.ts"}}

id: 918301
event: turn.completed
data: {"turn_id":"turn_01J...","stop_reason":"end_turn","usage":{"input_tokens":8120,"output_tokens":1640}}
```

### 3.2 Webhook 入口

创建：

```http
POST /v1/webhook-endpoints
{
  "name": "GitHub CI",
  "allowed_methods": ["POST"],
  "rate_limit": { "per_second": 50 },
  "dedup_window_seconds": 86400
}
```

```json
{
  "id": "whk_01J...",
  "key": "k9xQ2...",
  "url": "https://acp.example.com/hooks/k9xQ2...",
  "secret": "whsec_...",          // 只返回一次
  "signature_header": "X-ACP-Signature",
  "created_at": "2026-11-30T10:00:00Z"
}
```

外部调用：

```bash
TS=$(date +%s)
BODY='{"action":"completed","run_id":8812,"repo":"acme/app"}'
SIG=$(printf '%s.%s' "$TS" "$BODY" | openssl dgst -sha256 -hmac "$SECRET" -hex | awk '{print $2}')

curl -i -X POST "https://acp.example.com/hooks/k9xQ2..." \
  -H "X-ACP-Timestamp: $TS" \
  -H "X-ACP-Signature: v1=$SIG" \
  -H "X-ACP-Delivery: gh-8812-1" \
  -H 'Content-Type: application/json' \
  -d "$BODY"
```

```http
HTTP/1.1 202 Accepted
Content-Type: application/json

{"delivery_id":"whd_01J...","status":"accepted"}
```

重复投递（同 `X-ACP-Delivery`）：

```json
{"delivery_id":"whd_01J...","status":"duplicate"}
```

错误：

| 情况 | 状态 | code |
| --- | --- | --- |
| 时间戳超出 ±5 min | 401 | `signature_expired` |
| HMAC 不匹配 | 401 | `signature_invalid` |
| endpoint 不存在/停用 | 404 | `endpoint_not_found` |
| 超限 | 429 | `rate_limited` |
| body 超限 | 413 | `body_too_large` |
| 未匹配任何触发器 | 202 | 仍接收，delivery `no_match` |

### 3.3 触发器

定时：

```http
POST /v1/triggers
{
  "name": "daily-summary",
  "type": "schedule",
  "target": { "kind": "session", "session": "daily-summary" },
  "schedule": {
    "cron": "0 10 * * *",
    "timezone": "UTC",
    "concurrency": "queue",
    "misfire_policy": "skip"
  },
  "prompt_template": "汇总过去 24 小时的 CI 失败与修复情况，给出今日建议。"
}
```

一次性（`at` 或 `delay` 二选一，均隐含 `one_shot=true`）：

```http
POST /v1/triggers
{
  "name": "release-check",
  "type": "schedule",
  "target": { "kind": "session", "session": "ops-queen" },
  "schedule": { "at": "2026-12-01T09:00:00Z" },
  "prompt_template": "发布前检查清单并给出结论。"
}
```

`delay` 示例：`"schedule": { "delay": "30m" }`；服务端在提交时物化为 `next_run_at` / `scheduled_for`（UTC 到秒），重试与重启不重算。

Webhook 触发器：

```http
POST /v1/triggers
{
  "name": "ci-failure-fix",
  "type": "webhook",
  "target": { "kind": "session", "session": "ci-fixer" },
  "webhook_filter": {
    "endpoint_id": "whk_01J...",
    "method": "POST",
    "conditions": [
      { "path": "$.action", "equals": "completed" },
      { "path": "$.conclusion", "equals": "failure" }
    ]
  },
  "prompt_template": "CI 失败（run_id={{payload.run_id}}，repo={{payload.repo}}）。定位失败原因并给出修复补丁，不要直接提交。",
  "payload_mode": "json_block"
}
```

一次性任务（`kind=ephemeral`，每次触发 `session/new` 起一个一次性会话、跑完即弃）：

```http
POST /v1/triggers
{
  "name": "ci-failure-fix-once",
  "type": "webhook",
  "target": {
    "kind": "ephemeral",
    "agent": "claude",
    "permission_policy": "deny-all",
    "session_ttl_seconds": 1800,
    "close_on_complete": true
  },
  "webhook_filter": {
    "endpoint_id": "whk_01J...",
    "method": "POST",
    "conditions": [
      { "path": "$.action", "equals": "completed" },
      { "path": "$.conclusion", "equals": "failure" }
    ]
  },
  "prompt_template": "CI 失败（run_id={{payload.run_id}}，repo={{payload.repo}}）。定位失败原因并给出修复补丁。",
  "payload_mode": "json_block"
}
```

注入给 agent 的消息（保持 Hive 的可读格式，同时补充结构化元数据）：

```text
[2026-11-30 18:00 CST]
[TRIGGER: webhook/ci-failure-fix]
Task: CI 失败（run_id=8812，repo=acme/app）。定位失败原因并给出修复补丁，不要直接提交。

{"delivery_id":"whd_01J...","action":"completed","conclusion":"failure","run_id":8812,"repo":"acme/app"}
```

`payload_mode=template_only` 时不附 JSON；`raw` 时附完整 payload。模板只做字符串替换，不执行表达式或代码。

### 3.4 出站消息（email / webhook）

`POST /v1/messages` 用 `kind` 区分两类投递；`kind` 必须与所用 Sender 的 `type` 一致。

**email**：

```http
POST /v1/messages
Idempotency-Key: ci-8812-summary
{
  "kind": "email",
  "pool_id": "pool_01J...",
  "target": {
    "to": ["oncall@acme.com"],
    "subject": "CI 修复建议 #8812",
    "text": "已定位到失败用例…",
    "html": "<p>已定位到失败用例…</p>"
  },
  "reply_to": "agent@acme.com"
}
```

**webhook**（投递到固定的外部 HTTPS 端点）：

```http
POST /v1/messages
Idempotency-Key: ci-8812-notify
{
  "kind": "webhook",
  "sender_id": "snd_01J...",
  "target": {
    "payload": { "event": "ci.fix.suggested", "run_id": 8812, "summary": "updated playwright to 1.49" },
    "headers": { "X-Tenant": "acme" }
  }
}
```

```json
{
  "id": "msg_01J...",
  "kind": "webhook",
  "status": "accepted",
  "sender_id": "snd_01J...",
  "created_at": "2026-11-30T10:03:00Z"
}
```

后续状态通过 `GET /v1/messages/{id}` 或事件获得：两类共用 `message.delivered` / `message.failed`（重试耗尽）；email 另有 `email.bounced` / `email.complained` / `email.replied`。webhook 的“回复”不拉回本资源，而是外部系统通过入站 `WebhookEndpoint` 触发，复用 M2 链路。

### 3.5 通道绑定

```http
POST /v1/channels
{
  "kind": "slack",
  "name": "Platform Oncall",
  "credential_ref": "cred://cred_01J...",
  "direction": "bidirectional"
}
```

```http
POST /v1/channel-bindings
{
  "channel_id": "chn_01J...",
  "session_id": "sess_01J...",
  "target": { "channel": "C0123ABCD", "thread_ts": null },
  "direction": "both",
  "allowlist": ["U0456EFGH"]
}
```

入站事件归一（事件不带内部 `session_id`；去重键是 `binding_id + platform_message_id`）：

```json
{
  "type": "channel.inbound",
  "data": {
    "binding_id": "cbd_01J...",
    "channel_id": "chn_01J...",
    "sender": "U0456EFGH",
    "platform_message_id": "1764500000.123",
    "text_preview": "补丁看起来没问题，提交吧"
  }
}
```

### 3.6 Sentinel

```http
PUT /v1/sessions/sess_01J.../supervision
{
  "enabled": true,
  "classify_after_seconds": 300,
  "max_nudges": 5,
  "escalate_on_hard_blocker": true,
  "notify_order": ["inbox", "callback", "channel"],
  "classifier_enabled": true,
  "allow_resume_from_reply": true
}
```

升级：

```http
GET /v1/escalations?status=awaiting_reply
```

```json
{
  "data": [{
    "id": "esc_01J...",
    "session_id": "sess_01J...",
    "kind": "blocker",
    "status": "awaiting_reply",
    "reason": "测试失败，agent 需要确认是否可以直接修改依赖版本",
    "question": "是否允许升级 @acme/http 到 2.4.0？",
    "notifications": [
      { "channel": "inbox", "status": "delivered" },
      { "channel": "callback", "status": "delivered", "delivery_id": "dlv_01J..." }
    ],
    "created_at": "2026-11-30T10:05:00Z"
  }]
}
```

人回复：

```http
POST /v1/escalations/esc_01J.../reply
{
  "text": "可以，升到 2.4.0，跑完测试后把 diff 发我。",
  "by": { "user_id": "usr_01J..." }
}
```

```json
{
  "escalation_id": "esc_01J...",
  "status": "resolved",
  "turn_id": "turn_01K...",
  "resumed_session": true
}
```

完成声明（agent 或人；完成判定归 agent，运行时只记录）：

```http
POST /v1/sessions/sess_01J.../complete
{
  "summary": "已修复 CI 失败并跑通测试",
  "idempotency_key": "complete-sess_01J-20261130"
}
```

```json
{
  "session_id": "sess_01J...",
  "status": "completed",
  "episode_id": "sep_01J...",
  "completed_at": "2026-11-30T10:20:00Z",
  "completed_by": "agent",
  "escalation_id": "esc_01J..."
}
```

- 回合内声明返回 `status=pending_turn_end`，回合成功结束后再写 `completed_at`；回合失败/取消则丢弃。
- 存在 open `permission` escalation → `409 approval_pending`；完成不能代替审批。
- 重复 `idempotency_key` 返回同一结果；新外部回合开启新 episode。

### 3.7 出站回调

订阅：

```http
POST /v1/event-subscriptions
{
  "url": "https://customer.example.com/acp-events",
  "event_types": ["turn.completed", "escalation.opened", "message.delivered"],
  "secret": "env:ACP_EVENT_SECRET"
}
```

`secret` 是 SecretResolver 引用（`env:NAME` 或 `file:/path`），不是明文；服务端只存引用，投递时解析。创建时校验引用可解析、URL 为 HTTPS 且（默认）解析到公网地址。

我们的回调：

```http
POST https://customer.example.com/acp-events
X-ACP-Event: escalation.opened
X-ACP-Delivery: dlv_01J...
X-ACP-Timestamp: 1764500000
X-ACP-Signature: v1=<hex hmac_sha256(secret, "1764500000." + raw_body)>
Content-Type: application/json

{"id":"evt_01J...","seq":918400,"type":"escalation.opened",...}
```

规则：

- 至少一次投递；客户端按 `X-ACP-Delivery` 或事件 `id` 去重。
- 2xx 视为成功；其他状态重试：1m、5m、30m、2h、6h、24h，共 6 次；之后进入死信（`outbox.status=dead`）并把订阅置为 `paused`。v1 暴露投递历史（`GET /v1/event-subscriptions/{id}/deliveries`）；`POST /v1/event-subscriptions/{id}/replay` 只重放 **dead** 投递，body 为 `{delivery_id}`，成功后 outbox 回到 pending、attempts=0、订阅恢复 active；非 dead 返回 `delivery_not_dead`（422），未知/跨环境 404。
- 签名算法与入站相同；时间戳用于防重放（±5 min）。`secret` 只接受 `env:`/`file:` 引用，不落明文。
- 回调 URL 必须 HTTPS；默认拒绝私有地址（SSRF 防护），除非显式设置 `ACP_PROD_EVENT_CALLBACK_ALLOW_PRIVATE=1`（仅本地/测试）。
- `POST /v1/event-subscriptions/{id}/test` 直接入队一条 `subscription.test` 投递；`GET /v1/event-subscriptions/{id}/deliveries` 返回最近 200 条投递（含死信）；`POST /v1/event-subscriptions/{id}/replay` 只重放一条 dead 投递。

## 4. SSE 细节

- `GET /v1/sessions/{id}/events`，支持 `Last-Event-ID` 续传。
- 每 15s 发送注释心跳 `: keepalive`。
- 每客户端有界缓冲（默认 2000 条）；溢出时发送 `event: resync`（`reason=lag`）并带 `last_seq`，客户端应重新拉快照。
- 事件过滤：`?types=turn.*,escalation.*`；默认只发会话可见事件，原始调试事件需 `?debug=1`（管理员 scope）。
- 断线重连使用指数退避（客户端实现）。

### 4.1 与 WebSocket 的关系

- **WebSocket（`/v1/ws`，子协议 `acp.realtime.v1`）是双向实时主通道**：既能订阅事件，也能承载轻量命令（`turn.create` / `turn.cancel` / `approval.decide` / `escalation.reply` / `session.snapshot`），命令语义与 `/v1` REST 同源、同样要求 `idempotency_key`。
- **SSE 是单向降级出口**：仅用于只能走 HTTP 的客户端或 WS 不可用时的回退；两者**共享同一 `seq` 游标**——SSE 的 `Last-Event-ID` 等价于 WS 的 `resume_from`，可跨协议续传。
- WS 的连接建立、帧信封、订阅过滤、有序/去重/续传窗口、背压与关闭码，见 [12-access-plane.md §3](12-access-plane.md)；本节的 SSE 细节作为降级形态保持一致，不另立第二套事件语义。

## 5. 控制面与客户端的关系（headless 核心 + App 集成 WebUI）

- 核心 runtime 没有自带特权 UI；`app` 内嵌 WebUI/CLI、TUI、SDK、第三方都只通过公开 `/v1` 操作，不允许调用内部 RPC 或数据库。
- 认证统一用 Bearer：API Key，或交互式 CLI/TUI 经 OIDC 换取的短期 token；不再有浏览器 cookie 会话。
- 一次典型会话交互 = `GET snapshot` + WS/SSE + `POST turns` + `GET/POST approvals`；TUI 只是把这些调用包成顺手的样子。
- “升级收件箱”就是 `GET /v1/escalations?status=open`；回复就是 `POST reply/resolve`。
- “触发器/Webhook/发件器/通道”的“管理界面”就是对应资源的 CRUD；没有客户端独占字段。
- 验收时用同一份契约测试驱动 SDK/CLI 的关键路径，防止漂移。

## 6. 契约治理

1. **单一事实源**：`contracts/openapi.yaml`（OpenAPI 3.1）由 Go 类型与手写 schema 生成/校验；CI 做 `--check` 防漂移。
2. **契约测试**：每个端点的成功/错误/幂等/权限用例；SDK/CLI E2E 复用同一组 fixture。
3. **SDK**：从 OpenAPI 生成 TypeScript / Python / Go 客户端；不手写第二套类型。
4. **事件契约**：`contracts/event-catalog.md` 是事件类型的唯一清单；新增类型必须先改清单再实现。
5. **错误契约**：`contracts/error-catalog.md` 固定 `code` 与 HTTP 状态映射；客户端按 `code` 分支，不解析 `detail`。
6. **兼容性门**：破坏性变更在 CI 中被 `oasdiff` 拦截；需要显式豁免并记录 ADR。
