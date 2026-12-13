---
type: "Contract Inventory"
title: "契约资产与门禁"
description: "contracts/ 目录下的机器契约、协议版本字符串与两道契约门禁的当前结果。"
tags:
  - contracts
  - api
  - governance
sources:
  - {id: "oas", resource: "repo:contracts/openapi.yaml", title: "OpenAPI 3.1（59 path / 80 op）"}
  - {id: "readme", resource: "repo:contracts/README.md", title: "契约目录说明与门禁约定"}
  - {id: "gate", resource: "repo:scripts/release_gate.sh", title: "10 步发布门禁"}
generated: {by: "pi/deepseek-flash-1017", at: "2026-12-13T08:42:56Z"}
---

契约目录放可机器校验的事实，叙述在 `docs/04-api-contract.md`。[^readme]

| 文件 | 内容 |
|---|---|
| `openapi.yaml` | 59 个 path / 80 个 operation，`info.version: 0.1.0-draft` |
| `config-bundle.schema.json` | 声明式配置（Agent/Sender/Pool/Trigger/WebhookEndpoint/Channel/Binding/Session/Supervision/Plugin） |
| `mcp-servers.schema.json` | `mcpServers` 归一化信封 |
| `mcp-tool-catalog.md` | 工具、参数、scope、风险等级 |
| `event-catalog.md` | 事件类型、信封、去重 |
| `error-catalog.md` | 错误码、HTTP 状态、可重试性 |

协议版本串：`acp.realtime.v1`（WS）、`acp-channel/1`、`acp-sentinel-notifier/1`，以及 ACP 线协议 v1/v2（每连接精确匹配，禁止降级/升格）。[^oas]

发布门禁第 6、7 步分别跑 `contracts/check_closure.py` 与 `contracts/check_consistency.py`。[^gate]

当前实测：`check_consistency.py` 35/35 PASS；`check_closure.py` 36/37，C21「验收清单矩阵与实现一致」失败，原因是清单的 auto block 过期。
