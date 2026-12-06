---
type: Catalog
title: "错误目录"
description: "错误码与 RFC 9457 映射"
tags: [contract, errors]
status: stable
---

# 错误目录

所有错误使用 `application/problem+json`（RFC 9457）：

```json
{
  "type": "https://acp.prod/errors/queue_full",
  "title": "Session queue is full",
  "status": 429,
  "detail": "Session sess_01J... has 32 queued turns (max 32).",
  "code": "queue_full",
  "request_id": "req_01J...",
  "retry_after": 15,
  "errors": []
}
```

客户端按 `code` 分支，不解析 `detail`。`detail` 面向人，可能变化。

## 1. 通用

| code | HTTP | 可重试 | 含义 |
| --- | --- | --- | --- |
| `invalid_request` | 400 | 否 | 请求格式错误（非 JSON、缺字段） |
| `validation_failed` | 422 | 否 | 字段校验失败；`errors[]` 给出字段 |
| `invalid_filter` | 400 | 否 | 未知过滤参数 |
| `unauthorized` | 401 | 否 | 缺少/无效凭据 |
| `insufficient_scope` | 403 | 否 | key 缺少 scope |
| `forbidden` | 403 | 否 | 有 scope 但策略不允许 |
| `not_found` | 404 | 否 | 资源不存在或不属于该 workspace |
| `conflict` | 409 | 否 | 状态冲突（如会话忙） |
| `idempotency_conflict` | 409 | 否 | 同 key 不同请求体 |
| `precondition_failed` | 412 | 否 | `If-Match` 不匹配 |
| `rate_limited` | 429 | 是 | 触发限流；看 `Retry-After` |
| `quota_exceeded` | 429 | 否 | 工作区配额耗尽 |
| `internal_error` | 500 | 是 | 未预期错误；带 `request_id` |
| `service_unavailable` | 503 | 是 | 依赖不可用（数据库/agent 节点） |
| `deadline_exceeded` | 504 | 是 | 上游超时 |

## 2. 会话与回合

| code | HTTP | 可重试 | 含义 |
| --- | --- | --- | --- |
| `session_not_found` | 404 | 否 | 会话不存在 |
| `session_closed` | 409 | 否 | 会话已关闭 |
| `session_busy` | 409 | 是 | 会话正在切换/恢复 |
| `session_not_resumable` | 409 | 否 | agent 不支持 resume/load，无法恢复 |
| `session_forked` | 409 | 否 | 会话已被 fork；响应带 `new_session_id` |
| `queue_full` | 429 | 是 | 会话队列已满 |
| `turn_not_found` | 404 | 否 | 回合不存在 |
| `turn_not_cancellable` | 409 | 否 | 回合已结束，无法取消 |
| `turn_timeout` | 504 | 是 | 回合超过 `turn_timeout` |
| `permission_denied` | 403 | 否 | 权限策略拒绝 |
| `approval_expired` | 410 | 否 | 审批已过期 |
| `approval_not_pending` | 409 | 否 | 审批已处理 |

## 3. Agent

| code | HTTP | 可重试 | 含义 |
| --- | --- | --- | --- |
| `agent_not_found` | 404 | 否 | 注册项不存在 |
| `agent_unavailable` | 503 | 是 | 可执行文件缺失/无法启动 |
| `agent_protocol_mismatch` | 502 | 否 | ACP 版本不兼容 |
| `agent_handshake_failed` | 502 | 是 | initialize 失败（含能力协商/认证不满足） |
| `agent_capability_missing` | 422 | 否 | agent 不支持所需能力（resume/mcp；`fs`/`terminal` 客户端方法已禁用，不计入） |
| `agent_crashed` | 502 | 是 | 进程异常退出 |
| `agent_overloaded` | 503 | 是 | 节点达到 `max_resident_sessions` |

## 4. 触发器

| code | HTTP | 可重试 | 含义 |
| --- | --- | --- | --- |
| `trigger_not_found` | 404 | 否 | 触发器不存在 |
| `invalid_schedule` | 422 | 否 | cron/interval 非法 |
| `invalid_prompt_template` | 422 | 否 | 模板变量非法 |
| `trigger_limit_reached` | 409 | 否 | 达到 `max_runs`/`expires_at` |
| `trigger_disabled` | 409 | 否 | 已停用，需先激活 |
| `webhook_filter_invalid` | 422 | 否 | 过滤条件非法（JSONPath 等） |

## 5. Webhook

| code | HTTP | 可重试 | 含义 |
| --- | --- | --- | --- |
| `endpoint_not_found` | 404 | 否 | endpoint key 不存在/停用 |
| `signature_missing` | 401 | 否 | 缺少签名/时间戳头 |
| `signature_invalid` | 401 | 否 | HMAC 不匹配 |
| `signature_expired` | 401 | 否 | 时间戳超出窗口 |
| `body_too_large` | 413 | 否 | 超过 `max_body_bytes` |
| `payload_schema_invalid` | 422 | 否 | 配置了 JSON Schema 且不匹配 |
| `delivery_not_found` | 404 | 否 | 投递记录不存在 |
| `delivery_not_replayable` | 409 | 否 | 状态不允许重放 |
| `endpoint_disabled` | 404 | 否 | 显式停用（与不存在同码，防枚举） |

## 6. Sender / 消息

| code | HTTP | 可重试 | 含义 |
| --- | --- | --- | --- |
| `sender_not_found` | 404 | 否 | 发件器/端点不存在 |
| `sender_type_mismatch` | 422 | 否 | `message.kind` 与 `sender.type` 不一致 |
| `sender_unverified` | 422 | 否 | email 域名/地址未验证 |
| `sender_disabled` | 409 | 否 | 发件器停用 |
| `no_sender_available` | 503 | 是 | 池内无可投递端点 |
| `quota_exceeded` | 429 | 否 | 发件器/工作区配额耗尽 |
| `recipient_suppressed` | 409 | 否 | email 命中抑制名单 |
| `duplicate_message` | 409 | 否 | 幂等键重复且原消息已失败/取消 |
| `email_delivery_failed` | 502 | 视错误 | email provider 拒绝/网络错误 |
| `webhook_url_not_allowed` | 422 | 否 | 出站 URL 解析到私网/未允许域 |
| `webhook_delivery_failed` | 502 | 视错误 | 目标超时/5xx/429（重试耗尽） |
| `attachment_too_large` | 413 | 否 | 附件超限 |

## 7. 通道

| code | HTTP | 可重试 | 含义 |
| --- | --- | --- | --- |
| `channel_not_found` | 404 | 否 | 通道不存在 |
| `channel_unavailable` | 503 | 是 | 插件未运行/启动失败 |
| `channel_start_failed` | 502 | 是 | 握手/启动失败 |
| `channel_direction_unsupported` | 422 | 否 | 单向通道被用于双向操作 |
| `binding_not_found` | 404 | 否 | 绑定不存在 |
| `binding_conflict` | 409 | 否 | 并发创建竞态；正常重复绑定替换旧行，不返回此码 |
| `sender_not_allowed` | 403 | 否 | 入站发送者不在 allowlist |
| `platform_message_duplicate` | 409 | 否 | 平台消息已处理（内部可见） |

## 8. 监督与审批

| code | HTTP | 可重试 | 含义 |
| --- | --- | --- | --- |
| `escalation_not_found` | 404 | 否 | 升级不存在 |
| `escalation_closed` | 409 | 否 | 升级已解决/取消 |
| `escalation_reply_failed` | 409 | 是 | 回复无法唤醒（resume 失败等） |
| `supervision_disabled` | 409 | 否 | 未启用监督 |
| `approval_pending` | 409 | 否 | 完成声明被 open `permission` escalation 阻挡；完成不能代替审批 |
| `classifier_unavailable` | 503 | 是 | 分类器不可用（不自动动作） |
| `approval_not_found` | 404 | 否 | 审批不存在 |

## 9. 回调

| code | HTTP | 可重试 | 含义 |
| --- | --- | --- | --- |
| `subscription_not_found` | 404 | 否 | 订阅不存在 |
| `callback_url_invalid` | 422 | 否 | 非 HTTPS/格式非法 |
| `callback_url_blocked` | 422 | 否 | 命中 SSRF 防护（私有网段） |
| `callback_delivery_failed` | 502 | 是 | 目标返回非 2xx/超时 |
| `callback_dead_letter` | 409 | 否 | 已进入死信 |

## 10. 配置面

| code | HTTP | 可重试 | 含义 |
| --- | --- | --- | --- |
| `config_conflict` | 409 | 否 | 文件与 API/DB 并发修改同一资源；需 `config/resolve` |
| `config_invalid` | 422 | 否 | Schema / 引用 / 语义校验失败（带 JSON Pointer） |
| `config_apply_failed` | 422 | 否 | 全有或全无失败，未部分应用 |
| `config_rollback_unavailable` | 409 | 否 | 无可回滚的上一代 generation |
| `secret_unresolved` | 422 | 否 | `secret_ref` / `credential_ref` 无法解析（缺失 / 越权 / 解密失败）；只报引用名，绝不回落明文（见 [14 §11.4](../docs/14-config-reference.md)） |

## 11. 错误响应约定

1. 4xx 不泄漏内部细节：不返回 SQL、路径、堆栈、环境变量。
2. 5xx 必须带 `request_id`，并在日志中可用它反查完整链路。
3. `retry_after` 只在可重试错误上出现；单位秒。
4. 批量请求（若未来支持）逐项返回 `errors[]`，不因一项失败回滚全部。
5. 错误统一返回 `Problem`；核心错误码在 OpenAPI 的 `components.responses` 中有引用，其余复用同一 `Problem` 结构；客户端 SDK 的枚举从本目录生成。
6. 新增错误码必须先更新本目录；CI 校验代码中出现的 `code` 都在目录内。
