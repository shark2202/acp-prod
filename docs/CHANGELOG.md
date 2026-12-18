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

### Breaking: usage 上下文占用字段统一为 `context_used` / `context_size`

- **变更内容**：`GET /v1/usage` 与 `GET /v1/sessions/{id}/snapshot` 的 usage 上下文字段统一为 `context_used`（已用）与 `context_size`（上限）；`/v1/usage` 不再输出旧的 `context_tokens`（其值等于 `context_size`）。未上报时两者为 `null`。
- **影响**：外部消费者若解析 `context_tokens` 需改为 `context_size`（并可按需读 `context_used`）。
- **兼容策略**：不双写；一次性切换。
- **迁移方式**：`context_tokens → context_size`，新增可选 `context_used`。

### Fixed: `/v1/usage` 读路径返回上下文占用（含历史行）

- **变更内容**：`/v1/usage`（所有 group_by）在 `context_reported=0` 但 `context_tokens`/`context_used` 有值的历史行上也返回 `context_used`/`context_size`，与 `snapshot` 同值；此前这类行被读成 `null`，与快照不一致。
- **影响**：无破坏性变更；历史行从此可见上下文占用。
- **兼容策略**：不双写；以非空数值为准，`context_reported` 仅作提示。

### Fixed: `cost_usd` 只在可计算时为数字

- **变更内容**：`snapshot` 与 `/v1/usage` 在 `cost_status != ok` 时统一输出 `cost_usd: null`；此前 snapshot 会输出 `0`，把「未上报/无价目表」显示成零消耗。
- **影响**：以为 `cost_usd` 恒为数字的消费者需处理 `null`（并用 `cost_status` 区分原因）。
- **兼容策略**：语义修正，不提供旧值；`tokens_reported=false` 仍标记未上报 token（`input_tokens/output_tokens` 为 0 但**不是** 0 消耗）。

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
