---
type: Design
title: "详设 · Scheduler / Trigger"
description: "next_run_at 计算、到期抢占、misfire、one-shot、并发策略、回合注入信封与预算"
tags: [design, runtime, scheduler, trigger]
status: stable
---

# 详设 · Scheduler / Trigger

> 实现对接口见 [port-contracts.md §3.4](../architecture/port-contracts.md)。行为依据 [02 §5](../docs/02-architecture.md)、[05 §1](../docs/05-mechanisms.md)、[13](../docs/13-cfg-dfg.md)。表见 [data-schema.md](../architecture/data-schema.md) 的 `trigger`/`trigger_run`。

## 1. 职责与边界

**负责**：为每个启用 Trigger 维护 `next_run_at`；计算 cron/interval/at/delay 的下次时间（统一 UTC）；抢占到期 Trigger；`misfire_policy` 补跑；`one_shot`/`max_runs`/`expires_at` 自动 completed；按 `concurrency` 处理会话忙；构造注入信封并向 TurnQueue 注入 `source=trigger` 回合；自建触发器预算自动停用。

**不负责**：回合执行（归 Supervisor/TurnQueue）；webhook 类型触发（归 WebhookMatcher 匹配后调用同一注入路径）；时区展示（仅展示，计算恒 UTC）。

## 2. 接口契约

[port-contracts.md §3.4](../architecture/port-contracts.md)：

```go
type Scheduler interface {
    Next(ctx context.Context, spec TriggerSchedule, from time.Time) (time.Time, error)
    ClaimDue(ctx context.Context, now time.Time, limit int) ([]TriggerRun, error)
    Complete(ctx context.Context, runID string, res RunResult) error
    Reload(ctx context.Context, triggerID string) error
}
```

## 3. 数据结构

`trigger`：`schedule`(JSON)、`misfire_policy`、`max_runs`/`expires_at`、`next_run_at`/`scheduled_for`/`last_run_at`/`run_count`/`last_error`/`completed`、租约列。`trigger_run`：`trigger_id`、`session_id`、`turn_id`、`scheduled_for`、`catch_up`、`status`、租约列。热路径索引 `idx_trigger_due(next_run_at) WHERE enabled=1 AND completed=0`。

## 4. 关键流程

**next_run_at 计算**（[05 §1.2](../docs/05-mechanisms.md)）：

| Kind | Rule |
| --- | --- |
| `cron` | 5/6/7 字段，croniter 兼容，统一 UTC；`timezone` 仅展示 |
| `interval` | `>0` 秒；首次等待一个完整间隔（不立即） |
| `at` | RFC3339 UTC 到秒；创建/更新须未来；`next_run_at = scheduled_for = at`；启动遇过去值按 misfire（不回滚配置） |
| `delay` | `1s–365d`；apply 时物化 `next_run_at = scheduled_for = now+delay`（截秒）；重启/重复 apply **不重算** |
| `one_shot` | at/delay 隐含 true；显式 false 或 run_all → `422 invalid_schedule` |

**调度循环**：

```
tick(now):
  runs := ClaimDue(now, limit)            // 租约抢占 next_run_at<=now 的 trigger（行锁/租约列）
  for run := range runs:
    if !enabled || run_count>=max_runs || now>expires_at: 停用+completed+event(trigger.deactivated/completed); continue
    会话忙(session target)?:
       queue → 入队等待；skip → record skipped+last_error; replace → cancel 当前 turn 再注入
    next = Next(schedule, scheduled_for)   // 计 UTC 下一次
    misfire: skip → last_run_at=now 不补跑; run_once → 补一次 catch_up=true; run_all → 补 N(默认1,封顶10)
    [durable] run.status='injecting', run.session_id=目标; 幂等键 trigger_run:<run>
    注入 Turn(source=trigger, envelope) → run.turn_id; 事务内 run.status='injected', run_count++, last_run_at=now
    update next_run_at; one_shot → enabled=false, completed=true
    事件(trigger.fired/completed) 在事务 COMMIT 之后发
    Complete(run)
```

**崩溃恢复（A2-3）**：重启后 `RecoverPending` 接管本实例或过期租约的 `claimed`/`injecting` run。对 `status=injecting` 的 run，用 `(session_id, idempotency_key="trigger_run:"+runID)` 查 durable `turn` 表：命中则仅回填 `run.status=injected`+`turn_id`（**链接，不二次注入**），未命中才重新 `drive`。因此崩溃窗口内同一逻辑 run 至多执行一次（不丢失、不重复）。

**注入信封**（[05 §1.5](../docs/05-mechanisms.md)）：

```
[2026-11-30 18:00 UTC]
[TRIGGER: schedule/daily-summary]
Task: {{...按 prompt_template 仅字符串变量替换...}}
{"trigger_id":"trg_..","run_id":"run_..","scheduled_for":"..","catch_up":false}
```

`prompt_template` 只做变量替换（`{{payload.x}}`/`{{run.scheduled_for}}`），不执行表达式/代码（[FR-TR5](../docs/11-prd.md)）；`payload` > 64 KiB 截断 + `payload_truncated=true`，全文入对象存储。

**自建预算**（FR-MCP7）：agent 自建 trigger 由服务端填默认 `max_runs`/`expires_at`；连续自触达上限 → 自动停用并发 `trigger.paused_budget`；`acp_trigger_run` 受每会话自触发速率限制。

## 5. 状态机

Trigger 由 `enabled` + `state` 推导，无独立复杂状态机（[03 §4](../docs/03-domain-model.md)）：

```
active ──执行──▶ active（周期，next_run_at 前移）
active ──one_shot 执行 / max_runs / expires_at──▶ completed（enabled=false）
active ──PATCH enabled=false 或被预算停用──▶ deactivated（enabled=false）
completed 是终态；再执行须新建或 PATCH at/delay 重定时
```

run 状态：`claimed → injected → succeeded | failed | skipped`。

## 6. 并发与事务

- 单 scheduler leader（单机即本进程；规模化用 leader 选举/DB 锁，[02 §11.2](../docs/02-architecture.md)），避免重复调度。
- `ClaimDue` 在 `ResourceStore.Tx` 内以租约列抢占（SQLite `BEGIN IMMEDIATE` / Postgres `SKIP LOCKED`），语义一致。
- 注入 + `run_count++` + `next_run_at` 更新在同一 `BEGIN IMMEDIATE` 事务；**事件在 COMMIT 之后发**（单写者连接下事务内 emit 会自阻塞直到超时）；运行时回合执行异步（调度不等 agent）。
- 崩溃安全：run 先落 `status='injecting'`+目标会话再入队，恢复据此用 durable `turn` 表判断是否已入队（§4 崩溃恢复），保证至多一次。
- **文件配置投影（A2-5/S7）**：`config-reconciler` 把 `triggers.json` 的条目经 `UpsertTrigger` 按 `(workspace, environment, key)` 幂等写入同一 `trigger` 表；未变更的重复 apply 只更新定义、保留 `next_run_at/scheduled_for/last_run_at/run_count/completed/last_error`，仅调度定义变化才重新物化下一次时间。

## 7. 错误处理

| 场景 | code | HTTP | 依据 |
| --- | --- | --- | --- |
| 触发器不存在 | `trigger_not_found` | 404 | §4 |
| 非法 schedule | `invalid_schedule` | 422 | §4 |
| 模板变量非法 | `invalid_prompt_template` | 422 | §4 |
| 达 max_runs/expires | `trigger_limit_reached` | 409 | §4 |
| 已停用 | `trigger_disabled` | 409 | §4 |
| 过滤条件非法 | `webhook_filter_invalid` | 422 | §4 |
| 注入失败(DB) | 退避重试 + `trigger.run_failed` | — | [05 §1.8](../docs/05-mechanisms.md) |

## 8. 验收判据

- **S1**（FR-TR1）：`type=schedule|webhook|manual` 三面可管理；无隐藏创建路径。
- **S2**（FR-TR2）：cron UTC 5/6/7 字段无夏令时歧义；interval>0；at 未来 UTC 到秒；delay 1s–365d 且提交物化；四者互斥；非法 → 422。
- **S3**（FR-TR3）：`concurrency` queue/skip/replace 按策略；错过 run_all 补跑封顶 10（补 at/delay 拒 run_all）。
- **S4**（FR-TR4）：one_shot/at/delay 执行后 completed；delay 重启/重复 apply 不重算；max_runs/expires 到点停用；`next_run_at`/`scheduled_for` 稳定。
- **S5**（FR-TR5）：信封含来源/时间/payload；`source=trigger`；模板仅字符串替换；payload 超限截断+引用。
- **S6**（FR-TR6）：`POST /v1/triggers/{id}/run` 可带一次性 payload；文件面不支持 run。
- **S7**（FR-TR7）：列表与详情返回 `next_run_at/scheduled_for/last_run_at/run_count/last_error/completed` 六字段，文件/API/DB 三面逐字段一致；文件定义经 `UpsertTrigger` 投影到同一行，重复 apply 幂等且不重置运行时状态。
- **S8**（FR-MCP7）：自建触发器达预算自动停用并发 `trigger.paused_budget`；无限自转被阻断。
