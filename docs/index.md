# 文档

[目录规范与验证](README.md) · [Fleet 架构草案](../features/fleet/architecture.md) · [Fleet API 提案](../features/fleet/api-proposal.md)

## 产品、契约与验收

* [00 · 产品简报](00-product-brief.md) - 问题、用户、价值主张、定位、指标与商业模式
* [01 · Hive 参考与取舍](01-hive-reference.md) - Hive 概念对照：借用、改造与不移植的清单
* [02 · 总体架构](02-architecture.md) - 总体架构、常驻 ACP 监督器、事件总线与部署拓扑
* [03 · 领域模型](03-domain-model.md) - 资源模型、状态机、事件分类与存储模型
* [04 · API 契约](04-api-contract.md) - API 设计规范、资源端点、请求响应示例、SSE 与回调
* [05 · 五个机制](05-mechanisms.md) - trigger / webhook / sender / channel / sentinel 逐项设计
* [06 · 路线图](06-roadmap.md) - M0–M5 里程碑、验收标准、依赖与发布门
* [07 · 安全与运维](07-security-ops.md) - 威胁模型、安全控制、可观测性、SLO、容量与运行手册
* [08 · 决策、风险与开放问题](08-risks-and-decisions.md) - ADR、风险登记与开放问题
* [09 · 文件面与 MCP 面](09-config-and-mcp.md) - 文件面布局、声明式配置、冲突处理、MCP 工具目录与权限预设
* [10 · ACP 协议能力清单与协作边界](10-acp-capabilities.md) - ACP 协议能力清单与协作边界
* [11 · 产品需求文档（PRD）](11-prd.md) - 编号 FR、优先级、里程碑、验收、指标与发布范围
* [12 · 接入平面设计](12-access-plane.md) - CLI / HTTP API / WebSocket / JSON 文件 / SQLite 五面统一契约
* [13 · 控制流图（CFG）与数据流图（DFG）](13-cfg-dfg.md) - 回合、生命周期、机制、热更新
* [14 · 配置项与环境变量全量参考](14-config-reference.md) - 配置项与环境变量全量参考
* [15 · 暂停 / 完成判定（Sentinel）](15-pause-vs-done.md) - Sentinel 如何区分待处理与可继续；完成判定归 agent
* [16 · CLI 参考（acp-prod）](16-cli-reference.md) - CLI 全量参考：命令、参数、映射端点、scope、退出码
* [17 · 接口与端口全量目录](17-interface-catalog.md) - 外部线协议、运行时端口、数据契约
* [18 · 验收清单矩阵](18-acceptance-checklist.md) - 功能点 / 业务线 / 产品面三张矩阵与交付数字
* [独立黑盒验收工程](../acceptance/README.md) - 用例与覆盖率见 [生成的验收判据](acceptance-criteria.md)

## 研究资料与历史对照

以下报告以撰写时的版本为准，不定义当前接口。

* [OpenHuman Triggers 对照分析](reports/openhuman-trigger-vs-acp-prod.html) - 集成事件 + triage 与 acp_prod Trigger 的映射、差异与复刻路径
* [acp_prod × OOMOL OpenConnector：MCP 集成与权限架构](reports/acp-prod-oomol-mcp-integration.html) - 控制面 MCP、工具面 MCP、事件面 HTTP 与 MCP 网关边界
* [acp_prod × Playbook：Python 桥、MCP 注入与 agent-session 编排调研](reports/playbook-python-mcp-research-20261206.md) - 参考 go_hive playbook 的可行性、MCP 注入边界、Python/PyPI 与安全/续跑设计（research only）
* [Pizza Bot 深度调研：本地优先的长期任务 Inbox](reports/pizza-bot-deep-research-20261207.md) - run 生命周期、Unread/Action、HITL、trigger 恢复、subagent 边界与 acp_prod 对比（research only）
* [acp_prod × Herdr × Orca：产品定位、状态权威与编排边界](reports/acp-prod-herdr-orca-comparison.html) - 终端工作区、Agent 工作台、ACP 运行时的同层与异层对比
* [acp_prod：项目、Workspace、Workflow 的边界](reports/acp-prod-project-workspace-workflow.html) - 项目 ≈ Workspace；Workflow 不是 acp_prod 一等资源；多 Agent 执行落在 AgentSession + Turn
* [acp_prod：保留 Agent 引擎的 MCP / Skill 管控](reports/acp-prod-agent-mcp-skill-governance-2026-12-07.html) - 引擎留在执行面，acp_prod 做启动隔离、MCP 准入/代理、skill 物料化与策略审计；含适配器能力契约与硬边界
