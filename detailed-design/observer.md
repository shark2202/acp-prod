---
type: Design
title: "详设 · Observer / Health"
description: "OTel 追踪、Prometheus 指标、结构化日志、脱敏、有界异步导出、healthz/readyz/metrics"
tags: [design, cross-cutting, observability]
status: stable
---

# 详设 · Observer / Health

> 接口见 [port-contracts.md §3.22](../architecture/port-contracts.md)、[17 §4](../docs/17-interface-catalog.md)。行为依据 [07 §8](../docs/07-security-ops.md)。覆盖 [FR-OPS4](../docs/11-prd.md) 与 P2 健康端点。

## 1. 职责与边界

**负责**：统一埋点——分布式追踪（OTel span）、指标（Prometheus counter/gauge/histogram）、结构化日志；提供 `/healthz`（存活）、`/readyz`（就绪）、`/metrics`；属性脱敏；导出缓冲有界。

**不负责**：业务判定；不阻塞请求关键路径；不采集敏感值（token、secret、正文）。

## 2. 接口契约

[port-contracts.md §3.22](../architecture/port-contracts.md)：

```go
type Observer interface {
    Event(ctx context.Context, name string, attrs map[string]any)
    Span(ctx context.Context, name string) (context.Context, func())
    Metric(ctx context.Context, name string, value float64, labels map[string]string)
}

type Health interface {
    Check(ctx context.Context) (HealthReport, error) // /healthz /readyz /metrics
}
```

## 3. 数据结构

`HealthReport`：`status`(ok|degraded|down)、`checks[]`（db、event log head、outbox lag、scheduler、supervisor、plugins）、`version`、`uptime`。指标命名 `acp_<subsystem>_<metric>`；span 名如「turn 执行」「webhook 入口」（追踪名，非领域事件）。

## 4. 关键流程

```
Span(ctx,name): parent := from(ctx); span := start(name); return childCtx, end
Event(ctx,name,attrs): 脱敏(attrs) → 结构化日志
Metric(...): 累加/观测 → 导出缓冲（有界）
Health.Check(ctx):
  并行探测各子系统（超时）→ 聚合 status
  /healthz: 进程存活即 ok
  /readyz : 依赖可用才 ok（db/迁移/必需插件）
  /metrics: Prometheus 文本
```

## 5. 状态机

readiness：`starting → ready ↔ degraded → down`；写操作只在 `ready`/`degraded` 接受，`down` 拒绝并 503。

## 6. 并发与事务

- 埋点非阻塞：缓冲满时**丢弃**并自增 `acp_observer_dropped_total`，绝不给业务加背压。
- 导出批异步（OTel batch / Prometheus pull）；shutdown 时 flush 有上限。
- Health 探测带独立超时，不共享业务连接池的阻塞路径。

## 7. 错误处理

| 场景 | 行为 | 依据 |
| --- | --- | --- |
| 导出后端不可用 | 缓冲丢弃 + 计数，业务不受影响 | §6 |
| 探测超时 | 该 check=`down`，整体 `degraded`/`down` | §4 |
| `down` 时写请求 | `service_unavailable`（503） | [07](../docs/07-security-ops.md) |
| 敏感属性 | 脱敏/丢弃 | §1 |

## 8. 验收判据

- **OPS4**（FR-OPS4）：OTel span + Prometheus 指标 + 结构化日志齐备，命名稳定。
- **OB1**：埋点不阻塞请求路径；缓冲满丢弃并计数。
- **OB2**：属性脱敏，无 token/secret/正文泄露。
- **OB3**：`/healthz`、`/readyz`、`/metrics` 存在；`down` 时写返回 503。
- **OB4**：`/readyz` 反映 db/迁移/必需插件，而非仅进程存活。
