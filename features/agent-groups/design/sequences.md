---
type: Sequence Design
title: "关键时序 · Agent Groups"
description: "建组、派活/等待、停滞唤醒、预算、Coordinator 失败与默认隔离"
tags: [design, agent-groups, sequences]
status: draft
---

# 关键时序 · Agent Groups

## 1. 建组与注入

```mermaid
sequenceDiagram
    participant O as Operator/API
    participant G as GroupService
    participant S as Supervisor
    participant A as Coordinator Session
    participant W as Worker Session

    O->>G: POST /v1/groups
    G-->>O: group_id (draft)
    O->>G: POST /members (coordinator)
    G->>S: mark session group/role
    O->>G: POST /members (workers)
    G->>S: mark workers group/role
    O->>G: POST /activate
    G-->>O: active
    S->>A: session/new + acp_group (coordinator tools)
    S->>W: session/new + acp_group (worker tools)
    Note over A,W: 非成员会话不注入 acp_group
```

## 2. 派活、等待与唤醒

```mermaid
sequenceDiagram
    participant C as Coordinator
    participant M as acp_group MCP
    participant B as Board
    participant W as Worker
    participant N as Monitor

    C->>M: post_message(@worker, brief)
    M->>B: append(seq)
    B-->>W: notify waiter (if any)
    W->>M: wait(since_seq, timeout)
    M->>B: wait(register)
    alt 新消息/@
        B-->>M: messages
        M-->>W: {messages, cursor}
    else 超时
        B-->>M: timeout
        M-->>W: {timed_out:true}
    end
    W->>M: post_message(result)
    M->>B: append(seq)
    B-->>C: notify waiter
```

## 3. 停滞与兜底唤醒

```mermaid
sequenceDiagram
    participant N as Monitor
    participant G as GroupService
    participant S as Supervisor
    participant W as Worker
    participant C as Coordinator

    loop every 3 min
        N->>G: inspect group state/board
        alt 全员 waiting/无新消息/未送达 @
            N->>G: dedup check (group, member, reason)
            alt 10 min 内未提醒
                N->>S: inject turn(group_wake)
                S->>W: POST /turns (wake)
                N->>G: emit group.stalled / group.wake.injected
            else 已提醒
                N->>G: skip
            end
        else 有活动
            N->>G: reset stall counters
        end
    end
    alt 连续 3 次无响应 / 15 min 无消息
        N->>G: sleep
    end
```

## 4. 预算

```mermaid
sequenceDiagram
    participant B as Board/Turn
    participant U as Usage
    participant G as GroupBudget
    participant S as Supervisor

    B->>U: usage delta
    U->>G: update group usage
    alt soft limit
        G->>S: pause new turns/spawn
        G->>G: emit group.budget.soft_limit
    else hard limit
        G->>S: stop/kill group
        G->>G: emit group.budget.exceeded
    end
```

## 5. Coordinator 失败

```mermaid
sequenceDiagram
    participant C as Coordinator
    participant S as Supervisor
    participant N as Monitor
    participant O as Operator

    C--xS: session failed/crashed
    S->>N: member state failed
    N->>N: mark group stalled
    N->>O: notify (event/inbox)
    O->>N: inspect board
    alt 重派
        O->>S: assign new coordinator / resume
    else 终止
        O->>S: pause/terminate group
    end
    Note over N,O: v1 不自动选举
```

## 6. 默认隔离

```mermaid
sequenceDiagram
    participant U as User
    participant S as Supervisor
    participant A as Agent Session
    participant M as MCP

    U->>S: create session (no group)
    S->>A: session/new
    S->>M: inject acp_prod only
    Note over A,M: tools/list 无 acp_group_*
    A->>M: 现有 acp_prod 工具
    Note over S: 不写 group 表/不发 group 事件
```

## 7. 看板重启恢复

```mermaid
sequenceDiagram
    participant S as Server
    participant DB as SQLite
    participant W as Waiter
    participant M as Monitor

    S->>DB: load groups/messages/cursors/budgets
    S->>M: reschedule monitor
    W->>S: wait(since_seq)
    S->>DB: read > since_seq
    DB-->>S: messages
    S-->>W: {messages, cursor}
    Note over S,DB: 游标持久化；不重复消费
```
