---
type: Design
title: "详设 · Channel Host"
description: "通道三形态（builtin/source/process）、模块方法集、入站去重注入、出站 5 类有序有界、失败域隔离"
tags: [design, runtime, channel]
status: stable
---

# 详设 · Channel Host

> 接口见 [port-contracts.md §3.16](../architecture/port-contracts.md)。行为依据 [02 §7](../docs/02-architecture.md)、[05 §4.9](../docs/05-mechanisms.md)。表见 [data-schema.md](../architecture/data-schema.md) 的 `channel`/`channel_binding`。

## 1. 职责与边界

**负责**：承载 `builtin`/`source`/`process` 三种通道形态；把入站消息统一成 `channel.inbound` → 解析 binding → 按平台 message id 去重 → 注入会话；把出站事件归一成 5 类（`message`/`question`/`error`/`files`/`idle`），每 binding 一个有序有界队列；隔离慢插件，使其不阻塞 agent；单向通道显式声明。

**不负责**：平台 SDK 链接（Host 不链接，模块自带）；通知策略（归 [notifier](notifier.md)）；模块安装/生命周期（归 [plugin-host](plugin-host.md)）。

## 2. 接口契约

[port-contracts.md §3.16](../architecture/port-contracts.md)：

```go
type ChannelModule interface {
    Manifest() ModuleManifest
    Hello(ctx context.Context) (ModuleCapabilities, error)
    Start(ctx context.Context, cfg BindingConfig) error
    Stop(ctx context.Context, reason string) error
    Send(ctx context.Context, out Outbound) (DeliveryReceipt, error)
    Subscribe(ctx context.Context, b BindingRef) (<-chan Inbound, error)
    Unsubscribe(ctx context.Context, b BindingRef) error
    Health(ctx context.Context) (ModuleHealth, error)
}

type ChannelHost interface {
    Register(ctx context.Context, m ChannelModule) error
    Start(ctx context.Context, channelID string) error
    Stop(ctx context.Context, channelID string, reason string) error
    Ingest(ctx context.Context, in Inbound) error
    Deliver(ctx context.Context, out Outbound) error
}
```

## 3. 数据结构

`channel`：`plugin_id`、`form`(builtin|source|process)、`platform`、`credential_ref`、`direction`(bidi|inbound|outbound)、`status`。`channel_binding`：`channel_id`、`target`(唯一 `(channel_id, target)`)、`session_id`、`enabled`。出站队列按 `(binding_id, kind)` 分，有界（如 256），溢出发 `channel.dropped` 并记 gap。

## 4. 关键流程

**入站**：

```
module.Subscribe(binding) → for in := range ch:
  Ingest(in):
    binding := resolve(target)                         // 无绑定 → channel.rejected
    if seen(binding_id, platform_message_id): skip     // 去重
    Inject 回合(source=channel, text) ; emit channel.inbound
```

**出站**（[02 §7](../docs/02-architecture.md)）：订阅事件流 → 归一为 5 类 → 按 `(binding_id, kind, seq)` 放有序有界队列 → `module.Send`；慢插件只让其队列积压/丢帧，不影响其他 binding 与 agent。

**单向通道**：`direction=outbound` 时 Host 拒绝把它登记为 Sentinel 的回复入口，只能作通知出口。

## 5. 状态机

channel 实例：`registered → starting → running → draining → stopped`；`running → failed`（process 崩溃只影响该 channel）。

binding：`active ↔ paused`；越权/失效 → `rejected`（不删行，留证据）。

## 6. 并发与事务

- 每 binding 单 goroutine 顺序消费，保证出站有序；跨 binding 并行。
- 队列有界，满时按策略 `drop_oldest`（默认）并记 `channel.dropped(gap_from,gap_to)`；绝不阻塞上游 agent。
- `process` 形态经 JSON-RPC（v1 stdio，v2 可选 WS）；崩溃只置 channel `failed`，不影响 Host 与其他 channel（失败域隔离）。
- binding 解析与注入以 `ResourceStore` 读为主，注入回合异步。

## 7. 错误处理

| 场景 | code | HTTP | 依据 |
| --- | --- | --- | --- |
| 通道不存在 | `channel_not_found` | 404 | §1 |
| binding 并发竞态 | `binding_conflict` | 409 | §6；正常重复绑定替换旧行，不返回此码 |
| 单向通道作回复入口 | `channel_one_way` | 422 | §1 |
| allowlist/绑定失败 | `channel_rejected` | 403 | §1 |
| 出站队列溢出 | 记录 `channel.dropped` | — | [02 §7](../docs/02-architecture.md) |
| process 崩溃 | `plugin_crashed` → channel failed | — | §1 |

## 8. 验收判据

- **C1**（FR-C1）：三形态实现同一逻辑接口；Host 不链接平台 SDK。
- **C2**（FR-C2）：入站统一 `channel.inbound`；`(binding_id, platform_message_id)` 去重。
- **C3**（FR-C3）：出站 5 类有序有界；溢出显式 `channel.dropped`，不阻塞 agent。
- **C4**（FR-C4）：`(channel_id, target)` 唯一绑定。
- **C5**（FR-C5）：单向通道显式标记，禁止作回复入口。
- **C6**（FR-C6）：至少 Telegram/Slack 各跑通一条 E2E。
- **C7**（FR-C7）：凭据经 env/临时文件注入，不落 argv/日志。
- **C8**（FR-C8）：三形态可混合部署，单插件失败不扩散（失败域隔离）。
