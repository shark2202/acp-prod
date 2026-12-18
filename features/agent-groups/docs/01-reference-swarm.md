---
type: Reference Analysis
title: "01 · Google Swarm 参考分析"
description: "拆解 Antigravity /swarm 的五层架构与数据，明确借用、改造与拒绝"
tags: [reference, agent-groups, swarm]
status: draft
sources:
  - id: swarm-article
    resource: https://mp.weixin.qq.com/s/KWO0LidKz5r283rUoxJJNw
    title: "Google悄悄大改了多智能体架构！（Datawhale，2026-12-02）"
    author: "team:datawhale"
    last_modified: "2026-12-02T15:56:52Z"
  - id: acp-capabilities
    resource: ../../../docs/10-acp-capabilities.md
    title: ACP 协议能力清单与协作边界
---

# 01 · Google Swarm 参考分析

> 来源：微信公众号 Datawhale《Google悄悄大改了多智能体架构！》，2026-12-02。
> 本文是**二手分析**：文章基于 Google 官方文档、Antigravity 客户端（2.35.2）与
> CLI（agy 1.5.6）的静态分析、以及配套论文。Google 跑分与产品能力未在本文中独立复现。
>
> 共享白板的协议级深挖、后续版本变化与 ACP Prod 映射见
> [01a-shared-board-deep-dive.md](01a-shared-board-deep-dive.md)。本文保留文章原始描述；
> 两者冲突时，以 01a 的来源对照与确定性投影结论为准。

## 1. 文章结论

Google Antigravity 把多智能体协作做进了 harness 原生层：

- 2026-11-10 上线 `/swarm`：一句话任务自动组建集群，看板并行规划/编码/测试；
- 2026-11-12 Orchestrator 双模型：强推理规划 + 轻量执行，遇阻自动交回规划；
- 2026-11-18 Gemini 4 Neon 成为默认规划模型；随后发布 5 种多智能体编排模式。

文章称：同一模型权重，仅把单 agent harness 换成 Antigravity 原生多 agent harness，
SWE-sweep 从 **12.8% → 39.0%**。

## 2. 五层架构

### 2.1 指挥层：Coordinator + Orchestrator

- Coordinator 只调用 `swarm`、`post_message`、`read_board`、`swarm_wait` 四个工具；
- Coordinator **不直接改业务代码**，只拆任务、派活、检查、汇报；
- Orchestrator 双模型：规划模型只读看代码并写方案，执行模型改代码/跑测试；
  连续失败、接口不符、未解决的设计选择出现时交回规划模型。

### 2.2 通信层：共享看板，不是 P2P

- `board.jsonl` 追加写：`seq`、sender、body、timestamp、channel；
- `board_cache.mjs` 用 inode + 首尾校验 + `since: lastSeq` 只读增量；
- `main` + 自定义 `#parser/#ui` 频道；`@#channel` 唤醒小组；拦截 `@#main`；
- `swarm_wait` 等待期间 **0 Token**，只有 `@`/`@all` 才恢复；
- 前端 Graph 视图显示谁 @ 了谁、往来次数。

### 2.3 执行层：独立工作树

- 成员按职责命名（`@parser`、`@api-tests`）；
- 每人独立新上下文；公开 Brief：负责目录、禁改目录、完成条件；
- 工作区三模式：
  - `inherit`：共享主目录（只读检查/验收）
  - `share`：Git worktree，共享对象库，各自分支
  - `branch`：完整克隆，彻底隔离依赖/高风险改动
- kill 成员时清理工作副本；标准流程先合并已验证改动。

### 2.4 验收层：独立 Verifier

- 每 2–4 个执行成员配 1 个只读 `@verifier`；
- 独立上下文、无写权限；逐行看 diff、核对路径/行号、重跑测试/`-race`；
- 可指定与执行者不同的模型，做跨模型交叉验收；
- 通过后向 Coordinator 报告。

### 2.5 保障层：Monitor + Narrator

- `@monitor` 每 3 分钟巡检停滞：忘 @ 接收者、Coordinator 未处理新消息、
  成员不回复、互相等待、未分派下一步；
- 10 分钟内同问题只提醒一次；连续 3 次无响应或 15 分钟无消息则休眠；
- `@narrator` 只读看板，写 ≤64KB `view.json` 给前端，不发消息。

## 3. 文章数据（均为文章所述）

| 指标 | 数据 |
| --- | --- |
| SWE-sweep 同权重换 harness | Gemini 4 Neon 12.8% → 39.0%（约 3 倍） |
| 同表其他模型 | Claude Opus 5.5 3.6% → 10.1%；GPT-6.2 Sol 11.6% → 8.3% |
| Coding Agent Index | Gemini 4 Neon 58.6，第一；high 推理成本比 Carbon 低 32% |
| Orchestrator | Terminal-Bench 4.0/4.1：成功率接近 Carbon，配额 -24%，速度 +19% |
| 轻量执行模型 | Hydrogen 在 TB4.1 通过率 57%（前代 18.2%） |
| 独立子模块 | 多 agent 最多 +80.8% |
| 必须顺序执行的任务 | 多 agent 反而 -39% ~ -70% |
| 重叠修改 | CooperBench：成功率比单 agent 做两项低约 30% |
| 多候选采样 | 单次 15.9% → 250 次尝试 56% |
| 真实项目 | ts-rust：<10h 完成此前 >7d 未达目标；二进制 47.44MB→7.97MB；测试 -48.6% |
| 成本 | 5 成员网站检查配额约为普通单 agent 的 4–5 倍 |

## 4. 借用 / 改造 / 拒绝

### 4.1 借用（跨 harness 仍成立）

| 机制 | 在 Agent Groups 中的形态 |
| --- | --- |
| 共享看板 + 递增 seq + 成员游标 | 运行时 `Board` + `BoardMessage` + `MemberCursor`；按 `since_seq` 增量读 |
| Coordinator 不写业务代码 | 组角色 `coordinator`；它的工具集与 worker 不同；仍由该会话的 agent 决策 |
| 公开 Brief（职责/可改/禁改/完成条件） | `group_brief` + 成员 `brief` 字段；看板可见 |
| 独立 Verifier | `verifier` 角色；独立会话；只读策略；可不同 agent/model |
| Monitor 停滞检测 | 确定性 `GroupMonitor`：巡检 + 去重 + 退避 + 休眠 |
| Narrator 只读投影 | 运行时 `group view` 投影；不调 LLM、不发看板消息 |
| 任务可拆分才并行 | 组准入/模板建议；顺序型任务不自动编组 |
| 成本显式 | 组级 budget + usage 归因 |

### 4.2 改造（ACP Prod 的异构/治理约束）

| Swarm 原生 | Agent Groups |
| --- | --- |
| native harness 内核 | 运行时 MCP 工具 + 已有 ACP 会话；不自研引擎 |
| 点对点/看板由 harness 持有 | 运行时持有看板；星型拓扑；跨厂商可用 |
| `swarm_wait` 由 harness 实现 | MCP `group_wait` 长轮询 + Monitor turn 注入兜底 |
| 工作树由 Go 运行时管理 | 运行时只存 `workspace_policy`/ownership；git 由 agent 工具或外部服务执行 |
| 模型交接由 harness 调度 | 是否双模型由 agent 自己的配置/工具决定；运行时只分配 agent/角色 |
| `@monitor` 是 agent | 确定性服务端巡检，不调用 LLM |
| `@narrator` 是 agent | 确定性投影 |
| 默认 `/swarm` | 默认关闭；按组启用 |

### 4.3 拒绝

- **agent↔agent P2P**：ACP 没有对等协议；运行时也不提供绕过看板的私聊。
- **自研 agent 内核/规划器**：违反产品原则；Coordinator 的规划归 agent。
- **运行时 fs/terminal/worktree 管理**：违反“运行时不做执行面”的安全边界。
- **LLM-based Monitor/Narrator**：成本/不确定性高；优先确定性规则。
- **所有任务默认 swarm**：文章自身也承认 4–5 倍成本，且顺序任务会变差。
- **自动替代 ACP subagent**：agent 自己的子会话仍是 agent 内部机制；组不接管。

## 5. 对设计的直接约束

1. 看板必须有 `seq`、成员游标、频道、@ 提及、幂等与保留策略；
2. 等待必须低 token，且有超时/取消/兜底唤醒；
3. Coordinator 工具与 Worker 工具必须分权；
4. Verifier 必须能只读（新增策略）；
5. Monitor 必须有去重/退避/休眠，避免告警风暴；
6. 组级预算必须能 pause/kill；
7. 工作树隔离必须明确标注为外部依赖，不假装运行时支持；
8. 组是可选资源，默认会话不注入 group tools。
