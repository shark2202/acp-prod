---
type: Reference
title: "17 · 接口与端口全量目录"
description: "接口与端口全量目录：外部线协议、运行时端口、数据契约"
tags: [reference, api]
status: stable
---

# 17 · 接口与端口全量目录

> 本文穷举 acp_prod 的**全部接口**：外部线协议（wire）、运行时端口（Go interface）、数据契约（schema / catalog）。
> 目的：一张表看清“谁对谁、走什么传输、方法/类型是什么、是否已形式化”，并标出尚未收敛成端口的隐含接口。
> 所有权与边界以各专题文档为准；本文只做**索引、签名与缺口**，不重复业务细节。

**阅读范围**　§1.2 和 §5 保留设计阶段的接口分类。当前 Go 端口以 [ports.go](../internal/ports/ports.go) 为准。AgentAdapter、Supervisor、TurnQueue、Scheduler 等均已有定义。

**图例**

| 标记 | 含义 |
| --- | --- |
| ✅ **形式化** | 已有明确方法/字段/schema 或协议方法表，可直接实现与测试 |
| ◐ **部分形式化** | 行为、字段或帧已定义，但缺统一签名/schema，或只在某一形态定义 |
| ✗ **隐含** | 初稿仅有行为描述，§5 给出当时的建议签名 |

**方向**：`C→S` 客户端到服务端；`S→C` 服务端到客户端；`↔` 双向；`内部` 进程内调用。

---

## 1. 总表（穷举）

### 1.1 外部线协议（Wire）

| ID | 接口 | 方向 | 传输 / 机制 | 形式化 | 契约位置 |
| --- | --- | --- | --- | --- | --- |
| `W-ACP` | ACP Client ↔ Agent | C→S / S→C | stdio NDJSON JSON-RPC 2.0（v1 基线；v2 同） | ✅ | [10](10-acp-capabilities.md) §2–§16 |
| `W-ACP-GW` | ACP 网关（对外 ACP server / 对内 ACP client） | 双向代理 | stdio 前端 + HTTP `/acp/agents/{key}` | ◐ | [02](02-architecture.md) §3.7 |
| `W-MCP` | MCP Server ↔ ACP agent | C↔S | stdio；Streamable HTTP | ✅ | [09](09-config-and-mcp.md) §5、[contracts/mcp-tool-catalog.md](../contracts/mcp-tool-catalog.md) |
| `W-MCP-ENV` | `mcpServers` 注入信封 | S→Agent | `session/new` / `resume` 参数 | ✅ | [contracts/mcp-servers.schema.json](../contracts/mcp-servers.schema.json)、[09 §5.2.1](09-config-and-mcp.md) |
| `W-REST` | HTTP 控制面 `/v1` | C→S / S→C | HTTPS + JSON / problem+json | ✅ | [04](04-api-contract.md)、[contracts/openapi.yaml](../contracts/openapi.yaml) |
| `W-WS` | WebSocket `/v1/ws` | ↔ | 子协议 `acp.realtime.v1`，JSON 文本帧 | ◐ | [12](12-access-plane.md) §3 |
| `W-SSE` | SSE 降级事件流 | S→C | `text/event-stream` + `Last-Event-ID` | ◐ | [04](04-api-contract.md) §4、[12](12-access-plane.md) §2.2 |
| `W-CLI` | CLI ↔ 控制面 | C→S | 命令 → `/v1` / WS | ✅ | [16](16-cli-reference.md) |
| `W-WH` | Webhook Ingress | 外部→S | HTTPS `/hooks/{endpoint_key}` + HMAC | ✅ | [05](05-mechanisms.md) §2、[07](07-security-ops.md) §4 |
| `W-EMAIL-OUT` | Email 出站 provider | S→外部 | SMTP / ESP API | ◐ | [05](05-mechanisms.md) §3.1–§3.7 |
| `W-EMAIL-IN` | Email 入站回复 | 外部→S | Provider webhook / IMAP | ◐ | [05](05-mechanisms.md) §3.5 |
| `W-CALLBACK` | EventSubscription 出站回调 | S→外部 | HTTPS + HMAC | ✅ | [05](05-mechanisms.md) §2.8、§3.6 |
| `W-CH-PLATFORM` | Channel 平台连接 | Plugin ↔ 平台 | webhook / WS / long-poll | ◐ | [05](05-mechanisms.md) §4 |
| `W-CH-PROTO` | Channel 插件协议 `acp-channel/1` | Host ↔ Plugin | stdio NDJSON JSON-RPC 2.0 | ✅ | [05](05-mechanisms.md) §4.3、§4.9 |
| `W-NOTIF-PROTO` | Notifier 插件协议 `acp-sentinel-notifier/1` | Kernel ↔ Plugin | 同 Channel 传输 | ✅ | [05](05-mechanisms.md) §5.12 |
| `W-PLUGIN-MANIFEST` | 插件 manifest / 发现 | Host ← 文件 | `plugins.json` / `plugin.json` | ◐ | [05](05-mechanisms.md) §4.9、[14](14-config-reference.md) §10.2 |

### 1.2 运行时端口（Go interface）

| ID | 端口 | 方向 | 形式化 | 归属 | 定义位置 |
| --- | --- | --- | --- | --- | --- |
| `P-CONFIG` | ConfigProvider | Reconciler ↔ Provider | ✅ | Core / Provider | [02 §5.2.6](02-architecture.md) |
| `P-CHANNEL` | Channel 模块 | Host ↔ Plugin | ✅ | Channel Host | [05 §4.3](05-mechanisms.md) |
| `P-NOTIFIER` | Sentinel Notifier | Kernel ↔ Notifier | ✅ | Sentinel Kernel | [05 §5.12](05-mechanisms.md) |
| `P-NOTIFIER-REG` | Notifier Registry | Kernel → 内置/注册 Notifier | ◐ | Sentinel Kernel | [05 §5.6](05-mechanisms.md) |
| `P-SENTINEL-MOD` | Detector / Classifier / Action | Kernel 内部 | ◐ | Sentinel Kernel | [05 §5.11–5.12](05-mechanisms.md) |
| `P-CLASSIFY` | `ClassifyFn` / Judge 适配 | Kernel → 模型 | ◐ | Sentinel Kernel | [15 §5](15-pause-vs-done.md)、[08 ADR-025](08-risks-and-decisions.md) |
| `P-AGENT-ADAPTER` | Agent Adapter / Registry | Supervisor ↔ Agent 实现 | ✗ | Supervisor | [03](03-domain-model.md) §3、[14 §3.2](14-config-reference.md) |
| `P-SUPERVISOR` | Session Manager / Supervisor | Supervisor ↔ Session | ✗ | Runtime | [02 §3](02-architecture.md) |
| `P-SCHEDULER` | Trigger Scheduler | Scheduler ↔ Trigger | ✗ | Kernel | [02 §5](02-architecture.md) |
| `P-TURNQUEUE` | Turn Queue / Executor | 机制 → 会话 | ✗ | Runtime | [03](03-domain-model.md) §Turn、[05 §1](05-mechanisms.md) |
| `P-SENDER` | Sender Transport | Worker ↔ Provider | ✗ | Sender Worker | [05 §3](05-mechanisms.md) |
| `P-SECRET` | SecretResolver / Backend | 使用点 → 凭据库 | ◐ | Runtime | [14 §11](14-config-reference.md)、[07](07-security-ops.md) |
| `P-RESOURCE-STORE` | ResourceStore | 资源服务 ↔ DB | ✗ | Storage | [02 §10](02-architecture.md) |
| `P-EVENTLOG` | EventLog / EventBus | 资源服务 ↔ 事件 | ◐ | Storage | [03 §8](03-domain-model.md)、[02 §4](02-architecture.md) |
| `P-OUTBOX` | Outbox / DeliveryQueue | Worker ↔ 存储 | ✗ | Storage | [02 §4](02-architecture.md)、[03](03-domain-model.md) |
| `P-IDEMPOTENCY` | IdempotencyStore | 接入面 → 资源服务 | ✗ | Storage | [04 §1.3](04-api-contract.md) |
| `P-AUDIT` | AuditLog | 所有写面 → 存储 | ✗ | Storage | [07](07-security-ops.md) §8 |
| `P-USAGE` | UsageStore | 计费 / 配额 | ✗ | Storage | [11 FR-OPS2](11-prd.md) |
| `P-OBJECTSTORE` | ObjectStore | 转录 / 附件 / 原始审计 | ✗ | Storage | [02 §10](02-architecture.md) |
| `P-APPROVAL` | ApprovalService | 权限请求 ↔ 审批 | ✗ | Kernel | [03](03-domain-model.md) §Approval |
| `P-MATCHER` | Webhook Matcher / TriggerEngine | Ingress ↔ Trigger | ✗ | Kernel | [05 §2](05-mechanisms.md) |
| `P-CHANNEL-HOST` | Channel Host | Host ↔ 模块 | ◐ | Channel Host | [05 §4.2](05-mechanisms.md) |
| `P-PLUGIN-HOST` | Plugin Host / Lifecycle | Host ↔ 进程模块 | ◐ | Host | [05 §4.9](05-mechanisms.md) |
| `P-MCP-ADAPTER` | MCP Tool Adapter | MCP → API 动作 | ◐ | MCP Server | [09 §5.3](09-config-and-mcp.md)、[contracts/mcp-tool-catalog.md](../contracts/mcp-tool-catalog.md) |
| `P-AUTHN` | Authentication | 接入面 → 身份 | ✗ | Gateway | [07](07-security-ops.md)、[12 §6](12-access-plane.md) |
| `P-AUTHZ` | Authorization / scopes | 接入面 → 资源 | ✗ | Kernel | [04 §1.2](04-api-contract.md)、[09 §5.4](09-config-and-mcp.md) |
| `P-RATELIMIT` | RateLimiter | Ingress / API / MCP → Token | ✗ | Gateway | [07 §4–§5](07-security-ops.md) |
| `P-SCHEMA` | SchemaRegistry / Validator | Config / API / MCP | ◐ | Core | [02 §5.2](02-architecture.md)、[14](14-config-reference.md) |
| `P-OBS` | Metrics / Tracing / Logging | 所有组件 | ✗ | Runtime | [07 §8](07-security-ops.md) |
| `P-HEALTH` | Health / Readiness | 运维 → Runtime | ✗ | Runtime | [07](07-security-ops.md)、[16](16-cli-reference.md) |

### 1.3 数据契约（Schema / Catalog）

| ID | 契约 | 形式化 | 位置 |
| --- | --- | --- | --- |
| `D-CONFIG` | 声明式 `config_root/*.json` | ✅ | `contracts/config-bundle.schema.json` |
| `D-MCP-ENV` | `mcpServers` 注入信封 | ✅ | `contracts/mcp-servers.schema.json` |
| `D-OPENAPI` | REST `/v1` 可校验子集 | ◐（骨架） | `contracts/openapi.yaml` |
| `D-EVENT` | 事件类型、信封、过滤、保留 | ✅ | `contracts/event-catalog.md` |
| `D-ERROR` | 错误码、HTTP、可重试性 | ✅ | `contracts/error-catalog.md` |
| `D-TOOL` | MCP 工具、参数、scope、风险 | ✅ | `contracts/mcp-tool-catalog.md` |
| `D-WS` | WS 帧 schema | ✗ | 仅行为表：[12 §3](12-access-plane.md) |
| `D-MANIFEST` | 插件 manifest schema | ✗ | 字段散见 [05 §4.9](05-mechanisms.md)、[14 §10.2](14-config-reference.md) |
| `D-NOTIF` | Notification / Delivery / Reply schema | ✗ | 逻辑结构：[05 §5.12.3–5.12.4](05-mechanisms.md) |
| `D-SUBSCRIPTION` | EventSubscription 配置/回调 | ✗ | 行为：[05 §2.8](05-mechanisms.md) |
| `D-WEBHOOK-DELIVERY` | WebhookDelivery 资源 | ◐ | [03](03-domain-model.md)、[05 §2.5](05-mechanisms.md) |
| `D-SNAPSHOT` | Config Snapshot / Change | ✅（Go 定义） | [02 §5.2.6](02-architecture.md) |

---

## 2. 外部线协议

### 2.1 ACP Client ↔ Agent（`W-ACP`）

方向：`Client` = Supervisor / ACP 网关；`Agent` = 外部 ACP agent。

| 方向 | 方法 | v1 | v2 | 能力门控 | acp_prod |
| --- | --- | --- | --- | --- | --- |
| C→A | `initialize` | ✅ | ✅ | 首条 | ✅ |
| C→A | `authenticate` / `auth/login` / `logout` / `auth/logout` | ✅ | ✅ | auth | ❌ 禁用（`-32601`） |
| C→A | `session/new` | ✅ | ✅ | `session` | ✅ |
| C→A | `session/load` | ✅ | ❌ | `loadSession` | ◐ 仅 resume 不可用时回退（v1） |
| C→A | `session/resume` | ✅ | ✅ | 基线 / `sessionCapabilities.resume` | ✅ 首选恢复 |
| C→A | `session/prompt` | ✅ | ✅ | `session` | ✅ |
| C→A | `session/cancel`（通知） | ✅ | ✅ | `session` | ✅ |
| C→A | `session/close` / `session/delete` / `session/list` | ✅ | ✅ | 基线 / `session.delete` | ✅ |
| C→A | `session/set_mode` | ✅ | ❌ | 模式能力 | ◐ v1 兼容 |
| C→A | `session/set_config_option` | ✅ | ✅ | `configOptions` | ✅ |
| C→A | `tool_call/cancel` / `terminal/cancel` | ❌ / ❌ | ✅ / ✅ | 工具/终端 `capabilities.cancel` | ✅ v2 |
| A→C | `session/request_permission` | ✅ | ✅ | 基线 | ✅ → Approval |
| A→C | `session/update`（通知） | ✅ | ✅ | 基线 | ✅ → EventLog |
| A→C | `elicitation/create` / `elicitation/complete` | ✅ | ✅ | `elicitation.form` / `url` | ✅ |
| A→C | `fs/read_text_file` / `fs/write_text_file` | ✅ | ❌ | `fs.*` | ❌ 禁用（`-32601`） |
| A→C | `terminal/*`（create / output / wait_for_exit / kill / release） | ✅ | ❌ | `terminal` | ❌ 禁用（`-32601`） |
| 双向 | `$/cancel_request`（通知） | ✅ | ✅ | 无 | ✅ |

**ACP Prod 取舍**

- 不声明 `fs.*` / `terminal` / `auth.terminal` Client 能力；请求一律 `-32601`。
- 只支持 `session/resume` 优先、v1 `session/load` 回退；都不可用则明确失败，不静默新建。
- 能力以 `initialize` 协商结果为准；未知字段/枚举安全忽略。
- 错误码：`-32601` 方法不存在、`-32602` 参数错误、`-32022` 协议版本不支持，完整见 [10 §16](10-acp-capabilities.md)。

### 2.2 ACP 网关（`W-ACP-GW`）

| 项 | 规则 |
| --- | --- |
| 对外角色 | ACP server（终止外部 client 的 `initialize` / `session/new` / `load` / `resume` / `prompt` / `update`） |
| 对内角色 | ACP client（连真实 acp-server，保持 1:1 连接） |
| 端点 | 每个 agent 一个端点：stdio `acp-prod gateway --agent <key>` 或 HTTP `/acp/agents/{key}` |
| 准入 | Bearer / mTLS → `workspace + environment + scopes`；未声明的 agent → 404 |
| 归一化 | `cwd` / `mcpServers` 合并；不能借字段选中后端 agent；`acp_prod` MCP 不可覆盖 |
| 续接 | 外部断线不销毁会话；重连接走 `session/resume`（不支持则明确失败） |

### 2.3 MCP Server（`W-MCP`）

| 项 | 规则 |
| --- | --- |
| 传输 | stdio（由 `session/new.mcpServers` 注入）；Streamable HTTP（远程客户端，Bearer） |
| 协议 | MCP JSON-RPC；`initialize` / `tools/list` / `tools/call` |
| 工具 | `acp_` 前缀；一个工具对应一个 API 动作；目录见 [contracts/mcp-tool-catalog.md](../contracts/mcp-tool-catalog.md) |
| 权限 | `mcp:self` ⊂ `mcp:operator` ⊂ `mcp:admin`；默认 `self` |
| 审批 | 高风险动作进入 Approval；agent 不能自批 |
| 边界 | 不提供审批决定、escalation reply、出站回调订阅、身份管理、原始文件/shell/任意 URL |
| 结果 | 有界 JSON（默认 20，最大 100）；不含 secret/内部路径/跨租户数据 |
| 幂等 | 所有写工具接受 `idempotency_key` |
| 审计 | `surface=mcp`、`session_id`、`tool`、`decision`、`latency`、`result` |

### 2.4 REST `/v1`（`W-REST`）

| 项 | 规则 |
| --- | --- |
| 认证 | Bearer（API Key / OIDC 短期 token）；scope `resource:action` |
| 幂等 | 副作用 `POST` 接受 `Idempotency-Key`；作用域 `(workspace, method, path, key)`，保留 24h；同 key 异 body → `409 idempotency_conflict` |
| 分页 | 游标 `limit`（默认 20，最大 100）+ `after`；响应 `{data, has_more, next_cursor}` |
| 并发 | `ETag` + `If-Match`；不匹配 `412 precondition_failed` |
| 错误 | RFC 9457 `application/problem+json`；稳定 `code` |
| 异步 | 长操作 `202 + id`；结果经 WS/SSE、查询或回调 |
| 版本 | 只做加法；破坏性变更走 `/v2`，`/v1` 保留 ≥ 6 个月 |
| 资源族 | Agents / Sessions / Turns / Approvals / Triggers / Webhooks / Senders / Messages / Channels / Bindings / Supervision / Escalations / Events / Usage / Audit / Config / MCP tokens |

### 2.5 WebSocket `/v1/ws`（`W-WS`）

握手：`Sec-WebSocket-Protocol: acp.realtime.v1`；`Authorization: Bearer` 或一次性 ticket。

| 方向 | 帧 `type` | 关键字段 |
| --- | --- | --- |
| C→S | `hello` | `protocol_version`, `client`, `resume_from?` |
| C→S | `subscribe` / `unsubscribe` | `subscriptions[{id, filters, from_seq?}]` / `ids[]` |
| C→S | `ack` | `subscription_id`, `seq` |
| C→S | `command` | `method`, `params`, `idempotency_key?` |
| C→S | `ping` / `close` | `ts` / `code`, `reason` |
| S→C | `welcome` | `protocol_version`, `heartbeat_interval_ms`, `max_buffer`, `resume_supported` |
| S→C | `subscribed` | `id`, `cursor` |
| S→C | `event` | `subscription_id`, `event` |
| S→C | `command_result` | `id`, `ok`, `result` / `error` |
| S→C | `pong` / `lag` / `resync` / `error` / `bye` | 见 [12 §3.2](12-access-plane.md) |

命令白名单：`session.snapshot` / `session.complete` / `turn.create` / `turn.cancel` / `approval.decide` / `escalation.reply`。关闭码 `4400–4499` 为自定义区间；`4401` 认证/空闲、`4408` pong 超时、`1013` 过载。

### 2.6 SSE（`W-SSE`）

- 单向事件流，`Last-Event-ID` = WS `resume_from`，共享同一 `seq` 游标。
- 溢出发 `resync`；客户端拉快照后按新游标续订。
- 仅作实时降级；命令仍需 REST 或 WS。

### 2.7 CLI（`W-CLI`）

- 薄客户端：所有命令映射到公开 `/v1` 或 WS；无本地权威状态。
- 全局约定：`--api/--env/--workspace/--output json|table|yaml/--timeout/--idempotency-key/--dry-run`。
- 退出码 `0/2/3/4/5/6/7/8/9`，错误 `problem+json` 到 stderr。
- 命令族：`serve/login/config/sessions/turns/events/approvals/agents/triggers/webhooks/senders/messages/channels/escalations/mcp/db`。

### 2.8 Webhook Ingress（`W-WH`）

| 阶段 | 行为 |
| --- | --- |
| 路由 | `/hooks/{endpoint_key}`；key 32 bytes 随机；404 不区分不存在/停用 |
| 顺序 | 限流 → body 上限 → 时间戳窗口（±5min）→ HMAC-SHA256 → 去重 → 持久化 delivery → 匹配 trigger → 入队 → 202 |
| 去重 | `X-ACP-Delivery` > `Idempotency-Key` > body SHA-256；默认 24h |
| 状态 | `received / verified / rejected / duplicate / no_match / matched / failed` |
| 响应 | 固定 `202 {delivery_id, status}`；`duplicate` 返回原 delivery |
| 重放 | `POST /v1/webhook-deliveries/{id}/replay`；不重新验签；沿用 `delivery_id` |
| 安全 | 强制 HMAC、时间窗、常量时间比较、body 上限、SSRF 拒绝 |

### 2.9 Email / Callback / Channel 平台

| 接口 | 关键契约 |
| --- | --- |
| Email 出站 | `Sender(type=email)` → `Message(kind=email)`；`conversation_token`；`provider_message_id`；SPF/DKIM/DMARC 检查项由 `/verify` 返回 |
| Email 入站 | Provider webhook / IMAP；`In-Reply-To` / `References` + `conversation_token`；找不到 → `unrouted` 队列，不丢弃 |
| EventSubscription | 仅 HTTPS；HMAC；不跟随重定向；超时/响应体上限；`callback.delivered/failed/dead_letter`；dead 单条 `replay` |
| Channel 平台 | 入站归一 `channel.inbound`；去重 `(binding_id, platform_message_id)`；出站 5 类 `message/question/error/files/idle`；单向需显式标记 |

### 2.10 Channel 插件协议（`W-CH-PROTO`）

传输：stdio，一行一个 JSON（JSON-RPC 2.0）；`process` 形态必需，`builtin`/`source` 直接 Go 调用。

| 方向 | 方法 | 说明 |
| --- | --- | --- |
| Host→Plugin | `hello` | 协议版本、channel 名、config、state_dir |
| Plugin→Host | `welcome` | 插件版本、能力 |
| Host→Plugin | `start` / `stop` | 启停 |
| Host→Plugin | `output` | `{binding_id, kind, text, questions, files, seq}` |
| Plugin→Host | `send` | `{binding_id, sender, text, images?, platform_message_id}` |
| Plugin→Host | `subscribe` / `unsubscribe` | 订阅会话输出 |
| Plugin→Host | `set_title` | 可选 |
| Plugin→Host | `ack` | 确认某条 output 已送达 |
| Plugin→Host | `health` | 心跳 |

限制：帧上限 16 MiB；单图 4 MiB；每 binding 有序队列（默认 256）；握手 10s / start-stop 30s / 普通请求 60s；崩溃仅置该 channel `failed`。

### 2.11 Notifier 协议（`W-NOTIF-PROTO`）

| 方向 | 方法 | 入参 | 出参 |
| --- | --- | --- | --- |
| outbound | `Send(notification)` | `NotificationEnvelope` | `Delivery{status, provider_message_id?, thread_anchor?, error?}` |
| inbound | `ReplySink(reply)` | `Reply{reply_token?, thread_anchor?, text, received_at}` | `ack` |

`Delivery.status ∈ {delivered, failed}`。至少一个 `delivered` → escalation `awaiting_reply`；全部失败 → escalation 保持 `open` 并退避重试。`NotificationEnvelope` 字段：`notification_id`、`escalation_id`、`text`（≤4 KiB）、`target`、`reply_token?`、`thread_anchor?`、`created_at`；总大小 ≤16 KiB；不含 secret/绝对路径/`session_id`。

---

## 3. 运行时端口（已形式化）

### 3.1 `ConfigProvider`（`P-CONFIG`）

```go
type ConfigProvider interface {
    Name() string
    Capabilities() Capabilities
    Load(ctx context.Context) (Snapshot, error)
    Watch(ctx context.Context) (<-chan Change, error)
    Publish(ctx context.Context, snap Snapshot) error
    Export(ctx context.Context, opts ExportOptions) (Bundle, error)
}

type Capabilities struct {
    Watch, Writeback, CAS, Namespaces bool
}
```

- `Snapshot{Provider, Generation, Hash, Files []RawFile, Locators}`；`Change{Reason, Locators, Hash}`。
- Provider 管介质 I/O、监听、哈希、命名空间；Core 管解析、schema、引用、diff/CAS、事件、审计。
- 错误：`ErrConflict`（409）、`ErrRejected`（422，JSON Pointer）、`ErrUnsupported`（501）。
- `file` 默认（Watch+Writeback）；`db` 预留（Watch via `LISTEN/NOTIFY`/poll，无 Writeback）。

### 3.2 `ChannelModule`（`P-CHANNEL`）

已定义的方法集见 §2.10；三种形态（`builtin`/`source`/`process`）实现同一逻辑接口。Host 只依赖方法，不链接平台 SDK；`process` 崩溃只置该 channel `failed`。

### 3.3 `SentinelNotifier`（`P-NOTIFIER`）

```go
type Notifier interface {
    Send(ctx context.Context, n NotificationEnvelope) (Delivery, error)
}
type ReplySink func(ctx context.Context, r Reply) error
```

`ReplySink` 的 `error` 只表示 Kernel 是否 ack（接收），不表示业务处理结果；业务结果由 escalation 状态机决定。

- Notifier 无策略、无状态、无 DB/EventLog/session 直连。
- 失败 fail-safe：只能导致“不动作 / 保持 open”，不能导致错误继续或错误关闭。
- 不变量 K1–K6 见 [05 §5.12.6](05-mechanisms.md)。

---

## 4. 隐含接口（尚未形式化）

以下签名是历史设计示例。实现与差异请对照 [端口契约](../architecture/port-contracts.md) 和 Go 定义。

| 端口 | 当前行为来源 | 缺口 |
| --- | --- | --- |
| `AgentAdapter` | 03 §3、14 §3.2 | 无 `Command/Environment/Negotiate` 统一签名；adapter registry 只在文档 |
| `Supervisor` | 02 §3 | 会话生命周期/回收/resume 行为完整，无端口签名 |
| `Scheduler` | 02 §5、05 §1 | `next_run_at`、抢占、misfire 行为，无 `ClaimDue/Complete` |
| `TurnQueue` | 03 §Turn、05 §1 | FIFO/单活跃/有界深度，无 Enqueue/Claim/Ack |
| `SenderTransport` | 05 §3 | email/webhook 共用 Message，无 transport 接口 |
| `SecretResolver` | 14 §11、07 | `env:/file:/cred://` 解析行为，无 Resolver 签名 |
| `ResourceStore` | 02 §10、12 | SQLite/Postgres 语义，无 CRUD/事务端口 |
| `EventLog`/`EventBus` | 03 §8、02 §4 | append/read/subscribe 行为，无签名 |
| `Outbox`/`DeliveryQueue` | 02 §4、03 | 状态机/租约/死信，无端口 |
| `IdempotencyStore` | 04 §1.3 | `(workspace, method, path, key)` 语义，无端口 |
| `AuditLog`/`UsageStore` | 07 §8、11 FR-OPS | 只追加/聚合行为，无端口 |
| `ObjectStore` | 02 §10 | 转录/附件引用，无端口 |
| `ApprovalService` | 03 §Approval | 请求/决定/过期，无端口 |
| `WebhookMatcher` | 05 §2 | 条件匹配/扇出，无端口 |
| `PluginHost` | 05 §4.9 | 生命周期行为完整，无 Host 接口 |
| `MCPToolAdapter` | 09 §5.3 | 工具目录是表，无 Adapter 生成契约 |
| `Authenticator` / `Authorizer` | 04 §1.2、09 §5.4、12 §6 | 认证/scope 行为有，无端口签名 |
| `RateLimiter` | 07 §4–§5 | 分层限流语义有，无 Token/Decision 签名 |
| `SchemaRegistry` | 02 §5.2、14 | 校验行为有，无统一 Validator 端口 |
| `Observer` | 07 §8 | 指标/日志/追踪行为有，无端口 |
| `Health` | 07/16 | 无 `/healthz` `/readyz` 端点定义 |

**横切端口建议签名（历史设计）**

```go
type Authenticator interface {
    Authenticate(ctx context.Context, credential Credential) (Principal, error)
}

type Authorizer interface {
    Authorize(ctx context.Context, principal Principal, action Action, resource ResourceRef) error
}

type RateLimiter interface {
    Allow(ctx context.Context, key RateKey) (Decision, error)
}

type SchemaRegistry interface {
    Validate(ctx context.Context, kind string, raw []byte) (Document, error)
}

type Observer interface {
    Event(ctx context.Context, name string, attrs map[string]any)
    Span(ctx context.Context, name string) (context.Context, func())
}
```

**建议签名（历史示例）**

```go
type AgentAdapter interface {
    Key() string
    Command(spec AgentSpec) (argv []string, err error)
    Environment(spec AgentSpec) ([]string, error)
    Negotiate(ctx context.Context, conn ACPConn) (AgentCapabilities, error)
}

type Supervisor interface {
    Ensure(ctx context.Context, spec SessionSpec) (SessionHandle, error)
    Prompt(ctx context.Context, sessionID string, input TurnInput) (TurnID, error)
    Cancel(ctx context.Context, turnID string) error
    Resume(ctx context.Context, sessionID string) error
    Close(ctx context.Context, sessionID string) error
}

type Scheduler interface {
    Next(ctx context.Context, spec TriggerSpec) (time.Time, error)
    ClaimDue(ctx context.Context, now time.Time, limit int) ([]TriggerRun, error)
    Complete(ctx context.Context, runID string, result RunResult) error
}

type TurnQueue interface {
    Enqueue(ctx context.Context, sessionID string, input TurnInput) (TurnID, error)
    Claim(ctx context.Context, sessionID string, lease time.Duration) (Turn, error)
    Ack(ctx context.Context, turnID string) error
    Nack(ctx context.Context, turnID string, retry bool) error
}

type SenderTransport interface {
    Type() string
    Send(ctx context.Context, msg Message) (Delivery, error)
    Verify(ctx context.Context, sender Sender) error
}

type SecretResolver interface {
    Resolve(ctx context.Context, ref SecretRef) ([]byte, error)
}

type ResourceStore interface {
    Get(ctx context.Context, kind string, key string) (Resource, error)
    Put(ctx context.Context, r Resource, expectedGeneration uint64) (uint64, error)
    Delete(ctx context.Context, kind string, key string) error
    List(ctx context.Context, kind string, cursor string) ([]Resource, string, error)
}

type EventLog interface {
    Append(ctx context.Context, events []Event) ([]uint64, error)
    Read(ctx context.Context, fromSeq uint64, limit int, filter Filter) ([]Event, uint64, error)
    Subscribe(ctx context.Context, filter Filter, fromSeq uint64) (<-chan Event, error)
}

type Outbox interface {
    Enqueue(ctx context.Context, d Delivery) error
    Claim(ctx context.Context, lease time.Duration, limit int) ([]Delivery, error)
    Ack(ctx context.Context, id string) error
    Nack(ctx context.Context, id string, retryAt time.Time) error
}

type ApprovalService interface {
    Request(ctx context.Context, req ApprovalRequest) (ApprovalID, error)
    Decide(ctx context.Context, id ApprovalID, decision Decision) error
    Get(ctx context.Context, id ApprovalID) (Approval, error)
    Expire(ctx context.Context, now time.Time) error
}
```

> 这些签名是**收敛建议**，不是已实现契约；实现前先补对应 schema 与错误目录。

---

## 5. 数据契约

| 契约 | 覆盖 | 缺口 |
| --- | --- | --- |
| `config-bundle.schema.json` | Agent / Sender / Pool / Trigger / Webhook / Channel / Binding / Session / Supervision / Plugin | db provider 数据表未入 schema |
| `mcp-servers.schema.json` | stdio/http、name、env/headers、数量和长度上限 | ACP v1/v2 线格式差异未在 schema 表达 |
| `openapi.yaml` | 核心资源骨架 | 不是全量端点；MCP/WS 不在 OpenAPI |
| `event-catalog.md` | 事件类型、信封、过滤、保留 | 新增 `mcp.server.failed` 已登记 |
| `error-catalog.md` | 错误码、HTTP、可重试 | 各端口自定义错误未全部收敛 |
| `mcp-tool-catalog.md` | 工具、参数、scope、风险 | 与 OpenAPI 的生成关系未在 CI 验证 |
| **WS 帧 schema** | — | 缺：帧 envelope、命令参数、close code 的 JSON Schema |
| **插件 manifest schema** | — | 缺：`plugin.json` 与 `plugins.json` 的统一 schema |
| **Notification/Delivery/Reply schema** | — | 只有逻辑字段表 |
| **EventSubscription schema** | — | 已补 OpenAPI `EventSubscriptionCreate/Update/Delivery`（P2） |
| **WebhookDelivery 资源 schema** | — | 字段散见 03/05 |
| **Health/Readiness** | — | 无 `/healthz` `/readyz` 定义 |

---

## 6. 横切不变量（适用于所有接口）

1. **单一资源服务**：所有写面最终落到同一资源操作、同一 `generation`、同一事件、同一审计（`surface ∈ {file,api,mcp,cli,ws}`）。
2. **单一执行原语**：所有机制最终注入回合；没有第二套执行路径。
3. **幂等**：副作用入口有唯一键；同 key 异 body 显式冲突。
4. **CAS / generation**：可变资源更新携带 `expected_generation` / `If-Match`；冲突显式 409/412。
5. **有界**：所有队列/缓冲/帧/响应体/结果有上限，溢出显式 `lag` / `resync` / 429。
6. **最小权限**：Bearer / scoped token / HMAC；跨环境 404；MCP 预设 `self → operator → admin`。
7. **不可信输入**：agent/平台/用户文本按不可信数据处理；不自动执行、不自动打开链接。
8. **失败安全**：Notifier/分类器/外部依赖失败只能“不动作 / 保持 open”，不能错误继续或关闭。
9. **重启可恢复**：持久化游标、`seq`、`applied`、outbox、升级 token；重启不重复/不丢失。
10. **版本化**：只做加法；破坏性变更走 `/v2` 或新协议版本；未知字段安全忽略。

---

## 7. 缺口优先级

| 优先级 | 缺口 | 建议 |
| --- | --- | --- |
| P0 | `AgentAdapter` / `Supervisor` / `Scheduler` / `TurnQueue` / `SenderTransport` / `ResourceStore` / `EventLog` / `Outbox` / `SecretResolver` 无签名 | 按 §4 建议签名落 Go 接口；先补错误目录与契约测试 |
| P0 | WS 帧 / 插件 manifest / Notification-Delivery-Reply 无 schema | 补 JSON Schema，并纳入 CI（EventSubscription 已在 P2 补 OpenAPI schema） |
| P1 | `MCPToolAdapter` 与 OpenAPI 生成关系未校验 | CI 做工具目录 ↔ OpenAPI 对账 |
| P1 | `db` ConfigProvider 只有数据模型，无 schema/迁移契约 | 补 `config_resources` / `config_snapshots` schema 与迁移工具 |
| P1 | managed 第三方 MCP 无配置入口 | v1 明确不支持；未来给 `sessions.json` 增加 `mcp_servers` |
| P2 | Health/Readiness、指标端点未定义 | 补 `/healthz` `/readyz` `/metrics` 契约 |
| P2 | 各端口自定义错误未统一 | 收敛到 `error-catalog.md`，按端口分组 |

---

## 8. 交叉引用

- 外部协议：[10](10-acp-capabilities.md)、[04](04-api-contract.md)、[12](12-access-plane.md)、[09](09-config-and-mcp.md)
- 机制：[05](05-mechanisms.md)、[15](15-pause-vs-done.md)
- 数据模型：[03](03-domain-model.md)、[14](14-config-reference.md)
- 契约：[contracts/](../contracts/)
- 需求：[11](11-prd.md) §5
