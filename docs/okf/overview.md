---
type: "Product Overview"
title: "ACP Prod 产品概览"
description: "ACP Prod 是面向多租户的 coding-agent 控制面：租户/环境隔离、常驻会话、回合执行、触发器/Webhook/发件/通道/监督五套机制，外加 CLI 与 MCP 两个控制面。"
tags:
  - acp-prod
  - overview
  - control-plane
sources:
  - {id: "prd", resource: "repo:docs/11-prd.md", title: "11 · 产品需求（116 FR）"}
  - {id: "brief", resource: "repo:docs/00-product-brief.md", title: "00 · 产品简报"}
  - {id: "arch", resource: "repo:docs/02-architecture.md", title: "02 · 架构"}
  - {id: "trace", resource: "repo:architecture/traceability.md", title: "FR → 模块 → 端口 追溯矩阵"}
generated: {by: "pi/deepseek-flash-1017", at: "2026-12-13T08:42:56Z"}
---

ACP Prod 以一个 Go server（`cmd/server`）为中心，对外暴露 12 个接口，对内由 17 个模块实现。[^brief]

需求面共 116 条 FR（P0 110 / P1 6），分属 15 个功能域；每条 FR 在追溯矩阵里都有模块、端口与表/契约的落点。[^prd][^trace]

架构上分四层：控制面（HTTP/WS/CLI/MCP）、执行面（Supervisor 持有常驻 agent 进程）、机制面（触发器/Webhook/发件/通道/监督）、持久面（ResourceStore + 事件 outbox）。[^arch]

**适用范围**：为 agent 平台做能力评估、追溯核查、发布研判时使用本 bundle。
