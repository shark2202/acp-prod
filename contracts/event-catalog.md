---
type: Catalog
title: "事件目录"
description: "事件类型与信封契约"
tags: [contract, events]
status: stable
---

# 事件目录

事件是**信号**，不是业务真相。资源状态以各自资源表为准；事件用于实时性、审计、回放与外部通知。

## 1. 信封

```json
{
  "id": "evt_01JABCDEF...",
  "seq": 918273,
  "workspace_id": "ws_01J...",
  "session_id": "sess_01J...",
  "turn_id": "turn_01J...",
  "type": "turn.output.delta",
  "occurred_at": "2026-11-30T10:31:22.123Z",
  "data": {},
  "trace_id": "tr_01J...",
  "storage_ref": "s3://acp-events/ws_01J/918273.json"
}
```

| 字段 | 说明 |
| --- | --- |
| `id` | 全局唯一；出站回调的幂等键 |
| `seq` | workspace 内单调递增；SSE 的 `id:` |
| `session_id` / `turn_id` | 可空（workspace 级事件没有） |
| `type` | 小写点分类型，见下 |
| `data` | 类型专属；大对象放 `storage_ref` |
| `trace_id` | 贯穿 API/worker/agent |

## 2. 命名与兼容

- 形如 `domain.entity.action`：`turn.output.delta`、`escalation.opened`。
- 类型一旦发布不重命名；新增字段是加法；删除/改语义需要新类型。
- 消费者必须忽略未知字段与未知类型。
- 顺序：同一 `session_id` 内按 `seq` 有序；跨会话不保证。
- 投递：至少一次；消费者按 `id` 去重。

## 3. 类型清单

### 3.1 会话

| 类型 | 触发 | 关键 data |
| --- | --- | --- |
| `session.created` | 创建成功 | `agent_id`, `name` |
| `session.ready` | 首次握手/恢复完成 | `acp_session_id_present`, `capabilities` |
| `session.resumed` | 从 suspended/failed 恢复 | `reason` |
| `session.resume_failed` | resume/load 失败 | `code`, `retryable` |
| `session.reclaimed` | idle/lifetime 回收进程 | `reason: idle_ttl|max_lifetime|lru` |
| `session.parked` | 回合结束且等待输入 | `wait_reason`, `stop_reason`, `idle_since` |
| `session.unparked` | 收到输入/回复 | `source` |
| `session.failed` | 不可恢复错误 | `code`, `message`, `retryable` |
| `session.closed` | 删除/关闭 | `reason` |
| `session.forked` | 会话被 fork（若支持） | `new_session_id` |

### 3.2 回合

| 类型 | 触发 | 关键 data |
| --- | --- | --- |
| `turn.queued` | 入队 | `source`, `queue_position` |
| `turn.started` | agent 开始处理 | `source` |
| `turn.output.delta` | 文本增量 | `index`, `text` |
| `turn.thinking.delta` | 推理增量（若 agent 提供） | `index`, `text` |
| `turn.tool.started` | 工具调用开始 | `tool`, `input_summary` |
| `turn.tool.completed` | 工具调用结束 | `tool`, `status`, `output_summary` |
| `turn.plan.updated` | 计划变化 | `steps[]` |
| `turn.usage` | usage 更新 | `input_tokens`, `output_tokens`, `cost_usd` |
| `turn.completed` | 正常结束 | `stop_reason`, `usage`, `output_summary` |
| `turn.failed` | 失败 | `code`, `message`, `retryable` |
| `turn.cancelled` | 取消 | `by`, `reason` |

`stop_reason`：`end_turn | max_tokens | max_turn_requests | refusal | cancelled`。

权限相关事件统一走 `approval.*`（见 3.7），不在 `turn.*` 下重复发布。

### 3.3 触发器

| 类型 | 触发 | 关键 data |
| --- | --- | --- |
| `trigger.activated` | 启用 | `trigger_type`, `next_run_at` |
| `trigger.deactivated` | 停用 | `reason` |
| `trigger.fired` | 注入回合 | `run_id`, `turn_id`, `scheduled_for`, `catch_up` |
| `trigger.skipped` | 会话忙/关闭 | `reason` |
| `trigger.misfired` | 错过并处理 | `policy`, `missed_count` |
| `trigger.completed` | one-shot/达到 max_runs | `run_count` |
| `trigger.paused_budget` | agent 自建触发器连续自触发达预算上限，自动停用 | `trigger_id`, `reason`, `run_count` |
| `trigger.run_failed` | ephemeral `session/new`/握手失败 | `run_id`, `code` |

### 3.4 Webhook

| 类型 | 触发 | 关键 data |
| --- | --- | --- |
| `webhook.received` | ingress 收到 | `endpoint_id`, `delivery_id`, `method` |
| `webhook.verified` | 验签通过 | `delivery_id` |
| `webhook.rejected` | 验签/限流/超限失败 | `delivery_id`, `code` |
| `webhook.duplicate` | 命中去重 | `delivery_id`, `original_delivery_id` |
| `webhook.matched` | 匹配到触发器 | `delivery_id`, `trigger_ids[]` |
| `webhook.no_match` | 无匹配 | `delivery_id` |
| `webhook.replay` | 人工重放 | `delivery_id`, `by` |

### 3.5 出站消息（email + webhook）

通用生命周期事件对 email 与 webhook 一致（`kind` 区分）；email 另有退信/投诉/回复事件。

| 类型 | 触发 | 关键 data |
| --- | --- | --- |
| `message.accepted` | 接收出站请求 | `message_id`, `kind` |
| `message.sent` | 投递方接受（email provider / webhook 2xx） | `message_id`, `provider_message_id?` |
| `message.delivered` | 确认送达 | `message_id` |
| `message.retrying` | 可重试失败，进入下次退避 | `message_id`, `attempt`, `code` |
| `message.failed` | 重试耗尽或不可重试 | `message_id`, `code`, `retryable` |
| `message.suppressed` | email 命中抑制名单 | `message_id`, `reason` |
| `email.bounced` | 邮件退信 | `message_id`, `bounce_type` |
| `email.complained` | 邮件投诉 | `message_id` |
| `email.replied` | 收到邮件回复并路由 | `message_id`, `session_id` |

### 3.6 通道

| 类型 | 触发 | 关键 data |
| --- | --- | --- |
| `channel.started` | 插件启动 | `channel_id` |
| `channel.stopped` | 插件停止 | `channel_id`, `reason` |
| `channel.inbound` | 入站消息 | `binding_id`, `sender`, `platform_message_id`, `text_preview` |
| `channel.outbound` | 出站投递 | `binding_id`, `kind`, `seq` |
| `channel.rejected` | allowlist/绑定失败 | `binding_id`, `code` |
| `channel.binding_replaced` | 同一目标重复绑定被替换（FR-C4） | `channel_id`, `old_binding_id`, `new_binding_id`, `old_session_id`, `new_session_id`, `target`, `direction` |
| `channel.dropped` | 队列溢出/丢帧 | `binding_id`, `gap_from`, `gap_to` |
| `channel.error` | 插件错误 | `channel_id`, `code` |

### 3.7 监督与审批

| 类型 | 触发 | 关键 data |
| --- | --- | --- |
| `supervision.evaluated` | 一次评估 | `verdict`（`continue` / `needs_human` / `errored`）, `reason`, `classifier_used`, `errored` |
| `supervision.nudged` | 注入催办 | `nudge_count` |
| `supervision.completed` | 显式声明完成（`acp_session_complete` 或 API/CLI） | `by`（`agent` / `human`）, `summary?`, `session_id`, `source`（`mcp` / `api` / `cli`） |
| `anomaly.detected` | 内嵌异常识别命中 | `kind`（`response_timeout` / `response_duplicate`）, `session_id`, `turn_id`, `detail`, `action` |
| `anomaly.resolved` | 后续回合恢复正常 | `kind`, `session_id` |
| `escalation.opened` | 创建升级 | `escalation_id`, `kind`, `question` |
| `escalation.notified` | 某通道送达 | `escalation_id`, `channel`, `delivery_id` |
| `escalation.notify_failed` | 某通道失败 | `escalation_id`, `channel`, `code` |
| `escalation.replied` | 收到回复 | `escalation_id`, `session_id`, `source` |
| `escalation.reply_failed` | 回复无法唤醒 | `escalation_id`, `code` |
| `escalation.resolved` | 解决 | `escalation_id`, `resolution`（`completed` / `superseded` / `expired` / `cancelled` / `resolved`） |
| `escalation.expired` | 超时 | `escalation_id` |
| `approval.requested` | 权限请求 | `approval_id`, `tool`, `risk` |
| `approval.decided` | 审批完成 | `approval_id`, `decision`, `by` |
| `approval.rule_applied` | remember 规则自动裁决新审批 | `approval_id`, `tool`, `decision`, `rule_id` |
| `approval.expired` | 审批超时 | `approval_id` |

### 3.8 回调

| 类型 | 触发 | 关键 data |
| --- | --- | --- |
| `callback.delivered` | 客户回调成功 | `subscription_id`, `event_id` |
| `callback.failed` | 客户回调失败 | `subscription_id`, `event_id`, `code`, `attempt` |
| `callback.dead_letter` | 进入死信 | `subscription_id`, `event_id` |

### 3.9 配置（热更新）

配置事件是 workspace 级（无 `session_id` / `turn_id`）。它们记录一次热更新的原子提交结果，消费者可据此判断自己读到的是哪一代配置。

| 类型 | 触发 | 关键 data |
| --- | --- | --- |
| `config.applied` | 一次配置提交成功 | `generation`, `keys[]`, `surface`（`file`/`api`/`mcp`）, `file_hash?` |
| `config.rejected` | 解析/Schema/引用校验失败，整份拒绝 | `file`, `pointer?`, `code` |
| `config.conflict` | 文件与 API/DB 并发修改，未提交 | `keys[]`, `file_generation`, `db_generation` |

> 另有进程内 `config.changed {keys[], generation}` 缓存失效信号：提交成功后发布，供 worker 失效资源缓存；它是内部信号，**不写入**公共事件日志与 outbox（[02 §5.2](../docs/02-architecture.md)、[13](../docs/13-cfg-dfg.md)）。

### 3.10 MCP 注入

| 类型 | 触发 | 关键 data |
| --- | --- | --- |
| `mcp.server.failed` | 注入的 MCP server 连接/握手失败（不阻塞会话） | `session_id`, `server`, `transport`, `error_class`, `surface`（`mcp`） |

## 4. 订阅过滤

- 精确：`turn.completed`
- 前缀：`turn.*`、`escalation.*`
- 组合：`event_types: ["turn.completed", "escalation.*", "message.delivered"]`
- 不提供基于 `data` 内容的过滤（v1）；需要时在客户端做。

## 5. 保留与回放

- 默认保留 30 天；按 workspace 可配。
- SSE 只保留最近窗口（由事件表与游标决定）；更长历史用 `GET /v1/events` 或对象存储。
- 出站回调失败可重放；事件本身不可“重发”（重放生成新的 delivery id 并保留原 event_id）。
