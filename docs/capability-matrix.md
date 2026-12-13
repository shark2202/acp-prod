---
type: Reference
title: "能力矩阵（平台拥有 vs 引擎保障）"
description: "ACP 与 MCP 由平台拥有；skill / filesystem / bash 由 agent 引擎保障，并区分事前可拦与事后可观察。"
tags: [capability, governance, adr]
status: stable
---

# 能力矩阵（平台拥有 vs 引擎保障）

一句话：**平台拥有 ACP 与 MCP；skill / filesystem / bash 由 agent 引擎负责。**
"支持"不等于"能拦"——本表第二、三列是治理可达性，[ADR-0001](adr/0001-delegated-capabilities.md) 与
[ADR-0002](adr/0002-policy-execution-points.md) 是依据。

| 能力 | 保障方 | 事前可拦 | 事后可观察 | 平台落点 | 追溯 |
|---|---|---|---|---|---|
| **ACP** | 平台 | ✅ 会话/回合/审批都是平台动作 | ✅ | `internal/agent-adapter`、`supervisor` | FR-S2、S7、S8、S9 |
| **MCP** | 平台（注入 `mcpServers` + 自带 `acp_prod` 工具面） | ✅ server 由平台注入、目录由平台生成 | ✅ | `internal/mcp-adapter` | FR-MCP1–7 |
| **skill** | agent 引擎 | ❌ | ❌（引擎内部加载，平台不可见） | 无（按设计不实现） | 非目标 |
| **filesystem** | agent 引擎 | ❌ | ✅ 从 `session/update` 的 `tool_call` 观察 | 无（`clientCapabilities` 为空） | 非目标 |
| **bash** | agent 引擎 | ❌ | ✅ 同上，并产出 `turn.tool.started/completed` 事件 | 无（同上） | 非目标 |

## 拒绝语义（平台必须显式拒绝，而不是静默降级）

| 场景 | 平台行为 | 错误码 |
|---|---|---|
| agent 依赖 client 提供 fs/terminal | `initialize` 后提前拒绝接入 | `agent_requires_client_fs` |
| agent 发 `fs/*`、`terminal/*` 请求 | JSON-RPC `-32601` | method not found |
| agent 请求被监督方自行解除监督 | 工具面不暴露 | `mcp:self` 范围外 |
| 策略未覆盖的高风险 MCP 工具 | 阻塞审批（例外通道） | `approval.requested` |

## 边界守卫（应成为测试，尚未实现）

1. `initialize` 的 `clientCapabilities` 恒为空（现状已有测试，FR-S9）。
2. `agent-adapter` 不为 `fs/*`、`terminal/*` 注册 handler（**缺**）。
3. 探测到依赖 client fs/terminal 的 agent 时提前拒绝（**缺**，需补 ACC）。

未实现前，任何"顺手补上 terminal handler"的改动都不会被门禁拦住——这是当前的能力边界漏洞。
