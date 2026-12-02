---
type: Design
title: "详设 · EventLog / EventBus / Outbox"
description: "事件追加与 seq、读游标与订阅、WS/SSE 投影、outbox 至少一次投递与死信"
tags: [design, storage, events, outbox]
status: stable
---

# 详设 · EventLog / EventBus / Outbox

> 实现对接口见 [port-contracts.md §3.5–§3.6](../architecture/port-contracts.md)。行为依据 [02 §4](../docs/02-architecture.md)、[03 §8](../docs/03-domain-model.md)、[13](../docs/13-cfg-dfg.md)。事件类型见 [contracts/event-catalog.md](../contracts/event-catalog.md)；表见 [data-schema.md](../architecture/data-schema.md) 的 `event`/`outbox`/`event_subscription`。

## 1. 职责与边界

**负责**：事件的追加写与 workspace 内单调 `seq`；按游标读、按过滤订阅；WS/SSE 实时投影（有界缓冲 + lag/resync）；进程内事件扇出；Outbox 与资源状态同事务入队、dispatcher 至少一次外发、指数退避、死信与重放。

**不负责**：业务真相（状态在资源表，事件只是信号，[02 §4.2](../docs/02-architecture.md)）；通知判定（归 Sentinel/Notifier）；事件的「重发」（重放生成新 delivery id）。

**单向依赖**：event bus **不回调** agent loop；agent 输出经 Supervisor 归一后**单向**写入（[02 §4.3](../docs/02-architecture.md)）。

## 2. 接口契约

[port-contracts.md §3.5–§3.6](../architecture/port-contracts.md)：

```go
type EventLog interface {
    Append(ctx context.Context, events []Event) ([]uint64, error)
    Read(ctx context.Context, fromSeq uint64, limit int, f Filter) ([]Event, uint64, error)
    Subscribe(ctx context.Context, f Filter, fromSeq uint64) (<-chan Event, error)
    Head(ctx context.Context) (uint64, error)
}
type EventBus interface {
    Publish(ctx context.Context, events ...Event) error
    Subscribe(ctx context.Context, f Filter) (Subscription, error)
}
type Outbox interface {
    Enqueue(ctx context.Context, d Delivery) error
    Claim(ctx context.Context, lease time.Duration, limit int) ([]Delivery, error)
    Ack(ctx context.Context, id string) error
    Nack(ctx context.Context, id string, retryAt time.Time, dead bool) error
}
```

## 3. 数据结构

- `event`：`id`(`evt_`)、`seq`、`workspace_id`、`environment_id`、`session_id`/`turn_id`（可空）、`type`、`occurred_at`、`data`(JSON)、`trace_id`、`storage_ref`。唯一 `(workspace_id, seq)`。
- `outbox`：`kind`、`subscription_id`、`event_id`、`attempts`、`status`(`pending|claimed|delivered|dead`)、`next_attempt`、租约列。
- 进程内 `Subscription`：per-subscription 游标 + 有界 channel（容量可配，默认 1024）。

## 4. 关键流程

**追加（与业务写同事务）**：

```
Tx:
  seq := Head() + 1 ...（同一事务内分配，保证 workspace 内单调）
  INSERT event(seq, ...) ; 若大对象 → 先写对象存储得 storage_ref
  更新资源行 + generation/CAS（调用方）
  INSERT outbox（如需外发）
commit 后：EventBus.Publish(events) → 进程内扇出（WS/SSE/缓存失效）
```

**读/订阅投影**：

```
Subscribe(filter, fromSeq):
  先回放 [fromSeq, Head] 内匹配事件（按 seq 升序）
  再接入实时流；逐条 seq → 过滤 → 推入有界缓冲
  缓冲满 → 发 lag{from,to}，消费者 ack 推进游标或触发 resync（重启订阅）
WS: 帧 hello/welcome → subscribe{session_id,types,debug} → event/lag/resync/pong
SSE: Last-Event-ID = WS resume_from（共用 seq 游标）
```

**Outbox 投递**：

```
dispatcher loop:
  d := Claim(lease=30s, limit=N)         // 租约抢占 pending/lease 过期行
  resp := signedPOST(subscription.url, d.event)  // HMAC；不跟随重定向；有超时/响应上限
  2xx → Ack（归档）；超时/5xx/429 → Nack(retryAt=now+backoff)；
  重试耗尽 → Nack(dead=true) → 死信（可 replay）
```

## 5. 状态机

| Outbox 状态 | 迁移 |
| --- | --- |
| `pending` | Claim → `claimed`；到点由 dispatcher 抢 |
| `claimed` | 投递成功 → Ack → `delivered`；失败 → 退避 → `pending` |
| `pending`（退避耗尽） | Nack(dead) → `dead`（死信，可重放 → `pending`） |

事件本身无状态机（只追加）；消费者按 `event.id` 去重（至少一次语义）。WS 订阅生命周期：`connecting → replaying → live → resync(可重启) → closed`。

## 6. 并发与事务

- 单一写者：`Append` 经 `ResourceStore.Tx`（`BEGIN IMMEDIATE`），`seq` 分配与业务写原子；回滚则事件不落库。
- 读与写并发：SQLite WAL 下读事务与提交并发，读到的是提交前或提交后（快照读，[02 §5.2.4](../docs/02-architecture.md)）。
- 慢消费者隔离：每订阅有界缓冲，溢出 `lag/resync`，**绝不阻塞写者**（[FR-E4](../docs/11-prd.md)）。
- dispatcher 与 ingress、agent 解耦：各自 goroutine 池；慢外发不阻塞写入（[02 §4.3](../docs/02-architecture.md)）。

## 7. 错误处理

| 场景 | 行为 | 依据 |
| --- | --- | --- |
| 慢消费者/缓冲溢出 | 发 `lag` + `resync`，不阻塞写者 | [FR-E4](../docs/11-prd.md) |
| 订阅游标过旧/超窗口 | `resync`，客户端拉快照后续订 | [FR-E3](../docs/11-prd.md) |
| 回调目标失败 | 指数退避 → 死信 → 可 replay（P2 仅暴露投递历史；replay 端点未实现） | [FR-SND6](../docs/11-prd.md)（复用 outbox） |
| debug 无 admin | 拒绝 `insufficient_scope` 403 | [FR-E5](../docs/11-prd.md) |
| event 表写入失败 | 整个业务事务回滚 | [02 §5.2.2](../docs/02-architecture.md) |

## 8. 验收判据

- **E1**（FR-E1）：`(workspace_id, seq)` 唯一；会话内子序列连续；`id` 为 `evt_` 前缀。
- **E2**（FR-E2）：WS 多会话多路复用；SSE 支持 `Last-Event-ID`；二者共用同一 `seq` 游标。
- **E3**（FR-E3）：断线以 `resume_from`/`Last-Event-ID` 续传，不重不漏（按 `event.id` 去重）；缺口显式 `resync`。
- **E4**（FR-E4）：缓冲上限可配；溢出发 `lag`/`resync` 且有事件；写者永不因慢消费者阻塞（压测慢 SSE）。
- **E5**（FR-E5）：类型前缀/会话过滤生效；debug 需 `admin:*`；事件不含密钥/完整环境变量（脱敏断言）。
- **E6**（FR-SND6）：回调死信可 replay，重放沿用原 `event_id`、生成新 delivery id。**P2 当前未实现 replay 端点，只暴露投递历史；本判据暂不宣称通过。**
- **E7**（FR-CFG10）：`config.applied/rejected/conflict` 经 append 落库且可订阅。
