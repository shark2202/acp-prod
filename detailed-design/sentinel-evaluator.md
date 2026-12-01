---
type: Design
title: "详设 · Sentinel Evaluator"
description: "轮询 waiting 会话、确定性判定顺序、nudge/escalate/noop、episode 持久化、完成只来自显式声明"
tags: [design, runtime, sentinel, supervision]
status: stable
---

# 详设 · Sentinel Evaluator

> 接口见 [port-contracts.md §3.17](../architecture/port-contracts.md)。行为依据 [02 §9](../docs/02-architecture.md)、[05 §5](../docs/05-mechanisms.md)、[15 §7.1](../docs/15-pause-vs-done.md)。表见 [data-schema.md](../architecture/data-schema.md) 的 `supervision_policy`/`supervision_state`/`escalation`。

## 1. 职责与边界

**负责**：轮询 `status=waiting` 且 `wait_since + classify_after_seconds <= now` 的会话；按确定性顺序判定「硬阻塞 → 预算耗尽 → `response_duplicate`（loop breaker）→ 分类器」；产出 `nudge`（注入提醒回合）、`escalate`（建 Escalation 并交 Notifier）、`noop`（只记录）；持久化 episode 状态，重启不重复。

**不负责**：完成推断——`end_turn`、无 open plan、分类器结论都**不**产生完成，完成只来自显式声明（agent 经 `acp_session_complete` 或人经 API/CLI）；notify 投递本身（归 [notifier](notifier.md)）；回合执行（归 [supervisor](supervisor.md)）。

## 2. 接口契约

[port-contracts.md §3.17](../architecture/port-contracts.md)：

```go
type SentinelEvaluator interface {
    Tick(ctx context.Context, now time.Time) ([]EvaluationResult, error)
    Evaluate(ctx context.Context, sessionID string, now time.Time) (EvaluationResult, error)
}

type ClassifyFn func(ctx context.Context, in ClassifyInput) (ClassifyResult, error)
```

## 3. 数据结构

`supervision_policy`：`enabled`、`classify_after_seconds`、`nudge_interval`、`max_nudges`、`detectors`、`classifier`、`notifiers`。`supervision_state`（每会话唯一）：`nudge_count`、`held`、`last_report_sig`、`completed_at`、`episode_started_at`、`wait_since`。`escalation`：`kind`、`question`、`status`、`token`(索引)、`notify_channels`。`escalation_event` 记通知/回复时间线。

## 4. 关键流程

**评估循环**（[02 §9](../docs/02-architecture.md)）：

```
Tick(now):
  for sess in waiting_past_threshold(now):
    if state.completed_at != nil: continue           // 已声明完成，不再评估
    verdict := decide(sess)
    switch verdict:
      nudge  → nudge_count++; Inject(source=supervision, nudge); emit supervision.nudged
      escalate → open_or_join_escalation; Notifier.Send; emit escalation.opened/escalation.notified
      noop   → 记录 evaluation
    emit supervision.evaluated(verdict, reason, classifier_used)
```

**deterministic decide**：① 硬阻塞（可识别的卡死/超阈）→ escalate；② 预算耗尽 → escalate；③ `response_duplicate` loop breaker → escalate；④ 分类器 `ClassifyFn` → continue/needs_human/errored。分类器**失败 fail-safe**：不动作、保持现状。

**完成隔离**（[15 §7.1](../docs/15-pause-vs-done.md)）：`Completed` 只由 supervisor 的显式声明写 `completed_at`；Evaluator 见 `completed_at` 即跳过，新外部回合开启新 episode。

## 5. 状态机

episode（`supervision_state`）：`active → waiting → escalating → completed`；`escalating → active`（回复后恢复）。

Escalation：`open → notified → replied → resolved`；`open/notified → expired`（超时）；`open → superseded/cancelled`。同会话同时至多一个 open escalation。

## 6. 并发与事务

- 单 evaluator leader 轮询（单机本进程；规模化用租约），避免重复 nudge/escalate。
- 判定读快照；写动作（`nudge_count++`/建 escalation/事件）在同事务；nudge 注入异步。
- 幂等：`last_report_sig` 去重相同报告；重启后按 `nudge_count`/`completed_at` 续，不重复触发。

## 7. 错误处理

| 场景 | code/行为 | 依据 |
| --- | --- | --- |
| 分类器超时/报错 | fail-safe：不动作、保持 open | [05 §5](../docs/05-mechanisms.md) |
| Notifier 全失败 | escalation 仍 open，记录失败 | [02 §9](../docs/02-architecture.md) |
| 重复评估同一报告 | `last_report_sig` 去重 | §4 |
| 已完成会话再评估 | 跳过 | [15 §7.1](../docs/15-pause-vs-done.md) |

## 8. 验收判据

- **SEN1**（FR-SEN1）：`supervision_policy` 三面可管理，无隐藏评估路径。
- **SEN2**（FR-SEN2）：只评估 `status=waiting` 且达阈值的会话。
- **SEN3**（FR-SEN3）：判定顺序确定：硬阻塞 → 预算 → loop breaker → 分类器。
- **SEN4**（FR-SEN4）：分类器返回 continue/needs_human/errored 三态并驱动动作。
- **SEN5**（FR-SEN5）：同会话至多一个 open escalation。
- **SEN6**（FR-SEN6）：escalate 经 Notifier 通知并发 `escalation.notified`。
- **SEN7**（FR-SEN7）：回复 token → 唯一 open escalation → 对应 thread 注入。
- **SEN8**（FR-SEN8）：`supervision_state` 持久化，重启不重复 nudge。
- **SEN9**（FR-SEN9）：首 token/整回合超时命中发 `anomaly.detected`。
- **SEN10**（FR-SEN10）：`response_duplicate` loop breaker 命中即 escalate。
- **SEN11**（FR-SEN11）：`supervision_policy` 阈值生效。
- **SEN12**（FR-SEN12）：按策略选择分类器/通知模块。
- **SEN13**（FR-SEN13）：detector/classifier 不联网、不调 LLM。
- **SEN14**（FR-SEN14）：Notifier 选择满足 K1–K6 不变量。
- **SEN16**（FR-SEN16）：`nudge_append` 仅白名单变量替换。
- **SEN18**（FR-SEN18）：显式完成后写 `completed_at`，评估停止，新回合开新 episode。
