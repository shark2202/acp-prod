---
okf_version: "0.3"
title: Agent Groups 需求与设计知识库
description: 默认独立的 ACP 会话如何按需编组；MCP 注入 Coordinator、共享看板、验收与治理
---

# Agent Groups 设计知识库

本 bundle 是「Agent Groups」的需求与设计链。它只描述功能与契约，不修改运行时实现。
核心约束：**不自研 agent 内核；运行时提供 MCP 协作工具与共享看板；组默认关闭。**

人类入口见 [`README.md`](README.md)；变更记录见 [`log.md`](log.md)。

# 分组

* [需求与设计](docs/)
  - [00 · 产品简报](docs/00-product-brief.md)
  - [01 · Swarm 参考分析](docs/01-reference-swarm.md)
  - [01a · 共享白板深挖](docs/01a-shared-board-deep-dive.md)
  - [02 · 需求（FR/NFR）](docs/02-requirements.md)
  - [03 · 架构](docs/03-architecture.md)
  - [04 · 领域模型](docs/04-domain-model.md)
  - [05 · 接口契约](docs/05-interface-contract.md)
  - [06 · 安全与治理](docs/06-security-governance.md)
  - [07 · 验收与追踪](docs/07-acceptance.md)
  - [08 · 路线图](docs/08-roadmap.md)
  - [09 · 风险与决策](docs/09-risks-decisions.md)
* [契约](contracts/)
  - [REST API 增量](contracts/api-additions.md)
  - [MCP 工具目录](contracts/mcp-tools.md)
  - [事件增量](contracts/event-additions.md)
  - [能力缺口](contracts/capability-gaps.md)
* [设计](design/)
  - [关键时序](design/sequences.md)
