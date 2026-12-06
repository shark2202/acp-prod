---
type: Design
title: "详设 · AgentAdapter"
description: "AgentAdapter：argv/env 构建、ACP 握手协商、resume/load 回退、能力快照"
tags: [design, agent, acp, adapter]
status: stable
---

# 详设 · AgentAdapter

> 实现对接口见 [port-contracts.md §3.1](../architecture/port-contracts.md)。行为依据 [02 §3](../docs/02-architecture.md)、[10](../docs/10-acp-capabilities.md)、[14 §3.2](../docs/14-config-reference.md)；数据表见 [data-schema.md](../architecture/data-schema.md) 的 `agent`。

## 1. 职责与边界

**负责**：把一个注册的 `AgentSpec` 变成可执行进程的 argv/env；建立 stdio 连接；`initialize` 版本协商与能力快照；`session/new|resume|load` 的选择与回退。

**不负责**：进程生命周期/回收/租约（归 Supervisor）；回合执行（归 Supervisor+TurnQueue）；凭据解密（归 SecretResolver，本模块只拿已解析句柄）；会话状态存储（在 agent 侧，acp_prod 只存指针）。

**硬约束**：作为 ACP Client **禁用全部 `fs/*`、`terminal/*` 客户端方法与 ACP 认证方法**（`authenticate`/`auth/login`/`logout`/`auth/logout`）；不声明 `fs.*`/`terminal`/`auth.terminal` 能力，收到请求返回 `-32601`（[FR-S9](../docs/11-prd.md)、[10 §7](../docs/10-acp-capabilities.md)、ADR-023/024）。

## 2. 接口契约

严格实现 [port-contracts.md §3.1](../architecture/port-contracts.md) 的 `AgentAdapter`：

```go
type AgentAdapter interface {
    Key() string
    Command(spec AgentSpec) (argv []string, err error)
    Environment(ctx context.Context, spec AgentSpec) (env []string, err error)
    Negotiate(ctx context.Context, conn ACPConn) (AgentCapabilities, error)
    Resume(ctx context.Context, conn ACPConn, acpSessionID string, cwd string, from uint64) error
    Load(ctx context.Context, conn ACPConn, acpSessionID string, cwd string) error
}
```

**Adapter Registry**：内置模板以 `Key()` 区分（`claude-acp`/`codex-acp`/`gemini`/`opencode`/`hermes`/`pi-acp`）；"内置"仅表示名字与 argv 模板存在，不表示已安装或已认证（[03 §3](../docs/03-domain-model.md)）。自定义 adapter 走 `source`（构建期链接）。

## 3. 数据结构

- `AgentSpec{AgentKey, WorkspaceID, EnvironmentID, Adapter, Argv, CWD, EnvAllow, EnvBlock, AuthRef, AccessMode}`（来自 `agent` 行 + 已解析 `auth_ref`）。`Supervisor.Options.AdapterFor` 按 `(WorkspaceID, EnvironmentID, AgentKey)` 选择该会话的 adapter；`Adapter` 是模板名。
- adapter 级配置 `WithEnvAllow` / `WithEnv`（来自组装根 `RuntimeConfig.AgentEnvAllow` / `AgentEnv`；v1 `cmd/server` 读 `ACP_PROD_AGENT_ENV_ALLOW` / `ACP_PROD_AGENT_ENV_JSON`）在装配期设置，**不进入 AgentSpec 端口**；用于给真实 agent 放行凭据继承或注入固定开关（如 `OPCTEAM_CODE_USE_OPCTEAM=1`）。
- `AgentCapabilities{ProtocolVersion, Resume, LoadSession, MCP, ConfigOptions, Elicitation, Raw}` —— 写入 `agent.capabilities`（JSON 快照，最近一次握手）。
- 进程句柄 `ACPConn`（JSON-RPC over stdio 的分帧读写器，见 [supervisor.md](supervisor.md) §3）。

## 4. 关键流程

```
Command(spec):
  tmpl := registry[spec.Adapter]            // 未知 → agent_not_found
  argv := tmpl.Argv; if spec.Argv != nil { argv = spec.Argv }  // 仅管理员可覆盖
  校验 argv 不含 shell 元字符（exec.Command(argv[0], argv[1:]...) 不经过 shell）
Environment(spec):
  env := 基础白名单继承（PATH/HOME 等）+ spec.EnvAllow / adapter 级 EnvAllow 过滤
  移除 spec.EnvBlock 命中项（支持前缀匹配如 AWS_*）
  叠加 adapter 级显式 Env（管理员配置；优先于继承值，且不被 EnvBlock 移除）
  注入 auth_ref 解析后的凭据（仅进 env，绝不出现在 argv/日志/事件）
Negotiate(conn):
  发送 initialize{protocolVersion, clientCapabilities: {无 fs/terminal/auth}}
  收到 agentCapabilities → 存快照 → 选择版本（v1 稳定 / v2 Preview）
  未知字段/枚举安全忽略（[FR-S7](../docs/11-prd.md)）
Resume/Load(conn, acpSessionID):
  优先 session/resume(replayFrom=from)；caps.Resume=false 时 v1 回退 session/load；
  两者都不可用 → 返回 session_not_resumable（绝不静默新建，[FR-S5](../docs/11-prd.md)）
```

## 5. 状态机

adapter 注册项状态（`agent.status`）：

```
available ──配置错误/文件缺失──▶ misconfigured
available ──可执行缺失/无法启动──▶ unavailable
unavailable/misconfigured ──修复后下次握手成功──▶ available
```

握手子状态（per 连接）：`connecting → initialized → session_bound | handshake_failed`。`handshake_failed` 持久化 `agent.last_error`，不阻塞其他会话。

## 6. 并发与事务

- adapter 无共享可变状态；`Command`/`Environment` 为只读函数（构造期 `WithEnv`/`WithEnvAllow` 设置的配置在装配后不再修改）；`Negotiate`/`Resume`/`Load` 单连接内串行（由 Supervisor 的读/写泵保证，[supervisor.md §6](supervisor.md)）。
- 能力快照写入经 Supervisor 的 `agent` 更新（`BEGIN IMMEDIATE` 单事务）；不在 adapter 层直接写 DB。

## 7. 错误处理

| 场景 | code | HTTP/JSON-RPC | 依据 |
| --- | --- | --- | --- |
| adapter key 不存在 | `agent_not_found` | 404 | error-catalog §3 |
| 可执行缺失/启动失败 | `agent_unavailable` | 503 | §3 |
| 版本不兼容 | `agent_protocol_mismatch` | 502 | §3 |
| initialize/认证不满足 | `agent_handshake_failed` | 502 | §3 |
| resume/load 都不支持 | `session_not_resumable` | 409 | §2 |
| 需要 fs/terminal/auth 才能工作 | `agent_capability_missing` | 422 | §3 |

`-32601` 用于拒绝对 `fs/*`/`terminal/*`/auth 方法的入站请求（不属灾难，记一次计数）。

## 8. 验收判据

- **A1**（FR-S2）：stdio NDJSON 分帧正确；超大帧与 EOF 不崩溃；stderr 不污染 stdout 协议流。
- **A2**（FR-S9）：agent 发起 `fs/read_text_file`/`terminal/create`/`authenticate` → 返回 `-32601`；`clientCapabilities` 不含 `fs.*`/`terminal`/`auth.terminal`。
- **A3**（FR-S5）：`caps.Resume=true` 走 `session/resume`；仅 `LoadSession=true`(v1) 回退 `session/load`；均不可用 → `session_not_resumable` 且发 `session.resume_failed`，DB 无新会话。
- **A4**（FR-S7）：同一会话 v1 与 v2 各跑一套契约测试；未知 initialize 字段被忽略不报错。
- **A5**（FR-S8）：`session/set_config_option` 不支持的选项返回后会话仍可用。
- **A6**：`argv` 不经 shell；注入凭据值不出现在 argv/日志/事件（grep 断言）。
