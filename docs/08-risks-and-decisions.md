---
type: Decisions
title: "08 · 决策、风险与开放问题"
description: "ADR、风险登记与开放问题"
tags: [decisions]
status: stable
---

# 08 · 决策、风险与开放问题

## 1. 架构决策记录（ADR）

### ADR-001：底层只做 ACP，不自研 agent 引擎

**状态**：已定。

**背景**：自研 agent loop 意味着长期维护 LLM 调用、工具协议、上下文管理、模型兼容，且会与快速演进的 coding agent 正面竞争。

**决策**：ACP Prod 只做 ACP client + 运行时机制。agent 的循环、工具、记忆、规划全部由外部 ACP agent 提供。

**后果**：
- 正面：聚焦运行时价值；一个协议接入多个 agent；不与 agent 厂商竞争。
- 负面：能力受 adapter 质量限制；不同 agent 的能力差异必须诚实暴露；无法控制 agent 内部行为。

### ADR-002：会话常驻，而非每回合拉起

**状态**：已定。

**背景**：Hive 的 ACP queen 规格选择每回合 spawn；其常驻评估认为常驻只摊薄启动成本，代价是进程数、内存、监督复杂度。

**决策**：常驻是产品前提。每会话一个长活进程，支持空闲回收、最大生命周期、LRU、崩溃退避、resume。

**后果**：
- 正面：低延迟、连续上下文、流式事件、可随时打断/续跑。
- 负面：必须做进程上限与回收；崩溃影响面更大；凭证存活更久；断点恢复依赖 ACP 能力。
- 约束：没有 `idle_ttl` / `max_resident_sessions` / 看门狗的常驻实现不允许上线。

### ADR-003：Headless 核心 + 单二进制 App，TUI / API / 文件 / MCP 同权

**状态**：已定（修订自早期“Web 控制台是主入口”；2026-12-06 再修订：`app` 集成 WebUI 作为单一产品交付，核心 runtime 仍 headless）。

**背景**：产品本质是一个运行时（harness），UI 不该被塞进运行时；而用户已经在 Claude Code / Codex / Pi-Agent 这类 TUI 里工作。早期设想带 Web 控制台，会把呈现与契约绑死，也让运行时背上前端负担。现在的交付决定是：核心 runtime 保持 headless，单二进制 `app` 把 runtime、内嵌 WebUI 与 CLI 集成在一起，作为同一个产品的默认客户端。

**决策**：核心 runtime 是 headless，**不设特权 UI**；交付形态 `app` 集成内嵌 WebUI + CLI。所有能力经公开 `/v1` + JSON 文件 + MCP 暴露；WebUI、TUI 都只是这些能力的客户端之一，且与 ACP 共用同一 agent 内核。任何客户端里都不做隐藏能力。

**后果**：
- 正面：核心运行时与界面解耦；`app` 提供开箱即用的默认 WebUI；契约驱动；自动化与人工同一套语义；可测试；TUI 可直接复用。
- 负面：`app` 需要维护内嵌 WebUI 与前端构建；独立界面仍交给 TUI/SDK/第三方。
- 约束：新增能力必须先有 API 端点 + JSON schema 设计；不能先做某个客户端的私有功能。

### ADR-004：Go 单实现

**状态**：已定。

**背景**：Hive 同时维护 Python 与 Go，带来大量逐字对齐成本。

**决策**：单一 Go 实现；stdlib 优先；不维护第二语言运行时。

**后果**：
- 正面：单二进制、进程管理简单、部署轻。
- 负面：核心 runtime 没有自带 UI；单二进制 `app` 需要维护内嵌 WebUI；TypeScript SDK 仍需维护（供 TUI/第三方消费）；部分生态库不如 Python 丰富。

### ADR-005：SQLite + Outbox 为 v1 事实源，Postgres 用于规模化

**状态**：已定（v1，修订自“Postgres 为 v1 事实源”）。

**背景**：需要可靠事件与任务队列，又不想一开始就背 Kafka/NATS；产品参考 Hive，v1 目标是单机可跑。

**决策**：v1 默认 **单机 file + SQLite**：JSON 文件是配置权威（`file` provider，见 ADR-028），SQLite（WAL）是运行时事实源与队列（事务 + 租约列抢占，单写者），状态变更与 outbox 同事务。Postgres 是规模化形态的等价替换（`SKIP LOCKED`、分区）；换存储不改资源与事件语义。两者都不引入独立消息队列。

**后果**：
- 正面：少一个基础设施；事务一致；调试简单。
- 负面：高吞吐时数据库压力大；需要分区与索引治理。
- 触发条件：事件写入或队列延迟成为瓶颈时，再评估 NATS/Redis。

### ADR-006：Webhook 与 Trigger 拆成独立资源

**状态**：已定。

**背景**：Hive 把 webhook 作为 trigger config 的字段，导致 secret 无法独立管理、一个 path 只能对应一个触发器、投递不可审计。

**决策**：`WebhookEndpoint` 负责入口与安全；`Trigger` 负责匹配与注入；一个入口可扇出多个触发器。

**后果**：
- 正面：安全边界清晰；可重放；可多路复用。
- 负面：资源多一层；创建流程需要两步（先 endpoint 后 trigger）或提供组合创建接口。

### ADR-007：权限默认拒绝，审批独立于模型

**状态**：已定。

**背景**：无人值守场景没有 TTY；如果未决请求默认放行，等于把安全交给模型。

**决策**：非交互默认 deny/fail closed；审批是独立资源，由 API 的人工或策略决定；调用 `turns` 的模型不能批准自己触发的权限。

**后果**：
- 正面：安全默认值正确；审批可审计。
- 负面：无人值守时会因未批而失败；需要用户配置合理的 per-tool 规则。

### ADR-008：Sentinel 通知走 Registry，默认 Inbox + Callback

**状态**：已定。

**背景**：Hive 硬编码 telegram/slack/hive，导致新通道要改多处；Slack 入站还缺 dialer，形成“只能发不能回”。

**决策**：Notifier 接口 + registry；默认 `inbox`（API 收件箱）与 `callback`（客户 webhook），不依赖外部平台即可闭环；email/channel 后接。

**后果**：
- 正面：M3 可独立上线；新增通知通道不改状态机。
- 负面：需要定义清晰的 notifier 契约与投递记录。

### ADR-009：不做 colony / tracker / 多 agent 扇出

**状态**：已定（v1）。

**背景**：Hive 的 colony 是另一个产品层，解决多 worker 协作与共享任务表。

**决策**：一个会话一个 agent；需要扇出时由 agent 自己的工具或上层系统编排多个会话。

**后果**：
- 正面：范围可控；运行时简单。
- 负面：不能直接替代 Hive 的 colony 场景；未来若要做，需单独立项。

### ADR-010：不承诺沙箱

**状态**：已定。

**背景**：ACP 权限只约束客户端回调（ACP Prod 禁用 fs/terminal 回调，见 ADR-023）；agent 自己的工具不受控。

**决策**：文档、API 说明、销售材料都明确“协议边界，不是安全容器”；企业版可选容器隔离，但不是默认承诺。

**后果**：
- 正面：避免虚假安全感与合规风险。
- 负面：对高安全要求客户，需要额外隔离方案。

### ADR-011：TUI 与 ACP 共用同一 agent 内核，运行时只做 harness

**状态**：已定。

**背景**：用户已经在 Claude Code / Codex / Pi-Agent 等 TUI 里工作；如果运行时另起一套 agent 实现，会出现“配置在 A、执行在 B”的割裂，也违背“不自研引擎”。

**决策**：同一个 agent 内核（同一二进制 / 同一 ACP adapter）既能在 TUI 里交互运行，也能被运行时以常驻会话托管。运行时只提供 harness：进程生命周期、回合队列、事件归一、权限、机制（trigger/webhook/sender/channel/sentinel）与 API；不实现 LLM 循环与工具。

**后果**：
- 正面：配置与执行同一内核，心智一致；运行时轻；换 agent 只是换 adapter。
- 负面：运行时能力受 agent 的 ACP 能力约束；能力差异需诚实暴露。
- 约束：任何“改行为”的需求优先落在 agent 或其配置，不塞进 harness。

### ADR-012：Sender 是出站投递抽象（email + outbound webhook），Message 通用

**状态**：已定。

**背景**：最初把 Sender 当成邮件；但“让 agent 的产出离开会话”本质是出站投递，邮件只是其中一种。客户系统、告警平台、内部网关需要的是签名 JSON 推送。

**决策**：`Sender(type=email|webhook)` 是投递端点；`Message(kind=email|webhook)` 是经它发出的消息。两者共用幂等、配额、状态机、重试与审计，差异只在 `spec` / `target`。webhook 是出站方向，与入站 `WebhookEndpoint` 对称；回复走对方入站入口，不在出站连接上“回话”。

**后果**：
- 正面：新增投递类型是加 `type`，不是加执行路径；email 与 webhook 共享可靠性机制。
- 负面：`Message` 字段是并集，需在 API/MCP 层校验 `kind` 与 `type` 一致。
- 约束：webhook 端点 URL 不可变，改地址=新建并重新审批。

### ADR-013：skill 不是 ACP 原语，运行时只注入不实现

**状态**：已定。

**背景**：ACP 标准能注入 `mcpServers`、`cwd`、`systemPrompt`、`additionalDirectories`，但没有“skill”对象；MCP 侧有 Skills Extension 在演进。

**决策**：MCP 走标准注入；skill 通过文件发现 / MCP prompts-resources / `systemPrompt` 三条路径投递，按 agent 能力协商；运行时只注入与门控，不实现 skill 执行。

**后果**：
- 正面：不对 ACP 做不存在的承诺；skill 生态随 agent/MCP 演进自然获得。
- 负面：不同 agent 的 skill 能力不一致，需要 per-agent 文档与诚实暴露。

### ADR-014：环境隔离（dev / test / uat / prod）是硬边界

**状态**：已定。

**背景**：dev 的触发器、Webhook、发件器、MCP token 若与 prod 共享数据库或密钥，一次误操作就能把测试流量打进生产，或把数据带出。产品面向多团队与自托管，环境隔离是刚需。

**决策**：`Environment(mode=dev|test|uat|prod)` 是隔离边界。资源按 `(workspace_id, environment_id)` 双作用域，跨环境访问 404。默认“一环境一部署”（独立 DB / 存储 / 密钥 / config / ingress）；同实例多环境为可选形态但逻辑隔离一致。环境间的配置提升只通过显式 `config/export` + `config/apply`（dry-run + diff），运行态不提升。

**后果**：
- 正面：误操作与数据外泄的爆炸半径被限制在单环境；测试流量不会进生产。
- 负面：多环境意味着多套部署与凭据，运维成本上升；需要一套提升流程。
- 约束：任何查询、密钥、endpoint 都必须带环境维度；prod 需显式 `is_production` 守卫。

### ADR-015：异常识别内嵌于运行时，确定性优先

**状态**：已定。

**背景**：无人值守时，agent 最常见的两种“看着在跑、其实无效”是**响应超时**（迟迟不出内容或整回合挂死）与**响应重复**（反复输出相同内容或相同工具调用，原地打转）。只靠 LLM 分类器既慢又不稳定。

**决策**：把 `response_timeout` 与 `response_duplicate` 作为 Supervisor/Sentinel 内建的**确定性**检测器：用计时器与归一化相似度判定，命中即发布 `anomaly.detected` 并按策略 `cancel / nudge / escalate`；LLM 分类器只作可选补充，不参与“是否超时/是否重复”的判定。

**后果**：
- 正面：卡死与空转能被稳定、低价、可解释地识别，不依赖模型质量。
- 负面：重复判定需调阈值，可能对“合理的再次确认”误报，需按 agent 调参。
- 约束：阈值进 `SupervisionPolicy`；检测信号与 `session.parked` 去重相互独立。

### ADR-016：配置热更新以 generation CAS 原子提交，在安全点生效

**状态**：已定。

**背景**：运行时是常驻服务。频繁改触发器、Webhook、发件器、通道与监督策略若每次都要重启，会打断会话、丢事件；但热更新若做成分散的内存补丁，又会出现“文件是新的、worker 还是旧的”和“并发改同一资源被静默覆盖”的一致性问题。

**决策**：所有配置变更（文件 watcher / API / MCP）走同一个 reconciler：解析校验 → diff → 以 `expected_generation` 做 CAS → 单事务提交资源行 + `generation` + 事件 + outbox + `applied.json`。提交后发进程内 `config.changed` 让 worker 失效缓存；规模化形态用 DB 轮询 / `LISTEN NOTIFY` 收敛。变更对“未来工作”生效，不撕裂进行中的回合/消息/升级（安全点，见 02 §5.2.3）。MCP token scope 不热更新。

**后果**：
- 正面：改配置不打断常驻会话；读者永远看到完整的一代配置；并发冲突显式且可解决。
- 负面：实现比“改内存变量”复杂，需要 CAS、对账与回写重试；规模化下收敛有有界延迟。
- 约束：generation 严格单调；启动必须对账；非法文件整份拒绝，绝不半套生效。

### ADR-017：EventBus 与 ACP loop 三层隔离，v1 不引入独立 broker

**状态**：已定。

**背景**：常驻 ACP agent 的 loop 可能长时间运行、崩溃、输出突发；event bus 承载 SSE、outbox、scheduler、evaluator 等实时路径。若二者共享执行资源或无界缓冲，一个慢 agent 或慢消费者就会拖垮 webhook 接收与事件流。

**决策**：按**进程 / 执行 / 背压**三层隔离：agent 始终是外部进程；每会话独立 pump 与有界队列；事件归一、持久化、SSE、outbox 各自独立 goroutine 池；ingress 永不等待 agent；所有队列有界并显式溢出。v1 用进程内 event bus + SQLite outbox，不引入 NATS/Redis 等独立 broker；规模化时 broker 只作 fanout 加速，事实源仍是数据库。

**后果**：
- 正面：故障域分离；webhook p99 与 SSE 稳定不受 agent 影响；单机零外部依赖。
- 负面：进程内隔离仍共享一个进程的 CPU/内存，需靠 LRU、`max_resident_sessions`、per-session 缓冲上限约束；跨节点 fanout 后置。
- 约束：禁止事件消费者同步驱动 agent；禁止无界队列；agent I/O 不在 DB 写关键路径。

### ADR-018：ACP 版本策略——v1 为稳定基线，v2 Preview 并行支持

**状态**：已定。

**背景**：ACP 当前稳定协议版本是 **v1**；**v2 处于 Preview**（`2.0.0-beta.4`，2026-11-23），官方明确“可构建、未冻结”。v2 重设计了 prompt 生命周期（`session/prompt` 只确认插入，完成与停止原因移到 `state_update`）、把更新统一为 upsert、**移除了 Client 侧 `fs/*` 与 `terminal/*`**（改为 Agent 拥有的展示型终端）、移除了 `session/load` 与 `session/set_mode`，并让子会话无需能力声明。详见 [10-acp-capabilities.md](10-acp-capabilities.md)。

**决策**：运行时按连接协商 `protocolVersion`，**同时实现 v1 与 v2 处理器**；v1 作为生产基线，v2 作为 opt-in Preview。所有差异（`state_update`、`idempotencyKey`、展示型终端、`subagent_update`、`tool_call/cancel`、`terminal/cancel`）用能力位门控；不假设任何 agent 支持 v2 或暴露子 agent。

**后果**：
- 正面：既服务现有 v1 agent，又能提前接入 v2；版本差异被显式建模，不会把 v2 语义套到 v1。
- 负面：双版本维护与测试成本；v2 Preview 可能继续变更。
- 约束：契约测试覆盖 v1/v2 两套；未知字段与未知枚举值必须安全忽略；`fs/*` 与 `terminal/*` 客户端方法一律禁用、不随版本分化（ADR-023）；恢复/继续优先 `session/resume`。

### ADR-019：接入面五面同源——CLI / API / WS / 文件 / SQLite 收敛到同一资源服务

**状态**：已定。

**背景**：产品核心是无自带 UI 的常驻运行时；交付形态 `app` 集成 WebUI/CLI。实际访问渠道不止一个：人写 JSON 文件、程序调 `/v1`、客户端要双向实时（不只是收事件）、运维要 CLI、本地又要落 SQLite。如果每个渠道各自实现一套读写与状态，就会出现“文件一套、API 另一套、WS 又一套”的分裂，破坏 generation/事件/审计的单源性。详见 [12-access-plane.md](12-access-plane.md)。

**决策**：所有接入面都必须落到**同一个资源服务**：同一次 generation CAS、同一事件日志（`seq`）、同一审计、同一幂等键语义。业务写面记为 `surface ∈ {file, api, mcp, cli, ws}`；**SQLite 不是业务写面**——它是唯一的本地持久层与事实存储，只由 runtime 写，外部仅通过 CLI 做只读/备份/完整性检查。WebSocket（`/v1/ws`，子协议 `acp.realtime.v1`）是**双向实时主通道**，SSE 是**单向降级出口**，两者共享同一 `seq` 游标（`Last-Event-ID` ≡ `resume_from`），可跨协议续传。WS 上的轻量命令（`turn.create` / `turn.cancel` / `approval.decide` / `escalation.reply` / `session.snapshot`）映射到既有 REST 语义，写入同样要求 `idempotency_key`。

**后果**：
- 正面：五面行为一致、可互相续传、可统一审计；新增渠道不改资源语义。
- 负面：需在资源服务层统一约束（不能各面私自开写路径），并维护 WS/SSE 两条实时广播的一致性。
- 约束：任何接入面不得绕过资源服务直接写 SQLite；WS 命令是 REST 的等价投影，不得演化为第二套 API。

### ADR-020：CLI 是薄客户端，不是 UI，也不是第二套 API

**状态**：已定。

**背景**：运维与人需要一个舒服的命令行入口，但产品原则要求“机制即 API”“核心 headless”。若把 CLI 做成自带状态、独立语义的客户端，它就会漂移成第二个事实源。

**决策**：`acp-prod` CLI 是**薄客户端**：每条命令都翻译成公开 `/v1`（或 WS 命令）的调用，不持有自己的资源模型、不做本地缓存作为权威、不新增服务端没有的能力。配置存 `~/.config/acp-prod/config.json`（0600），支持多 profile 与显式环境；退出码固定（0 成功 / 2 用法 / 3 未找到 / 4 认证授权 / 5 冲突 / 6 前置条件 / 7 限流 / 8 超时 / 9 服务不可用，权威定义见 [12-access-plane.md §6.5](12-access-plane.md)）。它服务于脚本与人类操作，不承担交互式 TUI 的职责。

**后果**：
- 正面：CLI 与 SDK/API 同源，契约测试可复用；不会成为特权后门。
- 负面：CLI 能力受 API 边界约束（刻意为之）；复杂交互仍交给 `app` WebUI/TUI/第三方客户端。
- 约束：CLI 的关键路径纳入与 SDK 相同的契约测试；任何 API 语义变更同步反映到 CLI，防止漂移（见 R27）。

### ADR-021：Channel 与 Sentinel 插件化/模块化

**状态**：已定。

**背景**：平台接入（Slack/Telegram/…）和无人值守判定（超时/重复/分类/通知）都会持续演进，且各自依赖不同 SDK 与策略。若把它们硬编码进运行时，会让内核与平台/模型耦合、无法独立升级，也无法让客户替换自己的检测或通知。

**决策**：
- **Channel** 以模块为单位，同一接口支持三种集成形态：`builtin`（随二进制）、`source`（Go 源码包构建期链接）、`process`（独立进程 + `acp-channel/1` 协议 + manifest）。Host 只做生命周期、绑定解析、去重、出站队列与背压，不链接平台 SDK。支持协议/能力协商（`process`）、安全点热更新、按通道隔离失败域。
- **Sentinel** 同样是模块化，但**只有 `notifier`（消息发/收）可插拔**，且同样支持 `builtin`/`source`/`process` 三形态；`detector`（确定性）、`classifier`、`action` 是 Kernel 内建模块，per-session 在 `supervision.json.modules` 选择。内置 detector（`response_timeout`/`response_duplicate`）优先，分类器只在模糊停车时调用。
- **硬约束**：detector 禁止调用 LLM/网络且必须确定性；classifier 坏输出=`errored` 不动作；`approval.decide` 永不是动作；模块只允许管理员安装/注册，MCP/agent 不能安装或改 `entrypoint`。

**后果**：
- 正面：平台与通知传输可独立演进、可替换；内核保持平台/模型中立；`process` 形态隔离失败域。
- 负面：`process` 形态引入协议与进程管理成本；需契约测试与版本兼容策略；`builtin`/`source` 成本低但需随二进制发布。
- 约束：模块不得绕接口直连 DB/EventLog/session；`process` 只接收 bounded 信封；资源上限与超时；签名/allowlist 建议；详见 [05-mechanisms.md](05-mechanisms.md) §4.9 / §5.11。

### ADR-022：Sentinel 机制与实现解耦——只解耦 Notifier

**状态**：已定。

**背景**：Sentinel 的判定（停车检测、确定性优先、升级、去重、回复路由）是机制，必须稳定、可审计；只有“消息怎么发、回复怎么收”会因客户环境而变（邮件、IM、webhook、工单系统）。如果把 detector/classifier/action 也拆成外部 Provider，会为每个组件引入独立进程、协议与故障面，收益低、复杂度高。

**决策**：
- **Kernel 拥有一切判定与执行**：tick 调度、确定性优先顺序、signal 仲裁、固定动作词表、escalation 状态机、去重、回复解析、持久化、审计与全部会话副作用；detector/classifier/action 是 Kernel 内建模块，只按策略配置，不作为外部端口。
- **唯一跨出的接口是 Notifier**：`Send(Notification) → Delivery` 出站，`ReplySink(Reply)` 入站；Kernel 负责回复归属，notifier 不解释 token、不改状态。
- Notifier 支持 `builtin`/`source`/`process` 三种集成形态（§4.9）：内建与 Go 源码包同进程，外置进程才用 JSON-RPC；三者实现同一逻辑接口，互换不改变判定。
- 跨边界只有**有界、脱敏的 Notification 信封**（≤16 KiB，无 `session_id`/密钥/绝对路径）；Notifier 无状态、无 DB/EventLog/session 直连。
- Notifier 失败一律 fail-safe（换下一个 / 保持 `open`），不产生反向决策；确定性路径既不依赖 classifier 也不依赖 notifier。

**后果**：
- 正面：机制稳定、通知传输可替换且可独立发版；“模块化 ≠ 独立进程”，默认内建即可运行；失败域只在投递侧。
- 负面：外部 notifier 仍需信封 schema 与协议版本协商；需要契约测试与兼容策略。
- 约束：`notification_id` 幂等；入站回复不可信、由 Kernel 路由；不变量 K1–K6。详见 [05-mechanisms.md](05-mechanisms.md) §5.12 与 [13-cfg-dfg.md](13-cfg-dfg.md) §8.2。

### ADR-023：禁用 ACP 的 `fs/*` 与 `terminal/*` 客户端方法

**状态**：已定。

**背景**：ACP v1 允许 Agent 通过 `fs/read_text_file`、`fs/write_text_file` 与 `terminal/create|output|wait_for_exit|kill|release` 把文件读写和命令执行交给 Client 完成；v2 已删除全部这些客户端方法，改为 Agent 自己执行、Client 只读展示。若在 v1 提供它们，产品就出现“v1 执行面 / v2 展示面”的版本分化，并被迫维护 root set、符号链接/原子写、终端生命周期等一整套执行与安全逻辑，扩大攻击面。详见 [10-acp-capabilities.md](10-acp-capabilities.md) §7。

**决策**：**全部 `fs/*` 与 `terminal/*` 客户端方法禁用**。作为 Client，我们不声明 `fs.readTextFile`、`fs.writeTextFile`、`terminal` 能力，不实现任何对应方法；agent 发起的此类请求按能力未声明返回 `-32601 Method not found`。agent 的文件与命令操作由它自己的工具在其自身权限下执行，Runtime 不做执行面。v2 的展示型终端（`terminal_update` / `terminal_output_chunk`）只只读展示，可选支持 `terminal/cancel`（Client→Agent）。

**后果**：
- 正面：v1 与 v2 在这条边界上行为一致；不承担执行面的安全与兼容负担；Runtime 不因版本不同而行为分叉。
- 负面：依赖 Client 执行文件/终端的 v1 agent 不可用，需改用自带工具；需在 adapter 矩阵中显式标注该限制。
- 约束：不声明 `fs.*` / `terminal` 能力；请求一律 `-32601`；不提供 root set / 原子写 / 终端生命周期；`terminal/cancel` 仅控制 Agent 拥有的展示型终端。

### ADR-024：禁用 ACP 认证方法，凭据走注入

**状态**：已定。

**背景**：ACP 的认证在 v1 是 `authenticate` / `logout`，v2 改为 `auth/login` / `auth/logout`，由 Client 调用来完成 Agent 认证；还包含“终端认证”（Client 在交互式终端复现 agent 调用，需声明 `auth.terminal`）。这些方法跨版本命名不同，且要求 Client 介入交互式认证流程。ACP Prod 是核心 headless 的常驻运行时，凭据已由配置层（env / `secret_ref`）在进程启动时注入，协议内认证既多余又制造版本分化与交互面。详见 [10-acp-capabilities.md](10-acp-capabilities.md) §13。

**决策**：**禁用 ACP 认证方法**。我们不实现、不调用 `authenticate` / `auth/login` / `logout` / `auth/logout`，也不声明 `auth.terminal` Client 能力；凭据一律经环境变量 / `secret_ref` 在进程启动时注入。声明了非空 `authMethods` 但仍可匿名工作的 agent 不受影响；若 agent 不认证就无法工作，握手后明确失败（`session.failed` + 明确错误，提示改用 env / `secret_ref`），不回退到协议认证。需要 ACP 认证才可用的会话不在 v1 支持范围。

**后果**：
- 正面：认证不跨版本分叉；凭据集中由配置层管理、可脱敏与轮换；Client 不承担交互式认证面。
- 负面：只支持“凭据可由启动环境提供”的 agent；纯协议认证型 agent 不受支持。
- 约束：不声明 `auth.terminal`；不调用四个认证方法；凭据不进 argv/协议/日志；认证型 agent 明确失败、不静默降级。

### ADR-025：不引入外部 judge；判定按层归属

**状态**：已定。

**背景**：参考实现 Hive（`go_hive`）里有两类 judge，用途不同：一是 **agent-loop judge**，在 agent loop 内部按 `AgentSpec.SuccessCriteria` 评回合/阶段质量，返回 `ACCEPT / RETRY / ESCALATE`，`RETRY` 把 `[Judge feedback]` 注入对话再跑一轮（`go_hive/go-hive/internal/agentloop/judge.go`、`conversation_judge.go`）；二是 **stall-check 概率裁判**，走 `typesafe` 协议 `POST {api_base}/systemone`，body 为 `{state, model, questions.answer:{type:"noul", instructions, criteria?}}`，取 `answers.answer.noul` 概率（0–1），20s 超时、失败只记日志、`p ≥ threshold` 才提醒，默认关且只提醒不代做（`go_hive/go-hive/internal/server/judge.go`、`docs/stall-check.html`）。二者解决的问题不同；Hive 文档里没有 "jev" 一词，对应的是 `typesafe` / `noul` / `systemone`。

在 ACP Prod 的边界里：agent loop 内部实现（LLM 调用、工具、记忆、反思、judge）全部归 ACP agent，运行时只做 harness（[01](01-hive-reference.md)）；AgentSession 是托管句柄而非状态本体，会话状态/目标在 agent 侧（[03](03-domain-model.md)），运行时只消费 `session/update` 与 `stopReason`。运行时的判停位置是 **Sentinel**：park 检测 + 确定性 detector（`response_timeout` / `response_duplicate`）+ 可注入 classifier（`ClassifyFn`、可选 `classifier_model`）→ `nudge / cancel / escalate / resolve`（[05 §5.3–5.4](05-mechanisms.md)、[11 FR-SEN4/12/13/14](11-prd.md)）；**完成判定归 agent（ADR-026）**，Sentinel 不做完成推断；v1 是单机 file + SQLite、要求零外部依赖（[06 §0](06-roadmap.md)）；只有 Notifier 是可插拔 Provider（[05 §5.11](05-mechanisms.md)、ADR-021/022）。

**决策**：

1. **不引入 agent-loop judge**。回合/阶段质量判定属于 agent；ACP Prod 不实现、不介入 success criteria，也不注入 `[Judge feedback]`，只用 `stopReason` 与事件做运行时判停。
2. **不把外部概率裁判（`typesafe`/`systemone`）作为必需机制**。v1 不依赖任何外部 judge 服务；判停由 Sentinel 的确定性 detector + classifier 完成。
3. **概率裁判只能作为 `ClassifyFn` 的一种可选适配器**。`classifier_model` 可指向任意模型/端点，`typesafe` 风格实现把 `p ≥ threshold` 映射为 verdict 后交回 Sentinel；它是内建 classifier 的模型实现，**不新增可插拔 Provider 边界**（仍只有 Notifier 可插拔）。
4. **若接入，必须**：默认关；失败 fail-safe（超时/坏 JSON/非 2xx → `errored`，不 nudge、不升级）；送入 judge 的 state 有界脱敏；**永不覆盖**确定性 detector 的事实判定（是否超时/是否重复仍由 detector 定）。
5. **值得借鉴的是信号而非 API**。把 Hive 的 "talk ≠ work"（回合结束 + `waiting` + assistant 承诺动作但本回合无工具调用）作为 classifier 输入或 detector 信号，喂给现有 Sentinel，而不是引入 `systemone` 依赖。

**后果**：
- 正面：守住"agent loop 归 agent"的边界；v1 零外部依赖、可单机跑通；唯一可插拔边界仍是 Notifier；判定保持确定性优先、可审计。
- 负面：运行时不原生提供 success-criteria 级质量判定，依赖 agent 自身；若客户确需独立于会话模型的强判别，须自行部署并只以 `ClassifyFn` 适配器方式接入。
- 约束：不实现 agent-loop judge；不内置 `systemone`/`typesafe` 客户端为必需路径；外部 judge 仅可作可选适配器、默认关、fail-safe、state 有界；确定性 detector 的结论不可被 classifier/judge 推翻。

### ADR-026：完成判定归 agent

**状态**：已定。

**背景**：运行时只观测到 `status=waiting`、`stop_reason`、可选的 plan；它不知道 agent 的 `goal` 与内部任务状态。此前用“`end_turn` + 无 open plan + 已 nudge”推断 `done`，本质是把 agent 的内部判断偷换成运行时推断：plan 未暴露时无法判，plan 暴露时也可能误判；分类器返回 `done` 更不可靠。

**决策**：
- **完成判定归 agent**。运行时不做完成推断；`end_turn`、无 open plan、分类器结论都不产生完成。
- 完成声明入口：agent 经 MCP `acp_session_complete`（scope `self`、风险 low、无 Approval），人经 API `POST /v1/sessions/{id}/complete`（scope `supervision:*`）；两条路径都只是显式声明，运行时都不做推断。
- 声明应用后写 `supervision_state.completed_at` / `completed_by`（`agent` 或 `human`）、发 `supervision.completed`、关闭当前 episode 的 open escalation（`resolution=completed`），不再 nudge/escalate；**不关闭 AgentSession**，下一次外部输入开启新 episode。
- 回合内声明挂起，回合成功时应用；回合失败/取消丢弃；open `permission` escalation 返回 `409 approval_pending`，完成不能代替审批。
- Sentinel 的 verdict 收敛为 `continue | needs_human | errored`；`Escalation.kind` 移除 `done`；完成不是 escalation，也不是 `AgentSession.status`。

**后果**：
- 正面：职责边界清晰（agent 拥有任务状态，运行时拥有监督机制）；不再依赖 plan 是否暴露；完成可审计、幂等。
- 负面：agent 可能虚假声明完成；运行时无法校验任务质量。以审计、事件、抽查控制，不承诺完成正确性。
- 约束：运行时不得从 `end_turn`/plan/分类器推断完成；完成声明不能批准 permission；完成后新一轮外部输入必须重置 episode。

### ADR-027：MCP 自服务边界收敛（被监督方不能自解升级/自关监督）

**状态**：已定。

**背景**：MCP 自服务的初衷是让 agent 管理自己的触发器、Webhook 与完成声明；但若把“升级回复”和“监督策略修改”也暴露给 `mcp:self`，被监督方可以回复自己的升级、关闭监督或放宽阈值，Sentinel 的人工闭环与无人值守保证会失效。自建触发器若没有预算，还会退化为无限自转。

**决策**：
- **`mcp:self` 不暴露 `acp_escalation_reply`**：升级回复只属于人（API / WS / channel / email）；agent 不能回复自己的升级。
- **`mcp:self` 不暴露 `acp_supervision_set`**：self 只能读监督策略；修改策略需要 `operator` + Approval，且不能借策略变更关闭监督。
- **完成声明单独存在**：`acp_session_complete` 是 self 的低风险工具，只作用于本会话、不涉及审批、不改变策略。
- **自建触发器预算**：`acp_trigger_create/update` 由服务端填充默认 `max_runs`/`expires_at`（不可无限）；连续自触发达到上限自动停用并发 `trigger.paused_budget`；`acp_trigger_run` 受每会话自触发速率限制。
- **审批不可自批**：`acp_approval_*` 仍只读；`approval.decide` 永不作为 MCP 工具或 Sentinel 动作。

**后果**：
- 正面：被监督方不能自解升级/自关监督；自转有界；MCP 权限面可审计。
- 负面：agent 不能自行放宽被卡住的策略，需要人介入；自建触发器的默认预算可能需要在部署时调参。
- 约束：self 越权返回 403（已移除的 `acp_escalation_reply` 返回 `-32601`）；升级回复只经人类接入面；完成声明只作用于本会话。

### ADR-028：配置权威源抽象为 ConfigProvider，file / db 为可替换实现

**状态**：已定。

**背景**：若把 `authority: file_authoritative | db_authoritative` 直接散落在 watcher、回写、对账与 API 各处，新增 DB 权威源会复制出第二套提交管线，且文件专属产物（`applied.json`、`conflicts/`、`rejected/`、`.lock`、防抖）会渗进核心。

**决策**：
- 定义 **ConfigProvider** 端口：`Load / Watch / Publish / Export` + `Capabilities{Watch, Writeback, CAS, Namespaces}`；Core（Validator + Reconciler + ResourceStore + EventLog）只依赖接口与能力。
- `file` 为 v1 默认（Watch + Writeback）；`db` 为未来实现（Watch 经 `LISTEN/NOTIFY` 或轮询，无 Writeback）。
- `authority` 保留为**预设**：启动时解析为 `Provider + Capabilities`，其余代码不再分支。

**边界**：Provider 管介质 I/O、监听/防抖、原子写、哈希、环境命名空间与迁移；Core 管解析、schema、语义、跨文件引用、diff、generation/CAS、事件、审计与安全点。Provider 不解析引用与 secret、不发事件、不暴露宿主机路径；Core 不 import `os`/`fsnotify`、不直接 SQL。

**替代方案**：① 保留 `authority` 条件分支（两套管线，拒绝）；② 独立配置服务（v1 过度，拒绝）；③ 文件与 DB 双写（一致性不可证，拒绝）。

**后果**：
- 正面：新增 DB 权威源不改 reconciler；文件专属细节下沉到 `file` provider；`GET /v1/config/status` 可暴露 provider 与能力。
- 负面：需要一次 provider 抽象重构；`db` 实现必须在 CAS、幂等与审计上对齐 `file`。
- 迁移：`config export` → 同一 apply 管线导入目标 provider，**不双写**；回滚走反向导出。

## 2. 风险登记

| # | 风险 | 可能性 | 影响 | 缓解 | 预警信号 |
| --- | --- | --- | --- | --- | --- |
| R1 | ACP 生态不成熟，adapter 能力参差 | 高 | 高 | capability negotiation；adapter matrix；真实 E2E；诚实 UI | 某 agent 在关键能力上频繁失败 |
| R2 | 常驻进程泄漏/僵尸 | 中 | 高 | 进程组、launchId、看门狗、回收、压测 | 节点进程数/内存持续上升 |
| R3 | 常驻内存/上下文无限增长 | 高 | 中 | `max_lifetime`、回合数回收、usage 监控 | 单会话内存/上下文超阈值 |
| R4 | 权限被误认为沙箱 | 中 | 高（安全/合规） | 明确文案；默认拒绝；安全评审 | 客户以为已隔离 |
| R5 | Webhook 被伪造/重放/打爆 | 中 | 高 | 强制签名、时间戳、去重、限流、body 上限 | 401/429 激增；delivery 异常 |
| R6 | 邮件进入垃圾箱/域名被封 | 中 | 高 | SPF/DKIM/DMARC、抑制、配额、投诉率熔断 | 退信/投诉上升 |
| R7 | 通道单向（能发不能回） | 中 | 中 | 验收强制入站；单向显式标记；不用于 Sentinel 回复 | 平台无入站能力 |
| R8 | Sentinel 误升级/漏升级 | 中 | 中 | 确定性优先；分类器失败不动作；持久化状态；人工反馈 | 升级解决率低/重复升级 |
| R10 | 冷恢复失败 | 中 | 中 | 优先 resume；失败明确报错；不静默新建 | resume 失败率上升 |
| R11 | 多租户越权 | 低 | 极高 | 强制 workspace 过滤；跨租户测试；审计 | 404/403 异常；审计告警 |
| R12 | 事件/日志泄露密钥 | 低 | 极高 | 脱敏、allow/block、密钥扫描、日志审计 | 扫描告警 |
| R13 | 数据库成为瓶颈 | 中 | 中 | 分区、索引、outbox 批处理；预留 fanout 方案 | 写延迟/队列深度上升 |
| R14 | 供应商锁定（某 agent/平台） | 中 | 中 | 协议中立；多 adapter；能力探测 | 单一 adapter 占比过高 |
| R15 | 商业模式不成立（自托管/托管两难） | 中 | 高 | 先验证自托管付费意愿；托管版按用量 | 试用转化低 |
| R16 | 文件/API 双写冲突导致丢写 | 中 | 高 | `generation` + `file_hash` + 锁 + 显式 `config_conflict` | 冲突率上升；`.conflicts/` 增长 |
| R17 | agent 借 MCP 提权、自批高风险动作、自解升级或自关监督 | 中 | 极高 | scoped token、默认 `mcp:self`、审批不可自批、**self 不暴露 escalation reply / supervision set**、完成声明审计、限流降级 | 大量 create/delete；越权 403；完成声明与实际情况不符 |
| R18 | outbound webhook SSRF / 数据外传 | 中 | 高 | URL 固定、私网拒绝、不跟随重定向、payload 上限、审计 | 私网解析拒绝激增；异常外发量 |
| R19 | skill 注入在不同 agent 间不一致 | 高 | 中 | 能力协商、per-agent 文档、诚实暴露 | 某 agent 找不到或误解 skill |
| R20 | dev/test 与 prod 串环境（误操作/数据外泄） | 中 | 极高 | 一环境一部署、`environment_id` 双过滤、独立密钥/ingress、跨环境 404、显式提升 | 跨环境 404 激增；prod 出现未知 source |
| R21 | 响应超时/重复误判（把正常慢回合或合理复述当异常） | 中 | 中 | 阈值可配、默认宽松、先 nudge 再升级、per-agent 调参、事件可审计 | 误取消/误升级率上升 |
| R22 | 热更新半套生效或 worker 读到旧配置 | 中 | 高 | generation CAS 原子提交、安全点生效、进程内通知 + 轮询兜底、启动对账 | 配置版本滞后；行为与文件不符 |
| R23 | agent loop 与 event bus 互相拖垮 | 中 | 高 | 进程隔离、独立 goroutine 池、有界队列、ingress 不等 agent | 事件延迟上升；webhook p99 恶化 |
| R24 | ACP v2 Preview 变更或 v1/v2 能力差异导致兼容性回退 | 中 | 高 | 版本协商、能力门控、双版本契约测试、未知字段忽略；v1 为生产基线 | 某 agent 在 v2 下行为异常；能力探测失败 |
| R25 | WebSocket 慢消费者/扇出放大拖垮事件分发或撑爆内存 | 中 | 高 | 每连接有界缓冲（2000 条 / 4MiB）、lag 即发 `lag`+`resync`、绝不阻塞写方、心跳与 pong 超时摘除；fanout 拓扑隔离 | 单连接积压、`lag`/`resync` 激增、分发延迟上升 |
| R26 | 直接改 SQLite 或 schema 漂移，绕过资源服务与 generation | 中 | 高 | SQLite 不对公网暴露、仅 runtime 写、单写者 `BEGIN IMMEDIATE`、schema 版本与迁移校验、`PRAGMA integrity_check` 巡检、外部仅 CLI 只读/备份 | 出现非 runtime 连接；迁移版本不一致；integrity 报错 |
| R27 | CLI 与 API 契约漂移（独立语义或版本落后） | 中 | 中 | CLI 只做公开 `/v1`/WS 的薄投影、复用同组契约测试 fixture、CI 校验退出码与错误 `code` 映射、禁止本地权威状态 | CLI 行为与 API 不一致；E2E 断言漂移 |
| R28 | 插件供应链/隔离失败（恶意或有 bug 的 channel/Sentinel 插件数据外泄或拖垮运行时） | 中 | 极高 | 仅管理员安装、签名/allowlist、process 隔离（builtin/source 用 panic 隔离）、无 DB 直连、资源上限与超时、detector 禁 LLM/网络、失败域隔离、审计 | 非白名单插件、资源异常、越权网络/文件访问 |
| R29 | 插件协议/版本漂移（能力缺失或行为不兼容） | 中 | 中 | manifest 声明协议与能力、握手协商、未知字段忽略、不兼容即 `failed`、契约测试覆盖内置插件 | 插件握手失败；升级后行为异常 |
| R30 | agent 虚假声明完成（任务实际未完成却调用 `acp_session_complete`） | 中 | 中 | 完成判定归 agent 是产品边界；完成入审计与事件、`summary` 可追溯、抽样复核；不承诺完成正确性 | 完成后很快出现同一问题；人工复核不通过 |
| R31 | agent 自建触发器无限自转（拉高成本/占用队列） | 中 | 高 | 默认 `max_runs`/`expires_at`、连续自触发上限、每会话自触发速率限制、超限自动停用 + `trigger.paused_budget`、告警 | 单会话 trigger run 激增；连续自触发回合数上升 |

## 3. 开放问题

| # | 问题 | 为什么重要 | 需要谁决定 | 建议默认 |
| --- | --- | --- | --- | --- |
| Q1 | v1 是否强制要求容器隔离 agent？ | 影响安全承诺与部署复杂度 | 产品 + 安全 | 不做默认；企业版可选 |
| Q2 | v1 是否以单机 file + SQLite 为基线？ | 决定默认部署与代码分支 | 工程 | 是（参考 Hive）；SQLite 为 v1 默认与主要路径，Postgres 为规模化等价后端 |
| Q3 | 是否提供官方 UI / SDK？ | 影响获客与易用性 | 产品 | 核心 runtime 不设特权 UI；单二进制 `app` 集成默认 WebUI，开源核心 + TypeScript SDK；独立界面仍交给 TUI/第三方 |
| Q4 | Sentinel 分类器是否默认独立小模型？ | 影响成本与准确性 | 产品 + 算法 | 默认复用会话模型，可配置独立模型 |
| Q5 | 是否支持 ACP 远程传输？ | 影响跨机部署 | 工程 | v1 不做；等上游稳定 |
| Q6 | 邮件是否只做通知，不做营销？ | 影响合规与滥用风险 | 产品 | v1 只做通知/事务邮件 |
| Q7 | 是否接受“单向通道”？ | 影响 Sentinel 可用性 | 产品 | 接受但显式标记，不能作为回复入口 |
| Q8 | WS 是否替代 SSE？ | 影响实时通道的主/备取舍 | 工程 | WS 为双向实时主通道，SSE 保留为单向降级；二者共用 `seq` 游标，可跨协议续传 |
| Q9 | SQLite 是否可被外部直连？ | 影响事实源与 generation 的单源性 | 工程 + 安全 | 否；只有 runtime 写，运维仅经 CLI 只读/备份；不对公网暴露 |
| Q10 | 多 agent 协作何时做？ | 影响范围与竞争定位 | 产品 | 不进 GA；观察真实需求 |
| Q11 | 是否提供 Hive 迁移工具？ | 影响已有用户迁移 | 产品 | v1 只提供字段映射文档 |
| Q12 | 事件保留 30 天是否足够？ | 影响审计与成本 | 产品 + 合规 | 默认 30 天，企业可配 |
| Q13 | 15 §12 的 5 个开放问题（completion_summary、完成撤销、`cancelled` 默认、`refusal` 默认、talk≠work 信号） | 影响完成语义与误报率 | 产品 + 算法 | 见 [15 §12](15-pause-vs-done.md)；v1 暂不引入新信号 |

## 4. 决策检查清单（每次重大变更）

1. 这个变更是否引入了第二套执行路径？如果是，拒绝。
2. 这个能力是否只能通过某个客户端使用？如果是，先补 API + JSON 定义。
3. 这个默认值在无人值守时是否安全？如果否，改成 fail closed。
4. 这个资源是否有明确的终态、幂等键、失败语义？如果否，补状态机。
5. 这个事件是否是“业务真相”？如果是，落到资源表，不要只发事件。
6. 这个改动是否会让租户隔离出现旁路？如果是，拒绝。
7. 这个功能是否可以用 ACP agent 自己完成？如果是，不要放进运行时。
8. 这个机制是否能在重启后恢复？如果不能，补持久化。
9. 这个 UI 动作是否有对应 API 与契约测试？如果没有，不算完成。
10. 这个决定是否需要记录 ADR？如果影响边界、默认值或安全，记录。
