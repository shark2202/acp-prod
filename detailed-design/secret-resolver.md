---
type: Design
title: "详设 · SecretResolver"
description: "env:/file:/cred:// 语法、使用点解析、fail-closed、0600 权限、AAD 绑定、脱敏与轮换"
tags: [design, security, secrets, credentials]
status: stable
---

# 详设 · SecretResolver

> 实现对接口见 [port-contracts.md §3.9](../architecture/port-contracts.md)。行为依据 [14 §11](../docs/14-config-reference.md)、[07](../docs/07-security-ops.md)。表见 [data-schema.md](../architecture/data-schema.md) 的 `credential`。

## 1. 职责与边界

**负责**：`secret_ref`/`credential_ref`/`auth_ref` 三种引用（共同一 `SecretRef` 语法）的**使用点解析**；`env:`/`file:`/`cred://` 三形态；`cred://` 信封加密（AES-256-GCM + KEK）；0600 文件权限校验；fail-closed；解析缓存 60s；轮换（新 version、双密钥窗口）；脱敏（只返回存在性/元数据）。

**不负责**：引用字段的 schema（归 config-reconciler）；凭据注入 agent 进程（归 AgentAdapter/Supervisor，本模块给已解析值）；审计（归 ResourceStore）。

**非泄露不变量**：明文密钥永不出现在 argv/日志/事件/WS·SSE/outbox/export/错误信息；API/MCP 只返回 `present` 布尔 + 元数据；系统生成 HMAC 仅创建/轮换返回一次（[14 §11.5–11.6](../docs/14-config-reference.md)）。

## 2. 接口契约

[port-contracts.md §3.9](../architecture/port-contracts.md)：

```go
type SecretResolver interface {
    Resolve(ctx context.Context, ref string) (Secret, error)   // 缺失 → ErrRejected(secret_unresolved)
    Present(ctx context.Context, ref string) (bool, error)
    Rotate(ctx context.Context, sc CredScope, plaintext []byte) (version int, err error)
}
type Secret struct {
    Ref    string // 引用名，错误只报此名
    Value  []byte // 仅使用点可见
    Source string // env|file|cred
}
```

## 3. 数据结构

**SecretRef 语法**（[14 §11.1](../docs/14-config-reference.md)）：

| 形如 | 来源 | 约束 |
| --- | --- | --- |
| `env:NAME` | 进程环境变量 | `NAME` 匹配 `[A-Za-z_][A-Za-z0-9_]*` |
| `file:/abs/path` | 绝对路径文件内容 | 绝对路径、无空白；必须常规文件；**权限 0600**（group/other=0）；owner=runtime uid |
| `cred://<credential_id>` | 加密凭据库 | `id` 匹配 `[A-Za-z0-9._-]+` |

三形态自描述且互斥，严格按 scheme 解析，不按后端猜测；file 内容即密钥（UTF-8，去尾换行）。

`credential` 表：`id, workspace_id, environment_id, name, alg(AES-256-GCM), key_id, wrapped_dek, nonce, ciphertext, aad, version, status(active|retiring|destroyed), created_at, rotated_at, last_used_at`。AEAD AAD 绑定 `workspace_id|environment_id|credential_id|version`（[14 §11.3](../docs/14-config-reference.md)）。

**后端选择 `ACP_PROD_SECRET_BACKEND`**（默认 `auto`）：决定**系统管理密钥**存哪；`env:`/`file:`/`cred://` 始终按自身 scheme 解析。`auto`：单机（无 Postgres）→ `file`（写 `<$STATE_DIR>/secrets/<id>` 0600）；规模化 → `cred`。`env` 后端禁止自动生成密钥（须显式失败）。

## 4. 关键流程

```
Resolve(ref):
  cacheHit(ref) && !invalidated → 返回
  parse scheme:
    env:  os.LookupEnv(NAME)；缺失/空 → secret_unresolved（绝不回落默认/明文）
    file: stat(绝对路径)；非常规/权限过宽/缺失 → secret_unresolved
          read（去尾换行）；缓存 60s
    cred:// id: SELECT credential(active) → decrypt: KEK.Unwrap(wrapped_dek) → AES-GCM.Open(nonce,ciphertext,aad)
          解密失败/缺失/destroyed → secret_unresolved
  记 last_used_at；返回 Secret{Ref, Value, Source}   // 错误只报 ref 名
Present(ref): 返回 status=active 且可解密布尔（不返回值）
Rotate(sc, plaintext):
  新 version（新 DEK+nonce）；旧 → retiring（双读窗口 grace）；窗口结束后 destroy
```

**注入路径隔离**：运行时密钥（webhook HMAC/SMTP/sender 签名/channel 凭据）**只在服务进程内解析，永不进 agent 进程**；agent 凭据在 `session/new` 前解析，经 `ACP_AGENT_ENV_JSON`/进程 env 注入，禁止进 argv/日志（[14 §11.5](../docs/14-config-reference.md)）。

**缓存失效**：`config.applied` generation 递增或轮换事件 → 立即失效对应 ref 缓存并重建。

## 5. 状态机

凭据版本状态：`active → retiring → destroyed`（轮换时新 `active`、旧 `retiring`，双读窗口后 `destroy`；读始终取 `active`）。解析缓存：`cold → warm(ttl=60s) → invalidated(重建)`。

## 6. 并发与事务

- 解析是无共享可变状态的纯读（缓存以 `sync.Map` + TTL）；并发 `Resolve` 对同一 ref 合并（singleflight），避免惊群。
- `Rotate` 在 `ResourceStore.Tx` 内写新 `credential` 版本并置旧 `retiring`；`destroy` 由后台在 grace 后执行，审计可用。
- 解密失败 fail closed：该请求/投递失败，记事件+审计，服务其余部分继续（[14 §11.4](../docs/14-config-reference.md)）。

## 7. 错误处理

| 场景 | code | HTTP | 依据 |
| --- | --- | --- | --- |
| 缺失/空/非常规/权限过宽/解密失败 | `secret_unresolved` | 422 | error-catalog §10 |
| 启动必需密钥解析失败 | 拒绝启动（fail closed） | — | [14 §11.4](../docs/14-config-reference.md) |
| 越权读取他租户凭据 | `not_found` | 404 | error-catalog §1 |

错误信息**只报引用名**（如 `secret_unresolved: env:FOO`），从不回显明文。

## 8. 验收判据

- **K1**（FR-CFG11）：含引用文件 0600、普通定义 0644、目录 0750；`config/export` 默认脱敏。
- **K2**（FR-CLI3）：profile token 存 keychain/0600；`--token-stdin`；token 不出现在 argv/日志（grep 断言）。
- **K3**（FR-ENV2）：不同环境用不同 secret；`cred://` AAD 绑定 env，跨环境解密失败。
- **K4**（FR-W8）：webhook secret 轮换有双密钥窗口；窗口内旧 secret 仍可验签，窗口后失效。
- **K5**：`env:` 缺失 → `secret_unresolved` 且**不回落**明文/空/默认（fail closed）；启动必需密钥失败则拒绝启动。
- **K6**：API/MCP 返回仅 `present` 布尔 + 元数据（backend/version/last_used_at/status），永不含值。
- **K7**（FR-C8）：channel/sender 凭据经 env/临时文件注入，不进 argv；最小权限。
- **K8**：`cred://` 解密失败 → 该请求明确失败并记事件/审计，其他服务继续（fail-safe）。
