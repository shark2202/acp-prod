---
type: API Contract
title: "05 · Agent Groups 接口契约"
description: "REST 端点、MCP 工具、事件、scope、幂等与错误"
tags: [api, mcp, agent-groups]
status: draft
sources:
  - id: api-additions
    resource: ../contracts/api-additions.md
    title: REST API 增量
  - id: mcp-tools
    resource: ../contracts/mcp-tools.md
    title: MCP 工具目录
  - id: event-additions
    resource: ../contracts/event-additions.md
    title: 事件增量
  - id: error-catalog
    resource: ../../../contracts/error-catalog.md
    title: ACP Prod 错误目录
---

# 05 · Agent Groups 接口契约

> 组是 `/v1` 的一等资源；MCP 是它的工具面；事件是它的通知面。三者共用同一
> GroupService、同一审计、同一幂等语义。完整字段见
> [api-additions.md](../contracts/api-additions.md)、[mcp-tools.md](../contracts/mcp-tools.md)。

## 1. 通用约定

| 项 | 约定 |
| --- | --- |
| 认证 | Bearer API key / session token；MCP 用会话级 token |
| scope | `groups:read` / `groups:write` / `groups:operate` |
| 幂等 | 写请求支持 `Idempotency-Key`；同键同体返回原资源 |
| 分页 | `limit`（默认 20，最大 100）+ `after_seq`/`next_cursor` |
| 错误 | RFC 9457 problem+json；新增组错误码 |
| 时间 | RFC 3339 UTC |
| 默认关闭 | 非组会话不出现 group 端点/工具；组资源不影响普通会话 |

## 2. REST 端点

### 2.1 Group

| 方法 | 路径 | 作用 | scope |
| --- | --- | --- | --- |
| POST | `/v1/groups` | 创建组（draft/active） | `groups:write` |
| GET | `/v1/groups` | 列出组（status/key） | `groups:read` |
| GET | `/v1/groups/{group_id}` | 组详情/成员/预算 | `groups:read` |
| PATCH | `/v1/groups/{group_id}` | 更新 key/budget/status | `groups:write` |
| DELETE | `/v1/groups/{group_id}` | 终止并清理（软删） | `groups:operate` |
| POST | `/v1/groups/{group_id}/activate` | draft → active | `groups:write` |
| POST | `/v1/groups/{group_id}/pause` | active → paused | `groups:operate` |
| POST | `/v1/groups/{group_id}/resume` | paused → active | `groups:operate` |
| POST | `/v1/groups/{group_id}/complete` | 显式完成（coordinator/verifier） | `groups:operate` |

### 2.2 Members

| 方法 | 路径 | 作用 | scope |
| --- | --- | --- | --- |
| POST | `/v1/groups/{group_id}/members` | 加入成员（session_id, role, brief） | `groups:write` |
| GET | `/v1/groups/{group_id}/members` | 成员列表 | `groups:read` |
| PATCH | `/v1/groups/{group_id}/members/{session_id}` | 改角色/brief | `groups:write` |
| DELETE | `/v1/groups/{group_id}/members/{session_id}` | 移除成员 | `groups:operate` |

### 2.3 Board / Wait

| 方法 | 路径 | 作用 | scope |
| --- | --- | --- | --- |
| POST | `/v1/groups/{group_id}/messages` | 发看板消息 | `groups:write` |
| GET | `/v1/groups/{group_id}/messages` | 增量读（`after_seq`, channel, mentions） | `groups:read` |
| POST | `/v1/groups/{group_id}/wait` | 有界长轮询（timeout_ms） | `groups:read` |
| GET | `/v1/groups/{group_id}/view` | Narrator 只读投影 | `groups:read` |

### 2.4 关键请求/响应

创建组：

```json
POST /v1/groups
{
  "key": "refactor-parser",
  "name": "Parser refactor",
  "budget": {
    "max_members": 8,
    "max_turns": 200,
    "max_tokens": 2000000,
    "max_cost_usd": 20,
    "max_messages": 2000,
    "max_wall_time_seconds": 7200
  }
}
```

```json
201 Created
{
  "id": "grp_01J...",
  "key": "refactor-parser",
  "status": "draft",
  "workspace_id": "ws_...",
  "environment_id": "env_...",
  "coordinator_session_id": null,
  "created_at": "2026-12-05T10:00:00Z"
}
```

发消息：

```json
POST /v1/groups/{group_id}/messages
Idempotency-Key: uuid
{
  "channel": "main",
  "mentions": ["sess_parser", "sess_tests"],
  "body": "请分别处理 parser 与 tests；完成后在看板提交 diff 摘要。",
  "idempotency_key": "msg-1"
}
```

```json
201 Created
{
  "id": "gmsg_01J...",
  "group_id": "grp_01J...",
  "seq": 17,
  "channel": "main",
  "sender_session_id": "sess_coordinator",
  "mentions": ["sess_parser", "sess_tests"],
  "created_at": "2026-12-05T10:01:00Z"
}
```

增量读：

```json
GET /v1/groups/{group_id}/messages?after_seq=17&channel=main&limit=50
{
  "data": [
    {"id": "gmsg_...", "seq": 18, "channel": "main", "sender_session_id": "sess_parser", "body": "..."}
  ],
  "next_cursor": 18,
  "has_more": false
}
```

等待：

```json
POST /v1/groups/{group_id}/wait
{
  "session_id": "sess_parser",
  "since_seq": 18,
  "timeout_ms": 30000,
  "channel": "main",
  "mentions_only": true
}
```

```json
200 OK
{
  "messages": [],
  "cursor": 18,
  "timed_out": true,
  "group_status": "active"
}
```

## 3. MCP 工具

`acp_group` MCP server 仅注入组内成员。工具目录：

| 工具 | 角色 | scope | 风险 | 说明 |
| --- | --- | --- | --- | --- |
| `acp_group_status` | 全员 | `mcp:self` | read | 组/成员/预算/状态 |
| `acp_group_brief` | 全员 | `mcp:self` | read | 读 Brief/职责/可改/禁改/完成条件 |
| `acp_group_post_message` | coordinator/worker | `mcp:self` | low | 发看板消息 |
| `acp_group_read_board` | 全员 | `mcp:self` | read | 增量读 |
| `acp_group_wait` | 全员 | `mcp:self` | read | 有界长轮询 |
| `acp_group_submit_result` | worker | `mcp:self` | low | 提交 diff/报告/完成声明 |
| `acp_group_verify` | verifier | `mcp:self` | low | 只读验收结论 |
| `acp_group_spawn_member` | coordinator | `mcp:operator` | high | 创建成员（审批） |
| `acp_group_assign` | coordinator | `mcp:operator` | medium | 改角色/Brief |
| `acp_group_kill_member` | coordinator | `mcp:operator` | high | 移除成员（审批） |
| `acp_group_complete` | coordinator | `mcp:self` | low | 声明组完成 |

规则：

- 工具调用由会话 token 识别 sender；
- 服务端校验 membership/role/group status；
- 写工具必须带 `idempotency_key`；
- 高风险工具进入 Approval（`kind=destructive_action`），agent 不能自批；
- 默认 `acp_prod` 工具列表不变；非成员看不到 `acp_group`。

## 4. 事件

| 事件 | 关键 data |
| --- | --- |
| `group.created` | group_id, key, status |
| `group.updated` | fields |
| `group.paused` / `group.resumed` | reason, by |
| `group.completed` | by, verifier_session_id |
| `group.failed` | code |
| `group.member.added` / `removed` | session_id, role |
| `group.member.role_changed` | from, to |
| `group.member.state` | state, reason |
| `group.message.posted` | seq, channel, sender_session_id, mentions |
| `group.wait.woken` / `timeout` | session_id, since_seq, cursor |
| `group.stalled` | reason, members |
| `group.wake.injected` | session_id, reason |
| `group.verify.reported` | verdict, issues |
| `group.budget.soft_limit` / `exceeded` | used, limit |
| `group.board.trimmed` | from_seq, to_seq |

完整字段见 [event-additions.md](../contracts/event-additions.md)。

## 5. 错误码（增量）

| code | HTTP | 含义 |
| --- | --- | --- |
| `group_not_found` | 404 | 组不存在/无权 |
| `group_conflict` | 409 | key 重复/状态冲突 |
| `group_member_conflict` | 409 | session 已在其他组/重复加入 |
| `group_full` | 422 | 成员数超限 |
| `group_not_active` | 409 | 组未激活/已终止 |
| `group_message_too_large` | 413 | 消息 >64KiB |
| `group_rate_limited` | 429 | 消息/等待超限 |
| `group_budget_exceeded` | 429 | 组预算耗尽 |
| `group_member_capability_missing` | 422 | agent 不支持 MCP/长工具 |
| `group_verifier_required` | 409 | 有 verifier 但未签收 |
| `group_scope_denied` | 403 | 角色/scope 不允许 |

错误进入现有 problem+json 与 `contracts/error-catalog.md`（实现前登记）。

## 6. Scope 与角色矩阵

| 动作 | REST scope | MCP 角色 |
| --- | --- | --- |
| 读组/成员/看板 | `groups:read` | observer/worker/coordinator/verifier |
| 发消息/提交结果 | `groups:write` | coordinator/worker |
| 加/改成员 | `groups:write` | coordinator（M2） |
| spawn/kill/pause/complete | `groups:operate` | coordinator（高风险审批） |
| 读 view | `groups:read` | observer |

MCP token 仍由现有 `mcp:self` 签发；组角色是组内授权，不新增 token 类型。

## 7. 兼容与默认行为

- 未编组会话：无 `/v1/groups` 关系、无 `acp_group` 注入、无组事件；
- 已有 `acp_prod` 工具、审批、监督、审计、配额完全不变；
- 组 API 404/403 不泄漏跨租户存在性；
- `mcp:self` 不能通过组工具管理其他组或审批自己的高风险动作。
