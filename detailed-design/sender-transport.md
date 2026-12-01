---
type: Design
title: "详设 · Sender / Transport"
description: "email/webhook 出站：事务性 reserve、抑制与配额、可重试判定、退避、死信、回复回接"
tags: [design, runtime, sender, message]
status: stable
---

# 详设 · Sender / Transport

> 接口见 [port-contracts.md §3.13](../architecture/port-contracts.md)。行为依据 [02 §8](../docs/02-architecture.md)、[05 §3](../docs/05-mechanisms.md)。表见 [data-schema.md](../architecture/data-schema.md) 的 `sender`/`sender_pool`/`message`/`suppression`。

## 1. 职责与边界

**负责**：接收出站请求先落 `message`（`accepted`），再进 worker；发送前**事务性 reserve**（email 抑制名单、webhook 出站 URL 策略、幂等键、日配额、端点可用性）；调用 provider 投递并记录 message id；仅对可重试错误（timeout/5xx/429）退避重试，耗尽进死信；把回复邮件/回调经 conversation token 路由回会话。

**不负责**：会话执行（归 [supervisor](supervisor.md)）；outbox 通用投递语义（归 [event-bus-outbox](event-bus-outbox.md)）；secret 解析（归 [secret-resolver](secret-resolver.md)）。

## 2. 接口契约

[port-contracts.md §3.13](../architecture/port-contracts.md)：

```go
type SenderTransport interface {
    Type() string // email|webhook
    Send(ctx context.Context, msg Message) (DeliveryReceipt, error) // 仅 timeout/5xx/429 可重试
    Verify(ctx context.Context, s Sender) error                    // SPF/DKIM/DMARC / URL 策略
}
```

## 3. 数据结构

`message`：`kind`(email|webhook)、`sender_id`、`to`/`subject`/`body_object_ref`、`status`、`provider_message_id`、`attempts`、`next_attempt_at`、`idempotency_key`。`suppression`：`address`(唯一)、`reason`、`source`。`sender_pool`：`sender_id`、`quota_per_day`、`used_today`(行锁预留)、`reset_at`。`sender`：`type`、`secret_ref`、`domain`、`verify_status`。

## 4. 关键流程

**worker 管线**（[02 §8](../docs/02-architecture.md)）：

```
accept(req): Tx{ message(accepted) + emit message.accepted } → worker
worker(msg):
  Tx reserve:
    email: 命中 suppression → status=suppressed, emit message.suppressed
    webhook: URL 不在 allowlist / SSRF → status=failed(非重试)
    idempotency_key 已发过 → duplicate（返回原 receipt）
    quota: pool.used_today+1 行锁预留；超 → quota_exceeded，不递减
  receipt := transport.Send(msg)          // email 或 webhook
  ok: Tx{ use quota 落定; status=sent; provider_message_id; emit message.sent }
  retryable(err): Tx{ 释放预留; attempts++; next_attempt_at=backoff; emit message.retrying }
  terminal(err): Tx{ 释放预留; status=failed; emit message.failed }
```

**webhook 出站安全**：`Verify` 与 `Send` 都对初始 URL 执行 `CheckURL`；HTTP 客户端 `CheckRedirect` 对**每一跳**复验（最多 10 跳），拨号层解析一次、只连接已校验 IP（防 DNS rebinding）；地址分类先归一化 IPv4-mapped/兼容形式，并递归判定 NAT64/6to4 嵌入的 IPv4；策略拒绝归为 `invalid_outbound_url`（终态、不重试）。`AllowPrivate` 默认 false，仅进程内测试/显式放行时绕过。

**回复回接**：provider inbound webhook 或 IMAP 拉取 → `Verify` → 用 `conversation_token` 找会话 → 注入 `source=channel`/邮件回复回合，发 `email.replied`；找不到会话则仅记录，不猜测。

**退避**：指数退避（如 30s/2m/10m/1h），封顶 `max_attempts`；耗尽入 outbox 死信，发 `message.failed`。仅 timeout/5xx/429 重试；4xx（除 429）立即失败。

## 5. 状态机

`message` 的 `status`：

```
accepted → sending → sent → delivered
sending → retrying → sending（退避后重试）
sending/retrying → failed（不可重试或耗尽）
accepted → suppressed（email 抑制命中）
accepted → duplicate（幂等键命中）
```

email 额外终态：`bounced`/`complained` 由 provider 回调驱动，从 `sent`/`delivered` 迁入。

## 6. 并发与事务

- reserve（配额预留 + 抑制/幂等判定）在 `ResourceStore.Tx` 内完成，配额行 `used_today` 行锁，保证不超发。
- 发送在事务外（网络不可回滚）；失败按结果补偿（释放预留 / 置重试）。
- 幂等键 `(sender_id, idempotency_key)` 唯一；同键不同 body → `conflict`。worker 可多副本，靠行锁 + 唯一键串行化。

## 7. 错误处理

| 场景 | code | HTTP | 依据 |
| --- | --- | --- | --- |
| 命中抑制名单 | `message_suppressed` | 422 | [05 §3](../docs/05-mechanisms.md) |
| 幂等键异体 | `idempotency_conflict` | 409 | [04 §1.3](../docs/04-api-contract.md) |
| 超日配额 | `quota_exceeded` | 429 | [04 §1.2](../docs/04-api-contract.md) |
| 出站 URL 非法/SSRF | `invalid_outbound_url` | 422 | [07](../docs/07-security-ops.md) |
| 发件域名未通过 SPF/DKIM/DMARC | `sender_verification_failed` | 422 | [05 §3](../docs/05-mechanisms.md) |
| provider 超时/5xx/429 | 退避重试 → `message.failed` | — | [05 §3](../docs/05-mechanisms.md) |

## 8. 验收判据

- **SND1**（FR-SND1）：`sender.type` 取 email|webhook；`message.kind` 与 sender 一致。
- **SND2**（FR-SND2）：发送前校验 SPF/DKIM/DMARC；未通过不投递。
- **SND3**（FR-SND3）：webhook 出站固定 URL 策略，SSRF 目标拒绝（含 302 逐跳复验与 DNS rebinding 防护）。
- **SND4**（FR-SND4）：reserve 事务覆盖抑制/URL/幂等/配额/端点可用性；失败显式 `suppressed`/`duplicate`/`quota_exceeded`。
- **SND5**（FR-SND5）：message 状态机完整；非法迁移被拒绝。
- **SND6**（FR-SND6）：耗尽进死信并发 `message.retrying`/`message.failed`。
- **SND7**（FR-SND7）：回复邮件经 conversation token 回接到唯一会话。
- **SND8**（FR-SND8）：配额 fail-closed，超限不投递。
- **SND9**（FR-SND9）：`suppression(address)` 唯一，命中即抑制。
