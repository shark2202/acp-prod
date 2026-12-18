# acp_prod × Playbook：Python 桥、MCP 注入与 agent-session 编排调研

> 状态：**research only，未实施**
> 日期：2026-12-06
> acp_prod 基线：`3c1832b`
> 参考仓基线：`/Users/mac/hive/go_hive_wk/dev/go_hive` @ `071de9d66`
> 范围：给 acp_prod 增加 playbook 能力的可行性、架构选项、协议与安全边界；不新增 API/MCP/Go/Python 代码。

## 0. 结论

**可行，但不建议把 Python bridge 直接做成 agent 侧的 MCP server，也不建议把 go_hive 的 colony worker/tracker 语义原样搬过来。**

推荐形态：

```text
Agent (ACP/MCP host)
  └─ acp_prod MCP（已有 stdio 注入，session-scoped token）
       └─ acp_playbook_run / status / cancel / list
            └─ acp_prod runtime 内部的 PlaybookService（唯一执行者）
                 ├─ PlaybookRun / PlaybookItem 持久化
                 ├─ Python 子进程 + 行式 stdio JSON-RPC
                 └─ dispatch_turn → 现有 supervisor/turn 队列 → AgentSession
```

要点：

1. **复用 go_hive 的“桥”，不要复用它的“事实源”。** 可以复用 Python 子进程、行协议、加载/运行超时、进程组回收、concurrency/lane/deadletter、started/status/stop。不能直接复用 tracker SQL 和 colony worker；acp_prod 没有 tracker，且 ACP 的会话状态属于 agent 侧。
2. **Playbook 使用已经配置好的 Agent，不注册新的 agent 类型。** “worker”应映射为“通过 runtime 创建或复用一个 AgentSession，并投递 turn 等终态”；agent 配置（adapter/argv/permission）来自 Agent Registry，playbook 只选 `agent_key`，不能临时换二进制或改 agent 定义。
3. **MCP 只做薄控制面。** Python 不放在 `acp-mcp` 进程里执行；`acp-mcp` 的 HTTP bridge 只有 15s 超时，长 playbook 必须异步化：`run` 返回 `run_id/status=started`，agent 轮询 `status`，或由外部事件通知。
4. **Playbook 必须是管理员预装、审核、带哈希的资产。** `mcp:self` 绝不能提交 inline Python；`acp_playbook_run` 至少是 operator/admin 权限。否则等于给 agent 一个可执行任意代码、可控制其他会话的提权入口。
5. **Python 包支持按“部署时构建受管 venv + lock 文件”设计，不做运行时任意 pip install。** 这样既能用 PyPI 生态，又能复现、审计、离线部署。

## 0.1 产品定位：SDK、Playbook、Subagent 不是一回事

这个方向大方向是对的，但三者要拆开：

| 概念 | 是什么 | 不是什么 |
| --- | --- | --- |
| **Runtime SDK** | acp_prod 通过 `/v1` / MCP 暴露的会话、回合、触发器、通道等控制面能力 | 不是“把整个 runtime 进程交给 agent” |
| **Playbook** | 一段可复用、可审计的编排程序：决定先做什么、并发多少、失败怎么重试 | 不是新的执行引擎，也不是 agent 的私有 Python 运行时 |
| **Subagent** | 在 acp_prod 里通常就是一个受管的 `AgentSession`（一个 ACP agent） | ACP 没有原生的 parent/child subagent 协议；acp_prod 当前也没有会话树 |

所以更准确的说法是：

> **acp_prod 把控制面以 MCP/API 形式暴露给 agent；playbook 是 agent 可以调用的“编排资产”，它再通过 runtime 驱动一个或多个 AgentSession。**

不是：

> playbook 把 runtime “暴露”给 agent，agent 直接在 playbook 里拿到完整 SDK 任意编程。

这两者的区别是权限和可审计性：

- **安全的形态**：管理员预装 playbook；agent 只选择 `name + args`；playbook 内部调用受控的 `dispatch_turn`，不能读任意 token、不能执行任意新代码。
- **高风险的形态**：agent 每次自己写 Python / 直接拿到 operator 级 SDK；这等于把 runtime 变成远程代码执行面，需要 sandbox、审批、资源隔离，当前不建议。

还要区分“谁决定编排”：

1. **Agent 选 playbook**：agent 决定用哪个 playbook、传什么参数，playbook 决定具体并发/重试；
2. **Agent 直接调低层工具**：agent 自己决定 `session_create` / `dispatch_turn` 的顺序，这要求暴露更细的 session/turn 工具；
3. **Agent 自己的 subagent**：例如 Claude Code 内部的 subagent，acp_prod 看不到，也不能用 playbook 直接编排。

如果“subagent”指 acp_prod 里的多个 AgentSession，那么 playbook 可以驱动它们；如果指 agent 内部的 subagent，则不在 acp_prod 的可见边界内。要真正支持“父 agent 派生多个子 agent”，还需要额外的 `parent_session_id`、委派 scope、预算/深度、取消传播和结果汇总；这些当前都没有，不能只靠一个 playbook 工具补出来。

## 1. 证据口径

本文使用三种标记：

- **[F] 代码事实**：直接读源码/文档确认；没有重新跑参考仓测试。
- **[D] 设计建议**：给 acp_prod 的方案，不是当前实现。
- **[?] 未验证**：需要真实环境或原型验证。

参考仓的 Python bridge 是已经落地的实现，但它的测试结果来自参考仓自己的文档，不等同于 acp_prod 的验收结果。

## 2. go_hive 参考实现拆解

### 2.1 架构

```text
Queen / run_playbook (Go tool)
  → RunPlaybook (Go host)
      → 解析 Python 解释器
      → 写临时 bootstrap.py
      → exec python3 -u bootstrap.py
          ← init(script)
          → loaded(meta) / load_error
          → run(args, concurrency_cap)
              ← query_rows(sql)         [跨进程 RPC]
              → dispatch_one(task, ...) [跨进程 RPC]
              ← result(report)
          ← result{meta, result, logs, deadletter, dispatched}
      → 记录 playbook_runs
      → 快速路径直接返回；长跑返回 started，后台完成通知
```

关键代码：

- `go-hive/internal/playbook/python.go:24-86`：解释器解析、外部 CPython、最小环境。
- `go-hive/internal/playbook/bridge.go:32-55`：load 120s、worker 默认 600s、静默预算 900s、单行 32 MiB、stderr 64 KiB。
- `go-hive/internal/playbook/bridge.go:770-823`：跨进程只有 `query_rows` 与 `dispatch_one` 两个方法。
- `go-hive/internal/colony/playbook_tools.go:426-593`：`run_playbook` 启动、快速 grace、`started`、后台完成、status/stop。
- `go-hive/docs/playbook-python.md:147-153,236-240`：进程组、最小环境、不是安全沙箱、第三方 import 继承宿主 `sys.path`。
- `go-hive/docs/playbook-runtime-options.md:17-34`：PyPI 真复用来自宿主 CPython，不是内嵌解释器；建议 venv 隔离。

### 2.2 可借鉴的能力

| 能力 | 参考实现 | 对 acp_prod 的价值 |
| --- | --- | --- |
| 外部 Python 子进程 | 主二进制不链接 libpython、不引入 cgo | 保持 `CGO_ENABLED=0` 和单二进制 |
| 行式 stdio JSON | 一行一个对象，stdout 只走协议 | 与 ACP/JSON 生态一致，易调试 |
| 只有两个 RPC | `query_rows`、`dispatch_one` | 宿主能力面小，Python 只做编排 |
| load/run/stall 分层 | 120s load、900s 静默守护、进程组 kill | 防止死循环/桥死锁拖死 runtime |
| 快速 grace + started | 1.5s 内完成直接返回，否则后台运行 | 适配 MCP 工具调用不能长阻塞 |
| 状态/停止/列表 | `get_playbook_status` / `stop` / `list` | agent 可查询，不必靠长连接 |
| 并发/重试/退避/死信 | `converge`、`lane`、`deadletter` | 批量编排的基本可靠性 |
| 最小环境 | 不继承 provider key、`HIVE_*` | 防止凭据进入不可信脚本 |

### 2.3 不能直接照搬的部分

| 参考语义 | 为什么不能直接用于 acp_prod |
| --- | --- |
| Tracker 是唯一事实源 | acp_prod 没有 tracker；不能为 playbook 复制一套业务数据库 |
| `worker()` 派 colony worker | ACP 的会话是持久、有状态、由 agent 持有的；不是一次性 worker |
| `report_to_parent`/`schema` | acp_prod 只有 turn 输出/事件，不拥有 agent 的业务报告协议 |
| runner 无持久化、重跑靠 tracker | acp_prod 需要 run/item 账本，否则崩溃后无法判断“做到哪一行” |
| `tracker_query(sql)` | 任意 SQL 会绕过资源服务、权限与审计；acp_prod 不能给 script 这个面 |
| 信任作者是 Queen | acp_prod 的 agent 是外部进程，不能把 agent 当可信脚本作者 |

## 3. acp_prod 当前基线

### 3.1 MCP 注入

- `session/new`、`session/resume`、`session/load` 注入保留名 `acp_prod` 的 stdio MCP server；token 是 session-scoped `mcp:self`，只经 `mcpServers.env` 注入。
- `newSessionMCPFactory` 当前**只返回一个 server**：`internal/app/runtime.go:1442-1488`。
- managed/API 路径**不支持额外第三方 MCP server**；额外 server 只在 gateway 路径预留（`docs/09-config-and-mcp.md:398-440`）。
- MCP 工具由 OpenAPI 的 `x-acp-tool` 生成，没有手写第二套目录（`internal/mcp-adapter/catalog.go:11-24`）。
- 当前 25 个工具；`acp-mcp` 的 HTTP bridge 超时是 15s（`internal/mcp-transport/bridge.go:43`）。
- `acp-mcp` 自身是薄桥：每个工具调用转成对 `/v1` 的 HTTP 调用，不直接读写数据库（`cmd/acp-mcp/main.go:1-8`）。

### 3.2 权限

- `mcp:self`：只能操作自己会话的触发器、读取自己的状态、声明本会话完成；不能发消息、不能改监督策略、不能回复 escalation。
- `mcp:operator`：可管理发送器、通道、绑定、监督；修改监督策略需 Approval。
- `mcp:admin`：机制面最全，但仍不能决定审批、不能管理身份。
- 现有 MCP 工具没有“创建会话”“向任意会话发 turn”的能力；session 创建和 turn 投递在 API/runtime 侧。

### 3.3 会话模型

- `AgentSession` 是 acp_prod 的**托管句柄**；真正的会话由 agent 通过 `session/new` 创建并持有，对话/记忆在 agent 侧（`docs/02-architecture.md:99`、`docs/03-domain-model.md:164`）。
- 同一会话同一时刻只有一个 active turn；FIFO、队列有界；回合可 `waiting`（等待用户/审批），`stop_reason` 不等于业务完成。
- acp_prod 没有 skill 原语；skill 只能走文件发现、MCP prompts/resources 或 `systemPrompt`，且要能力门控（`docs/09-config-and-mcp.md:485` 附近）。

## 4. 最关键的语义差异：worker ≠ ACP turn

这是本调研最重要的设计结论。

| go_hive playbook | acp_prod 对应物 | 差异/限制 |
| --- | --- | --- |
| `worker(task, data, profile, ...)` | 向一个已有 `AgentSession` 投递 turn，或用已配置 agent 创建 session 后投递 | 会话持久、有上下文；不是一次性进程 |
| `worker` 的 `profile` | `agent_id` / 目标 session | 不能凭 prompt 选择 agent |
| `worker` 的 `skill` | `systemPrompt` 或文件发现 | ACP 没有 skill 原语 |
| `worker` 的 `schema` | `turn.output`/事件 | 没有通用的业务报告 schema；需要外部验证 |
| `report_to_parent` | turn 终态 + assistant 文本 | 不是强类型回执 |
| `tracker_query(sql)` | `PlaybookItem` 查询，或 `query_items` | 不能给任意 SQL |
| `converge(pending, dispatch)` | 对 item 账本做收敛 | 需要持久化 item 状态才能真续跑 |
| `retries`（生命周期失败） | turn 入队/执行失败可重试 | `waiting`（需人/审批）不能自动重试 |
| `lane` | 按 agent/session 限并发与速率 | per-session 仍是单 active turn |
| `deadletter` | `deadletter` + 持久 run 日志 | 可借鉴 |

**结论：**

- 一个 playbook 可以闭环 **编排执行**：每个 item 都有 turn 终态、输出、错误、deadletter。
- 它不能闭环 **业务验收**：`turn.succeeded` / `end_turn` 只表示 agent 停了，不表示业务完成。
- 因此 playbook 的完成状态应叫 `completed`（run 结束）或 `items_done`，不能叫“业务已完成”。

## 5. 四种落地方式

| 方式 | Python 在哪 | MCP 注入 | 持久化/续跑 | 权限 | 结论 |
| --- | --- | --- | --- | --- | --- |
| **A. runtime 内部 PlaybookService + 现有 acp_prod MCP** | acp_prod 启动的子进程 | 沿用现有 `acp_prod` server，新增工具 | runtime 可持久化 run/item | 与 API/审计统一 | **推荐 v1** |
| B. `acp-mcp` 进程内启动 Python | agent 侧 MCP 进程 | 现有 server 直接加工具 | 状态随 MCP 进程，agent 断开即丢 | Python 拿到 MCP token 风险高 | 不推荐 |
| C. 独立 `acp-playbook` MCP server | 独立 MCP 进程 | managed/API 当前不支持第二个 server；需改注入 | 仍要另建 runtime 状态 | 需要第二套 token/allowlist | 仅作为长期隔离方案 |
| D. gateway 外部 client 注入 | 外部 | 仅 gateway 路径 | 取决于外部 | 当前 gateway 未实现 | 当前不可用 |

### 为什么推荐 A

1. **符合 acp_prod 的“单一控制面”原则**：工具调用仍走同一 API、同一权限、同一审计 `surface=mcp`。
2. **不需要改现有 MCP 注入协议**：仍是 `acp_prod` 一个 server；只是 OpenAPI 增加 playbook 操作，`acp-mcp` 自动生成工具。
3. **长跑状态归 runtime**：MCP 进程随时可能随 agent 会话关闭；runtime 持有 run 账本，才能查询/停止/恢复。
4. **Python 不接触 agent token**：Python 只能通过宿主 RPC 请求 `dispatch_turn`；token 留在 Go 侧。
5. **可复用现有 supervisor/turn 队列**：不绕过单写点、配额、事件和审计。

### 为什么不推荐 B

- `acp-mcp` 的 HTTP 客户端是 15s 超时；playbook 不可能同步跑完。
- MCP 进程是 agent 的子进程；agent 断开/会话关闭，后台 Python 也失去归属。
- 若 Python 直接拿 `ACP_PROD_MCP_TOKEN` 调 API，等于把 session token 暴露给脚本；脚本可读环境、可外传。
- 若 Python 回调 MCP server，又需要一套额外进程内 RPC 和持久状态，复杂度不低于 A。

### 为什么不现在做 C

- managed/API 路径当前明确不支持额外 MCP server；要做就得改 `MCPServers`、token 签发、注入/恢复合并、allowlist、测试，范围大于 playbook 本身。
- 如果未来 playbook 成为高权限“工具面”，独立 server 的信任域隔离有价值；但应在 A 的边界稳定后再拆。

## 6. 推荐架构（研究方案）

```text
Agent
  │ MCP tools/call: acp_playbook_run
  ▼
acp-mcp (thin bridge, 15s)
  │ POST /v1/playbook-runs
  ▼
Playbook API (same resource/auth/audit service)
  │ create run; return 202 {run_id, status:"started"}
  ▼
PlaybookService (runtime)
  ├─ PlaybookRun / PlaybookItem store
  ├─ launch Python child (managed venv)
  │    ├─ init(script)
  │    ├─ loaded(meta)
  │    ├─ run(args)
  │    ├─ query_items(...)       [RPC]
  │    └─ dispatch_turn(...)     [RPC]
  │         └─ TurnQueue/Supervisor → AgentSession → agent
  └─ status / cancel / deadletter
```

### 6.1 运行平面与权限

- **调用者**：agent（MCP）或人/API。
- **执行者**：runtime 的 `system:playbook` 服务主体，不是调用者的 session token。
- **资源范围**：workspace + environment；默认只允许目标 session 在同一 workspace/env。
- **审计**：至少记录 `actor=agent principal`、`executor=system:playbook`、`run_id`、`item_key`、`session_id`、`turn_id`、`decision`、`result`。
- **最小权限**：`acp_playbook_run` 需要 operator/admin（或新的 `mcp:playbook` scope）；`mcp:self` 默认不可运行会控制其他会话的 playbook。
- **不自动提权**：不能因为 playbook 需要 operator 权限，就把 agent 的 token 升成 operator。

### 6.2 Agent 与 Session 的分工

先分开两个词：

- **Agent**：已经配置好的 agent 定义，例如 `claudecode`、`pi-agent`；由管理员在 `agents.json` / API 中维护，包含 adapter、argv、cwd、权限基线。Playbook **不注册新 agent，也不改 agent 定义**。
- **AgentSession**：某个 agent 的一次受管会话实例，有独立 `session_id`、workdir、权限、上下文和回合队列。

所以“利用已配置 agent 编排 session”是核心能力：

1. **复用已有 session**
   - item 里显式 `session_id`；
   - 适合同一个 agent 继续下一步，或人已经打开的会话。

2. **用已配置 agent 创建新 session**
   - item 里给 `agent_key`（如 `claudecode`、`pi-agent`）+ `workdir`；
   - runtime 通过同一资源服务走 `session/new`，创建受管 AgentSession；
   - 可配置 run 结束后 suspend/close/保留、并发上限、配额；
   - **不绕过 supervisor 直连 agent，也不注册新的 agent 定义**。

用 `dispatch_turn` 的 `target` 统一表达，不新增第三个跨进程 RPC：

```text
dispatch_turn {
  item_key,
  target: {
    session_id?: "...",       // 复用已有会话
    agent_key?: "claudecode", // 使用已配置 agent 创建/复用
    workdir?: "/abs/path",
    permission_policy?: "approve-reads"
  },
  prompt,
  timeout?
}
```

宿主行为：

- `target.session_id` 存在：校验归属、状态、权限后投 turn；
- 只有 `target.agent_key`：用该已注册 agent `ensure/new session`，再投 turn；
- 返回 `session_id`、`turn_id`、终态和 output；playbook 可把 `session_id` 传给后续 item 复用。

“Agent 协作”是显式结果传递，不是 agent 之间自动共享上下文。例如：

```python
# claudecode 实现 → pi-agent 审查 → claudecode 修
a = await dispatch_turn(
    item_key="draft",
    target={"agent_key": "claudecode", "workdir": "/workspace/feature"},
    prompt="实现这个需求并输出改动摘要",
)
b = await dispatch_turn(
    item_key="review",
    target={"agent_key": "pi-agent", "workdir": "/workspace/feature"},
    prompt=f"审查以下改动，列出必须修复的问题：\n{a['output']}",
)
c = await dispatch_turn(
    item_key="fix",
    target={"session_id": a["session_id"]},
    prompt=f"根据审查意见修复：\n{b['output']}",
)
```

注意：

- 每个 session 有自己的上下文，**不会自动共享**；上一步 output 必须显式拼进下一步 prompt，或通过共享文件/对象传递。
- 同一 session 同一时刻只有一个 active turn；并行需要不同 session。
- 不同 agent 的权限、workdir、工具能力可以不同；playbook 不能把 A 的权限借给 B。
- “父 agent 派生多个子 agent”还需要 parent/child 关系、预算、深度、取消传播和结果汇总；当前只把“多个 AgentSession 协作”作为可实现范围，不把 ACP 内部 subagent 混进来。

不建议把“每次 worker 都新建一个 ACP 会话”作为唯一实现：会话有 agent 进程、上下文、工作目录和配额成本，和 colony worker 的轻量进程不是同一量级；应允许复用，并由 playbook 明确选择。

### 6.3 等待与终态

`dispatch_turn` 不应只等 HTTP 202，而应等 turn 的可观察终态：

```json
{
  "status": "succeeded|failed|cancelled|waiting|timeout",
  "turn_id": "turn_...",
  "session_id": "sess_...",
  "stop_reason": "end_turn|...",
  "output": "...",
  "error": null
}
```

规则：

- `waiting`（等待用户/审批）→ 返回 `blocked`/`waiting`，不自动批准、不自动重试；进入 deadletter 或升级。
- `failed`/`cancelled`/超时 → 可按生命周期策略重试；不得因业务输出“看起来不对”盲目重试，避免重复副作用。
- `succeeded` 只代表回合成功；若需要业务验收，另设 `verify`/人工接受环节，不能由 playbook 自签完成。
- 停止 playbook：停止继续派发，并可选取消在飞 turn；不要把会话关闭，除非显式要求。

### 6.4 并发

- 按 run 的 `concurrency` + per-agent/per-session lane 限流。
- 同一 session 只有一个 active turn，所以同一 session 的多个 item 天然串行；要并行必须使用不同 session。
- 需纳入现有 per-turn 配额、session 数上限、队列深度；playbook 不是绕过配额的旁路。
- 建议默认 8、硬上限 32（沿用参考实现），并可配置更低。

### 6.5 完成通知：轮询是基线，注入回合是可选

参考实现会在后台 run 完成时向 Queen 会话注入一条 `[PLAYBOOK_COMPLETE]` 回合（`go-hive/internal/colony/playbook_notify.go`）。acp_prod 不应默认照搬，原因是它会占用调用会话的上下文和回合队列，可能和人的输入混在一起。

建议：

1. **v1 基线：MCP `acp_playbook_status` 轮询**
   - 不产生额外 turn，不打扰会话。
   - agent 在 `run` 返回 `started` 后自行决定何时查；适合长任务。
2. **可选：完成回合注入**
   - 新增 `TurnInput.Source="playbook"`，由 runtime 通过同一 per-session FIFO 注入一条有界通知；
   - 只在 run 的 `notify_session=true` 且调用者显式选择时启用；
   - 通知正文只含 `run_id/status/dispatched/dead_lettered/error`，不含完整业务结果；
   - 不能借通知回合绕过审批或自动继续业务；
   - 需要同步事件目录、WebUI 来源标签和审计。
3. **不建议：MCP notifications 作为唯一完成信号**
   - 不同 agent/MCP client 对 notifications 支持不一致；轮询必须始终可用。

## 7. Python bridge 协议

### 7.1 建议保留的协议骨架

沿用参考实现的“行式 JSON + 两个跨进程调用”思想，但改成语义安全的 ACP 版本：

| 方向 | 消息 | 说明 |
| --- | --- | --- |
| Host→Runner | `init {script, run_id, default_timeout, concurrency_cap}` | 只允许已安装脚本正文或已安装路径；不接受 agent 任意 inline |
| Runner→Host | `loaded {meta, runtime_version}` | 同步 load 完成；错误走 `load_error` |
| Host→Runner | `run {args}` | 开始执行 |
| Runner→Host | `query_items {status?, cursor?}` | **不是 SQL**；返回 run 的 item 账本 |
| Runner→Host | `dispatch_turn {item_key, target:{session_id?|agent_key?, workdir?}, prompt, timeout?}` | 复用已有会话或用已配置 agent 创建会话，投递 turn 并等终态 |
| Host→Runner | `{id, result}` / `{id, error}` | 请求应答 |
| Runner→Host | `result {meta,result,logs,deadletter,dispatched}` | 终态 |
| Runner→Host | `run_error {error,logs,...}` | 异常终态 |

协议约束建议直接采用参考实现：

- stdout 只允许协议 JSON；脚本 `print` 重定向到 stderr。
- 请求先登记后发送，避免快速应答丢失。
- 每行 ≤ 32 MiB；stderr 只保留尾部 64 KiB。
- load 120s；run 无总时限但有静默守护；子进程独立进程组，SIGTERM → 2s → SIGKILL。
- 子进程最小环境：不继承 `ACP_PROD_*`、provider key、MCP token、数据库路径。
- 不支持解释器时明确 `unsupported` + 0 派发，不假装成功。

### 7.2 与参考实现的差异

| 参考 | acp_prod 建议 |
| --- | --- |
| `query_rows(sql)` | `query_items`（只读 run item；无 SQL） |
| `dispatch_one(task, profile, ...)` | `dispatch_turn(item_key, session_id, prompt, ...)` |
| `worker` 返回 `report` | 返回 turn 终态 + output + stop_reason |
| tracker 事实源 | `PlaybookRun`/`PlaybookItem` 账本 |
| 脚本内 `tracker_query` | bootstrap 内 `pending()` 使用 `query_items`，可继续用 `converge` |

## 8. Python 与 PyPI

### 8.1 运行时

- 主二进制保持 `CGO_ENABLED=0`；Python 是外部进程，不链接 libpython。
- 需要 Python 3.8+；找不到时 `playbook_runtime_unavailable`，不要回落到“内嵌解释器”或假成功。
- 当前本机探测：`python3` 3.9.6，`python3 -m pip` 可用，`uv` 0.12.18。生产不能假设每台机器都有这些；app 的 doctor 应显式检查。

### 8.2 包管理

建议：

1. **部署时构建受管 venv**
   - `uv venv` 或 `python3 -m venv`，用 `uv pip sync` / `pip install -r requirements.lock`。
   - 版本锁定（hash 可选），不使用运行时 `pip install`。
   - venv 放在配置的数据目录，不放在 repo 或临时目录；升级走显式安装动作。
2. **每个 playbook 或每个环境一套依赖**
   - v1 可以一个 workspace/部署共享一个 `playbook` venv；简单但要求所有脚本依赖兼容。
   - 依赖冲突明显时，按 playbook 建独立 venv；代价是磁盘和安装时间。
3. **运行时只读**
   - Python 启动时使用该 venv 的解释器；不安装、不升级包。
   - 离线部署可在制品中预置 wheel 缓存或 venv。
4. **不要继承宿主 site-packages**
   - 参考实现的 PyPI 复用是继承宿主环境，适合本机开发，不适合产品；受管 venv 才能复现。
5. **不允许 agent 动态安装**
   - agent 只能运行已安装、已启用的 playbook；安装是管理员操作。

### 8.3 安全边界

Python 不是沙箱。需要明确写入设计：

- 可以 import 任意已安装包，可以访问网络/文件系统（视 OS 权限）；
- 因此 playbook 代码必须是受信管理员资产；
- 不给 Python 注入 ACP API token、MCP token、provider key；
- 需要真正隔离时用容器/独立低权限用户，不要宣称 Python 子进程隔离；
- 若未来允许 agent 生成 playbook，必须先有 sandbox/审批，当前不支持。

## 9. 存储：资产、注册表、运行账本三层

先给结论：**Playbook 源码不要存进 SQLite BLOB，也不要让 agent 通过 MCP 内联提交。** 推荐三层存储：

```text
playbook artifact（不可变文件）
  → playbook registry（SQLite：版本、hash、启用状态）
  → run ledger（SQLite：run / item / dispatch）
```

### 9.1 Playbook 资产放在哪里

参考 go_hive 的做法是：

```text
colonies/<colony>/playbooks/<name>.play.py   # 或 .play.json
colonies/<colony>/colony.db                  # playbook_runs 运行记录
colonies/<colony>/tracker/tracker.db         # 业务事实源
```

它的问题是：源码按名字保存，**没有不可变版本目录**；inline 脚本由工具调用直接写入；续跑依赖 tracker。这些都不适合直接用于 acp_prod。

acp_prod 建议：

```text
<playbook-root>/
  ci-fix/
    20261206.1/
      playbook.play.py          # 入口脚本
      manifest.json             # key/version/hash/runtime/target policy
      requirements.lock         # 可选的 PyPI 依赖锁
      modules/                  # 可选：本地辅助模块；首版可只允许单文件
    20261206.2/
      ...
  release-check/
    ...
```

`playbook-root` 是**管理员可写、runtime 只读**的目录：

- 默认：`.acp-prod/playbooks`（与 `.acp-prod/acp.db`、`.acp-prod/objects` 同级）。
- 部署覆盖：`--playbook-root` / `ACP_PROD_PLAYBOOK_ROOT`。
- 不建议默认塞进 `config-root`：`config-root` 为空时文件配置面会被禁用，而 playbook 资产不应随配置面一起消失。需要时可以把 `playbook-root` 指向只读挂载卷。

每个版本目录必须**不可变**：安装新版本只新增目录，不覆盖已有目录。目录名用单调版本或内容 hash；`manifest.json` 记录：

```json
{
  "key": "ci-fix",
  "version": "20261206.1",
  "entrypoint": "playbook.play.py",
  "sha256": "<source sha256>",
  "runtime": "python3.11",
  "requirements": "requirements.lock",
  "meta": {"name": "ci-fix", "concurrency": 8},
  "enabled": true,
  "target_policy": {"mode": "existing_sessions", "allow": ["sess_..."]}
}
```

约束：

- runtime 打开文件时校验 `manifest.sha256` 和文件权限；不跟随符号链接（或拒绝非常规文件）。
- 不允许 agent 写 `playbook-root`；MCP 只能看到 `key/version/description`，不能读源码。
- 大类结果、附件、完整日志放 `objects/`；不要把大对象塞进 SQLite。
- 需要本地 helper 时，整个版本目录一起做 hash；首版可以只支持单文件，避免“脚本 + 模块”的加载歧义。

### 9.2 Registry

SQLite 增加**元数据**表，不存源码正文：

```text
playbook
  key, name, current_version, enabled, created_by, approved_by, updated_at

playbook_version
  key, version, source_path, source_sha256, requirements_sha256,
  runtime_fingerprint, status, created_at, approved_at
```

- `current_version` 是启用指针；切换版本只改指针，不重写文件。
- `status`: `installed|enabled|disabled|revoked`。
- 旧版本保留，历史 run 绑定 `key + version + source_sha256`，保证可复现。
- 文件是资产事实源，DB 是注册表/索引；启动时可以做 manifest 与 DB 对账，不执行脚本。
- 不做“文件改了自动热加载源码”；文件变更应通过安装动作产生新版本。

### 9.3 Run ledger

运行状态仍建议放在同一个 SQLite 的 `playbook_run` / `playbook_item`：

- `playbook_run`：`run_id`、`key/version/source_sha256`、args、状态、dispatched、dead_lettered、结果、错误、发起者/执行者、时间。
- `playbook_item`：run 内的 item、session/turn、attempts、状态、最后错误。

这样“应用”时才不会把源码、运行状态、业务结果混在一起。

### 9.4 创建、加载、应用

| 阶段 | 动作 | 存储变化 |
| --- | --- | --- |
| **创建/安装** | 管理员在 staging 写源码/manifest/lock；校验语法、`meta`、依赖、hash；原子 rename 到 `<key>/<version>`；写 registry | 新增不可变版本目录 + registry 行；不执行 |
| **加载** | `run` 时按 `key/version` 解析版本；校验 hash/权限/venv 指纹；启动 Python bridge；`init` 后等 `loaded(meta)` | 不修改源码；失败只写 run 状态/错误 |
| **应用/运行** | 创建 run + item；Python `run(args)` 通过 `query_items` 取未完成项，通过 `dispatch_turn` 复用已有 session 或用已配置 agent 创建 session；更新 item/turn 状态 | 写 run/item/dispatch；大结果进 objects |
| **停用/回滚** | 改 `current_version` 或 `enabled=false`；不删除旧版本 | 只改 registry 指针；历史 run 保持原版本 |

**创建**不是“agent 发一段 Python 就存起来”。`acp_playbook_install` 不应出现在 MCP 目录；安装走管理员 CLI/API。**加载**不是“服务启动时把所有脚本 import 一遍”，而是每次 run 在独立子进程中 compile/exec，避免模块级代码在启动时执行。**应用**不是修改 agent 或生成第二套执行引擎，而是通过现有 turn 队列把工作投给 AgentSession。

### 9.5 为什么不放 DB / 不放 config JSON

| 方案 | 问题 |
| --- | --- |
| SQLite BLOB 存源码 | 无法 code review/diff；迁移、备份、热更新都变重；DB 与代码资产耦合 |
| 单个 `playbooks.json` 内联源码 | 配置校验与代码执行混在一起；文件巨大；难做版本和 hash |
| 只放 objects/ 内容寻址 | 适合分发/去重，但人类不可读；需要额外 manifest 映射 |
| 参考仓 `playbooks/<name>.play.py` 原地覆盖 | 运行时可能读到半写入文件；历史 run 无法固定版本 |

推荐组合是：**文件系统不可变版本目录 + SQLite registry + SQLite run ledger + objects 大结果**。

### 9.6 Python 依赖与环境

- `requirements.lock` 跟随版本目录，但 venv 不放在版本目录里。
- venv 放 `playbook-envs/<requirements_sha256>/` 或部署指定的环境目录；安装时构建，运行时不安装。
- run 启动前校验 `runtime_fingerprint`；不匹配就 `playbook_env_mismatch`，不要偷偷回落到宿主 Python。
- 这样“存储 playbook”与“存储 Python 依赖”解耦：源码可审计，环境可重建。

### 9.7 参考实现的对应关系

| go_hive | acp_prod 建议 |
| --- | --- |
| `colonies/<c>/playbooks/<name>.play.py` | `<playbook-root>/<key>/<version>/playbook.play.py` |
| inline `playbook` 参数 | 不提供给 agent；仅管理员安装 |
| `playbook_name` 按名解析 | `key + version` 解析；registry 指针选 current |
| `colony.db` 的 `playbook_runs` | SQLite `playbook_run` + `playbook_item` |
| tracker 作为续跑事实源 | item ledger；无任意 SQL |
| 宿主 site-packages | 受管 venv + lock |

## 10. 安全与权限模型

### 10.1 威胁

1. **Agent 提交任意 Python** → 任意代码执行、读文件、访问网络、拿 token。
2. **Agent 用 playbook 控制其他会话** → 跨会话读写、越权。
3. **Python 读取环境变量** → token/密钥泄露。
4. **任意 SQL** → 绕过资源服务、权限、审计。
5. **重复副作用** → 重试/重跑造成重复发消息、重复写外部系统。
6. **长跑/死循环** → 拖死 runtime。
7. **MCP 调用超时** → agent 以为失败但后台仍在运行。

### 10.2 建议控制

- 安装：仅管理员 API/CLI；保存脚本、版本、sha256、依赖 lock、审批人。
- 运行：仅 operator/admin 或新 `mcp:playbook` scope；`mcp:self` 只能查询自己发起的只读状态（如果允许）。
- 目标：显式 session allowlist 或同 workspace/env 选择器；禁止跨租户、禁止隐式“全部会话”。
- 凭据：Python 环境无 ACP token；host RPC 不传 token；审计中不记录脚本敏感参数。
- 资源：进程组、load/stall、行大小、stderr、并发、队列配额、turn 配额。
- 失败：`waiting` 不自动批准；`failed` 只按生命周期重试；重试使用幂等键。
- 审计：run/item/turn/session 关联；记录 actor/executor、工具名、决策、结果摘要。

## 11. MCP / API 面建议

### 11.1 MCP 工具（建议）

| 工具 | scope | 风险 | 说明 |
| --- | --- | --- | --- |
| `acp_playbook_list` | self | read | 列出可用 playbook；只返回元数据，不返回源码 |
| `acp_playbook_get` | self | read | 某个 playbook 的元数据/版本 |
| `acp_playbook_run` | operator/admin | high | 启动已安装 playbook；参数 name/version/args/idempotency_key |
| `acp_playbook_status` | self/owner | read | 查 run 状态、dispatched、deadletter、日志尾 |
| `acp_playbook_cancel` | operator/owner | medium | 停止继续派发；可选取消在飞 turn |
| `acp_playbook_list_runs` | operator | read | 工作区运行历史 |

明确**不暴露**：

- `acp_playbook_install` / 任意源码上传
- `acp_playbook_exec` / raw Python
- `acp_playbook_query_sql`
- 审批决定 / escalation reply

### 11.2 API

建议最小端点：

- `GET /v1/playbooks`
- `GET /v1/playbooks/{key}`
- `POST /v1/playbooks/{key}/runs`
- `GET /v1/playbook-runs/{run_id}`
- `POST /v1/playbook-runs/{run_id}/cancel`
- `GET /v1/playbook-runs`

安装/更新/禁用属于管理员 API 或 CLI，不进入 MCP。

### 11.3 异步契约

- `POST .../runs` 返回 `202 {run_id, status:"started"}`，不等待 Python 完成。
- `status` 返回当前阶段、dispatched、dead_lettered、日志尾、结果（如果完成）。
- `cancel` 幂等；已终态返回当前状态。
- MCP `tools/call` 不依赖 15s 以上的长连接；agent 通过 status 轮询或外部事件获得完成。
- 若未来支持 MCP notifications，可作为优化，不作为 v1 正确性的前提。

## 12. 如果批准实施：建议阶段（非本轮动作）

| 阶段 | 内容 | 验收重点 |
| --- | --- | --- |
| P0 | 决策与契约 | 明确信任模型、scope、目标 session 策略、续跑要求 |
| P1 | Python bridge | 真实 Python 3.9/3.14；load 失败/死循环/桥停摆；最小 env；进程组回收 |
| P2 | run/item 账本 | 幂等、崩溃恢复、重跑只做 pending、deadletter |
| P3 | session 编排 | 真实 claude/pi agent 的两会话并发、单会话串行、waiting/审批不自动过 |
| P4 | MCP/API | 工具生成、scope 过滤、202/status/cancel、15s 不超时、审计 `surface=mcp` |
| P5 | 真实 E2E | 两个真实 agent、真实 PyPI 包、失败/取消/重启；独立验收 |

注意：P1 可以只做 bridge，不需要先接 MCP；这样能先把“能不能跑”与“权限面”分开验证。

## 13. 开放决策

在实施前必须由产品/架构明确：

1. **playbook 作者是谁？** 仅管理员，还是 agent 也能提交？本报告建议仅管理员。
2. **Playbook 是否允许用已配置 agent 创建新 session？** 建议允许，但必须限制 agent_key、并发、配额和生命周期；不允许注册新 agent。
3. **是否需要跨重启续跑？** 如果需要，就必须接受 run/item 账本；否则只能做 v0。
4. **PyPI 依赖是部署时锁定，还是允许运行时安装？** 建议部署时锁定。
5. **MCP 工具给谁？** 建议 operator/admin 才能 run；`mcp:self` 默认只读或不可见。
6. **同 server 还是独立 `acp-playbook` server？** 建议 v1 同 server；未来按信任域拆。
7. **`turn.succeeded` 后是否需要业务验收？** 如果需要，playbook 只能做到执行完成，业务验收要另建流程。

## 14. 明确不做

- 不把 Python bridge 放进 `acp-mcp` 进程。
- 不让 `mcp:self` 提交 inline Python 或安装包。
- 不复制 tracker 的任意 SQL 面。
- 不把 `worker`、`report_to_parent`、`schema` 原样移植。
- 不声称 `turn.completed` 等于业务完成。
- 不在当前 gateway 未实现的前提下设计“gateway 注入 playbook”。
- 不在没有真实 E2E 的情况下宣布 playbook 已交付。

## 15. 代码索引

### 参考仓

- `go-hive/internal/playbook/bridge.go`
- `go-hive/internal/playbook/python.go`
- `go-hive/internal/playbook/python_bootstrap.py`
- `go-hive/internal/colony/playbook_tools.go`
- `go-hive/internal/colony/colony_db.go`
- `go-hive/docs/playbook-python.md`
- `go-hive/docs/playbook-runtime-options.md`
- `go-hive/docs/playbook-primitives.html`
- `hive_docs/07-skills-and-playbooks.md`

### acp_prod

- `internal/app/runtime.go`（`newSessionMCPFactory`，当前只注入一个 `acp_prod` server）
- `internal/supervisor/supervisor.go`（`MCPServers` 注入点、session/new、resume）
- `internal/mcp-adapter/catalog.go`（OpenAPI `x-acp-tool` 生成）
- `internal/mcp-transport/bridge.go`（15s HTTP bridge）
- `cmd/acp-mcp/main.go`（薄 MCP server）
- `contracts/openapi.yaml`（`x-acp-tool`）
- `contracts/mcp-tool-catalog.md`（25 工具目录）
- `docs/09-config-and-mcp.md`（注入清单、scope、skill 边界）
- `docs/02-architecture.md`、`docs/03-domain-model.md`（会话所有权）
- `docs/18-acceptance-checklist.md`（gateway 未实现、MCP 基线）

## 16. 过程本体落点

已落盘为 `modeling/ontology` 的设计切片（`make model` / `make model-check` 校验通过）：

| 元素 | ID | 作用 |
| --- | --- | --- |
| 过程 | `P-PLAYBOOK` | run 创建、版本/环境校验、Python 加载、汇总与取消 |
| 过程 | `P-PLAYBOOK-DISPATCH` | 单个 item 复用已有 Session 或用已配置 Agent 创建 Session，投 turn、等终态 |
| 状态机 | `SM-PLAYBOOK-RUN` | queued → loading → running → completed/failed/stopped/unsupported |
| 状态机 | `SM-PLAYBOOK-ITEM` | pending → dispatched → succeeded/failed/waiting/deadletter |
| 类 | `Playbook` / `PlaybookVersion` / `PlaybookRun` / `PlaybookItem` | 资产、版本、run、item 账本 |
| 不变量 | `M8`–`M11` | 无第二执行引擎、run 终态≠业务完成、源码管理员安装、只用已配置 Agent |

查看：

```text
modeling/dist/index.html
modeling/dist/ontology.json
modeling/ontology/process/processes.yaml
modeling/ontology/process/state-machines.yaml
```

这 4 个类、2 条过程、2 台状态机和 4 条不变量是**设计提案**，`requirements: []`，尚未进入 PRD/FR 注册表，不计入已交付 FR；不得据此宣称 Playbook 已实现。
