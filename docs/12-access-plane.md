---
type: Design
title: "12 · 接入平面设计"
description: "CLI / HTTP API / WebSocket / JSON 文件 / SQLite 五面统一契约"
tags: [api, architecture]
status: stable
---

# 12 · 接入平面设计（CLI / API / WS / JSON 文件 / SQLite）

> 接入平面（access plane）回答一个问题：**人和系统怎样“进入”运行时**。
> 运行时本身只有一份资源服务 + 一份事件日志；接入平面是它的**五个资源面适配器**（CLI / HTTP / WS / 文件 / SQLite），外加一个 **ACP 网关入口**，不是多套实现。
> 控制面契约以 [04-api-contract.md](04-api-contract.md) 为准；文件面与 MCP 见 [09-config-and-mcp.md](09-config-and-mcp.md)；本文补齐 **CLI、WebSocket、SQLite** 三种绑定与跨面一致性。需求/验收见 [11-prd.md](11-prd.md)；逐步控制流与数据流见 [13-cfg-dfg.md](13-cfg-dfg.md)。

## 0. 定位与边界

### 0.1 什么是接入平面

```
                ┌─────────────────────────────────────────────┐
   CLI ────────▶│                                             │
   HTTP API ───▶│            资源服务（Resource Service）        │──▶ 存储（SQLite / Postgres）
   WS ────────▶│   鉴权 · 校验 · 幂等 · generation · 事件 · 审计  │──▶ 事件日志（EventLog）
   JSON 文件 ──▶│                                             │──▶ outbox
   MCP ───────▶│                                             │
   ACP 网关 ───▶└─────────────────────────────────────────────┘   （对外 ACP server，对内 ACP client；见 02 §3.7）
   SQLite ───── 仅 runtime 进程直接访问（运维只读/备份）
```

- 接入平面只做**传输与表达**：认证、编码、分页、流控、断线续传；业务语义全部落在同一个资源服务。
- **没有隐藏能力**：任何一个面能做的事，要么在 `/v1` 有端点，要么在文件 schema 有定义；CLI/WS 都是薄映射。
- 核心 runtime 无自带特权 UI：`CLI` 是脚本/终端客户端，`WS`/`SSE` 是实时管道，`JSON 文件`是声明式面，`SQLite` 是本地持久层；单二进制 `app` 集成 WebUI/CLI 作为可选客户端。

### 0.2 接入面与权威性

| 面 | 使用者 | 形态 | 读 | 写 | 权威性 |
| --- | --- | --- | --- | --- | --- |
| **CLI** | 人、脚本、CI | `acp-prod` 命令 | ✅ | ✅（经 API） | 薄客户端，无业务逻辑 |
| **HTTP API** | TUI/SDK/第三方 | `/v1` REST | ✅ | ✅ | **控制面唯一公开契约** |
| **WebSocket** | TUI/SDK/实时消费者 | `/v1/ws` 双向帧 | ✅（事件流） | ✅（少量命令，映射 API） | 实时绑定，非第二套 API |
| **JSON 文件** | 人、Git、配置管理 | `<config_root>/*.json` | ✅ | ✅（`file` provider） | 声明式**权威源**（单机默认） |
| **SQLite** | **仅 runtime 进程** | `<config_root>/.acp-prod/state.db` | 进程内 | 进程内 | 运行时事实源；**不是公共接口** |
| MCP（参考 09） | ACP agent | MCP 工具 | ✅ | ✅（映射 API） | 适配器，权限预设门控 |
| **ACP 网关**（02 §3.7） | 外部 ACP client（TUI/IDE） | ACP JSON-RPC（stdio/HTTP） | ✅ | ✅（映射资源服务） | **透传入口**：对外 ACP server、对内 ACP client；按 `Agent.access_mode` 开启；**每个 agent 一个端点**（连接层选 agent，ACP 报文无 agent 字段） |

一句话：**声明式配置**可由“文件 / API / CLI / MCP”写；**运行时事实**只能由 runtime 写，经“API / WS / CLI”读；**SQLite 不对外**；**ACP 网关**是外部 ACP client 的透传入入口，不引入新的资源语义。

### 0.3 不变量

1. **单一资源服务**：所有写入最终调用同一组资源操作，产生同一 `generation`、同一事件、同一审计。
2. **单一执行原语**：所有机制最终都注入回合（`POST .../turns` 或等价内部入队），WS/CLI 不另开执行路径。
3. **事件是信号**：状态在资源表；WS/SSE 只是投影，可重放、可重同步。
4. **面不越权**：每个面有独立凭据与 scope；跨环境 404；DB 不暴露网络。
5. **有界**：所有队列/缓冲/帧/响应体有上限，溢出行为显式。
6. **可续传**：事件流有游标（`seq`），断线不重不漏（按 `event.id` 去重）。

## 1. 统一契约模型（五面共享）

这些语义由 04 §1 定义，所有面必须一致；CLI/WS 只是换了传输外壳。

| 项 | 规则 |
| --- | --- |
| ID | 带前缀 ULID（`sess_/turn_/trg_/whk_/snd_/msg_/chn_/cbd_/esc_/apr_/evt_`）；调用方不得解析 |
| 时间 | RFC 3339 UTC；`X-Request-ID` 回显为 `request_id` |
| 幂等 | 副作用 `POST` 接受 `Idempotency-Key`；作用域 `(workspace, method, path, key)`，保留 24h；同 key 异 body → `409 idempotency_conflict` |
| 分页 | 游标：`limit`（默认 20，最大 100）、`after`；响应 `{data, has_more, next_cursor}` |
| 异步 | 长操作 `202 + 资源 ID`；结果经 WS/SSE、查询、回调 |
| 并发 | 可变资源返回 `ETag`；更新支持 `If-Match`，不匹配 `412` |
| 错误 | RFC 9457 `application/problem+json`；`code` 稳定，客户端按 `code` 分支（见 `contracts/error-catalog.md`） |
| 认证 | Bearer（API Key / OIDC 短期 token）；webhook 用 HMAC；MCP 用 scoped token |
| 版本 | 只做加法；破坏性变更走 `/v2`，`/v1` 保留 ≥ 6 个月 |

### 1.1 写入来源标记

每次写入记录 `surface ∈ {file, api, mcp, cli, ws}`（DB 不作为业务写入面）。同一资源时间线上：

```
{key, generation, source, surface, file_path?, updated_at, actor}
```

`surface` 只影响审计与展示（“由文件管理”），不影响语义。CLI 写入标 `surface=cli`（它经 API，但保留来源），WS 命令标 `surface=ws`。

## 2. HTTP API 绑定（`/v1`）

- 基址 `https://<host>/v1`；webhook 入口 `https://<host>/hooks/{endpoint_key}`（不带 `/v1`）。
- 内容类型：JSON；流式 `text/event-stream`（SSE 降级）。
- 端点全量见 04 §2；OpenAPI（`contracts/openapi.yaml`）是可校验子集，以 04 为准。
- 认证/scope/限流/分页/幂等/ETag/错误/版本均按 04 §1。
- 资源端点分组：Agents、Sessions、Turns、Approvals、Triggers、Webhook、Senders/Messages、Channels、Supervision/Escalations、Events/Subscriptions、Usage/Audit；补充 `/v1/config/*`、`/v1/mcp-tokens`（09 §7；mcp token create/list/revoke 已接）。

### 2.1 同步 vs 异步

| 类别 | 行为 |
| --- | --- |
| 资源 CRUD | 同步返回资源或分页列表 |
| 回合 / 发送 / 触发执行 / 通道启动 | `202 + id`，结果异步 |
| 配置 apply / rollback | 同步返回 `generation` 或 `config_conflict`（可 `dry_run`） |
| 快照 | `GET /v1/sessions/{id}/snapshot` 一次拿状态、最近回合、待审批、usage |

### 2.2 SSE 与 WS 的关系

- **WS 是首选实时绑定**（§3）；**SSE 是单向降级**（04 §4）。
- 两者共用同一事件日志与 `seq` 游标：SSE 的 `Last-Event-ID` ≡ WS 的 `resume_from`。
- 会话级流用 SSE 即可；需要**多会话多路复用、双向命令、ack 回执**时用 WS。
- 任一通道溢出都发 `resync`（SSE `event: resync`，WS `{"type":"resync"}`），客户端拉快照后按新游标续订。

## 3. WebSocket 绑定（`/v1/ws`）

### 3.1 连接与握手

```text
GET /v1/ws
Upgrade: websocket
Sec-WebSocket-Protocol: acp.realtime.v1
Authorization: Bearer <token>          # TUI/CLI/SDK
# 或（无法设置头的环境）：先用 POST /v1/realtime-tickets 换取一次性 ticket
GET /v1/ws?ticket=<one-time-ticket>
```

- 子协议固定 `acp.realtime.v1`；服务端拒绝其他子协议（HTTP 400）。
- 握手鉴权失败 → `401`；token 环境与目标不符 → `404`（不泄露存在性）；scope 不足 → `403`。
- 初始帧（客户端）`hello`，服务端 `welcome` 后才允许订阅/命令。

### 3.2 帧格式

JSON 文本帧，一帧一条消息，UTF-8；不使用二进制帧。通用信封：

```json
{ "type": "...", "id": "cli-01J...", "ts": "2026-11-30T10:31:22.123Z", "payload": { } }
```

**客户端 → 服务端**

| type | 作用 | 关键字段 |
| --- | --- | --- |
| `hello` | 协商版本、声明客户端、请求续传 | `protocol_version`, `client`, `resume_from?` |
| `subscribe` | 新建订阅 | `subscriptions[]`: `{id, filters, from_seq?}` |
| `unsubscribe` | 取消订阅 | `ids[]` |
| `ack` | 确认已处理到某 seq | `subscription_id`, `seq` |
| `command` | 轻量命令（映射 API，见 §3.7） | `method`, `params`, `idempotency_key?` |
| `ping` | 心跳 | `ts` |
| `close` | 主动关闭 | `code`, `reason` |

**服务端 → 客户端**

| type | 作用 | 关键字段 |
| --- | --- | --- |
| `welcome` | 握手成功、下发参数 | `protocol_version`, `heartbeat_interval_ms`, `max_buffer`, `resume_supported` |
| `subscribed` | 订阅建立、给出起始游标 | `id`, `cursor` |
| `event` | 一条事件 | `subscription_id`, `event`（03 §8 信封） |
| `command_result` | 命令结果 | `id`, `ok`, `result` / `error` |
| `pong` | 心跳回应 | `ts` |
| `lag` | 慢消费者丢帧（显式缺口） | `dropped`, `from_seq`, `to_seq` |
| `resync` | 需要重新同步 | `reason`, `last_seq` |
| `error` | 协议/业务错误 | `code`, `message`, `request_id?` |
| `bye` | 服务端关闭 | `code`, `reason` |

### 3.3 订阅与过滤

`subscribe` 的每个订阅：

```json
{
  "id": "sub-A",
  "filters": {
    "session_id": "sess_01J...",
    "types": ["turn.*", "escalation.*", "anomaly.*"],
    "debug": false
  },
  "from_seq": 918273
}
```

规则：

- `types` 用前缀通配（`turn.*`）；空表示“该作用域全部”。
- `debug=true` 需 `admin:*`，否则 `403`；默认只发会话可见事件。
- 过滤维度只允许 `session_id`、`types`、`debug`；**不能跨 workspace/environment**（token 决定，服务端强制）。
- 每连接最多 20 个订阅、每订阅最多 100 个类型前缀；超限 `error code=too_many_subscriptions`。

### 3.4 顺序、去重、游标

- 同一订阅内事件按 `seq` 升序；`event.id` 唯一；客户端按 `event.id` 去重。
- `seq` 在 workspace 内单调；会话内是连续子序列（与 03 §8 一致）。
- `ack` 只用于服务端回收缓冲/优化，**不影响正确性**；客户端实际以 `event.id` 去重。
- 订阅建立时若带 `from_seq`，服务端从事件日志回放（见 §3.5）；`subscribed.cursor` 给出实际起点。

### 3.5 断线续传

```mermaid
sequenceDiagram
    participant C as Client
    participant W as WS Gateway
    participant L as EventLog

    C->>W: hello {protocol_version, resume_from: 918290}
    W->>L: 查询 seq >= 918291（窗口内）
    alt 窗口内
        W-->>C: welcome {resume_supported:true}
        W-->>C: subscribed {cursor: 918291}
        W-->>C: event*（补发缺口）
    else 超出窗口
        W-->>C: welcome {resume_supported:false}
        W-->>C: resync {reason:"gap_too_old", last_seq: 918290}
        Note over C: 拉 GET /snapshot，取新 cursor 后重新订阅
    end
```

- **回放窗口**默认 5 min 或最近 10k 事件（取先到者），可配；超出则 `resync`。
- `resume_from` 早于保留期（30 天）或未来值 → `resync`。
- 重连退避由客户端实现（指数 + 抖动）；服务端不主动替客户端重连。

### 3.6 心跳、超时、关闭码

| 项 | 值 |
| --- | --- |
| 服务端心跳 | 每 15s 发 `ping`（对齐 SSE keepalive） |
| 客户端要求 | 30s 内回 `pong`，否则服务端关闭 `4408 pong_timeout` |
| 空闲 | 5 min 无有效帧关闭 `4401 idle` |
| 认证过期 | token 到期时 `4401 auth_expired`，客户端重新换票 |
| 服务端过载 | `1013 try_again_later` + 退避 |
| 协议错误 | `4400 bad_frame` / `4402 protocol_violation` |
| 正常关闭 | `1000` |

自定义关闭码区间 `4400–4499` 属于本协议；客户端应据码决定“重连 / 重新认证 / 拉快照”。

### 3.7 轻量命令（映射 API，不是第二套 API）

WS 的 `command` 是**多路复用便利**，允许的方法白名单最小化：

| `method` | 等价 HTTP | scope | 幂等 |
| --- | --- | --- | --- |
| `session.snapshot` | `GET /v1/sessions/{id}/snapshot` | `sessions:read` | 只读 |
| `session.complete` | `POST /v1/sessions/{id}/complete` | `supervision:*` | 需 `idempotency_key` |
| `turn.create` | `POST /v1/sessions/{id}/turns` | `turns:write` | 需 `idempotency_key` |
| `turn.cancel` | `POST /v1/turns/{id}/cancel` | `turns:write` | 天然幂等 |
| `approval.decide` | `POST /v1/approvals/{id}/decide` | `sessions:write` | 需 `idempotency_key` |
| `escalation.reply` | `POST /v1/escalations/{id}/reply` | `supervision:*` | 需 `idempotency_key` |

规则：

- 每个命令复用 HTTP 同一处理器与同一校验；`command_result.ok=false` 时 `error` 结构与 problem+json 同字段（`code/status/detail`）。
- 缺 `idempotency_key` 的写命令被拒绝（`error code=idempotency_required`）。
- **不**通过 WS 做资源 CRUD、配置 apply、身份管理；那些走 HTTP/CLI。
- 写命令的 `surface=ws`；审计同时记录连接 `request_id`。

### 3.8 背压（端到端）

```mermaid
flowchart LR
    W["事件写入（单写者）"] --> L["EventLog（seq）"]
    L --> B1["连接 A 缓冲（2000/4MiB）"]
    L --> B2["连接 B 缓冲"]
    B1 -->|慢| LAG1["lag + resync"]
    B2 -->|正常| OUT2["发送"]
```

- 每连接独立有界缓冲（默认 2000 事件 / 4 MiB）；**绝不**让慢连接阻塞事件写入或其他连接。
- 溢出策略：标记 `lag{dropped, from_seq, to_seq}`，随后发 `resync`；客户端必须拉快照再续订。
- v1 的 EventLog 订阅缓冲由 `ACP_PROD_EVENT_SUB_BUFFER` 配置（默认 1024，范围 4..65536）；溢出时该订阅跳过缺口并向绑定发出 `resync{reason:"lag", last_seq:<最后已送达 seq>}`，不阻塞其他连接或写者。
- 每连接入站命令限速（默认 50/s），超限 `error code=rate_limited`。
- 服务端发送队列超过水位时优先保 `control` 帧（`error/resync/bye`），可丢事件帧但必给 `lag`。

### 3.9 扇出拓扑

- 单机：进程内 fanout，直接读 EventLog 投影；无 broker。
- 规模化：API 节点各自读 DB/或订阅 fanout（NATS/Redis 仅加速），事实源仍是数据库；跨节点断线续传按 `seq` 回放。
- **不保证跨连接全局顺序**；只保证同一订阅内按 `seq` 有序。

## 4. JSON 文件绑定

文件面是 `file` provider 的权威源实现，设计见 09 §2–§4；Provider 端口与 `db` 实现见 [02 §5.2.6](02-architecture.md)。这里只列接入平面相关约束。

- **Provider 抽象**：文件与 DB 是同一 `ConfigProvider` 端口的两种实现；`authority` / `--authority` 只选择预设，接入面不感知实现。
- 布局：`<config_root>/acp_prod.json` + `agents.json` / `senders.json` / `sender-pools.json` / `triggers.json` / `webhooks.json` / `channels.json` / `bindings.json` / `sessions.json` / `supervision.json` / `plugins.json` + `.acp-prod/`（`state.db`、`applied.json`、`conflicts/`、`rejected/`）。`plugins.json` 与 `plugins/` 仅管理员维护，不对 agent 暴露。除 `acp_prod.json` 外均可缺失（缺失 = 空集合），详见 [09 §2](09-config-and-mcp.md)。
- 单一环境：一个 config root 属于一个 `environment`；多环境用 `envs/<env>/`，互不读取。
- 写入语义：`file` provider 下文件即真相，API/CLI/MCP 写入后回写文件；`db` provider 下只写数据库，文件经 `config/apply` 导入。
- 监听（file provider）：fsnotify + 500ms 防抖；忽略 `.acp-prod/`、临时文件、回写回声（`file_hash`）。
- 失败：非法快照整份拒绝 → `.acp-prod/rejected/`（带 JSON Pointer）；并发冲突 → `.acp-prod/conflicts/` + `config_conflict`。
- 删除：默认 `orphan`（标记 `file_missing`），可选 `delete`。
- 安全：只放 `secret_ref`/`credential_ref`；含引用的文件 0600、目录 0750；`config_root` 建议在 agent 工作目录外或只读挂载。

文件面与其它面的关系见 §7。

## 5. SQLite 绑定（本地持久层，非公共接口）

### 5.1 角色

- SQLite 是 v1 单机的**运行时事实源**：资源、事件、outbox、队列、租约、applied、审计、用量。
- **只有 `acp-prod` 进程写它**；客户端/agent/第三方**不得**直接读写 DB（会绕过鉴权、幂等、generation、审计）。
- 运维可经 CLI 只读/备份；`sqlite3` 直连仅限诊断只读，且需运维权限与审计。

### 5.2 物理布局与参数

| 项 | 值 |
| --- | --- |
| 路径 | `<config_root>/.acp-prod/state.db`（`-wal`、`-shm` 同目录） |
| 模式 | WAL；`busy_timeout`（默认 5s）；`foreign_keys=ON` |
| 写者 | 单写 actor，`BEGIN IMMEDIATE` 串行；读并发（WAL 快照） |
| 同步 | `synchronous=FULL`（单机 durability 优先）；容量换吞吐可评估 `NORMAL` |
| 权限 | 目录 0700，文件 0600；主密钥文件 0600 |
| 网络 | **不监听任何端口**；仅本机文件访问 |
| 迁移 | 版本化、门控、前向 + 备份；禁止自动不可逆迁移 |

### 5.3 表分组（逻辑）

| 组 | 表 | 说明 |
| --- | --- | --- |
| 身份 | `workspaces / environments / users / api_keys / mcp_tokens` | 密钥只存哈希 |
| 凭据 | `credentials` | 信封加密密文 + 元数据；永不存明文（见 [14 §11.3](14-config-reference.md)） |
| Agent/会话 | `agents / sessions / turns` | status、wait_reason、usage、租约 |
| 声明式资源 | `triggers / webhook_endpoints / senders / sender_pools / channels / channel_bindings / sessions / supervision / event_subscriptions` | + `generation/source/surface/file_path/file_hash` |
| 运行时记录 | `webhook_deliveries / messages / suppressions / escalations / approvals` | 状态机 + 唯一键 |
| 事件/外发 | `events / outbox` | `(workspace_id, seq)` 唯一；outbox 退避 |
| 队列/租约 | `turn_queue / job_leases` | 事务 + 租约列抢占 |
| 配置状态 | `applied`（key→file_hash/generation） | 支持对账 |
| 运维 | `audit_logs / usage_records / quotas` | 只追加 / 聚合 |

### 5.4 访问边界

- **进程内**：资源服务、scheduler、supervisor、worker 都经同一 DB 抽象；禁止绕过资源服务直接改业务表。
- **CLI 管理**：`acp-prod db backup|vacuum|check|migrate|shell --read-only`；不暴露网络。`backup`/`check` 可在线运行，`vacuum`/`migrate` 需停运行时（当前未实现运行实例探测，靠 SQLite 文件锁/忙等待；`shell` 为一次性只读查询）。
- **禁止**：外网暴露、多进程同时写（单机形态）、把 DB 文件当共享盘、第三方直连写入。
- **规模化**：同语义迁移到 Postgres；SQLite 不再是事实源，但“DB 不对外”的约束不变。

### 5.5 备份/恢复/完整性

- 备份：`VACUUM INTO` 快照 + 配置目录 + 本地对象目录 + 主密钥（0600）一起打包；RPO = 快照间隔。
- 恢复：停止进程 → 还原文件 → `PRAGMA integrity_check` → 启动对账（hash vs `applied`/DB）。
- 完整性：启动时 `quick_check`；失败则拒绝服务（fail closed）并提示恢复，不自动“修复”业务数据。
- 迁移：启动前备份；失败回滚到备份；迁移版本记入审计。

## 6. CLI 绑定（`acp-prod`）

> 本节是摘要；**全部命令、参数、映射端点、scope 与退出码以 [16-cli-reference.md](16-cli-reference.md) 为准。**

### 6.1 定位

- CLI 是**薄客户端**：默认经 `/v1`/WS 操作；`serve` 启动运行时，`mcp` 启动 MCP server，`gateway` 启动 ACP 网关 stdio 前端（[02 §3.7](02-architecture.md)），`db` 做本地管理员操作。
- 不含业务逻辑、不直连 SQLite（除 `db` 子命令）、不缓存真相（可缓存只读快照但需 TTL+失效）。

### 6.2 命令树（v1）

```text
acp-prod
├── serve                     启动运行时（单机默认；--config-root --listen --authority）
├── login / logout / whoami    OIDC 设备码/loopback → 短期 token；whoami 显示 workspace/env/scopes
├── config
│   ├── get | export | status | validate
│   └── apply [--dry-run] | resolve | rollback
├── sessions   ls | get | create | delete | resume | snapshot
├── turns      create | ls | get | cancel
├── events     tail [--follow] | history
├── approvals  ls | get | decide
├── agents     ls | get | catalog | register | update | delete | probe
├── triggers   ls | get | create | update | delete | run | activate | deactivate
├── webhooks   endpoints ... | deliveries ... | replay
├── senders    ls | get | create | update | delete | verify | pools ...
├── messages   send | get | replay
├── channels   ls | get | create | update | delete | start | stop | health | bindings ...
├── escalations ls | get | reply | resolve | reopen
├── keys       ls | create | revoke
├── mcp        serve | tokens ls|create|revoke
├── gateway                    ACP 网关 stdio 前端（--agent <key>；由 TUI/IDE 作为 agent 条目拉起）
├── usage      show
├── audit      export
├── db         backup | vacuum | check | migrate | shell --read-only
└── version | completion <shell>
```

命令 ↔ API 一一映射（例如 `triggers create` → `POST /v1/triggers`）；`--help` 显示对应端点与 scope。

### 6.3 全局参数

| 参数 | 说明 |
| --- | --- |
| `--api <url>` | API 基址（覆盖 profile） |
| `--env dev\|test\|uat\|prod` | 环境（硬边界；与 token 绑定一致） |
| `--workspace <id>` | 工作区 |
| `--output json\|table\|yaml` | 输出；非 tty 默认 `json` |
| `--no-color` | 关闭颜色 |
| `--timeout <dur>` | 请求超时（默认 30s） |
| `--idempotency-key <k>` | 覆盖自动生成的 UUIDv7 |
| `--dry-run` | 仅对 `config apply` / 破坏性操作有意义 |
| `--token-stdin` | 从 stdin 读 token（避免 argv/历史泄露） |

### 6.4 配置与凭据

- Profile 文件：`~/.config/acp-prod/config.json`（建议 0600，无 token）；结构 `profiles.<name>.{api_url, workspace, env, token_file}`。
- Token：当前构建只支持 0600 token_file（强制）；不写 argv、不写日志、不写 shell history；keychain/OIDC login 未实现。
- 环境切换：`--env` 必须与 token 绑定环境一致，否则 404；不存在“一把 key 跨环境”。
- 对应的 CLI 环境变量（`ACP_PROD_API_URL` / `ACP_PROD_PROFILE` / `ACP_PROD_TOKEN` 等）与优先级见 [14-config-reference.md §13.12](14-config-reference.md)。

### 6.5 退出码

| 码 | 含义 |
| --- | --- |
| 0 | 成功 |
| 2 | 用法错误 |
| 3 | 未找到（404） |
| 4 | 认证/授权失败（401/403） |
| 5 | 冲突（409，含 `config_conflict`/`idempotency_conflict`） |
| 6 | 前置条件失败（412） |
| 7 | 限流（429） |
| 8 | 超时 |
| 9 | 服务不可用（5xx/连接失败） |

### 6.6 可靠性与脚本友好

- 写命令自动生成 `Idempotency-Key`（UUIDv7）；对 5xx/超时以**同一 key** 重试（有限次，指数退避）。
- `--output json` 输出稳定字段 + `request_id`；错误输出 problem+json 到 stderr，退出码区分类别。
- `events tail --follow` 走 WS（不可用则 SSE），断线自动重连续传（`resume_from`）。
- 所有命令支持 `--help`；提供 shell completion；CI 友好（无交互、稳定输出、可 `--json`）。

### 6.7 CLI 不是 UI，也不是第二套 API

- CLI 不实现任何服务端没有的能力；新增命令必须先有 API 端点与契约测试（08 ADR-003 约束）。
- CLI 不直连 agent 进程、不读 `.acp-prod/state.db`（除 `db` 子命令）、不解析内部 ID 结构。
- 破坏性操作（`delete`/`rollback`/`resolve`）要求显式确认或 `--yes`，并记录审计。

## 7. 跨面一致性

### 7.1 同一动作在五面

| 动作 | JSON 文件 | HTTP API | CLI | WS 命令 | SQLite |
| --- | --- | --- | --- | --- | --- |
| 建 trigger | 编辑 `triggers.json` | `POST /v1/triggers` | `triggers create` | ✗（走 HTTP） | ✗ |
| 改 trigger | 编辑文件 | `PATCH /v1/triggers/{id}` | `triggers update` | ✗ | ✗ |
| 跑 trigger | ✗ | `POST .../run` | `triggers run` | ✗ | ✗ |
| 发消息 | ✗ | `POST /v1/messages` | `messages send` | ✗ | ✗ |
| 注入回合 | ✗ | `POST .../turns` | `turns create` | `turn.create` | ✗ |
| 订阅事件 | ✗ | `GET .../events`（SSE） | `events tail` | `subscribe` | ✗（进程内） |
| 读快照 | ✗ | `GET .../snapshot` | `sessions snapshot` | `session.snapshot` | ✗ |
| 声明完成 | ✗ | `POST .../complete` | `sessions complete` | `session.complete` | ✗ |
| 回复升级（人） | ✗ | `POST .../reply` | `escalations reply` | `escalation.reply` | ✗ |
| 审批 | ✗ | `POST .../decide` | `approvals decide` | `approval.decide` | ✗ |
| 备份 | ✗ | ✗ | `db backup` | ✗ | `VACUUM INTO`（进程内） |

结论：**声明式**动作四写面（文件/API/CLI/MCP）等价；**运行时**动作只经 API/CLI/WS，最终由 runtime 写 DB。

### 7.2 一致性与冲突

- 同一资源同一时刻只有一个已提交 `generation`；所有面读到的是同一代。
- 并发写：`expected_generation`/`If-Match`/`file_hash` 三选一做 CAS；冲突显式 `409 config_conflict`/`412`，落败版本保留。
- 读己之写：写成功后，同 token 的后续读（API/WS/CLI）看到新 generation；WS 订阅者通过 `config.applied` 事件感知。
- 事件与审计：每次写入发同一组领域事件与同一条审计（`surface` 区分）。
- 回写：`file` provider 下 API/CLI/MCP 写入回写文件；回写失败 `writeback_pending`，启动对账修复。
- **文件编辑不区分作者**：agent 直接改文件会被当作“人类文件变更”，所以建议 config root 对 agent 只读（09 §5.7）。

### 7.3 快照与实时

典型客户端接入序列：

```mermaid
sequenceDiagram
    participant C as CLI / TUI / SDK
    participant A as HTTP API
    participant W as WS
    C->>A: GET /v1/sessions/{id}/snapshot
    A-->>C: 状态 + 最近回合 + 待审批 + usage + cursor(seq)
    C->>W: hello + subscribe {from_seq: cursor}
    W-->>C: subscribed {cursor}
    loop 实时
        W-->>C: event (turn.*, escalation.*, anomaly.*)
        C->>W: ack (可选)
    end
    C->>A: POST /v1/sessions/{id}/turns (Idempotency-Key)
    A-->>C: 202 {turn_id}
    C->>W: command turn.create（可选；与 HTTP 二选一）
```

原则：**先快照后订阅**，避免“订阅前的洞”；`cursor` 来自快照，订阅从其后开始。

## 8. 认证与授权矩阵

| 面 | 凭据 | 绑定 | 典型 scope | 失效 |
| --- | --- | --- | --- | --- |
| HTTP API | `Authorization: Bearer <api_key>` | workspace+env | 按 key 配置 | 过期/撤销 → 401 |
| HTTP API（交互） | OIDC 短期 token | workspace+env+user | 按角色 | 1h → 401 |
| WS | Bearer 或一次性 ticket | workspace+env | 同 HTTP | 到期 `4401` |
| JSON 文件 | 文件系统权限（0600/0750） | config root 属环境 | 无网络 scope | 读不到即失败 |
| SQLite | 文件系统权限（0600）+ 本机 | 单环境 | 仅 runtime | 非本进程不可写 |
| CLI | 0600 token_file（keychain 未实现） | profile（env） | 同 token | 同 HTTP |
| Webhook 入口 | endpoint HMAC secret | endpoint（env） | 无 | 错签 401 |
| MCP | scoped token | ws+env+session | `mcp:self/operator/admin`；self 仅能操作 target.session=自身会话的 trigger，Webhook/投递全拒绝；不能 reply escalation / 改 supervision policy，只能声明本会话完成 | 撤销 → 401 |
| ACP 网关 | 传输层 Bearer / mTLS | ws+env+scopes | `session:new` / `session:prompt` 等 | 撤销 → 连接拒绝 |

授权规则：

- 每个请求按 `(workspace, environment)` 双过滤；跨环境/跨租户 → 404。
- scope 用 `resource:action`；缺 scope → 403 `insufficient_scope`。
- WS 订阅的过滤维度不得超出 token 作用域；服务端强制，不信任客户端。
- SQLite 无“授权”概念，因为它**不对外**；任何能直连文件的进程必须在 OS 层被隔离。

## 9. 错误模型（跨面）

| 面 | 载体 | 说明 |
| --- | --- | --- |
| HTTP | `application/problem+json` | `type/title/status/detail/code/request_id/errors/retry_after` |
| WS | `error` 帧 | `{code, status, detail, request_id?}`，字段与 problem+json 对齐 |
| CLI | stderr problem+json + 退出码 | 退出码按 §6.5；`--output json` 保持稳定 |
| 文件 | `.acp-prod/rejected/` 副本 + `config.rejected` 事件 | 带 JSON Pointer |
| SQLite | 不面向用户 | 仅进程内错误 + 审计/日志；暴露为 API 5xx |

稳定 `code` 见 `contracts/error-catalog.md`；客户端按 `code` 分支，不解析 `detail`。

## 10. 限流与配额（按面）

| 面 | 维度 | 超限 |
| --- | --- | --- |
| HTTP | workspace / key / endpoint / session | `429 rate_limited` + `Retry-After` |
| WS | 连接数 / 订阅数 / 入站命令速率 / 出站缓冲 | `error code=rate_limited` / `lag` / `1013` |
| 文件 | 防抖合并 / apply 最小间隔与速率 | 合并或拒绝，避免抖动风暴 |
| SQLite | 单写者吞吐 | 写队列有界；超时返回 503，不无界排队 |
| Sender | sender / workspace / recipient domain | `quota_exceeded` |
| Webhook | per endpoint（鉴权前限流） | 429，不丢已接收 delivery |

## 11. 失败模式

| 情况 | 表现 | 处理 |
| --- | --- | --- |
| API 不可用 | CLI/WS/第三方失败 | 快速失败 503 + `retry_after`；客户端退避 |
| WS 断线 | 事件中断 | 客户端 `hello.resume_from` 续传；超窗 `resync` |
| WS 慢消费者 | 缓冲溢出 | `lag` + `resync`；不阻塞写者 |
| 认证过期 | 401 / `4401` | 更换/重新读取 token；WS 重新握手（OIDC login 未实现） |
| 文件非法 | apply 拒绝 | 保留最后良好配置；`config.rejected`；线上不变 |
| 文件/API 并发 | 409/412 | 保留两版；`resolve` |
| 回写失败 | DB 已提交、文件旧 | `writeback_pending` 重试；启动对账 |
| DB 忙/锁 | 写超时 | 有界重试 + 503；单写者串行 |
| DB 损坏 | 启动检查失败 | 拒绝服务（fail closed）；从备份恢复 |
| 磁盘满 | 写/回写失败 | 告警；暂停非关键写；保留事件缺口可见 |
| 时钟偏差 | 签名/令牌过期误判 | NTP；±5min 窗口；服务端时间为准 |
| 版本不符 | WS 子协议/API 版本 | 400/`426`；客户端升级 |

## 12. 兼容与版本

- HTTP：`/v1` 只做加法；破坏性变更走 `/v2`；`Deprecation`/`Sunset` 头宣告。
- WS：子协议 `acp.realtime.v1`；帧字段只做加法；未知 `type` 客户端应忽略；关闭码区间稳定。
- CLI：`acp-prod version` 输出 `{cli, api_min, api_max}`；与 API 不兼容时明确报错而非静默降级。
- 文件：`version: 1`；schema 兼容演进，破坏性变更需迁移工具与文档。
- SQLite：schema 版本 + 迁移门控；旧进程不能读新 schema；备份先于迁移。

## 13. 验收

1. 同一资源经文件/API/CLI/MCP 写入，读到同一 `generation`、同一组事件、同一审计；`surface` 正确。
2. WS：`snapshot + subscribe(from_seq)` 不重不漏；杀连接后用 `resume_from` 续传；超窗收到 `resync` 且拉快照后恢复。
3. WS 慢消费者：仅该连接收到 `lag`/`resync`，其他连接与事件写入不受影响。
4. WS 命令 `turn.create` 与 HTTP 等价（同 scope、同幂等、同审计）；缺幂等键被拒。
5. CLI：写命令自动幂等键、5xx 重试同键；退出码分类正确；`events tail --follow` 断线续传；token 不出现在 argv/日志。
6. SQLite：外部进程无法写入（权限/单写者）；`db backup` 可在新实例还原并通过 `integrity_check`；启动对账不重复 apply。
7. 跨环境：dev token 访问 prod → 404；WS 握手跨环境 → 404；文件 config root 分环境互不读取。
8. 文件非法/并发冲突：整份拒绝或显式 409，线上资源不变；`resolve` 后五面一致。
9. 完成声明：MCP `acp_session_complete`、API/CLI `POST /v1/sessions/{id}/complete`、WS `session.complete` 落到同一 `supervision_state.completed_at` 与同一 `supervision.completed` 事件；幂等键一致；MCP self 只能声明本会话。

## 14. 非目标

- 独立服务无需图形界面。WebUI 可独立部署或由集成 App 托管。`WS`/`SSE` 只是数据管道。
- 不把 SQLite 暴露为 API/网络服务；不支持多进程并发写单机库。
- 不允许 WS/CLI 绕过资源服务直接改表或直接驱动 agent。
- 不做 HTTP/2 服务端推送之外的私有实时协议；WS 是标准 RFC 6455。
- 不做双向文件同步守护进程；文件变更只经 watcher + apply。
