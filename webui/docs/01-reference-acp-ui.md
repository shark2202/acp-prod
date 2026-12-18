---
type: Reference Analysis
title: "01 · acp-ui 参考分析与取舍"
description: "formulahendry/acp-ui 的架构、功能、可借用交互、不可沿用实现与许可证"
tags: [reference, webui, acp-ui]
status: draft
sources:
  - id: acp-ui-repo
    resource: https://github.com/formulahendry/acp-ui
    title: formulahendry/acp-ui
    author: "human:formulahendry"
    last_modified: "2026-12-04T00:00:00Z"
  - id: acp-ui-main
    resource: https://github.com/formulahendry/acp-ui/commit/cd9c3cb464a4b321bff652101953a64c07473e31
    title: "acp-ui main @ cd9c3cb（v0.1.16）"
  - id: acp-ui-license
    resource: https://github.com/formulahendry/acp-ui/blob/main/LICENSE
    title: "MIT License, Copyright (c) 2026 Jun Han"
---

# 01 · acp-ui 参考分析与取舍

> 参考快照：`formulahendry/acp-ui` `main` @ `cd9c3cb`（2026-12-04），`package.json` v0.1.16。
> 本文只分析**公开源码**，不运行其构建产物；引用行号以该快照为准。

## 1. 它是什么

acp-ui 是一个跨平台 ACP（Agent Client Protocol）客户端：Tauri 桌面/移动壳 + 可独立部署的 Web 构建。
它直接作为 ACP **Client** 与 agent 进程或远程 agent 通信：

- 传输：本地 `stdio`（Tauri 桌面）或 `WebSocket`（`ws://` / `wss://`，Web/移动）。
- 协议：JSON-RPC 2.0 / ACP 方法（`initialize`、`session/new`、`session/prompt`、`session/cancel`、
  `session/request_permission`、`session/update` 等）。
- 状态：会话、消息、工具调用、权限请求都在浏览器/桌面进程内维护；配置存本地。
- 定位：**agent 的通用聊天客户端**，不是运行时控制台。

关键结论：**它的能力上限是 ACP 协议本身**；它不知道 Approval 资源、Supervision、
Trigger、Webhook、Audit、多租户 workspace/environment，也没有服务端幂等与事件游标。

## 2. 源码结构与规模

快照 `src/` 共 28 个文件、约 7.5k 行（含 Vue SFC）：

| 层 | 文件 | 行数 | 作用 |
| --- | --- | ---: | --- |
| 应用壳 | `App.vue` | 920 | 侧栏/主区/流量面板/响应式/重连横幅 |
| 会话状态 | `stores/session.ts` | 968 | 连接、spawn、ACP 调用、消息归并、持久化 |
| 聊天 | `components/ChatView.vue` | 625 | 消息列表、Markdown、工具卡、输入、模式/模型 |
| 设置 | `components/SettingsView.vue` | 655 | agent 增删改、env、远程 URL |
| 流量 | `components/TrafficMonitor.vue` | 488 | JSON-RPC 帧检查器 |
| 协议桥 | `lib/acp-bridge.ts` | 468 | ACP SDK `Client` 实现、请求/通知分发、权限 resolver |
| 传输 | `lib/transport/*` | 531 | `AcpTransport` 抽象、stdio、WebSocket |
| 宿主抽象 | `lib/host/*` | 416 | Tauri vs Web 的存储/文件/进程差异 |
| 其他 | `SessionList`、`PermissionDialog`、`ToolCallCard`、`ModelPicker`、`ModePicker`、`CommandPalette`、`AuthMethodDialog`、`StartupProgress`、`EnvVarEditor` | ~1.9k | 交互组件 |
| 平台/遥测 | `lib/platform.ts`、`lib/telemetry.ts` | 200 | 能力限制、Application Insights |

技术栈：Vue 3.5、Vite 6、Pinia 3、vue-router 5、TypeScript 5.6、`@agentclientprotocol/sdk`、
`marked`、Tauri 2。Web 构建通过 `vite --mode web` 输出 `dist-web/`，延迟导入 stdio，避免把桌面代码打进 Web 包。

## 3. 架构要点

### 3.1 传输与协议解耦

`AcpTransport` 只要求 `send(json)`、`onMessage(cb)`、`onClose(cb)`、`close()`；
`AcpClientBridge` 在此之上实现 JSON-RPC 请求/响应关联、超时、权限 resolver、session/update 分发。
这套「传输无关 + bridge」分层值得保留，但**协议侧要换成 HTTP + SSE**，不是换一个 URL。

### 3.2 会话状态在客户端

`stores/session.ts` 自己维护 `messages`、`toolCalls`、`pendingPermission`、`availableModes`、
`availableModels`、`availableCommands`，并把 `SavedSession` 写本地 KV。它假设「客户端是会话事实源」。
ACP Prod 相反：**服务端 Session/Turn/Approval 是事实源**，客户端只做投影与缓存。

### 3.3 权限是阻塞式 RPC

`AcpClientBridge.requestPermission()` 把 agent 的 `session/request_permission` 挂起，
等 UI 调 `resolvePermission(optionId)` 后回一个 `selected/cancelled` outcome。
ACP Prod 把权限变成持久 `Approval` 资源：有 id、状态、过期、决策人、`remember` 规则，
并允许跨页面/跨设备处理。UI 交互可借鉴，**等待模型必须改为「列表 + 决策端点」**。

### 3.4 流量监视器

`TrafficStore` 记录每个 JSON-RPC 帧的方向、方法、id、payload、错误，`TrafficMonitor` 支持暂停、
展开、复制、自动滚动。对 ACP Prod，可对应为「事件信封 + HTTP 请求日志」检查器，
但不再有 ACP 方法名，改为事件 `type` 与 REST `method/path/status`。

## 4. 功能清单与可迁移性

| acp-ui 功能 | 实现要点 | 对 ACP Prod WebUI 的价值 | 结论 |
| --- | --- | --- | --- |
| 多 agent 选择/配置 | 本地 `agents.json` / `localStorage`，command/args/env 或 WS URL | 对应服务端 Agent 注册表；只读 + 可选管理 | 改造 |
| 会话列表 | 本地保存 + `session/load` 能力过滤 | 对应 `GET /v1/sessions`；服务端分页/过滤 | 改造 |
| 新建/恢复会话 | `session/new` / `session/load` | 对应 `POST /sessions`、`POST /resume`、`snapshot` | 改造 |
| 流式消息 | `session/update` 的 message/thought chunks | 对应事件 `turn.output.delta` / `turn.thinking.delta`（当前缺口 G-01） | 改造成投影 |
| 工具调用卡 | `tool_call` / `tool_call_update` | 对应 `turn.tool.started/completed`（G-01） | 改造成时间线 |
| 权限对话框 | 阻塞式 resolver，4 类选项 | 对应 Approval 收件箱 + 决策端点 + 过期 | 改造 |
| 模式选择 | `session/set_mode` + available modes | 对应 session config option（G-05） | 能力门控 |
| 模型选择 | `unstable_setSessionModel` | 同上；当前契约未暴露 catalog | 能力门控 |
| Slash commands | `available_commands_update` | ACP Prod 未投影到事件/API | v1 不提供 |
| 思考折叠 | `agent_thought_chunk` 聚合 | 对应 `turn.thinking.delta`（G-01） | 改造成投影 |
| 流量监视 | JSON-RPC 帧 | 事件 + HTTP 检查器 | 改造 |
| 环境变量编辑 | 每 agent env，Web 存 localStorage | 服务端 `env_allow`/`env_block`；不编辑密钥 | 只读/禁用 |
| 重连（前台恢复） | 页面可见时 reattach + `$/ping` | 对应 SSE 游标续传、可见性重连 | 借鉴 |
| 响应式/侧栏抽屉 | 窄屏抽屉、移动键盘策略 | 直接借鉴 | 借鉴 |
| 命令面板 | `/` 触发命令列表 | 对应全局命令面板（导航/动作） | 借鉴 |
| Tauri 桌面/移动 | 本地进程、文件系统、store | 不需要 | 不取 |
| 本地 stdio agent | spawn/kill/stderr | 浏览器不存在 | 不取 |
| Application Insights | 默认遥测 | 默认无遥测；需显式开启 | 不取 |

## 5. 可借用的交互（保留，不复制实现）

1. **三栏应用壳**：左侧导航/会话，中间主内容，右侧/底部可收起检查器；窄屏抽屉。
2. **会话工作区结构**：头部状态 + 消息/回合区 + 输入区 + 内联工具卡 + 权限请求。
3. **权限决策卡**：工具标题、kind、位置、选项按钮；危险动作有明确措辞。
4. **工具调用视觉语言**：图标/状态色/可展开参数；适合改为「回合时间线」。
5. **流量检查器**：暂停、过滤、展开、复制、自动滚动；适合事件与 HTTP 日志。
6. **连接状态与重连横幅**：明确的「重连中/已断开/错误」；不把旧数据当新数据。
7. **空态与启动进度**：首次连接的多阶段反馈；对长连接/运行时启动同样适用。
8. **命令面板**：键盘优先的导航与动作入口。
9. **响应式策略**：桌面三栏、平板两栏、手机单栏 + 抽屉；输入法 Enter 行为区分移动端。

## 6. 必须改造的部分

| 维度 | acp-ui | ACP Prod WebUI |
| --- | --- | --- |
| 传输 | ACP JSON-RPC over stdio/WS | `/v1` REST + fetch-SSE；WS 仅可选适配器 |
| 会话 | 客户端保存的 `SavedSession` | 服务端 `Session` 资源；客户端只缓存投影 |
| 消息 | `session/update` chunk 直接拼消息 | 事件 reducer 投影；以 turn 为单位；按 `event.id` 去重 |
| 权限 | 阻塞式 RPC，页面必须在场 | Approval 资源；列表 + 决策；可过期/撤销；跨页面可处理 |
| 模式/模型 | ACP session modes / unstable model | session config option；catalog 未暴露时隐藏 |
| 配置 | 本地 agent 配置 | 服务端 Agent/Trigger/Webhook/Channel 等资源 |
| 认证 | 无（本地进程/远程 header） | Bearer + scope；同源反代；token 生命周期 |
| 多租户 | 无 | workspace/environment 由 token 固定；跨环境 404 |
| 审计 | 无 | `request_id`、`Idempotency-Key`、audit 资源 |
| 事件语义 | 无持久事件/游标 | `seq` 游标、`Last-Event-ID`、`resync` |
| 完成语义 | 无 | 显式 `complete`；不从 `stop_reason` 推断任务完成 |

## 7. 不应沿用的实现与安全发现

1. **Markdown XSS。** `ChatView.vue:133-135` 直接 `marked.parse(content)`，
   `ChatView.vue:203,228` 用 `v-html` 渲染，未接 DOMPurify 或禁用原始 HTML。
   agent 输出可包含 `<img onerror=...>` 等 payload。WebUI **必须**消毒，或禁用原始 HTML。
2. **长期凭据落 localStorage。** README 明确 Web 版 agent 配置（含 `ANTHROPIC_API_KEY` 等 env）
   存在 `localStorage` 的 `acp-ui:agents`。WebUI 不把 API key 写 localStorage；默认仅内存。
3. **权限请求无持久身份。** 阻塞 resolver 在断线/刷新后丢失，agent 可能一直等待。
   ACP Prod 的 Approval 资源已解决；UI 不应再造一个内存等待队列。
4. **客户端会话持久化与多端不一致。** 本地 `sessions.json` 无法跨设备；WebUI 以服务端为准。
5. **无事件游标/去重。** 重连后容易重复追加或丢消息；WebUI 必须按 `seq`/`event.id` 处理。
6. **遥测默认开启。** `telemetry.ts` 使用 Application Insights；WebUI 默认无遥测，需显式配置。
7. **无 CORS/同源假设。** acp-ui 直连 agent 的 WS URL；ACP Prod 的 `/v1` 当前无 CORS，
   浏览器直连跨源不可行。部署见 [07-security-ops.md](07-security-ops.md)。

> 以上是「不沿用」的理由，不是对 acp-ui 的评价。它是一个 ACP 客户端；我们做的是运行时控制台，
> 两者事实源不同，安全边界也不同。

## 8. 许可证与署名

acp-ui 使用 MIT License（`Copyright (c) 2026 Jun Han`）。若后续复制其源码片段：

- 在 `webui/NOTICE` 保留完整 MIT 文本与版权行；
- 在复制文件头部注明来源仓库、commit、原作者；
- 不复制其商标/图标/截图作为产品标识；
- 本文档与 `NOTICE` 一并进入发布物。

v1 计划**只借鉴交互与结构、重写传输/状态/权限**；若最终直接复用组件，按上述规则执行。

## 9. 为什么不是 fork

| fork 的后果 | 说明 |
| --- | --- |
| 继承 ACP 直连模型 | 传输、会话、权限、流式全部与服务端资源语义冲突，改造成本高于重写 |
| 继承 Tauri 代码 | Web 目标不需要；删除桌面/移动路径比新建更易漏 |
| 继承客户端事实源 | 需要拆掉本地会话/消息持久化，风险高 |
| 继承无消毒 Markdown | 安全债直接带入 |
| 许可证与升级 | fork 后难以跟随上游改进；参考实现可独立演进 |

结论：**以 acp-ui 为 UX/架构参考建立独立 SPA**，只保留可复用的设计模式与（经审计的）小组件。

> 2026-12-13 更新：SPA 技术栈已由 Vue 3 改为 React 19 + OpenUI（ADR-UI-16），
> 交互参考价值不变；新栈见下节。

## 10. 与 ACP Prod 能力的差距（acp-ui 没有、WebUI 必须有）

- 跨会话 **Attention 队列**（Approval + Escalation）。
- 会话 **snapshot-first + 事件游标续传**。
- **显式完成**、park、suspend/resume 的语义区分。
- **多租户/环境** 与 scope 驱动的动作可见性。
- **资源管理**：Trigger、Webhook、EventSubscription、Channel、Sender、Message、Config、Audit、Usage。
- **幂等写**与错误目录驱动的 UX。
- **可审计的人类动作**（谁批准、谁回复、何时、哪个 `request_id`）。

这些不是 acp-ui 的缺陷，而是产品定位差异；它们构成本工程需求的主体。

## 11. OpenUI 参考（2026-12-13）

渲染层基于 [thesysdev/openui](https://github.com/thesysdev/openui)，精确锁定版本：

| 包 | 版本 | 用途 |
| --- | --- | --- |
| `@openuidev/react-lang` | 1.3.0 | `Renderer`、`defineComponent`、`createLibrary`、`createParser`、prompt |
| `@openuidev/react-ui` | 0.20.3 | UI primitives、内置聊天组件库、`MarkDownRenderer`、主题 |
| `@openuidev/react-headless` | 0.20.3 | `react-ui` 的 peer（不使用 `ChatProvider`） |

模型（详见 [03-architecture.md](03-architecture.md) §11 与 ADR-UI-16..19）：

- agent 回合输出若为 OpenUI Lang（对象字段或 ```openui 围栏或可解析程序），用
  `Renderer` 渲染为卡片/表格/表单等生成式组件；否则回退 `MarkDownRenderer`。
- `acpLibrary = openuiChatLibrary.extend({ components, actions })` 声明 ACP 专属组件
  （`SessionStatus`、`ApprovalCard`、`EscalationCard`、`TurnUsage`、`ToolCallCard`、
  `PlanSteps`、`EventList`）。
- prompt 由 `acpLibrary.prompt({ preamble, additionalRules, examples })` 生成，首轮完整
  注入、后续精简；注入块展示时剥离（ADR-UI-18）。
- 动作只走白名单 mutation，参数 zod 校验 + scope 检查（ADR-UI-19）。
