---
okf_version: "0.3"
title: ACP Prod WebUI 设计知识库
description: 独立 WebUI 客户端的需要、架构、接口、UX、安全与验收设计链
---

# ACP Prod WebUI 设计知识库

本 bundle 是 ACP Prod 独立 WebUI 客户端的**需求与设计链**。它只描述客户端，
不修改运行时；所依赖的唯一外部契约是 ACP Prod 的公开 `/v1` API 与事件流。

人类入口见 [`README.md`](README.md)；变更记录见 [`log.md`](log.md)。

# 分组

* [需求与设计](docs/)
  - [00 · 产品简报](docs/00-product-brief.md)
  - [01 · acp-ui 参考分析](docs/01-reference-acp-ui.md)
  - [02 · 需求（FR/NFR）](docs/02-requirements.md)
  - [03 · 架构](docs/03-architecture.md)
  - [04 · 领域模型](docs/04-domain-model.md)
  - [05 · 接口契约](docs/05-interface-contract.md)
  - [06 · UX 设计](docs/06-ux-design.md)
  - [07 · 安全与运维](docs/07-security-ops.md)
  - [08 · 验收与追踪](docs/08-acceptance.md)
  - [09 · 路线图](docs/09-roadmap.md)
  - [10 · 风险与决策](docs/10-risks-decisions.md)
* [契约](contracts/)
  - [屏幕 ↔ API 映射](contracts/ui-api-map.md)
  - [事件 → 动作映射](contracts/event-actions.md)
  - [运行时能力缺口](contracts/capability-gaps.md)
* [设计](design/)
  - [线框与布局](design/wireframes.md)
* [重构设计（OpenUI）](docs/superpowers/specs/2026-12-13-openui-refactor-design.md)
  - [设计规格](docs/superpowers/specs/2026-12-13-openui-refactor-design.md)
  - [实施计划](docs/superpowers/plans/2026-12-13-openui-refactor.md)
* [交付](DELIVERY.md)
  - [v1.1 交付说明](DELIVERY.md)
