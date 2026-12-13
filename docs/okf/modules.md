---
type: "Module Map"
title: "功能模块清单（17）"
description: "17 个实现模块及其 FR 数、验收用例数、Go 行数与详设文档。"
tags:
  - modules
  - architecture
sources:
  - {id: "trace", resource: "repo:architecture/traceability.md", title: "FR → 模块 → 端口 追溯矩阵"}
  - {id: "details", resource: "repo:detailed-design/", title: "21 篇模块详设"}
  - {id: "report", resource: "repo:acceptance/reports/latest.json", title: "验收报告"}
  - {id: "ports", resource: "repo:internal/ports/ports.go", title: "端口接口定义"}
generated: {by: "pi/deepseek-flash-1017", at: "2026-12-13T08:42:56Z"}
---

17 个模块各有同名详设文档与 Go 包，非测试代码 39,718 行、测试 32,549 行。[^trace][^details]

| 模块 | 职责 | FR | 用例 | 行数 |
|---|---|---|---|---|
| supervisor | ACP Supervisor | 16 | 10 | 2,305 |
| config-reconciler | 配置三面热更新 | 12 | 11 | 1,143 |
| sentinel-evaluator | 监督评估与升级 | 11 | 10 | 2,980 |
| resource-store | 资源与幂等 | 9 | 5 | 656 |
| authn-authz | 认证/授权/限流 | 8 | 9 | 401 |
| event-bus-outbox | 事件日志/总线/outbox | 8 | 8 | 817 |
| scheduler | 触发器调度 | 8 | 6 | 2,158 |
| sender-transport | 出站投递 | 8 | 9 | 1,846 |
| webhook-matcher | 入站匹配 | 8 | 3 | 1,620 |
| channel-host | 通道宿主 | 7 | 5 | 1,281 |
| turn-queue | 回合排队 | 5 | 3 | 413 |
| secret-resolver | 凭据解析 | 4 | 4 | 65 |
| agent-adapter | ACP 线协议 | 4 | 5 | 488 |
| cli | 薄客户端 | 3 | 1 | 1,623 |
| mcp-adapter | MCP 工具适配 | 2 | 3 | 457 |
| notifier | 哨兵回复通道 | 2 | 2 | 905 |
| observer | 健康与观测 | 1 | 1 | 454 |

端口层的 35 个接口定义在 `internal/ports`，每个模块至少被一条 FR 追溯。[^ports]
