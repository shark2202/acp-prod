---
type: Capability Gaps
title: "能力缺口 · Agent Groups"
description: "实现组功能前必须解决的运行时/协议/产品缺口，含决策、责任与关闭门"
tags: [gaps, agent-groups]
status: draft
sources:
  - id: requirements
    resource: ../docs/02-requirements.md
    title: Agent Groups 需求
  - id: acp-capabilities
    resource: ../../../docs/10-acp-capabilities.md
    title: ACP 能力清单
---

# 能力缺口 · Agent Groups

> 每个缺口都必须有证据、影响的 FR、决策、责任与关闭门。实现前状态为 open/accepted。

## G-GRP-01

<a id="g-grp-01"></a>
### G-GRP-01 · agent 对 MCP/长工具调用的支持不一致

- **状态**：accepted（Monitor 兜底）
- **证据**：ACP agent 的 MCP 能力与工具超时是 agent 侧配置；现有 ACP Prod 只注入
  `acp_prod` MCP server，不保证 agent 会调用或支持长工具（docs/10、mcp-tool-catalog）。
- **影响 FR**：MCPG1、WAI1、WAI2、COMPAT1。
- **决策**：入组前能力门控；`wait` 有界；Monitor 通过 turn 注入兜底；不支持 MCP 的
  agent 不能入组（422）。
- **责任**：Agent 适配器/MCP 负责人 + Group 服务负责人。
- **关闭门**：至少 fake agent + 一个真实 ACP agent 验证 MCP tools/list/call 与有界 wait；
  E2E-GRP2 通过。

## G-GRP-02

<a id="g-grp-02"></a>
### G-GRP-02 · 运行时没有工作树/文件系统管理

- **状态**：accepted（外部化）
- **证据**：ACP Prod 明确禁用 `fs/*`/`terminal/*` 客户端方法（docs/10 §14、README 非目标）；
  Swarm 的 `inherit/share/branch` 工作树由 harness 的 Go 运行时管理。
- **影响 FR**：WS1、SECG4、BRD6。
- **决策**：运行时只存 `workspace_policy`/ownership 元数据；git worktree/克隆由 agent
  自身工具或外部 workspace 服务完成；组不保证文件隔离。
- **责任**：产品/架构；外部 workspace 适配器负责人。
- **关闭门**：明确外部适配器契约；文档写明不保证；M3 适配器测试。

## G-GRP-03

<a id="g-grp-03"></a>
### G-GRP-03 · 现有权限策略没有“只读”

- **状态**：open
- **证据**：现有策略 `approve-all/approve-reads/deny-all`（Session schema）无法表达
  “可读/可跑测试、不可写”；Verifier 需要精确只读。
- **影响 FR**：SECG4、MCPG4、GRP7。
- **决策**：新增 `read-only` 权限策略或在组角色层拒绝写/执行工具；实现前必须选型。
- **责任**：Supervisor/权限策略负责人。
- **关闭门**：Verifier 写工具/写文件被 403；E2E-GRP3 通过。

## G-GRP-04

<a id="g-grp-04"></a>
### G-GRP-04 · MCP 能力/工具列表的准入与重新注入

- **状态**：open
- **证据**：MCP server 在 `session/new`/resume 注入；成员加入/角色变更后需要重新注入或
  工具列表更新；现有 supervisor 只在创建/恢复时注入。
- **影响 FR**：MCPG1、GRP4、GRP2。
- **决策**：成员变更后安全点重新注入 `acp_group`；不可热改时明确要求重连/重开会话。
- **责任**：Supervisor/MCP 注入负责人。
- **关闭门**：加入/移除/角色变更后 tools/list 正确；无残留工具；E2E 通过。

## G-GRP-05

<a id="g-grp-05"></a>
### G-GRP-05 · 运行时不做模型选择/双模型交接

- **状态**：accepted（agent 侧）
- **证据**：Swarm 的 Orchestrator 双模型与 model 参数是 harness 原生；ACP Prod 只按
  agent 配置启动会话，模型选择属于 agent/供应商。
- **影响 FR**：GRP6、SECG4、WS1。
- **决策**：组只分配 agent/角色；模型/双模型由 agent 自己的配置/工具决定；
  组可存“建议模型”元数据，不强制。
- **责任**：产品/Agent 适配器负责人。
- **关闭门**：文档明确边界；需要时由 agent 能力提供。

## G-GRP-06

<a id="g-grp-06"></a>
### G-GRP-06 · Coordinator 崩溃无自动选举

- **状态**：accepted（人工接管）
- **决定**：v1 不自动选举；Monitor 标记 stalled，通知 operator；operator 重派/终止。
- **证据**：Coordinator 是普通会话；没有可靠的“谁更适合”规则；自动选举有权限风险。
- **影响 FR**：FAIL1、GRP6、MON1。
- **责任**：Group 服务/运维。
- **关闭门**：stalled 事件/通知；人工接管 E2E；自动选举作为 P2 研究。

## G-GRP-07

<a id="g-grp-07"></a>
### G-GRP-07 · 看板保留/清理/UI 未实现

- **状态**：accepted（M1/M2 增量）
- **证据**：当前没有 group 表/看板 UI；Swarm 有 board.jsonl 与 Graph 视图。
- **影响 FR**：BRD5、BRD6、MON2。
- **决策**：M1 实现追加/游标/保留；M2 投影 view；M3 WebUI 组视图。
- **责任**：Group 服务/WebUI。
- **关闭门**：保留期/清理事件；view 可读；UI E2E（M3）。

## G-GRP-08

<a id="g-grp-08"></a>
### G-GRP-08 · ACP subagent/child session 未接入

- **状态**：open（研究）
- **证据**：`internal/**` 未发现 `subagent_update`/`session_message` 处理；docs/10 §14.1
  说明 ACP 子会话是 agent 拥有、Client 需登记。
- **影响 FR**：WS1、观察能力；不阻塞 M1。
- **决策**：组不接管 ACP subagent；M3 研究把 child session 纳入组图/usage。
- **责任**：Supervisor/ACP 能力负责人。
- **关闭门**：子会话登记/观测设计；与组的关系明确。

## G-GRP-09

<a id="g-grp-09"></a>
### G-GRP-09 · 现有配额没有组维度

- **状态**：open
- **证据**：现有 workspace/session/sender 配额；组预算需要新表/聚合。
- **影响 FR**：BDG1、OBS1、SECG5。
- **决策**：新增 group_budget_usage；从 turn 事件聚合；与现有配额取严。
- **责任**：配额/Usage 负责人。
- **关闭门**：预算 pause/kill；usage 归因；E2E-GRP5。

## G-GRP-10

<a id="g-grp-10"></a>
### G-GRP-10 · 提示注入无法完全消除

- **状态**：accepted（治理缓解）
- **证据**：看板消息是 agent 生成文本；agent 可能被诱导调用危险工具。
- **影响 FR**：SECG2、SECG5、SECG3。
- **决策**：消息按不可信数据；审批/只读/预算/Verifier/审计；不宣称“防住”。
- **责任**：安全/Group 服务。
- **关闭门**：安全清单/E2E 注入用例；人工接管演练。

## G-GRP-11

<a id="g-grp-11"></a>
### G-GRP-11 · 组状态与 MCP 注入的收敛

- **状态**：open
- **证据**：会话创建/恢复时才注入 MCP；组成员/角色变更需要安全点收敛。
- **影响 FR**：GRP4、MCPG1、MCPG5。
- **决策**：成员变更触发重新注入/重开会话；不能静默保留旧工具。
- **责任**：Supervisor/Group 服务。
- **关闭门**：变更后工具列表正确；默认会话不变。

## G-GRP-12

<a id="g-grp-12"></a>
### G-GRP-12 · 看板与 EventLog 双存储一致性

- **状态**：open
- **证据**：看板存 `group_message`；组事件进 EventLog；两者需要顺序/通知一致。
- **影响 FR**：BRD1、BRD6、OBS1。
- **决策**：以 DB 事务为准：先写消息再发事件/通知；失败补偿；事件不代替读板。
- **责任**：Group 服务/EventLog。
- **关闭门**：崩溃注入测试；消息/事件不丢不重；游标正确。

## G-GRP-13

<a id="g-grp-13"></a>
### G-GRP-13 · 组 UI 未交付

- **状态**：accepted（M3）
- **证据**：WebUI v1.0 无组视图；CLI 无组命令。
- **影响 FR**：MON2、OBS1、API1。
- **决策**：M1/M2 先用 API/CLI；M3 加 WebUI 组视图与 CLI。
- **责任**：WebUI/CLI 负责人。
- **关闭门**：组列表/看板/成员/预算视图；E2E。

## G-GRP-14

<a id="g-grp-14"></a>
### G-GRP-14 · 外部 observer/人类成员/跨组

- **状态**：accepted（不在 v1）
- **证据**：组角色 v1 仅绑定 ACP 会话；人类通过 API/UI observer；跨组桥接无设计。
- **影响 FR**：GRP3、BRD4、Q-GRP-04/08。
- **决策**：v1 不做人类成员/跨组；observer 通过 API/WebUI 只读；M3 评估。
- **责任**：产品/Group 服务。
- **关闭门**：需求决策；若做，补身份/权限/审计设计。

## 汇总

| ID | 缺口 | 决策 | 阻塞 M1？ | 门 |
| --- | --- | --- | --- | --- |
| G-GRP-01 | MCP/长工具差异 | 能力门控 + Monitor 兜底 | 否 | E2E-GRP2 |
| G-GRP-02 | 无工作树管理 | 外部化 | 否（M3） | 适配器契约 |
| G-GRP-03 | 无只读策略 | 新增/工具拒绝 | 否（M2） | E2E-GRP3 |
| G-GRP-04 | 注入/重注入 | 安全点收敛 | 是 | 注入测试 |
| G-GRP-05 | 无模型选择 | agent 侧 | 否 | 文档 |
| G-GRP-06 | Coordinator 崩溃 | 人工接管 | 否 | E2E-GRP6 |
| G-GRP-07 | 保留/UI | M1/M2/M3 | 否 | view/清理测试 |
| G-GRP-08 | subagent 未接 | M3 研究 | 否 | 设计 |
| G-GRP-09 | 无组配额 | 新表/聚合 | 否（M2） | E2E-GRP5 |
| G-GRP-10 | 提示注入 | 治理缓解 | 否 | 安全用例 |
| G-GRP-11 | 状态/注入收敛 | 重注入 | 是 | 注入测试 |
| G-GRP-12 | 双存储一致性 | 事务/补偿 | 是 | 崩溃测试 |
| G-GRP-13 | 无组 UI | M3 | 否 | UI E2E |
| G-GRP-14 | 人类/跨组 | 不在 v1 | 否 | 需求决策 |
