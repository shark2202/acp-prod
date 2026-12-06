---
type: Design
title: "详设 · Notifier"
description: "通知 registry、callback/inbox/email/channel 多通道扇出、ReplySink ack 语义、fail-safe 与不变量 K1–K6"
tags: [design, runtime, notifier, sentinel]
status: stable
---

# 详设 · Notifier

> 接口见 [port-contracts.md §3.18](../architecture/port-contracts.md)、[17 §3.3](../docs/17-interface-catalog.md)。行为依据 [05 §5.11–§5.12](../docs/05-mechanisms.md)。表见 [data-schema.md](../architecture/data-schema.md) 的 `escalation`/`escalation_event`。

## 1. 职责与边界

**负责**：把 Escalation 通知按 registry 扇出到默认 `callback + inbox`，可切 `email`/`channel`；返回每通道投递回执；接收回复并经 `ReplySink` 交回 Kernel（ack 仅表示接收，业务结果由 escalation 状态机决定）。

**不负责**：判定是否升级（归 [sentinel-evaluator](sentinel-evaluator.md)）；不持有策略/状态，不直连 DB/EventLog/session；实际邮件/通道投递借 [sender-transport](sender-transport.md)/[channel-host](channel-host.md)。

## 2. 接口契约

[port-contracts.md §3.18](../architecture/port-contracts.md)：

```go
type Notifier interface {
    Send(ctx context.Context, n NotificationEnvelope) (DeliveryReceipt, error)
}

type ReplySink func(ctx context.Context, r Reply) error
```

## 3. 数据结构

`NotificationEnvelope`：`notification_id`、`escalation_id`、`channel`、`text`、`target`、`reply_token?`、`thread_anchor?`、`created_at`。信封**不含**内部 `session_id`、策略、密钥或绝对路径（K2）；`DeliveryReceipt`：`channel`、`delivery_id`、`status`、`retryable`、`error_code`。按会话选择通知模块的决定来自 `supervision_policy.notifiers`，Notifier 只执行不选择。

## 4. 关键流程

```
Send(env):
  for ch in env.channels:
    receipt := dispatch(ch, env)          // callback | inbox | email | channel
    record escalation_event(ch, receipt)  // emit escalation.notified / escalation.notify_failed
  return aggregate(receipts)
dispatch(email)   → SenderTransport.Send
dispatch(channel) → ChannelHost.Deliver
dispatch(callback/inbox) → 本地 inbox 队列 / 回调端点
```

**回复**：外部回复带 `token` → 校验 → 构造 `Reply` → `ReplySink(ctx, reply)`；sink 返回 error 只表示 Kernel 未 ack，不表示业务成败。

## 5. 状态机

按通道投递：`pending → sent → delivered`；`pending/sent → failed`（可重试交给下游退避）。通知失败**不**改变 escalation 状态（保持 open）。

## 6. 并发与事务

- 无状态：每次 `Send` 纯扇出；可并发多通道，flatten 结果。
- 每次投递有超时上限；慢/失败通道不阻塞其他通道与 Kernel。
- 不在 Notifier 内写资源表；只产生 escalation 时间线事件（由 Kernel 记录）。
- `callback` 走统一 `netpolicy`：仅 https；默认拒绝环回/私网/链路本地/元数据/未指定/多播、IPv4-mapped、NAT64/6to4 嵌入私网；重定向逐跳复验。拒绝归 `callback_url_blocked`（422，终态不重试），不产生外连。

## 7. 错误处理

| 场景 | 行为 | 依据 |
| --- | --- | --- |
| 某通道失败 | 记录 `escalation.notify_failed`，其余继续 | [05 §5.12.6](../docs/05-mechanisms.md) |
| 全通道失败 | escalation 保持 open，不误关闭 | 不变量 K2 |
| 回复无法唤醒 | `escalation.reply_failed`，不回滚 escalation | [05 §5](../docs/05-mechanisms.md) |
| 未知 token | 拒绝并记录 | §4 |
| callback 命中出站策略 | `callback_url_blocked`（422），不外连、不改 escalation | [07 §6](../docs/07-security-ops.md) |

全路径 **fail-safe**：任何失败只能「不动作 / 保持 open」，不能导致错误继续或错误关闭。

## 8. 验收判据

- **SEN6**（FR-SEN6）：escalate 后按 channels 扇出并发 `escalation.notified`。
- **SEN14**（FR-SEN14）：满足 K1–K6——K1 无策略、K2 失败保持 open、K3 ack≠业务结果、K4 超时有界、K5 不直连 DB/session、K6 不误关闭。
- **N1**：默认 `callback + inbox`，可切 `email`/`channel`，三面一致。
- **N2**：`Send` 返回逐通道回执；单通道崩溃不影响其他通道。
- **N3**：`ReplySink` 的 `error` 仅表达 ack，业务结果由 escalation 状态机决定。
