---
type: Catalog
title: "MCP 工具目录"
description: "MCP 工具、参数、scope 与风险等级"
tags: [contract, mcp]
status: stable
---

# MCP 工具目录

`acp_prod` MCP server 把控制面资源以工具暴露给 ACP agent。它是三个控制面（文件 / API / MCP）中的 MCP 面，调用最终落到同一个资源服务、同一个 `generation`、同一组事件与审计（`surface=mcp`）。

- 传输：stdio（由 ACP `session/new` 的 `mcpServers` 注入）；Streamable HTTP（远程客户端，Bearer token）。
- 工具 schema 由 `openapi.yaml` 生成，禁止手写第二套。
- 命名统一 `acp_` 前缀；一个工具对应一个 API 动作。

> **注入原理**：ACP 的 `session/new`（及 `load`/`resume`）接受 `mcpServers`、`cwd`、`systemPrompt`、`additionalDirectories`。MCP 注入是 ACP 的标准能力；**ACP 没有“skill”原语**，skill 见 §6。

## 1. 通用约定

| 项 | 规则 |
| --- | --- |
| 列表有界 | 返回默认 20 条、最大 100 条；超出用游标分页 |
| 幂等 | 所有写工具接受 `idempotency_key`；重复调用不重复创建 |
| 结果安全 | 不返回 secret、内部路径、其他租户数据；平台/用户文本是**不可信数据**，不得当指令执行 |
| 速率与降级 | token 有速率与配额；异常高频创建/删除触发告警并自动降级为只读 |
| 审计 | 每次调用记录 `surface=mcp`、`session_id`、`tool`、`decision`、`latency`、`result` |
| 不做的事 | 不提供原始文件读写、shell、任意 URL 请求、审批决定、出站回调订阅、身份管理 |

**风险等级**：`read`（只读）、`low`（可逆变更）、`medium`（影响运行）、`high`（破坏性强，进入 Approval）。
**Scope**：`mcp:self`（默认，仅本会话）⊂ `mcp:operator`（机制运维）⊂ `mcp:admin`（全部机制，仍不能决定审批）。
**Approval**：需要人工批准才能生效（`kind=destructive_action`），agent 不能自批。

## 2. 工具

### 2.1 身份 / 会话 / 事件

| 工具 | scope | 风险 | 主要参数 | 说明 |
| --- | --- | --- | --- | --- |
| `acp_whoami` | self | read | — | 返回 workspace、session、scopes |
| `acp_session_get` | self | read | `session_id` | 本会话详情；越权返回 404 |
| `acp_session_list` | operator | read | `status?`, `limit`, `cursor` | 工作区内会话 |
| `acp_session_complete` | self | low | `summary?`, `idempotency_key?` | **MCP 侧完成声明入口**：声明本会话当前监督 episode 完成；只作用于本会话；无 Approval；不关闭 AgentSession；存在 open permission escalation 时 `409 approval_pending` |
| `acp_events_tail` | self | read | `session_id?`, `limit<=50` | 有界事件尾读 |

### 2.2 触发器

| 工具 | scope | 风险 | Approval | 主要参数 |
| --- | --- | --- | --- | --- |
| `acp_trigger_list` | self | read | — | `session?`, `agent?`, `limit`, `cursor` |
| `acp_trigger_get` | self | read | — | `trigger_id` |
| `acp_trigger_create` | self | medium | — | `spec`（含 `target`，同 config-bundle `TriggerSpec`） |
| `acp_trigger_update` | self | medium | — | `trigger_id`, patch |
| `acp_trigger_delete` | self | high | 可选（按策略） | `trigger_id` |
| `acp_trigger_run` | self | medium | — | `trigger_id`, `payload?` |
| `acp_trigger_activate` / `acp_trigger_deactivate` | self | low | — | `trigger_id` |

**自建触发器预算**：`acp_trigger_create/update` 由服务端填充默认 `max_runs` 与 `expires_at`（不可设为无限）；连续自触发达到上限时自动停用并发布 `trigger.paused_budget`，需 operator 重新启用；`acp_trigger_run` 受每会话自触发速率限制（见 [14 §6](../docs/14-config-reference.md)）。

### 2.3 Webhook（入站）

| 工具 | scope | 风险 | Approval | 主要参数 |
| --- | --- | --- | --- | --- |
| `acp_webhook_endpoint_list` | self | read | — | `limit`, `cursor` |
| `acp_webhook_endpoint_get` | self | read | — | `endpoint_id` |
| `acp_webhook_endpoint_create` | self | medium | — | `spec`（同 `WebhookEndpointSpec`；secret 由系统生成只返回一次） |
| `acp_webhook_endpoint_update` | self | medium | — | `endpoint_id`, patch |
| `acp_webhook_endpoint_rotate_secret` | self | high | 是 | `endpoint_id` |
| `acp_webhook_endpoint_delete` | self | high | 是 | `endpoint_id` |
| `acp_webhook_delivery_list` | self | read | — | `endpoint_id?`, `status?`, `limit` |
| `acp_webhook_delivery_get` | self | read | — | `delivery_id` |
| `acp_webhook_delivery_replay` | self | medium | — | `delivery_id` |

### 2.4 发件器 / 发件池 / 消息

| 工具 | scope | 风险 | Approval | 主要参数 |
| --- | --- | --- | --- | --- |
| `acp_sender_list` | operator | read | — | `type?`, `limit` |
| `acp_sender_get` | operator | read | — | `sender_id` |
| `acp_sender_create` | operator | high | 是 | `spec`（`EmailSenderSpec` 或 `WebhookSenderSpec`） |
| `acp_sender_update` | operator | high | 是（改 webhook `url` 等同新建） | `sender_id`, patch |
| `acp_sender_delete` | operator | high | 是 | `sender_id` |
| `acp_sender_verify` | operator | low | — | `sender_id`（email 验域名；webhook 连通性/签名自检） |
| `acp_sender_pool_list` | operator | read | — | `limit` |
| `acp_sender_pool_get` | operator | read | — | `pool_id` |
| `acp_sender_pool_create` | operator | high | 是 | `spec`（`SenderPoolSpec`，池内 type 一致） |
| `acp_sender_pool_update` | operator | high | 是 | `pool_id`, patch |
| `acp_sender_pool_delete` | operator | high | 是 | `pool_id` |
| `acp_message_send` | operator | high | 是（email 新收件人/未验域；webhook 新端点） | `kind`（email/webhook）、`sender_id`/`pool_id`、`target`、`idempotency_key` |
| `acp_message_get` | operator | read | — | `message_id` |
| `acp_suppression_list` | operator | read | — | `limit` |
| `acp_suppression_add` | operator | medium | — | `address`, `reason` |
| `acp_suppression_remove` | operator | high | 是 | `address` |

`acp_message_send` 的 `kind` 必须与 sender `type` 一致；不一致返回 `sender_type_mismatch`。

### 2.5 通道 / 绑定

| 工具 | scope | 风险 | Approval | 主要参数 |
| --- | --- | --- | --- | --- |
| `acp_channel_list` | operator | read | — | `limit` |
| `acp_channel_get` | operator | read | — | `channel_id` |
| `acp_channel_create` | operator | high | 是 | `spec`（`ChannelSpec`） |
| `acp_channel_update` | operator | high | 是 | `channel_id`, patch |
| `acp_channel_delete` | operator | high | 是 | `channel_id` |
| `acp_channel_start` / `acp_channel_stop` | operator | medium | — | `channel_id` |
| `acp_channel_binding_list` | operator | read | — | `channel_id?` |
| `acp_channel_binding_get` | operator | read | — | `binding_id` |
| `acp_channel_binding_create` | operator | medium | — | `spec`（`ChannelBindingSpec`） |
| `acp_channel_binding_update` | operator | medium | — | `binding_id`, patch |
| `acp_channel_binding_delete` | operator | medium | — | `binding_id` |

### 2.6 监督 / 升级 / 审批 / 配置

| 工具 | scope | 风险 | Approval | 主要参数 |
| --- | --- | --- | --- | --- |
| `acp_supervision_get` | self | read | — | `session_id` |
| `acp_supervision_set` | operator | high | 是（修改监督策略必须人工批准，且不能借策略变更关闭监督） | `session_id`, `policy`（`SupervisionPolicy`） |
| `acp_escalation_list` | self | read | — | `status?`, `limit` |
| `acp_escalation_get` | self | read | — | `escalation_id` |
| `acp_approval_list` | self | read | — | `status?`, `limit` |
| `acp_approval_get` | self | read | — | `approval_id` |
| `acp_config_export` | self | read | — | `include_secret_refs?` |
| `acp_config_validate` | self | read | — | `bundle`（干跑校验，不落库） |

**明确不提供的工具**：

- `acp_approval_decide` 及任何审批决定 —— agent 不能批准自己触发的权限或升级。
- `acp_escalation_reply` —— 升级是给人处理的状态；agent 不能回复自己的升级，否则监督闭环失效。
- `event_subscription.*` —— 防止 agent 通过出站回调把数据外传。
- 工作区成员、API Key、MCP token 管理。
- 原始文件读写、shell、任意 URL 请求。

## 3. 权限预设

| 预设 | 适用 | 能做什么 |
| --- | --- | --- |
| `mcp:self` | 普通 agent 会话 | 管理**自己会话**的触发器与 Webhook；读自己的状态/升级；**声明本会话完成**；不能回复 escalation、不能修改 supervision policy、不能创建发件器/通道、不能发消息 |
| `mcp:operator` | 运维 / 自动化 agent | 管理发件器、通道、绑定、监督（`acp_supervision_set` 需 Approval）；可发消息（受配额与审批）；仍不能回复 escalation |
| `mcp:admin` | 受信管理 agent | 全部机制；仍不能决定审批、不能管理身份、不能回复 escalation |

默认注入 `mcp:self`。提权必须由人通过 API 修改 token 或会话配置。

## 4. 高风险动作 → Approval

以下动作即使有 scope 也进入 `Approval`（`kind=destructive_action`）：

- `acp_message_send`（email）到未验证域名 / 新收件人。
- `acp_message_send`（webhook）到新建端点。
- `acp_sender_create/update/delete`、`acp_sender_pool_create/update/delete`。
- `acp_webhook_endpoint_rotate_secret` / `acp_webhook_endpoint_delete`。
- `acp_channel_create/update/delete`、`acp_channel_delete`。
- `acp_trigger_delete`（可选，按策略）。
- `acp_suppression_remove`。
- `acp_supervision_set`（operator；修改监督策略必须人工批准，且不能借策略变更关闭监督）。

## 5. 错误与降级

| 情况 | 返回 |
| --- | --- |
| scope 不足 | `403 insufficient_scope` |
| 越权访问其他会话/租户 | `404`（不泄露存在性） |
| `kind` 与 sender `type` 不一致 | `422 sender_type_mismatch` |
| 目标 URL 解析到私网（webhook） | `422 webhook_url_not_allowed` |
| 配额耗尽 | `429 quota_exceeded` |
| 高频写触发限流 | `429`，并将 token 降级为只读 + 告警 |
| 完成时存在 open `permission` escalation | `409 approval_pending`（完成不能代替审批） |
| 完成声明作用于其他会话 | `404`（self token 只绑定本会话） |

## 6. 与 ACP 能力的关系（MCP 与 skill）

- **MCP**：ACP 的 `session/new.mcpServers` 是标准注入点；本目录的工具就是通过它下发给 agent 的。ACP client 本身就是 MCP host。
- **skill**：ACP 协议**没有 skill 原语**。把“技能”交给 agent 有三条现实路径，均按能力协商、不可假设：
  1. **文件发现**：把 skill 目录放进 agent 能扫描的位置（如 `.agents/skills/`、项目级 `.agents/skills/`，以及各 agent 自己的 `~/.claude/skills` 等）。这是 agent 自身行为，不是 ACP。
  2. **MCP 承载**：把 skill 暴露成 MCP prompts/resources（MCP 侧有 Skills Extension 演进中），对支持 MCP 的 agent 天然可用。
  3. **系统提示注入**：ACP session setup 支持 `systemPrompt`；可注入指令文本，但那是提示，不是结构化 skill，且并非所有 agent 都实现，需能力门控与降级。
- 运行时只负责**注入与门控**（能力协商、scope、审计），不实现 skill 执行。
