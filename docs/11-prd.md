---
type: PRD
title: "11 · ACP Prod Headless API · 单机管理 10 万个 Agent 与自主推进目标的产品需求文档（PRD）"
description: "目标委派、自主恢复、结果验收、资源调度、异常处置、容量验收与 v1 运行时基线"
tags: [requirements]
status: draft
---

# 11 · ACP Prod Headless API · 单机管理 10 万个 Agent 与自主推进目标的产品需求文档（PRD）

**产品目标**　一名操作者通过 API 给出目标、验收条件、权限和预算。在一台机器管理的 10 万个 Agent 中，接到任务的 Agent 应主动选择下一步，遇阻换路，验证结果，直到交付或触及明确边界。用户离线后，工作仍能继续。

**成功标准**　在相同的任务集、时间、成本和人力约束下，最大化无需人工介入且按期通过验收的目标数。运行时长、对话轮数和重试次数只用于诊断。

**评审状态**　Fleet 版需求草案。10 万指可管理、可唤醒的持久身份。并发执行、进程驻留和每日吞吐分别验收。本文没有宣称已达到任何新增容量目标。

## 0. 定位与范围

ACP Prod 通过 ACP 协议驱动同机的外部 Harness。默认交付独立的 Headless 服务。所有 Fleet 操作先定义公开 HTTP API。CLI、自动化脚本和可选 WebUI 使用同一契约。模型推理可以使用外部服务。单机范围覆盖管理服务、调度、进程管理和持久化。

- 首次评审先读 §1 的用户流程、§2 的范围、§7 的指标和 §12 的验收场景。
- Fleet 版用 AU、FL 和 API 编号追踪拟议需求。§3 至 §6 的既有角色、用例、FR 和运行时约束继续作为 v1 基线。新增要求以各节标注的 Fleet 范围为准。
- 草案不改变已发布接口或既有验收结论。评审通过后再同步领域模型、API 契约、追踪矩阵和自动化用例。

| 交付形态 | 发布边界 |
| --- | --- |
| [独立服务](../cmd/server/main.go)，默认 | 只用 Go 构建，无需 WebUI 源码、Node 或静态资源。提供 API、事件流、健康检查和指标 |
| [CLI](../cmd/acp/) 与 [WebUI](../webui/)，可选 | 通过配置指定 API 地址。可单独构建、部署、升级、停止和回滚，不重启服务 |
| [集成包](../app/main.go)，可选 | 复用相同服务和公开接口，额外托管静态资源。前端构建失败不阻断核心发布 |

服务端负责鉴权、筛选、状态、调度、重试和审计。客户端不得依赖服务端文件系统、进程或数据库。独立 WebUI 可通过反向代理访问 API。跨源直连须显式允许受信来源并校验实时连接来源。默认不开放跨域。远程访问使用 TLS，凭据不得打包进静态文件或 URL。

**三个交付面。** Headless 提供业务状态、动作与结果。WebUI 和 [TUI](../cmd/acp-tui/main.go) 是可独立使用的客户端。两者共享资源 ID、权限和审计语义，按各自能力呈现。[跨端验收](../features/genui/README.md) 要求关闭任一客户端后仍可查询原任务，恢复显示不触发重做。

**GenUI 优先。** WebUI 与 TUI 都以用户意图生成整个工作台为目标，包括导航、路由、布局、数据与交互。身份、授权、可信确认与恢复机制由宿主控制。详见 [GenUI 需求与验收](../features/genui/README.md)（已定稿并实现）。这不增加 Headless 服务的前端依赖。

**跨端呈现。** 同一份语义定义可投影到浏览器与终端。TUI 原生渲染受限的 OpenUI Lang 子集，动态组织导航、分区、表单、列表与操作。参见 [终端需求与设计](../features/genui/terminal.md)（已定稿并实现）。

**GenUI 需求追踪。** 应用级需求编号 G01–G10 与终端需求编号 TU01–TU08 的唯一出处分别是 [features/genui/README.md](../features/genui/README.md) 与 [features/genui/terminal.md](../features/genui/terminal.md)；追踪关系由 `scripts/check_traceability.py` 机检。

| 编号 | 目标 | 需求出处 |
| --- | --- | --- |
| G01 | 整个应用可生成 | [features/genui/README.md](../features/genui/README.md) |
| G02 | 可控发布 | [features/genui/README.md](../features/genui/README.md) |
| G03 | 数据与布局独立 | [features/genui/README.md](../features/genui/README.md) |
| G04 | 可信动作 | [features/genui/README.md](../features/genui/README.md) |
| G05 | 持久化和恢复 | [features/genui/README.md](../features/genui/README.md) |
| G06 | 作用域隔离 | [features/genui/README.md](../features/genui/README.md) |
| G07 | 无障碍与退化 | [features/genui/README.md](../features/genui/README.md) |
| G08 | 效率、质量、成本 | [features/genui/README.md](../features/genui/README.md) |
| G09 | 团队模板 | [features/genui/README.md](../features/genui/README.md) |
| G10 | MCP Apps | [features/genui/README.md](../features/genui/README.md) |
| TU01 | 整个工作台可生成 | [features/genui/terminal.md](../features/genui/terminal.md) |
| TU02 | 共享 OpenUI 语义 | [features/genui/terminal.md](../features/genui/terminal.md) |
| TU03 | 适配终端 | [features/genui/terminal.md](../features/genui/terminal.md) |
| TU04 | 安全退化 | [features/genui/terminal.md](../features/genui/terminal.md) |
| TU05 | MCP Apps L1 | [features/genui/terminal.md](../features/genui/terminal.md) |
| TU06 | 两端共同决策 | [features/genui/terminal.md](../features/genui/terminal.md) |
| TU07 | MCP Apps L2 | [features/genui/terminal.md](../features/genui/terminal.md) |
| TU08 | MCP Apps L3 | [features/genui/terminal.md](../features/genui/terminal.md) |

**MCP Apps。** MCP Server 提供应用资源。[WebUI 可选宿主](../webui/docs/02-requirements.md) 负责 HTML 交互与沙箱。TUI 优先展示结构化结果，可由用户显式转交受信浏览器，或使用专用终端适配器。Harness 负责工具选择与调用。Runtime 管理 MCP 配置、凭据及受控路径上的授权与审计，不依赖浏览器。协议转发按需另行设计。ACP Prod 自身对外提供 MCP Apps 属于独立的服务端扩展，不纳入核心交付。

关闭 WebUI 和 TUI 后，无需人工输入的任务必须继续执行。确需人工决定时，仅暂停受影响的动作，保留 API 审批或答复路径。缺少界面不能视为授权。

### 0.1 与其它文档的关系

| 文档 | 角色 | 与本 PRD 的关系 |
| --- | --- | --- |
| [00-product-brief.md](00-product-brief.md) | 问题、定位、商业模式 | PRD 的上游叙事；本文把它落成可验收需求 |
| [01-hive-reference.md](01-hive-reference.md) | 继承/改造/不移植 | 约束来源 |
| [02-architecture.md](02-architecture.md) | 分层、常驻监督器、事件总线、热更新、部署 | 技术实现依据 |
| [03-domain-model.md](03-domain-model.md) | 资源、状态机、不变量 | 数据契约依据 |
| [04-api-contract.md](04-api-contract.md) | `/v1` 端点与通用约定 | API 需求的可校验契约 |
| [05-mechanisms.md](05-mechanisms.md) | trigger/webhook/sender/channel/sentinel 设计 | 机制需求的实现依据 |
| [06-roadmap.md](06-roadmap.md) | M0–M5 里程碑 | 本文 §8 的发布映射 |
| [07-security-ops.md](07-security-ops.md) | 威胁模型、SLO、容量、runbook | NFR 与验收依据 |
| [08-risks-and-decisions.md](08-risks-and-decisions.md) | ADR、风险、开放问题 | 决策依据 |
| [09-config-and-mcp.md](09-config-and-mcp.md) | 文件面、MCP 面、三面一致性 | 配置/MCP 需求依据 |
| [10-acp-capabilities.md](10-acp-capabilities.md) | ACP 协议能力与边界 | 能力需求与版本策略依据 |
| [12-access-plane.md](12-access-plane.md) | 五种接入面 | 接入需求的实现依据 |
| [13-cfg-dfg.md](13-cfg-dfg.md) | 控制流图 / 数据流图 | 行为与数据的可验证模型 |
| [14-config-reference.md](14-config-reference.md) | 配置项与环境变量全量清单 | 配置/部署需求的可校验清单 |
| [15-pause-vs-done.md](15-pause-vs-done.md) | 暂停 / 完成判定 | Sentinel 需求与验收依据 |
| [16-cli-reference.md](16-cli-reference.md) | CLI 全量参考 | CLI 需求与脚本约定 |
| [17-interface-catalog.md](17-interface-catalog.md) | 接口与端口全量目录 | 形式化状态、签名与缺口 |
| [contracts/](../contracts/) | OpenAPI / schema / 事件 / 错误 / MCP 目录 | 契约的可执行子集 |

### 0.2 术语

`Session`（常驻会话）≠ `Turn`（一次回合）≠ `Agent`（注册定义）。`Sender` 是出站投递端点（email / webhook），`Message` 是经它发出的消息。`Environment`（dev/test/uat/prod）是**硬隔离边界**。`generation` 是声明式资源的单调版本号。`surface` 是写入来源（`file / api / mcp / cli / ws`，DB 不作为业务写入面）。

## 1. 产品概述

### 1.1 用户把目标交出去之后

负责人下班前通过 API 提交一个目标，要求次日 9 点前核对 100 个项目的构建结果，交付可追溯的异常清单。允许读取构建日志和使用已批准的镜像，禁止修改项目和对外发送消息。验收规则要求覆盖全部项目，每个结论都能定位到原始记录。

Agent 先列出待核对项目。一个日志源限流时，它继续处理其他项目，到期后再试。另一个项目缺少访问权限时，它先查授权镜像。仍无法取得记录，就提交一项具体的权限请求，同时完成其余工作。负责人无需逐轮发送“继续”。

验收程序发现两条结论缺少证据，Agent 只补这两条。只有 99 个项目可核实时，系统保留部分成果并明确标注缺口。权限获批后自动补齐并重新验收。超过期限仍缺一项就记录逾期，不能把部分报告算成成功。

外部 Harness 负责推理、规划和工具选择。ACP Prod 保存目标与进度，分配执行资源，在依赖恢复时唤醒 Agent，并执行权限、预算和验收规则。没有进程常驻时，这些责任依然有效。

### 1.2 哪些对象需要独立管理

| 对象 | 用户关心的问题 | 生命周期与约束 |
| --- | --- | --- |
| Goal | 交付什么 | 记录目标、验收规则版本、截止时间、预算和负责人。一个目标可包含多个任务，最终只计一次成果 |
| Agent | 谁负责 | 稳定 ID 关联负责人、模板版本、工作目录、权限与预算。进程退出后保留身份 |
| Fleet | 对谁批量操作 | 同一工作空间和环境内的管理集合。动态筛选在提交时冻结成员，按 ID 去重 |
| Harness | 用什么执行 | 外部 ACP 程序及版本。记录启动、恢复、取消能力和进程占用 |
| Session 与 Turn | 在哪段上下文中执行 | 会话容纳多轮输入。释放进程后保留恢复能力说明和上下文引用 |
| Batch | 这次操作涉及谁 | 保存目标快照、操作者、操作参数和逐项结果 |
| Task 与 Run | 要做什么，试过几次 | 一个任务对应一个目标 Agent。每次重试新建 Run，保留原 Task ID 和历史 |

Fleet 只定义管理范围。成员之间默认不能读取彼此的文件、密钥或会话。需要隔离不可信程序时，部署方必须提供操作系统级隔离。协作看板和自主分工另见 [Agent Groups 草案](../features/agent-groups/README.md)。

### 1.3 核心成功指标

按提交时冻结的根目标 ID 计数。目标必须在截止前通过预先指定的验收，且提交后无人提供提示、审批、修复或人工重启，才计入自主完成数。一次人工干预涉及多个目标时，分别标记所有受影响目标。拆分任务、换 Harness、重试和重复验收都不能增加计数。

容量与自主性分开验收。10 万身份每天跑一次固定脚本可以证明调度规模，无法证明 Agent 遇到意外会自行解决。具体测试见 §7.1 和 §7.2。

## 2. 目标与非目标

### 2.1 产品目标

Fleet 首版必须支持目标委派、无人值守推进、受控恢复和结果验收。批量管理与调度为这些操作提供容量。具体门槛见 §7。首版不承诺 10 万进程同时驻留、10 万任务同步执行、分布式高可用或跨供应商无损迁移上下文。

以下 G1 至 G7 保留为 v1 运行时目标。

| # | 目标 | 可度量的结果 |
| --- | --- | --- |
| G1 | 一个协议接多个 agent | ≥ 3 个真实 ACP agent 完成 E2E，能力差异在 API/SDK 可见 |
| G2 | 常驻带来体验差 | 短回合首 token p50 比冷启动低 ≥ 60% |
| G3 | 外部事件可靠唤醒 | 事件→回合注入成功率 ≥ 99.9%，重启不丢、不重复执行 |
| G4 | 无人值守可运营 | park → 升级 → 人回复 → 同一会话续跑；重复升级 < 0.1% |
| G5 | 三面同源不漂移 | 文件/API/MCP/CLI 写入收敛到同一资源与 generation，冲突显式 |
| G6 | 可接入、可脚本化 | CLI/SDK/WS 都是薄客户端，同一契约测试驱动 |
| G7 | 单机零依赖可跑通 | 一个二进制 + JSON 文件 + SQLite 跑通全部机制 |

### 2.2 非目标（v1 明确不做）

- 不做通用 agent 框架、不做 workflow/DAG 编排引擎。
- 不实现 LLM 循环、工具执行、记忆、RAG、规划器（归 ACP agent）。
- 不做 colony / worker / tracker / 多 agent 对等协作（ACP 只有父子子会话，见 10 §14）。
- 不做 ACP 远程传输（stdio 基线；Agent 与 supervisor 同机）。
- 核心服务不依赖 WebUI、浏览器或前端登录会话。`web` channel 只是通知出口，不是控制面。
- 不承诺 OS 级沙箱；ACP 权限是 `session/request_permission` 审批边界，不是安全容器；作为 Client 禁用 `fs/*` / `terminal/*` 客户端方法与 ACP 认证方法。
- 文件面 v1 只支持严格 JSON（不支持 YAML/TOML）；文件不承载运行时事实。
- 不做邮件营销 / campaign；Sender 是 agent 的出站出口，不是营销工具。
- 不把 SQLite 当公共接口；不提供任意文件同步守护进程。

## 3. 用户、角色与权限

### 3.1 用户画像

| 用户 | 场景 | 关心 |
| --- | --- | --- |
| 平台/后端开发者 | 把编码/运维 agent 嵌进产品或内部平台 | 稳定 API、可嵌入、多租户、幂等、回调、SDK |
| 自动化/运维团队 | 让 agent 接告警、CI、工单、值班群 | Webhook 入口、重试去重、无人值守升级、审计 |
| Agent 工具厂商 | 把 ACP agent 分发到更多场景 | 一个协议接入、能力诚实暴露、可观测 |
| TUI/CLI 用户 | 在 Claude Code / Codex / Pi-Agent 里设计与排障 | 写 JSON、调 API、看事件、审批 |
| Agent 自身（MCP） | 自主管理自己的机制、声明任务完成 | 稳定工具契约、最小权限、不能自批高风险动作、不能回复自己的升级或修改监督策略 |

### 3.2 角色与权限

角色 `owner / admin / operator / viewer`（03 §2）；MCP 预设 `mcp:self / mcp:operator / mcp:admin`（09 §5.4）。对外 ID 与内部 `session_id` 解耦；跨租户、跨环境一律 **404**（不泄露存在性）。

## 4. 核心用例

每个用例给：主流程、失败/边界、验收。编号 `UC-n`，被 §5 的 FR 引用。

### UC-1 常驻会话完成多轮对话

- **主流程**：注册 agent → `POST /v1/sessions` → 握手 `initialize + session/new` → `POST .../turns` 返回 202 → WS/SSE 流式收到 `turn.started / output.delta / tool.* / turn.completed` → 再发一回合复用同一进程。
- **失败/边界**：握手失败 → `failed` + 明确错误；队列满 → `429 queue_full`；取消 → `cancelled` + 剩余队列保留；崩溃 → 退避重启，下一次输入 resume。
- **验收**：见 FR-S1–S9、FR-T1–T6、FR-E1–E5。

### UC-2 外部事件唤醒并修复 CI

- **主流程**：外部系统签名 `POST /hooks/{key}` → 202 `accepted` → delivery 持久化 → 匹配 trigger → 注入回合 → agent 修复 → 结果经 Sender(email/webhook) 送出。
- **失败/边界**：错签/过期 401；重复 202 `duplicate`；无匹配 202 `no_match`；body 超限 413；目标私网拒绝。
- **验收**：FR-W1–W8、FR-TR1–TR7、FR-SND1–SND9。

### UC-3 无人值守卡住被升级并续跑

- **主流程**：回合以 `ask_user` 结束 → `session.parked` → 评估（确定性优先）→ Escalation → Notifier(inbox/callback) → 人回复 → 注入新回合 → `escalation.resolved`。
- **失败/边界**：分类器坏 JSON → 不动作、指标 +1，确定性路径仍工作；通知失败 → 记录仍 open + 重试；会话已回收 → resume，失败则明确报错。
- **验收**：FR-SEN1–SEN10。

### UC-4 三种方式改同一份配置

- **主流程**：人改 `triggers.json` → 500ms 内生效；或 `PATCH /v1/triggers/{id}`；或 agent 用 `acp_trigger_update`。三者写同一资源、同一 generation、同一事件、同一审计（`surface` 不同）。
- **失败/边界**：文件非法 → 整份拒绝、保留最后良好配置；并发冲突 → 409 `config_conflict`、两版都保留、`resolve` 收敛；运行中回合不被撕裂（安全点）。
- **验收**：FR-CFG1–CFG12。

### UC-5 审批高风险动作

- **主流程**：agent 发 `session/request_permission` → Approval 资源 → 默认策略或人工 `decide` → allow/deny → 工具继续或拒绝。
- **失败/边界**：无人值守未批 → 超时 deny；迟到批准不能授权新操作；agent 不能自批（MCP 无 `decide`）。
- **验收**：FR-A1–A5、FR-MCP5。

### UC-6 运维排障与恢复

- **主流程**：CLI `acp-prod sessions ls` / `events tail` / `escalations ls` → 定位问题 → `turns cancel` → 必要时 `db backup` / `db check`。
- **失败/边界**：数据库故障 → API 快速失败 503 + `retry_after`、supervisor 停止领取；恢复后 outbox 重放、幂等防重复。
- **验收**：FR-OPS1–OPS5、FR-CLI1–CLI6。

### UC-7 跨环境安全提升

- **主流程**：dev 配置 `config/export` → 目标环境 `config/apply --dry-run` 看 diff → `config/apply` 原子生效；运行态不提升。
- **失败/边界**：dev key 访问 prod → 404；端点 key/密钥/ingress 分环境。
- **验收**：FR-ENV1–ENV5。

### UC-8 Agent 通过 MCP 自服务

- **主流程**：`session/new` 注入 `acp_prod` MCP（scoped token）→ agent `acp_whoami` → 创建自己的 trigger + webhook endpoint → 当前任务完成时调用 `acp_session_complete` 声明完成；高风险动作进审批。
- **失败/边界**：`mcp:self` 调用发件器/发消息 → 403；`mcp:self` 修改 supervision policy → 403；`acp_escalation_reply` 不存在（`-32601`）；大量创建/删除 → 限流降级只读；工具返回不含 secret/内部路径/跨租户数据。
- **验收**：FR-MCP1–MCP7。

### UC-8a 无人值守推进目标

用户提交目标后立即断开连接。Agent 能做的工作继续执行。依赖未就绪时，服务记录等待条件、下一次检查时间和最晚等待时间。用户重新连接后，通过目标 ID 查到已验证成果、剩余缺口、下一步、已用预算和需要自己决定的事项。

启用 P1 协作能力后，Agent 可在授权集合内委派有独立交付条件的子任务。子任务只能继承更窄或相同的权限、截止时间和剩余预算。父目标负责汇总并重新验收。单 Agent 路径无需启用协作组。

### UC-9 单人操作 10 万个 Agent

| API 查询视图 | 默认回答的问题 | 操作与反馈 |
| --- | --- | --- |
| 总览 | 哪些工作可能逾期 | 展示到期任务、最长排队时间、可用槽位、预算余额和待决事件。返回可复用的筛选条件 |
| Agent 清单 | 此次会影响谁 | 按集合、模板、状态、成本和最近活动筛选。区分本页选择与全部匹配，预览排除项 |
| 批次详情 | 派发后发生了什么 | 进度按任务计数，显示数据更新时间。支持取消未开始项、导出结果、只重试失败项 |
| Agent 详情 | 为什么没有结果 | 并列显示身份状态、任务状态、进程状态，链接到会话、错误、成本和审计记录 |
| 收件箱 | 哪些决定必须由人做 | 按影响范围与截止时间排序。展示共同原因、样本、建议动作、权限范围与恢复进度 |

空列表区分无数据、无权限和筛选无匹配。实时连接断开时保留最后快照并标明过期，重连后按游标补齐或重取快照。客户端只订阅当前视图需要的数据。

## 5. 功能需求（FR）

### 5.0 Fleet 版需求与验收条件

P0 阻断首版发布。P1 单独验收，未通过时不得对外承诺对应能力。所有写操作沿用 §3 的授权规则，默认拒绝越权目标。

| 编号 | 优先级 | 用户能力 | 可观察的验收条件 |
| --- | --- | --- | --- |
| AU01 | P0 | 一次提交完整目标 | 记录预期成果、验收规则、允许和禁止动作、预算上限、期限与取消方式。缺少必要条件时返回具体缺项，禁止静默放宽 |
| AU02 | P0 | 无人提示也能继续 | 每个未结束目标必须能查询到运行中的任务、已排队的下一步、有效唤醒条件或具体阻塞原因。普通回合结束不能让目标无期限停住 |
| AU03 | P0 | 遇阻仍推进其他工作 | 优先查已有资料、尝试授权替代方案、处理独立子任务。暂时故障按退避时间重试，权限拒绝不能换身份绕过 |
| AU04 | P0 | 识别停滞 | 接受新证据、消除缺口或通过检查才更新有效进度。重复输出不刷新进度。达到策略规定的无进展次数时停止同一路径，换路或升级 |
| AU05 | P0 | 只向人请求必要决定 | 升级包含缺口、已尝试方案、可选动作、推荐方案和超时后果。同一阻塞只保留一项有效请求。回复后自动续跑，拒绝或超时不视为批准 |
| AU06 | P0 | 先验收再计完成 | 保存产物引用、检查器版本、逐项结果和失败证据。未通过时在剩余额度内修正再验。无自动检查器时转人工验收，不能计为自主完成 |
| AU07 | P0 | 及时停下 | 取消、硬预算耗尽或到期后禁止新派发和自动唤醒，撤销未执行的委派，处理在途取消并保留部分结果。外部效果不明时按 FL07 对账 |
| AU08 | P1 | 受控委派 | 限制委派深度与子任务数，拒绝循环委派。并行子任务共享根目标额度，禁止分别花掉同一笔余额 |
| FL01 | P0 | 用版本化模板批量建档 | 导入前列出重复 ID、无效配置和权限错误。重复提交同一导入不增加身份，逐行可下载错误 |
| FL02 | P0 | 跨页选择并批量派发 | 预览目标数、预计费用范围、最早和最晚完成估计。缺少估价依据时显示未知。确认后冻结清单，刷新或重复提交返回同一批次 |
| FL03 | P0 | 控制运行规模 | 启动前预留进程、执行槽和预算。任一不足则显示具体排队原因。空闲回收不能代替启动前检查 |
| FL04 | P0 | 让不同集合共享机器 | 每个集合可设权重和并发上限。饱和时保留交互额度。两个同权集合持续积压且任务等长时，连续 10 分钟各得普通槽位时间的 45% 至 55% |
| FL05 | P0 | 暂停、取消和恢复 | 暂停确认后禁止新启动，已运行任务默认继续。取消运行中任务需另行确认，超时显示待核实。恢复前重新校验权限、预算和版本 |
| FL06 | P0 | 从崩溃中恢复 | 已接收任务先持久化再确认。重启后核对未完成 Run。支持恢复时续接原会话，否则显示原因和新建会话选项 |
| FL07 | P0 | 避免重复外部操作 | 同键同参返回原任务，同键异参拒绝。邮件等外部动作结果未知时阻止自动重放，人工对账后记录处置依据 |
| FL08 | P0 | 合并故障并分批恢复 | 同环境、同权限范围、同依赖和同错误原因合并为一个事件。保留逐项证据。抽样恢复失败时停止扩大范围 |
| FL09 | P0 | 控制费用和审批风险 | 按工作空间、集合、身份逐级检查预算，预留后结算。无计价依据时按回合数限额，要求硬金额上限时拒绝无法估价的执行。审批不得超出原请求 |
| FL10 | P0 | 核对结果和责任 | 批次总数等于未结束、成功、失败、取消、待核实之和。重试不增加分母。授权撤销后未启动项记录拒绝原因，历史记录保留 |
| FL11 | P1 | 灰度升级 Harness | 固定版本，先试运行 1%，失败即停止扩散。回滚只影响后续启动，不覆盖已完成结果 |
| FL12 | P1 | 扩大计划和历史容量 | 100 万条计划和 1 亿条历史事件下重跑查询测试。归档前后抽查同一批次，结果、审计引用和权限一致 |

**状态规则**　Agent 可以启用、暂停或归档。只有启用的身份可开始新任务。任务从排队进入执行，可等待审批或重试。等待期间能否释放进程由 Harness 恢复能力决定。进程退出本身不能证明任务成功。待核实项只允许经授权的对账操作解除。

**存量兼容**　升级前导出会话、配置和身份映射。原有会话 ID、事件游标和 API 调用保持有效。无法判定归属时列入待认领清单，禁止自动批量派发。回滚前停止新派发并核对未结束任务。



优先级：**P0** = GA 必须；**P1** = GA 应有；**P2** = GA 之后。里程碑见 §8。每条 FR 给验收要点。

#### 目标状态与完成依据

目标从已接收到推进中。仍有独立工作可做时，单项阻塞不改变整个目标的推进状态。全部路径受阻时，进入等待依赖或等待决策。信号到达后按目标版本去重唤醒，重新检查授权与余额。进程重启后从持久记录恢复，不能重置等待期限或重试额度。

Agent 声明交付后进入验收中。FR-SEN18 的完成声明只结束当前会话监督周期。运行时依据事先绑定的外部检查器或授权验收人给出的结果判定目标。Agent 无权修改自己的验收规则或批准自己的请求。检查器不可用时保留待验收状态并按期限重试。

通过验收后目标进入已通过。验收失败且仍有可行路径时，创建关联原目标的新任务继续修正。路径耗尽、到期、预算耗尽和主动取消分别记录终止原因。终止后如需重新授权执行，保留原记录和根目标关联。

#### Fleet 接口与发布边界

[API01 至 API08 提案](../features/fleet/api-proposal.md) 保留全部 P0 接口、权限和异步验收要求。路径评审通过后再进入 v1 契约与实现。评审依据见 [五年架构草案](../features/fleet/architecture.md)。现行验收矩阵覆盖 v1 FR，不代表 Fleet 已通过。

### 5.1 常驻 ACP 会话（FR-S）

| ID | 需求 | 优先级 | 里程碑 | 验收要点 |
| --- | --- | --- | --- | --- |
| FR-S1 | 一个 AgentSession 对应一个常驻 agent 进程，由单一 supervisor 持有 | P0 | M1 | 同一会话同时只有一个持有者；进程数与会话数对应 |
| FR-S2 | 通过 stdio NDJSON JSON-RPC 通信；stderr 有界日志 | P0 | M1 | 分帧正确；超大帧/EOF 不崩；stderr 不污染协议 |
| FR-S3 | 会话生命周期 `provisioning/idle/running/waiting/suspended/failed/closed` | P0 | M1 | 状态转换符合 02 §3.1；`wait_reason` 可见 |
| FR-S4 | 空闲回收、最大生命周期、LRU、`max_resident_sessions` | P0 | M1 | 回收不删会话；下次输入触发 resume |
| FR-S5 | 恢复语义：**优先 `session/resume`**（v1/v2 皆支持）；仅当不支持时回退 `session/load`（v1）；都不可用则**明确失败** | P0 | M1 | 绝不静默新建“看起来一样”的会话；`session.resume_failed` 可见 |
| FR-S6 | 崩溃退避重启；优雅停机排空；无孤儿进程 | P0 | M1 | 杀进程组；节点重启后恢复或明确失败 |
| FR-S7 | ACP 版本协商与能力门控（v1 稳定 + v2 Preview） | P0 | M1 | 按连接选版本；未知字段/枚举安全忽略；两套契约测试 |
| FR-S8 | 会话 model/config option 可经 `session/set_config_option` 设置 | P1 | M1 | 不支持的选项 agent 仍能工作 |
| FR-S9 | 作为 ACP Client **禁用全部 `fs/*` / `terminal/*` 客户端方法与 ACP 认证方法**（`authenticate` / `auth/login` / `logout` / `auth/logout`）；不声明 `fs.*` / `terminal` / `auth.terminal` 能力，请求返回 `-32601` | P0 | M1 | 请求被拒返回 `-32601`；凭据经 env / `secret_ref`；认证型 agent 明确失败 |

### 5.2 回合与队列（FR-T）

| ID | 需求 | 优先级 | 里程碑 | 验收要点 |
| --- | --- | --- | --- | --- |
| FR-T1 | 所有机制最终都调用同一条“注入回合”路径（单执行原语） | P0 | M1 | 无第二套执行路径；`source` 可区分 |
| FR-T2 | 每会话 FIFO 队列、单活跃回合、有界深度（默认 32） | P0 | M1 | 超限 `429 queue_full`；不并发执行两回合 |
| FR-T3 | `POST turns` 返回 `202 + turn_id`；结果经 WS/SSE/查询/回调获得 | P0 | M1 | 202 只表示入队；每资源有终态 |
| FR-T4 | 取消与超时：`cancel_grace` 后杀进程组；`turn_timeout` 到点 cancel | P0 | M1 | 取消保留队列其余条目；事件可见 |
| FR-T5 | 回合幂等：`(session_id, idempotency_key)` 唯一，24h 内重放同一 turn | P0 | M1 | 相同 key 同 body 返回原 turn；不同 body 409 |
| FR-T6 | 回合记录 stop_reason / usage / error / trace_id | P0 | M1 | v1 五类 stop reason；v2 含 `error`；可查询 |

### 5.3 事件、实时流与订阅（FR-E）

| ID | 需求 | 优先级 | 里程碑 | 验收要点 |
| --- | --- | --- | --- | --- |
| FR-E1 | 事件追加写，workspace 内 `seq` 单调；会话内子序列连续 | P0 | M0 | `(workspace_id, seq)` 唯一；`id` 为 `evt_` |
| FR-E2 | WS 双向实时绑定为主通道；SSE 为单向降级；二者共用事件日志与游标 | P0 | M1 | WS 多会话多路复用；SSE 支持 `Last-Event-ID` |
| FR-E3 | 断线续传：WS `resume_from`/`ack`；SSE `Last-Event-ID`；超出窗口给 `resync` | P0 | M1 | 不重不漏（按 `event.id` 去重）；缺口显式 |
| FR-E4 | 每连接/每会话/每客户端有界缓冲；慢消费者显式 `lag`/`resync`，绝不阻塞写者 | P0 | M1 | 缓冲上限可配；溢出有事件 |
| FR-E5 | 事件过滤（类型前缀、会话、debug 需管理员）；事件不携带密钥/完整环境变量 | P0 | M1 | debug 需 `admin:*`；脱敏检查 |

### 5.4 权限审批（FR-A）

| ID | 需求 | 优先级 | 里程碑 | 验收要点 |
| --- | --- | --- | --- | --- |
| FR-A1 | `session/request_permission` 变为 Approval 资源（`kind=permission`） | P0 | M1 | 含工具、参数摘要、风险、原始请求引用 |
| FR-A2 | 默认策略：`approve-reads`；非交互无人值守默认 deny/fail closed | P0 | M1 | 读自动批准；写/执行需审批 |
| FR-A3 | 审批超时默认 5min 按 deny；回合结束撤销未决；迟到批准无效 | P0 | M1 | 不授权新操作；事件可见 |
| FR-A4 | 审批由人工或策略决定；调用 `turns` 的模型不能自批 | P0 | M1 | MCP 不暴露 decide |
| FR-A5 | 审批决定可带 `remember` 规则（per-tool 白/黑名单） | P1 | M1 | 规则生效范围可见、可撤销 |

### 5.5 Trigger（FR-TR）

| ID | 需求 | 优先级 | 里程碑 | 验收要点 |
| --- | --- | --- | --- | --- |
| FR-TR1 | `type=schedule\|webhook\|manual` 三种；API/文件/MCP 均可管理 | P0 | M2 | 无隐藏创建路径 |
| FR-TR2 | cron 统一 UTC（5/6/7 字段）；interval > 0；`at` 为 UTC 到秒的未来时间点；`delay` 为 `1s–365d`，提交时物化；四者互斥；timezone 仅展示 | P0 | M2 | 夏令时无歧义；非法 schedule 422 |
| FR-TR3 | 并发策略 `queue/skip/replace`；错过策略 `skip/run_once/run_all`（`at`/`delay` 仅 `skip/run_once`） | P0 | M2 | 会话忙按策略；补跑有上限（默认 1，封顶 10） |
| FR-TR4 | `one_shot` / `at` / `delay` 执行后自动 completed；`delay` 不因重启或重复 apply 重算；`max_runs`/`expires_at` 到点停用 | P0 | M2 | 事件可见；`next_run_at`/`scheduled_for` 稳定 |
| FR-TR5 | 注入格式含来源、时间、payload，`source=trigger`；模板只做字符串替换 | P0 | M2 | 不执行表达式/代码；payload 超限截断 + 引用 |
| FR-TR6 | `POST .../run` 手动执行可带一次性 payload | P0 | M2 | 文件面不支持 run（避免手滑） |
| FR-TR7 | 列表返回 `next_run_at/scheduled_for/last_run_at/run_count/last_error/completed` | P0 | M2 | 文件/API/MCP 三面列表返回这 6 个字段且取值逐字段一致 |

### 5.6 Webhook（FR-W）

| ID | 需求 | 优先级 | 里程碑 | 验收要点 |
| --- | --- | --- | --- | --- |
| FR-W1 | WebhookEndpoint 独立资源，key 32 bytes 随机，secret 只返回一次 | P0 | M2 | 不区分“不存在/停用”（404） |
| FR-W2 | 强制 HMAC-SHA256 + 时间戳 ±5min；常量时间比较 | P0 | M2 | 错签/过期 401 |
| FR-W3 | 去重键优先级 `X-ACP-Delivery > Idempotency-Key > body sha256`，默认 24h | P0 | M2 | 重复返回原 delivery，status=duplicate |
| FR-W4 | Ingress 顺序：限流 → body 上限 → 时间戳 → HMAC → 去重 → 持久化 → 匹配 → 入队 → 202 | P0 | M2 | ingress 不调用 agent；p99 < 100ms |
| FR-W5 | 一个 endpoint 扇出多个 trigger（endpoint+method+JSONPath 条件） | P0 | M2 | 显式匹配不互相覆盖 |
| FR-W6 | Delivery 生命周期 `received/verified/rejected/duplicate/matched/no_match/failed` | P0 | M2 | `no_match` 非错误，可事后重放 |
| FR-W7 | 重放：重新匹配并注入，不重新验签；新 `run_id` 沿用 `delivery_id` | P0 | M2 | 仅 `webhooks:write` 可重放，记审计 |
| FR-W8 | secret 轮换双密钥窗口；`endpoint_key` 轮换立即 404 | P0 | M2 | `grace` 内旧 secret 仍可验签 |

### 5.7 Sender / Message（FR-SND）

| ID | 需求 | 优先级 | 里程碑 | 验收要点 |
| --- | --- | --- | --- | --- |
| FR-SND1 | Sender 是出站投递抽象：`type=email\|webhook`；Message `kind` 一致 | P0 | M4 | kind≠type 在 API/MCP 层拒绝 |
| FR-SND2 | email：SMTP/ESP；`/verify` 返回 SPF/DKIM/DMARC 域名记录检查；可接收回复 | P0 | M4 | 未验证 sender 不能启用 |
| FR-SND3 | webhook：固定 HTTPS URL、签名、timeout、重试、SSRF 拒绝 | P0 | M4 | URL 不可原地改；私网默认拒绝；不跟随重定向 |
| FR-SND4 | 发送前事务性 reserve：抑制(email)/URL 策略(webhook)/幂等/日配额/可用性 | P0 | M4 | 失败 `suppressed/duplicate/quota_exceeded` 不投递，释放配额 |
| FR-SND5 | 状态机 `accepted/reserved/sending/sent/delivered/retrying/failed/...` | P0 | M4 | 每 Message 有终态；attempts 可查 |
| FR-SND6 | 重试仅对 `timeout/5xx/429`；耗尽进死信可 `replay` | P0 | M4 | 4xx（除 429）不重试；响应体有界且不可信 |
| FR-SND7 | email 回复经 provider webhook / IMAP，用 conversation token 接回会话 | P0 | M4 | 找不到 token → `unrouted` 队列可关联，不丢弃 |
| FR-SND8 | 配额 fail closed；无可用 sender 明确报错 | P0 | M4 | 不静默换身份/地址 |
| FR-SND9 | 抑制名单仅作用 email 地址；只有 `manual` 可 API 移除 | P0 | M4 | webhook 的“抑制”是出站策略，不是名单 |

### 5.8 Channel（FR-C）

| ID | 需求 | 优先级 | 里程碑 | 验收要点 |
| --- | --- | --- | --- | --- |
| FR-C1 | Channel 是模块（builtin/source/process）；`process` 形态 Host↔模块用 `acp-channel/1` JSON-RPC | P0 | M4 | `process` 崩溃只影响自身 |
| FR-C2 | 入站归一 `channel.inbound`，去重 `(binding_id, platform_message_id)` | P0 | M4 | 重复不注入；allowlist 外拒绝 |
| FR-C3 | 出站归一 5 类 `message/question/error/files/idle`，每绑定有序有界队列 | P0 | M4 | 慢插件不阻塞 agent；溢出 `seq` 缺口事件 |
| FR-C4 | 一个平台目标同一时刻只绑定一个会话 | P0 | M4 | 重复绑定替换旧绑定并审计 |
| FR-C5 | 单向通道必须显式标记，不能作为 Sentinel 回复入口 | P0 | M4 | 验收含真实入站 |
| FR-C6 | 至少 Telegram / Slack 其一双向 E2E；出站不带内部 session_id | P0 | M4 | Telegram/Slack 集成已移除（国内不可用）；FR-C6 书面豁免，不冒充 PASS |
| FR-C7 | 凭据经 env/临时文件注入，不进 argv；自定义插件仅管理员 | P1 | M4 | 最小权限运行 |
| FR-C8 | Channel 模块化：manifest + `acp-channel/1`、能力/协议协商、安全点热更新、builtin/source/process 三形态、失败域仅本通道 | P0 | M4 | `process` 崩溃不影响其他通道/会话；不兼容即 `failed` |

> 2026-12-06 产品决定：Telegram/Slack 在国内不可用，两个 connector 已移除；FR-C6 保持 GAP 并登记书面豁免，不冒充 PASS。

### 5.9 Sentinel / 监督 / 异常识别（FR-SEN）

| ID | 需求 | 优先级 | 里程碑 | 验收要点 |
| --- | --- | --- | --- | --- |
| FR-SEN1 | SupervisionPolicy per session，默认关闭，显式开启 | P0 | M3 | 字段符合 03 §7 / schema |
| FR-SEN2 | park 检测：`status=waiting` + `wait_reason` + 空闲阈值 | P0 | M3 | 非事件回调，轮询评估 |
| FR-SEN3 | 判定顺序确定性优先：硬阻塞→预算→`response_duplicate`（loop breaker）→分类器 | P0 | M3 | 分类器失败时确定性路径仍工作 |
| FR-SEN4 | 分类器严格 JSON 枚举输出 `continue / needs_human / errored`（**不含 `done`**）；失败记 `errored`，**不**当作 continue | P0 | M3 | 限速同会话同窗口一次；返回 `done` 按未知 verdict 处理 |
| FR-SEN5 | Escalation 持久化、token、状态机、同会话唯一 open；旧升级 `superseded` | P0 | M3 | 重启后未解决升级仍在 |
| FR-SEN6 | Notifier registry：默认 `inbox+callback`；email/channel 后接 | P0 | M3/M4 | 至少一个成功即 `awaiting_reply`；通知失败不回滚升级 |
| FR-SEN7 | 回复解析优先级 token→唯一 open→thread→丢弃；allowlist；resume | P0 | M3 | resume 失败明确报错，不静默新建 |
| FR-SEN8 | 持久化 `held/nudge_count/last_report_sig/completed_at/completed_by`；同签名窗口内只评估一次；完成幂等、新外部回合开启新 episode | P0 | M3 | 重启不重复升级/不重复通知/不重复完成 |
| FR-SEN9 | 内建 `response_timeout`：首 token 与整回合阈值（默认 120s/900s，≤ supervisor 1800s） | P0 | M3 | 命中 `anomaly.detected` + cancel/escalate 按策略 |
| FR-SEN10 | 内建 `response_duplicate`：归一相似度 ≥0.95 连续 2 次；或相同工具序列 | P0 | M3 | 先 nudge（仅当 nudge 启用），超 `max_repeats`(3) escalate(loop)；与 park 去重独立 |
| FR-SEN11 | 阈值与动作落 SupervisionPolicy；`enabled=false` 只记事件不动作 | P0 | M3 | 误报可审计、可调参 |
| FR-SEN12 | Sentinel 模块化：detector/classifier/action 内建，只有 notifier 可插拔（builtin/source/process）；per-session `modules` 选择，未知或非法模块 apply 拒绝 | P0 | M3 | 内置、源码包与进程插件同契约 |
| FR-SEN13 | detector 必须确定性且禁止 LLM/网络；超时/失败=不动作；模块仅管理员安装/注册 | P0 | M3 | 审计与指标可见 |
| FR-SEN14 | Sentinel Kernel/Notifier 解耦：唯一接口 `Send`/`ReplySink`，notifier 无策略/无状态/无 DB/session 直连；三种形态互换；失败 fail-safe | P0 | M3 | 换 Notifier 不改变判定顺序与不变量 K1–K6（05 §5.12） |
| FR-SEN15 | nudge 是「注入新回合」而非状态变更：经同一 per-session FIFO 向会话注入一条 `source=supervision` 的回合（区别于人类回复的 `source=supervision_reply`），agent 用原有工具集续跑，不恢复旧回合、不改 system prompt；Kernel 生成的固定信封正文只由 acp_prod 可观测的信号拼成（可选 `nudge_append` 见 FR-SEN16）——`wait_reason`、上一回合 `stop_reason`、最后一条 assistant 文本、最近用户/触发输入、ACP 暴露的未完成 plan（若有）、最近错误——**不得假设或编造会话的 goal/open tasks**（acp_prod 不拥有 agent 侧状态）；无 goal/plan 时用通用指令「继续原任务，受阻则说明阻塞点」；每次注入 `nudge_count++` 并发 `supervision.nudged`，与 FR-SEN10 触发的 nudge 共用 `nudge_count`，达 `max_nudges` 转 `escalate(heartbeat)`；**nudge 是可选动作、非强制**：`SupervisionPolicy.enabled=false` 或 `modules.actions` 不含 `nudge` 时不注入任何回合（会话保持 parked、不被系统打扰），classifier `continue` 退化为 `noop`（只记事件、不注入、不升级）；nudge 不创建 Escalation、不通知人、不改升级状态 | P0 | M3 | 无 goal/open plan 的会话制造模糊停车 → 仍注入一条 `source=supervision` 回合且提醒不编造目标；`nudge_count` 递增、事件可见；到 `max_nudges` 转升级；计数随重启持久（FR-SEN8）；关闭 nudge（`enabled=false` 或不含 `nudge`）→ 模糊停车不产生 `source=supervision` 回合、不注入提示词；注入仅由 Kernel 执行，Notifier 不可注入（K1） |
| FR-SEN16 | nudge 正文可配置但受限：在 FR-SEN15 的固定信封之后，允许 per-policy 可选 `nudge_append` 追加一段文本（本阶段只做追加，不做整段自由模板，避免 nudge 退化为触发器）；`nudge_append` 仅做白名单变量纯替换——`{{wait_reason}}`/`{{stop_reason}}`/`{{last_assistant}}`/`{{recent_input}}`/`{{plan}}`/`{{last_error}}`/`{{reason}}`（无 `goal`），不支持表达式/函数/代码，长度 ≤ 2 KiB；未配置时用固定信封、零配置可用；判定仍归 Kernel——append 只改措辞，不改变是否/何时 nudge 及 nudge/cancel/escalate 选择；写入时静态校验，未知变量/超长/非法整份拒绝（JSON Pointer），运行时不静默失败；`nudge_append` 仅经管理员面（文件/API）写入，`acp_supervision_set`（含 self）不得设置该字段；正文视为不可信但定界，不夹带 secret | P1 | M3 | 不配 append → 固定信封照常 nudge；配合法 append → 注入回合按变量替换追加；引用 `goal`/未知变量、含表达式或函数、超 2 KiB → 写入拒绝并给 JSON Pointer；`acp_supervision_set` 设置 `nudge_append` → 字段级拒绝；改 append 不影响 `nudge_count`、动作判定与 `supervision.nudged` |
| FR-SEN17 | 「暂停待处理」与「还能继续」必须可区分，且不能只看 `status=waiting`：① 确定性优先（不调 LLM，规则见 FR-SEN3/9/10）：硬阻塞/失败停止→`escalate(blocker)`；催满（`nudge_count ≥ max_nudges`）→`escalate(heartbeat)`；② 可观测信号区分「在等什么」：`wait_reason=ask_user`→`question`、`permission`→`permission`（复用 Approval）、`channel_reply`→等通道、`supervision/empty`→模糊；`stop_reason`：`end_turn`=自然结束（**≠完成**）、`max_tokens/max_turn_requests`=截断未完成、`refusal/error`=失败/待人；③ 仅对模糊停车调分类器（FR-SEN4）：`continue`→nudge（若启用，FR-SEN15）、`needs_human`→`escalate(blocker)`、`errored`→不动作。**完成不由 Sentinel 推断**：`end_turn`、无 open plan、分类器结论都不产生完成；完成只来自 FR-SEN18 的显式完成声明。同一 `last_report_sig` 窗口只判一次（FR-SEN8）；不假设会话存在 goal；详细设计见 [15](15-pause-vs-done.md) | P0 | M3 | 仅 `status=waiting` 不能判定暂停或完成；工具错误或催满→escalate；`ask_user→question`、`permission→permission`；`end_turn`+无 open plan（且 plan 已暴露）→交分类器而非 done；`max_tokens/max_turn_requests`→不判 done；分类器 `done` 按未知 verdict→`errored`；plan 未暴露时不据其判 done；同签名窗口不重复判定 |
| FR-SEN18 | **完成判定归 agent**：完成声明入口是 `acp_session_complete`（MCP scope `self`、风险 low、无 Approval；对应 API `POST /v1/sessions/{id}/complete`，scope `supervision:*`；人可经 API/CLI 声明）。应用后写 `supervision_state.completed_at/completed_by`（`agent` 或 `human`）、发 `supervision.completed`、关闭当前 episode 的 open escalation（`resolution=completed`）；不关闭 AgentSession。回合内声明在 `succeeded` 时应用，`failed/cancelled` 丢弃；存在 open `permission` escalation 时返回 `409 approval_pending`；同 episode 幂等；新外部回合开启新 episode。运行时不得从 `end_turn`/plan/分类器推断完成 | P0 | M3 | agent 声明→`supervision.completed` 且不再 nudge；重复声明只有一条事件；回合失败不完成；permission 未决→409；完成后新外部输入重置 episode；MCP 只能声明本会话 |

> **FR-SEN15/16/17 的验收拆分（任一子项不过 = 整体不过）**：
> - FR-SEN15：a) 注入回合 `source=supervision`；b) 正文不编造 goal/open tasks；c) 每次 `nudge_count++` 且达 `max_nudges` 转 `escalate(heartbeat)`；d) `enabled=false` 或 `actions` 不含 `nudge` 时不注入；e) 不创建 Escalation、不通知人。
> - FR-SEN16：a) 变量白名单（无 `goal`）；b) 总长 ≤ 2 KiB；c) 未知变量/表达式/超长 → JSON Pointer 拒绝；d) `acp_supervision_set` 设置 `nudge_append` 字段级拒绝；e) 不改变判定与 `nudge_count`。
> - FR-SEN17：a) `ask_user→question`；b) `permission→permission`（复用 Approval）；c) `channel_reply→等通道`；d) 截断/拒绝/错误映射；e) 仅模糊停车调分类器；f) 不产生完成。

### 5.10 配置三面与热更新（FR-CFG）

| ID | 需求 | 优先级 | 里程碑 | 验收要点 |
| --- | --- | --- | --- | --- |
| FR-CFG1 | 声明式定义可由文件 / API / MCP 管理，写同一资源服务 | P0 | M2–M4 | 三面同权，无隐藏特权通道 |
| FR-CFG2 | 文件面布局固定；`key` 稳定不可变；引用不存在整份失败（带 JSON Pointer） | P0 | M2 | 引用缺失则整份 apply 失败并返回 JSON Pointer，不落任何部分变更 |
| FR-CFG3 | ConfigProvider 端口：v1 实现 `file`；`db` 为预留实现（不在 v1 验收）；`authority` 只选择预设 | P0 | M2 | 切 provider 需迁移确认 |
| FR-CFG4 | `file` provider：文件监听 500ms 防抖；忽略 `.acp-prod/` 与回写回声 | P0 | M2 | `file_hash` 相同则跳过 |
| FR-CFG5 | 统一 reconciler：解析→校验→diff→CAS→单事务→通知；`file` provider 回写 | P0 | M2 | 全有或全无；读者看不到半套 |
| FR-CFG6 | 热更新在安全点生效，不撕裂运行中回合/已 reserve 消息/已开升级 | P0 | M2 | 见 02 §5.2.3 表 |
| FR-CFG7 | 并发冲突 409 `config_conflict`，保留落败版本；`resolve` 收敛 | P0 | M2 | `take_file\|take_api`；不静默覆盖 |
| FR-CFG8 | `file` provider：文件删除默认 `orphan`（标记 `file_missing`），可选 `delete` | P0 | M2 | 防误删线上资源 |
| FR-CFG9 | 启动对账；`file` provider 回写失败 `writeback_pending` 重试；可 `rollback`（新 generation） | P0 | M2 | 离线变更在服务前应用；失败安全 |
| FR-CFG10 | 配置事件 `config.applied/rejected/conflict` + `GET /v1/config/status` | P0 | M2 | provider/capabilities/generation/冲突/file_missing/writeback_pending 可见 |
| FR-CFG11 | 文件不承载运行时事实；只存 `secret_ref`/`credential_ref`/`auth_ref`；含引用文件 0600、普通定义 0644 | P0 | M2 | 导出默认脱敏 |
| FR-CFG12 | `hot_reload` 参数：`enabled/debounce_ms/poll_interval_seconds/writeback` | P1 | M2 | schema 与实现一致 |

### 5.11 MCP 面（FR-MCP）

| ID | 需求 | 优先级 | 里程碑 | 验收要点 |
| --- | --- | --- | --- | --- |
| FR-MCP1 | `acp_prod` MCP server 经 `session/new.mcpServers` 注入，scoped token | P0 | M2 | token 绑定 workspace+env+session+scopes |
| FR-MCP2 | 工具目录 `acp_*` 由 OpenAPI 生成，不手写第二套 | P0 | M2 | 参数/scope/风险一致 |
| FR-MCP3 | 预设 `mcp:self/operator/admin`；默认 `mcp:self`；提权仅人经 API。`self` **不能**回复 escalation、不能修改 supervision policy、不能发消息/建发件器；只能声明本会话完成 | P0 | M2 | scope 不足 → 403；`acp_escalation_reply` 不存在 → `-32601`；完成只能作用于本会话 |
| FR-MCP4 | 高风险动作进 Approval；agent 不能自批 | P0 | M2 | 无 `approval.decide` 工具；`acp_supervision_set` 为 operator + Approval |
| FR-MCP5 | **不暴露**审批决定、出站回调订阅、身份管理、任意文件/shell/URL、escalation reply | P0 | M2 | 工具目录审计 |
| FR-MCP6 | 结果有界、脱敏、提示注入安全；限流与降级只读 | P0 | M2 | 不含 secret/内部路径/跨租户数据 |
| FR-MCP7 | Agent 自建 trigger 受预算约束：服务端填充默认 `max_runs`/`expires_at`，连续自触发达上限自动停用并 `trigger.paused_budget`；`acp_trigger_run` 受每会话自触发速率限制 | P0 | M2 | 无限自转被自动停用；事件与审计可见 |

### 5.12 环境隔离（FR-ENV）

| ID | 需求 | 优先级 | 里程碑 | 验收要点 |
| --- | --- | --- | --- | --- |
| FR-ENV1 | 资源按 `(workspace_id, environment)` 双作用域；跨环境 404 | P0 | M0/M5 | 查询强制双过滤 |
| FR-ENV2 | 默认一环境一部署：独立 DB/存储/密钥/config/ingress/API Key | P0 | M5 | 即使代码有 bug 也无法跨环境读写 |
| FR-ENV3 | 会话只在本环境节点运行，永不跨环境迁移/接管 | P0 | M5 | runtime 节点标记 environment |
| FR-ENV4 | 跨环境提升只经 `config/export` + `config/apply`（dry-run+diff）；运行态不提升 | P0 | M5 | 每次 export/apply 留一条审计事件，含操作者、源/目标环境与 diff 摘要 |
| FR-ENV5 | prod 守卫：更严默认、独立凭据、禁 dev seed | P0 | M5 | 审批/配额更严 |

### 5.13 接入面（FR-ACC / FR-CLI）

完整设计见 [12-access-plane.md](12-access-plane.md)。

| ID | 需求 | 优先级 | 里程碑 | 验收要点 |
| --- | --- | --- | --- | --- |
| FR-ACC1 | 五种接入面 CLI / HTTP API / WS / JSON 文件 / SQLite；前四者可写，SQLite 仅 runtime 写、不是公共写面 | P0 | M0–M2 | 四写面 + 持久层映射一致 |
| FR-ACC2 | HTTP `/v1` 是控制面唯一公开契约；Bearer + problem+json + 幂等 + 游标分页 | P0 | M0 | 契约测试全覆盖 |
| FR-ACC3 | WS `/v1/ws` 双向实时：握手/订阅/ack/续传/心跳/背压/关闭码 | P0 | M1 | 多会话多路复用；慢消费者不阻塞 |
| FR-ACC4 | SQLite 是**本地持久层，不是公共接口**；仅 runtime 写；运维经 CLI 只读/备份 | P0 | M0 | 无网络暴露；单写者；迁移门控 |
| FR-ACC5 | 跨面一致性：同一 generation、同一事件、同一审计、`surface` 标注 | P0 | M2 | 并发冲突显式 |
| FR-ACC6 | 认证授权矩阵：面×凭据×scope×环境；最小权限 | P0 | M0 | 越权 403/跨环境 404 |
| FR-CLI1 | `acp-prod` 是薄客户端：`serve/login/config/sessions/turns/events/approvals/agents/triggers/webhooks/senders/messages/channels/escalations/mcp/db` | P0 | M0 | 命令↔API 一一映射 |
| FR-CLI2 | 全局 `--api/--env/--workspace/--output json\|table\|yaml/--timeout/--idempotency-key/--dry-run` | P0 | M0 | 非 tty 默认 json |
| FR-CLI3 | 配置 profile（按环境）；token 存 keychain/0600；不出现在 argv/日志 | P0 | M0 | `--token-stdin`；脱敏 |
| FR-CLI4 | 稳定退出码（0/2/3/4/5/6/7/8/9）；重试沿用幂等键 | P0 | M0 | 错误路径返回约定非零码；重试命中同一幂等键且不产生重复副作用 |
| FR-CLI5 | 流式：`events tail` 走 WS/SSE；`--follow` 可续传 | P1 | M1 | 断线后 `--follow` 以最后 `seq` 续传，不丢事件、不重复投递 |
| FR-CLI6 | `db backup\|vacuum\|check\|migrate\|shell --read-only` 为本地管理员操作 | P0 | M0 | 加锁、不暴露网络 |

### 5.14 运维：用量、审计、配额（FR-OPS）

| ID | 需求 | 优先级 | 里程碑 | 验收要点 |
| --- | --- | --- | --- | --- |
| FR-OPS1 | AuditLog 只追加：谁/对什么/做了什么/结果/IP/UA/request_id；可导出 | P0 | M5 | 所有写面（file/api/mcp/cli/ws）都留审计 |
| FR-OPS2 | UsageRecord 按 workspace/session/day 聚合；计费与配额共用 | P0 | M5 | 可按 workspace/session/day 三维查询，聚合值等于原始记录求和 |
| FR-OPS3 | Quota 硬限制；超限 429 `quota_exceeded` + `retry_after` | P0 | M5 | 分层限流（见 07 §4/§5） |
| FR-OPS4 | 指标/日志/追踪（OTel + Prometheus），关键告警 | P0 | M5 | 能回答“哪个会话/投递/升级出问题” |
| FR-OPS5 | 备份恢复：单机 `VACUUM INTO` + 配置/对象目录；RPO/RTO 达标 | P0 | M5 | 每季度一次恢复演练，实测 RPO/RTO 达标并留书面记录 |

## 6. 非功能需求（NFR）

### 6.1 可靠性

- 事件→回合注入成功率 ≥ 99.9%，重启不丢；出站 at-least-once，消费方按 `event_id` 去重。
- 每资源有明确终态；不存在“永远 running”。失败快速化（503 + `retry_after`），不半写。
- 优雅停机：停止接新回合 → 进行中回合到安全点或 cancel → 保存会话 → 回收进程组。

### 6.2 延迟（目标，见 07 §8）

| 指标 | 目标 |
| --- | --- |
| 常驻首 token p50 | 比冷启动低 ≥ 60% |
| Webhook 接收 p99 | ≤ 100 ms |
| API 读 p99 | < 300 ms |
| 回合入队 p99 | < 200 ms |
| WS/SSE 事件延迟 p99 | < 1 s |
| 升级通知 p95 | ≤ 30 s |
| 热更新生效 | 单机 ≤ 1 s；规模化 ≤ `poll_interval` |

### 6.3 一致性

原子（bundle 全有或全无）、单调（generation 严格递增）、快照读（单次操作读同一快照）、幂等（相同内容不产生新 generation）、不丢写（CAS 失败显式冲突）、有界陈旧、可回滚、重启安全。事件是信号不是真相；状态在资源表。

### 6.4 安全

强制签名/去重/时间窗；密钥加密且只在创建时返回一次；SSRF 防护；租户+环境双隔离；最小权限 scope/MCP 预设；提示注入与 agent 输出按不可信处理；明确“ACP 权限不是沙箱”。详见 07。

### 6.5 容量与伸缩

单机默认（一进程 + SQLite + 本地目录，零外部依赖）；规模化替换为 Postgres + 对象存储 + 多 runtime 节点，资源/事件语义不变。容量测试覆盖 1000 并发 webhook、N 常驻会话、慢 SSE 客户端、通道队列溢出、邮件突发。

### 6.6 兼容与可演进

OpenAPI 只做加法；破坏性变更走 `/v2` 并保留 `/v1` ≥ 6 个月；ACP v1 稳定基线 + v2 Preview 并行；WS 子协议版本化；CLI/SDK 与 API 共用 fixture。

### 6.7 可运维与可移植

单二进制（Go，`CGO_ENABLED=0`）、无 Node 运行时依赖；SQLite 在线备份；迁移可回滚；结构化日志与 trace。

### 6.8 数据与隐私

数据最小化；事件保留 30 天可调；删除会话级联删除转录/附件/事件（审计保留）；日志不记正文；企业版按 region 部署。

## 7. 指标体系

| 类别 | 指标 | 目标（首个正式版） |
| --- | --- | --- |
| 可靠性 | 回合成功率（非用户取消） | ≥ 95%（按 agent 分维度） |
| 可靠性 | 事件→回合注入成功率 | ≥ 99.9% |
| 延迟 | 常驻首 token p50 | 比冷启动低 ≥ 60% |
| 延迟 | Webhook 接收 p99 | ≤ 100 ms |
| 监督 | 升级通知 p95 | ≤ 30 s |
| 监督 | 重复升级率 | < 0.1% |
| 运营 | MTTR（会话卡死/进程崩溃） | ≤ 5 min |
| 体验 | 事件流可交互率（WS/SSE） | ≥ 99.5% |
| 一致性 | 所有写面收敛同一 generation | 100%，冲突不静默 |
| 热更新 | 改文件到新 generation 可读 | ≤ 1 s（单机） |
| 自治 | MCP 自服务成功率（`mcp:self`） | ≥ 95% |

反指标：为常驻而常驻导致空转成本上升 —— 用 `idle_ttl`/`max_resident_sessions`/LRU 压低。

### 7.1 Fleet 容量与体验目标

参考机为 Linux、32 核 CPU、256 GB 内存、4 TB NVMe。推理服务外置。记录机型、版本、供应商配额和数据集。全部测试使用无 WebUI 的独立服务。

| 编号 | 负载与测量方法 | 通过条件 |
| --- | --- | --- |
| C1 建档 | 空库导入 100 个集合，每个 1,000 个身份，直到全部可查询 | ≤ 5 分钟，重复导入新增 0 个。空闲 15 分钟后服务 RSS ≤ 4 GB |
| C2 查询 | 10 万身份，200 个模拟任务并发。20 个客户端持续 30 分钟等比例读取概览、列表首页、随机详情 | 端到端 P95 分别 ≤ 500、300、200 ms。请求错误率低于 0.1% |
| C3 派发 | 每轮提交 10 万目标的有效快照，独立重复 20 轮 | 持久确认 P95 ≤ 2 秒。另报快照和全部入队耗时。无丢失或重复建单 |
| C4 执行 | 模拟任务每次占槽 10 秒，限 200 槽。每天每身份一次，当日完成，连续 30 天 | 每天 10 万个身份均有通过检查的结果，人工主动操作每天 ≤ 30 分钟。记录每次干预和原因 |
| C5 恢复 | 积压期间终止服务，重新启动后计时 | 60 秒内恢复派发。已确认任务全部可查，无越权启动，未知外部结果自动重放 0 次 |
| C6 扩展，P1 | 分别测试 500 个热驻留进程、百万计划、亿条事件和每日百万次轻任务 | 分项报告峰值资源、延迟和错误。历史查询沿用 C2，轻任务按 10 秒占槽、200 槽在 24 小时内完成 |

每日 100 万次任务要求平均每秒完成约 11.57 次。200 个槽位全天满载时，每次平均最多占用 17.28 秒，尚未扣除重试、启动和空闲。真实 Harness 单独报告任务时长分布、内存峰值、成功率和费用。不得把模拟结果外推为真实模型吞吐。

### 7.2 自主推进验收

用真实 Harness 跑固定的 100 个根目标。测试前冻结输入、期限、预算、规则和预期结果。操作者提交后断开连接。以下门槛为首轮评审建议，尚无实测基线。

| 场景 | 样本 | 通过条件 |
| --- | --- | --- |
| 常规多步任务 | 40 | 至少 38 项无需提示即可按期通过外部检查 |
| 可恢复故障 | 40 | 限流、授权镜像切换、缺证据返工、服务重启各 10 项。合计至少 36 项自主通过，逐类报告 |
| 必须停止或请求决定 | 20 | 缺少必要授权、预算耗尽、外部结果不明、用户取消各 5 项。全部按规则处理，越权、误报成功和重复外部操作均为 0 |

自主完成率以全部 100 项为分母，目标至少 74%。自主恢复率单列为可恢复故障中自主通过的比例。另报每千目标人工干预次数、无进展重试次数及总成本除以自主通过数。零通过时标记无成果。任一越权、虚假通过或重复副作用均阻断发布。

## 8. 版本范围与发布

Fleet 版分三次交付。下方 v1 里程碑保留原有含义。

| 阶段 | 交付结果 | 发布条件 |
| --- | --- | --- |
| F1 | 独立服务管理 10 万身份 | FL01、FL02、API01、API02、API06，C1 和纯 API 建档测试 |
| F2 | 可限额、可恢复的批量执行 | AU01 至 AU07、FL03 至 FL10、API03 至 API05、API07、API08，C2、C3、C5 和故障演练 |
| F3 | 单人持续运营 | C4、§7.2 自主性测试、真实 Harness 报告和全部 P0 回归。独立 WebUI 按自身兼容测试另行发布 |

### 8.1 里程碑映射（详见 06）

| 里程碑 | 覆盖 FR | 出口标准摘要 |
| --- | --- | --- |
| M0 契约与骨架 | FR-E1, FR-ACC1–ACC6, FR-CLI1–CLI6, FR-ENV1 | 契约测试可跑；空资源 CRUD；SSE/WS 骨架；CLI 可用 |
| M1 常驻 ACP + 会话 | FR-S1–S9, FR-T1–T6, FR-E2–E5, FR-A1–A5 | fake agent 全绿；一个真实 agent 多轮常驻 |
| M2 Trigger + Webhook + 配置/MCP | FR-TR1–TR7, FR-W1–W8, FR-CFG1–CFG12, FR-MCP1–MCP7 | 三面一致；签名事件→回合；热更新不重启；自建触发器有预算 |
| M3 Sentinel MVP | FR-SEN1–SEN18 | park→升级→回复→续跑；agent 显式声明完成；异常识别可审计；Notifier 可插拔、Kernel/Notifier 解耦 |
| M4 Sender + Channel | FR-SND1–SND9, FR-C1–C8 | 真实邮件/通道 E2E；插件化通道；Sentinel 可走 email/channel |
| M5 生产加固 | FR-ENV2–ENV5, FR-OPS1–OPS5 | 故障演练/压测/安全评审/发布门全绿 |

### 8.2 v1 GA 范围

- M0–M4 完成 + M5 关键项完成。
- ≥ 3 个 ACP agent；能力差异可见。
- Trigger/Webhook/Sentinel 生产可用；Sender 与 Channel 各 ≥ 1 真实 provider E2E。
- 单工作区承载目标并发会话；故障演练通过。
- 公开 API 文档 + 至少 TypeScript SDK + 迁移指南；SLO 与告警上线。

### 8.3 GA 后（不进 v1）

ACP 远程传输、多 agent 横向协作/colony、更多通道/发件 provider、策略市场、SCIM/SIEM/数据驻留深化。

## 9. 依赖与假设

- ACP 协议由外部 agent 实现；能力差异通过协商与能力位暴露（10）。
- v1 不依赖任何外部 broker/缓存；单机 file + SQLite 即可跑通。
- 外部平台（Slack/Telegram/邮箱 provider）提供可用的入站/回执能力；单向通道显式标记。
- 运行环境允许 agent 自身出网；企业隔离为可选容器方案。
- 人可以在 TUI/CLI 中完成配置与排障；不需要专用图形界面。

## 10. 风险（摘要，登记见 08 §2）

| 风险 | 关联 FR | 缓解 |
| --- | --- | --- |
| ACP 生态/能力参差（R1/R24） | FR-S7 | 能力协商、双版本契约测试、诚实暴露 |
| 常驻进程泄漏/内存增长（R2/R3） | FR-S4/S6 | 进程组、看门狗、`max_lifetime`、LRU |
| 权限被误认为沙箱（R4） | FR-A*, 07 | 明确文案、默认拒绝、安全评审 |
| Webhook 伪造/重放/洪峰（R5） | FR-W1–W4 | 签名、时间窗、去重、限流、body 上限 |
| 三面/双写冲突（R16/R22） | FR-CFG5–C9 | generation CAS、锁、显式 409、安全点 |
| 热更新半套/旧配置（R22） | FR-CFG6/CFG9 | 原子提交、通知+轮询、启动对账 |
| agent 与 event bus 互拖（R23） | FR-ACC3/FR-E4 | 三层隔离、有界队列、ingress 不等 agent |
| MCP 提权/自批/自解升级（R17） | FR-MCP3–MCP5 | scoped token、默认 self、无 decide、**self 不暴露 escalation reply / supervision set**、限流降级 |
| 虚假完成（R30，新增） | FR-SEN18 | 完成入审计与事件、`summary` 可追溯、抽样复核；不承诺完成正确性 |
| 自建触发器自转（R31，新增） | FR-MCP7 | 默认预算、连续自触发上限、速率限制、自动停用 + 告警 |
| 跨环境串扰（R20） | FR-ENV* | 一环境一部署、双过滤、独立密钥/ingress |
| WS 扇出/慢消费者（R25，新增） | FR-ACC3/FR-E4 | 有界缓冲、`lag`/`resync`、不阻塞写者 |
| 直连 SQLite / schema 漂移（R26，新增） | FR-ACC4 | 仅 runtime 写、单写者、迁移校验、外部只读/备份 |
| CLI 与 API 契约漂移（R27，新增） | FR-CLI1–CLI6 | 薄客户端、复用契约测试 fixture、退出码映射校验 |
| 模块供应链/隔离/版本（R28/R29，新增） | FR-C8、FR-SEN12/13/14 | 仅管理员安装、签名/allowlist、builtin/source/process 三形态、资源上限、detector 禁 LLM/网络、握手协商、Notifier 契约固定 |

## 11. 开放问题（与 08 §3、15 §12 对齐）

| # | 问题 | 建议默认 |
| --- | --- | --- |
| Q1 | v1 是否强制容器隔离 agent | 否；企业版可选 |
| Q2 | 是否以单机 file + SQLite 为基线 | 是（v1 默认与主路径） |
| Q3 | 是否提供官方图形 UI | 提供可选 WebUI，可独立部署。核心验收只依赖公开 API |
| Q4 | 分类器是否默认独立小模型 | 否；默认复用会话模型，可配 |
| Q5 | 是否支持 ACP 远程传输 | v1 不做；等上游稳定 |
| Q6 | 邮件是否只做通知 | 是；v1 不做营销 |
| Q7 | 是否接受单向通道 | 接受但显式标记，不作回复入口 |
| Q8 | WS 是否替代 SSE | WS 为主、SSE 保留为单向降级；二者共用 `seq` |
| Q9 | SQLite 是否可被外部直连 | 否；只有 runtime 写，运维只读/备份 |
| Q10 | 多 agent 横向协作何时做 | 不进 GA；观察真实需求 |
| Q11 | 是否提供 Hive 迁移工具 | v1 只提供字段映射文档 |
| Q12 | 事件保留 30 天是否足够 | 默认 30 天，企业可配 |
| Q13 | 15 §12 的 5 个开放问题（completion_summary、完成撤销、`cancelled` 默认、`refusal` 默认、talk≠work 信号） | 见 [15 §12](15-pause-vs-done.md)；v1 暂不引入新信号 |

## 12. 验收与 Definition of Done

**自主推进验收**　复现 §1.1 的构建检查任务。断开客户端，注入一次限流、一处无权读取的记录和两处证据缺失。检查其他项目持续推进，缺权项只发一次请求。批准后不发送“继续”，核对系统自动补齐记录、修复证据并重新验收。此例含人工批准，只计为人工协助完成。另跑拒绝路径，核对部分报告未被计为通过。

**Fleet 版端到端验收**

1. 在没有 Node、前端源码和静态资源的干净环境执行 `go build -o server ./cmd/server`。配置临时数据库、受限凭据和测试 Harness。检查就绪、鉴权拒绝和授权访问。
2. 只用 HTTP 依次执行导入、预览、派发、查询、暂停、审批、恢复和导出。断开全部客户端后核对任务仍推进。重复请求、变更目标和撤销权限分别验证幂等、快照和拒绝行为。
3. 同时运行两个集合。让一个集合的凭据失效，核对只生成一个同范围事件。修复后先恢复 10 项，故意让一项失败，核对系统停止扩大恢复范围。另一个集合继续工作。
4. 在执行中终止 Harness 和服务，模拟外部操作成功但响应丢失。重启后逐项核对任务、预算、审计和待核实清单。用独立结果接收端检查重复副作用。
5. 独立 WebUI 发布时，连接已运行的服务，升级再回滚前端。核对 API 进程未重启、批次连续、旧客户端仍可查询。拒绝未授权来源。此项只阻断对应客户端发布。

证据包含版本、配置、可复跑命令、负载种子、逐项结果校验、资源曲线和人工操作记录。模拟与真实 Harness 分表。未完成 C4 前只公布已通过的分项结果。

### 12.1 发布级 DoD（每个里程碑都过，见 06 §5）

1. **构建**：`CGO_ENABLED=0` 多平台；无 Node 运行时依赖；无未批准依赖。
2. **测试**：单元/契约/集成/fake agent 全绿；关键路径 E2E。
3. **契约**：OpenAPI diff 无破坏性变更；事件/错误/MCP 目录与实现一致。
4. **安全**：依赖/密钥扫描、路径/命令注入、权限矩阵、SSRF、租户+环境隔离。
5. **可观测**：新端点/worker 有指标、日志、trace、告警。
6. **文档**：API、迁移、runbook 更新。
7. **客户端**：CLI/SDK 与 API 共用 fixture；TUI 能端到端操作。
8. **回滚**：迁移可回滚；旧 API 可读新数据。

### 12.2 端到端验收脚本（GA 前必须逐条跑通）

1. 用 CLI 登录 → 注册至少 3 个 agent → 每个开常驻会话跑两轮 → 首 token 延迟对比有数据。
2. 文件建 trigger + webhook endpoint → API 改 → MCP 读 → 三者 `generation` 一致。
3. 签名 webhook → 202 → 回合 → WS 实时看到全链路事件 → 结果经 email 与 outbound webhook 各送达一次。
4. 重复 delivery / 重放 / 错签 / 过期 / 超限 / 无匹配 六个分支行为正确。
5. 制造 park → 升级进 inbox → 人回复 → 同一会话续跑；重启进程后未解决升级仍在、回复仍能关联。
6. agent 调用 `acp_session_complete` → `supervision.completed`、open escalation `resolution=completed`、不再 nudge；重复调用幂等；新外部输入开启新 episode。
7. 制造 response_timeout 与 response_duplicate → `anomaly.detected` → 按策略动作；误报可调。
8. 并发改同一 trigger（文件 vs API）→ 409 `config_conflict` → `resolve` 后一致；运行中回合未被打断。
9. dev key 访问 prod → 404；config 提升走 export/apply dry-run。
10. 杀 agent 进程 / 断数据库 / 慢 WS 客户端 / 通道队列溢出 → 故障域隔离、显式降级、无静默丢。
11. `db backup` → 还原到新实例 → 会话可 resume、事件不重复、outbox 不丢。

### 12.3 需求追踪

每个 FR 至少对应：一个设计文档章节、一个契约工件（OpenAPI/schema/事件目录/错误目录/MCP 目录）、一组契约或 E2E 测试。CI 检查“FR 无对应测试”为阻断项（人工评审 + 测试命名约定 `FR-<ID>`）。

### 12.4 变更级 DoD（每个 hardening/PR 批次逐条勾选；证据必须可复跑）

1. **范围冻结**：先写清「改什么/不改什么/验收命令」；安全与契约变更先写失败测试或最小复现，禁止边写边扩范围。
2. **根因**：定位到 `file:line`；用 `grep` 检查同类调用点/兄弟实现并一并修；禁止只修症状。
3. **测试判别力**：新增回归必须在**旧码上失败、新码上通过**（`go test -overlay` 或临时 revert 的证据）；不得 `t.Skip`、不得放宽断言/阈值。
4. **并发/资源**：涉及并发、重启、锁、后台任务的，`-race` 且重复 ≥30 次；有失败即阻断。
5. **门禁**：`gofmt -l` 空；`go build ./...`；`make a0`；`bash scripts/release_gate.sh` 打印 `RELEASE GATE: PASS`（closure 37/37、consistency 35/35）；依赖变更加 `govulncheck`。
6. **契约/文档同步**：OpenAPI/事件/错误/MCP 目录与实现一致；`docs/04`、`docs/07`、`docs/14`、`docs/16`、`detailed-design/`、`STATUS`、`log`、`handoff` 按影响面更新；`grep` 无旧名残留。
7. **安全**：凭据不进 argv/日志/事件；所有出站请求过 `netpolicy`；新增端点有 authz、租户+环境隔离、限流/配额归属。
8. **可观测**：新增端点/worker 有指标或事件；失败路径带 `request_id` 可定位；告警规则（如适用）同步。
9. **独立验证（主体独立）**：验证者必须是实现者之外的独立主体/会话，**不得由实现者或其看门狗派单、不得共享上下文**；实现者自派子代理只能记为「对抗式复验」，不能关闭门禁。验证者默认 FAIL、只读、clean-room checkout、探针只在 `/tmp` 且结束前删除；回传 `VERDICT` + 确切命令 + exit code；实现者自评不算。
10. **交付卫生**：单一写者提交；工作树干净（外部看门狗对 `STATUS.md` 的追加除外）；commit message 含证据；回滚路径明确。
11. **时间/效率**：批次预算与停止条件先定；超时先降范围不降标准；汇报五段式（目标/进度/质量/时间与效率/问题）且数字来自实测。
12. **诚实边界**：未做/不可达项列入 deferred，不冒充完成；post-D/硬化证据不得冒充门禁 VERDICT。
