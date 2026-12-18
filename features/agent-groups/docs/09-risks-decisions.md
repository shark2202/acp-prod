---
type: Decisions & Risks
title: "09 · Agent Groups 决策、风险与开放问题"
description: "ADR、风险登记、假设与开放问题"
tags: [adr, risks, agent-groups]
status: draft
sources:
  - id: architecture
    resource: 03-architecture.md
    title: Agent Groups 架构
  - id: gaps
    resource: ../contracts/capability-gaps.md
    title: 能力缺口
---

# 09 · Agent Groups 决策、风险与开放问题

## 1. ADR

<a id="adr-grp-01"></a>
### ADR-GRP-01 · 星型看板，不做 agent↔agent P2P

- **状态**：接受。
- **决定**：所有组消息经运行时 Board；成员只与 Board 交互。
- **理由**：ACP 无对等协议；运行时集中顺序/权限/审计/预算；跨厂商。
- **代价**：多一跳延迟；Board 成为热点；需要 wait/唤醒机制。

<a id="adr-grp-02"></a>
### ADR-GRP-02 · 组默认关闭，按需启用

- **状态**：接受。
- **决定**：未编组会话不注入 `acp_group`、不产生组事件；组是显式资源。
- **理由**：不改变现有产品行为；成本/复杂度按需启用；避免默认 swarm。
- **代价**：需要显式建组/加成员；运营成本。

<a id="adr-grp-03"></a>
### ADR-GRP-03 · Coordinator 是已有 ACP 会话的角色

- **状态**：接受。
- **决定**：Coordinator 不是新引擎；它是被指派角色的普通会话，使用 group tools。
- **理由**：不自研 agent 内核；规划归 agent；跨厂商。
- **代价**：Coordinator 可靠性取决于 agent；崩溃需人工接管。

<a id="adr-grp-04"></a>
### ADR-GRP-04 · Board 与 EventLog 分离

- **状态**：接受。
- **决定**：Board 独立表/seq/游标；组事件发到 EventLog，但 EventLog 不作为看板存储。
- **理由**：事件是系统信号；看板需要频道/@/成员游标/唤醒；语义不同。
- **代价**：两套存储/清理；需要一致性边界。

<a id="adr-grp-05"></a>
### ADR-GRP-05 · MCP 拉取 + Monitor 兜底 turn 注入

- **状态**：接受。
- **决定**：`group_wait` 长轮询；Monitor 在停滞时通过既有 turn 注入唤醒。
- **理由**：MCP 不是推送总线；不同 agent 长工具能力不同；需要兜底。
- **代价**：wait 上限/超时；Monitor 可能误报；turn 注入消耗回合。

<a id="adr-grp-06"></a>
### ADR-GRP-06 · 工作树隔离不在运行时

- **状态**：接受。
- **决定**：运行时只存 `workspace_policy`/ownership 元数据；git worktree/克隆由 agent 工具或外部服务完成。
- **理由**：运行时禁用 fs/terminal；不扩大执行面；安全边界。
- **代价**：文件冲突不由运行时强制；需要外部适配器/Verifier。

<a id="adr-grp-07"></a>
### ADR-GRP-07 · Monitor/Narrator 确定性实现

- **状态**：接受。
- **决定**：Monitor 规则/去重/休眠；Narrator 只读投影；不调用 LLM。
- **理由**：成本/确定性/可测试；避免“监控 agent”自身失控。
- **代价**：规则覆盖有限；复杂停滞需人工。

<a id="adr-grp-08"></a>
### ADR-GRP-08 · 独立 `acp_group` MCP server

- **状态**：接受。
- **决定**：仅组内成员注入 `acp_group`；现有 `acp_prod` 工具不变。
- **理由**：默认隔离；工具列表可预测；非成员看不到组能力。
- **代价**：多一个 MCP server/注入路径；成员变更需重新注入。

<a id="adr-grp-09"></a>
### ADR-GRP-09 · v1 一个 session 最多一个 active group

- **状态**：接受。
- **决定**：简化成员语义/游标/预算；多组留 P2。
- **理由**：避免歧义（消息发给哪个组、预算归谁）。
- **代价**：跨组协作需新会话/新组。

<a id="adr-grp-10"></a>
### ADR-GRP-10 · 完成显式 + Verifier 签收

- **状态**：接受。
- **决定**：`group.completed` 由 Coordinator 声明；有 Verifier 时必须签收；不从看板安静推断。
- **理由**：与 ACP Prod 显式完成原则一致；避免假完成。
- **代价**：需要人工/Verifier 流程；可能延迟关闭。

<a id="adr-grp-11"></a>
### ADR-GRP-11 · ACP subagent 是 agent-owned black box，不是 Group member

- **状态**：接受（当前边界）。
- **决定**：v1 不把 ACP 子会话（`subagent_update` / `session_message`）注册成 Group
  成员，也不把 agent 内部 subagent 当成可寻址的 peer；agent 可以在自己的进程内使用
  subagent，但运行时只把它当作一个 AgentSession 的内部实现。需要子会话可见性、取消、
  usage 汇总或审批时，另立 ACP v2 子会话支持，不借用 Board 语义。
- **理由**：ACP 的协作原语是 **父→子层级委派**，不是 peer↔peer；子会话由 agent 创建并
  拥有。当前 acp_prod 的 ACP 处理只覆盖 initialize + `session/new`/`session/prompt`，
  `subagent_update`/`session_message` 尚未接入（docs/18 P42 边界），不能假装可控。
- **代价**：agent 内部 subagent 对 Board 不可见；没有子会话级取消、usage、审批或
  transcript；跨 agent 的并行协作仍必须用独立 AgentSession + Group/Board。
- **边界**：这不是“Subagent 不能复用”，而是“**复用其内部能力，但不承诺运行时可见性**”。
  若未来需要可见性，按 ACP 能力门控实现，不改变 Group 的成员定义。

## 2. 风险登记

| ID | 风险 | 可能性 | 影响 | 缓解 | 触发信号 |
| --- | --- | --- | --- | --- | --- |
| R-GRP-01 | agent 不调用 group tools | 高 | 高 | Brief/工具描述；Monitor 兜底；能力门控 | 组无消息/全员 waiting |
| R-GRP-02 | `wait` 长工具超时/不支持 | 高 | 中 | 有界 wait；短轮询；turn 注入 | 等待错误率 |
| R-GRP-03 | 提示注入导致危险动作 | 中 | 高 | 审批/只读/预算/Verifier | 审计异常 |
| R-GRP-04 | Coordinator 崩溃/被劫持 | 中 | 高 | stalled/人工接管/不自动选举 | 组停摆 |
| R-GRP-05 | 看板消息风暴/循环 | 中 | 中 | 速率/@all/预算/Monitor | 队列/成本告警 |
| R-GRP-06 | 文件冲突/覆盖 | 高 | 高 | 外部 worktree；ownership；Verifier | diff 冲突 |
| R-GRP-07 | Verifier 不能真正只读 | 中 | 高 | read-only 策略/工具拒绝 | 写工具成功 |
| R-GRP-08 | 成本 4–5 倍 | 高 | 中 | 组预算/pause/kill；适用性门槛 | 预算超限 |
| R-GRP-09 | 跨租户/跨组泄漏 | 低 | 高 | 双作用域/成员校验/审计 | 404/403 异常 |
| R-GRP-10 | Board 成为瓶颈 | 中 | 中 | 单写者/有界/分频道/索引 | p99 延迟 |
| R-GRP-11 | 默认会话被改变 | 中 | 高 | 独立注入/兼容测试 | 工具/事件 diff |
| R-GRP-12 | MCP 能力差异 | 高 | 中 | 能力门控/适配器 | 入组 422 |

## 3. 假设

1. ACP Prod 的 MCP token 能稳定标识会话；
2. 至少部分目标 agent 支持 MCP 与长工具调用；
3. 现有 turn 注入/事件/审计可复用；
4. 工作树可由 agent 自身工具或外部服务完成；
5. 用户接受“组默认关闭、显式启用”；
6. 组消息不需要强机密性（按不可信数据治理）。

## 4. 开放问题

| ID | 问题 | 影响 | 暂定 |
| --- | --- | --- | --- |
| Q-GRP-01 | Coordinator 崩溃是否自动选举？ | 可用性 vs 安全 | v1 不自动；人工接管 |
| Q-GRP-02 | 一个 session 能否加入多个组？ | 复杂度 | v1 单组；P2 评估 |
| Q-GRP-03 | 是否需要组模板/自动拆分？ | 易用性 | M3 |
| Q-GRP-04 | 是否支持外部 observer/人作为成员？ | 人机协作 | M3 |
| Q-GRP-05 | 模型选择/跨模型验收由谁决定？ | 效果/成本 | agent 能力；组只存建议 |
| Q-GRP-06 | 工作树适配器是否内置？ | 边界 | 外部；不内置 |
| Q-GRP-07 | 组消息保留期/审计边界？ | 隐私/成本 | 默认 7 天；可配 |
| Q-GRP-08 | 是否支持组间桥接？ | 范围 | 不做；外部 orchestrator |
| Q-GRP-09 | 预算货币/计价来源？ | 成本 | 复用现有 cost_usd |
| Q-GRP-10 | ACP subagent 与组的互操作？ | 可观测 | M3 研究 |

## 5. 变更控制

- ADR 变更记录日期/理由；
- 风险新增必须给缓解/触发信号；
- 开放问题关闭需链接 ADR/需求；
- 契约变更同步 api/mcp/event/gaps 与检查脚本。
