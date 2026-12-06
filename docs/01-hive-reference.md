---
type: Reference
title: "01 · Hive 参考与取舍"
description: "Hive 概念对照：借用、改造与不移植的清单"
tags: [reference]
status: stable
---

# 01 · Hive 参考与取舍

本文只回答一个问题：**Hive 的哪些东西值得继承，哪些必须改，哪些坚决不搬。**

事实来源（hive 仓库，仅用于对齐语义，不构成本工程的依赖）：

- `go_hive/docs/acp-client-design.html`、`acp-queen-spec.html`
- `go_hive/docs/channels-architecture.html`、`channels-host.json`
- `go_hive/docs/triggers-webhook.html`、`webhook-set-trigger-design.html`、`timer-trigger-capabilities.html`
- `go_hive/docs/senders-sentinel-architecture.html`、`sentinel-channel-integration.html`、`sentinel-park-seam.html`、`sentinel-classifier-llm.html`
- `go_hive/docs/event-bus.html`
- `go_hive/docs/claude-code-queen-resident-mode.html`

## 1. 继承：语义与不变量

| 继承项 | Hive 的做法 | 为什么保留 |
| --- | --- | --- |
| **单一执行原语** | 一切最终都变成“给会话注入一条 user 消息，跑一个回合” | 机制再多也不产生第二套执行路径；触发器、通道、Sentinel 回复全部复用同一入口 |
| **定义与运行时分离** | `triggers.json` 是持久定义；timer/webhook 是会话进程内运行时 | 定义可跨重启、可复用；运行时挂了不丢配置 |
| **202 语义** | Webhook `202 {"status":"accepted"}` 只代表事件已发布，不代表任务成功 | 入口必须快速返回，长任务异步执行；调用方用事件/状态查询结果 |
| **注入格式** | `[TRIGGER: type/id]` + `Task:` + JSON payload，`is_trigger=true` | 模型看到明确来源；UI/日志可区分触发消息与用户消息 |
| **通道插件隔离** | 插件是独立进程，只说 `hive-channel/1`；宿主只做发现、启停、会话代理、输出提取 | 平台 SDK 崩溃不拖垮宿主；换平台不改内核。ACP Prod 泛化为 builtin/source/process 三种集成形态（05 §4.9） |
| **通道只暴露 6 个方法** | `OpenSession / Send / Subscribe / SetTitle / Judge / Unsubscribe` | 插件不依赖 agent 内部结构；这是最重要的接缝 |
| **每会话有序输出 + 有界队列** | 256 条，满则丢最旧，seq 缺口提示 | 慢平台不阻塞 agent；丢帧可被调用方感知 |
| **Sentinel 的 park 状态机** | park → classify → nudge / escalate → 等回复 → resume；完成由显式声明产生 | 无人值守的核心；直接复用其判定顺序与降级语义；**完成判定不移植为运行时推断**（[15](15-pause-vs-done.md)） |
| **确定性优先于 LLM** | 硬阻塞、预算耗尽、`response_duplicate`（loop breaker）不调分类器 | 分类器失败时系统仍能正常工作 |
| **升级记录落盘** | 每个 escalation 一个 JSON，跨重启可恢复回复 | 回复可能晚于进程重启；内存状态不可靠 |
| **事件是信号，不是账本** | 环缓冲 + SSE；业务真相在 tracker/tasks/conversation | 避免把“必须送达”的业务状态放在会丢的通道里 |
| **权限默认拒绝** | 非交互场景 unresolved → deny/fail closed | 无人值守时，“没批”不能等于“放行” |
| **fs/terminal 根目录约束** | root set、symlink/hardlink 检查、原子写 | ACP Prod 不使用 client 侧 fs/terminal 回调（全部禁用，ADR-023）；agent 用自己的工具与自身权限，Runtime 不做执行面 |

## 2. 概念映射

| Hive | ACP Prod | 说明 |
| --- | --- | --- |
| queen session | **AgentSession** | 一个常驻 ACP 会话；所有客户端的共同寻址单位 |
| agent loop / queen turn | **Turn** | 一次 `session/prompt`；排队、取消、结束原因 |
| ACP queen（外部 agent） | **Agent** + **AgentSession** | Agent 是 argv/env 定义；Session 是它的活实例 |
| `triggers.json` + timer/webhook | **Trigger** + **WebhookEndpoint** | 拆开：入口（endpoint）与规则（trigger）独立管理 |
| event bus | **EventLog** + **EventSubscription** | 持久事件日志 + SSE/回调订阅 |
| senders（sender pool / send log / suppression / threads） | **Sender** + **SenderPool** + **Message** + **Suppression** | 出站投递抽象：email + outbound webhook；状态与配额改为服务端事务 |
| channel / hive-channel/1 | **Channel** + **ChannelBinding** + **Channel Protocol** | 账号与绑定拆开；协议版本化为 `acp-channel/1` |
| sentinel / escalation / notifications.json | **Supervision** + **Escalation** + **Approval** | per-session 策略；通知走 Notifier registry |
| park reason | **Session.status = waiting** + `wait_reason` | API 可见的显式状态 |
| Hive Inbox | **inbox / web channel** | 默认通知出口是经 API 暴露的 inbox；`web` 只是可选通道 |
| colony / worker / tracker | *不移植* | 不在本产品范围 |
| queen mail | *不移植* | 多 agent 协作留给上层产品 |

## 3. 有意改造

### 3.1 常驻，而不是每回合拉起

Hive 的 ACP queen 规格明确写着“**不做进程常驻**：与 CC queen 一致，每回合拉起一次 agent 进程”；其 Claude Code 常驻评估也得出“常驻的是状态，不是进程”的结论。ACP Prod 反过来：**进程常驻是产品前提**。

理由：

- 短回合场景下，spawn + initialize + MCP 握手的固定开销占比过高。
- 会话需要“随时可被 Sentinel 打断、被人经 API/TUI 插话、被通道消息续接”，一次性进程模型需要频繁冷恢复。
- 常驻才能稳定提供流式事件、取消、权限请求与会话状态的连续体验（ACP `terminal/*` 客户端回调已禁用，见 ADR-023）。

代价与约束（必须在架构里兑现）：

- 每会话一个进程 → 必须有 `max_resident_sessions`、LRU 淘汰、`idle_ttl`、最大生命周期。
- 进程崩溃影响后续回合 → 必须有看门狗、退避重启、失败回合明确标记。
- 内存/上下文增长 → 依赖 agent 自己的 compaction；暴露 usage；可配置“N 回合后回收重建”。
- 凭证存活时间变长 → env 白名单、最小权限、进程级隔离。

### 3.2 Webhook 从“触发器配置里的一个字段”变成独立资源

Hive 里 webhook 是 `trigger_type=webhook` 的一种 config：`path / methods / port`，只监听 `127.0.0.1`，secret 字段存在但创建流程不设置，因此实际无鉴权；无去重、无重放、无投递记录。

ACP Prod 拆成 **WebhookEndpoint（入口）** 与 **Trigger（规则）**：

- 入口负责公网可达、签名、时间戳、去重、限流、body 上限、投递记录、重放。
- 规则负责“收到什么事件、注入到哪个会话、渲染成什么任务”。
- 一个入口可扇出到多个触发器；secret 可独立轮换；投递可独立审计。

### 3.3 通道从“配置文件里的 command”变成 API 可管理的资源

Hive 的 Go 通道只能通过 `configuration.json` 的 `channels.<name>.command` 静态配置，且 Python entry-point 插件不能直接复用。ACP Prod 把通道做成：

- **Channel**：平台账号/插件实例，含凭据引用、状态、健康检查。
- **ChannelBinding**：会话与平台目标的绑定（会话 ↔ 群/私聊/线程）。
- 创建、启停、轮换凭据、查看状态全部有 API；配置文件只是部署时的默认值。

### 3.4 Sentinel 通知走 Notifier Registry，而不是硬编码三通道

Hive 的出站 `Notifier.Send` 和入站 `DefaultListenerFactory` 是 `switch telegram / slack / hive` 硬编码；新增通道要改多处接口。ACP Prod 定义统一的 **Notifier** 接口（callback / email / channel / inbox），Sentinel 只依赖接口：

- 默认通知器是 **outbound callback + API inbox**，不依赖任何外部平台即可上线。
- 之后接 Email / Telegram / Slack 只是注册新的 Notifier，不改 Sentinel 状态机。

### 3.5 事件落地从本地 JSONL 变成“日志 + outbox”

Hive 的事件总线是进程内 asyncio pub/sub，落盘是每会话 `events.jsonl`，环缓冲有界，SSE 队列会丢。ACP Prod：

- 事件写 SQLite（v1 单机）/ Postgres（规模化）作为**可查询日志**，不是业务真相。
- 出站回调走 **transactional outbox**，保证“状态变更”和“通知投递”至少一次。
- SSE 仍然有界，但溢出时明确发送 `resync` 并断开，不静默丢。

### 3.6 多租户与身份

Hive 是单用户本地应用：API 监听本机，没有工作区概念，session_id 是内部键。ACP Prod 从第一天就有：

- Workspace、用户、角色（owner/admin/operator/viewer）、API Key scopes。
- 对外资源 ID 与内部 `session_id` 解耦；第三方平台永远拿不到内部路径与内部 ID。
- 所有查询默认按 workspace 过滤；跨租户访问是 404，不是 403。

### 3.7 安全默认值

| 项 | Hive | ACP Prod |
| --- | --- | --- |
| Webhook 鉴权 | 实际无（secret 未接线） | 强制 HMAC-SHA256 + 时间戳 + 去重 |
| Webhook 网络 | 仅 127.0.0.1 | 公网入口（TLS 终止），可选 IP allowlist |
| 权限 | 非交互默认拒绝 | 同左，且审批走独立 API，不允许模型自批 |
| agent 可执行文件 | 配置/工具可指定 | 只能从 registry 选择；API 不接收任意 argv |
| 租户隔离 | 无 | workspace 级隔离 + 配额 + 审计 |

## 4. Hive 已知缺口 → 本产品的修复

| Hive 缺口（文档登记） | 影响 | ACP Prod 的处理 |
| --- | --- | --- |
| `secret` 未接线，webhook 无鉴权 | 任何本机进程都能触发 | 强制签名，密钥只在创建/轮换时返回一次 |
| 无去重/重试/落盘重放 | 重复请求 = 重复回合 | `delivery_id` 去重窗口 + 持久投递 + 手动重放 |
| 只监听 127.0.0.1，多会话同 port 冲突 | 无法公网接入 | 统一 ingress，按 endpoint key 路由，无端口概念 |
| REST 只允许创建 timer，webhook 只能由 queen 工具创建 | API 不完整 | 两种触发器都可通过 API 创建 |
| Slack 入站无 dialer（只能出站） | “能发不能回” | 通道验收强制包含入站；不支持则标记单向并禁止用于 Sentinel 回复 |
| Go 冷会话回复不支持 resume | 重启后回复丢失 | 统一 resume 路径；失败明确报错，不静默新建 |
| `held / nudge_count / last_report_sig` 只在内存 | 重启重复升级/不再催办 | 持久化到 `supervision_state` |
| 通道输出队列满丢最旧 | 静默丢消息 | 记录 `seq` 缺口并上报事件；关键消息不丢（见 05） |
| session_id 暴露给外部平台的风险 | 泄露内部结构 | 对外只用 conversation token / thread anchor |

## 5. 坚决不移植

- **colony / worker / tracker / playbook**：多 agent 扇出与共享任务表是另一个产品层。ACP Prod 的会话是单 agent；需要扇出时，由该 agent 自己的工具完成，或由上层系统编排多个会话。
- **queen mail / 组织图**：多 agent 通信模型不在 v1。
- **agent loop 内部实现**：LLM 调用、工具注册、记忆、反思、soul、skills 全部归 ACP agent。
- **前端 dashboard 的殖民地面板**：本产品不复制 Hive 的 dashboard；`app` 内嵌 WebUI 是公开 API 的默认客户端，第三方也可基于 API 自建界面。
- **Python/Go 双实现 parity**：本产品是单一 Go 实现，不背双端逐字对齐的历史包袱。
- **会话 fork/supersede / successor 链**：ACP 没有 fork 原语，v1 不提供；会话不能热切 agent，也不做 successor 解析。

## 6. 兼容性立场

- **不追求与 Hive 的二进制/文件格式兼容。** 不读 `~/.hive` 的 `triggers.json`、`notifications.json`、`sessions/`。
- **追求机制语义兼容。** 触发器注入格式、202 语义、Sentinel 判定顺序、通道六方法边界，尽量保持同名同义，方便从 Hive 迁移心智模型。
- **提供迁移方向，不提供自动迁移工具**（v1）：文档给出字段映射；真正迁移由使用方按 API 重建资源。

## 7. 一句话总结

> Hive 给了我们一张“机制应该长什么样”的图纸；ACP Prod 换掉地基（ACP 常驻）和外墙（无 UI 的 API 多租户运行时），保留承重结构（单执行原语、事件解耦、持久监督、默认拒绝）。
