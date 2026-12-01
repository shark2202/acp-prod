---
type: Design
title: "详设 · Plugin Host"
description: "通道/通知模块三形态宿主：注册、协商、生命周期、隔离、版本与安全点热更新、管理员专属安装"
tags: [design, runtime, plugin]
status: stable
---

# 详设 · Plugin Host

> 接口见 [port-contracts.md §3.20](../architecture/port-contracts.md)。行为依据 [05 §4.9](../docs/05-mechanisms.md)。表见 [data-schema.md](../architecture/data-schema.md) 的 `plugin`。

## 1. 职责与边界

**负责**：承载 Channel / Notifier 等可插拔模块的三种集成形态（`builtin` 随二进制、`source` 构建期链接、`process` 独立进程）；注册、协议/能力协商、生命周期（安装/启动/停止/升级）、隔离、版本与安全点热更新。

**不负责**：具体通道逻辑（归 [channel-host](channel-host.md)）、通知扇出（归 [notifier](notifier.md)）；模块只由管理员安装/注册，**agent/MCP 不能安装或改 argv**。

## 2. 接口契约

[port-contracts.md §3.20](../architecture/port-contracts.md)：

```go
type PluginHost interface {
    Install(ctx context.Context, spec PluginSpec) (PluginID, error)
    Start(ctx context.Context, id PluginID) error
    Stop(ctx context.Context, id PluginID, reason string) error
    Upgrade(ctx context.Context, id PluginID, spec PluginSpec) error
    Health(ctx context.Context, id PluginID) (ModuleHealth, error)
}
```

## 3. 数据结构

`plugin`：`name`(唯一)、`form`、`version`、`manifest`(JSON，含能力/协议/入口 argv/环境白名单)、`enabled`、`status`、`checksum`。`PluginSpec` 来自管理员提交的 manifest；argv/env allow 不可由 agent 覆盖。

## 4. 关键流程

```
Install(spec):
  校验 manifest schema + min_runtime_version + checksum → 不符 422
  form=process: 记录 argv/env-allow；不执行
Start(id):
  builtin/source: 直接调用模块逻辑接口（无握手）
  process: spawn(argv, env){env_allow 过滤；缺省仅最小基础集（fail-closed），不继承服务端全环境} → Hello/welcome 协商 → running
Upgrade(id, spec):
  校验兼容 → 等待安全点（无在飞回合）→ 新旧切换/进程重启 → 失败回滚旧版
Stop(id, reason): draining → 关闭订阅 → 停进程 → stopped
Health(id): 模块健康 + 进程存活
```

## 5. 状态机

`registered → starting → running → draining → stopped`；`starting/running → failed`（崩溃/协商失败）；`failed → starting`（重启/升级恢复）。

## 6. 并发与事务

- process 子进程独立进程组，崩溃隔离在该插件；supervisor 重启策略有上限，超限置 `failed` 并告警。
- 升级在安全点进行：无在飞回合、订阅暂存；失败回滚旧版本，不丢入站消息。
- `plugin` 表写入经 `ResourceStore.Tx`；启动/停止的运行时动作在事务外，结果回写状态。

## 7. 错误处理

| 场景 | code | HTTP | 依据 |
| --- | --- | --- | --- |
| manifest 非法 | `plugin_invalid` | 422 | [05 §4.9](../docs/05-mechanisms.md) |
| 版本不满足 min_runtime | `version_mismatch` | 422 | [05 §4.9](../docs/05-mechanisms.md) |
| 重名安装 | `plugin_name_conflict` | 409 | §1 |
| 协商失败/崩溃 | `plugin_crashed` → failed | — | §5 |
| 升级失败 | 回滚旧版 + `plugin_upgrade_failed` | — | §4 |

## 8. 验收判据

- **PL1**（FR-C8）：三形态可混合部署，单插件失败不扩散。
- **PL2**：manifest schema + `min_runtime_version` 校验；不满足拒绝安装。
- **PL3**：agent/MCP 不能安装、不能改 argv/env；仅管理员路径。
- **PL4**：升级在安全点进行，失败回滚旧版，不丢入站。
- **PL5**（FR-SEN12）：Notifier/Channel 选择模块时按注册能力协商。
