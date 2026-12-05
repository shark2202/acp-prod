---
type: API Contract
title: "05 · WebUI 接口契约"
description: "WebUI 对 ACP Prod /v1 的消费契约：认证、端点、SSE、错误、幂等、漂移与能力探测"
tags: [api, webui, contract, sse]
status: draft
sources:
  - id: acp-prod-api
    resource: ../../docs/04-api-contract.md
    title: ACP Prod API 契约
  - id: acp-prod-access
    resource: ../../docs/12-access-plane.md
    title: ACP Prod 接入平面
  - id: acp-prod-openapi
    resource: ../../contracts/openapi.yaml
    title: ACP Prod OpenAPI 3.1
  - id: acp-prod-errors
    resource: ../../contracts/error-catalog.md
    title: ACP Prod 错误目录
  - id: acp-prod-events
    resource: ../../contracts/event-catalog.md
    title: ACP Prod 事件目录
---

# 05 · WebUI 接口契约

> WebUI 是 `/v1` 的**普通消费者**。本文只约定消费方式与适配，不重新定义运行时 API；
> 端点语义以 [docs/04-api-contract.md](../../docs/04-api-contract.md) 为准，
> 机器形状以 [contracts/openapi.yaml](../../contracts/openapi.yaml) 为准。
> 当两者与实现不一致时，进入 §9 的漂移登记，由适配层吸收。

## 1. 原则

1. **只用公开面**：`/v1` REST、`/v1/events` SSE；不读 SQLite、不调内部 RPC、不直连 ACP。
2. **契约优先**：类型从 OpenAPI 生成；文档有而 OpenAPI 无的端点用手写类型 + 契约测试。
3. **资源为真相**：事件是信号；终态以 `GET` 资源为准。
4. **写必幂等**：所有副作用请求带 `Idempotency-Key`（除天然幂等的取消）。
5. **错误按 `code` 分支**：不解析 `detail` 做逻辑；`detail` 只展示。
6. **能力可探测**：缺端点/缺 scope/缺事件时显示原因并降级，不假装成功。

## 2. 连接与认证

### 2.1 Base URL

- 默认同源：`/v1`（推荐部署，见 [07](07-security-ops.md)）。
- 可选绝对 URL：`https://host/v1`（需运行时支持 CORS，缺口 G-13）。
- UI 只保存 origin（非敏感偏好）；token 单独管理。

### 2.2 凭据

```http
Authorization: Bearer <api_key-or-token>
Accept: application/json
Content-Type: application/json
X-Request-ID: <client-generated-id>      # 可选，服务端会回显 request_id
Idempotency-Key: <uuidv7>                # 写请求
If-Match: <etag>                         # 条件更新（若提供）
```

- 浏览器 WebSocket **不能**设置 `Authorization`；v1 不使用 WS（G-03）。
- `fetch` 可以设置头，因此 SSE 使用 `fetch` 而非 `EventSource`。
- token 不进入 URL、Referer、日志、`localStorage`。

### 2.3 whoami

`GET /v1/whoami` 是第一请求，返回：

```json
{
  "workspace_id": "ws_...",
  "environment_id": "env_...",
  "scopes": ["sessions:read", "turns:write"],
  "kind": "api_key",
  "session_id": ""
}
```

用途：验证凭据、驱动能力登记、显示身份。失败：401（无效）、403（无权限）、网络错误（可重试）。

### 2.4 scope 对照（UI 预检）

| 动作 | 需要的 scope（服务端最终裁决） |
| --- | --- |
| 查看会话/回合/审批列表 | `sessions:read` / `approvals:read` |
| 创建/修改/删除会话、park/complete | `sessions:write` |
| 发送/取消回合 | `turns:write` |
| 批准/拒绝 | `approvals:write` |
| 查看升级 | `supervision:read` |
| 回复升级 | `supervision:write` |
| 改监督策略 | `supervision:policy` |
| 查看事件 | `events:read` |
| Agent 只读 | `sessions:read` |
| Agent 管理 | `agents:write` / `admin:*` |
| Trigger/Webhook | `triggers:*` / `webhooks:*` |
| Sender/Message | `senders:*` / `messages:write` |
| Channel/Binding | `channels:*` |
| 配置读写 | `config:read` / `config:write` |
| 审计/用量 | `audit:read` / `usage:read` |
| 插件 | `plugins:read` / `plugins:write` + `admin:*` |

> 该表来自运行时实现（`internal/api` 的 `authorize` 字面量），比 docs/04 的部分 scope 描述更细；
> 以服务端 403 为准。缺 scope 时 UI 禁用动作并显示所需 scope。

## 3. 通用语义

### 3.1 错误（problem+json）

```ts
type Problem = {
  type: string;
  title: string;
  status: number;
  code: string;
  detail?: string;
  request_id?: string;
  retry_after?: number;
  errors?: { field?: string; code?: string; detail?: string }[];
};
```

- `Content-Type: application/problem+json`。
- UI 保存 `code/status/request_id/retry_after/errors`；按 `code` 选择文案与动作。
- 5xx 必须展示 `request_id` 供反查；4xx 不展示内部细节。

### 3.2 幂等

- 作用域 `(workspace, method, path, key)`；24h。
- 同键同体 → 原响应（同资源 id）；同键异体 → `409 idempotency_conflict`。
- UI 生成键的时机：用户提交动作时；**重试复用**，编辑内容后重新生成。
- 取消回合天然幂等，可不带键；仍建议带以便追踪。

### 3.3 分页

- `limit`（默认 20，最大 100）+ `after` → `{data, has_more, next_cursor}`。
- 事件按 `seq asc`；资源默认 `created_at desc`。
- UI 不并发拉全量；滚动/加载更多显式触发。

### 3.4 条件更新

- 可变资源返回 `ETag`；更新可带 `If-Match`。
- 412 `precondition_failed`：刷新资源、提示冲突、不自动覆盖。
- 触发器/配置类更新优先使用条件请求（若端点支持）。

### 3.5 限流

- 响应头 `RateLimit-Limit/Remaining/Reset`；超限 429 + `Retry-After`。
- UI 显示倒计时；不自动重试写请求；读请求可退避重试。

## 4. 端点映射

完整的「屏幕/动作 → 端点 → scope → 状态」表见 [ui-api-map.md](../contracts/ui-api-map.md)。
本节只列**关键路径与注意点**。

### 4.1 会话与回合

| 动作 | 请求 | 注意 |
| --- | --- | --- |
| 列表 | `GET /v1/sessions?status=&agent_id=&limit=&after=` | 分页；状态过滤 |
| 详情 | `GET /v1/sessions/{session_id}` | 资源真相 |
| 创建 | `POST /v1/sessions` | 形状漂移 G-09；见 §5.1 |
| 更新 | `PATCH /v1/sessions/{session_id}` | `permission_policy` 仅创建时；422 |
| 删除 | `DELETE /v1/sessions/{session_id}` | 关闭并回收；确认 |
| 挂起/恢复 | `POST .../suspend`、`POST .../resume` | 运行中回合 409 |
| 配置项 | `PATCH .../config` | body `{config_id, value}`；422 |
| 快照 | `GET .../snapshot` | 字段可能不全（G-04） |
| 回合列表 | `GET .../turns` | 分页 |
| 发回合 | `POST .../turns` | 202；形状漂移 G-09 |
| 回合详情 | `GET /v1/turns/{turn_id}` | 终态校验 |
| 取消 | `POST /v1/turns/{turn_id}/cancel` | 终态错误 |
| park | `POST .../park` | 运行中 409 |
| complete | `POST .../complete` | 完成 ≠ 关闭 |

### 4.2 审批与升级

| 动作 | 请求 | 注意 |
| --- | --- | --- |
| 待办列表 | `GET /v1/approvals?status=pending&session_id=` | 角标 |
| 决策 | `POST /v1/approvals/{approval_id}/decide` | `{decision, remember?}`；410/409 |
| 升级列表 | `GET /v1/escalations?status=open` | 角标 |
| 回复 | `POST /v1/escalations/{escalation_id}/reply` | `{text, by?}`；失败可重试 |
| 解决/重开 | `POST .../resolve`、`POST .../reopen` | 文档有；实现状态见 G-07 |

### 4.3 资源

| 资源 | 端点 | UI |
| --- | --- | --- |
| Agent | `GET/POST/PATCH/DELETE /v1/agents[/{id}]`、`POST .../probe`、`GET /v1/agent-catalog` | W-06 |
| Trigger | `GET/POST/PATCH/DELETE /v1/triggers[/{id}]`、`POST .../run`、`GET .../runs` | W-07 |
| Webhook | `GET/POST/PATCH/DELETE /v1/webhook-endpoints[/{id}]`、`GET .../deliveries`、`POST /v1/webhook-deliveries/{id}/replay` | W-08 |
| 订阅 | `GET/POST/PATCH/DELETE /v1/event-subscriptions[/{id}]`、`.../test`、`.../replay`、`.../deliveries` | W-11 |
| Channel | `GET/POST/DELETE /v1/channels[/{id}]`、`.../start`、`.../stop`、`GET .../health` | W-09 |
| Binding | `GET/POST/DELETE /v1/channel-bindings[/{id}]` | W-09 |
| Sender | `GET/POST/PATCH/DELETE /v1/senders[/{id}]`、`.../verify` | W-10 |
| Message | `POST /v1/messages`、`GET /v1/messages/{id}`、`.../replay` | W-10 |
| 抑制 | `GET/POST/DELETE /v1/suppressions[/{address}]` | W-10 |
| 配置 | `GET /v1/config`、`.../status`、`.../export`、`POST .../validate`、`.../apply`、`.../rollback`、`.../resolve` | W-13 |
| 审计/用量 | `GET /v1/audit`、`GET /v1/usage` | W-14 |
| MCP token | `GET/POST /v1/mcp-tokens`、`DELETE .../{id}` | W-15 |
| 事件 | `GET /v1/events?session_id=&type=&after=` | W-12 |

> 实现提供若干短别名（如 `/v1/webhooks`、`/v1/bindings`）；UI 使用**文档规范路径**，
> 不依赖别名。别名差异进入 G-10（OpenAPI 覆盖不足）。

## 5. 写入形状与契约漂移

### 5.1 创建会话

契约（docs/04 / OpenAPI）倾向于 `agent_id`；运行时实测接受 `agent`（Agent key），响应为
`{session_id, status}`，不是完整 Session。适配：

```ts
// 发送：只使用运行时实际接受的字段（agent = Agent key）
{ agent: agentKey, name?, workdir?, permission_policy?, supervision_enabled? }

// 响应后：GET /v1/sessions/{session_id} 补全
```

- UI 的 Agent 选择器以 **Agent.key** 为值（同时显示 name/id）。
- 若 422 指向未知字段，按 `errors[].field` 提示；不盲目重试。
- 契约对齐后（G-09 关闭）切换为 `agent_id`，保留兼容分支一个版本。

### 5.2 发送回合

契约示例为 `input` 对象；运行时实测为顶层 `text` + 可选 `resources`，响应 `{turn_id}`：

```ts
{ text: string, resources?: ResourceRef[] }
```

- UI 以 `text` 发送；若未来要求 `input.text`，适配层可切换。
- `Idempotency-Key` 同时放 header 与 body 的 `idempotency_key`（运行时兼容两者）。
- 202 只表示入队；不显示「已回复」。

### 5.3 创建/更新的响应补全

运行时部分 POST 返回精简对象（如 `{session_id,status}`）。规则：

1. 成功状态码后立即用返回 id 拉详情；
2. 若拉取失败，展示乐观摘要并标记 `unconfirmed`，下次刷新修正；
3. 不把精简响应当完整资源渲染。

## 6. 实时事件（SSE）

### 6.1 连接

```http
GET /v1/events?types=turn.*,session.*,approval.*,escalation.*,anomaly.*,config.* HTTP/1.1
Accept: text/event-stream
Authorization: Bearer <token>
Last-Event-ID: 918273          # 重连时
```

- 也可用 `GET /v1/sessions/{session_id}/events?types=...` 做单会话流；v1 优先用 `/v1/events`
  一条连接覆盖全应用，减少连接数。
- `types` 支持前缀通配；UI 只请求需要的族，避免无关流量。
- 认证失败：401/403（普通 HTTP 响应，不是 SSE 帧）；客户端停止重连并提示。

### 6.2 帧格式

```text
: connected

id: 918274
event: turn.output.delta
data: {"id":"evt_...","seq":918274,"type":"turn.output.delta",...}

event: resync
data: {"reason":"gap_too_old","last_seq":918273}
```

- `id` = workspace `seq`；`event` = 事件 `type`；`data` = 完整事件 JSON。
- **注意**：当前运行时的 `data` 是 Go 默认大写字段（`ID/Seq/Type/OccurredAt/...`），
  与事件目录的小写契约不同（G-16）。客户端必须双形状归一。
- `resync` 无 `id`；`reason` 可能为 `gap_too_old` / `future_cursor` 等。
- 服务端当前只发 `: connected`，未保证 15s 心跳（G-08）；客户端 45s 无帧判 stale 并重连。
- `GET /v1/events` 当前只提供 SSE，不是 JSON 历史列表（G-17）；检查器使用有界缓冲。

### 6.3 客户端处理

1. 解析帧；坏 JSON 记诊断，不崩。
2. 校验信封；按 `id` 去重；按 `seq` 排序。
3. 应用到 reducer；未知类型只进检查器。
4. 收到 `resync`：进入重建流程（[03 §6.4](03-architecture.md#64-resync)）。
5. 重连：`Last-Event-ID` = 最后成功应用的 `seq`（不是最后收到的）；退避 + 抖动。
6. 401/403：停止，进入 reauth/scope；不无限重试。
7. 页面隐藏：可暂停读取（abort）并保存游标；可见时重连。若服务端窗口可能过期，直接 resync。

### 6.4 背压

- 每连接服务端有界缓冲；溢出发 `resync`。客户端必须能重建，不依赖完整回放。
- 客户端检查器缓冲有界（默认 5,000），领域投影只保留必要数据。
- 慢渲染不阻塞读取：读取与 reducer 解耦，按帧批量提交。

### 6.5 可选 WS（P1）

仅当部署满足以下之一时启用：

- 运行时提供一次性 ticket（`POST /v1/realtime-tickets`，G-03）；
- 同源反代能为 WS 注入 `Authorization`（需明确信任边界）。

启用后必须复用同一 reducer/游标/能力；不允许 UI 行为分叉。v1 默认不启用。

## 7. 事件 → 领域动作

完整映射见 [event-actions.md](../contracts/event-actions.md)。摘要：

| 事件 | UI 效果 |
| --- | --- |
| `turn.queued/started/completed/failed/cancelled` | 回合状态、终态、角标 |
| `turn.output.delta/thinking.delta` | 文本/思考增量（缺口 G-01） |
| `turn.tool.started/completed` | 工具时间线（缺口 G-01） |
| `turn.plan.updated` | 计划步骤（缺口 G-01） |
| `turn.usage` | 用量（缺口 G-01） |
| `session.parked/unparked/resumed/failed/closed` | 会话状态、等待原因 |
| `supervision.completed` | 完成标记（不关闭会话） |
| `approval.requested/decided/expired` | 审批待办/角标 |
| `escalation.opened/replied/resolved/expired` | 升级待办/角标 |
| `anomaly.detected/resolved` | 异常提示 |
| `config.applied/rejected/conflict` | 配置 generation/冲突 |
| `webhook.*`/`message.*`/`channel.*` | 对应资源列表增量 |
| 未知 | 仅检查器 |

## 8. 错误 → UX 映射

| code | HTTP | UI 行为 |
| --- | --- | --- |
| `unauthorized` | 401 | 清空 token，进入 reauth；不自动重发写请求 |
| `insufficient_scope` | 403 | 显示所需 scope；禁用动作；不重试 |
| `forbidden` | 403 | 显示策略拒绝；提供 request_id |
| `not_found` / `session_not_found` / `turn_not_found` / `approval_not_found` / `escalation_not_found` | 404 | 显示不存在/无权限；返回列表；不反复轮询 |
| `validation_failed` | 422 | 字段级错误 `errors[]`；聚焦首个字段 |
| `invalid_schedule` / `webhook_filter_invalid` / `config_invalid` | 422 | 表单/JSON Pointer 定位 |
| `conflict` / `idempotency_conflict` / `binding_conflict` / `session_busy` | 409 | 刷新资源/提示重试；同键异体不重发 |
| `precondition_failed` | 412 | 刷新后重试；提示他人已修改 |
| `approval_expired` | 410 | 标记终态，移除待办 |
| `approval_not_pending` / `turn_not_cancellable` / `session_closed` | 409 | 标记终态，刷新 |
| `queue_full` | 429 | 显示队列满 + `retry_after`；保留草稿 |
| `rate_limited` / `quota_exceeded` | 429 | 倒计时/配额说明；不自动重试写 |
| `agent_unavailable` / `agent_crashed` / `agent_handshake_failed` | 502/503 | 可重试；显示 agent 状态与 request_id |
| `service_unavailable` / `deadline_exceeded` | 503/504 | 可重试；全局健康条降级 |
| `internal_error` | 500 | 显示 request_id；提供刷新/重试 |
| 未知 code | * | 显示 title/detail/request_id；按 HTTP 4xx/5xx 给通用动作 |

**文案原则**：先说「发生了什么」，再说「你能做什么」，最后给 `code`/`request_id`（可复制）。
不把 `detail` 当稳定逻辑；不展示堆栈/SQL/路径。

## 9. 契约漂移登记

| 漂移 | 契约/文档 | 实现 | 影响 | 处理 |
| --- | --- | --- | --- | --- |
| 创建会话字段 | `agent_id` | `agent` | 创建失败/误解 | 适配层，G-09 |
| 创建会话响应 | 完整 `Session` | `{session_id,status}` | 首屏缺字段 | 创建后 GET |
| 创建回合 body | `input` 对象 | `text` | 发送失败 | 适配层，G-09 |
| 创建回合响应 | `Turn` | `{turn_id}` | 无状态字段 | 事件 + GET |
| WS 鉴权 | Bearer 或 ticket | 仅 Authorization 头 | 浏览器不可用 | 用 SSE，G-03 |
| CORS | 未强制 | 无 CORS | 跨源失败 | 同源反代，G-13 |
| SSE 心跳 | 15s | 仅 connected | 空闲断连 | 客户端 stale 重连，G-08 |
| 快照字段 | 状态/最近回合/审批/usage | 状态/wait_reason/depth | 首屏不全 | 组合查询，G-04 |
| 审批详情 | `GET /approvals/{id}` | 仅列表 | 详情缺 | 用列表项，G-06 |
| 升级详情/解决 | 有 | 列表/回复 | resolve 不可用 | 只读/回复，G-07 |
| OpenAPI 覆盖 | 文档全量 | 部分 | 生成类型缺 | 手写 + 测试，G-10 |
| UI 写入 surface | `surface=web` 概念 | 写路径记为 `api` | 审计来源粗 | 记录为已知限制，G-12 |
| 挂起事件类型 | 目录未登记 `session.suspended` | 运行时实际发布 | 未知事件 | UI 忽略 + 资源校验，G-15 |
| 事件信封字段 | 小写 `id/seq/type/occurred_at` | 大写 `ID/Seq/Type/OccurredAt` | 消费者解析失败 | UI 双形状归一，G-16 |
| `GET /v1/events` | JSON 历史列表 | 始终 SSE | 历史分页不可用 | 检查器用 SSE 缓冲，G-17 |
| 创建会话 name | 契约含 name | 被忽略 | 创建后名称为 id | 创建后 PATCH，G-18 |

> 漂移不是 UI 的错误，但 UI **必须**显式吸收并在诊断中暴露；不允许静默失败。

## 10. 能力探测

启动时构建 `CapabilityRegistry`：

1. scope 来自 `whoami`。
2. 已知缺口来自编译期常量（与本文同步）。
3. 环境探测：`GET /v1/config/status`、`GET /v1/agents` 等首屏资源；404/405/501 标记不可用。
4. 首次使用端点时的 404/405/501 回写能力（会话内缓存）。
5. 运行时版本（若 `/healthz` 或响应头暴露）用于兼容提示；不猜测版本。

能力状态三态：`available` / `unavailable(reason)` / `unknown`（未探测）。`unknown` 不作为可用。

## 11. 版本与兼容

- `/v1` 只做加法；UI 必须忽略未知字段/事件/枚举。
- 破坏性变更走 `/v2`；UI 的 base URL 可配置版本前缀。
- 弃用头（`Deprecation`/`Sunset`/`Link rel=deprecation`）显示非阻断提示。
- UI 版本与运行时版本不强制绑定；能力探测决定功能，而非版本号比较。

## 12. 安全头与传输

- HTTPS 强制；HSTS（部署层）。
- 同源部署时 `connect-src 'self'`；跨源时明确列出 API origin。
- `Authorization` 不进入 URL/Referer；页面设置 `Referrer-Policy: no-referrer`。
- SSE 响应设置 `Cache-Control: no-cache`；反代关闭缓冲。
- 不依赖 cookie；CSRF 不适用（Bearer 头 + 同源）。
