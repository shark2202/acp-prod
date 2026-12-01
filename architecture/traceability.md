---
type: Architecture
title: "架构 · 需求追溯矩阵"
description: "FR → 模块 → 端口 → 表/契约 的可校验追溯；覆盖 11-prd 全部 FR"
tags: [architecture, traceability]
status: stable
---

# 架构 · 需求追溯矩阵

> 本文建立 [11-prd.md §5](../docs/11-prd.md) 每条 FR 到**首轮模块**、**端口**、**表/契约**的双向追溯，作为实现与验收的锚点。要求：追溯的 FR 集合覆盖 11-prd 全部 FR；首轮 9 个模块每个至少被一条 FR 追溯。未纳入首轮详设的机制（webhook/sender/channel/sentinel-evaluator/mcp-adapter/cli/observer）标注「后续轮」并给出已定位端口，确保没有 FR 悬空。

## 1. 首轮模块覆盖度（每个模块至少一条 FR）

| 首轮模块（slug） | 主要端口 | 代表性 FR | 详细设计 |
| --- | --- | --- | --- |
| `agent-adapter` | AgentAdapter | FR-S2 FR-S7 FR-S8 FR-S9 | [agent-adapter.md](../detailed-design/agent-adapter.md) |
| `supervisor` | Supervisor | FR-S1 FR-S3 FR-S5 FR-T1 FR-SEN18 | [supervisor.md](../detailed-design/supervisor.md) |
| `turn-queue` | TurnQueue | FR-T2 FR-T4 FR-T5 | [turn-queue.md](../detailed-design/turn-queue.md) |
| `scheduler` | Scheduler | FR-TR1 FR-TR3 FR-TR4 | [scheduler.md](../detailed-design/scheduler.md) |
| `event-bus-outbox` | EventLog · EventBus · Outbox | FR-E1 FR-E2 FR-E3 | [event-bus-outbox.md](../detailed-design/event-bus-outbox.md) |
| `resource-store` | ResourceStore · IdempotencyStore | FR-ACC1 FR-ACC5 FR-OPS2 | [resource-store.md](../detailed-design/resource-store.md) |
| `config-reconciler` | ConfigProvider · SchemaRegistry | FR-CFG1 FR-CFG5 FR-CFG9 | [config-reconciler.md](../detailed-design/config-reconciler.md) |
| `secret-resolver` | SecretResolver | FR-CLI3 FR-CFG11 FR-ENV2 | [secret-resolver.md](../detailed-design/secret-resolver.md) |
| `authn-authz` | Authenticator · Authorizer · RateLimiter | FR-ACC6 FR-MCP3 FR-ENV1 | [authn-authz.md](../detailed-design/authn-authz.md) |

## 2. 逐条 FR 追溯

> 「模块」列：首轮模块为 slug；否则为「后续轮 · 端口」。每条 FR 的 id 显式列出（可被机器校验覆盖）。

### 2.1 常驻 ACP 会话（FR-S）

| FR | 模块 | 端口 | 表/契约 |
| --- | --- | --- | --- |
| FR-S1 | `supervisor` | Supervisor | `agent_session` |
| FR-S2 | `agent-adapter` | AgentAdapter | `agent` |
| FR-S3 | `supervisor` | Supervisor | `agent_session.status/wait_reason` |
| FR-S4 | `supervisor` | Supervisor | `agent_session`（idle_ttl/LRU） |
| FR-S5 | `supervisor` | Supervisor · AgentAdapter.Resume/Load | `session.resume_failed` 事件 |
| FR-S6 | `supervisor` | Supervisor | 进程组、`session.reclaimed` |
| FR-S7 | `agent-adapter` | AgentAdapter.Negotiate | `AgentCapabilities` |
| FR-S8 | `agent-adapter` | AgentAdapter | `session/set_config_option` |
| FR-S9 | `agent-adapter` | AgentAdapter | 禁用 fs/terminal/auth（-32601） |

### 2.2 回合与队列（FR-T）

| FR | 模块 | 端口 | 表/契约 |
| --- | --- | --- | --- |
| FR-T1 | `supervisor` | Supervisor.Prompt | 单一执行原语 |
| FR-T2 | `turn-queue` | TurnQueue.Enqueue | `turn` · `queue_full` |
| FR-T3 | `turn-queue` | TurnQueue | 202 / `turn.completed` |
| FR-T4 | `turn-queue` | TurnQueue.Cancel/Nack | `cancel_grace`·`turn_timeout` |
| FR-T5 | `turn-queue` | TurnQueue · IdempotencyStore | `turn(session_id, idempotency_key)` |
| FR-T6 | `turn-queue` | TurnQueue.Ack | `output`/`error`/`trace_id` 字段 |

### 2.3 事件、实时流与订阅（FR-E）

| FR | 模块 | 端口 | 表/契约 |
| --- | --- | --- | --- |
| FR-E1 | `event-bus-outbox` | EventLog.Append | `event(workspace_id, seq)` |
| FR-E2 | `event-bus-outbox` | EventLog · EventBus | WS/SSE 投影 |
| FR-E3 | `event-bus-outbox` | EventLog.Read/Subscribe | `Last-Event-ID`/`resume_from` |
| FR-E4 | `event-bus-outbox` | EventBus.Subscribe | 有界缓冲 lag/resync |
| FR-E5 | `event-bus-outbox` | EventBus | 过滤 + debug（admin） |

### 2.4 权限审批（FR-A）

| FR | 模块 | 端口 | 表/契约 |
| --- | --- | --- | --- |
| FR-A1 | `supervisor` | Supervisor（permission 回调） · ApprovalService | `approval(kind=permission)` |
| FR-A2 | `supervisor` | Supervisor | `permission_policy` 默认 approve-reads |
| FR-A3 | `supervisor` | ApprovalService.Expire | 超时 deny；撤销未决 |
| FR-A4 | `authn-authz` | Authorizer | MCP 无 decide 工具（[FR-MCP4](../docs/11-prd.md)） |
| FR-A5 | `resource-store` | ResourceStore | `remember` 规则 per-tool 白/黑名单 |

### 2.5 Trigger（FR-TR）

| FR | 模块 | 端口 | 表/契约 |
| --- | --- | --- | --- |
| FR-TR1 | `scheduler` | Scheduler | `trigger` 的 `type` 字段 |
| FR-TR2 | `scheduler` | Scheduler.Next | cron/interval/at/delay · `invalid_schedule` |
| FR-TR3 | `scheduler` | Scheduler | `concurrency`/`misfire_policy` |
| FR-TR4 | `scheduler` | Scheduler.Complete | `one_shot`/`completed`/`next_run_at` |
| FR-TR5 | `scheduler` | Scheduler | 注入信封 template 替换 |
| FR-TR6 | `scheduler` | Scheduler | `POST .../run` |
| FR-TR7 | `scheduler` | Scheduler | 6 字段三面一致 |

### 2.6 Webhook（FR-W，后续轮 WebhookMatcher/Ingress）

| FR | 模块 | 端口 | 表/契约 |
| --- | --- | --- | --- |
| FR-W1 | 后续轮 · WebhookMatcher | WebhookMatcher | `webhook_endpoint.endpoint_key` |
| FR-W2 | 后续轮 · WebhookMatcher | WebhookMatcher | HMAC-SHA256 ±5min |
| FR-W3 | 后续轮 · WebhookMatcher | WebhookMatcher | `webhook_delivery(endpoint_id, dedup_key)` |
| FR-W4 | 后续轮 · WebhookMatcher | WebhookMatcher | ingress 顺序 p99<100ms |
| FR-W5 | 后续轮 · WebhookMatcher | WebhookMatcher.Match | endpoint+method+JSONPath |
| FR-W6 | 后续轮 · WebhookMatcher | WebhookMatcher | delivery 状态机 |
| FR-W7 | 后续轮 · WebhookMatcher | WebhookMatcher | replay（不重验签） |
| FR-W8 | 后续轮 · WebhookMatcher | SecretResolver | secret 轮换双读窗口 |

### 2.7 Sender / Message（FR-SND，后续轮 SenderTransport）

| FR | 模块 | 端口 | 表/契约 |
| --- | --- | --- | --- |
| FR-SND1 | 后续轮 · SenderTransport | SenderTransport.Type | `sender`/`message.kind` |
| FR-SND2 | 后续轮 · SenderTransport | SenderTransport.Verify | SPF/DKIM/DMARC |
| FR-SND3 | 后续轮 · SenderTransport | SenderTransport | 固定 URL/SSRF 拒绝 |
| FR-SND4 | 后续轮 · SenderTransport | SenderTransport.Send（reserve） | `message(suppression/quota)` |
| FR-SND5 | 后续轮 · SenderTransport | SenderTransport | `message` 的 `status` 状态机 |
| FR-SND6 | `event-bus-outbox` | Outbox.Nack（死信） | `message.retrying/failed` |
| FR-SND7 | 后续轮 · SenderTransport | — | `conversation_token` 回接 |
| FR-SND8 | 后续轮 · SenderTransport | SenderTransport | 配额 fail closed |
| FR-SND9 | 后续轮 · SenderTransport | — | `suppression(address)` |

### 2.8 Channel（FR-C，后续轮 ChannelModule/Host）

| FR | 模块 | 端口 | 表/契约 |
| --- | --- | --- | --- |
| FR-C1 | 后续轮 · ChannelModule | ChannelModule | `acp-channel/1` |
| FR-C2 | 后续轮 · ChannelModule | ChannelModule | `channel.inbound(binding_id, platform_message_id)` |
| FR-C3 | 后续轮 · ChannelModule | ChannelModule | 出站 5 类有序有界 |
| FR-C4 | 后续轮 · ChannelHost | — | `channel_binding(channel_id, target)` 唯一 |
| FR-C5 | 后续轮 · ChannelModule | — | 单向显式标记 |
| FR-C6 | 后续轮 · ChannelModule | — | Telegram/Slack E2E |
| FR-C7 | `secret-resolver` | SecretResolver | 凭据经 env/临时文件 |
| FR-C8 | 后续轮 · ChannelHost | ChannelModule | 三形态 + 失败域隔离 |

### 2.9 Sentinel / 监督（FR-SEN）

| FR | 模块 | 端口 | 表/契约 |
| --- | --- | --- | --- |
| FR-SEN1 | 后续轮 · Sentinel Evaluator | — | `supervision_policy` |
| FR-SEN2 | 后续轮 · Sentinel Evaluator | — | `agent_session.status=waiting` |
| FR-SEN3 | 后续轮 · Sentinel Evaluator | — | 确定性优先顺序 |
| FR-SEN4 | 后续轮 · Sentinel Evaluator | ClassifyFn | continue/needs_human/errored |
| FR-SEN5 | 后续轮 · Sentinel Evaluator | — | `escalation` 同会话唯一 open |
| FR-SEN6 | 后续轮 · Notifier | Notifier.Send | `escalation.notified` |
| FR-SEN7 | 后续轮 · Sentinel Evaluator | ReplySink | token→唯一 open→thread |
| FR-SEN8 | `supervisor` | Supervisor | `supervision_state`（持久 episode） |
| FR-SEN9 | `supervisor` | Supervisor（首 token/整回合计时） | `anomaly.detected` |
| FR-SEN10 | 后续轮 · Sentinel Evaluator | — | `response_duplicate` |
| FR-SEN11 | 后续轮 · Sentinel Evaluator | — | `supervision_policy` 阈值 |
| FR-SEN12 | 后续轮 · Sentinel Evaluator | — | 模块选择 |
| FR-SEN13 | 后续轮 · Sentinel Evaluator | — | detector 禁 LLM/网络 |
| FR-SEN14 | 后续轮 · Notifier | Notifier | K1–K6 |
| FR-SEN15 | `supervisor` | Supervisor.Prompt（nudge 注入） | `source=supervision` 回合 |
| FR-SEN16 | 后续轮 · Sentinel Evaluator | — | `nudge_append` 白名单替换 |
| FR-SEN17 | `supervisor` | Supervisor（可观测信号） | `wait_reason`/`stop_reason` |
| FR-SEN18 | `supervisor` | Supervisor.Complete | `supervision_state.completed_at` |

### 2.10 配置三面与热更新（FR-CFG）

| FR | 模块 | 端口 | 表/契约 |
| --- | --- | --- | --- |
| FR-CFG1 | `config-reconciler` | ConfigProvider · SchemaRegistry | 三面同权 |
| FR-CFG2 | `config-reconciler` | SchemaRegistry.ResolveRefs | JSON Pointer |
| FR-CFG3 | `config-reconciler` | ConfigProvider | `file`/`db` 端口 |
| FR-CFG4 | `config-reconciler` | ConfigProvider.Watch | 500ms 防抖 |
| FR-CFG5 | `config-reconciler` | ConfigProvider · ResourceStore.Tx | 原子 + 快照 |
| FR-CFG6 | `config-reconciler` | — | 安全点 |
| FR-CFG7 | `config-reconciler` | ResourceStore.Put（CAS） | `config_conflict` |
| FR-CFG8 | `config-reconciler` | — | `deletion_policy` orphan |
| FR-CFG9 | `config-reconciler` | ConfigProvider.Publish | 启动对账 / `writeback_pending` |
| FR-CFG10 | `config-reconciler` | EventLog.Append | `config.applied/rejected/conflict` |
| FR-CFG11 | `secret-resolver` | SecretResolver | 文件 0600/0644 |
| FR-CFG12 | `config-reconciler` | — | `hot_reload` 参数 |

### 2.11 MCP 面（FR-MCP）

| FR | 模块 | 端口 | 表/契约 |
| --- | --- | --- | --- |
| FR-MCP1 | `supervisor` | Supervisor（mcpServers 注入） | `mcp_token` |
| FR-MCP2 | 后续轮 · MCPToolAdapter | — | OpenAPI→工具生成 |
| FR-MCP3 | `authn-authz` | Authorizer | `mcp:self/operator/admin` |
| FR-MCP4 | `authn-authz` | Authorizer · ApprovalService | 无 decide |
| FR-MCP5 | `authn-authz` | — | 不暴露清单 |
| FR-MCP6 | 后续轮 · MCPToolAdapter | — | 有界/脱敏 |
| FR-MCP7 | `scheduler` | Scheduler | `trigger.paused_budget` |

### 2.12 环境隔离（FR-ENV）

| FR | 模块 | 端口 | 表/契约 |
| --- | --- | --- | --- |
| FR-ENV1 | `authn-authz` | Authorizer | 双作用域 404 |
| FR-ENV2 | `secret-resolver` | SecretResolver | 一环境一部署 |
| FR-ENV3 | `supervisor` | Supervisor | runtime 节点标记 environment |
| FR-ENV4 | `config-reconciler` | ConfigProvider.Export | `config/export`+`apply` |
| FR-ENV5 | `authn-authz` | Authorizer | prod 守卫 |

### 2.13 接入面（FR-ACC / FR-CLI）

| FR | 模块 | 端口 | 表/契约 |
| --- | --- | --- | --- |
| FR-ACC1 | `resource-store` | ResourceStore | 四写面 + 持久层 |
| FR-ACC2 | `resource-store` | ResourceStore · IdempotencyStore | `/v1` problem+json/游标 |
| FR-ACC3 | `event-bus-outbox` | EventBus | WS `/v1/ws` |
| FR-ACC4 | `resource-store` | ResourceStore（单写者） | SQLite 非公共接口 |
| FR-ACC5 | `resource-store` | ResourceStore.Tx | 同 generation/事件/审计 |
| FR-ACC6 | `authn-authz` | Authenticator·Authorizer | 面×凭据×scope×环境 |
| FR-CLI1 | 后续轮 · CLI | — | 命令↔API 映射 |
| FR-CLI2 | 后续轮 · CLI | — | 全局参数 |
| FR-CLI3 | `secret-resolver` | SecretResolver | token 存 keychain/0600 |
| FR-CLI4 | 后续轮 · CLI | IdempotencyStore | 稳定退出码 |
| FR-CLI5 | `event-bus-outbox` | EventLog.Read | `--follow` 续传 |
| FR-CLI6 | `resource-store` | — | `db backup/check/migrate` |

### 2.14 运维（FR-OPS）

| FR | 模块 | 端口 | 表/契约 |
| --- | --- | --- | --- |
| FR-OPS1 | `resource-store` | ResourceStore.Tx（AppendAudit） | `audit_log` |
| FR-OPS2 | `resource-store` | ResourceStore | `usage_record` |
| FR-OPS3 | `authn-authz` | RateLimiter | 429 `quota_exceeded`/`rate_limited` |
| FR-OPS4 | 后续轮 · Observer | Observer | OTel + Prometheus |
| FR-OPS5 | `resource-store` | — | `VACUUM INTO` 备份 |

## 3. 端口 → 模块 反查

| 端口 | 模块 | 覆盖 FR |
| --- | --- | --- |
| AgentAdapter | `agent-adapter` | FR-S2 FR-S7 FR-S8 FR-S9 |
| Supervisor | `supervisor` | FR-S1 FR-S3 FR-S4 FR-S5 FR-S6 FR-T1 FR-A1 FR-A2 FR-A3 FR-SEN8 FR-SEN9 FR-SEN15 FR-SEN17 FR-SEN18 FR-MCP1 FR-ENV3 |
| TurnQueue | `turn-queue` | FR-T2 FR-T3 FR-T4 FR-T5 FR-T6 |
| Scheduler | `scheduler` | FR-TR1 FR-TR2 FR-TR3 FR-TR4 FR-TR5 FR-TR6 FR-TR7 FR-MCP7 |
| EventLog/EventBus/Outbox | `event-bus-outbox` | FR-E1 FR-E2 FR-E3 FR-E4 FR-E5 FR-ACC3 FR-CLI5 FR-SND6 FR-CFG10 |
| ResourceStore/IdempotencyStore | `resource-store` | FR-ACC1 FR-ACC2 FR-ACC4 FR-ACC5 FR-A5 FR-OPS1 FR-OPS2 FR-OPS5 FR-CLI6 |
| ConfigProvider/SchemaRegistry | `config-reconciler` | FR-CFG1 FR-CFG2 FR-CFG3 FR-CFG4 FR-CFG5 FR-CFG6 FR-CFG7 FR-CFG8 FR-CFG9 FR-CFG10 FR-CFG12 FR-ENV4 |
| SecretResolver | `secret-resolver` | FR-CLI3 FR-CFG11 FR-ENV2 FR-C8 FR-W8 |
| Authenticator/Authorizer/RateLimiter | `authn-authz` | FR-ACC6 FR-MCP3 FR-MCP4 FR-MCP5 FR-ENV1 FR-ENV5 FR-OPS3 FR-A4 |

## 4. 验收判据

- **T1**：§2 覆盖 [11-prd §5](../docs/11-prd.md) 全部 FR（无遗漏、无未知 FR id）。
- **T2**：首轮 9 个模块（`agent-adapter` `supervisor` `turn-queue` `scheduler` `event-bus-outbox` `resource-store` `config-reconciler` `secret-resolver` `authn-authz`）每个至少被一条 FR 追溯到。
- **T3**：每条 FR 的端口在 [port-contracts.md](port-contracts.md) 中存在（或标「后续轮」且端口已在 17 §4 出现）。
- **T4**：§3 反查表与 §2 一致（无端口覆盖差集）。
