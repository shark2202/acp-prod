---
type: Product Brief
title: "00 · Agent Groups 产品简报"
description: "默认独立的 ACP 会话如何按需编组；为什么不做 agent 引擎，以及组的价值与边界"
tags: [product, agent-groups, orchestration]
status: draft
sources:
  - id: swarm-article
    resource: https://mp.weixin.qq.com/s/KWO0LidKz5r283rUoxJJNw
    title: "Google悄悄大改了多智能体架构！（Datawhale，2026-12-02）"
    author: "team:datawhale"
    last_modified: "2026-12-02T15:56:52Z"
  - id: acp-prod-brief
    resource: ../../../docs/00-product-brief.md
    title: ACP Prod 产品简报
  - id: agp-capabilities
    resource: ../../../docs/10-acp-capabilities.md
    title: ACP 协议能力清单与协作边界
---

# 00 · Agent Groups 产品简报

## 1. 问题

ACP Prod 当前把**每个 ACP agent 会话**治理得很好：常驻、回合队列、权限审批、
监督升级、事件、审计、配额。但真实任务经常需要**多个 agent 协作**：

- 一个 agent 拆任务，多个 agent 并行改不同模块；
- 一个只读 agent 负责验收另一个 agent 的 diff；
- 一个监控者发现全员卡住并唤醒；
- 一个组需要整体预算、整体审计、整体停止。

直接让两个 ACP agent 对话不可行：ACP 是 **1 Client ↔ 1 Agent**，没有对等 agent
协议、没有发现/寻址/跨连接消息。现有做法要么在 agent 内核里做原生 swarm
（如 Google Antigravity），要么写一个外部编排器把多个 agent 粘起来。

ACP Prod 的机会是：**把“组”做成运行时的治理资源，通过 MCP 工具暴露给已有 ACP
会话**，不新造 agent 引擎，也不要求 agent 厂商改造协议。

## 2. 产品主张

**默认每个会话独立；需要时把若干会话编成一个组，由运行时提供共享看板、
Coordinator 角色工具、独立验收、停滞监控与组级预算。**

三句话：

1. **组是治理平面，不是 agent 引擎。** 规划仍由 Coordinator 会话里的 agent 完成。
2. **星型看板，不是 P2P。** 所有组消息经过运行时；顺序、游标、权限、审计由运行时负责。
3. **默认关闭，按组启用。** 非组会话不注入 `acp_group`，行为完全不变。

## 3. 目标用户

| 用户 | 场景 | 关心什么 |
| --- | --- | --- |
| 平台/自动化运营 | 把跨模块改造拆给多个 agent | 组创建、成员、预算、进度、停止 |
| Coordinator agent 开发者 | 让一个 agent 拆任务、派活、汇总 | 稳定的 MCP 工具与看板语义 |
| Worker agent 开发者 | 接收任务、提交结果、等待唤醒 | 明确 Brief、增量读板、低 token 等待 |
| Verifier / 审批人 | 独立验收、阻断高风险改动 | 只读边界、跨模型、审批与审计 |
| 审计/安全 | 复核组内谁说了什么、花了多少 | 不可抵赖的发送者、组级 usage/audit |
| 平台集成者 | 在自有 orchestrator 中嵌入 ACP Prod | 公开 API、MCP、事件、幂等 |

## 4. 价值

- **跨厂商**：不同 ACP agent 可以进入同一个组，不需要统一 agent 内核。
- **默认安全**：不编组就没有跨会话消息；编组后仍有租户/环境隔离、成员校验、审计。
- **低 token 等待**：`group_wait` 长轮询，等待期间不生成模型 token。
- **可治理**：组级预算、审批、暂停/终止、审计、用量归因。
- **可渐进**：先做看板与等待；Coordinator/Verifier/Monitor 逐步增强。
- **不破坏现有边界**：运行时仍禁用 `fs/*`/`terminal/*`，不管理 agent 文件系统。

## 5. 定位与关系

| 关系 | 说明 |
| --- | --- |
| 与 ACP | 在 ACP 之上；不修改 ACP；不提供 agent↔agent 对等协议 |
| 与 ACP Prod | 新增可选 Group/Board 资源与 MCP 工具；默认会话不变 |
| 与 Google Swarm | 借鉴共享看板、Coordinator 角色、Verifier、Monitor；不复制原生内核/工作树实现 |
| 与外部 orchestrator | 可共存；外部 orchestrator 也可调用 Group API；组不是唯一编排方式 |
| 与 WebUI/CLI | 组可通过 API/CLI/MCP 管理；WebUI 可后续加组视图 |

## 6. 成功指标

1. **默认不打扰**：非组会话的 MCP 工具列表、回合、审计与升级前完全一致。
2. **组可用**：3–5 个 agent 能在 1 分钟内创建组、派活、在看板上完成一轮协作。
3. **等待不烧 token**：`group_wait` 等待期间模型 token 消耗为 0；唤醒延迟 P95 < 1s（本地）。
4. **不丢不重**：看板消息按组内 `seq` 有序；成员按游标读取不丢不重；重启后游标仍有效。
5. **可治理**：组级预算超限能自动 pause/kill；每个组动作有审计；跨租户/跨组访问 404/403。
6. **可恢复**：Coordinator 失联、成员崩溃、看板重启后，组状态可解释、可人工接管。

## 7. 范围

### 7.1 M1（P0，核心）

Group CRUD、成员/角色、共享看板、`post/read/wait`、`acp_group` MCP 注入、
默认关闭、隔离/审计、REST API、组事件。

### 7.2 M2（P1）

Coordinator 的 spawn/assign/kill、Verifier 角色、只读策略、Monitor 停滞检测与
兜底唤醒、Narrator 投影、组级预算、暂停/恢复/完成。

### 7.3 M3（P2）

工作区策略适配器（inherit/share/branch，外部实现）、组模板、跨模型验收、
ACP subagent/child session 互操作、组 UI。

### 7.4 明确不做

- 不做 agent 推理/规划/工具执行内核；
- 不做 agent↔agent P2P 消息；
- 不做运行时 git worktree/文件系统/终端管理；
- 不做 LLM-based Monitor/Narrator（确定性优先）；
- 不默认启用 swarm；不对顺序型任务自动编组；
- 不替代 ACP subagent（agent 自己的子会话）。

## 8. 约束与假设

| 约束 | 影响 |
| --- | --- |
| ACP 是 1:1，无 P2P | 组通信必须经运行时看板 |
| MCP 是工具调用，不是推送 | 需要 `wait` 长轮询 + Monitor turn 注入兜底 |
| 不是所有 agent 支持 MCP/长工具调用 | 成员准入需能力门控；不支持的 agent 不能入组 |
| 运行时禁用 fs/terminal | 工作树隔离只能外部/agent 侧完成 |
| 现有权限策略无“只读” | Verifier 需要新增 `read-only` 策略或工具级拒绝 |
| 提示注入不可完全消除 | 看板内容按不可信数据处理；限制大小/速率/预算 |

## 9. 与现有产品原则的一致性

- **不自研引擎**：组只提供协调原语，不运行模型循环。
- **API-first**：组是 `/v1` 资源，MCP/CLI/WebUI 都是客户端。
- **任务完成显式**：组的 `completed` 必须由 Coordinator 声明并（如有 Verifier）签收，
  不由“看板安静”推断。
- **最小权限**：组消息只在组内；spawn/kill 需审批/operator；agent 不能自批。
- **可审计**：每条看板消息、每次唤醒、每次成员变更都有事件与审计。

## 10. 与 Swarm 文章的关系

文章展示的是 **harness 原生** 的多 agent 集群（Antigravity `/swarm`）：共享看板、
Coordinator、独立 Verifier、Monitor/Narrator、独立工作树。ACP Prod 不复制其原生
内核，而是把其中**可跨 agent 的治理语义**做成运行时资源；工作树/模型交接等
harness 能力留给 agent 或外部适配器。详见 [01-reference-swarm.md](01-reference-swarm.md)。
