---
type: Reference
title: "CHANGELOG · 对外契约变更"
description: "对外可观察契约（HTTP/SSE/WS）的变更与迁移说明"
tags: [changelog, contract]
status: stable
---

# Changelog

本文件记录对外可观察契约（HTTP/SSE/WS）的变更。破坏性变更单独标注，并给出迁移方式。

## Unreleased

### Breaking: `/v1/events`（SSE）与 `session.snapshot` 顶层字段统一为 `snake_case`

- **变更内容**：事件与快照的顶层字段从 Go 字段名（`SessionID`、`TurnID`、`WorkspaceID`、`InputTokens`、`Reported` 等）改为 `snake_case`（`session_id`、`turn_id`、`workspace_id`、`input_tokens`、`tokens_reported` 等）。`usage` 块新增/统一字段：`input_tokens`、`output_tokens`、`cached_input_tokens`、`tokens_reported`、`cost_status`、`cost_usd`、`currency`、`context_reported`、`context_tokens`。
- **影响**：外部消费者若按旧 Go 字段名解析 SSE/WS 事件或 `GET /v1/sessions/{id}/snapshot`，会读不到值（表现为 `—` 或空）。仓库内 WebUI 已按 `snake_case` 读取，无需改动。
- **兼容策略**：**不做双写**（同时输出两套字段会掩盖解析错误并让契约长期分叉）；一次性切换，由本 changelog + 主版本说明承担告知责任。
- **迁移方式**：把字段名映射为 `snake_case` 即可（例如 `SessionID → session_id`、`InputTokens → input_tokens`、`Reported → tokens_reported`）；`tokens_reported=false` 表示 agent 未上报 token，**不是 0 消耗**，金额字段此时为 `null`。
- **证据**：`internal/ports/ports_test.go` 的 `TestEventAndSnapshotJSONUseSnakeCase`、`TestUsageJSONUsesSnakeCase`；快照结构体输出测试见 `internal/app/snapshot_usage_test.go`。

### Fixed: `GET /v1/sessions/{id}/snapshot` 带完整 usage

- 快照改为 `ports.SessionSnapshot` 结构体输出（不再手写 map），包含 `usage`（含 `input_tokens`/`tokens_reported`/`cost_status`/`cost_usd` 等），与 `/v1/usage` 口径一致。

### Fixed: turn 读取路径补 `usage`

- `GET /v1/sessions/{id}/turns` 与 `GET /v1/turns/{id}` 从 `turn.completed` 事件补齐 `usage`，冷加载不再依赖实时事件；agent 列表查询不再误查 turn usage。
