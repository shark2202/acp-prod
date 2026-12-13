---
okf_version: "0.3"
title: "ACP Prod 产品知识库"
description: "ACP Prod（多租户 coding-agent 控制面）的需求、模块、接口、契约与验收现状；做能力评估、追溯核查或发布研判时使用。"
tags: ["acp-prod","product","traceability"]
generated: {by: "pi/deepseek-flash-1017", at: "2026-12-13T08:42:56Z"}
---

# ACP Prod 产品知识库

覆盖需求的 15 个功能域、17 个实现模块、12 个对外接口、契约资产与当前验收状态。所有数字可回到 `docs/11-prd.md`、`architecture/traceability.md`、`acceptance/reports/latest.json` 复核。

* [ACP Prod 产品概览](overview.md) - ACP Prod 是面向多租户的 coding-agent 控制面：租户/环境隔离、常驻会话、回合执行、触发器/Webhook/发件/通道/监督五套机制，外加 CLI 与 MCP 两个控制面。
* [需求域与状态](requirements.md) - 116 条 FR 按 15 个域汇总，附每域 FR 数、验收用例数与 PASS/WAIVED 状态。
* [功能模块清单（17）](modules.md) - 17 个实现模块及其 FR 数、验收用例数、Go 行数与详设文档。
* [外部集成面（12）](interfaces.md) - 12 个对外接口：传输、方向、鉴权方式与追溯 FR。
* [契约资产与门禁](contracts.md) - contracts/ 目录下的机器契约、协议版本字符串与两道契约门禁的当前结果。
* [业务过程与状态机](processes.md) - 17 个业务过程（含 2 个设计提案）与 16 个状态机，及其 FR 追溯数量。
* [验收与门禁现状](verification.md) - 87 个黑盒用例的结果、发布门禁各步现状，以及当前已知的红项与验收盲区。
