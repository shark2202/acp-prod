# ACP Prod（工作名）

ACP Prod 通过 ACP 管理外部 Agent。默认运行 [Headless 服务](cmd/server/main.go)。[CLI](cmd/acp/)、[独立 WebUI](webui/README.md) 和第三方程序共用公开 API，也可选择 [集成 App](app/README.md)。

| 想了解什么 | 从这里开始 |
| --- | --- |
| 当前功能与可调用接口 | [接入方式](docs/12-access-plane.md)、[OpenAPI](contracts/openapi.yaml)、[验收清单](docs/18-acceptance-checklist.md) |
| 产品方向 | [PRD](docs/11-prd.md)、[Fleet 五年架构](features/fleet/architecture.md)、[拟议 API](features/fleet/api-proposal.md) |
| 目录与变更要求 | [文档维护规范](docs/README.md)、[研发规范](OPCTEAM.md) |

单机管理 10 万个 Agent、自主推进和按期验收属于 Fleet 目标。质量和时效达标后，再优化每个有效成果的总成本。

<details>
<summary>v1 历史里程碑与验证边界</summary>

状态：**架构基线 A0 与 MVP（A1–A3）均已落地，并通过独立 G3 验证（A0–A3 完整闭环）**——Go 实现（module `acpprod`）已具备端口契约、20 模块骨架、34 表 SQLite 迁移、RFC 9457 错误模型、fake ACP agent、依赖方向 CI 与 `make a0` 门；A1 打通真实 ACP agent 的常驻全环（建会话→多回合→取消回收→重启 resume 或显式失败）、SSE/WS 共享 `seq` 的按游标续传（不重不漏、大 backlog 不丢）、默认 approve-reads 与超时硬拒绝、幂等同键异体冲突与跨环境 404，运行内核已接入 `/v1`（不再 501）。A2 落地触发/调度与 Webhook 入站：HMAC 验签、时间窗、体积上限、去重与 replay、秘密轮换双读；错签/越窗/超体积零回合拒绝，同一投递同键不重跑，进程重启不丢不重；文件 `triggers.json` 经 `ApplyConfig` 投影进规范 `trigger` 表，文件/API/DB 三面同源；1000 并发不丢不重（ingress p99 空闲态 <100ms，负载依赖已如实披露）。A3 落地 Sentinel 最小闭环：park 检测与确定性判定顺序（硬阻塞→预算→重复响应→分类器；分类器缺失/坏 JSON/超时惰性 fail-safe）、持久 Escalation（同会话唯一 open、token）、Notifier（inbox+callback、去重、fail-safe）、ApprovalService（agent 不能自批/改策略、超时自动 deny）、回复唤醒同会话续跑与显式完成（重复幂等、新输入开新 episode）。至此 A0–A3 MVP 定义全部通过独立 G3。B 机制补全亦已落地并通过独立 G3（B-1..B-4）：Sender（email 出站 + outbound webhook；reserve/complete、抑制名单、配额预留与失败释放、回复路由、同键幂等去重）、Channel（`acp-channel/1` 双向：入站→回合→`message/question/error/files/idle` 5 类按 seq 有序出站，有界 drop_oldest，单通道失败不扩散）、PluginHost（builtin/source/process 三形态、进程崩溃隔离、安全点热升级与失败回滚、env allowlist）；并修复验证中发现的 **SMTP 头注入（F1）**且加回归（CR/LF/控制字符在拨号前拒绝、0 落库）。关键补全：**生产 park 源**（显式 `POST /v1/sessions/{id}/park` + 受监督会话回合末按 stop_reason 自动 park，均经 `OnStateChange` 落 `agent_session`）关闭了 A3 缺口，使 Sentinel 在 stock 生产真正获得候选（`WHERE status='waiting'`），无 policy 时仍不评估。已知口径如实保留、非伪造：邮件为本机 SMTP sink（未接真实 SPF/DKIM/DMARC 外呼）、通道为 in-process 模块（未跑真实 Telegram/Slack E2E）。C 控制面亦已落地并通过独立 G3（C-G3 首轮 FAIL 3 个真实阻断——CLI `--follow` 断线丢事件、MCP 对账自指非跨源、token 入 argv——修复后聚焦复验 PASS）：MCPToolAdapter（以 openapi `x-acp-*` 为唯一生成源、25 工具真跨源对账 + drift、fail-closed）、CLI（`--follow` 游标仅完整分发后提交、`--token-stdin`、`db backup/check/migrate`、`cmd/acp`）、Observer/Health（healthz/readyz/metrics、down→503 写拒、递归脱敏）、Config db provider（Export→apply 单向迁移）。C 的诚实界限：MCP **stdio 与 Streamable HTTP 传输均已接线并有真实 wire E2E；scope 过滤与 `surface=mcp` 审计已落**；`session/new` 与 `resume`/`load` 的 `acp_prod` 注入与自动签发/撤销已接；`mcp_token` 的 create/list/revoke 与动态 Bearer 鉴权已接；keychain 未连（用 0600 文件）、DBProvider db-authoritative 为预留。**D GA / 生产加固机制在 `295d03e` clean-room 复跑全绿；但 4 轮复验由实现方自派子代理执行，主体独立性不成立，独立 VERDICT 未成立，D 未正式关闭**：五层限流（五维真实 token-bucket）、审计导出+用量（agent 真聚合、durable）、可观测闭环+9 条告警、六项故障演练、安全评审（SSRF 两轮真实缺陷已修并固化回归、插件 env fail-closed、govulncheck 无漏洞）、发布门 10 步 + drain 双路径；GA 全量项（多副本 HA/Postgres、3 个真实 ACP agent、真实 provider、TS SDK、公开 API 站点）仍为诚实延后。文档仍是产品、架构与接口的单一事实源，可脱离源码阅读。

</details>

## 一句话

Hive 证明了“一个 agent 循环 + 外部事件入口 + 持久监督”可以支撑真实业务；ACP Prod 把这套**机制语义**从 Hive 的本地应用壳里拆出来，换成一个标准协议（ACP）驱动外部 agent，并把它们收敛成同一个 **HTTP API 控制面**——核心是 headless runtime，交付形态 `app` 把 runtime + WebUI + CLI 集成为单一二进制、同源进程。

## 五条产品原则

1. **底层只做 ACP，不自研 agent 引擎。** 不实现 LLM 循环、工具执行、记忆、RAG、规划器。这些由 ACP agent（Claude Code、Codex、Gemini、OpenCode、Pi、Hermes 等）自己提供；我们只做 client、生命周期、事件归一、权限与自动化。
2. **ACP 常驻。** 一个会话对应一个长期存活的 agent 进程（可回收、可恢复），而不是每回合拉起一次。换来确定性更低的冷启动、更连贯的多轮上下文、可流式观测，以及“随时可被打断/升级/续跑”的监督基础。
3. **机制即 API。** trigger、webhook、sender、channel、sentinel 不是内部实现细节，也不是只有 UI/工具才能创建的能力；每一个都是带 CRUD、状态、事件、审计和幂等语义的一等 API 资源。
4. **Headless 与 API 优先。** 独立运行时无需前端。WebUI、TUI 和第三方工具使用公开 API。集成 App 可在同一进程托管 WebUI。
5. **三面同源：文件 + API + MCP。** senders / triggers / webhooks / channels / sentinel 的定义可以用结构化 JSON 文件落盘，方便人编辑、评审、版本化；同一批定义通过 `/v1` API 操作；同一批能力通过 MCP 工具暴露给 ACP agent 自主管理。三面写同一份资源、同一代 generation、同一组事件与审计，不存在“文件是一套、API 是另一套”。

## 五个机制

| 机制 | 解决的问题 | 在 ACP Prod 中的形态 |
| --- | --- | --- |
| **Trigger** | 到点让 agent 主动工作 | 绑定到会话的定时/手动触发资源，cron 或 interval，支持一次性与错过策略 |
| **Webhook** | 外部系统事件唤醒 agent | 独立入口资源 + 签名/去重/重放/投递记录，可扇出到多个触发器 |
| **Sender** | agent 主动发出结构化消息（当前以邮件为主） | 发件器池、配额预留、抑制名单、发送日志、会话线程 |
| **Channel** | 与人进行长连接双向对话 | 可插拔模块（builtin/source/process）+ 统一协议；入站消息进会话，出站事件回平台 |
| **Sentinel** | 无人值守时的持续监督与升级 | park 检测、内建异常识别（响应超时 / 响应重复）、分类器、升级记录、通知路由、回复唤醒、人工审批；**完成由显式声明产生（agent 经 `acp_session_complete`，人经 API/CLI）**，运行时不做完成推断 |

## 架构总览

```mermaid
flowchart LR
    TUI["TUI 控制面<br/>Claude Code / Codex / Pi-Agent"] -->|HTTPS + Bearer| CP
    Client["API Client / SDK"] -->|HTTPS + Bearer| CP["Control Plane API<br/>/v1"]
    Files["JSON 配置<br/>triggers / senders / webhooks<br/>channels / supervision"] --> CFG["Config Reconciler<br/>watch / validate / apply"]
    AgentMCP["ACP Agent<br/>(MCP client)"] -->|MCP tools| MCP["MCP Server<br/>stdio / HTTP"]
    MCP --> CP
    Ext["外部系统"] -->|signed webhook| ING["Webhook Ingress<br/>/hooks/{key}"]
    Platform["聊天平台"] -->|long-poll / WS / SSE| CH["Channel Workers"]
    People["收件人"] -->|email reply| MAIL["Email Inbound"]

    CFG --> DB
    DB -->|file_authoritative<br/>write-back| CFG
    CP --> DB[("SQLite (单机)<br/>resources + events + outbox<br/>规模化: Postgres")]
    ING --> DB
    CH --> DB
    MAIL --> DB

    DB --> SCH["Scheduler"]
    DB --> SUP["ACP Supervisor<br/>(resident sessions)"]
    DB --> SEN["Supervision Evaluator"]
    DB --> NOT["Notifier / Sender Workers"]

    SUP -->|ACP stdio| Agent["外部 ACP Agent<br/>Claude / Codex / Gemini / ..."]
    SEN --> SUP
    NOT --> CH
    NOT --> MAIL
    SUP -->|events| DB

    CP -->|SSE| Client
    DB -->|outbound callbacks| Ext
```

控制面（`/v1`）负责资源与策略；数据面（hooks、channel、agent 进程、事件流）负责真实流量。两者只通过持久化资源与事件日志耦合，进程重启不改变正确性。环境（dev / test / uat / prod）是硬隔离边界，默认一环境一部署。v1 基线是单机 **file + SQLite**（参考 Hive）：一个进程、JSON 配置为权威、SQLite（WAL）承载资源与事件；Postgres/多副本是后置的规模化形态。配置改完即热更新，无需重启：变更经同一 reconciler 以 `generation` CAS 原子提交，worker 在安全点收敛（docs/02 §5.2）。事件总线与 ACP loop 以进程/执行/背压三层隔离，v1 用进程内总线 + SQLite outbox，不引入独立 broker（docs/02 §4.3）。

接入面不止 HTTP：**CLI / HTTP API / WebSocket / JSON 文件 / SQLite** 五个面写同一资源服务、同一 generation、同一事件日志与审计；WebSocket（`/v1/ws`，子协议 `acp.realtime.v1`）是双向实时主通道，SSE 作为单向降级出口共享同一 `seq` 游标，SQLite 仅是本地持久层而非公共接口。详见 [docs/12-access-plane.md](docs/12-access-plane.md)；各机制的逐步控制流与数据流见 [docs/13-cfg-dfg.md](docs/13-cfg-dfg.md)。

## 文档导航

| 文档 | 内容 |
| --- | --- |
| [00-product-brief.md](docs/00-product-brief.md) | 问题、用户、价值主张、定位、指标、商业模式 |
| [01-hive-reference.md](docs/01-hive-reference.md) | Hive 概念对照：借用什么、改造什么、不移植什么 |
| [02-architecture.md](docs/02-architecture.md) | 总体架构、常驻 ACP 监督器、事件总线、部署拓扑 |
| [03-domain-model.md](docs/03-domain-model.md) | 资源模型、状态机、事件分类、存储模型 |
| [04-api-contract.md](docs/04-api-contract.md) | API 设计规范、资源端点、请求响应示例、SSE 与回调 |
| [05-mechanisms.md](docs/05-mechanisms.md) | trigger / webhook / sender / channel / sentinel 逐项设计 |
| [06-roadmap.md](docs/06-roadmap.md) | M0–M5 里程碑、验收标准、依赖与发布门 |
| [07-security-ops.md](docs/07-security-ops.md) | 威胁模型、安全控制、可观测性、SLO、容量与运行手册 |
| [CHANGELOG.md](docs/CHANGELOG.md) | 对外契约变更、影响与迁移（破坏性变更标注） |
| [08-risks-and-decisions.md](docs/08-risks-and-decisions.md) | ADR、风险登记、开放问题 |
| [09-config-and-mcp.md](docs/09-config-and-mcp.md) | 文件面布局、声明式配置、冲突处理、MCP 工具目录与权限预设 |
| [10-acp-capabilities.md](docs/10-acp-capabilities.md) | ACP 协议能力清单与协作边界（v1 稳定 / v2 Preview、子会话、MCP、权限、终端） |
| [11-prd.md](docs/11-prd.md) | 产品需求文档：编号 FR、优先级、里程碑、验收、指标与发布范围（需求单一事实源） |
| [12-access-plane.md](docs/12-access-plane.md) | 接入平面：CLI / HTTP API / WebSocket / JSON 文件 / SQLite 五面统一契约与跨面一致性 |
| [acceptance-criteria.md](docs/acceptance-criteria.md) | 验收判据矩阵（ATDD）：用例 × 覆盖 FR × 判据原文 × 断言摘要 × 最近结果 |
| [capability-matrix.md](docs/capability-matrix.md) | 能力矩阵：平台拥有 ACP/MCP，引擎保障 skill/文件/bash；事前可拦 vs 事后可观察 |
| [13-cfg-dfg.md](docs/13-cfg-dfg.md) | 控制流图（CFG）与数据流图（DFG）：回合、生命周期、五大机制、热更新、失败恢复、信任边界、接入面全生命周期 |
| [14-config-reference.md](docs/14-config-reference.md) | 配置项与环境变量全量参考：每个配置文件字段、默认值、引用规则与环境变量清单 |
| [15-pause-vs-done.md](docs/15-pause-vs-done.md) | 暂停 / 完成判定：Sentinel 如何区分待处理与可继续；**完成判定归 agent**（显式声明、信号、判序、分类器、动作、去重、验收） |
| [16-cli-reference.md](docs/16-cli-reference.md) | CLI 全量参考：全部命令、参数、映射端点、scope、退出码与脚本约定 |
| [17-interface-catalog.md](docs/17-interface-catalog.md) | 接口与端口全量目录：外部线协议、运行时端口、数据契约、形式化状态与缺口 |
| [18-acceptance-checklist.md](docs/18-acceptance-checklist.md) | 验收清单矩阵：功能点 / 业务线 / 产品面；数字由生成器校验 |
| [acceptance/README.md](acceptance/README.md) | 独立黑盒验收工程。用例、覆盖范围和缺口见验收判据矩阵 |
| [contracts/openapi.yaml](contracts/openapi.yaml) | OpenAPI 3.1 骨架：Agents / Sessions / Turns / Events / Approvals 及机制核心端点 |
| [contracts/config-bundle.schema.json](contracts/config-bundle.schema.json) | 配置文件 JSON Schema：Sender / Trigger / Webhook / Channel / Binding / Supervision |
| [contracts/mcp-tool-catalog.md](contracts/mcp-tool-catalog.md) | MCP 工具、参数、scope 与风险等级 |
| [contracts/mcp-servers.schema.json](contracts/mcp-servers.schema.json) | `session/new` 注入的 `mcpServers` 归一化信封（stdio / http、唯一名、保留名 `acp_prod`） |
| [contracts/check_consistency.py](contracts/check_consistency.py) | 定点回归：已修问题复发即红 |
| [contracts/check_closure.py](contracts/check_closure.py) | 闭合性检查：跨文档引用/定义/需求双向闭合 |
| [contracts/event-catalog.md](contracts/event-catalog.md) | 事件类型与信封契约 |
| [contracts/error-catalog.md](contracts/error-catalog.md) | 错误码与 RFC 9457 映射 |
| [contracts/README.md](contracts/README.md) | 契约治理与 CI 校验方式 |
| [webui/README.md](webui/README.md) | **独立 WebUI 客户端**：基于 acp-ui，v1.0（P0）已验收交付；只消费公开 `/v1` |
| [app/README.md](app/README.md) | **集成交付 App**：单二进制 CLI + 运行时 + 内嵌 WebUI 同源交付 |
| [features/agent-groups/README.md](features/agent-groups/README.md) | **Agent Groups 需求-设计链**：默认独立、按组编排；MCP 注入 Coordinator/看板，不自研引擎 |

## 架构与详细设计导航

产品/需求层闭合后，下推出的**可实现架构设计与详细设计**（端口契约、SQLite DDL、逐模块算法与验收判据）：

| 文档 | 内容 |
| --- | --- |
| [architecture/layering-and-modules.md](architecture/layering-and-modules.md) | 分层、模块分解、依赖规则、所有权；两轮 20 模块清单 |
| [architecture/port-contracts.md](architecture/port-contracts.md) | 规范化 Go 端口签名（全部 P0 + 横切端口） |
| [architecture/data-schema.md](architecture/data-schema.md) | SQLite（WAL）DDL：表/列/索引/租约/迁移 |
| [architecture/traceability.md](architecture/traceability.md) | FR → 模块 → 端口 → 表 追溯矩阵 |
| [architecture/system-decomposition.md](architecture/system-decomposition.md) | 三视角拆解：本体 / 行为·规则 / 行为·过程 |
| [architecture/implementation-plan.md](architecture/implementation-plan.md) | 实施里程碑：架构基线 → MVP → 补全 → GA |
| [detailed-design/agent-adapter.md](detailed-design/agent-adapter.md) | AgentAdapter：argv/env、握手、resume/load |
| [detailed-design/supervisor.md](detailed-design/supervisor.md) | ACP Supervisor：常驻、会话状态机、回合管线、nudge/完成 |
| [detailed-design/turn-queue.md](detailed-design/turn-queue.md) | TurnQueue：FIFO/单活跃/有界/租约/幂等 |
| [detailed-design/scheduler.md](detailed-design/scheduler.md) | Scheduler+Trigger：next_run/misfire/one-shot/预算 |
| [detailed-design/event-bus-outbox.md](detailed-design/event-bus-outbox.md) | EventLog/EventBus/Outbox：append/订阅/投递/死信 |
| [detailed-design/resource-store.md](detailed-design/resource-store.md) | ResourceStore/IdempotencyStore：CRUD/CAS/幂等/审计 |
| [detailed-design/config-reconciler.md](detailed-design/config-reconciler.md) | ConfigProvider/Reconciler：监听/校验/CAS/回写 |
| [detailed-design/secret-resolver.md](detailed-design/secret-resolver.md) | SecretResolver：env:/file:/cred://、fail-closed、脱敏 |
| [detailed-design/authn-authz.md](detailed-design/authn-authz.md) | Authenticator/Authorizer/RateLimiter：认证/scope/限流 |
| [detailed-design/webhook-matcher.md](detailed-design/webhook-matcher.md) | WebhookMatcher：验签/去重/匹配/扇出/replay |
| [detailed-design/sender-transport.md](detailed-design/sender-transport.md) | SenderTransport：出站 reserve/抑制/配额/退避/死信 |
| [detailed-design/channel-host.md](detailed-design/channel-host.md) | ChannelModule/ChannelHost：三形态/入站注入/有序出站 |
| [detailed-design/sentinel-evaluator.md](detailed-design/sentinel-evaluator.md) | SentinelEvaluator：轮询/判定/nudge/escalate/episode |
| [detailed-design/notifier.md](detailed-design/notifier.md) | Notifier：多通道通知/ReplySink/fail-safe/K1–K6 |
| [detailed-design/mcp-adapter.md](detailed-design/mcp-adapter.md) | MCPToolAdapter：OpenAPI→工具/scope/有界脱敏 |
| [detailed-design/approval-service.md](detailed-design/approval-service.md) | ApprovalService：请求/决定/过期/撤销未决 |
| [detailed-design/plugin-host.md](detailed-design/plugin-host.md) | PluginHost：三形态宿主/协商/生命周期/热更新 |
| [detailed-design/cli.md](detailed-design/cli.md) | CLI：命令↔API/全局参数/退出码/--follow |
| [detailed-design/observer.md](detailed-design/observer.md) | Observer/Health：追踪/指标/日志/healthz/readyz |
| [detailed-design/object-store.md](detailed-design/object-store.md) | ObjectStore：内容寻址/大对象/storage_ref/回收 |

## 与 Hive 的关系

借用的是**语义与不变量**，不是引擎与界面：

- 借：trigger 的两种来源、webhook 的 202 语义与注入格式、channel 的插件隔离边界、sentinel 的 park → escalate → reply → resume 状态机、event bus 的“信号与事实分离”、本地 JSON 定义的可编辑性、MCP 注入（Hive 的 queen-mail MCP）。
- 改：用 ACP 替代 Hive 自研的 agent loop；用常驻进程替代每回合拉起；用 SQLite + outbox 承载单机运行时（规模化换 Postgres），同时保留并规范化人类可编辑的 JSON 定义面；用多租户 API 替代单机 dashboard（核心 runtime 无自带 UI，`app` 集成 WebUI/CLI 作为单一产品交付，仍只消费公开 API）；用强制签名/去重/重放补上 Hive webhook 的缺口；把 Hive 的本地 JSON 从“唯一存储”升级为“三面同源中的一个可编辑面”。
- 不做：colony/worker/tracker、queen mail 编排、记忆与 soul、Hive 式多 agent 组织图、模型网关、独立桌面控制台。运行时的职责边界是会话、触发器、Webhook、发件器、通道、升级、审批、用量、审计这些资源与服务；任何呈现都留在客户端（`app` WebUI / TUI / SDK / 第三方）。

## v1 非目标

- 不做通用 agent 框架，不做 workflow/DAG 编排引擎。
- 不内置工具市场，不替代 ACP agent 自己的工具链。
- 不承诺 OS 级沙箱；ACP 权限是 `session/request_permission` 审批边界，不是安全容器。
- 作为 ACP Client **禁用全部 `fs/*` / `terminal/*` 客户端方法与 ACP 认证方法**（`authenticate` / `auth/login` / `logout` / `auth/logout`）；agent 用自己的工具与自有权限，凭据经 env / `secret_ref` 注入；恢复/继续会话优先 `session/resume`。
- v1 不做 ACP 远程传输（Streamable HTTP/WebSocket 尚未稳定）；agent 进程与 supervisor 同机。
- v1 不做 Hive 的 colony 多 worker 扇出；一个会话就是一个 agent 会话。
- 核心 runtime 不捆绑特权 UI；`app` 集成 WebUI/CLI 作为单一产品交付，但开会话、发消息、管触发器、处理升级、审批权限仍全部经同一套公开 API 完成；TUI 只是最顺手的客户端，不是特权入口。
- MCP 不暴露原始文件读写、shell、任意 URL、审批决定、升级回复或出站回调订阅；agent 不能批准自己的高风险动作、不能回复自己的升级、不能修改自己的监督策略；完成只能声明本会话。
- 文件面 v1 只支持严格 JSON（不支持 YAML/TOML），不承载投递记录、升级状态、发送历史等运行时事实。

## 成功标准

以下五项用于 v1 运行时。Fleet 的自主性、质量、时效和成本另按 [PRD](docs/11-prd.md) §7 验收。

1. 同一套 API 能接入至少 3 个真实 ACP agent，且能力差异可被诚实暴露。
2. 会话常驻后，短回合的首 token 延迟显著低于每回合冷启动（目标：p50 降低 60% 以上）。
3. 外部事件到 agent 回合的链路可重放、可去重、可审计，进程重启不丢事件、不重复执行。
4. 无人值守的 park 能被 Sentinel 正确升级，人的一次回复能续跑同一会话，且不重复通知、不重复升级；agent 能显式声明完成，完成后不再被 nudge/escalate。
5. 同一份定义可以被“人改 JSON 文件 / 人用 TUI 或 API / agent 用 MCP”三种方式修改，最终收敛到同一资源与同一 generation；并发冲突不会被静默覆盖。
