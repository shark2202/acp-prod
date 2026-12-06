---
type: Architecture
title: "03 · Agent Groups 架构"
description: "MCP 注入、共享看板、等待/唤醒、Monitor/Narrator、预算与失败恢复"
tags: [architecture, agent-groups, mcp]
status: draft
sources:
  - id: requirements
    resource: 02-requirements.md
    title: Agent Groups 需求
  - id: acp-access
    resource: ../../../docs/12-access-plane.md
    title: ACP Prod 接入平面
  - id: acp-arch
    resource: ../../../docs/02-architecture.md
    title: ACP Prod 总体架构
---

# 03 · Agent Groups 架构

## 1. 目标与约束

**目标**：在 ACP Prod 上增加一个可选的组治理平面，使若干 ACP 会话能通过
运行时共享看板协作；默认会话完全不变。

**硬约束**：

1. 不自研 agent 推理/规划/执行内核；
2. 不提供 agent↔agent P2P；所有组消息经运行时；
3. 组默认关闭；只有成员获得 `acp_group` MCP 工具；
4. 运行时仍禁用 `fs/*` / `terminal/*`；工作树管理外部化；
5. Monitor/Narrator 确定性实现，不调 LLM；
6. 组状态/看板/游标/预算持久化，重启可恢复；
7. 组消息是不可信数据；权限/隔离/审计与现有 `/v1` 一致。

## 2. 系统上下文

```mermaid
flowchart LR
    C["Coordinator ACP Session<br/>(agent 自己规划)"]
    W1["Worker ACP Session"]
    W2["Worker ACP Session"]
    V["Verifier ACP Session<br/>(read-only)"]
    MCP["acp_group MCP Server<br/>(stdio, per member)"]
    API["/v1/groups REST"]
    GS["Group Service<br/>membership · board · wait"]
    MON["Group Monitor<br/>(deterministic)"]
    NAR["Narrator Projection<br/>(read-only)"]
    DB[("SQLite<br/>group/member/message/cursor/budget")]
    EV["EventLog / Audit / Usage"]

    C <-->|MCP tools| MCP
    W1 <-->|MCP tools| MCP
    W2 <-->|MCP tools| MCP
    V <-->|MCP tools| MCP
    MCP --> GS
    API --> GS
    GS --> DB
    GS --> EV
    MON --> GS
    MON -->|fallback turn| W1
    NAR --> GS
    C -.->|"普通 turn/events"| EV
```

- **MCP 是工具面**：agent 调用 `post/read/wait`；运行时执行。
- **Monitor 是兜底唤醒**：当 wait 不可用/超时/停滞时，通过既有 turn 注入唤醒。
- **Coordinator 是角色**：它仍是普通 ACP 会话；不做运行时内规划。
- **Narrator 是投影**：只读 DB/board，不写看板。

## 3. 分层与模块

```text
接入层
  ├── /v1/groups REST（operator/observer）
  ├── acp_group MCP server（成员会话）
  └── 事件/审计/usage 投影

组服务层
  ├── GroupService：CRUD、成员、角色、状态机、完成
  ├── BoardService：post/read、seq、频道、游标、幂等、限流
  ├── WaitService：长轮询、唤醒、超时、取消
  ├── GroupMonitor：停滞检测、去重、退避、休眠
  ├── GroupBudget：预算、软/硬限、pause/kill
  └── Narrator：只读 view 投影

运行时集成
  ├── MCP 注入：session/new 时按 membership 注入 acp_group
  ├── turn 注入：Monitor 兜底唤醒
  ├── 事件/审计/usage：复用现有总线
  └── 会话/角色校验：session scope、agent capability

存储层
  ├── agent_group
  ├── group_member
  ├── group_message
  ├── group_cursor
  ├── group_budget_usage
  └── group_stall_action（Monitor 去重）
```

依赖规则：

- `mcp`/`api` 只调用 `GroupService`/`BoardService`，不直接写表；
- `GroupMonitor` 只调用 Group/Board/Budget + turn 注入端口；
- `Narrator` 只读；
- 运行时 supervisor 不知道组细节，只参与 MCP 注入与 turn 注入；
- 不新增 fs/terminal 执行路径。

## 4. MCP 注入

### 4.1 默认会话

- `session/new` 只注入现有 `acp_prod` MCP server；
- 工具列表与当前完全一致；
- 无组事件、无 group 表读写（除 membership 查询）。

### 4.2 组内会话

- 创建/加入组时，成员会话被标记 `group_id`；
- `session/new`/`resume`/`load` 时，supervisor 额外注入 `acp_group` MCP server：
  - 同一会话 token；
  - env/参数：`ACP_PROD_GROUP_ID`、`ACP_PROD_GROUP_ROLE`（只读提示，服务端仍校验）；
  - 工具目录：M1 5 个；M2 增加 coordinator/verifier 工具；
- 服务端每次工具调用校验：
  `token.session_id` ∈ `group_member`、group 状态 active、role 允许该工具；
- 非成员即使拿到工具名也返回 404/403。

### 4.3 能力门控

- 加成员前检查 agent 声明 MCP 能力；不支持 MCP 的 agent 不能入组（422）；
- 不支持长工具调用的 agent 仍可入组，但 `wait` 可能退化为短轮询；
  Monitor 兜底 turn 注入保证唤醒；
- 注入失败 fail closed：不启动/不加入组，明确错误。

## 5. 共享看板

### 5.1 消息模型

```text
group_message(
  id, group_id, seq, channel,
  sender_session_id, mentions_json, body,
  idempotency_key, created_at
)
```

- `seq`：组内单调递增，由单写者（DB 事务）分配；
- `channel`：`main` 或 `#name`（≤32 字符，≤32 个/组）；
- `mentions`：成员 session id 或 `all`；
- `body`：≤64KiB，UTF-8；不允许 NUL；服务端不解释为指令；
- `idempotency_key`：同组同键同体返回原消息；异体 409。

### 5.2 读与游标

```text
group_cursor(group_id, session_id, channel, last_seq, updated_at)
```

- `read(since_seq, channel?, limit)` 返回 `seq > since_seq` 的消息；
- 成员可维护独立游标；`wait` 使用同一游标；
- 返回顺序严格按 `seq`；同一 `id` 可去重；
- 清理/保留期不删除仍有未读游标的窗口（或发 `group.board.trimmed` 事件）。

### 5.3 频道与 @

- `main` 全员可见；
- 自定义频道按成员/角色 ACL；
- `@session` 唤醒单个成员；`@all` 仅 coordinator/operator，且限流；
- 拦截 `@#main` 风暴；@ 不存在的成员返回校验错误；
- @ 只产生唤醒提示，不自动注入 turn（除非 Monitor 兜底）。

## 6. 等待与唤醒

### 6.1 `group_wait`

```text
wait(since_seq, timeout_ms, channel?, mentions_only?) -> {
  messages: [...],  // 新消息，可为空
  cursor: seq,
  timed_out: bool,
  group_status: ...
}
```

- 服务端在进程内注册 waiter：`(group_id, session_id, since_seq, filters)`；
- post/mention/role change/group close 触发 notify；
- `timeout_ms` 由调用方设置，服务端上限（例如 30s，且 < turn timeout）；
- 等待不消耗模型 token；
- 调用方取消/断线时清理 waiter；
- 组关闭/成员移除返回终态，不悬挂。

### 6.2 兜底唤醒

- Monitor 检测到：
  - 全员 waiting/stopped 且无新消息；
  - 有未送达的 @；
  - 成员互相等待；
  - coordinator 未派下一步；
- 选择目标成员，调用既有 `POST /v1/sessions/{id}/turns` 注入一条
  `group_wake` 提示（来源 `supervision` 或新 `group` source）；
- 注入受幂等键、速率、预算限制；同 (group, member, reason) 10 分钟内只一次；
- 注入产生 `group.wake.injected` 事件与审计。

### 6.3 为什么不是 P2P/推送

- ACP 无 agent 间寻址；MCP 是工具调用，不是订阅；
- 星型看板使顺序、权限、审计、预算集中；
- `wait` 是拉取；Monitor 是兜底；两者组合覆盖不同 harness 能力。

## 7. Coordinator / Verifier / Monitor / Narrator

### 7.1 Coordinator

- 组内唯一角色；由 operator 指定；
- 工具集包含 worker 工具 + `spawn/assign/kill/complete`（M2）；
- 仍由该会话的 agent 决策；运行时只校验权限/预算/状态；
- Coordinator 崩溃：Monitor 标记 stalled，通知 operator；v1 **不自动选举**。

### 7.2 Verifier

- 独立会话；`read-only` 策略（G-GRP-03）或工具级拒绝写/执行；
- 读 diff/文件/看板，跑测试（由 agent 自己的工具）；
- `group_verify` 写验收结论（不是业务代码）；
- 可指定不同 agent/model（由 agent 能力决定）。

### 7.3 Monitor

- 确定性 ticker（默认 3 分钟；可配）；
- 规则：全员 waiting/stopped、无新消息、未送达 mention、互相等待、无下一步；
- 去重：同一 (group, member, reason) 10 分钟一次；
- 休眠：连续 3 次告警无响应，或 15 分钟无消息；组恢复活动时重置；
- 不调用 LLM；不修改业务代码；只发唤醒/事件。

### 7.4 Narrator

- 只读投影：组状态、成员状态、阶段、并行 workstream、待决问题；
- 写入 `group_view` 投影/缓存（≤64KiB），供 API/WebUI 读取；
- 不写看板、不调模型、不改变组状态。

## 8. 预算与配额

```text
group_budget {
  max_members, max_turns, max_tokens, max_cost_usd,
  max_messages, max_wall_time, soft_limit_pct
}
group_budget_usage { group_id, turns, tokens, cost_usd, messages, wall_ms }
```

- usage 来自现有 turn.completed/usage 事件；按 `group_id` 归因（成员会话）；
- 软限：pause 新 turn/spawn，发 `group.budget.soft_limit`；
- 硬限：kill/stop 组，发 `group.budget.exceeded`；
- 预算不替代 workspace/session 配额；两者同时生效；
- 用量在审计/usage 中可按组查询。

## 9. 存储与一致性

| 表 | 关键列 | 说明 |
| --- | --- | --- |
| `agent_group` | id, key, ws, env, status, coordinator_session_id, budget_json, timestamps | 组 |
| `group_member` | group_id, session_id, role, status, brief_json, joined_at | 成员/角色 |
| `group_message` | id, group_id, seq, channel, sender_session_id, mentions, body, idem, created_at | 看板 |
| `group_cursor` | group_id, session_id, channel, last_seq | 游标 |
| `group_budget_usage` | group_id, turns, tokens, cost, messages, wall_ms | 用量 |
| `group_stall_action` | group_id, member_id, reason, last_at, count | Monitor 去重 |

一致性：

- `seq` 由单写者事务分配；唯一约束 `(group_id, seq)`；
- post 幂等唯一约束 `(group_id, idempotency_key)`；
- 成员唯一 `(group_id, session_id)`；v1 全局一个 session 一个 active group；
- 写完消息后发事件/通知 waiter；DB 提交成功才通知；
- 组成员/角色变更与 MCP 注入通过 supervisor 的会话生命周期收敛。

## 10. 失败与背压

| 场景 | 行为 |
| --- | --- |
| 看板 DB 不可用 | 组操作 503；现有会话/回合不受影响；恢复后游标继续 |
| waiter 过多 | 每组成员/组上限；超限 429；Monitor 兜底 |
| 慢消费者 | 成员读是拉取，不会阻塞写；消息保留期/上限 |
| Coordinator 崩溃 | 组 stalled；通知 operator；不自动选举 |
| 成员崩溃 | 成员状态 failed；组事件；可重派/移除 |
| 看板消息风暴 | 速率/大小/@all/预算限制；超限 pause |
| 组关闭 | wait 返回终态；MCP 工具 410/409；清理 waiter |
| 重启 | group/message/cursor/budget 从 DB 恢复；Monitor 重新调度 |

## 11. 与现有系统集成

- **MCP**：`cmd/acp-mcp` 增加 group tools；工具生成仍以 OpenAPI/契约源为准；
- **Supervisor**：知道 `group_id`/role，用于注入 `acp_group`；不执行组逻辑；
- **EventLog**：发布组事件；不作为看板存储；
- **Audit/Usage**：surface=mcp/api；group_id 归因；
- **Quota/RateLimit**：workspace/session 现有层 + 组层；
- **WebUI/CLI**：后续消费 `/v1/groups` 与组事件；M1 不要求 UI。

## 12. 备选方案与取舍

| 方案 | 优点 | 缺点 | 结论 |
| --- | --- | --- | --- |
| 运行时 Group/Board + MCP | 跨厂商、治理集中、默认独立 | 新增资源/唤醒/MCP 工具 | **采用** |
| agent↔agent P2P | 低延迟 | ACP 不支持；权限/审计/顺序难 | 拒绝 |
| 外部 orchestrator 完全自理 | 不改运行时 | 无统一治理/看板/预算/审计 | 可共存，不作为内置方案 |
| 原生 harness swarm | 深度集成/工作树/模型交接 | 绑定厂商；违反不自研内核 | 拒绝 |
| 纯 MCP 无运行时看板 | 简单 | 无持久/顺序/游标/隔离/预算 | 不足 |
| LLM Monitor | 灵活 | 成本/不确定/循环 | 拒绝（确定性优先） |

## 13. 关键不变量

1. 非组会话的 MCP 工具、回合、事件、审计与改造前一致。
2. 组消息 sender 由 token/session 决定，不能伪造。
3. 组内 `seq` 单调；成员游标读取不丢不重。
4. `wait` 不产生模型 token；超时/取消/关闭都有终态。
5. Monitor 的唤醒有幂等/去重/退避/休眠。
6. 组预算超限能 pause/kill；用量可归因。
7. Coordinator 是角色；运行时不做规划。
8. 工作树/fs/terminal 不在运行时。
