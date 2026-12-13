---
type: "Requirement Domain Map"
title: "需求域与状态"
description: "116 条 FR 按 15 个域汇总，附每域 FR 数、验收用例数与 PASS/WAIVED 状态。"
tags:
  - requirements
  - traceability
sources:
  - {id: "prd", resource: "repo:docs/11-prd.md", title: "11 · 产品需求（116 FR）"}
  - {id: "brief", resource: "repo:docs/00-product-brief.md", title: "00 · 产品简报"}
  - {id: "report", resource: "repo:acceptance/reports/latest.json", title: "最近一次黑盒验收报告"}
  - {id: "waivers", resource: "repo:acceptance/waivers/", title: "书面豁免"}
generated: {by: "pi/deepseek-flash-1017", at: "2026-12-13T08:42:56Z"}
---

FR 共 116 条，全部在追溯矩阵中有落点，双向零悬空。[^prd]

| 域 | 名称 | FR | 状态 |
|---|---|---|---|
| S | 会话 | 9 | PASS |
| T | 回合 | 6 | PASS |
| A | 权限审批 | 5 | PASS |
| SEN | 监督与升级 | 18 | PASS |
| TR | 触发器 | 7 | PASS |
| W | Webhook | 8 | PASS |
| SND | 发件与投递 | 9 | PASS |
| C | 通道 | 8 | 7 PASS / 1 WAIVED（FR-C6） |
| CFG | 配置 | 12 | PASS |
| CLI | 命令行 | 6 | PASS |
| MCP | MCP 工具协议 | 7 | PASS |
| E | 事件流 | 5 | PASS |
| OPS | 运维与审计 | 5 | PASS |
| ENV | 环境隔离 | 5 | PASS |
| ACC | 接入面与一致性 | 6 | 5 PASS / 1 WAIVED（FR-ACC4） |

验收口径是 114 PASS + 2 WAIVED，**不是 116 全 PASS**。[^report]

两条 WAIVED 都由用户书面接受并写明残余风险与复核日：FR-C6 因 Telegram/Slack 按决定移除，FR-ACC4 因「仅 runtime 写 SQLite」无法用黑盒证明。[^waivers]
