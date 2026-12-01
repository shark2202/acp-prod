---
type: Design
title: "详设 · ConfigProvider / Reconciler"
description: "file/db provider、监听防抖、解析校验、diff/CAS、单事务提交、回写与 rollback"
tags: [design, config, reconciler]
status: stable
---

# 详设 · ConfigProvider / Reconciler

> 实现对接口见 [port-contracts.md §3.10–§3.11](../architecture/port-contracts.md)。行为依据 [02 §5](../docs/02-architecture.md)、[09](../docs/09-config-and-mcp.md)、[14](../docs/14-config-reference.md)。表见 [data-schema.md](../architecture/data-schema.md) 的 `config_resource`/`config_snapshot`。

## 1. 职责与边界

**负责**：声明式配置的权威源抽象（`file` v1 默认 / `db` 预留）；文件监听 500ms 防抖、忽略 `.acp-prod/` 与回写回声；解析 → schema/语义/跨文件引用校验 → 规范化 → diff → generation CAS → 单事务提交 → 回写/`applied.json`；冲突 409 与 `resolve`；启动对账；`rollback`（新 generation）。

**不负责**：介质 I/O/监听/哈希（归 Provider）；资源事务（归 ResourceStore.Tx）；事件持久化（归 EventLog）；secret 解析（归 SecretResolver，Core 只存 ref）。

**职责边界（违反即缺陷，[02 §5.2.6](../docs/02-architecture.md)）**：Provider **永不**解析引用/secret/发事件/写 EventLog；Core **永不** `import "os"`/`fsnotify`/直接 SQL，永不因 `authority` 分支（启动解析为 `Provider+Capabilities` 后只问能力）。

## 2. 接口契约

[port-contracts.md §3.10–§3.11](../architecture/port-contracts.md)：

```go
type ConfigProvider interface {
    Name() string
    Capabilities() ConfigCapabilities
    Load(ctx context.Context) (Snapshot, error)
    Watch(ctx context.Context) (<-chan Change, error)
    Publish(ctx context.Context, snap Snapshot) error
    Export(ctx context.Context, opts ExportOptions) (Bundle, error)
}
type ConfigCapabilities struct{ Watch, Writeback, CAS, Namespaces bool }

type SchemaRegistry interface {
    Validate(ctx context.Context, kind string, raw []byte) (Document, error)
    ResolveRefs(ctx context.Context, doc Document) error
}
```

## 3. 数据结构

- `Snapshot{Provider, Generation, Hash, Files []RawFile, Locators}`；`Change{Reason("fs"|"notify"|"poll"|"apply"), Locators, Hash}`。
- 资源行 `config_resource(workspace_id, environment_id, kind, key, spec, generation, source, managed_by, file_path, file_hash, updated_at)`；快照 `config_snapshot(…, generation, hash, actor, surface, applied_at)`。
- `applied.json`：`key → {file_hash, generation, applied_at}`（file provider）。`file_hash` = 内容哈希，用于幂等/回声识别。

## 4. 关键流程

**提交管线**（[02 §5.2.2](../docs/02-architecture.md)）：

```
on Change / API / MCP / startup:
  snap := Provider.Load()                         // 候选快照（原样）
  for each file: SchemaRegistry.Validate(kind, raw) // schema 校验，失败 → ErrRejected{Pointers} → .acp-prod/rejected/
  SchemaRegistry.ResolveRefs(候选终态)             // 跨文件引用（key→key），顺序无关；dangling → 整份拒绝
  diff(vs 当前资源): 计算受影响 key 与 expected_generation
  if 幂等(内容未变) → skip（不产生新 generation、不重复事件）
  if generation/file_hash 冲突 → ErrConflict → 409 config_conflict + .acp-prod/conflicts/（保留落败版本）
  Tx(单事务): 更新资源行 + generation++ + 事件(config.applied) + outbox + 审计(surface,source)
  if Capabilities.Writeback: Provider.Publish(已提交快照)；原子写 tmp→fsync→rename；失败 → writeback_pending 重试
  if Capabilities.Watch: 发布进程内 config.changed{keys,generation}（缓存失效信号，不入事件日志）
```

**启动对账**：Provider 重算快照 hash 与已提交 generation 对账；file 额外对 `applied.json`；离线期间变更在开始服务前 apply；冲突则用最后已提交 generation 服务并暴露 `config_conflict`（失败安全，不 fail-open）。

**resolve/rollback**：`POST /v1/config/resolve {key, strategy: take_file|take_api}` 收敛冲突；`rollback` 生成**新 generation**（不是时间倒流），审计可追溯。

## 5. 状态机

配置代次（`generation`）单调递增：`G → G+1`（apply）/`G+1 → G+2`（rollback 也算前向）。每资源 `applied → applied`（无陈旧回退）。失败安全态：`healthy → writeback_pending → healthy`（重试修复）；`healthy → config_conflict`（保留落败版本，服务继续用已提交代次）。

## 6. 并发与事务

- **单一写者/环境**：每个 `(workspace, environment)` 一个 provider 实例；file 用 `.acp-prod/.lock`，db 用事务/行锁，串行化文件与 API 并发入口（[02 §5.2.1](../docs/02-architecture.md)）。
- **原子**：单事务 bundle 全有或全无，读者看不到半套；WAL 下读提交前或提交后。
- **防抖**：fsnotify 500ms 合并；`hot_reload.enabled=false` 时不 Watch，仅显式 apply。
- 依赖方向可 CI 校验：`internal/config/reconciler` 不依赖 `os`/`fsnotify`/`database/sql`（[layering §2](../architecture/layering-and-modules.md)）。

## 7. 错误处理

| 场景 | code | HTTP | 依据 |
| --- | --- | --- | --- |
| 文件与 API/DB 并发冲突 | `config_conflict` | 409 | error-catalog §10 |
| schema/引用/语义失败 | `config_invalid`（带 JSON Pointer） | 422 | §10 |
| 全有或全无失败 | `config_apply_failed` | 422 | §10 |
| 无上一代可回滚 | `config_rollback_unavailable` | 409 | §10 |
| 引用 secret 无法解析 | `secret_unresolved` | 422 | §10 |
| provider 不支持能力 | `ErrUnsupported` | 501 | [02 §5.2.6](../docs/02-architecture.md) |

## 8. 验收判据

- **C1**（FR-CFG1）：file/API/MCP 三面同权写同一资源服务，无隐藏特权通道。
- **C2**（FR-CFG2）：引用缺失 → 整份 apply 失败并返回 JSON Pointer（如 `/items/0/spec/session`），不落任何部分变更。
- **C3**（FR-CFG3/CFG4）：`file` provider v1 可用；`db` 预留不验收；`authority` 仅选预设；文件 500ms 防抖；`file_hash` 相同则跳过。
- **C4**（FR-CFG5/CFG6）：全有或全无；读者看不到半套；热更新在安全点生效，不撕裂运行中回合/已 reserve 消息/已开升级。
- **C5**（FR-CFG7）：并发冲突 409 `config_conflict`，保留落败版本，`take_file|take_api` 收敛，不静默覆盖。
- **C6**（FR-CFG8/CFG9）：文件删除默认 `orphan`+`file_missing`；启动对账；回写失败 `writeback_pending` 重试；可 rollback（新 generation）。
- **C7**（FR-CFG10/CFG12）：发 `config.applied/rejected/conflict`；`GET /v1/config/status` 暴露 provider/capabilities/generation/冲突/file_missing/writeback_pending；`hot_reload` 参数与 schema 一致。
- **C8**（FR-ENV4）：跨环境提升只经 `config/export`+`apply`（dry-run+diff），每次留审计（操作者/源/目标/diff 摘要），运行态不提升。
- **C9**：`db migrate --to db` 经 `file.Export → apply`；不双写；回滚经 `db.Export → apply` 回文件。
