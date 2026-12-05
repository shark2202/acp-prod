---
type: Domain Model
title: "04 · WebUI 领域模型"
description: "客户端实体、状态机、事件投影、缓存键、乐观合并与未知值处理"
tags: [domain, webui, state]
status: draft
sources:
  - id: acp-prod-domain
    resource: ../../docs/03-domain-model.md
    title: ACP Prod 领域模型
  - id: acp-prod-events
    resource: ../../contracts/event-catalog.md
    title: ACP Prod 事件目录
---

# 04 · WebUI 领域模型

> 客户端不拥有业务真相。本文的「实体」是**服务端资源的投影**；「事件」是增量信号。
> 资源字段以 API 契约为准，UI 只增加必要的视图状态（loading/error/selection/optimistic）。

## 1. 实体总览

```mermaid
erDiagram
    PRINCIPAL ||--o{ SESSION : owns
    AGENT ||--o{ SESSION : instantiates
    SESSION ||--o{ TURN : runs
    SESSION ||--o{ APPROVAL : requests
    SESSION ||--o{ ESCALATION : opens
    SESSION ||--o| SUPERVISION : configures
    SESSION ||--o{ CHANNEL_BINDING : binds
    TRIGGER ||--o{ TRIGGER_RUN : records
    WEBHOOK_ENDPOINT ||--o{ DELIVERY : receives
    EVENT_SUBSCRIPTION ||--o{ DELIVERY : delivers
    SENDER ||--o{ MESSAGE : emits
    CHANNEL ||--o{ CHANNEL_BINDING : serves
    WORKSPACE ||--o{ EVENT : emits
```

实体清单：

| 实体 | 关键字段（UI 使用） | 来源 |
| --- | --- | --- |
| Principal | workspace_id, environment_id, kind, scopes, session_id | `GET /v1/whoami` |
| Agent | id, key, name, adapter, status, access_mode, capabilities, last_error | `GET /v1/agents[/{id}]` |
| Session | id, key, agent_id, name, mode, status, wait_reason, workdir, permission_policy, supervision_enabled, usage, metadata, timestamps | `GET /v1/sessions[/{id}]` |
| SessionSnapshot | session_id, status, wait_reason, depth, usage（有则） | `GET /v1/sessions/{id}/snapshot` |
| Turn | id, session_id, status, source, input, output, error, idempotency_key, timestamps | `GET /v1/turns/{id}`、列表 |
| Approval | id, session_id, turn_id, kind, request, status, expires_at, decided_by, decided_at | `GET /v1/approvals` |
| Escalation | id, session_id, kind, status, resolution, reason, question, notifications, timestamps | `GET /v1/escalations` |
| SupervisionPolicy | enabled, thresholds, modules, notifiers, quiet_hours | `GET/PUT /sessions/{id}/supervision` |
| Trigger | id, type, schedule, target, task, filters, state, next_run_at, run_count | `GET /v1/triggers[/{id}]` |
| TriggerRun | id, trigger_id, session_id, status, error, timestamps | `GET /v1/triggers/{id}/runs` |
| WebhookEndpoint | id, key, url, status, secret (once), events | `GET /v1/webhook-endpoints` |
| Delivery | id, endpoint/subscription, event_id, status, attempts, next_attempt | `.../deliveries` |
| EventSubscription | id, url, event_types, status, secret_ref | `GET /v1/event-subscriptions` |
| Channel | id, name, kind, status, health, direction | `GET /v1/channels` |
| ChannelBinding | id, channel_id, session_id, target, allowlist, direction | `.../bindings` |
| Sender | id, type, name, status, quota/usage | `GET /v1/senders` |
| Message | id, sender_id, kind, status, attempts, target, timestamps | `GET /v1/messages[/{id}]` |
| Event | id, seq, type, occurred_at, session_id, turn_id, data, trace_id | SSE / `GET /v1/events` |
| AuditEntry | id, surface, actor, action, resource, result, request_id, created_at | `GET /v1/audit` |
| UsageBucket | group, key, turns, input_tokens, output_tokens, active_minutes, cost_usd | `GET /v1/usage` |
| ConfigStatus | generation, authority, files, conflicts | `GET /v1/config/status` |

> 字段缺失时 UI 显示「未知/不可用」，不构造假值。数值型 usage 缺失不显示 0，而显示 `—`。

## 2. 客户端私有状态

| 类型 | 字段 | 位置 | 生命周期 |
| --- | --- | --- | --- |
| ConnectionState | phase, lastError, lastEventAt, reconnectCount, stale | connection store | 会话 |
| ViewState | loading, error, empty, hasMore, nextCursor | 各 store | 会话 |
| OptimisticTurn | clientId, text, createdAt, status=`sending` | turn store | 提交到 202/失败 |
| PendingEvent | event, receivedAt | event store | 资源加载后重放 |
| UiPrefs | theme, locale, sidebar, density, eventBufferSize | `localStorage`（非敏感） | 持久 |
| StreamCursor | seq, sessionId? | `sessionStorage` | 刷新/重连 |
| DiagnosticEntry | method, path, status, duration, requestId | observability store | 最近 N 条 |
| Capability | id, available, reason, gap | capability registry | 构建期+会话探测 |

敏感数据（token、secret、完整 Authorization）**不进入**任何持久状态。

## 3. 状态机

### 3.1 连接

```mermaid
stateDiagram-v2
    [*] --> disconnected
    disconnected --> validating: 提交凭据
    validating --> connected: whoami 200
    validating --> reauth: 401
    validating --> disconnected: 网络/5xx
    connected --> degraded: SSE 断开/能力缺失
    degraded --> connected: 恢复
    connected --> reauth: 401
    degraded --> reauth: 401
    reauth --> validating: 重新提交
    connected --> disconnected: 登出
```

### 3.2 会话（服务端状态，UI 只映射）

`provisioning → idle → running → waiting → suspended → failed → closed`（以契约/API 为准）。

UI 映射：

| status | 标签 | 颜色 | 说明 |
| --- | --- | --- | --- |
| provisioning | 准备中 | info | 进程/握手 |
| idle | 空闲 | neutral | 可接收回合 |
| running | 运行中 | active | 有活跃回合 |
| waiting | 等待 | warning | `wait_reason` 必显示 |
| suspended | 已挂起 | muted | 可 resume |
| failed | 失败 | danger | 显示 last_error |
| closed | 已关闭 | muted | 只读 |

`wait_reason` 映射：`ask_user` 等待用户、`permission` 等待审批、`channel_reply` 等待通道回复、
`supervision` 监督中、`error` 错误、`blocker` 硬阻塞、`empty` 空闲。**未知值原样显示**。

### 3.3 回合

```mermaid
stateDiagram-v2
    [*] --> sending: 点击发送
    sending --> queued: 202
    sending --> failed: 4xx/5xx
    queued --> running: turn.started
    queued --> cancelled: 取消/事件
    running --> succeeded: turn.completed
    running --> failed: turn.failed
    running --> cancelled: turn.cancelled
    succeeded --> [*]
    failed --> [*]
    cancelled --> [*]
```

- `sending` 是客户端私有；服务端不存在该状态。
- `stop_reason` 是回合原因，不是任务完成；UI 不得据此关闭会话或标记完成。
- 终态后仍可查看输出/工具/用量（若有）。

### 3.4 审批

`pending → approved | denied | expired | cancelled`。

- `pending` 显示倒计时；过期后按钮禁用并显示终态。
- 决策进行中：本地 `deciding`（不进入服务端状态），禁止重复提交。
- `remember` 只影响未来请求；UI 不把它当作本条的替代决策。

### 3.5 升级

`open → notifying → awaiting_reply → nudged → resolved | expired | cancelled`。

- UI 只显示服务端状态；回复成功不直接改 `resolved`，等事件。
- `resolution` 仅在终态有值；显示原因（completed/superseded/expired/cancelled/resolved）。

### 3.6 SSE 连接

`closed → connecting → open → draining → closed`；`open → stale → reconnecting`。

- `stale` 是客户端判定（45s 无事件），不是服务端状态。
- `draining` 用于页面隐藏/主动暂停：停止 UI 更新，保留游标。

## 4. 事件信封与归并

### 4.1 信封

```ts
type EventEnvelope = {
  id: string;            // evt_...
  seq: number;           // workspace 内单调
  workspace_id?: string;
  session_id?: string;
  turn_id?: string;
  type: string;          // domain.entity.action
  occurred_at: string;   // RFC3339
  data?: Record<string, unknown>;
  trace_id?: string;
  storage_ref?: string;
};
```

校验：

- `id` 非空、`seq` 为非负整数、`type` 含 `.`、`occurred_at` 可解析；否则进 `deadLetters`。
- 未知字段保留在 `raw`。
- 同一 `id` 重复到达：丢弃并计数。
- `seq <= cursor`：若 `id` 未见过，仍可能补发；按 id 去重后决定是否应用。

### 4.2 归并顺序

1. 连接层按 `seq` 排序（同 seq 保持到达顺序）。
2. 去重（`id`）。
3. 会话过滤（当前视图订阅集合）。
4. reducer 应用；返回 effects。
5. effects 异步执行（资源刷新），结果再合并；合并时以资源版本/`updated_at` 为准。

### 4.3 事件分类与领域效果

| 事件族 | 领域效果 | 需要刷新 |
| --- | --- | --- |
| `session.*` | 更新 session 投影、wait_reason、completion | `GET session`（终态/异常时） |
| `turn.*` | 更新 turn、消息、工具、用量 | `GET turn`（终态时） |
| `approval.*` | 更新审批列表/详情、角标 | `GET approvals`（若条目缺失） |
| `escalation.*` | 更新升级列表/详情 | `GET escalations` |
| `anomaly.*` | 在会话/总览显示异常 | 无 |
| `supervision.*` | 完成/催办状态 | `GET supervision`（策略变更时） |
| `config.*` | 配置 generation/冲突提示 | `GET config/status` |
| `channel.*`/`message.*`/`webhook.*` | 资源列表增量 | 对应列表 |
| 未知 | 仅检查器 | 无 |

完整的「事件 → 动作」表见 [event-actions.md](../contracts/event-actions.md)。

## 5. 投影（View Models）

### 5.1 会话列表项

```ts
type SessionListItem = {
  id: string;
  name: string;
  key?: string;
  agentName?: string;
  status: SessionStatus | string;
  waitReason?: string;
  supervision: boolean;
  lastActiveAt?: string;
  usage?: { inputTokens?: number; outputTokens?: number; costUsd?: number };
  attention: 'none' | 'waiting' | 'approval' | 'escalation' | 'failed';
};
```

`attention` 由以下优先级派生：`escalation open` > `approval pending` > `status=failed` > `waiting` > `none`。

### 5.2 回合时间线

```ts
type TurnView = {
  id: string;               // 服务端 id 或 client id
  status: 'sending' | TurnStatus;
  inputText: string;
  output: TextSegment[];    // 按 delta 归并
  thinking?: TextSegment[];
  tools: ToolCallView[];
  plan?: PlanStep[];
  usage?: Usage;
  stopReason?: string;
  error?: ProblemView;
  timestamps: { queuedAt?: string; startedAt?: string; endedAt?: string };
};
```

- 多个 `turn.output.delta` 按 `index` 归并；无 `index` 时按到达顺序追加。
- `tool` 以 `tool_call_id` 归并 started/completed；缺失 id 时生成稳定本地 key。
- 事件不足时 `output` 为空并标记 `degraded=true`，不插入占位文本。

### 5.3 注意力队列

```ts
type AttentionItem =
  | { kind: 'approval'; id: string; sessionId: string; risk?: string; expiresAt?: string }
  | { kind: 'escalation'; id: string; sessionId: string; escalationKind: string; question?: string }
  | { kind: 'failed_session'; id: string; error?: string }
  | { kind: 'stale_stream'; since: string };
```

排序：过期时间升序（审批）→ 创建时间升序（升级）→ 失败时间降序。被取消/解决的条目移除。

### 5.4 角标

- Approval badge = `?status=pending` 的总数（或当前已加载的 pending 数；以服务端总数优先）。
- Escalation badge = `?status=open` 的总数。
- 连接/流异常 badge 单独显示，不混入业务待办。

## 6. 缓存、游标与失效

| 数据 | 缓存策略 | 失效 |
| --- | --- | --- |
| whoami | 会话内 | 401/登出 |
| sessions 列表 | 分页缓存 + 事件增量 | 新建/删除/过滤切换 |
| session 详情 | 按 id | 事件 / PATCH / 生命周期动作 |
| turns | 按 session 分页 | 新回合/终态事件 |
| approvals | 列表 + 事件 | 决策/过期事件 |
| escalations | 列表 + 事件 | 回复/解决事件 |
| agents/triggers/... | 列表 + 显式刷新 | CRUD 后 |
| audit/usage | 查询参数键 | 手动刷新/时间范围变化 |
| events 检查器 | 环形缓冲 | 清空/超过 N |

规则：

- 事件到达不**盲信**为最终状态；终态事件触发一次资源校验（防事件丢失/乱序）。
- 资源查询返回的 `updated_at`/generation 比缓存新时才覆盖；否则保留并记录异常。
- 切换 workspace/environment（重新认证）时清空全部领域缓存与游标。

## 7. 乐观更新与对账

| 动作 | 乐观？ | 对账 |
| --- | --- | --- |
| 发送回合 | 是（仅 `sending` 占位） | 202 `turn_id` 合并；事件/查询确认 |
| 取消回合 | 否（等 202/终态） | 终态事件 |
| 审批决策 | 否 | 决策响应 + 事件 |
| 升级回复 | 否 | 回复响应 + 事件 |
| 会话创建 | 否 | 201/202 + GET |
| 会话 PATCH/删除 | 否 | 响应 + GET/列表刷新 |
| 配置 apply | 否 | apply 结果 + status |
| 资源 CRUD | 否 | 响应 + 列表刷新（可本地插入临时项但标 pending） |

失败回滚：删除乐观项；恢复草稿；显示 `ProblemError`；保留幂等键供重试。
成功但对账超时：标记 `unconfirmed`，下次事件/刷新修正；不重复发送。

## 8. 未知值、兼容与容错

1. 未知 `status`/`wait_reason`/`resolution`：显示原始字符串 + 中性样式，不隐藏条目。
2. 未知事件类型：保留在检查器，不改变领域状态；计数可见。
3. 未知字段：保留在 `raw`，不因额外字段报错。
4. 缺失 `id` 的事件：丢弃并记录（无法去重）。
5. 时间解析失败：显示原文，排序置后；不抛异常。
6. 超大 `data`：检查器截断展示，保留 `storage_ref` 提示。
7. 列表响应形状漂移（数组 vs `{data}`）：适配层归一；无法识别则显示契约错误与 request_id。

## 9. 术语对齐

| UI 文案（zh） | 领域/API | 不要混用 |
| --- | --- | --- |
| 会话 | Session | 不要叫「聊天/对话」（回合才是对话单位） |
| 回合 | Turn | 不要叫「消息」（一条消息可能对应多个事件） |
| 审批 | Approval | 不要叫「权限弹窗」（它是持久资源） |
| 升级 | Escalation | 不要叫「告警」（告警是运维概念） |
| 完成 | completion / `supervision.completed` | 不要用「结束/关闭」代替 |
| 挂起 | suspend | 不要与「暂停/park」混用 |
| 等待 | waiting + wait_reason | 不要笼统显示「忙碌」 |
| 触发 | Trigger | 不要叫「定时任务」（还有 webhook/manual） |
| 投递 | Delivery | 不要叫「回调日志」 |
| 事件 | Event | 不要叫「消息」 |

## 10. 数据保留与隐私

- 客户端不持久化消息/turn/审批正文；只保留内存投影与诊断。
- `sessionStorage` 只存游标与 UI 偏好；不含 token/secret/正文。
- 诊断条目保留最近 200 条，导出前脱敏（Authorization、cookie、secret、长正文截断）。
- 关闭 tab 即丢弃内存数据；重新打开从服务端重建。
