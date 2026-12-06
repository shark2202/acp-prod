---
type: Contract Delta
title: "MCP 工具增量 · Agent Groups"
description: "acp_group MCP server 的 11 个工具、参数、scope、风险与审批"
tags: [contract, mcp, agent-groups]
status: draft
sources:
  - id: interface
    resource: ../docs/05-interface-contract.md
    title: Agent Groups 接口契约
  - id: existing-tools
    resource: ../../../contracts/mcp-tool-catalog.md
    title: ACP Prod MCP 工具目录
---

# MCP 工具增量 · Agent Groups

> `acp_group` MCP server **只注入组内成员**。现有 `acp_prod` 工具列表不变。
> 工具 schema 由 OpenAPI 生成；服务端按 token 会话 + 组成员表校验。

## 1. 工具总览

| 工具 | 角色 | scope | 风险 | 审批 | 说明 |
| --- | --- | --- | --- | --- | --- |
| `acp_group_status` | 全员 | `mcp:self` | read | — | 组/成员/预算/状态 |
| `acp_group_brief` | 全员 | `mcp:self` | read | — | 读 Brief |
| `acp_group_post_message` | coordinator/worker | `mcp:self` | low | — | 发看板消息 |
| `acp_group_read_board` | 全员 | `mcp:self` | read | — | 增量读 |
| `acp_group_wait` | 全员 | `mcp:self` | read | — | 有界长轮询 |
| `acp_group_submit_result` | worker | `mcp:self` | low | — | 提交 diff/报告 |
| `acp_group_verify` | verifier | `mcp:self` | low | — | 只读验收 |
| `acp_group_spawn_member` | coordinator | `mcp:operator` | high | 是 | 创建成员 |
| `acp_group_assign` | coordinator | `mcp:operator` | medium | — | 改角色/Brief |
| `acp_group_kill_member` | coordinator | `mcp:operator` | high | 是 | 移除成员 |
| `acp_group_complete` | coordinator | `mcp:self` | low | — | 声明完成 |

## 2. 参数

### `acp_group_status`

```json
{}
```

返回组、成员、角色、状态、预算、usage；不含其他组数据。

### `acp_group_brief`

```json
{}
```

返回当前成员的 Brief：`owns`、`forbidden`、`done_when`、`workspace_policy`、
Coordinator 的公开任务说明。

### `acp_group_post_message`

```json
{
  "channel": "main",
  "mentions": ["sess_parser", "sess_tests"],
  "body": "请处理 parser 与 tests；完成后提交 diff 摘要。",
  "idempotency_key": "uuid"
}
```

- `channel` 默认 `main`；
- `mentions` 可为 session id 或 `all`（仅 coordinator/operator）；
- `body` ≤64KiB；空消息拒绝；
- 返回 `{id, seq, channel, sender_session_id, mentions, created_at}`。

### `acp_group_read_board`

```json
{
  "since_seq": 17,
  "channel": "main",
  "mentions_only": false,
  "limit": 50
}
```

返回 `{messages, next_seq, has_more}`；消息按 `seq` 升序。

### `acp_group_wait`

```json
{
  "since_seq": 17,
  "timeout_ms": 30000,
  "channel": "main",
  "mentions_only": true
}
```

- `timeout_ms` 服务端上限（默认 30s，且 < turn timeout）；
- 返回 `{messages, cursor, timed_out, group_status}`；
- 等待期间不产生模型 token；组关闭/成员移除返回终态。

### `acp_group_submit_result`

```json
{
  "summary": "parser 模块已改完",
  "diff_ref": "artifact://...",
  "tests": ["go test ./internal/parser"],
  "idempotency_key": "uuid"
}
```

- 写入看板（`#result` 或 main）并记录审计；
- 不直接修改组状态。

### `acp_group_verify`

```json
{
  "verdict": "pass|fail",
  "issues": [{"path": "internal/parser/x.go", "line": 42, "detail": "..."}],
  "checks": ["go test -race ./..."]
}
```

- 仅 verifier；
- 记录 `group.verify.reported`；
- 不写业务代码。

### `acp_group_spawn_member`

```json
{
  "agent": "codex",
  "role": "worker",
  "brief": {"owns": ["internal/ui"], "forbidden": ["internal/api"],
            "done_when": ["go test ./internal/ui"]},
  "workspace_policy": "share"
}
```

- 仅 coordinator + `mcp:operator`；
- 需 Approval（`kind=destructive_action`）；
- 检查预算/成员上限/agent 能力；
- 返回新 `session_id`。

### `acp_group_assign`

```json
{
  "session_id": "sess_parser",
  "role": "verifier",
  "brief": {"owns": [], "forbidden": ["internal/**"], "done_when": ["review diff"]}
}
```

- 仅 coordinator；
- 角色提升需审批/审计；v1 不允许把 coordinator 改给别人（需 operator）。

### `acp_group_kill_member`

```json
{
  "session_id": "sess_parser",
  "reason": "任务完成/失败",
  "idempotency_key": "uuid"
}
```

- 仅 coordinator + `mcp:operator`；
- 需 Approval；
- 先验收/合并；清理成员状态与工作区（工作区由外部/agent 处理）。

### `acp_group_complete`

```json
{
  "summary": "parser refactor complete",
  "verifier_session_id": "sess_verifier",
  "idempotency_key": "uuid"
}
```

- 仅 coordinator；
- 有 verifier 时必须签收，否则 409 `group_verifier_required`；
- 重复完成幂等；不关闭成员会话（由 operator/策略决定）。

## 3. 错误

| code | 场景 |
| --- | --- |
| `group_not_found` | 组不存在/无权 |
| `group_member_conflict` | 重复/跨组 |
| `group_full` | 成员上限 |
| `group_not_active` | 组暂停/终止 |
| `group_message_too_large` | body 超限 |
| `group_rate_limited` | 消息/等待超限 |
| `group_budget_exceeded` | 预算耗尽 |
| `group_scope_denied` | 角色/scope 不允许 |
| `group_member_capability_missing` | agent 不支持 MCP/长工具 |
| `group_verifier_required` | 完成缺签收 |

错误结构与现有 MCP problem 对齐（`code/status/detail/request_id`）。

## 4. 权限与审批

- MCP token 识别调用会话；组角色从 `group_member` 读取；
- `mcp:self` 只能操作本组/本会话；
- spawn/kill 需要 `mcp:operator` + Approval；agent 不能自批；
- 默认 `acp_prod` 工具不变；非成员 tools/list 不出现 `acp_group_*`；
- 所有工具调用 `surface=mcp` 审计，带 `group_id`/`session_id`/tool。

## 5. 能力门控

- 成员 agent 必须声明 MCP 能力；
- 长工具调用不保证；`wait` 有界；Monitor 兜底 turn 注入；
- 不支持 MCP 的 agent 入组返回 422 `group_member_capability_missing`；
- 注入失败 fail closed（不启动/不加入组）。
