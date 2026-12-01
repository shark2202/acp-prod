---
type: Design
title: "详设 · CLI 薄客户端"
description: "命令↔API 映射、全局参数、稳定退出码、--follow 续传、token 存 keychain/0600、db 维护子命令"
tags: [design, access-plane, cli]
status: stable
---

# 详设 · CLI 薄客户端

> 接口见 [port-contracts.md §3.21](../architecture/port-contracts.md)。行为依据 [04](../docs/04-api-contract.md)、[12 §6](../docs/12-access-plane.md)。命令面覆盖 [FR-CLI1–CLI6](../docs/11-prd.md)。

## 1. 职责与边界

**负责**：把 CLI 命令映射到 `/v1` API（无私有后端路径）；解析全局参数（`--env`/`--workspace`/`--token-stdin`/`--output`）；产出**稳定退出码**；`--follow` 从游标续传事件；token 存 keychain 或 0600 文件；提供 `db backup/check/migrate` 维护子命令。

**不负责**：任何业务逻辑（薄客户端）；不绕过鉴权；不直连 SQLite（`db` 子命令只调用本地运维入口，非公共写面）。

## 2. 接口契约

[port-contracts.md §3.21](../architecture/port-contracts.md)：

```go
type CLI interface {
    Run(ctx context.Context, argv []string, stdin io.Reader, stdout, stderr io.Writer) (ExitCode, error)
}
```

## 3. 数据结构

`ExitCode`（稳定）：`0` 成功、`1` 通用错误、`2` 用法错误、`3` 鉴权失败、`4` 未找到、`5` 冲突/前置失败、`6` 限流/配额、`7` 网络/超时。`--follow` 持久化每流游标（`Last-Event-ID`）。

## 4. 关键流程

```
Run(argv):
  parse global flags (env/workspace/token/output)
  resolve token: --token-stdin (stdin) > env > keychain > 0600 file → 缺失 exit 3
                 （绝不接受 argv --token：`ps`/history 会泄露，属用法错误）
  dispatch command → HTTP /v1 (带 idempotency key；写操作 If-Match)
  render body（table|json）; 失败映射 problem+json → ExitCode
follow:
  GET /v1/.../events?resume_from=<cursor> → 流式打印 → 更新游标
```

写命令带幂等键，重试不重复；`--follow` 断线按游标续传，不重放已见事件。

## 5. 状态机

无持久状态机；`--follow` 会话态：`connecting → streaming → reconnecting → streaming`，游标单调前进。

## 6. 并发与事务

- 单进程顺序执行一条命令；并发安全依赖服务端幂等键与 CAS。
- token 读取一次缓存于内存；不写日志；不落 argv（`ps` 不可见）。

## 7. 错误处理

| 场景 | 退出码 | 依据 |
| --- | --- | --- |
| 用法/参数错误 | 2 | §3 |
| 鉴权失败 | 3 | [12 §6](../docs/12-access-plane.md) |
| 资源不存在 | 4 | [04](../docs/04-api-contract.md) |
| 冲突/412 | 5 | [04](../docs/04-api-contract.md) |
| 429/配额 | 6 | [04](../docs/04-api-contract.md) |
| 网络/超时 | 7 | §3 |

退出码为稳定契约，脚本可依赖；服务端错误详情写 stderr。

## 8. 验收判据

- **CLI1**（FR-CLI1）：每条命令映射到公开 `/v1`，无私有后端旁路。
- **CLI2**（FR-CLI2）：全局参数 `--env/--workspace/--token-stdin/--output` 生效并覆盖默认。
- **CLI3**（FR-CLI3）：token 存 keychain 或 0600 文件；不出现在 argv/日志。
- **CLI4**（FR-CLI4）：退出码稳定且可脚本依赖；幂等写不重复。
- **CLI5**（FR-CLI5）：`--follow` 按游标续传，断线不重放、不丢失。
- **CLI6**（FR-CLI6）：`db backup/check/migrate` 可执行（`VACUUM INTO`/检查/迁移），不影响公共写面。
