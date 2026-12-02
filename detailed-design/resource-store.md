---
type: Design
title: "详设 · ResourceStore / IdempotencyStore"
description: "事务 CRUD、generation/CAS、双作用域、幂等键、审计与用量聚合的单一写者"
tags: [design, storage, sqlite]
status: stable
---

# 详设 · ResourceStore / IdempotencyStore

> 实现对接口见 [port-contracts.md §3.7–§3.8](../architecture/port-contracts.md)。行为依据 [02 §10](../docs/02-architecture.md)、[03](../docs/03-domain-model.md)、[04 §1.3](../docs/04-api-contract.md)。DDL 见 [data-schema.md](../architecture/data-schema.md)。

## 1. 职责与边界

**负责**：资源的事务 CRUD；`generation` 单调递增与 CAS（`expected_generation`）；双作用域 `(workspace_id, environment_id)` 强过滤；单事务边界（资源行 + 事件 + outbox + 审计）；幂等键去重 `(workspace, method, path, key)`；审计只追加；用量聚合。

**不负责**：配置的解析/校验/冲突解决（归 config-reconciler，本层只提供 `Tx` 与 `Put` CAS）；事件格式与订阅（归 event-bus-outbox）；认证授权（归 authn-authz）。

**不变量**：跨租户/跨环境查询一律 `not_found`（不泄露存在性）；同一 `(workspace_id, seq)` 唯一；`generation` 严格递增且永不回退。

## 2. 接口契约

[port-contracts.md §3.7–§3.8](../architecture/port-contracts.md)：

```go
type ResourceStore interface {
    Get(ctx context.Context, ref ResourceRef) (Resource, error)
    Put(ctx context.Context, r Resource, expectedGeneration uint64) (uint64, error)
    Delete(ctx context.Context, ref ResourceRef) error
    List(ctx context.Context, ref ResourceRef, cursor string, limit int) ([]Resource, string, error)
    Tx(ctx context.Context, fn func(Tx) error) error
}
type Tx interface {
    Get(ctx context.Context, ref ResourceRef) (Resource, error)
    Put(ctx context.Context, r Resource, expectedGeneration uint64) (uint64, error)
    AppendEvent(ctx context.Context, e Event) (uint64, error)
    EnqueueOutbox(ctx context.Context, d Delivery) error
    AppendAudit(ctx context.Context, a AuditRecord) error
}
type IdempotencyStore interface {
    Begin(ctx context.Context, scope IdemScope, key string, bodyHash string) (IdemResult, error)
    Complete(ctx context.Context, scope IdemScope, key string, resp StoredResponse) error
    Abandon(ctx context.Context, scope IdemScope, key string) error
}
```

## 3. 数据结构

- `Resource{Ref ResourceRef, Spec json.RawMessage, Generation uint64, Source string, ManagedBy string, FilePath, FileHash string, UpdatedAt time.Time}`。
- `ResourceRef{WorkspaceID, EnvironmentID, Kind, Key}` —— **每条查询强制携带双作用域**；存储层构造的 SQL 永远 `WHERE workspace_id=? AND environment_id=?`。
- `IdemScope{WorkspaceID, EnvironmentID, Method, Path}` + `key` + `bodyHash`；保留 24h。
- 表见 [data-schema.md §1](../architecture/data-schema.md)（全部资源表 + `idempotency`/`audit_log`/`usage_record`）。

## 4. 关键流程

**CAS 写**：

```
Put(r, expectedGeneration):
  Tx(BEGIN IMMEDIATE):
    cur := SELECT … WHERE 双作用域 (FOR UPDATE / 行锁)
    if cur == nil:
        expectedGeneration==0 才能 INSERT，generation=1；否则 precondition_failed
    else:
        if cur.generation != expectedGeneration → precondition_failed (412) / config_conflict (409)
        if 规范内容未变（幂等） → no-op，返回原 generation（不重复事件）
        UPDATE … generation=cur.generation+1
    （调用方在 Tx 内追加事件/outbox/审计）
  return newGeneration
```

**幂等**：

```
Begin(scope, key, bodyHash):
  命中行:
    bodyHash 相同 → Hit=true，返回 Stored（重放原响应）
    bodyHash 不同 → Conflict=true（409 idempotency_conflict）
  未命中 → INSERT(expires_at=now+24h)，进入执行
Complete(...): 写 response（同本次事务，保证与副作用原子）
Abandon(...): 执行失败且无副作用时删除占位，避免占用 key
```

**审计/用量**：所有写面（file/api/mcp/cli/ws）在 Tx 内 `AppendAudit`；回合结束与投递回执累加 `usage_record`（按 ws/env/session/day）。进程启动时先从 durable `turn.completed` 事件重算 turn 派生列（绝对聚合，重启幂等），再跟随 live 事件增量。

## 5. 状态机

本模块无业务状态机；资源状态由各资源表列表达。适用的元状态：`generation` 单调递增（不回退）；幂等占位 `absent → reserved → completed`（异常路径 `→ abandoned`）。

## 6. 并发与事务

- **单一写者**：SQLite `BEGIN IMMEDIATE` 串行化所有写；WAL 允许并发读（读提交前或提交后快照，[02 §5.2.4](../docs/02-architecture.md)）。
- **单事务边界**：`Tx` 是唯一的写入口；资源行、`generation++`、事件、outbox、审计要么全成要么全不成（[02 §4.3](../docs/02-architecture.md)）。
- 规模化换 Postgres：保留同表同列语义，`BEGIN IMMEDIATE` 换 `SKIP LOCKED`/行锁；`(workspace_id, seq)` 与 `generation` 语义不变。
- agent I/O 不在事务内：事务只覆盖 DB 写，避免长事务阻塞读。

## 7. 错误处理

| 场景 | code | HTTP | 依据 |
| --- | --- | --- | --- |
| 不存在/跨环境 | `not_found` | 404 | error-catalog §1 |
| 同 key 异 body | `idempotency_conflict` | 409 | §1 |
| CAS 不匹配 | `precondition_failed` | 412 | §1 |
| 同 key 并发重绑 | `conflict` | 409 | §1 |
| 依赖不可用 | `service_unavailable` | 503 | §1 |

## 8. 验收判据

- **R1**（FR-ACC1/FR-ACC4）：四写面（file/api/mcp/cli/ws）+ SQLite 仅 runtime 写；单写者；迁移门控；无网络暴露。
- **R2**（FR-ACC5）：同一写产生同 generation/同事件/同审计；并发冲突显式 409/412，不静默覆盖。
- **R3**（FR-ACC2）：`/v1` 幂等 `(workspace,method,path,key)` 24h；同 body 返回原响应、异 body 409；游标分页 `{data,has_more,next_cursor}`。
- **R4**（FR-A5）：`remember` per-tool 规则可落库、可撤销、生效范围可见。
- **R5**（FR-OPS1）：所有写面在 Tx 内留审计（谁/对什么/结果/IP/UA/request_id），只追加可导出。
- **R6**（FR-OPS2）：`usage_record` 按 ws/env/session/day 三维可查，聚合值等于原始记录求和。
- **R7**（FR-OPS5）：`db backup` 用 `VACUUM INTO`；还原到新实例后会话可 resume、事件不重复、outbox 不丢。
- **R8**（FR-CLI6）：`db backup|vacuum|check|migrate|shell --read-only` 加锁、不暴露网络。
