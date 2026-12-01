---
type: Design
title: "详设 · Approval Service"
description: "权限/升级审批的请求-决定-过期状态机、仅人或策略可决、超时 deny、回合结束撤销未决"
tags: [design, control-plane, approval]
status: stable
---

# 详设 · Approval Service

> 接口见 [port-contracts.md §3.14](../architecture/port-contracts.md)。行为依据 [03 §7](../docs/03-domain-model.md)、[02 §3.5](../docs/02-architecture.md)。表见 [data-schema.md](../architecture/data-schema.md) 的 `approval`。

## 1. 职责与边界

**负责**：创建审批（permission 回调、升级确认等）、接收决定、查询、过期；`kind=permission` 与 Session 的 `permission_policy` 协作；超时默认 deny；回合结束时撤销未决审批。

**不负责**：回合执行（归 [supervisor](supervisor.md)）；MCP 暴露决定工具——**agent 无 decide 工具**（[FR-MCP4](../docs/11-prd.md)）；通知（归 [notifier](notifier.md)）。

## 2. 接口契约

[port-contracts.md §3.14](../architecture/port-contracts.md)：

```go
type ApprovalService interface {
    Request(ctx context.Context, req ApprovalRequest) (ApprovalID, error)
    Decide(ctx context.Context, id ApprovalID, d ApprovalDecision) error // 仅人/策略；agent 无此工具
    Get(ctx context.Context, id ApprovalID) (Approval, error)
    Expire(ctx context.Context, now time.Time) error                     // 超时 deny；回合结束撤销未决
}
```

## 3. 数据结构

`approval`：`kind`(permission|escalation)、`session_id`、`turn_id`、`tool`、`input_summary`、`status`、`decision`、`decided_by`、`expires_at`、`remember_rule`。`permission_policy` 默认 `approve-reads`；`remember` 规则为 per-tool 白/黑名单（与 [resource-store](resource-store.md) 协作）。

## 4. 关键流程

```
permission 回调:
  policy=approve-all → 直接放行（不建审批）
  policy=deny-all    → 直接拒绝
  approve-reads      → 读类放行、写类建 approval(kind=permission)
Request → pending; emit approval.requested
Decide(by=human|policy) → approved/denied; emit approval.decided; 唤醒等待回合
Expire(now) → 过 expires_at 的 pending → denied(expired); emit approval.expired
回合结束 → 撤销该回合未决 pending（denied by=system）
```

**remember**：决定时可写 `remember_rule`，按工具白/黑名单影响后续同类请求，受 workspace/environment 隔离。

## 5. 状态机

```
requested → pending → approved
pending → denied（人/策略拒绝）
pending → denied（超时 expired）
pending → cancelled（回合结束撤销）
approved/denied/cancelled/expired 为终态
```

## 6. 并发与事务

- 单写者：`approval` 变更经 `ResourceStore.Tx`，与事件同事务。
- 决定与过期竞争：行状态 CAS（`status=pending` 才可迁移），先到先得；重复决定幂等返回当前态。
- 回合结束撤销与人工决定竞争同样由状态 CAS 裁决，避免「已批准却被撤销执行」。

## 7. 错误处理

| 场景 | code | HTTP | 依据 |
| --- | --- | --- | --- |
| 审批不存在 | `approval_not_found` | 404 | §1 |
| 非 pending 再次决定 | `precondition_failed` | 412 | §1 |
| agent 尝试 decide | `forbidden` | 403 | [FR-MCP4](../docs/11-prd.md) |
| 自批（decided_by=请求方且策略禁止） | `forbidden` | 403 | §1 |

## 8. 验收判据

- **A1**（FR-A1）：permission 回调按策略产生 `approval(kind=permission)` 或直接放行/拒绝。
- **A2**（FR-A2）：默认 `approve-reads`；读放行、写审批。
- **A3**（FR-A3）：超时 deny；回合结束撤销未决；状态 CAS 防竞争。
- **A4**（FR-A4）：MCP 无 decide 工具，agent 不能自批。
- **A5**（FR-A5）：`remember` 规则 per-tool 白/黑名单，受环境隔离。
