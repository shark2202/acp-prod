---
type: Design
title: "15 · 暂停 / 完成判定（Sentinel）"
description: "Sentinel 如何区分待处理与可继续；完成判定归 agent"
tags: [design]
status: stable
---

# 15 · 暂停 / 完成判定（Sentinel）

> 本文是 Sentinel 对 `status=waiting` 会话做「暂停待处理 vs 还能继续」判定的**单一事实源**。其他文档只摘要并链接本文；实现、测试与排障以本文为准。
>
> **完成判定归 agent。** 运行时不做完成推断：`end_turn`、无 open plan、分类器结论都不等于完成。只有显式完成声明（agent 经 MCP 工具 `acp_session_complete`，或人经 API/CLI `POST /v1/sessions/{id}/complete`）才产生 `supervision.completed` 并关闭当前监督 episode。

## 0. 目标与非目标

**目标**：对 `status=waiting` 的会话给出确定、可审计、可复现的判定——它到底是：

- **暂停待处理**：需要人（问题/权限）、被阻塞（硬失败/催不动）、或在等外部（通道回复）；
- **还能继续**：没做完，应先提醒 agent 继续；
- **无动作**：判不了或无事可做，只记录指标。

并把判定映射成有界动作（`escalate / nudge / noop`），让 API/事件能清晰区分，客户端不必靠猜 `status`。

**完成**不是 Sentinel 的判定结果，而是 **显式完成声明**（agent 经 MCP，或人经 API/CLI）：声明应用后，运行时记录 `supervision.completed`、关闭当前 episode 的 open escalation（`resolution=completed`），并在新回合到来时开启新 episode。

**非目标**：

- 不做 agent 回合**内部质量**判定（`success criteria`、`ACCEPT/RETRY/ESCALATE`）——那是 agent 自己的职责（[08 ADR-025](08-risks-and-decisions.md)）。
- 不引入外部 judge 作为必需机制；分类器 LLM 可选（[08 ADR-025](08-risks-and-decisions.md)）。
- 不假设、不编造会话的 `goal` / `open tasks`——ACP Prod 不拥有 agent 侧状态（[03](03-domain-model.md)、[11 FR-SEN15](11-prd.md)）。
- **不推断完成**：运行时不得从 `stop_reason=end_turn`、plan 未暴露、分类器输出或“看起来做完了”推断 `done`。

## 1. 问题定义与术语

- `waiting` 是**会话状态**（等输入），**既不等于"卡住"，也不等于"完成"**（[03](03-domain-model.md)、[10 §5.3](10-acp-capabilities.md)）。
- **完成（completed）**：**显式完成声明**（agent 经 `acp_session_complete`，或人经 API/CLI）所结束的监督 episode。它不是 `AgentSession.status` 值，也不是 `Escalation.kind`；以 `supervision_state.completed_at` + 事件 `supervision.completed` 表达。
- **无完成声明 = 未完成**：只要没有显式完成声明，运行时一律按“仍在进行/可能暂停”处理，不得替 agent 判完成。
- "暂停待处理"分为三类：
  - **待人**：`ask_user` / `permission`，或模糊分类为 `needs_human`；
  - **被阻塞 / 催不动**：硬阻塞（`error`/致命工具失败）、`nudge_count ≥ max_nudges`；
  - **等外部**：`channel_reply`（等通道回复，可超时升级）。
- "还能继续"：分类器 `continue` → `nudge`（若启用）。
- "无事可做 / 判不了"：`noop`（只记录，不动）。

## 2. 输入信号（可观测）

判定只使用运行时**实际能观测**的信号，不读取 agent 内部状态。

- **会话**：`status`、`wait_reason ∈ {ask_user, permission, channel_reply, supervision, empty}`、`idle_since`（[03](03-domain-model.md)）。
- **上一回合**：`stop_reason ∈ {end_turn, max_tokens, max_turn_requests, refusal, cancelled}`（v2 另含 `error`）、最后 assistant 文本、最近用户/触发输入、待回答问题、最近错误、运行中子任务（若 agent 暴露）（[10 §5.3](10-acp-capabilities.md)）。
- **计划**：仅当 agent 经 ACP 暴露 plan 时才有 open/closed；**未暴露 = 未知，不得当作"无 open plan"**（[10 §12](10-acp-capabilities.md)）。plan 只用于判断“是否还有未完成计划、要不要继续”，**不用于完成判定**。
- **完成声明**：agent 经 `acp_session_complete`（`surface=mcp`，scope `self`，只作用于本会话），或人经 `POST /v1/sessions/{id}/complete`（`surface=api|cli`）→ `supervision.completed`。

**不可用 / 不得假定**：

- `goal` / `open tasks`：无对应字段，禁止推导"目标已完成"。
- 未暴露的 plan：不得据此推断完成。
- 没有完成声明：不得推断完成。

以上 park 信号由 Supervisor 在回合结束时写入，并在 `session.parked` 事件中发布（[05 §5.2](05-mechanisms.md)）。

## 3. 状态与持久

`supervision_state`（每会话）持久化（[05 §5.5](05-mechanisms.md)、[11 FR-SEN8](11-prd.md)）：

- `held`：是否已暂停决策；
- `episode_id`：当前监督 episode 的稳定 ID（新外部回合生成新 ID）；
- `nudge_count`：已提醒次数；
- `last_report_sig`：`hash(wait_reason + 归一化最后 assistant 文本)`，用于去重；
- `last_evaluated_at`：上次评估时间；
- `completed_at` / `completed_by` / `completion_summary`：完成声明（`completed_by=agent|human`）；
- `completion_pending_turn_id`：在回合内声明、待回合成功结束时应用的完成（见 §7）。

约束：

- **同会话最多一个 open escalation**；新判定产生升级时，旧 open 以 `resolution=superseded` 关闭。
- 同一 `last_report_sig` 在一个窗口内只评估一次（FR-SEN8），避免对同一停车反复判/反复通知。
- **episode 边界**：任何**外部来源**的新回合（`source ∈ {api, web, trigger, webhook, channel, email, supervision_reply, approval_reply}`）开启新 episode（生成新 `episode_id`），清空 `completed_at` / `completion_pending_turn_id` / `nudge_count` / `last_report_sig`；`source=supervision` 的 nudge 回合不开启新 episode。
- **完成幂等**：同一 episode 内重复 `acp_session_complete`（相同 `idempotency_key` 或已 completed）不产生第二次完成事件；返回已完成的终态。

## 4. 判定算法（确定性优先）

每 tick 取 `status=waiting` 且 idle ≥ `classify_after_seconds`、且签名未在本窗口评估过、且 `completed_at is null` 的会话。按固定顺序执行：

```text
0. completed_at != null        → NOOP（episode 已完成，不再 nudge/escalate）
1. enabled=false               → NOOP（只记录评估/指标），结束
2. 硬阻塞（error/致命工具失败） → BLOCKED → escalate(blocker)
3. nudge_count ≥ max_nudges    → STUCK   → escalate(heartbeat)
4. wait_reason=ask_user/permission → PAUSED → escalate(question/permission)
5. wait_reason=channel_reply       → WAITING-CHANNEL → hold（可超时升级）
6. 其余（supervision/empty，或 end_turn）
                                → 交分类器（§5）
```

**没有 DONE 分支。** 步骤 2–5 **不调 LLM**，是确定性事实；分类器（§5）只能处理步骤 6 的模糊停车，**不得推翻** 2–5 的结论。

```mermaid
flowchart TD
    A["候选：status=waiting 且 idle ≥ classify_after_seconds"] --> A0{"completed_at 已设置?"}
    A0 -->|是| E0["NOOP：episode 已完成"]
    A0 -->|否| A1{"enabled=false?"}
    A1 -->|是| E0
    A1 -->|否| B{"硬阻塞 / 失败?"}
    B -->|是| E1["BLOCKED：escalate(blocker)"]
    B -->|否| C{"nudge_count ≥ max_nudges?"}
    C -->|是| E2["STUCK：escalate(heartbeat)"]
    C -->|否| F{"wait_reason?"}
    F -->|ask_user / permission| E4["PAUSED：escalate(question / permission)"]
    F -->|channel_reply| E5["WAITING-CHANNEL：hold"]
    F -->|supervision / empty| G{"classifier 可用且未失败?"}
    G -->|否| E6["NOOP：记录指标，下窗口再试"]
    G -->|是| H{"verdict"}
    H -->|continue| E7["CONTINUE：nudge（若启用）"]
    H -->|needs_human| E1
    H -->|errored| E6
```

## 5. 分类器（唯一 LLM 调用，可选）

分类器的职责就是对**模糊停车**做一次有界判断；它必须是可选的、fail-safe 的。

- **启用条件**：`classifier_enabled=true` 且存在可用模型。默认复用会话模型，可配独立小模型 `classifier_model`（[05 §5.4](05-mechanisms.md)、[14 §10](14-config-reference.md)、[11 FR-SEN4](11-prd.md)）。
- **无 LLM 或关闭时**：模糊停车一律 **NOOP**（记录指标、下窗口再试），**绝不自动 nudge**。
- **输入**：§2 的可观测信号（不喂 `goal`）：`wait_reason`、`stop_reason`、最后 assistant 文本、最近用户文本、待回答问题、最近错误、open plan（若有）、运行中子任务（若暴露）。
- **输出**：严格 JSON `{verdict, reason}`，`verdict ∈ {continue, needs_human, errored}`；**不包含 `done`**。返回 `done` 视为未知 verdict → `errored`（[05 §5.4](05-mechanisms.md)）。
- **映射**：`continue`→CONTINUE（nudge 若启用，否则 NOOP）；`needs_human`→BLOCKED；`errored`→NOOP。
- **限速**：同会话同窗口最多一次；单独超时预算。
- **可选外部适配**：`typesafe`/`systemone` 概率裁判只能作为 `ClassifyFn` 背后的一种模型适配器（`p ≥ threshold` 映射为 verdict），不新增可插拔 Provider、默认关、fail-safe（[08 ADR-025](08-risks-and-decisions.md)）。

## 6. `stop_reason` / `wait_reason` 映射

**`stop_reason` 默认映射**

| `stop_reason` | 含义 | 默认判定 |
| --- | --- | --- |
| `end_turn` | 自然结束 | **不等于完成**；有 open plan→未完成；无 open plan 且 plan 已暴露→交分类器；**没有 `acp_session_complete` 就不判完成** |
| `max_tokens` / `max_turn_requests` | 被截断 | 未完成→CONTINUE（nudge） |
| `refusal` | 拒绝 | 默认 BLOCKED（待人） |
| `cancelled` | 主动停止 | 非完成；默认 NOOP/hold，不自动升级 |
| `error`（v2） | 失败 | BLOCKED |

**`wait_reason` 语义**

| `wait_reason` | 含义 | 默认判定 |
| --- | --- | --- |
| `ask_user` | 向用户提问 | PAUSED（question） |
| `permission` | 等权限审批 | PAUSED（permission，复用 Approval） |
| `channel_reply` | 等通道回复 | WAITING-CHANNEL（hold，可超时升级） |
| `supervision` | 被监督暂停 | 模糊，交分类器 |
| `empty` | 无显式原因 | 模糊，交分类器 |

## 7. 结果与动作

| 结果 | 含义 | 动作 | `escalation.kind` |
| --- | --- | --- | --- |
| **COMPLETED** | 显式声明完成（agent 经 MCP / 人经 API/CLI） | 记录 `supervision.completed`；关闭当前 episode 的 open escalation（`resolution=completed`）；不发 nudge | —（不是 escalation） |
| BLOCKED | 硬阻塞/待人 | `escalate` 并通知 | `blocker` |
| STUCK | 催不动 | `escalate` 并通知 | `heartbeat` |
| PAUSED | 等人/等权限 | `escalate`（permission 复用 Approval） | `question` / `permission` |
| WAITING-CHANNEL | 等通道 | hold；按通道超时策略升级 | —（`channel_reply`） |
| CONTINUE | 没做完、能继续 | nudge（`source=supervision`，受 `max_nudges`/`actions` 约束） | — |
| NOOP | 判不了/无动作 | 只记录指标与审计 | — |

### 7.1 `acp_session_complete` 语义

- **完成声明入口**：`acp_session_complete`（MCP，scope `self`，风险 `low`，无 Approval；对应 API `POST /v1/sessions/{id}/complete`，scope `supervision:*`）。
- **只作用于本会话**：MCP token 绑定 session；越权 404；API 需 `supervision:*`。
- **回合内声明**：声明方在回合内调用时，记录 `completion_pending_turn_id`；该回合以 `succeeded` 结束时应用（写 `completed_at`、发 `supervision.completed`）；回合 `failed/cancelled` 时丢弃 pending，不完成。
- **非回合内声明**：会话为 `waiting/idle` 时立即应用。
- **与 open escalation**：应用完成时关闭当前 episode 的 open escalation（`resolution=completed`）；若 open escalation 是 `permission`（绑定 Approval），返回 `409 approval_pending`，不完成——完成声明不能代替审批。
- **不关闭会话**：完成的是当前监督 episode，不是 `AgentSession`；下一次外部输入开启新 episode。
- **幂等**：同一 `(session_id, episode_id)` 重复调用返回同一完成结果，不重复发事件；新 episode 需新的 `idempotency_key`。

规则：nudge 是可选动作，`enabled=false` 或 `modules.actions` 不含 `nudge` 时不注入（[11 FR-SEN15](11-prd.md)）。

> 本表只列 **park 判定**的结果。回合内的确定性异常（`response_timeout` / `response_duplicate`）另产生 `anomaly.detected`，分别映射 `escalate(blocker)`，以及重复超过 `max_repeats` 后 `escalate(loop)`（[05 §5.3](05-mechanisms.md)、[03 §7](03-domain-model.md)）。

## 8. 去重与防循环

- **签名去重**：同一 `last_report_sig`（相同 `wait_reason` + 相同最后文本）在一个窗口内只评估一次。
- **提醒上限**：`nudge_count ≥ max_nudges` → `escalate(heartbeat)`，不无限催。
- **唯一 open**：同会话最多一个 open escalation；旧的以 `superseded` 关闭。
- **分类器限速**：同会话同窗口最多一次。
- **完成幂等**：同一 episode 只完成一次；重复声明不重复发事件。
- **fail-safe**：分类器/外部 judge 失败 → `errored`/NOOP，不 fail-open。

## 9. 事件与可观测

- 事件：`session.parked`、`supervision.evaluated`、`anomaly.detected`（超时/重复）、`escalation.opened(kind)`、`supervision.nudged(nudge_count)`、`supervision.completed`（`by=agent|human`, `summary?`）、`escalation.resolved(resolution=completed|superseded|...)`。
- 指标：评估次数、各 verdict 计数（continue/needs_human/errored）、NOOP/errored、完成声明次数与来源（`surface=mcp|api`）、升级打开/解决时长、重复升级率、误报率（[07](07-security-ops.md)）。
- 审计：每次判定记录输入摘要（不含敏感原文）、选中的结果与理由；完成声明记录 `surface`、`session_id`、`tool`、`summary`、`result`。

## 10. 不变量与边界

- **K1**：只有 Kernel 能注入 Turn、取消会话、迁移 escalation 状态；Notifier 永不产生这些副作用（[05 §5.12](05-mechanisms.md)）。
- **确定性不被推翻**：分类器的结论不能覆盖超时/重复/硬阻塞等确定性事实。
- **完成归显式声明**：只有 `acp_session_complete`（agent）或 `POST /v1/sessions/{id}/complete`（人）能产生完成；运行时不得从 `end_turn`、plan、分类器或“无动作”推断完成。
- **plan 暴露边界**：未暴露 plan 时，不得据"无 open plan"推断完成；plan 只用于“是否继续”。
- **无 goal**：不假设/不编造 goal 与 open tasks。
- **nudge 可选**：关闭后不注入任何提醒回合，会话保持 parked。
- **MCP 边界**：agent 不能回复自己的 escalation、不能修改 supervision policy；完成声明不能批准 permission（[09 §5.4](09-config-and-mcp.md)、[08 ADR-027](08-risks-and-decisions.md)）。
- **完成不是状态**：`completed` 以 `supervision_state` + 事件表达，不是 `AgentSession.status` 值。

## 11. 验收测试矩阵

| 场景 | 期望结果 | 期望事件/动作 |
| --- | --- | --- |
| `stop_reason=error` | BLOCKED | `escalation.opened(kind=blocker)` |
| `nudge_count=max_nudges` | STUCK | `escalation.opened(kind=heartbeat)` |
| `end_turn` + plan 已暴露 + 无 open plan + 已 nudge | **未完成**；交分类器 | 无 `supervision.completed` |
| `end_turn` + plan 未暴露 | 交分类器（不得推断完成） | 依 verdict |
| agent 调用 `acp_session_complete`（回合成功） | COMPLETED | `supervision.completed`；open escalation `resolution=completed`；不再 nudge |
| agent 调用 `acp_session_complete`（回合失败） | 不完成 | pending 丢弃，无完成事件 |
| 完成时存在 open `permission` escalation | 拒绝 | `409 approval_pending`，不完成 |
| 重复 `acp_session_complete` | 幂等 | 只有一条 `supervision.completed` |
| 完成后新外部输入 | 新 episode | `completed_at` 清空、`nudge_count=0` |
| `max_tokens` / `max_turn_requests` | 未完成 | CONTINUE/nudge（若启用） |
| `wait_reason=ask_user` | PAUSED | `kind=question` |
| `wait_reason=permission` | PAUSED | Approval / `kind=permission` |
| `wait_reason=channel_reply` | WAITING-CHANNEL | hold（可超时升级） |
| 分类器 `continue`，nudge 启用 | CONTINUE | `supervision.nudged` |
| 分类器 `continue`，nudge 关闭 | NOOP | 不注入 |
| 分类器 `needs_human` | BLOCKED | `kind=blocker` |
| 分类器返回 `done` | 视为未知 verdict | `errored`，不动作 |
| 分类器 `errored`/超时 | NOOP | 不动作，指标 +1 |
| 同 `last_report_sig` 重复 tick | 只评估一次 | 无重复升级 |
| 第二次升级产生 | 唯一 open | 旧 `superseded` |

## 12. 开放问题

- `completion_summary` 的长度、脱敏与是否入事件（当前建议 ≤ 2 KiB，只入审计与事件摘要，不入通知）。
- 完成声明是否允许显式“撤销”（当前不支持；新外部输入即开启新 episode）。
- `stop_reason=cancelled` 的默认（NOOP vs hold vs escalate）是否需按产品场景区分？
- `refusal` 默认按 BLOCKED 是否合适，还是应视为“终止但未完成”？
- 是否引入 Hive 的 "talk ≠ work" 信号作为分类器输入/detector（回合结束 + waiting + assistant 承诺动作但本回合无工具调用）？

## 13. 交叉引用

- Sentinel 判定顺序摘要：[05 §5.3](05-mechanisms.md)；分类器契约：[05 §5.4](05-mechanisms.md)。
- 完成声明与 MCP 边界：[09 §5.4/§5.5](09-config-and-mcp.md)、[08 ADR-026/ADR-027](08-risks-and-decisions.md)。
- 会话/回合字段与状态：[03](03-domain-model.md)；`stopReason` v1/v2：[10 §5.3](10-acp-capabilities.md)。
- 需求：[11 FR-SEN2/3/4/8/15/17/18](11-prd.md)。
- 不引入外部 judge 的决策：[08 ADR-025](08-risks-and-decisions.md)。
- 事件与 outbox：[02 §4](02-architecture.md)；指标与 SLO：[07](07-security-ops.md)。
