---
type: Design
title: "详设 · Object Store"
description: "转录/附件/大 payload 的内容寻址存储、大小上限、storage_ref 引用、本地目录（可选 S3）与保留回收"
tags: [design, storage, object]
status: stable
---

# 详设 · Object Store

> 接口见 [port-contracts.md §3.23](../architecture/port-contracts.md)。行为依据 [02 §10](../docs/02-architecture.md)。引用约定见 [event-catalog.md](../contracts/event-catalog.md)（`storage_ref`）。

## 1. 职责与边界

**负责**：存放转录、附件、webhook 原始 body、触发 payload 全文等大对象；返回内容寻址引用；事件只存 `storage_ref`；v1 用本地对象目录（可选 S3）；按大小上限截断/拒绝；按保留策略回收。

**不负责**：资源行（归 [resource-store](resource-store.md)）；事件信封（归 [event-bus-outbox](event-bus-outbox.md)）；加密密钥托管（归 [secret-resolver](secret-resolver.md) / KMS）。

## 2. 接口契约

[port-contracts.md §3.23](../architecture/port-contracts.md)：

```go
type ObjectStore interface {
    Put(ctx context.Context, r io.Reader, meta ObjectMeta) (ObjectRef, error) // 内容寻址
    Get(ctx context.Context, ref ObjectRef) (io.ReadCloser, error)
    Stat(ctx context.Context, ref ObjectRef) (ObjectMeta, error)
    Delete(ctx context.Context, ref ObjectRef) error
}
```

## 3. 数据结构

`ObjectRef`：`sha256:<hex>`（内容寻址）。`ObjectMeta`：`size`、`content_type`、`workspace_id`、`environment_id`、`retention`、`created_at`。物理布局 v1：`<root>/<ws>/<env>/<aa>/<sha256>`；S3 同键。单对象上限（如 64 MiB），超限拒绝，调用方改存摘要/引用。

## 4. 关键流程

```
Put(r, meta):
  stream → hash(sha256) → 若已存在同 hash 直接复用（去重）
  超 size 上限 → 413/拒绝
  落盘（临时文件 → 原子 rename）→ 返回 ref
Get(ref): 校验存在 → 返回 reader
Stat(ref): 返回 meta（size/type/retention）
Delete(ref): 按引用计数；仍被事件/资源引用则仅标记，待 GC
```

调用方约定：事件 `data` 内放 `storage_ref`，正文不入事件；读取方按 ref 二次取。

## 5. 状态机

无业务状态机。对象生命周期：`written → referenced → unreferenced → deleted`；GC 依据引用计数 + `retention` 到期回收，删除前确认无活跃引用。

## 6. 并发与事务

- 内容寻址天然幂等：同内容并发 Put 收敛到同一 ref（临时文件 + 原子 rename 保证不半写）。
- 对象存储**不参与**资源事务；资源事务只写 `storage_ref`。失败补偿：先 Put 后提交事务，孤儿对象由 GC 清理。
- 读写流式、有界；大文件不整块进内存。

## 7. 错误处理

| 场景 | code | HTTP | 依据 |
| --- | --- | --- | --- |
| 对象超限 | `payload_too_large` | 413 | [02 §10](../docs/02-architecture.md) |
| 引用不存在 | `object_not_found` | 404 | §1 |
| 存储不可用 | `service_unavailable` | 503 | [07](../docs/07-security-ops.md) |
| 校验和不符 | `object_corrupted` | — | §4 |

## 8. 验收判据

- **OS1**（FR-ACC1）：大对象走对象存储，事件只用 `storage_ref`，不内联正文。
- **OS2**：内容寻址去重；同内容返回同一 ref。
- **OS3**：大小上限强制；超限拒绝不半写。
- **OS4**（FR-OPS5）：可随备份/保留策略回收；删除前确认无活跃引用。
- **OS5**：并发 Put 幂等，不产生半写/损坏对象。
