# acp_prod × omp-shell：移植与 MCP 暴露可行性设计

> 状态：**research/design only，未实施**
> 日期：2026-12-07
> 上游调研：`docs/reports/oh-my-pi-shell-deep-research-2026-12-07.md`
> acp_prod 基线：当前工作区（`main`，未提交变更之上）
> 证据标记：**[F]** 代码/文档事实；**[D]** 设计判断/建议；**[?]** 未验证（需要原型、压测、法务或安全评审）

---

## 0. 结论

**技术上可行，但不建议“把 Rust 代码移植进 Go”，也不建议直接塞进现有 `acp_prod` MCP 目录。**

推荐形态：

```text
ACP agent
  └─ MCP stdio（注入的 acp_prod server）
       └─ acp-mcp（现有，OpenAPI 生成）
            └─ HTTP /v1/shell/*（新增，鉴权/审计/审批）
                 └─ Unix socket / JSON-RPC
                      └─ acp-shelld（Rust sidecar，使用 omp-shell Session）
                           └─ per-session sandbox（cgroup/namespace/seccomp/...）
                                └─ workspace
```

要点：

1. **不要 cgo 把 34.7 万行 Rust 嵌进 acp_prod 进程。** [D] 构建、FFI、tokio runtime、panic/崩溃隔离、GPL 风险都不可控；acp_prod 是 Go 控制面，不应该把 shell 引擎放进自己的地址空间。
2. **Sidecar 是唯一务实的“移植”方式。** [D] Rust 侧写一个很小的 `acp-shelld`，只暴露 session/exec/read/cancel 等 JSON-RPC；Go 侧通过 `/v1/shell/*` 和现有 MCP 桥接。
3. **现有 `acp_prod` MCP 明确“不提供 shell”。** [F] `docs/09-config-and-mcp.md:447,472` 把 shell 与原始文件读写、任意 URL 请求一起列为不暴露项；`contracts/mcp-tool-catalog.md:14` 也写明 schema 由 OpenAPI 生成、禁止手写第二套。加 shell 不是加三个工具，而是**反转一条安全设计**。
4. **现有 MCP 传输不适合长命令。** [F] stdio 是逐请求串行处理（`internal/mcp-transport/server.go:48-60`）；bridge 的 HTTP 超时 15s（`bridge.go:43`）；adapter 结果上限 64 KiB（`adapter.go:15`），bridge 1 MiB（`bridge.go:21`）。必须做**异步 job + 分页读输出 + 对象存储 spill**，不能用一个阻塞的 `exec`。
5. **MCP 注入面也有限制。** [F] managed/API 路径 v1 只注入保留的 `acp_prod` 一个 server，不支持额外 MCP server（`docs/09-config-and-mcp.md:423-434`）。要加第二个 `acp_shell` server，必须改 supervisor 注入、token 和文档；MVP 不建议。
6. **三个前置门槛，缺一不可**：许可证（GPL 来源未澄清）、安全沙箱（shell = RCE，现有 MCP 模型默认没有 shell）、产品威胁模型（是否接受 agent 获得工作区读写/网络/进程能力）。 [D]
7. **如果只是要“agent 能跑命令”**，先做最小 sidecar + 异步工具 + 工作区限定 + 默认无网络；不要追求 omp 的全部能力（快照、trace、ZLE、zsh）。 [D]

---

## 1. acp_prod 的 MCP 现状（事实）

### 1.1 架构

acp_prod 的 MCP 面是**控制面资源的三个适配器之一**（文件 / API / MCP），不是通用执行面。 [F] `docs/09-config-and-mcp.md:1-40`

- `acp-mcp` 是独立 MCP server，支持 stdio 和 Streamable HTTP。 [F] `cmd/acp-mcp/main.go:1-20`
- 工具目录由 `contracts/openapi.yaml` 的 `x-acp-tool` / `x-acp-scope` / `x-acp-risk` 生成，禁止手写第二套。 [F] `internal/mcp-adapter/catalog.go:1-30`
- 每个 `tools/call` 通过 HTTP 桥接到同一个 `/v1` 操作，带 `X-ACP-Surface: mcp`，鉴权/校验/审计仍在 API。 [F] `internal/mcp-transport/bridge.go:1-20`
- 每个 ACP 会话注入一个保留名 `acp_prod` 的 stdio server，携带会话级 `mcp:self` token。 [F] `internal/app/runtime.go:1443-1510`
- 工具按 `mcp:self → mcp:operator → mcp:admin` 预设过滤；未知/越权工具返回 `-32601`。 [F] `internal/mcp-transport/server.go:105-145`
- 高风险动作（如 `acp_message_send`、`acp_supervision_set`）在 MCP 调用时返回 `202 pending_approval`，由人决定；agent 不能自批。 [F] `internal/api/a3.go:101-120`、`internal/approval-service/doc.go:1-10`

### 1.2 现有 MCP 的硬限制

| 限制 | 事实 | 对 shell 的影响 |
| --- | --- | --- |
| stdio 串行 | `Serve` 逐行读、逐请求 `handle`，一个 `tools/call` 完成前不读下一条 | 长命令会阻塞同一 agent 的所有其他 MCP 调用 |
| bridge 超时 15s | `http.Client{Timeout: 15 * time.Second}` | 不能同步跑超过 15s 的命令 |
| 结果 64 KiB | adapter 默认 `MaxResultBytes` | 输出必须 spill，返回 head/tail/offset |
| HTTP 响应 1 MiB | bridge `maxResponseBytes` | 同上 |
| 无 progress / cancel 协议 | server 只处理 `initialize`/`ping`/`tools/list`/`tools/call` | 需要显式 `shell_cancel` 工具；不能依赖 MCP 取消通知 |
| 工具 schema 弱 | `descriptors()` 只把路径参数列成 required，其余 `additionalProperties: true` | 需要扩展 OpenAPI schema 生成，否则 agent 不知道 `command`/`timeout` 等参数 |
| managed/API 只允许一个 server | `docs/09` §5.2.1 | 第二 server 需要改注入层，不能只加配置 |

[F] `internal/mcp-transport/server.go:48-60,164-190`、`internal/mcp-transport/bridge.go:43`、`internal/mcp-adapter/adapter.go:15`、`docs/09-config-and-mcp.md:423-434`

### 1.3 “不提供 shell”是明确设计

`docs/09-config-and-mcp.md:447`：

> 命名统一 `acp_` 前缀；每个工具对应一个 API 动作，不提供 raw HTTP / 文件读写 / shell。

`:472` 再次列出“原始文件读写、任意 URL 请求、shell”为**明确不暴露给 agent 的工具**。

这条设计的背景是控制面安全：agent 通过 MCP 管理自己的触发器/消息/审批，但不能绕过控制面直接改文件或起进程。加 shell 必须作为一次显式的安全能力扩展，而不是“顺手加个工具”。

---

## 2. “移植”的四种形态

| 形态 | 做法 | 优点 | 缺点 | 建议 |
| --- | --- | --- | --- | --- |
| **A. cgo 嵌入** | `omp-shell` 编成 `cdylib`/`staticlib`，Go 通过 cgo 调 | 单进程、调用简单 | 34.7 万行 + tokio + pcre2；FFI 生命周期/取消/panic；崩溃拖垮 acp_prod；GPL 链接风险；构建链复杂 | ❌ 不建议 |
| **B. Rust sidecar** | `acp-shelld` 独立进程，JSON-RPC over Unix socket/stdio | 隔离崩溃、可独立升级/限权/sandbox；Go 只做代理 | 多一个进程；需要协议/生命周期/健康检查 | ✅ 推荐 |
| **C. 直接跑 `obash`** | 把 `obash` 编译好，当长驻 shell 进程喂 stdin/stdout | 最少 Rust 代码 | 命令边界/输出归属/取消/快照都要自己包；不如 `Session` API | ⚠️ 仅原型 |
| **D. Go 重写** | 用 `mvdan/sh` 等重写 | 无 Rust 依赖 | 达不到 bash 5.3 兼容；工作量巨大 | ❌ 不建议 |

**Sidecar 的最小职责**：

- `session.create`：绑定 ACP `session_id` + workspace + cwd + 受限 env。
- `exec.start`：提交命令，返回 `job_id`；支持 timeout、cwd、env、stdin（可选）。
- `exec.output`：按 `stream` + `offset` + `limit` 读取；完整输出落对象存储。
- `exec.status`：状态、exit code、duration、bytes、truncated。
- `exec.cancel`：TERM→KILL（沿用 omp 的 1s grace / 5s wait）。
- `session.close`：结束进程树。
- 可选：`session.snapshot` / `session.restore`（omp 的 externalize/restore）用于 agent 会话恢复；MVP 不需要。

Rust 侧直接使用 `omp_shell::session::Session` / `Shell::run`，不要走 `obash` 的 REPL。 [F] 上游报告 §3.6-3.7。

> **另一条路：ACP terminal capability。** ACP 本身有 `terminal/create` / `terminal/output` / `terminal/wait_for_exit` / `terminal/kill` / `terminal/release`，agent 可以通过它请求宿主执行命令。acp_prod 的 agent adapter 目前**明确不声明** `fs/*`、`terminal/*` 和 auth（`internal/agent-adapter/adapter.go:6`），所以这条路同样是一次安全能力扩展；如果目标 agent 已经支持 ACP terminal，它可能比 MCP shell 更协议原生。 [F]/[D]

---

## 3. 推荐架构

```text
┌──────────────┐   MCP stdio    ┌──────────────┐   HTTP /v1/shell/*   ┌─────────────────┐
│  ACP agent   │ ─────────────▶ │   acp-mcp    │ ───────────────────▶ │    acp_prod     │
│ (claude/     │                │ (现有，生成)  │                      │  API + supervisor│
│  codex/...)  │ ◀───────────── │              │ ◀─────────────────── │                 │
└──────────────┘   tool result  └──────────────┘   202/200 + body     └────────┬────────┘
                                                                               │ UDS JSON-RPC
                                                                               ▼
                                                                     ┌─────────────────┐
                                                                     │  acp-shelld     │
                                                                     │ (Rust sidecar)  │
                                                                     │ omp-shell       │
                                                                     └────────┬────────┘
                                                                              │ spawn/exec
                                                                              ▼
                                                                     ┌─────────────────┐
                                                                     │ per-session     │
                                                                     │ sandbox         │
                                                                     │ + workspace     │
                                                                     └─────────────────┘
```

### 3.1 会话与身份

- MCP token 已绑定 `WorkspaceID` + `EnvironmentID` + `SessionID`；`/v1/shell/*` 用 `ports.Principal.SessionID` 定位 shell，**不信任** agent 传入的 `session_id`。 [F] `internal/ports/types.go:389-395`
- shell 进程的 cwd 固定为 `SessionSpec.Workdir`（绝对路径），并做路径归一化；**不要**允许 `cwd` 参数跳出工作区。 [F] `internal/ports/types.go:162-171`
- 一个 ACP 会话一个 shell session（或按 workspace 共享，需权衡状态隔离）；建议一个会话一个 sidecar 进程（或至少一个会话一个沙箱），会话 `Close`/`Cancel` 时杀整棵进程树。 [F] `internal/supervisor/supervisor.go:1247,1347`
- 环境变量：只传 allowlist（`PATH`、`HOME`、`LANG` 等），绝不继承 acp_prod 进程的 DB/token/secret env。 [D]

### 3.2 工具面（建议 MVP）

命名沿用 `acp_` 前缀；每个工具对应一个 `/v1/shell/*` 动作，满足 OpenAPI 单一生成源。

| 工具 | 作用 | 主要参数 | 返回 |
| --- | --- | --- | --- |
| `acp_shell_exec` | 启动命令；短命令可同步等待，超过阈值自动转 job | `command`, `cwd?`, `timeout_ms?`, `env?` | `job_id`, `status`, `exit_code?`, `output_head` |
| `acp_shell_status` | 查询 job | `job_id` | `status`, `exit_code`, `duration_ms`, `bytes` |
| `acp_shell_output` | 分页读输出 | `job_id`, `stream`(stdout/stderr/merged), `offset`, `limit` | `text`, `next_offset`, `eof` |
| `acp_shell_cancel` | 取消 job | `job_id` | `status` |
| `acp_shell_list` | 本会话的 job | `limit?` | `jobs[]` |

设计要点：

- **异步优先**：`exec` 最多同步等 `sync_wait_ms`（建议 5-10s），超时立即返回 `job_id`，避免撞 15s bridge 超时和 stdio 串行。 [D]
- **输出分页**：单次最多 32-64 KiB；完整输出写 `internal/object-store`（64 MiB/对象），返回 `artifact_id`/`sha256`；agent 用 `output` 分页读，避免大结果撑爆 MCP。 [F] `internal/object-store/store.go:13-20`
- **取消**：显式 `acp_shell_cancel`；同时把 ACP turn/session 的取消传播到 shell（supervisor 的 cancel 钩子）。 [D]
- **stdin**：MVP 不支持交互式 stdin；需要时加 `acp_shell_write`，但要防注入/死锁。 [D]
- **持久状态**：MVP 可以每个 job 一个 fresh shell（简单、可预测）；如果要跨调用持久（cd/env/函数），用 omp `Session` 的持久模式，但要接受状态污染风险。 [F]/[D]

### 3.3 命令能力矩阵与环境契约

“能做 bash 语法解析”和“能执行任意 bash 脚本”是两件事。按依赖拆四层：

| 层 | 依赖 | 是否随环境变化 | 例子 |
| --- | --- | --- | --- |
| **语法/展开/算术/glob** | 纯 Rust；不依赖 bash 二进制 | 小（locale、编码、平台选项） | parser、`${…}`、`$((…))`、`[[ ]]`、brace/glob |
| **bash 内建 + 进程内工具** | 编译进 sidecar | 中（平台/feature/开关） | `echo`、`cd`、`set`、`trap`、`read`、`printf`、`test`；`cat`、`sed`、`grep`、`sort`、`find`、`xargs`、`jq`、`diff` |
| **外部命令** | `PATH` 上的二进制 + OS spawn | 强（镜像/主机） | `git`、`python`、`node`、`cargo`、`docker`、`go`、`kubectl` |
| **OS 集成** | signal/process group/PTY/`/proc`/seccomp/文件系统 | 强（平台） | job control、`kill %1`、`timeout`、`nohup`、PTY、VFS |

结论：

- **只做解析/审批/静态分析**：不需要任何外部二进制，甚至不需要 OS（`syntax` 是 `no_std`/wasm）；[F] 上游 `crates/shell/src/bash/syntax/mod.rs:1-23`
- **做执行**：内置层覆盖很多常用命令（README 口径 58/67 个；extras 表 99 个条目含别名/平台限定），但**未被内置的命令**仍然要外部二进制。不是“依赖大量二进制”，而是“未被内置的部分依赖环境”。[F] `crates/builtins/src/extras.rs:34-140`、`docs/natives-shell-pty-process.md:82-105`
- **同名命令不一定总是内置实现**：某个内置工具不支持的 option 会 defer 到 `PATH` 的系统程序（`lacks_option`/`defers_to_path`）；`PI_DISABLE_UUTILS_*` 还会整体关闭内置工具。 [F] `crates/builtins/src/extras.rs:276-282`、`docs/natives-shell-pty-process.md:97-105`
- **Windows 有额外的方言路由**：`find /c`、`sort /r`、`timeout /t` 可能被路由到 System32 程序而不是内置工具。 [F] `crates/shell/src/cmd_dialect.rs:1-30`
- **VFS/URL 是分界的**：内置工具能看到 `scheme://`，外部程序只能看到 alias 的宿主文件；同一个脚本在“纯内置”和“外部程序”下可能行为不同。 [F] `docs/bash-tool-runtime.md:36`
- **Profile 不同**：agent shell（`Profile::Tool`）不做 history/ZLE/补全/启动文件；用户 shell 才做。 [F] 上游 `Profile` 文档

对 acp_prod sidecar 的落地要求：

1. **sidecar 镜像契约**：明确内置命令集合 + 必须安装的外部命令（git、语言运行时、构建工具等）；不同 workspace/agent 可以用不同镜像。
2. **能力清单**：提供 `acp_shell_capabilities`（或工具描述里附注），返回 `builtin`/`external`/`unsupported`，让 agent 知道哪些命令可用，而不是撞 127。
3. **缺失语义**：外部命令缺失时返回 `127` + 明确诊断；不要静默回退到不兼容的实现。
4. **测试矩阵**：至少覆盖“纯内置”“有 git/语言运行时”“无网络”“Windows cmd 方言”“VFS URL”五种环境。
5. **不要把“bash 兼容”当“外部工具兼容”**：语法/内建一致，不代表 `git`/`python` 的版本和行为一致；后者属于镜像契约。

### 3.4 工具 schema 的缺口

现有 `descriptors()` 只从 path 模板生成 required 字符串参数，其余 `additionalProperties: true`。 [F] `internal/mcp-transport/server.go:164-190` 对 shell 工具，agent 看不到 `command` 是必填、`timeout_ms` 是数字，容易出现无效调用。

解决方式（按侵入性排序）：

1. 扩展 `ToolsFromSpec`/`Generate`，解析 OpenAPI 的 `requestBody` schema，生成完整 `inputSchema`；这是“单一生成源”的正确做法。 [D]
2. 在 OpenAPI 上加 `x-acp-input-schema` 扩展，由生成器读取；仍然是 OpenAPI 单一源。 [D]
3. 暂时接受 `additionalProperties`，靠工具描述和错误信息引导；不推荐。 [D]

---

## 4. 安全模型：这是本次改造的核心

### 4.1 威胁

给 agent 一个 shell，等价于给它：

- 工作区文件读写（包括 `.git`、配置、可能的凭据文件）；
- 任意进程/网络（取决于沙箱）；
- 通过 prompt injection 把工具输出当指令执行；
- 读取 acp_prod 进程环境（如果继承）；
- 跨会话/跨租户访问（如果路径/进程隔离不严）。

acp_prod 的代码里没有为 agent 进程提供 OS 级沙箱；`netpolicy` 只约束出站 HTTP，不约束 shell。如果部署层已经有容器/网络隔离，可以复用，但不能假设它存在。 [F] `internal/platform/netpolicy/policy.go:1-10`

### 4.2 必须做的隔离

| 层 | 要求 | 备注 |
| --- | --- | --- |
| 进程 | 独立 uid，`no_new_privs`，drop capabilities | 不能以 acp_prod 用户运行 |
| 文件 | 只挂载 workspace（rw）+ 只读 root/tmpfs；禁止宿主路径 | 不能只靠字符串路径检查 |
| 网络 | 默认 deny；按 session 显式 allowlist（域名/端口） | 与 `netpolicy` 的 HTTP 策略分开 |
| 资源 | cgroup v2：CPU、内存、pids、磁盘；rlimit | 防 fork bomb/内存炸弹 |
| 内核 | seccomp/landlock；禁 ptrace、mount、bpf 等 | 需要平台支持 |
| 生命周期 | session close/cancel → 进程树 TERM→KILL | omp 已实现进程组/会话 |
| 输出 | 脱敏 + 对象存储；不把 secret 写回 agent | 审计 + 保留期 |

[D] 没有这一层，不要给不可信 agent 开 shell；只在单租户/可信环境做内部 MVP。

### 4.3 审批

现有 approval 服务可以复用，但 shell 的审批粒度要设计：

- **默认策略**：`deny`（不开放 shell）或 `allowlist`（只允许只读/构建命令）。
- **分级**：read-only → 自动允许；workspace-write → 按策略；network/destructive → 人工 Approval。
- **审批流**：`acp_shell_exec` 命中高风险时返回 `202 pending_approval` + `approval_id`；人通过 `/v1/approvals/{id}/decide` 批准；`OnDecide` 回调通知 sidecar 执行（或允许 agent 用同一 id 重试）。 [F] `internal/api/a3.go:101-120`、`internal/approval-service/doc.go:1-10`
- **AST 分析**：可以复用 omp 的 `analyze_approval`（Rust sidecar 暴露一个 `analyze` 方法），但不要让 agent 自己决定策略；审批始终由人或策略做。 [F] 上游 `approval.rs`
- **禁止**：agent 不能调用 `acp_approval_decide`；fork/exec 的 `env`/`sudo` 包装、`sh -c` 嵌套要按解释器风险处理。 [F] `internal/mcp-adapter/catalog.go` 的 forbiddenTools

### 4.4 审计

- 每次调用沿用 `surface=mcp` 审计，并补充：`session_id`、`tool`、`command`、`cwd`、`exit_code`、`duration_ms`、`output_sha256`、`artifact_id`。 [F]/[D]
- 全量输出进对象存储；审计只存 hash/引用，避免 PII/secret 扩散。
- 事件：`shell.started` / `shell.exited` / `shell.cancelled` / `shell.failed`，便于 Sentinel/观测。

---

## 5. 许可证

侧车仍然是 GPL 风险：

- 上游 `crates/shell` 自述是 bash 5.3 的 port，bash 是 GPLv3+；crate 却是 MIT，公开历史从单次 16.4 万行提交开始。 [F] 上游报告 §7。
- 把 sidecar 二进制随 acp_prod 分发，仍然可能触发 GPLv3 的源码/许可义务；cgo 链接更直接。 [D]
- 如果 acp_prod 只在内部/SaaS 使用，且不分发二进制，GPLv3（非 AGPL）的风险不同，但仍需法务确认；上游来源本身也不清。 [D]/[?]
- **不要**把 Rust 代码复制进 Go 包；也不要假设 “sidecar 就没事”。

替代方案：

- 系统 `bash`/`sh` 子进程：许可证清晰（bash 是 GPL，但你是调用它；分发 bash 二进制仍需遵守 GPL）；功能少但风险低。
- `brush` 等许可更宽松的 Rust shell：需核对许可证和能力。
- `mvdan/sh`（Go）：解析/执行 POSIX shell，适合做策略层，不是完整 bash。

---

## 6. 落地计划与工作量

### Phase 0：Go/No-Go 门槛（1-2 周）

- 法务：确认 sidecar 分发/内部使用的 GPL 义务；上游来源是否可接受。 [D]
- 产品/安全：明确“agent 可以获得工作区 shell”是否是可接受的能力；默认是否关闭。 [D]
- 威胁模型：列出可接受/不可接受的命令、网络、文件、租户边界。 [D]

**任一门槛不过，停止。**

### Phase 1：Sidecar MVP（2-4 周）

- 新建 `crates/acp-shelld`（或独立 repo）：用 `omp_shell::session::Session`，JSON-RPC over UDS。
- 支持一个 session、`exec.start/status/output/cancel`；固定 cwd；env allowlist；输出到文件。
- 交叉编译/CI：Rust nightly + pcre2；产出 Linux 二进制；版本固定到上游 commit。 [F] 上游 `Cargo.toml`/`rust-toolchain.toml`
- 健康检查、优雅退出、进程树 kill。

### Phase 2：acp_prod API + MCP（2-3 周）

- `contracts/openapi.yaml` 加 `/v1/shell/*` + `x-acp-tool/scope/risk`；`internal/api` 加 handler；跑 `contracts/check_closure.py`（每个 x-acp-tool 必须有 HandleFunc）。 [F] `STATUS.md:129`
- `acp-mcp` 自动生成工具；扩展 `descriptors()` 的 requestBody schema（见 §3.3）。 [F]/[D]
- 输出对象存储 + 分页读；审计字段；feature flag（默认关闭）。
- scope/capability：新增 shell 能力开关（不要默认挂 `mcp:self`）；token 只在会话 spec 开启时带该能力。 [D]

### Phase 3：安全与审批（4-6 周）

- per-session sandbox（容器/namespace/cgroup/seccomp）；网络默认 deny。
- 审批策略/AST 分析/人工 approve；速率/并发/输出/超时限制。
- 渗透测试：命令注入、路径逃逸、env 泄漏、跨会话、fork bomb、输出注入。
- 观测：事件、审计、指标、告警。

### Phase 4：硬化与灰度（4+ 周）

- 只对白名单 workspace/agent 开放；灰度；回滚开关。
- 版本升级策略：固定上游 commit，不追 nightly；每季度评估。
- 文档：`docs/09` §5.3 的“不提供 shell”必须更新，否则契约自相矛盾。 [F]

**总量级**：内部 MVP 约 2-3 个月；生产级、多租户、可审计约 4-6 个月。 [D]/[?] 取决于沙箱环境和审批复杂度。

---

## 7. 直接回答

**可以，但不是“移植 + 加 MCP 工具”这么简单。**

- **能做的**：Rust sidecar + `/v1/shell/*` + 现有 `acp_prod` MCP 目录，异步 job + 输出 spill + 会话绑定 + 审批/审计。
- **不能直接做的**：
  - 不能把 34.7 万行 Rust 用 cgo 塞进 Go 服务；
  - 不能在 managed/API 路径下随便加第二个 MCP server（v1 只允许 `acp_prod`）；
  - 不能用一个阻塞的 `exec` 工具（stdio 串行 + 15s bridge + 64KiB 结果）；
  - 不能在“MCP 不提供 shell”的安全模型下默认给所有 agent 开 shell；
  - 不能在许可证未澄清前分发 sidecar。
- **建议**：先做只读/构建命令的最小 sidecar，默认关闭、按会话开启、工作区限定、无网络；验证价值后再谈持久会话/快照/trace。若目标是“让 agent 能跑命令”，系统 bash 子进程 + 策略层可能比移植 omp-shell 更划算。 [D]

---

## 8. 关键文件索引（acp_prod）

| 主题 | 文件 |
| --- | --- |
| MCP 架构/工具目录 | `docs/09-config-and-mcp.md:373-520`、`contracts/mcp-tool-catalog.md:1-40` |
| OpenAPI 生成 | `contracts/openapi.yaml`（`x-acp-tool` 25 处）、`internal/mcp-adapter/catalog.go` |
| MCP stdio/HTTP | `internal/mcp-transport/server.go`、`http.go`、`bridge.go` |
| 会话注入 | `internal/app/runtime.go:1443-1510`、`internal/supervisor/supervisor.go:728` |
| 会话生命周期 | `internal/supervisor/supervisor.go:1247`（Cancel）、`:1347`（Close） |
| 审批 | `internal/api/a3.go:101-120`、`internal/approval-service/` |
| 对象存储 | `internal/object-store/store.go` |
| 鉴权/principal | `internal/ports/types.go:389-395`、`internal/authn-authz/` |
| 闭包门禁 | `contracts/check_closure.py`、`STATUS.md:129` |
