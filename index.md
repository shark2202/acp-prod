---
okf_version: "0.3"
title: ACP Prod（工作名）
description: 常驻智能体运行时（harness as a service）的产品、架构与接口知识库，用于查询 ACP-native、API-first、Headless 服务、独立客户端与可选集成 App 的设计与契约。
---

# ACP Prod 知识库

本 bundle 是 ACP Prod 的产品、架构与接口知识库。规范与格式遵循 Open Knowledge
Format (OKF) v0.3（见仓库根 [`SPEC.md`](SPEC.md)）；人类入口见 [`README.md`](README.md)。

# 分组

* [文档](docs/index.md) - 产品简报、架构、领域模型、API 契约、PRD、路线图与验收
* [契约](contracts/index.md) - OpenAPI、配置 Schema、事件/错误/MCP 目录等机器契约与资产
* [架构](architecture/index.md) - 分层与模块、端口契约、SQLite 数据 schema、FR 追溯（下推自 docs/02、03、17）
* [详细设计](detailed-design/index.md) - 分模块的可实现详设（端口/DDL/算法/状态机/验收）
* [WebUI（独立客户端）](webui/index.md) - 基于 acp-ui 的独立 Web UI；v1.0（P0）已验收交付，只消费公开 `/v1`
* [App（集成交付）](app/README.md) - 单二进制 CLI + 运行时 + 内嵌 WebUI 同源交付
* [功能提案](features/README.md) - Fleet 自主执行与规模管理、Agent Groups 协作草案
* [Agent Groups（组编排）](features/agent-groups/index.md) - 默认独立、按组编排；MCP 注入 Coordinator/共享看板，不自研 agent 引擎
* [需求本体论（Requirements Ontology）](modeling/README.md) - 静态结构（本体论）+ 动态行为（过程本体论）；同一 YAML 生成 agent JSON 与人类 HTML
