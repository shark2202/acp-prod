---
type: Design
title: "详设 · TurnQueue"
description: "每会话 FIFO、单活跃、有界深度、租约领取、幂等、取消与超时"
tags: [design, runtime, queue]
status: stable
---

# 详设 · TurnQueue

> 实现对接口见 [port-contracts.md §3.3](../architecture/port-contracts.md)。行为依据 [03 §3 Turn](../docs/03-domain-model.md)、[02 §3.1/§3.4](../docs/02-architecture.md)、[05 §1](../docs/05-mechanisms.md)、[13](../docs/13-cfg-dfg.md)。表见 [data-schema.md](../architecture/data-schema.md) 的 `turn`。

## 1. 职责与边界

**负责**：每会话 FIFO 队列；单活跃回合；有界深度（默认 32）；入队返回 `202 + turn_id`；租约领取与过期回收；幂等 `(session_id, idempotency_key)`；取消（terminates 当前回合、保留队列其余）。是**唯一执行原语的入队口**（[FR-T1](../docs/11-prd.md)）。

**不负责**：实际 `session/prompt` 执行与进程管理（归 Supervisor）；事件持久化（归 EventLog，经 Tx）；配额/计费聚合（归 UsageStore，后续轮）。

## 2. 接口契约

[port-contracts.md §3.3](../architecture/port-contracts.md)：

```go
type TurnQueue interface {
    Enqueue(ctx context.Context, sessionID string, in TurnInput) (TurnID, error)
    Claim(ctx context.Context, sessionID string, lease time.Duration) (Turn, error)
    Ack(ctx context.Context, turnID string, res TurnResult) error
    Nack(ctx context.Context, turnID string, retry bool) error
    Depth(ctx context.Context, sessionID string) (int, error)
    ReapExpired(ctx context.Context, now time.Time) ([]TurnID, error)
}
```

## 3. 数据结构

`turn` 行（关键列）：`status`(`queued|running|succeeded|failed|cancelled`)、`source`、`input`(JSON)、`idempotency_key`、`queue_position`、`trace_id`、`lease_owner`、`lease_expires_at`、`queued_at/started_at/ended_at`。唯一键 `turn(session_id, idempotency_key)`；热路径索引 `idx_turn_queue(session_id,status,queued_at) WHERE status IN ('queued','running')`。

## 4. 关键流程

**入队**（[13](../docs/13-cfg-dfg.md)）：

```
Enqueue(sessionID, in):
  会话存在且非 closed? 否 → session_not_found / session_closed
  IdempotencyStore.Begin((session,idempotency_key), bodyHash):
     命中同 body → 返回原 turn（202，幂等）
     命中异 body → idempotency_conflict(409)
  Depth(sessionID) < maxQueueDepth(32)? 否 → queue_full(429, retry_after)
  Tx: INSERT turn(status=queued, queue_position=next) + event(turn.queued) + outbox
  返回 turn_id（202 仅表示入队，不表示完成，[FR-T3](../docs/11-prd.md)）
```

**领取/执行/终态**：

```
Claim(sessionID, lease):
  仅当该会话无 running turn：抢占最旧 queued（租约，lease=2*turn_timeout 上限）
  UPDATE status=running, started_at, lease_* → 返回 turn（交给 Supervisor.Prompt 执行）
Ack(turnID, res):
  UPDATE status=succeeded/failed/cancelled + output/error/ended_at + event(turn.completed|failed|cancelled)
  释放租约；触发下一条 Claim
Nack(turnID, retry=true):
  失败且租约过期未确认 → status 回 queued（保留 queue_position）或按 retry=false 置 failed
ReapExpired(now):
  租约过期仍 running 的行 → 视为崩溃，Nack(retry) 处理并发 session 失败信号
```

**取消**：`Cancel(turnID)` 仅作用于 `running` 或队首；发 `session/cancel` → `cancel_grace`(5s) → 杀进程组；UPDATE 当前 turn `cancelled`，**队列内其余条目保留**（[FR-T4](../docs/11-prd.md)）。`turn_timeout`(30min) 到点同样触发取消路径。

## 5. 状态机

```
queued ──Claim──▶ running ──Ack(success)──▶ succeeded
queued ──Nack(drop)──▶ failed
running ──Ack(error)──▶ failed
running ──Cancel/超时──▶ cancelled
running ──退避/租约过期──▶ queued（retry）
```

不变式：同一 `session_id` 至多一个 `running`；`queue_position` 入队单调递增保证 FIFO。

## 6. 并发与事务

- 单写者：`Enqueue`/`Claim`/`Ack`/`Nack` 全在 `ResourceStore.Tx`（SQLite `BEGIN IMMEDIATE`）内，串行化；规模化换 `SELECT … FOR UPDATE SKIP LOCKED`。
- 单活跃由「Claim 仅在无 running 时成立」+ 事务串行保证（[02 §4.3](../docs/02-architecture.md)）。无进程内锁跨会话竞争。
- 租约列支撑多 worker：worker 崩溃 → `ReapExpired` 回收，其他节点可接管（[02 §3.6](../docs/02-architecture.md)）。
- 事件与状态同事务写入，回滚时事件不落库。

## 7. 错误处理

| 场景 | code | HTTP | 依据 |
| --- | --- | --- | --- |
| 队列已满 | `queue_full` | 429 | error-catalog §2 |
| 同 key 异 body | `idempotency_conflict` | 409 | §1 |
| 会话不存在/关闭 | `session_not_found`/`session_closed` | 404/409 | §2 |
| 回合不存在 | `turn_not_found` | 404 | §2 |
| 已结束无法取消 | `turn_not_cancellable` | 409 | §2 |
| 超时 | `turn_timeout` | 504 | §2 |

## 8. 验收判据

- **Q1**（FR-T2）：默认深度 32；第 33 条返回 `429 queue_full` 且带 `retry_after`；同一会话永不并发执行两回合。
- **Q2**（FR-T3）：`POST turns` 返回 `202 + turn_id`；每条终态可经查询/WS/SSE/回调获得。
- **Q3**（FR-T4）：取消保留队列其余条目；`cancel_grace` 后杀进程组；`turn_timeout` 到点 cancel；事件可见。
- **Q4**（FR-T5）：`(session_id, idempotency_key)` 24h 内同 body 返回原 turn，异 body `409 idempotency_conflict`。
- **Q5**（FR-T6）：回合 `output` 记 stop_reason/usage、`error`、`trace_id`；v1 五类 stop reason、v2 含 `error`。
- **Q6**：杀 worker 后 `ReapExpired` 回收 running 回合，下一 worker 继续；无「永远 running」。
