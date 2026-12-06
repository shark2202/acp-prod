---
type: Contract Delta
title: "事件增量 · Agent Groups"
description: "新增 group.* 事件类型、信封字段、顺序与保留"
tags: [contract, events, agent-groups]
status: draft
sources:
  - id: event-catalog
    resource: ../../../contracts/event-catalog.md
    title: ACP Prod 事件目录
  - id: domain
    resource: ../docs/04-domain-model.md
    title: Agent Groups 领域模型
---

# 事件增量 · Agent Groups

> 实现前需并入 `contracts/event-catalog.md`。事件是**通知面**，不是看板存储；
> 看板消息以 `group_message` 为准。

## 1. 信封

沿用现有信封：

```json
{
  "id": "evt_01J...",
  "seq": 918273,
  "workspace_id": "ws_...",
  "environment_id": "env_...",
  "session_id": "sess_...",
  "turn_id": "turn_...",
  "type": "group.message.posted",
  "occurred_at": "2026-12-05T10:03:00Z",
  "data": {
    "group_id": "grp_...",
    "seq": 17,
    "channel": "main",
    "sender_session_id": "sess_coordinator",
    "mentions": ["sess_parser"]
  },
  "trace_id": "tr_..."
}
```

## 2. 类型清单

### 2.1 组生命周期

| 类型 | 触发 | data |
| --- | --- | --- |
| `group.created` | 创建 | group_id, key, status |
| `group.updated` | 更新 | group_id, fields |
| `group.paused` | 暂停 | group_id, reason, by |
| `group.resumed` | 恢复 | group_id, by |
| `group.completed` | 显式完成 | group_id, by, verifier_session_id, summary? |
| `group.failed` | 失败 | group_id, code, message |

### 2.2 成员

| 类型 | 触发 | data |
| --- | --- | --- |
| `group.member.added` | 加入 | group_id, session_id, role |
| `group.member.removed` | 移除 | group_id, session_id, reason |
| `group.member.role_changed` | 改角色 | group_id, session_id, from, to |
| `group.member.state` | 状态变化 | group_id, session_id, state, reason |

### 2.3 看板与等待

| 类型 | 触发 | data |
| --- | --- | --- |
| `group.message.posted` | 发消息 | group_id, seq, channel, sender_session_id, mentions, body_len |
| `group.wait.woken` | 等待被唤醒 | group_id, session_id, since_seq, cursor |
| `group.wait.timeout` | 等待超时 | group_id, session_id, since_seq |
| `group.board.trimmed` | 保留期清理 | group_id, from_seq, to_seq |

### 2.4 监控与预算

| 类型 | 触发 | data |
| --- | --- | --- |
| `group.stalled` | Monitor 检测停滞 | group_id, reason, members |
| `group.wake.injected` | 兜底 turn 注入 | group_id, session_id, reason, turn_id |
| `group.verify.reported` | Verifier 结论 | group_id, session_id, verdict, issues_count |
| `group.budget.soft_limit` | 软限 | group_id, used, limit |
| `group.budget.exceeded` | 硬限 | group_id, used, limit, action |

## 3. 命名与兼容

- 统一 `group.<domain>.<action>`；
- 新增字段是加法；不改已有语义；
- 消费者忽略未知字段/类型；
- 顺序：同一 group 内按 `seq`；跨组不保证；
- 至少一次投递；消费者按 `id` 去重。

## 4. 保留与回放

- 组事件进入现有 EventLog，保留期沿用 workspace 配置（默认 30 天）；
- 看板消息保留期独立（默认 7 天，可配）；清理发 `group.board.trimmed`；
- 组事件不作为看板回放源；成员读板以 `group_message` 为准；
- outbox/callback 订阅可选择 `group.*` 类型；投递与现有订阅一致。

## 5. 安全

- `group.message.posted` **不携带 body**，只带 `body_len`/摘要；
- 组事件带 `group_id`/`workspace_id`/`environment_id`，跨租户不可见；
- 审计与事件分离：审计记录 actor/action/result；事件记录发生了什么；
- 敏感内容不进入事件；需要内容回放走看板权限。
