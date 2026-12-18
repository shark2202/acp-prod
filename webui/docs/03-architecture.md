---
type: Architecture
title: "03 · WebUI 架构"
description: "独立 SPA 的分层、模块、数据流、实时、契约适配、性能与部署"
tags: [architecture, webui, frontend]
status: draft
sources:
  - id: acp-prod-access
    resource: ../../docs/12-access-plane.md
    title: ACP Prod 接入平面（WS/SSE、游标、背压）
  - id: acp-prod-api
    resource: ../../docs/04-api-contract.md
    title: ACP Prod API 契约
  - id: acp-ui
    resource: https://github.com/formulahendry/acp-ui
    title: acp-ui 参考实现（main @ cd9c3cb）
---

# 03 · WebUI 架构

下一阶段采用 [应用级 GenUI](../../features/genui/design.md)。下文三栏布局描述当前模板。发布、回滚、数据隔离与命令受理约束见 [不变量与证明](../../features/genui/proof.md)。

## 1. 目标与约束

**目标**：一个可独立部署、可测试、可降级的浏览器 SPA，只经 ACP Prod 公开 API 提供
「注意力队列 + 会话工作区 + 资源管理」。

**硬约束**：

1. 浏览器沙箱：无本地进程、无文件系统、无自定义 WS 头。
2. 运行时当前无 CORS：默认同源反代。
3. 运行时事件/端点存在缺口：必须有能力登记与降级路径（`G-*`）。
4. 单 token = 单 workspace + environment：不做隐式多租户切换。
5. 事件至少一次投递：客户端必须按 `event.id` 去重。

### 1.1 MCP Apps 的可选宿主

WebUI 只通过经过授权的公开接口或适配器取得应用资源。宿主按会话和工具调用绑定隔离视图，不把工具返回的 HTML 插入聊天正文。[Markdown 渲染规则](07-security-ops.md) 保持不变。

应用不能读取主页面凭据。宿主校验消息来源、会话、调用标识和允许的操作，切换会话时销毁桥接。服务端对每次受控操作重新授权。资源不可用或无法隔离时只展示安全的替代内容。

## 2. 系统上下文

```mermaid
flowchart LR
    B["浏览器 SPA<br/>React 19 + TS"]
    P["同源反代<br/>静态资源 + /v1 转发"]
    API["ACP Prod /v1<br/>REST"]
    SSE["ACP Prod /v1/events<br/>text/event-stream"]
    AG["外部 ACP agent"]

    B -->|"Authorization: Bearer<br/>Idempotency-Key"| P
    P --> API
    B -.->|"fetch + Last-Event-ID"| P
    P -.-> SSE
    API --> AG
    SSE --> AG
```

- **没有** B → agent 的直连；**没有** UI 专用端点。
- 反代只做转发与静态托管，**不代持 token**（不是 BFF）。若未来采用 BFF，是另一个部署形态，见 §17。
- 可选：同一部署内启用 WS 适配器（需运行时 ticket 或反代注入头），见 G-03。

## 3. 分层与依赖规则

```text
┌────────────────────────────────────────────────┐
│ app/views + app/features   屏幕与特性（W-00..）  │
│ app/{App,AppShell,router,Providers,useBootstrap}│
├────────────────────────────────────────────────┤
│ openui/    acpLibrary、prompt、detect、actions   │
│            RendererBoundary（懒加载，仅会话路由）│
├────────────────────────────────────────────────┤
│ state/     zustand stores + dispatch（不含 JSX） │
├────────────────────────────────────────────────┤
│ core/      api、sse、reducer、format、storage、  │
│            capabilities、errors、id、types       │
├────────────────────────────────────────────────┤
│ i18n/      zh-CN / en-US 字典、t()、locale       │
│ styles/    layered CSS（app-base/openui/app-*）  │
└────────────────────────────────────────────────┘
```

依赖规则（CI 可检查）：

- `app/views` 只组合 `app/features` 与 `state`；`app/features` 通过 stores 读状态、经 `core/api` 写状态；**组件不直接 fetch**。
- `state/*` 不含 JSX；事件投影集中在 `core/reducer.ts` 纯函数。
- `openui/*` 不依赖 `app/views`；动作桥只依赖 stores 与 `core/api`。
- `core/*` 为框架无关纯函数（`sse` 除外，使用 `AbortController`），不 import React/store/view。
- 任何网络调用只能经 `core/api.ts` 或 `core/sse.ts`。
- 首屏（Connect/Home）不引用 OpenUI 聊天包；`SessionView` 用 `React.lazy` 加载。
- 仅 `state/` 持有可变单例（zustand store）；其余模块导出纯函数。

## 4. 模块清单

| 模块 | 路径（目标） | 职责 | 不负责 |
| --- | --- | --- | --- |
| App Shell | `src/app/{App,AppShell,Providers,OpenUITheme}.tsx` | 导航、三栏布局、toast、错误边界、主题 | 领域逻辑 |
| Router | `src/app/router.tsx` | 路由、深链、守卫（未连接→连接页）、`SessionView` 懒加载 | 数据获取 |
| API Client | `src/core/api.ts` | fetch 封装、auth、problem+json、幂等、分页、ETag、abort | 业务状态 |
| Endpoint Modules | `src/lib/api/endpoints/` | 按资源分组的类型化调用 | 组件状态 |
| Realtime | `src/core/sse.ts` | fetch-SSE、解析、游标、退避、可见性 | 业务投影 |
| Events | `src/core/reducer.ts` | 信封校验、归并、去重、投影、resync | 网络 |
| Capabilities | `src/lib/capabilities/` | 端点/事件/scope/版本能力登记与探测 | UI 布局 |
| Auth Store | `src/stores/auth.ts` | token 生命周期、whoami、登录/登出 | 表单渲染 |
| Connection Store | `src/stores/connection.ts` | 连接状态机、健康、重连 | 业务资源 |
| Session Store | `src/stores/sessions.ts` | 列表、详情、生命周期动作 | 回合内容 |
| Turn Store | `src/stores/turns.ts` | 回合队列、投影、取消、终态 | 传输 |
| Approval Store | `src/stores/approvals.ts` | 待办、详情、决策 | 权限裁决 |
| Escalation Store | `src/stores/escalations.ts` | 待办、详情、回复/解决 | 通知发送 |
| Resource Stores | `src/stores/{agents,triggers,webhooks,subscriptions,channels,senders,config,audit,usage}.ts` | 资源 CRUD 与列表 | 跨资源编排 |
| Observability Store | `src/stores/observability.ts` | 事件检查器、HTTP 日志、流健康 | 服务端审计 |
| UI Store | `src/stores/ui.ts` | 主题、侧栏、命令面板、toast | 领域数据 |
| Security | `src/lib/security/` | Markdown 消毒、脱敏、存储策略 | 认证 |
| Format | `src/lib/format/` | 时间、状态、字节、ID 缩写 | 业务判断 |
| i18n | `src/i18n/` | zh-CN/en-US 字典、`t(key, params, locale)`、日期格式化 | — |
| OpenUI | `src/openui/` | `acpLibrary`、prompt 生成/注入/剥离、`detectOpenUI`、动作桥、`RendererBoundary` | 业务状态 |

## 5. 启动与连接

```mermaid
sequenceDiagram
    participant U as 用户
    participant S as SPA
    participant A as /v1
    U->>S: 打开页面
    S->>S: 读取本地偏好（非 token）
    alt 无内存 token
        S-->>U: 显示 W-00 连接页
        U->>S: Base URL + token
    end
    S->>A: GET /v1/whoami
    alt 200
        A-->>S: workspace/environment/scopes
        S->>S: 建立能力登记（scope + 已知缺口）
        S->>A: GET /v1/sessions?limit=...
        S-->>U: W-01 Overview / W-02 会话
        S->>A: 打开 SSE（Last-Event-ID 可选）
    else 401/403/网络
        A-->>S: problem+json
        S-->>U: reauth / scope / 重试
    end
```

要点：

- **先 whoami，后任何业务请求**；scope 决定动作可见性。
- 首屏并行：`whoami` 后并发拉 Overview 所需列表（sessions/approvals/escalations/usage 视 scope）。
- SSE 打开失败不阻塞首屏；UI 标记 degraded，按退避重试。
- 不在连接页之前建立任何长连接。

## 6. 数据流

### 6.1 Snapshot-first

```mermaid
sequenceDiagram
    participant V as Session View
    participant C as API Client
    participant R as Realtime
    participant E as Event Reducer
    V->>C: GET /sessions/{id}
    V->>C: GET /sessions/{id}/turns
    V->>C: GET /approvals?session_id=...
    V->>C: GET /sessions/{id}/snapshot
    C-->>V: 资源投影
    V->>R: ensure stream (cursor)
    R-->>E: event(seq)
    E-->>V: 增量投影
```

- 资源查询是**真相**；事件只做增量。
- 若 snapshot 缺字段（G-04），由 session/turns/approvals 组合补齐。
- 事件到达时若对应资源尚未加载，先写入事件缓冲，资源加载后合并；不因顺序丢事件。

### 6.2 发送回合

```mermaid
sequenceDiagram
    participant U as Composer
    participant T as Turn Store
    participant A as /v1
    participant R as SSE
    U->>T: 提交 text
    T->>T: 插入 optimistic turn (client_id)
    T->>A: POST /sessions/{id}/turns + Idempotency-Key
    alt 202
        A-->>T: {turn_id}
        T->>T: 合并 client_id → turn_id
    else 429 queue_full
        A-->>T: problem {retry_after}
        T-->>U: 保留草稿，提示队列满
    else 4xx/5xx
        A-->>T: problem
        T-->>U: 错误 + 重试
    end
    R-->>T: turn.queued/started/.../completed
    T->>T: 按 seq 归并；终态以事件 + 资源查询校验
```

- 幂等键在**用户点击发送时**生成，重试复用；编辑文本后生成新键。
- 不做「发送成功」的乐观终态；只有 202 + 事件/查询才算。
- 同一 `client_id` 只能映射一个服务端 `turn_id`。

### 6.3 决策与回复

```mermaid
sequenceDiagram
    participant U as User
    participant S as Store
    participant A as /v1
    U->>S: approve/deny
    S->>S: 禁用按钮，记录 in-flight
    S->>A: POST /approvals/{id}/decide + Idempotency-Key
    alt 200
        A-->>S: Approval
        S->>S: 更新条目，移除待办
    else 410/409
        A-->>S: approval_expired / approval_not_pending
        S->>S: 标记终态，刷新列表
    end
```

- **不做乐观决策**：权限动作不能先显示成功。
- 升级回复同理；成功后不假设会话已续跑，等待 `escalation.replied` / `session.unparked`。
- 所有写动作记录 `Idempotency-Key` 与 `request_id` 到诊断日志（脱敏）。

### 6.4 resync

1. 收到 `event: resync`（SSE）或 `resync` 帧（WS）。
2. 停止把旧游标当连续；显示「事件缺口，正在重建」横幅。
3. 重拉当前视图的资源（会话、turns、approvals、escalations）。
4. 以最新资源的时间/seq 作为新游标，重新打开/继续流。
5. 只有资源查询成功后才清除横幅；失败则保留并提示重试。

## 7. 状态管理

### 7.1 Store 形态

- Pinia setup store；每个领域一个 store；状态用 `ref/reactive`，动作返回 `Result`。
- 实体按 id 规范化：`byId: Record<id, Entity>` + `ids: string[]`（或游标列表）。
- 列表状态单独保存：`items`、`nextCursor`、`hasMore`、`loading`、`error`。
- **禁止**在组件里保存服务端实体副本；组件只读 store 选择器。
- 选择器纯函数放 `lib/events/projections.ts` 或 store 的 `computed`。

### 7.2 事件 reducer

```ts
type ReduceResult = {
  state: DomainState;       // 新对象，不原地改
  effects: Effect[];        // 需要重新拉取的资源
  dropped: number;          // 去重/过期丢弃计数
};

function reduceEvent(state: DomainState, event: EventEnvelope): ReduceResult;
```

规则：

1. 校验信封（`id/seq/type/occurred_at`）；坏事件进 `deadLetters`，不崩。
2. 按 `event.id` 去重；按 `seq` 排序；会话内连续子序列。
3. 未知 `type`：保留原始事件供检查器，不改变领域状态。
4. 事件引用的实体不存在：写入 `pendingEvents`，资源加载后重放。
5. 终态事件（completed/failed/cancelled）触发一次资源校验（`GET turn`），防止事件与资源不一致。
6. reducer 不访问网络、不读时钟（时间由 envelope 提供），便于单测。

### 7.3 游标

- 全局游标 = 最后处理的 `event.seq`。
- 每个订阅/视图有独立的高水位，但共享同一连接。
- `Last-Event-ID` 只在重连时使用；首次订阅用资源查询后的高水位或空（由服务端窗口决定）。
- 游标持久化到 `sessionStorage`（仅游标，不含 token），刷新后可尝试续传；失败则 resync。

## 8. 实时设计（fetch-SSE）

### 8.1 为什么不是浏览器 WebSocket

- 运行时 `/v1/ws` 只从 `Authorization` 头取凭据；浏览器 `WebSocket` 不能设置该头。
- 运行时没有 `POST /v1/realtime-tickets`，也没有把 token 放进子协议的约定。
- SSE 端点 `/v1/events` 支持 workspace 级过滤，且 `fetch` 可以设置 `Authorization` 与 `Last-Event-ID`。

### 8.2 传输

```ts
type SseFrame =
  | { kind: 'event'; id: number; event: string; data: string }
  | { kind: 'resync'; data: string }
  | { kind: 'comment'; text: string };
```

- `fetch(url, { headers: { Authorization, Accept: 'text/event-stream', 'Last-Event-ID' }, signal })`
- 用 `ReadableStream` + `TextDecoder` 增量解析；按空行分帧；支持 `id:`、`event:`、`data:`、注释。
- **双形状归一**：当前运行时的 `data:` 是 Go 大写字段（G-16）；`normalizeEvent` 同时接受
  `ID/Seq/Type/OccurredAt` 与目录规定的 `id/seq/type/occurred_at`。
- 服务端当前只发 `: connected`，不保证 15s 心跳（G-08）；客户端用 `lastEventAt` 做 stale 判定，
  超过 45s 主动重连（幂等，`Last-Event-ID` 防丢）。
- `resync` 帧没有 `id`；不更新游标，进入重建流程。

### 8.3 连接管理

| 事件 | 动作 |
| --- | --- |
| `online` | 立即重连（若此前断开） |
| `offline` | 标记 offline，暂停重试计时 |
| `visibilitychange` → visible | 若 stale/断开，重连；不重放已处理事件 |
| 401/403 | 停止重连，进入 reauth/scope 状态 |
| 429/503 | 按 `Retry-After` 或指数退避 |
| 正常 EOF | 按退避重连 |
| 页面卸载 | abort fetch，保存游标 |

退避：1s → 2s → 4s → … → 30s，加 0–30% 抖动；连续失败显示重连次数。

### 8.4 背压与内存

- 事件检查器保留最近 `N=5,000` 条（可配），超出丢弃最旧并计数；领域 store 只保留投影所需。
- 消息/turn 列表虚拟化；单会话保留最近 200 个 turn 的完整投影，更早按需拉取。
- 单事件 payload 上限（如 256 KiB）用于检查器展示；超大显示「已截断」与 `storage_ref`（若有）。
- 暂停检查器只停止 UI 更新，不停止底层读取；游标继续前进，避免恢复时爆量。

## 9. API 客户端

### 9.1 统一入口

```ts
type ApiRequest = {
  method: 'GET' | 'POST' | 'PATCH' | 'PUT' | 'DELETE';
  path: string;
  query?: Record<string, string | number | boolean | undefined>;
  body?: unknown;
  scope?: string;            // 用于 UI 预检，不代替服务端
  idempotencyKey?: string;
  ifMatch?: string;
  signal?: AbortSignal;
};
```

职责：

- 拼接 base URL（默认同源 `/v1`；可配置绝对 URL）。
- 注入 `Authorization`、`Accept`、`Content-Type`、`X-Request-ID`（客户端生成）。
- 注入 `Idempotency-Key`（写请求由调用方提供）。
- 解析 `application/problem+json` 为 `ProblemError`（含 `code/status/request_id/retry_after/errors`）。
- 解析分页 `{data, has_more, next_cursor}`；提供 `fetchAll` 上限保护。
- 处理 401（触发 reauth）、403（scope）、404（not found）、412（conflict）、429（rate limit）。
- 记录 HTTP 诊断条目（method/path/status/duration/request_id）；**不记录 body 中的 secret**。
- 超时与 abort：默认 30s；列表/写操作可配；SSE 不设总超时。

### 9.2 契约适配

运行时有已知形状漂移（G-09）：

- 创建会话：契约 `agent_id`，实测 `agent`；响应可能是 `{session_id,status}` 而非完整 Session。
- 创建回合：契约 `input` 对象，实测顶层 `text`；响应 `{turn_id}`。

适配层策略：

1. 类型层区分 `contract` 与 `live` 形状（`types/contract.ts`、`types/live.ts`）。
2. `lib/api/endpoints/sessions.ts` 的 `createSession` **只发送运行时实际接受的字段**
   （`agent`；回合为 `text`），不发送未验证的别名；响应后 `GET` 补全。
3. 每个适配器有 contract test fixture，锁定两种形状。
4. 当运行时与契约对齐（G-09 关闭）时，删除 live 分支。

> 设计原则：**先与真实运行时兼容，再向契约收敛**；不允许 UI 只按文档写、实际不可用。

### 9.3 分页

- 列表统一 `limit`（默认 20，最大 100）+ `after`。
- 无限滚动只追加；刷新替换；切换过滤重置游标。
- 事件/审计这类高频列表设置条数上限与「加载更多」显式按钮，避免失控。

## 10. 能力登记

`CapabilityRegistry` 是 UI 的唯一「能不能做」来源：

```ts
type Capability = {
  id: string;                // 例：sessions.config, approvals.remember
  available: boolean;
  reason?: string;           // scope/version/gap
  gap?: string;              // G-xx
};
```

来源：

1. `whoami.scopes`（硬权限）。
2. 运行时版本/`/v1/config` 或健康端点（若暴露）。
3. 已知缺口表（编译期常量，随设计更新）。
4. 运行探测：首次使用时若 404/405/501，标记不可用并缓存（会话内）。

规则：**能力不可用 ≠ 隐藏风险**。动作显示禁用 + 原因；页面显示降级说明；不伪造数据。

## 11. 错误、离线与降级

- 全局错误边界：捕获渲染错误，显示「重载/回到首页」；保留诊断。
- `ProblemError` → UI 文案映射见 [05-interface-contract.md §8](05-interface-contract.md#8-错误--ux-映射)。
- 离线：顶部横幅；禁用写动作；读缓存可看但标 stale；恢复后按游标续传。
- 降级等级：`full`（事件齐全）、`lifecycle`（只有终态）、`readonly`（无写 scope）、`offline`。
- 不自动重放写请求（除用户明确重试且复用幂等键）；避免重复副作用。

## 12. 性能

| 措施 | 说明 |
| --- | --- |
| 路由级代码分割 | W-00 与 W-03 是首批；管理页懒加载 |
| 虚拟列表 | 消息/事件/审计超过 200 条启用 |
| 事件批处理 | 每帧合并 reducer 更新（`requestAnimationFrame` 或 16ms 微批） |
| 选择器缓存 | 派生列表用 `computed` + 稳定 key；避免每事件全量重算 |
| 图片/附件 | v1 文本为主；图片按 URL/对象存储懒加载，限制尺寸 |
| 依赖控制 | 不引入大型 UI 框架；Markdown/消毒按需加载 |
| 预算门 | CI 检查首屏 chunk 大小；超预算失败 |

## 13. 测试架构

| 层 | 工具 | 覆盖 |
| --- | --- | --- |
| 单元 | Vitest | reducer、去重、游标、problem 映射、能力、脱敏、时间 |
| 组件 | Vitest + React Testing Library | 表单、审批卡、空/错/加载态、键盘 |
| 契约 | MSW + OpenAPI/fixtures | 端点形状、错误码、分页、幂等 |
| E2E | Playwright | 连接→会话→回合→审批→升级→重连→resync |
| 可访问性 | axe-core（组件/E2E） | 关键屏幕无严重违规 |
| 性能 | Playwright trace / Lighthouse CI | 首屏预算、长任务 |
| 安全 | XSS fixtures、CSP 检查、依赖审计 | 消毒、无内联脚本、无 token 泄漏 |

**Fake ACP Prod server**：本地 Node/TS 或 MSW handler，实现本文所用端点 + SSE 场景
（正常、gap、resync、401、429、慢流）。它不是运行时替身，只用于客户端契约与 UI 测试；
发布前必须对真实运行时跑一遍关键 E2E。

## 14. 构建与部署

- Vite 静态构建；`base` 可配（部署在子路径）。
- 产物：`dist/`（HTML/JS/CSS/assets）；无 SSR、无服务端运行时。
- 部署 A（推荐）：同源反代
  - `GET /` → SPA
  - `GET /v1/*`、`GET /hooks/*`（若需要）→ ACP Prod
  - 反代透传 `Authorization`、`Idempotency-Key`、`Last-Event-ID`、`If-Match`
  - SSE 关闭缓冲（`proxy_buffering off`、`X-Accel-Buffering: no`）
- 部署 B（需运行时补 CORS）：静态站点 + 绝对 API URL；预检允许 `Authorization`、
  `Idempotency-Key`、`If-Match`、`Last-Event-ID`、`X-Request-ID`；不允许 cookie。
- 版本：`version` 注入 UI；与运行时 `/v1` 的兼容性以「加法变更」为准；破坏性变更需 `/v2`。
- 缓存：`index.html` no-cache；带 hash 的 assets 长缓存；Service Worker 不在 v1 范围。

## 15. 目标目录结构

```text
webui/
  src/
    main.ts
    App.vue
    router/
    layouts/
    views/
      W00Connect.vue
      W01Overview.vue
      W02Sessions.vue
      W03Session.vue
      W04Approvals.vue
      W05Escalations.vue
      W06Agents.vue
      W07Triggers.vue
      W08Webhooks.vue
      W09Channels.vue
      W10Delivery.vue
      W11Subscriptions.vue
      W12Events.vue
      W13Config.vue
      W14AuditUsage.vue
      W15Settings.vue
    components/
      common/ chat/ inbox/ resources/ observability/
    stores/
    lib/
      api/ realtime/ events/ capabilities/ security/ format/ i18n/
    types/
  tests/
    unit/ component/ contract/ e2e/ fixtures/
  tools/
  docs/ contracts/ design/
```

## 16. 架构不变量

1. 组件不直接 `fetch`；所有网络经 `lib/api` 或 `lib/realtime`。
2. 领域状态只由 store 动作修改；事件只经 reducer。
3. 事件按 `id` 去重、按 `seq` 排序；资源查询优先。
4. 写请求必须带幂等键；决策类动作无乐观成功。
5. token 只在 auth store 与 API 客户端内存中出现；不进 URL/日志/localStorage。
6. 能力不可用时显示原因；不伪造数据。
7. 所有时间显示带时区语义；原始 UTC 可在详情查看。
8. 未知字段/事件/枚举不崩；保留原始供检查器。

## 17. 备选方案与取舍

| 方案 | 优点 | 缺点 | 结论 |
| --- | --- | --- | --- |
| **React 19 + Vite 静态 SPA** | 支持 OpenUI、可独立部署 | 无 SSR/SEO（不需要） | **采用** |
| Next.js SSR | 生态大 | 与参考实现不同构；SSR 对纯控制台无价值；更重 | 不采用 |
| BFF（Node/Go 代持 token + cookie） | token 不进浏览器；可做 WS | 新增服务、与「API-first、无 cookie 会话」原则冲突、部署复杂 | v1 不采用；OIDC PKCE 更优先 |
| Tauri 桌面 | 可本地 stdio | 与「独立 WebUI」目标冲突；安全面更大 | 不采用 |
| 直连 ACP agent | 复用 acp-ui | 丢失运行时语义/审批/审计/多租户 | 明确不采用 |
| WebSocket 主通道 | 双向、低延迟 | 浏览器无法带头；无 ticket；需运行时改动 | 仅在 G-03 关闭后作为可选适配器 |
| 轮询 | 简单 | 注意力延迟、负载高 | 仅作为 SSE 不可用时的最后降级（不在 v1 默认） |

## 18. OpenUI 集成与懒加载

```text
src/openui/
  acpContext.tsx      AcpUiProvider / useAcpUi（动作注入）
  acpLibrary.tsx      openuiChatLibrary.extend({ components, actions })
  detect.ts           detectOpenUI(output, library) → { kind: "openui", lang } | { kind: "markdown", text }
  prompt.ts           buildOpenUIInstructions / Reminder、wrap/strip/hasOpenUIPrompt、会话开关状态
  actions.ts          createToolProvider（zod + scope）、handleGeneratedAction（白名单）
  RendererBoundary.tsx  ErrorBoundary + Renderer + Markdown 回退
```

- **检测顺序**：对象字段 `openui`/`openui_lang`/`openuiLang` 或 `format === "openui"` →
  ```openui / ```openui-lang 围栏 → `createParser(library.toJSONSchema(), library.root)`
  可解析且无 root/unknown-component/missing-required/type-mismatch/excess-args 错误。
- **回退**：未命中或 `Renderer` 抛错/关键解析错误 → `MarkDownRenderer`，显示
  「生成式视图不可用，已回退」。
- **prompt 注入**：首次启用完整 prompt、后续精简提醒；`⟦acp:openui⟧…⟦/acp:openui⟧`
  包裹；展示时 `stripOpenUIPrompt` 剥离；开关按会话存 `localStorage`。
- **动作白名单**：见 [ADR-UI-19](10-risks-decisions.md#adr-ui-19) 与
  [ui-api-map.md](../contracts/ui-api-map.md) §5b。
- **懒加载与预算**：`router.tsx` 用 `React.lazy` 加载 `SessionView`，OpenUI 包只在
  会话路由下载；首屏 JS gzip 预算 350 KiB，由 `tools/check_bundle.mjs` 校验。
- **CSS 分层**：`@layer app-base, openui, app-components;`，OpenUI 样式使用 layered 变体。
