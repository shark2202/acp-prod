---
type: Capability Gaps
title: "WebUI · 运行时能力缺口"
description: "UI 依赖但运行时尚未提供/不一致的能力：证据、影响、决策、责任与关闭门"
tags: [gaps, webui, runtime]
status: draft
sources:
  - id: api-routes
    resource: ../../internal/api/api.go
    title: ACP Prod API 路由与处理器
  - id: supervisor
    resource: ../../internal/supervisor/supervisor.go
    title: ACP Prod Supervisor
  - id: realtime
    resource: ../../internal/api/realtime.go
    title: SSE/WS 实时实现
  - id: event-catalog
    resource: ../../contracts/event-catalog.md
    title: 事件目录
---

# WebUI · 运行时能力缺口

> 本登记是 UI 与运行时之间的**事实边界**。每个缺口都必须有：证据、影响的 FR、决策、
> 责任人与关闭门。UI 不得假装缺口不存在；运行时不得在未登记的情况下改变行为。

状态图例：`open`（未解决）、`accepted`（接受降级）、`closed`（已补齐并有证据）。

## G-01

<a id="g-01"></a>
### G-01 · 回合流式事件未发布

- **状态**：open（阻塞完整聊天）
- **证据**：
  - `internal/supervisor/supervisor.go:410-432` 的 `noteUpdate` 只把 `session/update` 的
    `content.text` 追加到有界 `output` 缓冲（≤4 KiB），不发布事件。
  - 回合路径只发布 `turn.queued`（:625）、`turn.started`（:712）、`turn.completed`（:759）、
    `turn.failed`、`turn.cancelled`；没有 `turn.output.delta` / `turn.thinking.delta` /
    `turn.tool.started` / `turn.tool.completed` / `turn.plan.updated` / `turn.usage`。
  - 根事件目录 [§3.2](../../contracts/event-catalog.md) 已定义这些类型。
- **影响 FR**：TURN2、TURN5、TURN8（以及 W-03 的流式/工具 UI）。
- **决策**：运行时补齐事件发布（P0，W3 门）；补齐前 UI 走 TURN9 降级，显示真实的回合生命周期与回合结束后 `turn.output` 的完整回复，不伪造 token 级增量。
- **责任**：运行时 Supervisor/事件总线负责人。
- **关闭门**：真实运行时产生按序 delta/tool/plan/usage 事件；ACC 用例覆盖；E2E-05 可验证流式。
- **备注**：事件必须有界、可背压；不得因 UI 慢而阻塞 agent 读取。

## G-02

<a id="g-02"></a>
### G-02 · transcript/历史端点与 turn 输出持久化缺失

- **状态**：open（阻塞完整历史）
- **证据**：
  - `docs/04-api-contract.md` 列出 `GET /v1/sessions/{session_id}/transcript` 与
    `GET /v1/sessions/{session_id}/events/history`，但 `internal/api/api.go:195-282` 的路由表没有它们。
  - `TurnResult.OutputSummary` 在 `internal/supervisor/supervisor.go:803` 被收集；`turn.output` 已由 `internal/app/runtime.go` 的 `saveTurnOutput` 持久化（SEN16），`GET /v1/turns/{id}` 会读取该列；缺少的是 transcript/history 端点与跨事件窗口的完整历史，不是输出持久化。
  - `turn-queue` 的 `Ack` 只保存在内存（`internal/turn-queue/queue.go:249-277`）；事件投影只更新 `turn` 表的 `status/started_at/ended_at/error`（`internal/app/d_audit_usage.go:360-455`）。
- **影响 FR**：TURN2、TURN6；W-03 刷新/重进后的上下文。
- **决策**：运行时补齐 transcript/history（P0）；`turn.output` 的持久化与读取已完成，UI 刷新后可显示已有回合的完整 assistant 文本，但尚无跨事件窗口的完整 transcript。
- **责任**：运行时 Turn/存储负责人。
- **关闭门**：`GET transcript` 或完整事件历史可用；`turn.output` 的写入与读取已有证据（API 回归 + UI 刷新）；E2E-04 通过。

## G-03

<a id="g-03"></a>
### G-03 · 浏览器 WebSocket 无法认证；无 ticket 端点

- **状态**：accepted（v1 用 SSE）
- **证据**：
  - `internal/api/api.go:authenticate` 只读 `Authorization` 头；
    `internal/api/ws.go:48-80` 在升级前用同一 principal 鉴权。
  - `docs/12-access-plane.md:116` 提到 `POST /v1/realtime-tickets`，但路由表无此端点。
  - 浏览器 `WebSocket` 构造函数不能设置 `Authorization`。
- **影响 FR**：RT5（可选 WS）。
- **决策**：v1 实时用 fetch-SSE；WS 适配器保留但默认关闭。若未来启用，运行时需补一次性 ticket
  或部署方提供同源 WS 头注入。
- **责任**：运行时实时/接入面负责人；部署方（若用反代方案）。
- **关闭门**：ticket 端点可用并有一次性/过期/绑定测试，或反代方案验收；RT5 契约测试通过。

## G-04

<a id="g-04"></a>
### G-04 · 会话快照字段不完整

- **状态**：accepted（客户端组合查询）
- **证据**：`internal/api/api.go:936-958` 的 `handleSnapshot` 只返回
  `session_id/status/wait_reason/depth`；`docs/04-api-contract.md` 说快照含「状态、最近回合、待审批、usage」。
- **影响 FR**：SESS6、W-03 首屏性能。
- **决策**：UI 先 `GET session` + `GET turns` + `GET approvals` 组合；快照作为补充。
  运行时可在后续扩展，但不是 v1 阻塞。
- **责任**：运行时会话读面负责人。
- **关闭门**：快照含承诺字段，或 UI 组合查询性能达标（P75 < 500ms）。

## G-05

<a id="g-05"></a>
### G-05 · 会话配置 catalog 未暴露

- **状态**：accepted（隐藏功能）
- **证据**：`PATCH /v1/sessions/{id}/config` 只在设置成功后返回完整 `config_options`
  （`internal/api/api.go:804-862`）；没有初始 GET，`Session` schema 也不含 catalog；
  agent capability 只有布尔 `configOptions`（`internal/agent-adapter/adapter.go:261`）。
- **影响 FR**：SESS7（模型/模式选择）。
- **决策**：v1 在 catalog 不可读时不显示配置 UI；设置入口仅在已知选项时提供。运行时补初始 catalog 后开启。
- **责任**：运行时 Session/Agent 能力负责人。
- **关闭门**：初始 catalog 可从会话/快照/端点读取；无 capability 时 422；UI 测试通过。

## G-06

<a id="g-06"></a>
### G-06 · 审批详情端点缺失

- **状态**：accepted（用列表数据）
- **证据**：`docs/04-api-contract.md` 列出 `GET /v1/approvals/{approval_id}`；
  `internal/api/api.go:255-257` 只有 `POST /v1/approvals`、`GET /v1/approvals`、`POST .../decide`。
- **影响 FR**：APP2。
- **决策**：UI 使用列表项中的 `request`/`expires_at` 等字段展示详情；端点补齐后切换，保留降级。
- **责任**：运行时 Approval 负责人。
- **关闭门**：详情端点可用且字段与列表一致；契约测试通过。

## G-07

<a id="g-07"></a>
### G-07 · 升级详情/resolve/reopen 端点缺失

- **状态**：accepted（列表 + 回复）
- **证据**：`docs/04-api-contract.md` 列出 `GET /v1/escalations/{escalation_id}`、
  `POST .../resolve`、`POST .../reopen`；`internal/api/api.go:250-251` 只有列表与回复。
- **影响 FR**：ESC2、ESC5。
- **决策**：UI 用列表项展示详情；resolve/reopen 隐藏（显示「当前运行时不可用」）。回复仍可用。
- **责任**：运行时 Sentinel/Escalation 负责人。
- **关闭门**：详情/resolve/reopen 可用；状态机测试通过；ESC5 启用。

## G-08

<a id="g-08"></a>
### G-08 · SSE 未按 15s 心跳

- **状态**：accepted（客户端 stale 重连）
- **证据**：`internal/api/realtime.go:228-275` 的 `ServeSSERequest` 只写一次 `: connected`，
  之后仅在事件到达时写帧；`docs/04-api-contract.md:721` 说每 15s 发 `: keepalive`。
- **影响 FR**：RT4、RT7。
- **决策**：客户端 45s 无帧判 stale 并重连；不依赖服务端心跳。运行时补心跳可减少误判。
- **责任**：运行时实时负责人。
- **关闭门**：心跳按契约发送，或有等价的代理层心跳；客户端测试覆盖两种。

## G-09

<a id="g-09"></a>
### G-09 · 创建会话/回合的请求响应形状与契约不一致

- **状态**：open（适配层）
- **证据**：
  - 创建会话：`internal/api/api.go` 的 `handleCreateSession` 读取 `agent`（Agent key），
    返回 `{session_id,status}`；OpenAPI `SessionCreate` 用 `agent_id`，`201` 返回完整 `Session`。
  - 创建回合：`internal/api/api.go:964-1005` 读取顶层 `text`，返回 `{turn_id}`；
    OpenAPI `TurnCreate` 用 `input` 对象，`202` 返回 `Turn`。
- **影响 FR**：SESS2、TURN1、TURN6。
- **决策**：UI 适配层按实测形状发送并补全资源；每个形状有契约测试。运行时向契约收敛或明确新契约。
- **责任**：运行时 API 负责人 + WebUI 契约负责人。
- **关闭门**：请求/响应与 OpenAPI/文档一致，或文档正式更新；适配分支删除；测试通过。

## G-10

<a id="g-10"></a>
### G-10 · OpenAPI 只覆盖部分 UI 所需端点

- **状态**：open（手写类型 + 契约测试）
- **证据**：`contracts/openapi.yaml` 是部分骨架（见 `docs/04-api-contract.md` §2 说明）；
  UI 需要的 snapshot、suspend/resume、escalation resolve/reopen、channel health、sender verify、
  suppression delete 等未全部收录。日志记录当前约 50 paths/69 ops，而 `/v1` 路由更多。
- **影响 FR**：所有资源页；类型生成。
- **决策**：从 OpenAPI 生成核心类型；缺口端点手写类型 + fixture；CI 做漂移检查。运行时逐步补 OpenAPI。
- **责任**：契约负责人。
- **关闭门**：UI 使用的端点全部在 OpenAPI 中；生成客户端可替代手写；`oasdiff` 无未登记差异。

## G-11

<a id="g-11"></a>
### G-11 · 富内容（图片/文件/资源链接）不可表示

- **状态**：accepted（v1 文本）
- **证据**：事件目录的 `turn.output.delta` 只有 `{index,text}`；工具事件是摘要；
  ACP 的多种 content 类型没有被投影。运行时 `noteUpdate` 只取 `content.text`。
- **影响 FR**：TURN2/TURN8（富内容）、W-03。
- **决策**：v1 只渲染文本/代码/工具摘要；图片/附件/资源链接显示为「不支持的内容类型」，
  不丢弃事件。运行时扩展事件 data 后再支持。
- **责任**：运行时事件投影负责人。
- **关闭门**：事件可携带 content 类型/引用；UI 有安全渲染测试。

## G-12

<a id="g-12"></a>
### G-12 · UI 写入无法标识 surface=web

- **状态**：accepted（审计记为 api）
- **证据**：`internal/api/api.go:990` 的 `handleCreateTurn` 固定 `Source: "api"`；
  写路径没有 UI 来源头；审计 `surface` 无法区分 TUI/Web/脚本。
- **影响 FR**：OBS2、安全审计。
- **决策**：v1 接受审计为 `api`，用 `request_id` 与 `X-Request-ID` 关联；不伪造 `surface=web`。
  运行时可在未来接受受信任的来源头/客户端标识。
- **责任**：运行时审计负责人。
- **关闭门**：审计可区分 UI（且不可被普通客户端伪造）；UI 传递标识；测试通过。

## G-13

<a id="g-13"></a>
### G-13 · 运行时无 CORS 处理

- **状态**：accepted（同源反代）
- **证据**：代码库无 `Access-Control-Allow-*` 与 `OPTIONS` 分支（grep 无结果）；
  中间件对所有请求先认证。浏览器跨源预检会失败。
- **影响 FR**：CONN6、部署模式。
- **决策**：v1 静态资源与 `/v1` 同源反代；反代只转发、不代持 token。跨源直连作为可选增强。
- **责任**：部署方；运行时（若决定支持 CORS）。
- **关闭门**：运行时实现 CORS 白名单与预检，或同源部署在目标环境验收。

## G-14

<a id="g-14"></a>
### G-14 · debug 事件需要管理员

- **状态**：accepted（不依赖）
- **证据**：`internal/api/realtime_http.go` 的 `eventRequest` 在 `debug=1` 且非 admin 时返回
  `insufficient_scope("admin:*")`；普通 token 只能看非 debug 事件。
- **影响 FR**：RT6（检查器）。
- **决策**：检查器只消费普通事件；不请求 `debug=1`；需要原始诊断时用 HTTP 诊断与普通事件。
- **责任**：运行时实时负责人。
- **关闭门**：无需关闭；若提供受控 debug 视图，另行登记。

## G-15

<a id="g-15"></a>
### G-15 · 运行时发出目录未登记的 session.suspended

- **状态**：open（目录漂移）
- **证据**：`internal/supervisor/supervisor.go:1055` 发布挂起事件；根事件目录 §3.1
  没有对应类型（只有 `session.reclaimed` 等）。
- **影响 FR**：SESS3/SESS6、事件检查器。
- **决策**：UI 按未知事件安全忽略，并通过资源查询更新状态；运行时把该事件登记到目录
  （或改用已登记事件），并补契约测试。
- **责任**：运行时 Supervisor/事件目录负责人。
- **关闭门**：事件目录与实现一致；UI 的未知事件路径有单测；无静默状态错乱。

## G-16

<a id="g-16"></a>
### G-16 · SSE 事件信封使用 Go 大写字段名

- **状态**：open（客户端已适配）
- **证据**：真实运行时的 SSE `data:` 为
  `{"ID":"evt_...","Seq":2,"WorkspaceID":"...","SessionID":"...","TurnID":"...","Type":"turn.queued","OccurredAt":"...","Data":{...}}`；
  `internal/api/realtime.go:271` 直接 `json.Marshal(ports.Event)`，`ports.Event` 没有 JSON tag；
  而 [事件目录](../../contracts/event-catalog.md) 规定小写 `id/seq/type/occurred_at/...`。
- **影响 FR**：RT1、RT6、TURN5；所有事件消费者。
- **决策**：UI 的 `normalizeEvent` 同时接受大写与小写；以 `id` 去重、`seq` 排序。
  运行时补 JSON tag（或自定义 MarshalJSON）向目录收敛。
- **责任**：运行时事件/实时负责人 + WebUI 事件层负责人。
- **关闭门**：真实 SSE `data:` 与事件目录字段一致；UI 的双形状测试可保留为兼容性回归。

## G-17

<a id="g-17"></a>
### G-17 · `GET /v1/events` 只有 SSE，没有 JSON 历史列表

- **状态**：accepted（UI 用 SSE 缓冲）
- **证据**：`internal/api/api.go:218-219` 把 `/v1/events` 与 `/v1/sessions/{id}/events` 都指向
  `handleSSE`；`internal/api/realtime_http.go` 的 `handleSSE` 无条件调用 `ServeSSERequest`。
  `docs/04-api-contract.md` 将 `GET /v1/events` 描述为可按 `type/session_id/after` 查询的列表。
- **影响 FR**：RT6、OBS1；事件历史分页。
- **决策**：v1 检查器使用 SSE 有界缓冲；不声称可回放完整历史。长历史依赖 G-02 的
  transcript/events history 端点。
- **责任**：运行时事件读面负责人。
- **关闭门**：提供 JSON 历史列表或会话 events history 端点；UI 增加分页加载与测试。

## G-18

<a id="g-18"></a>
### G-18 · 创建会话忽略 `name`

- **状态**：accepted（客户端创建后 PATCH）
- **证据**：`internal/ports/types.go:153-162` 的 `SessionSpec` 没有 `Name` 字段；
  `handleCreateSession` 读取 `name` 但没有传给 `Supervisor.Ensure`。真实创建后
  `GET /v1/sessions/{id}` 的 `name` 等于会话 id。`SessionPatch` 支持 `Name`。
- **影响 FR**：SESS2、SESS3；创建后的可读名称。
- **决策**：UI 在创建成功后调用 `PATCH /v1/sessions/{id} {name}` 补名称；失败不回滚创建。
  运行时可直接支持 `name`，或明确文档化为「创建后 PATCH」。
- **责任**：运行时会话写面负责人。
- **关闭门**：`POST /sessions` 的 `name` 生效，或文档明确两步语义；UI 兼容分支可删除。

## G-19

<a id="g-19"></a>
### G-19 · MCP Apps 可选宿主

- **状态**：拟议，未实现。
- **证据**：[内置 MCP 服务](../../internal/mcp-transport/server.go) 仅声明工具能力。现有工具调用不能证明第三方应用资源可被 WebUI 读取和交互。
- **影响 FR**：仅影响可选交互视图，现有回合、审批与升级独立可用。
- **决策**：默认关闭，能力不足时回退到已有结果。核心服务不承担渲染。
- **责任**：WebUI 负责隔离和交互，接入方负责能力协商、授权及必要的资源转发。
- **关闭门**：验证合法交互、跨会话拒绝、凭据隔离、加载失败回退及断开后无人值守执行。

## 汇总

| ID | 缺口 | 决策 | 阻塞 v1.0？ | 门 |
| --- | --- | --- | --- | --- |
| G-01 | 流式事件未发布 | 运行时补 / UI 降级 | 完整聊天是；降级 v1 可发 | GATE-01 |
| G-02 | transcript/输出持久化 | 运行时补 / UI 降级 | 完整历史是 | GATE-02 |
| G-03 | 浏览器 WS 认证 | SSE | 否 | GATE-03 |
| G-04 | 快照不完整 | 组合查询 | 否 | GATE-04 |
| G-05 | 配置 catalog | 隐藏 | 否（P1） | GATE-05 |
| G-06 | 审批详情 | 列表数据 | 否 | GATE-06 |
| G-07 | 升级详情/resolve | 列表/回复 | 否（P1） | GATE-06 |
| G-08 | SSE 心跳 | 客户端 stale | 否 | GATE-07 |
| G-09 | 请求/响应形状 | 适配层 | 否（必须适配） | GATE-08 |
| G-10 | OpenAPI 覆盖 | 手写 + 测试 | 否 | GATE-09 |
| G-11 | 富内容 | 文本 v1 | 否 | GATE-10 |
| G-12 | surface=web | 接受 api | 否 | GATE-11 |
| G-13 | 无 CORS | 同源反代 | 否（部署必须） | GATE-12 |
| G-14 | debug 权限 | 不依赖 | 否 | GATE-13 |
| G-15 | suspended 未登记 | 忽略 + 资源校验 | 否 | GATE-14 |
| G-16 | 事件信封大写 | 客户端双形状 | 否（已适配） | GATE-15 |
| G-17 | events 无 JSON 历史 | SSE 缓冲 | 否 | GATE-16 |
| G-18 | 创建会话忽略 name | 创建后 PATCH | 否（已适配） | GATE-17 |

> 任何缺口状态变化都必须更新本表、相关 FR 的验收、以及 `tools/check_design.py` 的检查。
| G-19 | MCP Apps 宿主 | 可选启用，默认回退 | 否 | 见 G-19 关闭门 |
