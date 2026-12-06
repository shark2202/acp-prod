---
type: Contract Delta
title: "API 增量 · Agent Groups"
description: "新增 /v1/groups REST 端点、请求响应、scope 与错误码"
tags: [contract, api, agent-groups]
status: draft
sources:
  - id: interface
    resource: ../docs/05-interface-contract.md
    title: Agent Groups 接口契约
---

# API 增量 · Agent Groups

> 这是对 ACP Prod `/v1` 的**增量契约**。实现前需并入
> `contracts/openapi.yaml`、`contracts/error-catalog.md` 与路由。

## 1. 端点

| 方法 | 路径 | 作用 | scope |
| --- | --- | --- | --- |
| POST | `/v1/groups` | 创建组 | `groups:write` |
| GET | `/v1/groups` | 列出组 | `groups:read` |
| GET | `/v1/groups/{group_id}` | 组详情 | `groups:read` |
| PATCH | `/v1/groups/{group_id}` | 更新 key/budget/status | `groups:write` |
| DELETE | `/v1/groups/{group_id}` | 终止/软删 | `groups:operate` |
| POST | `/v1/groups/{group_id}/activate` | 激活 | `groups:write` |
| POST | `/v1/groups/{group_id}/pause` | 暂停 | `groups:operate` |
| POST | `/v1/groups/{group_id}/resume` | 恢复 | `groups:operate` |
| POST | `/v1/groups/{group_id}/complete` | 显式完成 | `groups:operate` |
| POST | `/v1/groups/{group_id}/members` | 加成员 | `groups:write` |
| GET | `/v1/groups/{group_id}/members` | 成员列表 | `groups:read` |
| PATCH | `/v1/groups/{group_id}/members/{session_id}` | 改角色/Brief | `groups:write` |
| DELETE | `/v1/groups/{group_id}/members/{session_id}` | 移除成员 | `groups:operate` |
| POST | `/v1/groups/{group_id}/messages` | 发看板消息 | `groups:write` |
| GET | `/v1/groups/{group_id}/messages` | 增量读 | `groups:read` |
| POST | `/v1/groups/{group_id}/wait` | 长轮询 | `groups:read` |
| GET | `/v1/groups/{group_id}/view` | 只读投影 | `groups:read` |

## 2. Schema

```ts
type Group = {
  id: string;                 // grp_...
  key: string;
  name?: string;
  workspace_id: string;
  environment_id: string;
  status: "draft" | "active" | "paused" | "completed" | "failed";
  coordinator_session_id?: string;
  budget: GroupBudget;
  usage: GroupUsage;
  created_at: string;
  updated_at: string;
};

type GroupMember = {
  group_id: string;
  session_id: string;
  role: "coordinator" | "worker" | "verifier" | "observer";
  status: "invited" | "active" | "waiting" | "failed" | "removed";
  brief?: {
    owns?: string[];          // 可改目录
    forbidden?: string[];     // 禁改目录
    done_when?: string[];     // 完成条件
    workspace_policy?: "inherit" | "share" | "branch";
  };
  joined_at: string;
};

type BoardMessage = {
  id: string;                 // gmsg_...
  group_id: string;
  seq: number;
  channel: string;            // main | #name
  sender_session_id: string;
  mentions: string[];         // session ids | ["all"]
  body: string;
  created_at: string;
};

type GroupBudget = {
  max_members: number;
  max_turns: number;
  max_tokens: number;
  max_cost_usd: number;
  max_messages: number;
  max_wall_time_seconds: number;
  soft_limit_pct: number;     // 0-100
};

type GroupUsage = {
  members: number;
  turns: number;
  tokens: number;
  cost_usd: number;
  messages: number;
  wall_seconds: number;
};
```

## 3. 请求/响应示例

创建：

```json
POST /v1/groups
{
  "key": "parser-refactor",
  "name": "Parser refactor",
  "budget": {"max_members": 8, "max_turns": 200, "max_tokens": 2000000,
             "max_cost_usd": 20, "max_messages": 2000,
             "max_wall_time_seconds": 7200, "soft_limit_pct": 80}
}
```

```json
201 Created
{"id": "grp_01J...", "key": "parser-refactor", "status": "draft",
 "workspace_id": "ws_...", "environment_id": "env_...",
 "budget": {"max_members": 8, "...": "..."},
 "usage": {"members": 0, "turns": 0, "tokens": 0, "cost_usd": 0,
           "messages": 0, "wall_seconds": 0}}
```

加成员：

```json
POST /v1/groups/{group_id}/members
{
  "session_id": "sess_parser",
  "role": "worker",
  "brief": {"owns": ["internal/parser"], "forbidden": ["internal/api"],
            "done_when": ["go test ./internal/parser"], "workspace_policy": "share"}
}
```

```json
201 Created
{"group_id": "grp_01J...", "session_id": "sess_parser", "role": "worker",
 "status": "active", "joined_at": "2026-12-05T10:02:00Z"}
```

发消息：

```json
POST /v1/groups/{group_id}/messages
Idempotency-Key: 6f1...
{
  "channel": "main",
  "mentions": ["sess_parser", "sess_tests"],
  "body": "请分别处理 parser 与 tests；完成后提交 diff 摘要。"
}
```

```json
201 Created
{"id": "gmsg_01J...", "seq": 17, "channel": "main",
 "sender_session_id": "sess_coordinator",
 "mentions": ["sess_parser", "sess_tests"],
 "created_at": "2026-12-05T10:03:00Z"}
```

读：

```json
GET /v1/groups/{group_id}/messages?after_seq=17&channel=main&limit=50
{
  "data": [{"id": "gmsg_...", "seq": 18, "channel": "main",
            "sender_session_id": "sess_parser", "body": "..."}],
  "next_cursor": 18,
  "has_more": false
}
```

等待：

```json
POST /v1/groups/{group_id}/wait
{"session_id": "sess_parser", "since_seq": 18, "timeout_ms": 30000,
 "channel": "main", "mentions_only": true}
```

```json
200 OK
{"messages": [], "cursor": 18, "timed_out": true, "group_status": "active"}
```

## 4. 幂等与分页

- 写请求支持 `Idempotency-Key`；同键同体返回原资源/消息；
- 同键异体 409 `idempotency_conflict`；
- `messages` 用 `after_seq` + `limit`；`groups`/`members` 用 `limit` + `after`；
- 消息按 `seq` 升序；组/成员按创建时间倒序。

## 5. 错误码

| code | HTTP | 含义 |
| --- | --- | --- |
| `group_not_found` | 404 | 不存在/无权 |
| `group_conflict` | 409 | key 重复/状态冲突 |
| `group_member_conflict` | 409 | 重复/已在其他组 |
| `group_full` | 422 | 成员超限 |
| `group_not_active` | 409 | 未激活/已终止 |
| `group_message_too_large` | 413 | >64KiB |
| `group_rate_limited` | 429 | 消息/等待超限 |
| `group_budget_exceeded` | 429 | 预算耗尽 |
| `group_member_capability_missing` | 422 | agent 不支持 MCP/长工具 |
| `group_verifier_required` | 409 | 完成缺签收 |
| `group_scope_denied` | 403 | 角色/scope 不允许 |

## 6. 兼容

- 未编组会话不出现这些端点的资源关系；`/v1/groups` 只返回调用者可见组；
- 跨 workspace/environment 一律 404；
- 现有 `/v1` 端点/错误/scope 不变。
