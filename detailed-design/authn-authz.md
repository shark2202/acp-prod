---
type: Design
title: "详设 · Authenticator / Authorizer / RateLimiter"
description: "Bearer/HMAC/OIDC/mTLS 认证、scope 矩阵、跨环境 404、分层限流、MCP 预设与 prod 守卫"
tags: [design, security, auth, ratelimit]
status: stable
---

# 详设 · Authenticator / Authorizer / RateLimiter

> 实现对接口见 [port-contracts.md §3.12](../architecture/port-contracts.md)。行为依据 [04 §1.2](../docs/04-api-contract.md)、[07 §4–§5](../docs/07-security-ops.md)、[09 §5.4](../docs/09-config-and-mcp.md)、[12 §6/§8](../docs/12-access-plane.md)。表见 [data-schema.md](../architecture/data-schema.md) 的 `api_key`/`mcp_token`。

## 1. 职责与边界

**负责**：面×凭据×scope×环境的认证与授权；Bearer（API Key/OIDC 短期 token）、HMAC（webhook）、mTLS（ACP 网关）；scope 校验；**跨环境/跨租户一律 404**（不泄露存在性）；分层限流（每 endpoint/API/MCP/WS 连接/会话）；MCP 预设 `self→operator→admin`；prod 更严默认。

**不负责**：业务资源语义（归 ResourceStore）；配置校验（归 config-reconciler）；webhook HMAC 的具体验签计算（由 ingress 调用本模块的 HMAC 验签器）。

**不变量**：越权 403（`insufficient_scope`/`forbidden`），跨环境/跨租户 404（`not_found`）；agent 不能自批审批、不能回复自己的升级（由 scope/工具集保证，[FR-MCP3](../docs/11-prd.md)）。

## 2. 接口契约

[port-contracts.md §3.12](../architecture/port-contracts.md)：

```go
type Authenticator interface {
    Authenticate(ctx context.Context, cred Credential) (Principal, error)
}
type Authorizer interface {
    Authorize(ctx context.Context, p Principal, action Action, ref ResourceRef) error
}
type RateLimiter interface {
    Allow(ctx context.Context, key RateKey) (Decision, error)
}
```

## 3. 数据结构

- `Principal{Kind(api_key|oidc|mcp_token|hmac|mtls), WorkspaceID, EnvironmentID, Scopes, SessionID}`。
- `Action{Verb("read"|"write"|"decide"|"reply"…), ResourceKind}`；`ResourceRef` 携带双作用域。
- `api_key`：`prefix`(展示前8位)、`hash`(Argon2id)、`scopes`、`expires_at`、`last_used_at`。`mcp_token`：`session_id`、`scope(self|operator|admin)`、`scopes`、`expires_at`、`revoked_at`。
- 限流桶：进程内令牌桶 + 固定窗口计数（单机），规模化换共享计数；key 维度 `endpoint`/`token`/`connection`/`session`。

## 4. 关键流程

**认证**：

```
Authenticate(cred):
  Bearer API Key → 取 prefix 定位 → Argon2id 校验 hash → 过期? → Principal(scopes)
  OIDC token   → 验签/过期 → 映射 workspace+environment+scopes
  mcp_token    → 解析 scoped token → Principal 绑定 session+scope 预设
  HMAC         → ingress 调 HMAC 验签器（常量时间）
  mTLS         → 证书 CN/SAN → Principal
  失败 → unauthorized(401)
```

**授权**（[09 §5.4](../docs/09-config-and-mcp.md) MCP 预设）：

```
Authorize(p, action, ref):
  ref.WorkspaceID/EnvironmentID 匹配? 否 → not_found(404)   // 跨环境/跨租户不泄露
  scope 检查：
    API: action 需对应 `resource:verb`（如 triggers:*、sessions:read）
    MCP self: 仅本会话 trigger/webhook/读自身状态/声明完成；
             不能 reply escalation / 改 supervision policy / 发消息 / 建发件器 → insufficient_scope(403)
             不存在的 acp_escalation_reply → -32601
    MCP operator: 发件器/通道/绑定/supervision(需 Approval)/发消息(配额+Approval)；仍不能 reply escalation
    MCP admin: 全部机制；仍不能 decide approval / 管理身份 / reply escalation
  策略拒绝 → forbidden(403)
```

**限流**（[07 §4–§5](../docs/07-security-ops.md)）：先限流再处理；超限 `429 rate_limited`（可重试，带 `retry_after`）；配额耗尽 `429 quota_exceeded`（不重试）。

## 5. 状态机

`Principal` 无业务状态机。API key / mcp_token 生命周期：`active → expired|revoked`（撤销立即失效；MCP token **不热更新** scope，收紧需重签发，[02 §5.2.3](../docs/02-architecture.md)）。限流桶窗口：`open → 累计 → 超额(429) → 窗口滚动重置`。

## 6. 并发与事务

- 认证/授权是只读判定；`last_used_at` 更新异步、采样写，不阻塞请求。
- 限流桶进程内并发安全（原子计数）；规模化换共享存储保持同语义。
- 跨环境判定在**同一查询**内完成（`WHERE workspace_id=? AND environment_id=?`），与 ResourceStore 双过滤一致，杜绝 TOCTOU。

## 7. 错误处理

| 场景 | code | HTTP | 依据 |
| --- | --- | --- | --- |
| 缺/无效凭据 | `unauthorized` | 401 | error-catalog §1 |
| key 缺 scope | `insufficient_scope` | 403 | §1 |
| 有 scope 但策略拒 | `forbidden` | 403 | §1 |
| 跨环境/跨租户 | `not_found` | 404 | §1 |
| 限流 | `rate_limited` | 429（可重试） | §1 |
| 配额耗尽 | `quota_exceeded` | 429（不重试） | §1 |

## 8. 验收判据

- **Z1**（FR-ACC6）：面×凭据×scope×环境矩阵全覆盖；越权 403、跨环境 404。
- **Z2**（FR-MCP3）：`mcp:self` 调 `acp_sender_create`/`acp_message_send`/`acp_supervision_set` → 403；`acp_escalation_reply` 不存在 → `-32601`；完成只作用于本会话。
- **Z3**（FR-MCP4/MCP5）：无 `approval.decide` 工具；`acp_supervision_set` 为 operator + Approval；不暴露审批决定/出站订阅/身份管理。
- **Z4**（FR-ENV1）：`(workspace_id, environment_id)` 双过滤；跨环境访问返回 404 且不泄露存在性。
- **Z5**（FR-ENV5）：prod `is_production` 更严默认（非交互 deny、更严配额/审批）、独立凭据、禁 dev seed。
- **Z6**（FR-OPS3）：分层限流（endpoint/API/MCP/connection/session）；超限 429 + `retry_after`；配额崩溃 fail closed。
- **Z7**（FR-A4）：调用 turns 的模型无自批路径；审批仅人/策略可 decide。
