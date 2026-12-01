---
type: Architecture
title: "架构 · 分层与模块分解"
description: "模块分解、依赖规则、所有权、运行拓扑；两轮模块清单（首轮 9 + 后续 11）"
tags: [architecture, modules]
status: stable
---

# 架构 · 分层与模块分解

> 本文把 [02-architecture.md](../docs/02-architecture.md) §2 的「组件职责」与 §11 的「部署拓扑」下推成**可落地的模块边界与依赖规则**。每个模块（两轮合计 20 个）在 [../detailed-design/](../detailed-design/) 有同名详细设计。

## 1. 目的与范围

- 明确 v1 单机（file + SQLite）的**模块分解**与**依赖方向**，使实现可按包边界并行、可被 `go list -deps` 校验。
- 给出两轮模块（首轮 P0 核心 9 + 第二轮机制/接入面/基础设施 11）及其端口、数据表归属，作为详细设计与 FR 追溯的锚点。
- 不重复业务语义；行为依据仍是 02 / 13，需求依据是 [11-prd](../docs/11-prd.md)。

## 2. 分层与依赖规则

```
            ┌─────────────────────────────────────────────┐
 接入面层   │ CLI · HTTP /v1 · WS · Webhook Ingress · ACP GW │
            └───────────────┬─────────────────────────────┘
                            │（只依赖端口，不 import 实现）
            ┌───────────────▼─────────────────────────────┐
 控制面层   │ 资源服务 · Reconciler · MCP Adapter · AuthN/AuthZ │
            └───────┬───────────────────┬─────────────────┘
                    │ 端口               │ 端口
            ┌───────▼───────┐   ┌────────▼────────┐
 运行时层   │ Supervisor     │   │ Scheduler        │
            │ TurnQueue      │   │ EventBus/Outbox  │
            │ AgentAdapter   │   │ Sender/Channel   │
            └───────┬────────┘   └────────┬─────────┘
                    │ 端口                 │ 端口
            ┌───────▼──────────────────────▼─────────┐
 存储层     │ ResourceStore · EventLog · Outbox ·     │
            │ Idempotency · AuditLog · Usage · Object │
            └────────────────────────────────────────┘
```

**依赖规则（违反即架构缺陷）：**

1. **端口优先**：跨模块只经 [port-contracts.md](port-contracts.md) 的 Go 接口；实现包互不 `import`。
2. **单向依赖**：接入面 → 控制面 → 运行时 → 存储；禁止反向。事件总线**不回调** agent loop（[02 §4.3](../docs/02-architecture.md)）。
3. **接入面永不直连实现**：`cmd/*`、`internal/api`、`internal/ingress` 只 import 端口与 `internal/ports`，不 import `internal/supervisor/impl` 等。
4. **Provider 不解析**：`ConfigProvider` 实现只管介质 I/O/监听/哈希；解析、schema、引用、CAS 归 Reconciler（[02 §5.2.6](../docs/02-architecture.md)）。
5. **单一写者**：SQLite 只有一个写 actor（`BEGIN IMMEDIATE`），所有写经 ResourceStore / EventLog 端口串行化；agent I/O 不在 DB 关键路径上。
6. **环境硬边界**：运行态表带 `environment_id`，所有查询强制双过滤 `(workspace_id, environment_id)`，跨环境 404。

可校验约束（CI）：

- `internal/config/reconciler` 的传递依赖**不含** `os` / `fsnotify` / `database/sql`（`go list -deps` 断言）。
- `provider/file`、`provider/db` 不 import `reconciler` / `validate` / `eventlog`。
- `internal/api` 不 import 任何 `*/impl` 包（只 import 端口）。

## 3. 模块清单

两轮详设覆盖下表全部模块（首轮 9 + 后续 11 = 20），每个在 `detailed-design/` 有同名 concept。模块名同时是详细设计文件名（去 `.md`）。`AuditLog`/`UsageStore` 归入 `resource-store`（`Tx.AppendAudit` 与 `usage_record` 表），不单列模块。

### 3.1 首轮模块（P0 核心 9）

| 模块（slug） | 主要端口 | 归属层 | 详细设计 |
| --- | --- | --- | --- |
| `agent-adapter` | AgentAdapter | 运行时 | [agent-adapter.md](../detailed-design/agent-adapter.md) |
| `supervisor` | Supervisor | 运行时 | [supervisor.md](../detailed-design/supervisor.md) |
| `turn-queue` | TurnQueue | 运行时 | [turn-queue.md](../detailed-design/turn-queue.md) |
| `scheduler` | Scheduler | 运行时 | [scheduler.md](../detailed-design/scheduler.md) |
| `event-bus-outbox` | EventLog · EventBus · Outbox | 存储/运行时 | [event-bus-outbox.md](../detailed-design/event-bus-outbox.md) |
| `resource-store` | ResourceStore · IdempotencyStore | 存储 | [resource-store.md](../detailed-design/resource-store.md) |
| `config-reconciler` | ConfigProvider · SchemaRegistry | 控制面 | [config-reconciler.md](../detailed-design/config-reconciler.md) |
| `secret-resolver` | SecretResolver | 横切 | [secret-resolver.md](../detailed-design/secret-resolver.md) |
| `authn-authz` | Authenticator · Authorizer · RateLimiter | 横切 | [authn-authz.md](../detailed-design/authn-authz.md) |

### 3.2 第二轮模块（机制 / 接入面 / 基础设施 11）

| 模块（slug） | 主要端口 | 归属层 | 详细设计 |
| --- | --- | --- | --- |
| `webhook-matcher` | WebhookMatcher | 接入面 | [webhook-matcher.md](../detailed-design/webhook-matcher.md) |
| `sender-transport` | SenderTransport | 运行时 | [sender-transport.md](../detailed-design/sender-transport.md) |
| `channel-host` | ChannelModule · ChannelHost | 运行时 | [channel-host.md](../detailed-design/channel-host.md) |
| `sentinel-evaluator` | SentinelEvaluator · ClassifyFn | 运行时 | [sentinel-evaluator.md](../detailed-design/sentinel-evaluator.md) |
| `notifier` | Notifier · ReplySink | 运行时 | [notifier.md](../detailed-design/notifier.md) |
| `mcp-adapter` | MCPToolAdapter | 控制面 | [mcp-adapter.md](../detailed-design/mcp-adapter.md) |
| `approval-service` | ApprovalService | 控制面 | [approval-service.md](../detailed-design/approval-service.md) |
| `plugin-host` | PluginHost | 运行时 | [plugin-host.md](../detailed-design/plugin-host.md) |
| `cli` | CLI | 接入面 | [cli.md](../detailed-design/cli.md) |
| `observer` | Observer · Health | 横切 | [observer.md](../detailed-design/observer.md) |
| `object-store` | ObjectStore | 存储 | [object-store.md](../detailed-design/object-store.md) |

## 4. 所有权与运行拓扑

| 模块 | 拥有（写） | 依赖（读/调用） | 运行形态（单机 v1） |
| --- | --- | --- | --- |
| agent-adapter | 无持久化（adapter registry 内存/配置） | SecretResolver、agents 配置 | 库，被 Supervisor 调用 |
| supervisor | `agent_session`、`turn`（状态迁移）、进程 | TurnQueue、AgentAdapter、EventLog、ObjectStore | 每会话 goroutine + 子进程 |
| turn-queue | `turn`（入队/领取/终态）、租约列 | ResourceStore、EventLog | goroutine 泵，按会话串行 |
| scheduler | `trigger`、`trigger_run`、租约列 | ResourceStore、TurnQueue、EventLog | 单 tick 循环（scheduler leader） |
| event-bus-outbox | `event`、`outbox` | ResourceStore | append 同步；WS/SSE + dispatcher 异步 |
| resource-store | 全部资源表 | 无（底层） | 单写者事务；WAL 读并发 |
| config-reconciler | 声明式资源 + `config_snapshot` + `applied.json` | ConfigProvider、SchemaRegistry、ResourceStore、EventLog | 监听 → 管线 → 单事务提交 |
| secret-resolver | `credential`（密文） | 文件系统/KMS/env | 进程内解析 + 60s 缓存 |
| authn-authz | `api_key`、`mcp_token`、限流桶 | ResourceStore、SecretResolver | 中途件（API/Ingress/MCP/WS） |
| webhook-matcher | `webhook_endpoint`、`webhook_delivery` | SecretResolver、Scheduler、TurnQueue | 独立 ingress 路由，无状态可横向扩容 |
| sender-transport | `sender`、`sender_pool`、`message`、`suppression` | EventLog、Outbox、SecretResolver | 单 worker 泵 + provider 传输 |
| channel-host | `channel`、`channel_binding` | PluginHost、EventLog、TurnQueue | per-binding 有序队列；process 隔离 |
| sentinel-evaluator | `supervision_state`、`escalation`、`escalation_event` | ResourceStore、Notifier、TurnQueue | 单 evaluator 轮询循环 |
| notifier | 无持久化（fire-and-forget 回执） | ObjectStore、SenderTransport、ChannelHost、Escalation | 进程内扇出，按会话选择 |
| mcp-adapter | 无持久化（工具目录源自 OpenAPI/MCP schema） | ResourceStore、Authorizer、Observer | 中途件，按 `mcp_token` scope 过滤 |
| approval-service | `approval` | ResourceStore、EventLog | 资源服务内的状态机 |
| plugin-host | `plugin` | SecretResolver、ObjectStore | process 子进程监督 + 热更新 |
| cli | 无（token 存 keychain/0600） | 全部端口（薄客户端，只走 API） | 独立二进制，按命令调用 `/v1` |
| observer | 无（导出到 OTel/Prometheus） | 全模块（被调用埋点） | 进程内，异步有界导出 |
| object-store | 本地对象目录（可选 S3） | 无（底层） | 内容寻址文件存储 |

**拓扑约束**：控制面可无状态多副本；运行时按会话粘性（同一会话固定在一个 supervisor worker，租约过期才可被接管）；所有跨进程协作经数据库或 outbox，不走内存共享（[02 §1](../docs/02-architecture.md)）。单机下全部模块共处一个进程，仍以端口隔离，便于未来拆进程/换 Postgres。

## 5. 与既有文档映射

| 本文内容 | 上游依据 |
| --- | --- |
| 分层与组件职责 | [02 §1–§2](../docs/02-architecture.md) |
| 端口边界与依赖方向 | [02 §5.2.6](../docs/02-architecture.md)、[17 §4](../docs/17-interface-catalog.md) |
| 运行态事件隔离 | [02 §4.3](../docs/02-architecture.md)、[13](../docs/13-cfg-dfg.md) |
| 部署拓扑与环境隔离 | [02 §11](../docs/02-architecture.md)、[03 §2](../docs/03-domain-model.md) |
| 资源实体与表 | [03 §1–§9](../docs/03-domain-model.md)、[data-schema.md](data-schema.md) |
