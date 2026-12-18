---
type: Contract Map
title: "WebUI · 屏幕 ↔ API ↔ scope 映射"
description: "每个屏幕的主端点、写动作、scope、实时事件与实现状态"
tags: [contract, webui, mapping]
status: draft
sources:
  - id: api-contract
    resource: ../../docs/04-api-contract.md
    title: ACP Prod API 契约
  - id: openapi
    resource: ../../contracts/openapi.yaml
    title: ACP Prod OpenAPI
  - id: gaps
    resource: capability-gaps.md
    title: 运行时能力缺口
---

# WebUI · 屏幕 ↔ API ↔ scope 映射

> 状态列：`live` = 运行时已实现；`contract` = 契约/文档有、UI 可用（实现可能部分）；
> `gap G-xx` = 需要运行时补齐或 UI 降级。UI 优先使用**文档规范路径**。

## 1. 屏幕主映射

| 屏幕 | 主端点 | scope | 实时事件 | 状态 |
| --- | --- | --- | --- | --- |
| W-00 连接 | `GET /v1/whoami` | 任意有效 token | — | live |
| W-01 总览 | `GET /v1/sessions`、`GET /v1/approvals`、`GET /v1/escalations` | `sessions:read`、`approvals:read`、`supervision:read` | 全部注意力族 | live |
| W-02 会话列表 | `GET /v1/sessions`、`POST /v1/sessions` | `sessions:read` / `sessions:write` | `session.*` | live（形状 G-09） |
| W-03 会话工作区 | `GET /v1/sessions/{session_id}`、`GET /v1/sessions/{session_id}/turns`、`GET /v1/sessions/{session_id}/snapshot` | `sessions:read` | `turn.*`、`approval.*`、`escalation.*`、`session.*` | live / gap G-01/G-02/G-04 |
| W-04 审批 | `GET /v1/approvals`、`POST /v1/approvals/{approval_id}/decide` | `approvals:read` / `approvals:write` | `approval.*` | live；详情 G-06 |
| W-05 升级 | `GET /v1/escalations`、`POST /v1/escalations/{escalation_id}/reply` | `supervision:read` / `supervision:write` | `escalation.*` | live；resolve/reopen G-07 |
| W-06 Agents | `GET /v1/agents`、`GET /v1/agents/{agent_id}`、`GET /v1/agent-catalog` | `sessions:read` | `session.*`（间接） | live |
| W-07 Triggers | `GET /v1/triggers`、`POST /v1/triggers`、`GET /v1/triggers/{trigger_id}` | `triggers:read` / `triggers:write` | `trigger.*` | live（CRUD 子集） |
| W-08 Webhooks | `GET /v1/webhook-endpoints`、`POST /v1/webhook-endpoints`、`GET /v1/webhook-endpoints/{endpoint_id}/deliveries` | `webhooks:read` / `webhooks:write` | `webhook.*` | live（部分） |
| W-09 Channels | `GET /v1/channels`、`POST /v1/channel-bindings` | `channels:read` / `channels:write` | `channel.*` | live（部分） |
| W-10 Delivery | `GET /v1/senders`、`POST /v1/messages`、`GET /v1/suppressions` | `senders:read` / `messages:write` | `message.*`、`email.*` | live（部分） |
| W-11 Subscriptions | `GET /v1/event-subscriptions`、`POST /v1/event-subscriptions` | `events:read` / `events:write` | `callback.*` | live（部分） |
| W-12 Events | `GET /v1/events`（SSE）、`GET /v1/events`（分页） | `events:read` | 全部 | live |
| W-13 Config | `GET /v1/config`、`GET /v1/config/status`、`POST /v1/config/apply` | `config:read` / `config:write` | `config.*` | live（部分） |
| W-14 Audit & Usage | `GET /v1/audit`、`GET /v1/usage` | `audit:read` / `usage:read` | — | live |
| W-15 Settings | `GET /v1/whoami`、`GET /v1/mcp-tokens`、`POST /v1/mcp-tokens` | `admin:*`（MCP token） | — | live（部分） |

## 2. 会话与回合动作

| 动作 | 方法/路径 | scope | 幂等 | 状态 | 备注 |
| --- | --- | --- | --- | --- | --- |
| 列出会话 | `GET /v1/sessions` | `sessions:read` | 读 | live | `status`/`agent_id`/分页 |
| 会话详情 | `GET /v1/sessions/{session_id}` | `sessions:read` | 读 | live | — |
| 创建会话 | `POST /v1/sessions` | `sessions:write` | 是 | live | G-09：`agent` vs `agent_id` |
| 更新会话 | `PATCH /v1/sessions/{session_id}` | `sessions:write` | 否（条件） | live | policy 仅创建时 |
| 删除会话 | `DELETE /v1/sessions/{session_id}` | `sessions:write` | 否 | live | 关闭+回收 |
| 挂起 | `POST /v1/sessions/{session_id}/suspend` | `sessions:write` | 否 | live | 运行中 409 |
| 恢复 | `POST /v1/sessions/{session_id}/resume` | `sessions:write` | 否 | live | 不新建 ACP 会话 |
| 置等待 | `POST /v1/sessions/{session_id}/park` | `sessions:write` | 否 | live | 运行中 409 |
| 声明完成 | `POST /v1/sessions/{session_id}/complete` | `supervision:write` | 是 | live | 不关闭会话 |
| 快照 | `GET /v1/sessions/{session_id}/snapshot` | `sessions:read` | 读 | live | 字段不全 G-04 |
| 配置项 | `PATCH /v1/sessions/{session_id}/config` | `sessions:write` | 否 | live | catalog 未暴露 G-05 |
| 监督策略 | `GET/PUT /v1/sessions/{session_id}/supervision` | `supervision:read` / `supervision:policy` | 否 | live | — |
| 回合列表 | `GET /v1/sessions/{session_id}/turns` | `sessions:read` | 读 | live | — |
| 发回合 | `POST /v1/sessions/{session_id}/turns` | `turns:write` | 是 | live | G-09：`text` vs `input` |
| 回合详情 | `GET /v1/turns/{turn_id}` | `sessions:read` | 读 | live | 输出可能为空 G-02 |
| 取消回合 | `POST /v1/turns/{turn_id}/cancel` | `turns:write` | 天然 | live | 终态 409 |

## 3. 审批与升级

| 动作 | 方法/路径 | scope | 状态 | 备注 |
| --- | --- | --- | --- | --- |
| 审批列表 | `GET /v1/approvals` | `approvals:read` | live | `status`/`session_id` |
| 审批决策 | `POST /v1/approvals/{approval_id}/decide` | `approvals:write` | live | 410/409 |
| 升级列表 | `GET /v1/escalations` | `supervision:read` | live | `status=open` |
| 回复升级 | `POST /v1/escalations/{escalation_id}/reply` | `supervision:write` | live | `escalation_reply_failed` |
| 解决升级 | `POST /v1/escalations/{escalation_id}/resolve` | `supervision:write` | gap G-07 | UI 仅能力可用时显示 |
| 重开升级 | `POST /v1/escalations/{escalation_id}/reopen` | `supervision:write` | gap G-07 | 同上 |

## 4. 资源管理

| 资源/动作 | 方法/路径 | scope | 状态 | 备注 |
| --- | --- | --- | --- | --- |
| 审计列表 | `GET /v1/audit` | `audit:read` | live | 过滤/导出 |
| 用量 | `GET /v1/usage` | `usage:read` | live | 分组 |
| Agent 列表 | `GET /v1/agents` | `sessions:read` | live | — |
| Agent 详情 | `GET /v1/agents/{agent_id}` | `sessions:read` | live | — |
| Agent 目录 | `GET /v1/agent-catalog` | `sessions:read` | live | — |
| Agent 注册 | `POST /v1/agents` | `agents:write` | live | 管理员 |
| Agent 更新 | `PATCH /v1/agents/{agent_id}` | `agents:write` | live | — |
| Agent 删除 | `DELETE /v1/agents/{agent_id}` | `agents:write` | live | 活跃会话 409 |
| Agent 探测 | `POST /v1/agents/{agent_id}/probe` | `agents:write` | live | — |
| Trigger 列表 | `GET /v1/triggers` | `triggers:read` | live | — |
| Trigger 创建 | `POST /v1/triggers` | `triggers:write` | live | — |
| Trigger 详情 | `GET /v1/triggers/{trigger_id}` | `triggers:read` | live | — |
| Trigger 更新 | `PATCH /v1/triggers/{trigger_id}` | `triggers:write` | live | — |
| Trigger 删除 | `DELETE /v1/triggers/{trigger_id}` | `triggers:write` | live | — |
| Trigger 手动运行 | `POST /v1/triggers/{trigger_id}/run` | `triggers:write` | live | — |
| Trigger 运行记录 | `GET /v1/triggers/{trigger_id}/runs` | `triggers:read` | live | — |
| Webhook 列表 | `GET /v1/webhook-endpoints` | `webhooks:read` | live | — |
| Webhook 创建 | `POST /v1/webhook-endpoints` | `webhooks:write` | live | secret 一次 |
| Webhook 详情 | `GET /v1/webhook-endpoints/{endpoint_id}` | `webhooks:read` | live | 不含 secret |
| Webhook 更新 | `PATCH /v1/webhook-endpoints/{endpoint_id}` | `webhooks:write` | live | — |
| Webhook 删除 | `DELETE /v1/webhook-endpoints/{endpoint_id}` | `webhooks:write` | live | — |
| Webhook 投递 | `GET /v1/webhook-endpoints/{endpoint_id}/deliveries` | `webhooks:read` | live | — |
| Webhook 重放 | `POST /v1/webhook-deliveries/{delivery_id}/replay` | `webhooks:write` | live | 不重验签 |
| 订阅列表 | `GET /v1/event-subscriptions` | `events:read` | live | — |
| 订阅创建 | `POST /v1/event-subscriptions` | `events:write` | live | — |
| 订阅详情 | `GET /v1/event-subscriptions/{subscription_id}` | `events:read` | live | — |
| 订阅更新 | `PATCH /v1/event-subscriptions/{subscription_id}` | `events:write` | live | — |
| 订阅删除 | `DELETE /v1/event-subscriptions/{subscription_id}` | `events:write` | live | — |
| 订阅测试 | `POST /v1/event-subscriptions/{subscription_id}/test` | `events:write` | live | — |
| 订阅重放 | `POST /v1/event-subscriptions/{subscription_id}/replay` | `events:write` | live | 仅 dead |
| 订阅投递 | `GET /v1/event-subscriptions/{subscription_id}/deliveries` | `events:read` | live | — |
| Channel 列表 | `GET /v1/channels` | `channels:read` | live | — |
| Channel 创建 | `POST /v1/channels` | `channels:write` | live | — |
| Channel 详情 | `GET /v1/channels/{channel_id}` | `channels:read` | live | — |
| Channel 删除 | `DELETE /v1/channels/{channel_id}` | `channels:write` | live | 先解绑 |
| Channel 启动 | `POST /v1/channels/{channel_id}/start` | `channels:write` | live | — |
| Channel 停止 | `POST /v1/channels/{channel_id}/stop` | `channels:write` | live | — |
| Channel 健康 | `GET /v1/channels/{channel_id}/health` | `channels:read` | contract | 实现状态待探测 |
| Binding 列表 | `GET /v1/channel-bindings` | `channels:read` | live | — |
| Binding 创建 | `POST /v1/channel-bindings` | `channels:write` | live | 重复目标替换旧绑定；仅并发竞态 409 |
| Channel 入站 | `POST /v1/channel-bindings/{binding_id}/inbound` | `channels:write` | live | 202；按 `platform_message_id` 去重；单向 422 |
| Channel 出站 | `POST /v1/channel-bindings/{binding_id}/outbound` | `channels:write` | live | 202 入队；5 类有序有界；单向 422 |
| Binding 删除 | `DELETE /v1/channel-bindings/{binding_id}` | `channels:write` | contract | 实现状态待探测 |
| Sender 列表 | `GET /v1/senders` | `senders:read` | live | — |
| Sender 创建 | `POST /v1/senders` | `senders:write` | live | — |
| Sender 详情 | `GET /v1/senders/{sender_id}` | `senders:read` | live | — |
| Sender 更新 | `PATCH /v1/senders/{sender_id}` | `senders:write` | live | — |
| Sender 删除 | `DELETE /v1/senders/{sender_id}` | `senders:write` | live | — |
| Sender 验证 | `POST /v1/senders/{sender_id}/verify` | `senders:write` | contract | 实现状态待探测 |
| 发消息 | `POST /v1/messages` | `messages:write` | live | — |
| 消息详情 | `GET /v1/messages/{message_id}` | `senders:read` | live | — |
| 消息重放 | `POST /v1/messages/{message_id}/replay` | `messages:write` | live | — |
| 抑制列表 | `GET /v1/suppressions` | `senders:read` | live | — |
| 抑制添加 | `POST /v1/suppressions` | `senders:write` | live | — |
| 抑制移除 | `DELETE /v1/suppressions/{address}` | `senders:write` | contract | 实现状态待探测 |
| 配置总览 | `GET /v1/config` | `config:read` | live | — |
| 配置状态 | `GET /v1/config/status` | `config:read` | live | 冲突 |
| 配置导出 | `GET /v1/config/export` | `config:read` | live | — |
| 配置校验 | `POST /v1/config/validate` | `config:write` | live | — |
| 配置应用 | `POST /v1/config/apply` | `config:write` | live | — |
| 配置回滚 | `POST /v1/config/rollback` | `config:write` | live | — |
| 配置冲突解决 | `POST /v1/config/resolve` | `config:write` | live | take_file/take_api |
| MCP token 列表 | `GET /v1/mcp-tokens` | `admin:*` | live | — |
| MCP token 创建 | `POST /v1/mcp-tokens` | `admin:*` | live | 一次显示 |
| MCP token 撤销 | `DELETE /v1/mcp-tokens/{id}` | `admin:*` | live | — |
| 事件分页 | `GET /v1/events` | `events:read` | live | 非 SSE |
| 事件流 | `GET /v1/events`（`Accept: text/event-stream`） | `events:read` | live | SSE |
| 会话事件流 | `GET /v1/sessions/{session_id}/events` | `events:read` | live | SSE 备用 |

## 5. 事件订阅（屏幕侧）

| 屏幕 | 订阅类型前缀 | 用途 |
| --- | --- | --- |
| W-01 | `session.*, approval.*, escalation.*, anomaly.*, config.*` | 数字/队列/健康 |
| W-02 | `session.*` | 列表状态 |
| W-03 | `turn.*, session.*, approval.*, escalation.*, anomaly.*, supervision.*` | 工作区 |
| W-04 | `approval.*` | 待办 |
| W-05 | `escalation.*` | 待办 |
| W-06 | `session.*` | 间接状态 |
| W-07 | `trigger.*` | next_run/失败 |
| W-08 | `webhook.*` | 投递 |
| W-09 | `channel.*` | 健康 |
| W-10 | `message.*, email.*` | 投递状态 |
| W-11 | `callback.*` | 投递/死信 |
| W-12 | 全部（可过滤） | 检查器 |
| W-13 | `config.*` | generation/冲突 |
| W-14 | — | 手动刷新 |
| W-15 | — | — |

## 5b. 生成式动作白名单（OpenUI → API）

| 动作 | 参数（zod） | 方法/路径 | scope | 备注 |
| --- | --- | --- | --- | --- |
| `approval_decide` | `{ approvalId, decision: "approve"\|"deny" }` | `POST /v1/approvals/{approval_id}/decide` | `approvals:write` | 缺 scope 抛 forbidden，不发请求 |
| `escalation_reply` | `{ escalationId, text }` | `POST /v1/escalations/{escalation_id}/reply` | `supervision:write` | 同上 |
| `session_suspend` | `{ sessionId }` | `POST /v1/sessions/{session_id}/suspend` | `sessions:write` | 同上 |
| `session_resume` | `{ sessionId }` | `POST /v1/sessions/{session_id}/resume` | `sessions:write` | 同上 |
| `open_session` / `open_inspector` / `copy_text` / `continue_conversation` | 本地动作 | — | — | 不产生服务端写 |
| `open_url` | `{ url }` | — | — | 仅 `http(s)`，`noopener,noreferrer` |
| park / complete / delete / cancel | — | — | — | **不提供生成式入口**，只走原生控件 + 确认 |

## 6. 已知不可用/降级

| 能力 | 缺口 | UI 行为 |
| --- | --- | --- |
| 流式输出/思考/工具/计划/用量 | G-01 | TURN9：显示生命周期 + 可用摘要 |
| transcript/历史/输出持久化 | G-02 | 仅显示已加载回合；不声称完整 |
| 浏览器 WS | G-03 | RT5 隐藏 |
| 快照完整字段 | G-04 | 组合查询 |
| 配置 catalog | G-05 | SESS7 隐藏 |
| 审批详情 | G-06 | 用列表项 |
| 升级详情/resolve/reopen | G-07 | 列表 + 回复；resolve 隐藏 |
| SSE 心跳 | G-08 | 客户端 stale 重连 |
| 请求/响应形状 | G-09 | 适配层 |
| OpenAPI 覆盖 | G-10 | 手写类型 + 测试 |
| 富内容 | G-11 | 文本 only |
| UI 写 surface | G-12 | 审计记为 api |
| CORS | G-13 | 同源反代 |
| debug 事件 | G-14 | 不依赖 |
| 目录外挂起事件 | G-15 | 忽略未知事件 + 资源校验 |
| 大写事件信封 | G-16 | 双形状归一（已实现） |
| events 无 JSON 历史 | G-17 | SSE 有界缓冲 |
| 创建忽略 name | G-18 | 创建后 PATCH |
