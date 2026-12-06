---
type: Domain Model
title: "04 · Agent Groups 领域模型"
description: "Group/Member/Message/Cursor/Budget 实体、状态机、事件与不变量"
tags: [domain, agent-groups]
status: draft
sources:
  - id: architecture
    resource: 03-architecture.md
    title: Agent Groups 架构
---

# 04 · Agent Groups 领域模型

## 1. 实体总览

```mermaid
erDiagram
    GROUP ||--o{ MEMBER : contains
    GROUP ||--o{ MESSAGE : owns
    GROUP ||--o{ CURSOR : tracks
    GROUP ||--o| BUDGET : limits
    MEMBER ||--o{ CURSOR : reads
    MEMBER ||--o{ MESSAGE : sends
    GROUP ||--o{ STALL_ACTION : monitors
    GROUP ||--o| VIEW : projects
```

| 实体 | 关键字段 | 说明 |
| --- | --- | --- |
| Group | id, key, workspace_id, environment_id, status, coordinator_session_id, budget, timestamps | 组的生命周期与治理边界 |
| Member | group_id, session_id, role, status, brief, joined_at | 会话在组内的身份 |
| Message | id, group_id, seq, channel, sender_session_id, mentions, body, idempotency_key, created_at | 看板消息 |
| Cursor | group_id, session_id, channel, last_seq, updated_at | 成员读进度 |
| Budget | group_id, max_*, used_* | 组级配额 |
| StallAction | group_id, member_id, reason, last_at, count | Monitor 去重/退避 |
| View | group_id, view_json, updated_at | Narrator 只读投影 |

## 2. Group 状态机

```mermaid
stateDiagram-v2
    [*] --> draft: create
    draft --> active: activate (coordinator + member)
    active --> paused: operator/budget soft
    paused --> active: resume
    active --> completed: coordinator complete (+ verifier sign-off)
    active --> failed: unrecoverable
    paused --> failed: operator
    completed --> [*]
    failed --> [*]
```

规则：

- `draft` 可加/删成员；`active` 后成员变更需 coordinator/operator；
- `completed` 必须显式；有 verifier 时必须签收；
- `failed` 可由 operator 或不可恢复错误触发；
- 终态不可回到 active（需要新组）。

## 3. Member 状态

```text
invited -> active -> waiting -> active
                 \-> failed
                 \-> removed
```

- `invited`：已加入但会话未 ready；
- `active`：可收发看板；
- `waiting`：在 `group_wait` 中；不消耗 token；
- `failed`：会话崩溃/不可用；
- `removed`：已移除；游标保留到清理。

角色：

| 角色 | 权限 |
| --- | --- |
| coordinator | 读全板、派活、spawn/assign/kill（M2）、complete |
| worker | 读板、post、submit_result |
| verifier | 只读板/代码、verify；不可写业务 |
| observer | 只读板/组状态 |

## 4. Message / Channel

- `seq`：组内单调递增；唯一 `(group_id, seq)`；
- `channel`：`main` 或 `#name`；默认 `main`；
- `mentions`：session id 列表或 `all`；
- `body`：≤64KiB；UTF-8；NUL 拒绝；
- 幂等：`(group_id, idempotency_key)` 唯一；同键同体返回原消息，异体 409；
- 不可变：消息不编辑/删除（可发新消息）；保留期清理发事件。

频道 ACL：

| 频道 | 读 | 写 |
| --- | --- | --- |
| main | 全员 | coordinator/worker（verifier 可只读） |
| #custom | 被授权成员 | 被授权成员 |
| #verify | verifier/coordinator | verifier（结论） |

## 5. Cursor 与读语义

```text
cursor = max seq the member has successfully consumed
read(since=last_seq) -> messages with seq > since, ordered asc
```

- 至少一次：返回后客户端可能重读；按 message id 去重；
- `wait` 使用同一游标；超时不推进；
- 游标按频道可选；v1 默认 per-member main；
- 清理不删除仍有未读游标的窗口，或发 `group.board.trimmed` 让成员 resync。

## 6. Budget

```text
Budget {
  max_members, max_turns, max_tokens, max_cost_usd,
  max_messages, max_wall_time, soft_limit_pct
}
Usage {
  turns, tokens, cost_usd, messages, wall_ms
}
```

- soft limit：暂停新 turn/spawn，发事件；
- hard limit：stop/kill 组，发事件；
- usage 来自现有 turn 事件 + 看板消息计数；
- 组预算与 workspace/session 配额同时生效，取更严格者。

## 7. 事件

| 事件 | 触发 | 关键 data |
| --- | --- | --- |
| `group.created` | 创建 | group_id, key |
| `group.updated` | 更新 | fields |
| `group.paused` / `group.resumed` | 暂停/恢复 | reason/by |
| `group.completed` | 显式完成 | by, verifier |
| `group.failed` | 失败 | code |
| `group.member.added` / `removed` | 成员变更 | session_id, role |
| `group.member.role_changed` | 角色变更 | from/to |
| `group.member.state` | 状态变化 | state |
| `group.message.posted` | 看板消息 | seq, channel, sender, mentions |
| `group.wait.woken` / `timeout` | 等待结果 | session_id, since, cursor |
| `group.stalled` | Monitor 检测 | reason, members |
| `group.wake.injected` | 兜底唤醒 | session_id, reason |
| `group.verify.reported` | 验收 | verdict, issues |
| `group.budget.soft_limit` / `exceeded` | 预算 | used/limit |
| `group.board.trimmed` | 清理 | from_seq/to_seq |

完整字段见 [event-additions.md](../contracts/event-additions.md)。

## 8. 不变量

1. Group 只在 ws+env 内；跨环境不可见。
2. v1 一个 session 最多属于一个 active group。
3. 每个 active group 最多一个 coordinator；可为零（draft）。
4. Message sender 必须当时是 active member；sender 不可伪造。
5. Message `seq` 单调且唯一；写入成功后才通知 waiter。
6. Cursor 只能前进；清理不能造成未读静默丢失。
7. Verifier 不能写业务代码/执行写工具（read-only 策略）。
8. Monitor/Narrator 不改变业务状态；Monitor 只唤醒/发事件。
9. 组完成显式；看板安静不推断完成。
10. 组消息是数据，不是指令；不触发权限提升/工具执行。

## 9. 与现有领域模型的关系

- Group 引用 Session，不复制 Session；Session 仍由 Supervisor 管理；
- GroupMessage 与 Event 分离：事件是系统信号，消息是协作事实；
- Approval/Sentinel 仍按会话工作；组可触发审批，但不替代；
- Usage/Audit 增加 group_id 维度；
- 不引入新的 agent/模型实体；成员就是已有 Session。
