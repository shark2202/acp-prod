---
type: Product Brief
title: "00 · 产品简报"
description: "问题、用户、价值主张、定位、指标与商业模式"
tags: [product]
status: stable
---

# 00 · 产品简报

## 1. 问题

把 agent 做出 demo 很容易，把 agent 放进真实业务很难。难点不在模型，而在模型外面那圈东西：

- **进程会死。** 每次任务都冷启动一次 agent，首 token 慢、MCP 要重连、上下文要重建。
- **事件进不来。** 业务系统的事件（工单、CI、邮件、聊天）没有标准入口，最后变成“人去群里 @ 一下机器人”。
- **结果出不去。** agent 干完活只能显示在某个聊天窗口里；要发邮件、回 Slack、通知值班，就得为每个出口写一套适配。
- **无人时没人管。** agent 卡住了、问问题了、失败了，没人知道；等人回来，会话已经凉了。
- **不可审计。** 谁在什么时候触发了什么、agent 请求了什么权限、通知发给了谁，散落在日志里。

Hive 在自己的架构里把这些问题解过一遍：单执行原语、事件总线、触发器、通道、发件器、Sentinel。但 Hive 是一套**自带 agent 引擎的本地应用**，它的机制和它的引擎、UI、文件布局耦合在一起。很多团队不想要第二个 agent 引擎，只想要这套“让 agent 在业务里跑起来”的机制。

## 2. 产品主张

**ACP Prod 是一个 headless 的无人托管 agent 治理平台（governance plane for unattended agents）。** 它不实现 agent，只负责让外部 ACP agent：

1. 以**常驻会话**的形式活着；
2. 被 **trigger / webhook / channel / email** 从外部唤醒；
3. 在无人值守时被 **sentinel** 持续监督；
4. 全过程通过 **HTTP API + JSON 配置** 被管理、观察和审计（核心 runtime 无自带特权 UI；`app` 内嵌 WebUI 仅作只读观测台）。

治理面拥有 **ACP** 与 **MCP** 两项能力；**skill / filesystem / bash 由 agent 引擎保障**（平台不代持，只做观测与处置，见 [capability-matrix.md](capability-matrix.md)）。

一句话：**Agent 引擎用别人的，治理用我们的**——平台只管何时唤醒、能否继续、出了事谁负责；界面以 API / MCP 为一等公民，WebUI 只读。

## 3. 目标用户

| 用户 | 场景 | 他们关心什么 |
| --- | --- | --- |
| **平台/后端开发者** | 把编码 agent、运维 agent 接进自己的产品或内部平台 | 稳定 API、可嵌入、多租户、幂等、事件回调、SDK |
| **自动化/运维团队** | 让 agent 接告警、CI、工单、值班群 | Webhook 入口、重试与去重、无人值守升级、审计 |
| **TUI 用户（业务 / 运维 / 开发）** | 在自己惯用的终端 agent（Claude Code / Codex / Pi-Agent）里设计配置、排查、处理升级 | 写 JSON、调 API、看事件流、审批；不需要专用 UI |
| **Agent 自身（通过 MCP）** | 自主创建触发器、Webhook、发件器、通道，声明任务完成 | 稳定的工具契约、最小权限、不能自批高风险动作、不能回复自己的升级或修改监督策略 |

前两类用户以 API（在自己 TUI 里调用 API / 编辑 JSON）为主，TUI 用户以此为操作台，Agent 自身通过 MCP 操作。它们都是**同一控制面的不同客户端**；核心 runtime 不提供特权 UI，`app` 内嵌 WebUI 仅作只读观测台。

## 4. 价值主张

1. **一个协议，多个 agent。** 接 Claude、Codex、Gemini、OpenCode、Pi、Hermes 不需要为每个 CLI 写适配；新增一个 agent 是配置，不是代码。
2. **常驻带来体验差。** 同一会话的多轮对话复用进程与 MCP 连接，短回合延迟显著下降；流式输出、取消、权限请求都在同一条连接上完成。
3. **机制开箱即用。** 定时、Webhook、邮件、聊天通道、无人监督不是“自己拼”，而是产品内置的资源与状态机。
4. **可运营。** 每个机制都有状态、事件、投递记录、重试、死信、审计和用量；出问题能定位到具体回合和具体投递。
5. **三面同权：文件、API、MCP。** 人可以用结构化 JSON 文件声明 senders / triggers / webhooks / channels / sentinel，做代码评审与版本化；也可以经 API 实时操作（通常就在自己的 TUI 里调用）；ACP agent 可以通过注入的 MCP 工具管理自己的机制。三面写同一份资源，不产生“配置漂移”。

## 5. 产品形态

**Headless 治理平台核心；单二进制 App 集成只读 WebUI 与 CLI 交付。**

- 产品核心是一个可执行的服务进程（`acp-prod serve`）加一套 HTTP API；交付形态 `app` 把 runtime、内嵌 WebUI 与 CLI 集成为单二进制；不交付独立 Web 控制台、桌面端或移动端。
- 对外契约收敛为两类入口：**JSON 文件**（声明式配置）+ **HTTP API**（`/v1`，含 WebSocket 双向实时；CLI 是它的薄客户端）。第三方系统用同一套 API；外部事件走 `https://<host>/hooks/{key}`。五个接入面（CLI / API / WS / 文件 / SQLite）的统一契约见 [12-access-plane.md](12-access-plane.md)。
- **客户端以 API / MCP 为一等公民，TUI 是主要操作台**：人在 Claude Code / Codex / Pi-Agent 等终端 agent 里编辑 JSON、调用 API、看事件流；`app` WebUI 只读（看事件流、处理审批与升级、看会话状态），不做配置编辑器。**TUI 与 ACP 共用同一 agent 内核**（同一个 agent 二进制 / adapter），运行时把这个内核变成可常驻、可被事件唤醒、可被 API 驱动的服务，而不是另造一个引擎。
- 声明式配置：工作区有一份人类可编辑的 JSON 配置目录（`triggers.json`、`senders.json`、`webhooks.json`、`channels.json`、`supervision.json` 等），支持 Git 评审、离线编辑与冲突检测。
- MCP：每个 ACP 会话可以注入 `acp_prod` MCP server，agent 用工具自主创建/修改自己的触发器、Webhook、发件器、通道，并在任务完成时用 `acp_session_complete` 显式声明；高风险动作进入人工审批。**升级回复与监督策略修改不暴露给 agent**（防止被监督方自解升级/关闭监督）。
- 可观测性通过 events（WS 主 / SSE 降级 / API）、结构化日志、Prometheus 指标、审计暴露；任何图形界面都只经公开 API，`app` 内嵌 WebUI 只是只读观测台，SDK/第三方可自建；`web` channel 只是默认通知出口，不是控制面。
- 环境隔离：**dev / test / uat / prod 是硬边界**；默认一环境一部署（独立 DB、存储、密钥、config、ingress），配置跨环境提升只走显式 export/apply，运行态不共享。
- **v1 基线：单机模式（参考 Hive）**——一个二进制进程 + **JSON 文件 + SQLite（WAL）** + 本机 ACP agent；零外部依赖，配置以文件为权威，运行时状态、事件、队列、outbox 都落在同一个 SQLite 文件与本地目录。这是默认与首选形态。
- **规模化形态（可选，后置）**——API 无状态多副本 + Postgres + 对象存储 + 若干 runtime worker（每个 worker 托管常驻 agent 进程）+ 独立 ingress；资源与事件语义与单机完全一致，只换存储与拓扑。
- v1 不做桌面端、不做插件市场、不做移动端原生 App、核心不捆绑独立 Web 控制台；`app` 内嵌 WebUI **只读**（看事件流、处理审批与升级、看会话状态），不做配置编辑器——配置以 JSON 文件 / API / MCP 为准。

## 6. 竞争与替代

| 方案 | 它是什么 | 我们的差异 |
| --- | --- | --- |
| Hive | 自带 agent 引擎 + colony + 本地 dashboard | 我们不造引擎，接 ACP；API/多租户/常驻/可运营 |
| 通用 agent 框架 | 帮你写 agent 循环与工具 | 我们不写循环；我们解决循环外面的运行时问题 |
| Workflow/DAG 引擎 | 预定义步骤编排 | 我们不做图编排；agent 自己决定怎么做，我们只管何时唤醒、如何监督 |
| 各家 agent 的托管服务 | 单一厂商、单一 agent | 我们协议中立，一个控制面管多个 agent |

定位可以概括为：**Agent 的“应用服务器”**，而不是 agent 本身。

## 7. 北极星与关键指标

**北极星：无人率（Unattended Ratio）= 1 − 需要任何人工输入的回合 / 总回合。** 它同时衡量"能跑""跑得久""不用人管"。

首版门槛：**无人率 ≥ 80%，审批介入率 ≤ 5%**（定义见 [GLOSSARY.md](../GLOSSARY.md)）。原北极星"每周无人值守回合数"降为规模指标，仅用于容量规划，不再单独作为成功判据。

| 类别 | 指标 | 目标（首个正式版） |
| --- | --- | --- |
| 可靠性 | 回合成功率（非用户取消） | ≥ 95%（按 agent 分维度） |
| 可靠性 | 事件到回合注入成功率 | ≥ 99.9%，重启不丢 |
| 延迟 | 常驻会话首 token p50 | 比冷启动低 ≥ 60% |
| 延迟 | Webhook 接收入口 p99 | ≤ 100 ms（仅接收与入队） |
| 监督 | 升级通知 p95 | ≤ 30 s（从判定到发出） |
| 监督 | 重复升级率 | < 0.1% |
| 运营 | MTTR（会话卡死/进程崩溃） | ≤ 5 min（自动恢复） |
| 体验 | 事件流可交互率（WS 主 / SSE 降级，客户端连接稳定） | ≥ 99.5% |
| 成本 | 单活跃会话内存 | 可配置上限，LRU 回收 |
| 一致性 | 文件/API/MCP 写入收敛到同一资源与 generation | 100%，冲突显式不静默 |
| 热更新 | 配置变更生效延迟（改文件到新 generation 可读） | 单机 ≤ 1 s；规模化 ≤ `poll_interval`，无重启 |
| 自治 | agent 通过 MCP 完成机制自服务的成功率 | ≥ 95%（`mcp:self` 范围内） |

反指标：为了常驻而常驻导致空转成本上升。用 `idle_ttl`、`max_resident_sessions`、LRU 淘汰把空闲成本压到接近零。

## 8. 商业模式（初稿，待验证）

- **自托管 License**：按 workspace / 活跃会话数 / 节点数收费。
- **托管版**：按用量（活跃会话分钟、回合数、发送邮件数、Webhook 投递数）计费，含基础 SLA。
- **企业版**：SSO、审计导出、私有 agent registry、专属 runtime、数据驻留。
- 开源策略：核心运行时与 API 可开源；托管基础设施、企业治理与私有 agent registry 闭源。
- **许可证未定**（MIT / Apache-2.0 / 商业闭源）：属法律决定，是 M2 里程碑的前置；`ee/` 闭源目录边界随许可证一起定，未定之前不对外声明"开源"。

## 9. 首个版本不做什么

- 不做 LLM 调用与工具实现；agent 由用户安装并认证。
- 不做多 agent 协作/colony/tracker；一个会话一个 agent。
- 不做 ACP 远程传输；agent 必须在 runtime 节点本机可启动。
- 不做全功能低代码编排器；触发器只做“定时/事件 → 注入一条任务”。
- 不做邮件营销平台；Sender 是 agent 的出口，不是 campaign 工具（v1 不做批量营销）。
- 不实现 agent 引擎能力：**skill / filesystem / bash 由引擎保障**，平台不代持、不注入（ADR-0001）。
- 不做启发式命令拦截（解码 bash 字符串做拦截不可靠，只制造假安全感；策略只作用于平台拥有的动作，ADR-0002）。
- 不做 agent 分发与 registry（不分发、不签名、不更新 agent，agent 由客户自行安装登录）。

## 10. 验收一句话

> 一个只会写代码的团队，能在一天内把 Claude Code 或 Codex 通过 ACP 接进来，在自己的 TUI 里或用 API 开一个常驻会话，配一个 Webhook 触发器，让 agent 在 CI 失败时自动修复并把结果发到 Slack；这些配置既可以由人改 JSON 文件，也可以由 agent 通过 MCP 自己创建。人不在时，Sentinel 会把卡住的原因发到值班群，值班的人回一句话就能让同一个会话继续。全程不需要专门的 UI。
