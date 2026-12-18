---
type: Design Spec
title: "ACP Prod WebUI 完全重构：React + OpenUI 生成式工作台"
description: "以聊天优先的三栏工作台替换 Vue 控制台，基于 thesysdev/openui 渲染生成式 UI"
status: draft
date: 2026-12-13
---

# ACP Prod WebUI 完全重构：React + OpenUI 生成式工作台

## 1. 背景

当前 `webui/` 是 Vue 3 + Pinia + Vue Router 的运维控制台，约 6.7k 行源码，
10 个视图，只消费 ACP Prod 公开 `/v1` REST + fetch-SSE。它已经通过 v1.0 P0
验收，但 UI 形态是传统控制台，无法承载“agent 生成界面”的产品方向。

本次重构把 WebUI 改成**聊天优先的三栏工作台**，渲染层基于
[thesysdev/openui](https://github.com/thesysdev/openui)：

- 会话是主界面；左栏是 ACP 会话，右栏是检查器。
- agent 回合输出可以是 OpenUI Lang，前端用 `Renderer` 渲染为卡片、表单、
  表格、图表等生成式界面。
- 非 OpenUI 输出回退 Markdown；无 token delta 时不伪造流式文本。
- 保留现有 P0 功能与 ACP 语义，不改 Go 运行时和 `/v1` 契约。

## 2. 目标与非目标

### 2.1 目标

1. 用 React 19 + Vite 完全替换 Vue UI 层。
2. 以 `@openuidev/react-lang` 的 `Renderer` 渲染 agent 产出的 OpenUI Lang。
3. 以 `@openuidev/react-ui` 的组件、主题和样式作为 UI 基座。
4. 保持 P0 功能对等：连接、总览、会话、回合、审批、升级、Agents、
   事件检查器、设置。
5. 保留既有安全约束：token 不入 URL/日志/`localStorage`，Markdown 无原始
   HTML，SSE 单连接，401 重新认证。
6. 生成式 UI 的动作只走白名单 API，破坏性动作只走原生控件。
7. 首屏 JS gzip ≤ 350 KiB；OpenUI 聊天包懒加载。

### 2.2 非目标

- 不修改 ACP Prod Go 运行时、`/v1` 契约或 ACP agent 协议。
- 不新增 BFF、不引入第二个模型、不把 WebUI 变成 LLM 代理。
- 不实现 P1 屏幕（Trigger/Webhook/Channel/Delivery/Config/Audit 全量）。
- 不在首版交付 Firefox/Safari/Edge 自动化与 1k 消息压测；这两项沿用现有
  NFR 书面例外。
- 不保留 Vue 实现作为运行时分支；回滚依赖 git 历史。

### 2.3 首版交付的 NFR

- NFR-UI-I18N1：**首版交付 zh-CN + en-US**，语言可切换并持久化；UI 文案、
  导航、状态、表单、空态/错误态均可翻译，时间按当前 locale 显示并可切换
  UTC。服务端返回的 Problem 标题按原样展示，不强制翻译。
- NFR-UI-A11Y1：组件测试引入 axe；键盘、焦点、对比度与减少动效按规范实现。
- NFR-UI-PERF1：首屏 JS gzip ≤ 350 KiB，`tools/check_bundle.mjs` 门禁。
- NFR-UI-COMPAT1、NFR-UI-PERF2：沿用书面例外，不阻塞 P0 交付。

## 3. 关键决策

### 3.1 ADR-UI-16：React 19 + OpenUI 作为 UI 基座（取代 ADR-UI-02）

- **选择**：React 19 + TypeScript + Vite 6 + React Router + Zustand；
  OpenUI 用 `@openuidev/react-ui` 与 `@openuidev/react-lang`。
- **理由**：OpenUI 的完整 Chat 组件、组件库、主题和 `Renderer` 只有 React
  实现；Vue 只有 `@openuidev/vue-lang` 渲染器，没有预置 UI。
- **替代**：保留 Vue + `@openuidev/vue-lang`。被否，因为需要自建全部组件，
  且与 OpenUI 生态的示例/主题脱节。
- **后果**：依赖体积上升；用懒加载和首屏预算控制。
- **取代**：ADR-UI-02（Vue 3 + Pinia）在本重构后失效。

### 3.2 ADR-UI-17：对话优先的消息流（取代 ADR-UI-06）

- **选择**：自建 AppShell、会话侧栏、消息流、Composer、检查器；OpenUI 只做
  消息渲染和 UI primitives。助手消息以对话流呈现，回合生命周期、
  usage、error、source 作为消息级元数据与状态行保留。
- **理由**：ACP 是服务端会话资源 + 异步回合 + SSE 生命周期，与
  `AgentInterface` 的“线程/消息流”模型阻抗明显；审批、升级、事件、用量
  需要独立状态。聊天优先是本次产品方向。
- **替代**：实现 `ChatLLM` + `ChatStorage` 适配 ACP。被否，因为适配层复杂、
  无 token 流时行为不匹配，且后续升级受 OpenUI 数据结构约束。
- **后果**：聊天布局代码量增加；换取 ACP 语义的直接建模与可测试性。
- **取代**：ADR-UI-06（回合时间线，不是聊天气泡）在本重构后失效；回合
  状态仍以时间线与状态行保留，不丢失生命周期信息。

### 3.3 ADR-UI-18：客户端 prompt 注入

- **选择**：每个会话首次启用生成式 UI 时，把完整 OpenUI 提示前缀注入
  `input.text`；后续回合注入精简提醒。注入块用标记包裹，展示时剥离。
- **理由**：ACP `systemPrompt` 未暴露到 `/v1`；不改后端的前提下，这是唯一
  能让任意 agent 产出 OpenUI Lang 的机制。
- **代价**：agent 实际收到的输入被改写；首次注入 token 成本较高；其他 ACP
  客户端会看到注入块。
- **缓解**：开关可关；首轮完整、后续精简；解析失败回退 Markdown；在 UI
  中明确显示“生成式 UI 已启用”。

### 3.4 ADR-UI-19：生成式动作白名单

- **选择**：生成式 UI 只能调用 `approval_decide`、`escalation_reply`、
  `session_suspend`、`session_resume`，加上打开会话/检查器、复制文本、
  继续对话。park/complete/delete/cancel 只走原生控件 + 确认。
- **理由**：模型生成的按钮不可信；破坏性动作必须由原生 UI 和人类确认。
- **后果**：生成式 UI 的能力受限，但安全边界清晰。

### 3.5 ADR-UI-20：zh-CN + en-US 同步交付

- **选择**：首版即提供 zh-CN 与 en-US 两套文案，语言可切换并持久化；
  时间按当前 locale 显示，并可查看 UTC。
- **理由**：兑现既有 ADR-UI-11 与 NFR-UI-I18N1，避免重构后继续背负
  国际化例外。
- **后果**：所有 UI 文案走 `t(key)`；新增文案必须同时更新两套字典；
  E2E 增加语言切换检查。

## 4. 技术栈与依赖

### 4.1 运行时依赖

| 包 | 版本 | 用途 |
| --- | --- | --- |
| `react` / `react-dom` | `19.x` | UI |
| `react-router-dom` | `7.x` | 路由与深链 |
| `zustand` | `4.5.x` | 状态（满足 OpenUI peer） |
| `zod` | `4.x` | 组件 props / 动作参数校验 |
| `@openuidev/react-lang` | `1.3.0` | `Renderer`、`defineComponent`、`createLibrary`、prompt |
| `@openuidev/react-ui` | `0.20.3` | UI primitives、内置聊天组件库、主题、样式 |
| `@openuidev/react-headless` | `0.20.3` | `react-ui` 的 peer；不使用 ChatProvider |
| `lucide-react` | 与 `react-ui` 兼容的精确版本 | 图标 |

### 4.2 开发依赖

`vite`、`@vitejs/plugin-react`、`typescript`、`vitest`、`jsdom`、
`@testing-library/react`、`@testing-library/user-event`、
`@testing-library/jest-dom`、`vitest-axe`、`axe-core`、`@playwright/test`、
`@types/react`、`@types/react-dom`。

### 4.3 移除

`vue`、`pinia`、`vue-router`、`@vitejs/plugin-vue`、`vue-tsc`、
`@vue/test-utils`、`marked`、`dompurify`。

Markdown 渲染统一使用 `@openuidev/react-ui` 的 `MarkDownRenderer`
（基于 `react-markdown`，默认不渲染原始 HTML）。

## 5. 架构

### 5.1 目录

```text
webui/src/
  app/            AppShell、Providers、路由、错误边界、懒加载边界
  views/          Connect / Home / Session / Approvals / Escalations /
                  Agents / Events / Settings / NotFound
  features/
    chat/         消息流、TurnBlock、Composer、生命周期、原生动作条
    sessions/     会话侧栏、筛选、新建会话
    inbox/        审批与升级列表/详情
    inspector/    详情 / 审批 / 升级 / 事件 / 用量
    events/       完整事件检查器
    agents/       Agents 列表/详情
  openui/
    acpLibrary.ts OpenUI 组件库（内置 + ACP 组件）
    prompt.ts     prompt 生成、完整/精简注入、剥离
    detect.ts     OpenUI Lang 检测与围栏提取
    actions.ts    toolProvider、onAction、参数校验
    theme.ts      ThemeProvider/createTheme、明暗主题
    RendererBoundary.tsx  ErrorBoundary + Markdown 回退
  stores/         auth / connection / events / sessions / turns /
                  approvals / escalations / agents / ui
  lib/            api / sse / reducer / format / storage /
                  capabilities / errors / id
  styles/         OpenUI layered CSS + app CSS + 设计令牌
  i18n/           zh-CN / en-US 字典、`t()`、locale 持久化
```

### 5.2 分层规则

- `views` 只组合 `features`，不直接发 API。
- `features` 通过 stores 读状态、通过 `lib/api` 写状态。
- `stores` 不含 JSX；事件投影集中在 `lib/reducer`。
- `openui` 不依赖 `views`；动作桥只依赖 stores 与 `lib/api`。
- `lib` 纯函数，无 React/DOM 依赖（`sse` 除外，使用 `AbortController`）。

## 6. 数据流

1. **连接**：`POST` 不需要；`GET /v1/whoami` 验证 token，保存 principal。
2. **实时**：唯一 `fetch` SSE `/v1/events`，带 `Authorization` 与
   `Last-Event-ID`；断线指数退避 + 抖动；`resync` 触发重新拉取。
3. **会话首屏**：`GET /v1/sessions/{id}`、`/turns`、`/approvals?session_id`、
   `/escalations?session_id`，再消费事件；首屏不依赖事件回放。
4. **回合**：`POST /v1/sessions/{id}/turns`，body `{ text, resources? }`；
   `Idempotency-Key`；乐观 `sending`；事件推进
   `queued → running → succeeded/failed/cancelled`。
5. **终态一致性**：收到 `turn.completed` 后，如列表数据不完整，补一次
   `GET /v1/turns/{id}`；失败只记录，不阻塞 UI。
6. **审批/升级**：列表 + 事件投影；原生动作条、检查器、收件箱共享 store。

### 6.1 事件投影

沿用现有 `lib/reducer.ts` 语义，字段兼容运行时的大写 Go JSON 与契约的
小写形状：

- `turn.queued/started/output.delta/thinking.delta/tool.*/plan.updated/usage/
  completed/failed/cancelled`
- `session.*`
- `approval.*`
- `escalation.*`

未知事件进入事件检查器，不抛错。`resync` 重建当前会话与全局列表。

## 7. OpenUI 集成

### 7.1 组件库

`acpLibrary = openuiChatLibrary.extend({ components: { add: [...] },
actions: { add: [...] } })`。

自定义组件：

| 组件 | props（zod） | 行为 |
| --- | --- | --- |
| `SessionStatus` | `sessionId, name?, status, waitReason?, agent?, usage?` | 只读卡；按钮触发 `open_session` |
| `ApprovalCard` | `approvalId, kind, tool?, summary?, risk?, expiresAt?` | 批准/拒绝触发 mutation |
| `EscalationCard` | `escalationId, kind, status, question?, reason?` | 回复触发 mutation |
| `TurnUsage` | `inputTokens?, outputTokens?, costUsd?, activeMinutes?` | 只读 |
| `ToolCallCard` | `title, kind, status, inputSummary?, outputSummary?` | 只读 |
| `PlanSteps` | `steps: { text, status? }[]` | 只读 |
| `EventList` | `events: { type, at, seq, summary? }[]` | 只读 |

内置组件覆盖正文、Markdown、Card、Table、Form、Chart、Button、Callout、
Steps、FollowUp、Tabs、Accordion、List、Tag 等。

### 7.2 Prompt

`acpLibrary.prompt({ preamble, additionalRules, examples })` 生成：

- 角色：ACP Prod 运维助手。
- 根组件规则：程序必须以一个根组件调用开始；正文优先 `Markdown`/`Text`。
- 组件规则：会话状态用 `SessionStatus`，审批用 `ApprovalCard`，升级用
  `EscalationCard`，用量用 `TurnUsage`，工具/计划用只读组件。
- 数据规则：只使用给定数据；缺失写「未知」；不编造审批/会话 ID。
- 动作规则：只使用声明的动作；不生成删除/关闭/取消动作。
- 安全规则：不输出 token、secret、密码；不生成外部脚本。
- 语言：默认中文，保留用户语言。

### 7.3 注入协议

标记：

```text
⟦acp:openui⟧
...prompt...
⟦/acp:openui⟧

用户原文
```

- 新会话首次启用：完整 prompt。
- 同会话后续回合：精简提醒（根规则 + 动作清单 + 输出必须是 OpenUI Lang）。
- 开关状态按会话存 `localStorage`：`acp.webui.openui.<sessionId>`。
- 展示时用正则剥离标记块；`input.text` 为空时显示「（生成式 UI 指令）」。
- 注入关闭时发送用户原文，不做任何改写。
- 记录首次注入时间，避免每次刷新重复完整注入。

### 7.4 检测与回退

`detectOpenUI(output)` 按顺序：

1. 对象字段 `openui` / `openui_lang` / `openuiLang`，或
   `format === "openui"`。
2. 字符串中的 ` ```openui ` / ` ```openui-lang ` 围栏。
3. 字符串包含顶层赋值，且
   `createParser(library.toJSONSchema(), library.root)` 解析出 root，
   没有 `no-root`、`unknown-component`、`missing-required`、
   `type-mismatch`、`excess-args` 错误。

命中后渲染：

```tsx
<Renderer
  response={lang}
  library={acpLibrary}
  isStreaming={false}
  toolProvider={toolProvider}
  onAction={onAction}
  onError={handleErrors}
/>
```

- 未命中：`MarkDownRenderer`。
- `Renderer` 抛错或 `onError` 有关键错误：ErrorBoundary 回退 Markdown，
  显示「生成式视图不可用，已回退」。
- 空输出终态：显示运行时降级说明，不生成占位文本。
- 未来运行时发布 `turn.output.delta` 后，turn view 累积 `output`，
  可将 `isStreaming` 设为运行中并渐进渲染。

### 7.5 动作桥

`toolProvider`：

| mutation | 参数 | API | 前置条件 |
| --- | --- | --- | --- |
| `approval_decide` | `{ approvalId, decision: "approve"\|"deny" }` | `POST /v1/approvals/{id}/decide` | `approvals:write` |
| `escalation_reply` | `{ escalationId, text }` | `POST /v1/escalations/{id}/reply` | `supervision:write` |
| `session_suspend` | `{ sessionId }` | `POST /v1/sessions/{id}/suspend` | `sessions:write` |
| `session_resume` | `{ sessionId }` | `POST /v1/sessions/{id}/resume` | `sessions:write` |

所有参数用 zod `safeParse`；失败抛结构化错误。scope 不足时抛
`forbidden`，不发送请求。

`onAction`：

- `continue_conversation` → 作为下一回合发送。
- `open_session` → `navigate("/sessions/" + id)`。
- `open_inspector` → 切换到指定 tab。
- `open_url` → 只允许 `http(s)`，`noopener,noreferrer` 新窗口。
- `copy_text` → 剪贴板。
- 其他 → toast「不支持的动作」，不执行。

破坏性动作（park/complete/delete/cancel）只由原生控件触发，并经过
`ConfirmDialog`。

### 7.6 原生内联动作条

会话页在 Composer 上方显示：

- 该会话 pending approvals（批准/拒绝）。
- 该会话 open escalations（回复）。

它与检查器、收件箱共享 store；生成式卡片不是事实来源，原生条始终存在。

## 8. 界面

### 8.1 AppShell

- 左栏：品牌、总览、会话、收件箱（审批/升级）、Agents、事件、设置；
  角标；折叠；移动端抽屉。
- 顶栏：标题、会话状态、连接健康、主题切换、生成式默认开关、身份。
- 中栏：路由内容。
- 右栏：会话检查器（仅会话路由）；可拖拽 320–480px；可收起；
  移动端 sheet。
- 全局：跳过链接、toast、错误边界、`aria-live`。

### 8.2 屏幕

| 路由 | 屏幕 | 内容 |
| --- | --- | --- |
| `/connect` | 连接 | Base URL、token、remember（sessionStorage）、whoami、错误诊断 |
| `/` | Home | waiting 会话、pending 审批、open 升级、流健康四卡；最近会话 |
| `/sessions/:id` | 会话工作台 | 消息流、Composer、原生动作条、检查器 |
| `/inbox/approvals` | 审批收件箱 | 列表 + 详情 + 决策 + 倒计时 |
| `/inbox/escalations` | 升级收件箱 | 列表 + 详情 + 回复 + 通知记录 |
| `/agents` | Agents | 只读列表/详情、capabilities、last_error |
| `/events` | 事件检查器 | 类型过滤、暂停、复制、清空、脱敏、HTTP 日志 |
| `/settings` | 设置 | 身份、连接、主题、生成式默认值、登出、版本 |
| `*` | NotFound | 明确空态 |

### 8.3 会话工作台

- 头部：名称/key、状态、wait_reason、动作菜单（suspend/resume、park、
  complete、delete）、刷新、检查器开关。
- 消息：用户气泡；助手 Renderer/Markdown；运行中状态；错误码；
  usage；source；降级提示。
- Composer：多行；Enter 发送、Shift+Enter 换行；IME 组合期不发送；
  长度上限 32,000 字符；发送中可取消；队列满显示 `retry_after`；
  草稿按会话保存在内存 + `sessionStorage`。
- 生成式开关：默认开；显示「生成式 UI」chip；关闭后纯文本发送。
- 空态：会话起始提示（如「总结当前会话」「查看待审批」）。

### 8.4 国际化、响应式与可访问性

- 默认 zh-CN，可切换 en-US；所有文案走 `t(key)`，两套字典同步维护。
- 时间按当前 locale 显示，并提供 UTC 视图切换。
- ≥1280：三栏。
- 768–1279：检查器默认收起。
- <768：侧栏抽屉、检查器 sheet、Composer 吸底。
- 360–1920 无水平滚动；触控目标 ≥ 44px。
- 状态不只靠颜色；焦点管理；`Esc` 关闭对话框；`aria-live` 播报连接与
  toast；减少动效遵循 `prefers-reduced-motion`。

## 9. 状态与 API 映射

### 9.1 Stores

| store | 职责 |
| --- | --- |
| `auth` | baseUrl、token、principal、scopes、connect/restore/logout |
| `connection` | SSE 状态、最后事件时间、重连次数、stale |
| `events` | 有界缓冲、HTTP 日志、死信、暂停、去重、游标 |
| `sessions` | 列表、当前会话、分页、过滤、生命周期动作 |
| `turns` | 按会话的 TurnView、乐观发送、取消、事件投影 |
| `approvals` | 列表、按会话、决策、角标 |
| `escalations` | 列表、按会话、回复、角标 |
| `agents` | 列表、详情 |
| `ui` | 主题、语言、侧栏、检查器、toast、生成式默认值、草稿 |

### 9.2 API 端点（不变）

`/v1/whoami`、`/v1/agents`、`/v1/sessions`、`/v1/sessions/{id}`、
`/v1/sessions/{id}/turns`、`/v1/turns/{id}`、`/v1/turns/{id}/cancel`、
`/v1/approvals`、`/v1/approvals/{id}/decide`、`/v1/escalations`、
`/v1/escalations/{id}/reply`、`/v1/events`、
`/v1/sessions/{id}/suspend|resume|park|complete`、`/v1/sessions/{id}/snapshot`。

创建会话沿用运行时的 `{ agent, name, workdir, permission_policy,
supervision_enabled }`（运行时字段是 `agent`，与 OpenAPI 的 `agent_id`
存在已知漂移；以运行时为准，契约测试覆盖）。

## 10. 安全

- **Token**：默认内存；可选 `sessionStorage`；禁止 URL / `localStorage` /
  日志；登出清除；401 → reauth。
- **渲染**：`react-markdown` 不启用 raw HTML；自定义组件纯 React 文本；
  URL 白名单；不使用 `dangerouslySetInnerHTML`。
- **动作**：白名单 + zod + scope；破坏性动作仅原生确认；未知动作拒绝。
- **事件**：复制/展示前脱敏 `Authorization`、`token`、`secret`、`password`；
  HTTP 日志不记录请求体。
- **CSP**：`script-src 'self'`；无 `unsafe-eval`；`style-src 'self'
  'unsafe-inline'`；`connect-src 'self'`；`img-src 'self' data: https:`。
- **Prompt**：不含 token/secret；不把用户私密内容写入全局提示。
- **依赖**：OpenUI MIT；安装后跑审计；精确锁版本。

## 11. 性能

- 首屏路由（Connect/Home）不引用 OpenUI 聊天包；`Session` 视图用
  `React.lazy` 加载 `openui` 与聊天组件。
- OpenUI CSS 使用 layered 变体，声明层顺序：
  `@layer app-base, openui, app-components;`。
- `tools/check_bundle.mjs` 校验首屏 JS gzip ≤ 350 KiB；会话 chunk 记录
  体积但不阻塞首屏门。
- 事件缓冲 5,000 条；HTTP 日志 200 条；死信 20 条；超过丢弃并计数。
- 消息列表首版不做虚拟化；1k 消息/10k 事件压测沿用书面例外。

## 12. 测试与验收

### 12.1 测试分层

| 层 | 工具 | 覆盖 |
| --- | --- | --- |
| 单元 | Vitest | api、sse、reducer、format、storage、capabilities、errors、detect、prompt strip、action validation、i18n |
| 组件 | Vitest + Testing Library + jest-dom + axe | Connect、Composer、TurnBlock、ApprovalCard、EscalationCard、Inspector、Events、SessionList；axe 无 serious/critical |
| 契约 | mocked fetch / fake server | 请求形状、错误、幂等、分页、SSE 帧、大写/小写事件 |
| E2E | Playwright | 连接、会话、回合、重连、审批、升级、事件、生成式渲染/动作、语言切换、响应式 |
| 设计链 | `tools/check_design.py` | 文档一致性 |
| 性能 | `tools/check_bundle.mjs` | 首屏 gzip 预算 |

### 12.2 新增需求

新增并在 02/08 登记：

- `FR-UI-GEN1`：合法 OpenUI Lang 渲染为生成式 UI；非法回退 Markdown，
  不崩溃。
- `FR-UI-GEN2`：生成式动作只调用白名单 mutation；破坏性动作仅原生控件。
- `FR-UI-GEN3`：生成式 UI 开关按会话生效；注入块展示时剥离；关闭后
  发送原文。

### 12.3 E2E 场景（保留并更新选择器）

E2E-01 连接与总览；E2E-02 会话列表/创建/深链；E2E-03 生命周期；
E2E-04 首屏快照；E2E-05 发送/取消；E2E-06 断线/resync；
E2E-07 流式缺口降级；E2E-08 审批；E2E-09 升级；E2E-12 事件检查器；
新增 E2E-13 生成式 UI 渲染、动作、回退。

Fake server 增加：返回 OpenUI Lang 的回合 fixture、非法 Lang fixture、
审批/升级动作后的状态。

### 12.4 验收门

- `npm run typecheck`
- `npm test`
- `npm run build`
- `npx playwright test`
- `npm run acceptance`（含设计链与 bundle 预算）
- `make check` / `make test`（仓库根规则）

## 13. 迁移计划

1. 移植 `lib/` 纯逻辑与对应单元测试，保持行为不变。
2. 建立 React 工程骨架、路由、AppShell、主题、i18n 基础。
3. 重写 stores 与事件分发。
4. 实现 Connect/Home/Session 纵切，打通 whoami → SSE → 会话 → 回合。
5. 接入 OpenUI 组件库、Renderer、prompt、动作桥、回退。
6. 实现审批/升级/Agents/事件/设置与检查器。
7. 删除 Vue 源码与 Vue 测试，重写组件/E2E 测试。
8. 更新文档链与 ADR，生成 `dist/`，验证 `app/webui` 内嵌。
9. 跑完整验收，记录 NFR 例外。

## 14. 文档更新

- `README.md`：技术栈、运行、验收、屏幕。
- `docs/01-reference-acp-ui.md`：保留 acp-ui 交互参考；新增 OpenUI 参考。
- `docs/03-architecture.md`：React/OpenUI 分层、懒加载、数据流。
- `docs/06-ux-design.md`：三栏工作台、屏幕、交互。
- `docs/08-acceptance.md`：新增 GEN 行、E2E-13、bundle 门。
- `docs/10-risks-decisions.md`：ADR-UI-16..20。
- `contracts/ui-api-map.md`：屏幕/动作与端点映射。
- `DELIVERY.md`：新交付快照与 NFR 例外。
- `log.md` / `index.md`：变更记录与导航。

## 15. 风险

| 风险 | 影响 | 缓解 |
| --- | --- | --- |
| OpenUI 0.x API 漂移 | 构建/渲染失败 | 精确锁版本；`src/openui` 适配层；升级单独评审 |
| 包体积超预算 | 首屏慢 | 懒加载聊天包；bundle 门禁；按需导入 |
| 无 token 流式 | 生成式 UI 只在回合结束出现 | 真实生命周期提示；未来 delta 兼容 |
| Prompt 注入成本/行为改变 | token 成本、agent 输出不稳定 | 首轮完整/后续精简；开关；回退 |
| ACP 形状漂移 | 解析失败 | reducer 双形状兼容；契约测试 |
| 生成式动作误操作 | 数据/状态风险 | 白名单；破坏性动作仅原生确认 |
| 测试重写遗漏 | 验收缺口 | 先移植纯函数测试；按纵切替换；保持 FR 标题 |

## 16. 验收判据（摘要）

1. 新 UI 在 Chrome 上完成 E2E-01..09、E2E-12、E2E-13。
2. P0 FR 测试标题仍映射到原 ID；新增 GEN1..3 有独立测试。
3. 合法 OpenUI Lang 渲染为组件；非法/崩溃回退 Markdown。
4. 生成式审批/升级动作经 API 成功；破坏性动作不出现生成式入口。
5. token 不进入 URL、localStorage、日志、DOM 文本。
6. 首屏 JS gzip ≤ 350 KiB；会话包懒加载。
7. `npm run acceptance` 全绿（NFR 例外单独记录）。
