---
type: Design
title: "详设 · Webhook Ingress / Matcher"
description: "webhook 验签、去重、delivery 持久化、endpoint+method+JSONPath 匹配、扇出注入、replay"
tags: [design, ingress, webhook]
status: stable
---

# 详设 · Webhook Ingress / Matcher

> 接口见 [port-contracts.md §3.15](../architecture/port-contracts.md)。行为依据 [02 §6](../docs/02-architecture.md)、[05 §2](../docs/05-mechanisms.md)、[13](../docs/13-cfg-dfg.md)。表见 [data-schema.md](../architecture/data-schema.md) 的 `webhook_endpoint`/`webhook_delivery`。

## 1. 职责与边界

**负责**：接收 webhook 请求，按「限流 → body 上限 → 时间戳窗口 → HMAC → 去重 → 持久化 delivery → 匹配 trigger → 入队/注入 → 202」顺序处理；用 `endpoint_key` 定位端点（路径不含 workspace/session）；匹配 endpoint + method + JSONPath 条件；命中后把同一 delivery 扇出到多个 trigger；提供人工 replay。

**不负责**：agent 调用（ingress 绝不触发 agent，只注入回合）；trigger 自身的 next_run 调度（归 [scheduler](scheduler.md)）；secret 解析（归 [secret-resolver](secret-resolver.md)）。

## 2. 接口契约

[port-contracts.md §3.15](../architecture/port-contracts.md)：

```go
type WebhookMatcher interface {
    Match(ctx context.Context, env EnvScope, d WebhookDelivery) ([]TriggerRef, error) // endpoint+method+JSONPath
}
```

> ingress 只依赖本端口与 `SecretResolver`；匹配无副作用，副作用（delivery/事件/注入）由 ingress 在匹配后按序执行。

## 3. 数据结构

`webhook_endpoint`：`endpoint_key`(随机、唯一)、`secret_ref`、`method`、`body_limit`、`rate_limit`、`enabled`。`webhook_delivery`：`endpoint_id`、`dedup_key`(唯一 `(endpoint_id, dedup_key)`)、`method`、`headers_summary`、`body_object_ref`(大 body 入对象存储)、`status`、`received_at`、`attempts`。payload 上限默认 256 KiB，超限拒绝；原始 body 只存 `storage_ref`。

## 4. 关键流程

**ingress 顺序**（[02 §6](../docs/02-architecture.md)）：

```
recv(endpoint_key):
  rate_limit(endpoint_key) → 超限 429
  body := readCapped(body_limit) → 超限 413
  if abs(now - ts) > 5m → 401(timestamp_out_of_window)
  verify HMAC-SHA256(secret_ref, raw body, ts) → 失败 401(invalid_signature)
  dedup_key := endpoint_id + signature/nonce
  Tx:
    if delivery(dedup_key) exists: return 202 {delivery_id, status:"duplicate"}
    persist delivery(status=received); emit webhook.received
  triggers := WebhookMatcher.Match(env, delivery)
  if none: delivery.status=no_match; emit webhook.no_match
  else: delivery.status=matched; emit webhook.matched; enqueue/inject 回合 per trigger
  return 202 {delivery_id, status:"accepted"}
```

**匹配规则**（[05 §2](../docs/05-mechanisms.md)）：`endpoint` 精确 + `method` 集合 + JSONPath 条件（AND）；条件编译失败在创建时 422，不在 ingress 报错。扇出按 trigger 去重，同一 delivery 只对同一 trigger 注入一次。

**replay**：人工对既有 delivery 重放 → 不重验签，重建匹配并注入，发 `webhook.replay`；记录 `by`。

## 5. 状态机

`webhook_delivery.status`：

```
received ──验签/去重通过──▶ verified ──匹配到──▶ matched ──注入──▶ injected
verified ──无匹配──▶ no_match
received ──验签失败/超限/限流──▶ rejected
injected ──人工重放──▶ injected（新 attempt，emit webhook.replay）
```

`duplicate` 不是状态，是命中去重时的响应语义（返回原 `delivery_id`）。

## 6. 并发与事务

- ingress 无跨请求内存状态，可多副本横向扩容；一致性靠 `(endpoint_id, dedup_key)` 唯一键。
- 「persist delivery + emit webhook.received」与「更新 status + emit matched/no_match」各在 `ResourceStore.Tx` 单事务；注入回合异步（不等 agent），保证 p99<100ms。
- replay 与首次投递竞争由唯一键 + 行锁串行化；同 delivery 并发 replay 只生效一次。

## 7. 错误处理

| 场景 | code | HTTP | 依据 |
| --- | --- | --- | --- |
| endpoint_key 未知 | `webhook_endpoint_not_found` | 404 | §1 |
| 验签失败 | `invalid_signature` | 401 | §1 |
| 时间戳超窗 | `timestamp_out_of_window` | 401 | §1 |
| body 超限 | `payload_too_large` | 413 | §1 |
| 限流超限 | `rate_limited` | 429 | [04 §1.2](../docs/04-api-contract.md) |
| 过滤条件非法（创建/更新） | `webhook_filter_invalid` | 422 | §1 |

全部失败只影响该次投递，不阻塞其他 endpoint；delivery 落 `rejected` 并留证据。

## 8. 验收判据

- **W1**（FR-W1）：请求路径只含随机 `endpoint_key`，不含 workspace/session；创建返回唯一 key。
- **W2**（FR-W2）：HMAC-SHA256 校验，时间戳窗口 ±5min，越界拒绝；重放旧 body 被时间戳挡住。
- **W3**（FR-W3）：`(endpoint_id, dedup_key)` 唯一；重复投递返回同一 `delivery_id` 且 `status=duplicate`。
- **W4**（FR-W4）：ingress 顺序固定，提交后 p99 < 100ms；不在 ingress 调 agent。
- **W5**（FR-W5）：匹配 = endpoint + method + JSONPath（AND）；多 trigger 扇出去重。
- **W6**（FR-W6）：delivery 状态机含 received/verified/matched/no_match/injected/rejected，迁移受控。
- **W7**（FR-W7）：replay 不重验签，重建匹配并注入，发 `webhook.replay` 且记录操作人。
- **W8**（FR-W8）：secret 轮换期间双读窗口内新旧签名均可验；过期后仅新密钥。
