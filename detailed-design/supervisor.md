---
type: Design
title: "详设 · ACP Supervisor"
description: "常驻进程生命周期、会话状态机、回合管线、权限回调、失败域、nudge 注入与完成应用"
tags: [design, runtime, acp, supervisor]
status: stable
---

# 详设 · ACP Supervisor

> 实现对接口见 [port-contracts.md §3.2](../architecture/port-contracts.md)。行为依据 [02 §3](../docs/02-architecture.md)、[03 §3](../docs/03-domain-model.md)、[05 §1/§5](../docs/05-mechanisms.md)、[15](../docs/15-pause-vs-done.md)。表见 [data-schema.md](../architecture/data-schema.md) 的 `agent_session`/`turn`/`supervision_state`/`approval`。

## 1. 职责与边界

**负责**：一个 AgentSession ↔ 一个常驻 agent 子进程（独占持有者）；会话生命周期状态机；回合执行管线（领取 → `session/prompt` → 事件归一 → 终态）；权限回调转 Approval；崩溃退避/回收/resume；首 token 与整回合计时（anomaly 数据源）；nudge 回合注入（`source=supervision`）；完成声明应用。

**不负责**：队列深度/入队计费（归 TurnQueue）；调度触发（归 Scheduler）；事件持久化/投影（归 EventLog/EventBus）；凭据解密（归 SecretResolver）；通知投递（归 Notifier，后续轮）。

**关键不变量**：同一会话同时只有一个持有者（FR-S1）；acp_prod **从不创建会话**，只请求/代理 `session/new`；`acp_session_id` 只是指针（[03 §3](../docs/03-domain-model.md)）。

## 2. 接口契约

实现 [port-contracts.md §3.2](../architecture/port-contracts.md) 的 `Supervisor`：

```go
type Supervisor interface {
    Ensure(ctx context.Context, spec SessionSpec) (SessionHandle, error)
    Prompt(ctx context.Context, sessionID string, in TurnInput) (TurnID, error)
    Cancel(ctx context.Context, turnID string) error
    Resume(ctx context.Context, sessionID string) error
    Close(ctx context.Context, sessionID string) error
    Snapshot(ctx context.Context, sessionID string) (SessionSnapshot, error)
    Complete(ctx context.Context, sessionID string, decl CompletionDecl) error
}
```

依赖：`AgentAdapter`（argv/env/协商/resume）、`TurnQueue`（Claim/Ack/Nack）、`EventLog`（Append）、`ApprovalService`（permission）、`SecretResolver`（auth_ref）。

## 3. 数据结构

- `SessionHandle{SessionID, AgentKey, Process *exec.Cmd, Conn ACPConn, Lease}`。
- `TurnInput{Text, Resources, Source, IdempotencyKey, TraceID}`（来自 TurnQueue 领取的行）。
- 进程内 per-session 状态：`activeTurn`、读泵/写泵 goroutine、`firstTokenTimer`、`turnTimer`、`normalizedOutputs` 环形缓冲（去重指纹，K 个）。
- 持久化：`agent_session`（status/wait_reason/acp_session_id/usage）、`turn`（状态/输出/trace）、`supervision_state`（episode）、`approval`（permission）。

## 4. 关键流程

**回合管线**（[02 §3.4](../docs/02-architecture.md)）：

```
Prompt(ctx, sessionID, in):
  // 入队与计费在 TurnQueue（见 turn-queue.md）；此处为执行侧
  等待 Claim 到该会话的 queued turn（单活跃）
  if 进程不在: startProcess() → initialize+session/new|resume → 失败则 turn failed+session failed
  activeTurn = turn; 启动 firstTokenTimer / turnTimer
  session/prompt{input}
  loop over session/update*:
    归一为事件（turn.output.delta / tool.* / plan.updated / usage）
    EventLog.Append（与业务写同事务由上层 Tx 包裹）/ 发布
    首内容增量到达 → 停止 firstTokenTimer
  on prompt response:
    cancelled → stop_reason=cancelled
    超时(turnTimer) → session/cancel → grace(5s) → kill 进程组
    错误 → turn failed
    正常 → turn succeeded（记录 stop_reason/usage/output）
  // 完成声明回合内：succeeded 时应用 completion_pending_turn_id，failed/cancelled 丢弃
  发 turn.completed/failed/cancelled；释放 activeTurn；Ack 到 TurnQueue
```

**权限回调**：agent 发 `session/request_permission` → 创建 `approval(kind=permission)`（ApprovalService.Request），按 `permission_policy` 默认（approve-reads 自动批读；写/执行进审批；非交互无人值守 deny/fail-closed，[FR-A2](../docs/11-prd.md)）→ 回复 allow/deny。超时 5min 按 deny；回合结束撤销未决（FR-A3）。

**nudge 注入**（FR-SEN15）：`Prompt(sessionID, TurnInput{Source:"supervision", Text: envelope})`——固定信封只拼 acp_prod 可观测信号（`wait_reason`/上一回 `stop_reason`/最后 assistant 文本/最近输入/未完成 plan/最近错误），**不编造 goal**；`nudge_count++` 并发 `supervision.nudged`；达 `max_nudges` 转 `escalate(heartbeat)`（由 Sentinel 触发，Supervisor 只负责注入）。`source=supervision` 不开启新 episode。

**完成应用**（FR-SEN17/SEN18）：`Complete(sessionID, decl)`——回合内记 `completion_pending_turn_id`，成功结束才应用；非回合内（waiting/idle）立即应用；写 `supervision_state.completed_at/completed_by` + 发 `supervision.completed` + 关闭 open escalation（`resolution=completed`）；open `permission` escalation 存在 → `409 approval_pending`；同 episode 幂等；新外部回合开启新 episode（清空 completed/nudge/sig）。

## 5. 状态机

会话状态（`agent_session.status`，[02 §3.1](../docs/02-architecture.md)）：

```
[*] → provisioning → idle             (initialize+session/new|resume 成功)
provisioning → failed                  (握手失败/版本不符)
idle → running                         (领取 turn)
running → idle                         (turn 成功)
running → waiting                      (ask_user/等回复结束)
running → failed                       (崩溃/超时/不可恢复)
waiting → running                      (收到输入/回复/审批)
idle|waiting → suspended               (idle_ttl 到期，回收进程)
suspended → provisioning               (下次输入触发 resume)
failed → provisioning                  (显式 retry 或下次输入)
idle|waiting|failed|suspended → closed (DELETE)
```

回合适配状态：`queued → running → succeeded | failed | cancelled`（TurnQueue 拥有）。完成**不是** status 值（在 `supervision_state.completed_at`）。

## 6. 并发与事务

- 每会话一个「执行协程」独占 `activeTurn`；读泵/写泵各一 goroutine 处理 JSON-RPC 帧（不并发写同一 conn）。
- 单活跃：仅在 `Ack` 释放 `activeTurn` 后才 Claim 下一条（[FR-T2](../docs/11-prd.md)）。取消只终止当前回合并保留队列其余条目（FR-T4）。
- 进程持有用租约（`runtime_node` + 租约列）；节点宕机租约过期后其他节点可接管并 resume（[02 §3.6](../docs/02-architecture.md)）。
- 所有状态迁移 + 事件 + outbox 在 `ResourceStore.Tx`（`BEGIN IMMEDIATE`）单事务内完成；agent I/O 不在事务内（[02 §4.3](../docs/02-architecture.md)）。

## 7. 错误处理

| 场景 | code | HTTP | 依据 |
| --- | --- | --- | --- |
| 会话不存在 | `session_not_found` | 404 | §2 |
| 已关闭 | `session_closed` | 409 | §2 |
| 恢复中/切换 | `session_busy` | 409 | §2 |
| resume/load 失败 | `session_not_resumable` | 409 | §2 |
| 回合超时 | `turn_timeout` | 504 | §2 |
| 审批过期 | `approval_expired` | 410 | §2 |
| 完成被 permission 阻挡 | `approval_pending` | 409 | §8 |
| 进程异常退出 | `agent_crashed` | 502 | §3 |

退避：`crash_backoff` 1s→2s→4s…60s；恢复失败进 `failed` 并发 `session.resume_failed`，绝不静默新建（[FR-S5](../docs/11-prd.md)）。

## 8. 验收判据

- **V1**（FR-S1）：并发对同一会话 Prompt，同一时刻至多一个 `running` turn；进程数与会话数对应。
- **V2**（FR-S3）：状态转换符合 §5；`wait_reason` 在 `waiting` 时可见。
- **V3**（FR-S4）：`idle_ttl` 到期回收进程但保留会话；下次输入触发 resume 成功。
- **V4**（FR-S5/FR-S6）：resume 优先生效；都不可用明确失败；杀进程组无孤儿；节点重启后恢复或明确失败。
- **V5**（FR-T1/FR-T4）：所有机制经同一 `Prompt` 路径；`source` 可区分；cancel 保留队列其余条目并发 `turn.cancelled`。
- **V6**（FR-A1–A3）：`request_permission` 生成 `approval(kind=permission)`；approve-reads 自动批读；超时 deny；回合结束撤销未决；迟到批准无效。
- **V7**（FR-SEN8/SEN9）：`supervision_state` 持久 `held/nudge_count/last_report_sig/completed_at`；重启不重复升级/完成；记录首 token 与整回合计时，超阈值发 `anomaly.detected`。
- **V8**（FR-SEN15）：`source=supervision` 回合经同一 FIFO 注入且不开启新 episode；无 goal 也不编造；不创建 escalation/不通知。
- **V9**（FR-SEN17/SEN18）：完成只经声明；回合失败不完成；permission 未决 → `409 approval_pending`；重复声明只一条事件；新外部输入重置 episode。
- **V10**（FR-MCP1）：`session/new`/`resume` 向 agent 注入 `acp_prod` MCP（stdio + scoped token 绑 env+session）；外部 client 不能覆盖同名 server（`mcp_server_name_conflict`）。
- **V11**（FR-ENV3）：会话只在本环境节点运行；`runtime_node` 带 environment；永不跨环境迁移。
