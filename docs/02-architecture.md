---
type: Architecture
title: "02 · 总体架构"
description: "总体架构、常驻 ACP 监督器、事件总线与部署拓扑"
tags: [architecture]
status: stable
---

# 02 · 总体架构

本文记录 v1 基线。单机管理 10 万个 Agent、自主推进、成本控制与升级策略见 [Fleet 五年架构决策草案](../features/fleet/architecture.md)。

## 1. 分层

```mermaid
flowchart TB
    subgraph Surface["接入面"]
        TUI["TUI 控制面<br/>Claude Code / Codex / Pi"]
        CLI["CLI<br/>acp-prod"]
        API["Control Plane API<br/>/v1"]
        RT["实时通道<br/>WebSocket（主）/ SSE（降级）"]
        HOOK["Webhook Ingress<br/>/hooks/{key}"]
        ACPGW["ACP 网关<br/>/acp/agents/{key}<br/>（每 agent 一端点）"]
    end

    subgraph Control["控制面"]
        RES["资源服务<br/>agents / sessions / triggers / webhooks<br/>senders / channels / supervision"]
        AUTH["认证与授权<br/>API key / session / scopes"]
        EVT["事件流投影<br/>WS 主 / SSE 降级"]
    end

    subgraph Runtime["运行时（可水平扩展）"]
        SUP["ACP Supervisor<br/>常驻进程"]
        SCH["Scheduler<br/>timer"]
        CH["Channel Host<br/>内置/源码/进程模块"]
        SND["Sender Worker<br/>SMTP / ESP"]
        SEN["Supervision Evaluator<br/>park 检测 + 分类"]
        NOT["Notifier<br/>callback / email / channel / inbox"]
    end

    subgraph Data["持久化"]
        PG[("SQLite（单机）<br/>资源 + 事件 + outbox<br/>规模化：Postgres")]
        OBJ[("对象存储<br/>转录 / 附件 / 审计")]
        FS[("本地工作区<br/>agent cwd")]
    end

    TUI --> AUTH --> RES
    CLI --> AUTH
    API --> AUTH
    RT --> AUTH
    HOOK --> RES
    TUI -.->|ACP 协议| ACPGW
    ACPGW --> AUTH
    ACPGW --> SUP
    RES --> PG
    EVT --> PG
    RES --> SUP
    SCH --> SUP
    CH --> SUP
    SEN --> SUP
    SEN --> NOT
    NOT --> SND
    NOT --> CH
    NOT --> PG
    SUP --> FS
    SUP --> PG
    SUP --> OBJ
    SND --> PG
    CH --> PG
```

原则：**控制面可无状态多副本；运行时按会话粘性；所有跨进程协作走数据库或队列，不走内存共享。** 接入面有两种客户端形态：**API 客户端**（TUI 经 `/v1` + WS/SSE，`managed` 会话）与 **ACP 客户端**（TUI/IDE 经 **ACP 网关**，`gateway` 会话）；二者收敛到同一资源服务与同一个 ACP Supervisor，不是两套实现（§3.7）。

产品核心是无自带 UI 的 headless 运行时（harness as a service）：同一个 agent 内核既可以在用户的 TUI（Claude Code / Codex / Pi-Agent）里交互运行，也可以被本运行时以常驻会话方式托管，并通过 `/v1` 暴露为服务。交付形态 `app` 把 runtime、内嵌 WebUI 与 CLI 集成为单一二进制、同源进程；运行时**不自研引擎**，也不设特权界面，TUI、WebUI、SDK、第三方都只是同一个 API 的客户端。

## 2. 组件职责

| 组件 | 负责 | 不负责 |
| --- | --- | --- |
| **TUI / API 客户端（外部）** | 人在 Claude Code / Codex / Pi 里通过 API 与 JSON 配置完成会话、触发器/Webhook/发件器/通道/升级/审批的管理与查看 | 自带 UI、直接访问数据库、直接驱动 agent 进程 |
| **Control Plane API** | 鉴权、资源 CRUD、策略校验、幂等、审计、事件查询 | 长时间执行、平台协议 |
| **Webhook Ingress** | 公网入口、签名校验、去重、限流、投递持久化、202 | 理解业务 payload、调度会话 |
| **ACP 网关** | 对外终止外部 ACP client（`initialize` / `session/new\|load\|resume` / `session/prompt`）、传输层认证（Bearer / mTLS）映射 `workspace + environment + scopes`、每 agent 一端点、把外部 client 的 `mcpServers`/`cwd` 与 acp_prod MCP 合并归一化；对内作为唯一 client 连真实 acp-server | 自带 UI、创建会话（会话由 agent 持有）、暴露 fs/terminal/审批决定 |
| **Scheduler** | 计算 `next_run_at`、抢占执行、注入回合、missed 处理 | 执行 agent |
| **Config Reconciler** | 监听/解析/校验 JSON 定义，diff、apply、回写、冲突检测 | 运行时记录、执行 agent |
| **MCP Server** | 把资源能力以 MCP 工具暴露给 ACP agent；scope 与审计 | 业务逻辑、直接读写数据库 |
| **ACP Supervisor** | 常驻进程生命周期、ACP 会话、回合队列、事件归一、权限（**禁用 fs/terminal 客户端方法与 ACP 认证方法**） | 业务语义、通知 |
| **Channel Host** | 模块生命周期（builtin/source/process）、入站归一、出站有序投递、背压 | 平台鉴权细节（归模块） |
| **Sender Worker** | 配额预留、抑制检查、投递、发送日志、退信处理 | 营销 campaign、模板设计器 |
| **Supervision Evaluator** | park 检测、确定性规则、分类器、升级创建 | 通知投递（交给 Notifier） |
| **Notifier** | 按策略选择通知通道并投递、线程锚点、回执 | 判定是否需要升级 |
| **EventLog** | 追加事件、游标、WS/SSE 投影、保留策略 | 业务真相、重试 |
| **Outbox Dispatcher** | 把状态变更可靠地转成外部回调 | 业务处理 |

## 3. 常驻 ACP 监督器（核心）

### 3.1 进程模型

- **一个 AgentSession 对应一个 ACP agent 子进程**（常驻），由某个 runtime worker 独占。同一个会话同一时刻只有一个 supervisor 持有者。
- 进程通过 **stdin/stdout 的 NDJSON JSON-RPC** 通信；stderr 只做有界日志。
- **会话状态归 agent**：AgentSession 是托管句柄，`acp_session_id` 指向 agent 内部会话，对话/记忆在 agent 侧；acp_prod 持久化托管关系、生命周期、事件。进程回收后靠 `session/resume` 接回（§3.3），失败明确报错、不静默新建。声明式来源为 `sessions.json`（[14](14-config-reference.md)）。
- 每个会话一个 **FIFO 回合队列**；同一时刻只有一个 active turn；队列深度可配置（默认 32），超限返回 `429 queue_full`。
- 进程启动使用 **argv 数组**，不经过 shell；可执行文件只能来自 Agent Registry 或工作区管理员配置。

```mermaid
stateDiagram-v2
    [*] --> provisioning: session/new 请求（managed）或网关接管（gateway）
    provisioning --> idle: initialize + session/new|resume 成功
    provisioning --> failed: 握手失败 / 版本不符
    idle --> running: turn 入队并被领取
    running --> idle: turn 成功结束
    running --> waiting: turn 以 ask_user / 等待回复结束
    running --> failed: agent 崩溃 / 超时 / 不可恢复错误
    waiting --> running: 收到 client input / channel reply / approval
    idle --> suspended: idle_ttl 到期，进程回收
    waiting --> suspended: idle_ttl 到期（保留 escalation）
    suspended --> provisioning: 下次输入触发 resume
    failed --> provisioning: 显式 retry 或下一次输入
    idle --> closed: DELETE session
    waiting --> closed: DELETE session
    failed --> closed: DELETE session
    suspended --> closed: DELETE session
```

### 3.2 常驻与回收

| 参数 | 默认 | 说明 |
| --- | --- | --- |
| `idle_ttl` | 15 min | 空闲多久后回收进程；会话记录/句柄保留，可 resume（底层对话状态在 agent 侧） |
| `max_lifetime` | 12 h | 最长存活；到期在回合间重建，防止内存/上下文无限增长 |
| `max_resident_sessions` | 按节点配置 | 超过后按 LRU 淘汰空闲会话 |
| `max_queue_depth` | 32 | 会话级队列上限 |
| `turn_timeout` | 30 min | 单回合上限；到点 `session/cancel`，宽限后杀进程组 |
| `cancel_grace` | 5 s | cancel 后等待 stop reason 的时间 |
| `initialize_timeout` | 15 s | ACP 握手 |
| `session_setup_timeout` | 30 s | `session/new\|resume\|load` |
| `crash_backoff` | 1s → 2s → 4s … 60s | 同一会话连续崩溃的退避上限 |

回收不是“删除会话”：回收只是结束进程；会话记录、事件、升级、绑定、触发器都保留，下一次输入走 resume。

Supervisor 也是内嵌异常识别的数据源：它为每个回合记录首内容增量时间与整回合耗时，并在回合结束时计算归一化输出去重指纹；命中阈值即发布 `anomaly.*` 事件（见 docs/05 §5.3.1），供 Sentinel 作确定性动作。这类检测用计时器与相似度，不调用 LLM。

### 3.3 恢复语义

1. **优先 `session/resume`**（v1、v2 皆支持，可用 `replayFrom` 控制回放；agent 声明 `sessionCapabilities.resume`）。
2. 仅当 agent 不支持 resume 时，回退 `session/load` + `loadSession`（**仅 v1**；v2 已移除 `session/load`）。
3. 两者都不可用：**明确失败**，绝不静默新建一个“看起来一样”的会话。
4. 恢复失败时，会话进入 `failed`，事件 `session.resume_failed`，API 可见；不会吞掉用户的输入。

### 3.4 回合管线

```mermaid
sequenceDiagram
    participant C as TUI / API Client
    participant A as API
    participant DB as 存储 (SQLite/Postgres)
    participant S as Supervisor
    participant G as ACP Agent
    participant E as EventLog

    C->>A: POST /v1/sessions/{id}/turns (Idempotency-Key)
    A->>A: 鉴权 / 会话状态 / 队列余量
    A->>DB: INSERT turn(status=queued) + outbox(event)
    A-->>C: 202 {turn_id, status:queued}
    S->>DB: 领取 queued turn (SKIP LOCKED)
    S->>G: session/prompt
    G-->>S: session/update* (text/tool/plan/usage)
    S->>E: append events (seq)
    E-->>C: WS/SSE turn.started / output.delta / ...
    G-->>S: prompt response (stopReason)
    S->>DB: UPDATE turn(status=succeeded)
    S->>E: turn.completed
    E-->>C: WS/SSE turn.completed
```

关键点：

- **202 只表示入队成功**，不表示完成；结果通过 WS/SSE、查询或回调获得。
- 同一 `Idempotency-Key` 在 24h 内重复提交，返回同一个 turn，不重复执行。
- 回合事件按 `seq` 单调；客户端断线可用 `Last-Event-ID` 续传。
- 回合结束后才会领取下一条；取消会终止当前回合并保留队列中其余条目。

### 3.5 权限与回调

- agent 的 `session/request_permission` 变成一条 **Approval** 资源（`kind=permission`），事件推给 API 订阅者。
- 默认策略 `approve-reads`：读类自动批准，写/执行类进入审批；非交互无人值守默认 `deny`。
- 审批超时（默认 5 min）按 `deny` 处理；取消/回合结束会撤销未决审批，迟到的批准不能授权新操作。
- **禁用全部 `fs/*` 与 `terminal/*` 客户端方法**：不声明 `fs.*` / `terminal` 能力，Agent→Client 请求一律返回 `-32601`（见 [10 §7](10-acp-capabilities.md)、[08 ADR-023](08-risks-and-decisions.md)）；agent 的文件与命令操作由它自己的工具执行，Runtime 不做执行面、不做 root set 约束。
- **禁用 ACP 认证方法**（`authenticate` / `auth/login` / `logout` / `auth/logout`）：不声明 `auth.terminal`；凭据经 env / `secret_ref` 注入（见 [08 ADR-024](08-risks-and-decisions.md)）。不认证就无法工作的 agent 握手后明确失败，不回退到协议认证。
- **明确不宣称沙箱**：ACP 只约束 `session/request_permission` 审批边界（我们不提供 fs/terminal 回调）；agent 自己的工具仍按它自己的权限运行。

### 3.6 失败域

| 失败 | 影响 | 处理 |
| --- | --- | --- |
| agent 进程崩溃 | 当前回合失败；会话进入 `failed` | 事件 + 退避；下一次输入尝试 resume |
| supervisor 节点宕机 | 该节点所有会话不可用 | 租约过期后其他节点可接管；resume 失败则明确报错 |
| 数据库不可用 | API 与事件写入失败 | 快速失败；supervisor 进入只读/退避，不丢本地队列（内存队列有上限） |
| SSE 客户端慢 | 仅影响该客户端 | 有界缓冲溢出 → `resync` 事件 + 断开 |
| Webhook 洪峰 | Ingress 压力 | 每 endpoint 限流 + 队列；超出返回 429，不丢已接收投递 |

### 3.7 接入模式：managed 与 ACP 网关

ACP 是 **1 Client ↔ 1 Agent** 的有状态连接，协议**没有“多客户端接管同一会话”或“导入会话”**（[10 §14.2](10-acp-capabilities.md)）。因此，要让外部 ACP Client（TUI / IDE）自己创建并维护会话、又由 acp_prod 托管，acp_prod 必须**位于连接路径上做双角色代理**——对外是 ACP server（接收外部 client 的 `initialize` / `session/new|load|resume` / `session/prompt` / `session/update`），对内是 ACP client（连真实 acp-server）。**不能**“外部直连 acp-server 再把手里的会话交给 acp_prod”：第二条连接无法接管同一会话，只能 resume 一个已有 `sessionId`，且会与外部连接争抢 1:1 连接。

```mermaid
sequenceDiagram
    participant X as 外部 ACP Client
    participant G as acp_prod ACP 网关
    participant R as 资源服务与监督器
    participant A as acp-server agent
    X->>G: initialize + session/new
    G->>R: 认证映射 workspace、登记托管句柄
    G->>A: initialize + session/new
    A-->>G: acp_session_id
    G-->>X: sessionId
    X->>G: session/prompt
    G->>R: 入同一 per-session FIFO 队列
    R->>A: session/prompt
    A-->>R: session/update 流
    R-->>G: 归一事件
    G-->>X: session/update 流
```

**`Agent.access_mode`（默认 `managed`）**：

| 模式 | 会话由谁发起 `session/new` | 声明式来源 | 寻址方式 | 典型用途 |
| --- | --- | --- | --- | --- |
| `managed` | acp_prod 作为唯一 client 向 agent 发起 | `sessions.json`（[14 §1](14-config-reference.md)） | 按会话 `key` | trigger / webhook / channel / API 驱动的常驻会话 |
| `gateway` | 外部 ACP client 经网关发起；acp_prod 透传并托管 | 无（运行时产生，不入文件） | 按 `id`（也可经 API/事件访问） | 人在 TUI / IDE 里直接对话，仍获得监督、事件、审计、权限策略 |
| `both` | 两者皆可 | `sessions.json` 仍只声明 managed 会话 | 两者 | 同一 agent 既被自动化驱动又被人工 IDE 使用 |

**agent 在连接层选定**：ACP 的 `initialize` / `session/new` **没有 agent 字段**——标准 ACP 就是"一条连接对一个 agent"，agent 由客户端**连的是哪个进程/端点**决定，而不是握手参数。因此网关上**每个 agent 一个端点**：

- **stdio**：每个后端 agent 一个绑定到该 agent 的网关进程；客户端像在 `claude-acp` / `codex-acp` 之间选那样，在客户端配置里把不同后端配成不同 "agent 条目"，各自拉起各自的网关进程。
- **HTTP（v2 `http` 传输）**：按 agent 路由（如 `/acp/agents/{agent_key}` 或按子域），并校验 token scope 含此 agent；越权 404。
- 客户端**不能**用报文里的 `cwd` / `mcpServers` 等字段"挑"后端 agent——这些字段由网关按所选 agent 归一化后再转给真正的 acp-server。managed/API 路径则不同：`POST /v1/sessions` 的 body 里用 `agent_id` 直接指定。

**收敛与不变量**（两种模式**不**是两套实现）：

- 两种模式都产出同一个 **AgentSession 托管句柄**（`mode=managed|gateway`，见 [03 §3](03-domain-model.md)），**acp_prod 从不创建会话**——它只请求或代理 `session/new`，会话始终由 agent 创建并持有（§3.1）。
- **MCP 注入在三条路径上一致**：managed（含 API `POST /v1/sessions`，二者是同一条 reconciler → supervisor 路径）与 gateway 都**向真正的 acp-server 的 `session/new` / `session/resume` `mcpServers` 注入 acp_prod 自身的 MCP server**（stdio + 会话级 scoped token，见 [09 §5.2.1](09-config-and-mcp.md)、§5.1.4）。差别只在入口：gateway 的 `session/new` 由外部 client 发起，acp_prod 把它带来的 `mcpServers`/`cwd` **与自己的 `acp_prod` MCP 合并、按所选 agent 归一化**后转给 acp-server（外部 client 不能借这些字段选中后端 agent，见上文）；合并**不替换** acp_prod MCP，重名 server 由网关拒绝（422 `mcp_server_name_conflict`），`resume` 时按“完整集合”语义重新注入（[10 §8](10-acp-capabilities.md)）。API 的 `POST /v1/sessions` 与 managed 完全等价，没有第二套注入逻辑。
- 外部 client 的 `session/prompt` 与 API / trigger / webhook / channel 注入的回合**共用同一条 per-session FIFO 队列**（§3.1）与同一事件日志、审计（`surface=runtime` / `surface=acp-gateway`）；不另开执行路径，仍是单一执行原语（[05 §1](05-mechanisms.md)）。
- **client-of-record**：对 agent 只保留一条内部 client 连接。外部连接断开会话仍托管（`idle`，进程按 `idle_ttl` 回收），重连接走 `session/load|resume`；agent 不支持 resume 时**明确报错**，不静默新建（§3.3）。
- **外部认证 → 租户**：网关在传输层认证（Bearer / mTLS），映射到 `workspace + environment + scopes`；只能对作用域内的 agent 发起 `session/new`，越权返回 404 不泄露存在性（[12 §8](12-access-plane.md)）。
- **安全**：网关是**可选入口**，仅当 agent `access_mode` 含 `gateway` 时开启；不向外部暴露 fs / terminal / 审批决定；外部文本仍是**不可信数据**（[10 §15](10-acp-capabilities.md)）。

**部署与使用（runbook）**：

1. **声明可接入的 agent**：在 `agents.json` 把目标 agent 的 `access_mode` 设为 `gateway` 或 `both`（默认 `managed`，[14 §3.2](14-config-reference.md)）。未声明的 agent 不暴露网关端点（404，不泄露存在性）。
2. **选传输并开启**：
   - **HTTP**：给运行中的 runtime 设 `ACP_PROD_GATEWAY_ADDR`（如 `127.0.0.1:8081`），即在该地址按 `/acp/agents/{agent_key}` 暴露；不设则 HTTP 网关整体关闭（[14 §13.6](14-config-reference.md)）。可选 mTLS：`ACP_PROD_GATEWAY_MTLS_CA`。
   - **stdio**：不需要监听地址；由 TUI/IDE 作为“agent 条目”拉起 `acp-prod gateway`（见下）。
3. **客户端配置**（stdio，TUI/IDE 的 agent 条目）：每个后端 agent 一条，命令都是 `acp-prod gateway`，用 `--agent` 选后端；凭据走 profile/keychain 或 `ACP_PROD_TOKEN`：

```json
{
  "agents": {
    "acme/claude": {
      "command": "acp-prod",
      "args": ["gateway", "--agent", "claude", "--api", "http://127.0.0.1:8080"],
      "env": { "ACP_PROD_PROFILE": "acme-prod" }
    },
    "acme/codex": {
      "command": "acp-prod",
      "args": ["gateway", "--agent", "codex", "--api", "http://127.0.0.1:8080"],
      "env": { "ACP_PROD_PROFILE": "acme-prod" }
    }
  }
}
```

`acp-prod gateway` 只是 **stdio ↔ runtime 的 ACP 桥**（transport 前端）：它把外部 client 的 `initialize` / `session/new|load|resume` / `session/prompt` 认证后转给 runtime；**真正的 ACP client 连接、会话、执行仍在 runtime 内**（client-of-record），不另起一条执行路径。HTTP 场景由 client 直接连 `/acp/agents/{agent_key}`，`Authorization: Bearer <api_key>`（或 mTLS）。

**认证与 scope**：token 必须绑定同一 `workspace + environment`，且含目标 agent 的 `session:new` / `session:prompt`；越权 404（[12 §8](12-access-plane.md)）。外部 client 不能借 `cwd` / `mcpServers` 选后端 agent（上文），也不能拿到 fs / terminal / 审批决定。

**一次典型对话**：client `initialize` + `session/new` → runtime 登记一个 `mode=gateway` 的 AgentSession（`id=sess_...`、`key` 自动生成、不入文件），并向真实 acp-server 请求/代理 `session/new` → 人的 `session/prompt` 与 API / trigger / channel 注入的回合进同一 per-session FIFO → 事件经网关回流给 client，同时写入 `surface=acp-gateway` 的事件日志（可经 `/v1` 查、经 WS/SSE 订阅）。

**寻址与自动化**：gateway 会话**按 `id` 寻址**（也可经 API / 事件查看）。trigger / sender / binding 按会话 `key` 引用；gateway 会话的 `key` 是运行时自动生成、不入 `sessions.json`，因此**不能被声明式 trigger（`target.kind=session` + `target.session=<key>`）按 key 定向**（[14 §6](14-config-reference.md)）。既要人工 IDE 对话、又要被自动化按 key 驱动时，用 `access_mode=both` 并在 `sessions.json` 声明该 managed 会话以获得稳定 `key`；人工侧经网关 `session/resume` 接同一 `sessionId`（agent 须支持 resume，否则明确报错，§3.3）。

**关闭与降级**：`access_mode` 不含 `gateway` → 该 agent 网关端点 404；`ACP_PROD_GATEWAY_ADDR` 未设 → HTTP 网关关闭（stdio 前端仍可启动，但同样只放行 `access_mode` 含 `gateway` 的 agent）；外部连接断开会话仍托管为 `idle`，按 `idle_ttl` 回收，重连走 `session/load|resume`。

## 4. 事件总线与 outbox

### 4.1 两层

- **EventLog（事实型信号）**：追加写，按 workspace 全局 `seq`；每会话有连续子序列；保留 30 天（可配置）。用于 WS/SSE、审计、回放、调试。
- **Outbox（可靠外发）**：与资源状态变更同事务写入；dispatcher 至少一次投递到客户回调，失败指数退避，进入死信后可查看/重放（webhook/message/event subscription 均有各自 replay）。

```mermaid
flowchart LR
    TX["资源事务<br/>UPDATE turn + INSERT event + INSERT outbox"] --> PG[("SQLite / Postgres")]
    PG --> SSE["WS/SSE 投影"]
    PG --> DISP["Outbox Dispatcher"]
    DISP -->|signed POST| CB["客户回调 URL"]
    DISP -->|失败| DLQ["死信 + 手动重放"]
```

### 4.2 语义

- **至少一次**，不是恰好一次。消费者按 `event_id` 去重。
- 顺序：同一 `session_id` 内按 `seq` 有序；跨会话不保证全局顺序。
- 事件是信号，不是业务真相：会话状态、回合状态、升级状态、发送状态都在各自资源表里；事件丢失不影响正确性，只影响实时性。
- 事件不携带凭证、完整环境变量或未脱敏的 agent 原始输出；原文放对象存储，事件里放引用和摘要。

### 4.3 与 ACP loop 的隔离

Event bus 与 ACP agent loop **必须隔离**，但 v1 用**进程 + goroutine + 有界队列**隔离，不引入独立 broker 或消息中间件。三层边界：

| 层 | 隔离方式 | 失败/慢时的行为 |
| --- | --- | --- |
| 进程 | ACP agent 是外部进程（stdio JSON-RPC），不在 runtime 进程内；event bus 只在 runtime 内 | agent 崩溃/挂死不影响 event bus；supervisor 退避重启或回收 |
| 执行 | 每会话独立的 reader/writer pump 与回合队列；事件归一、持久化、SSE 投影、outbox、scheduler、evaluator 各在自己的 goroutine 池 | 慢 SSE / 慢 DB 不阻塞 webhook ingress，也不阻塞 agent 读泵 |
| 背压 | 每会话事件缓冲、每 SSE 客户端缓冲、outbox、ingress 限流全部有界；溢出行为显式（暂停读 / `resync` / 429 / 丢旧 + 缺口事件） | 队列满时向上游施加背压或丢弃最旧，绝不无界增长 |

关键不变量：

- **ingress 永不等待 agent**：webhook 只做到“验签 → 持久化 delivery → 入队 → 202”（§6），agent 回合异步执行（§3.4）。
- **event bus 不是业务真相**：事件丢失只影响实时性；会话/回合/升级/发送状态在资源表，可从状态重新投影。
- **单向依赖**：event bus 不回调 agent loop；agent 输出经 supervisor 归一后单向写入事件，禁止让事件消费者直接驱动 agent 进程。
- **单写者**：SQLite 只有一个写 actor（`BEGIN IMMEDIATE` 串行），agent I/O 不在 DB 关键路径上；规模化换 Postgres 时保持同一隔离边界，再按需加 NATS/Redis 做 fanout 加速（仍非事实源）。

不隔离的代价：一个卡住的 agent 会把共享读泵或事件消费者拖死，webhook p99 与 SSE 稳定性一起崩塌；一个慢消费者会把内存打爆。过度隔离的代价：v1 引入 broker 增加部署与一致性负担，违背单机零依赖基线。因此选择“逻辑隔离、单一进程、持久 outbox”，而不是“物理拆分微服务”。

实时投影的接入面（WebSocket 主通道、SSE 降级、有界缓冲与 `resync`）见 [12-access-plane.md §3](12-access-plane.md)；事件/outbox 的数据流图见 [13-cfg-dfg.md §16](13-cfg-dfg.md)。

## 5. Scheduler

- 每个启用中的 Trigger 有一行 `next_run_at`。
- 调度循环用 `SELECT ... FOR UPDATE SKIP LOCKED` 抢占到期行（单机 SQLite 用事务 + 租约列抢占，单写者），计算下一次时间，写入队列/注入回合。
- **cron 统一 UTC**（与 Hive 一致）；`timezone` 字段仅用于展示与“人类可读的下次时间”，实际计算仍以 UTC 为准，避免夏令时歧义。
- **一次性时间调度**：`at`（RFC 3339 UTC 到秒）直接作为 `next_run_at`，创建/更新时必须是未来时间（启动对账遇到已过去的 `at` 按 `misfire_policy` 处理）；`delay`（`1s–365d`）在提交时物化为 `next_run_at = scheduled_for = now(UTC) + delay`，截到秒，**重启与重复 apply 不重算**。两者隐含 `one_shot=true`。
- **错过策略**（`misfire_policy`）：
  - `skip`（默认）：把 `last_run_at` 戳到当前，不补跑。
  - `run_once`：只补一次，带 `catch_up=true`。
  - `run_all`：最多补 N 次（默认 1，上限 10），防止雪崩；`at` / `delay` 不允许。
- 一次性触发器（`one_shot` / `at` / `delay`）执行后自动 `completed`，不再调度。
- 会话忙时：按 `concurrency` 策略 `queue`（默认）/ `skip` / `replace`（取消当前回合再注入）。

## 5.1 配置面（文件）与 MCP 面

### 5.1.1 三个入口，一个资源服务

- **文件面**：`triggers.json`、`senders.json`、`webhooks.json`、`channels.json`、`bindings.json`、`sessions.json`、`supervision.json` 等。人类编辑、Git 评审、离线修改。
- **API 面**：`/v1` 资源；TUI 与 SDK 都只是它的客端。
- **MCP 面**：`acp_prod` MCP server；每个 ACP 会话在 `session/new` 时注入，agent 用工具自主操作。

三者调用同一个资源服务；写入产生同一 `generation`、同一组领域事件、同一条审计（`surface=file|api|mcp`）。详细设计见 [09-config-and-mcp.md](09-config-and-mcp.md)。

接入面并不止这三者：**CLI** 与 **WebSocket** 同样是同一资源服务的客户端，**SQLite** 则是该服务背后的本地持久层（非公共接口）。五面（CLI / API / WS / JSON 文件 / SQLite）的统一契约、写面标记（`surface ∈ {file,api,mcp,cli,ws}`）与跨面一致性见 [12-access-plane.md](12-access-plane.md)。

### 5.1.2 ConfigProvider：权威源是端口

| Provider（`authority` 预设） | 权威源 | Watch | Writeback |
| --- | --- | --- | --- |
| `file`（`file_authoritative`） | 文件 | fsnotify + 500ms 防抖 | 写库后回写文件，锁串行化 |
| `db`（`db_authoritative`） | 数据库（SQLite/Postgres） | `LISTEN/NOTIFY` / 轮询 | 只写库；文件通过显式 `config/apply` 导入 |

v1 单机（file + SQLite）默认 `file`（文件即真相，参考 Hive）；规模化 / 多租户云可切 `db`。两种实现的热更新路径一致：变更都经同一个 reconciler 以 generation CAS 原子生效（§5.2）；接口与职责边界见 §5.2.6。

### 5.1.3 Reconciler 管线

```mermaid
flowchart LR
    F["Provider 变更"] --> P["Load → 候选快照"]
    P --> V["Schema + 语义 + 跨文件引用"]
    V --> R["规范化"]
    R --> D["diff"]
    D --> C{"generation / hash 冲突?"}
    C -->|否| A["事务 apply + 事件 + 审计"]
    C -->|是| X["409 config_conflict<br/>.conflicts/"]
    A --> W["Writeback（file）"]
    A --> S["applied.json（file）"]
```

- 全有或全无；幂等；原子写；支持 dry-run 与 rollback。
- 冲突不静默覆盖：保留落败版本，API 提供 `take_file | take_api` 解决。
- 文件删除默认 `orphan`（保留并标记 `file_missing`），避免误删线上触发器。

### 5.1.4 MCP 注入

Supervisor 在 `session/new` 的 `mcpServers` 中加入 `acp_prod`（stdio），注入一个绑定 workspace + session 的 scoped token。agent 只看到工具，不知道 API base URL、数据库或配置文件路径。注入清单、合并规则与失败语义见 [09 §5.2.1](09-config-and-mcp.md)。

这也是 ACP 注入能力的边界：`session/new` 还携带 `cwd`、`systemPrompt`、`additionalDirectories`，但 **ACP 没有 skill 原语**。MCP 是标准注入通道；skill 只能经由文件发现、MCP prompts/resources 或 `systemPrompt` 文本投递，且需能力协商（详见 [09-config-and-mcp.md](09-config-and-mcp.md) §5.8）。ACP 协议本身的能力与协作边界（含 v1/v2 差异）见 [10-acp-capabilities.md](10-acp-capabilities.md)。

工具按域分组（`acp_trigger_*`、`acp_webhook_*`、`acp_sender_*`、`acp_channel_*`、`acp_supervision_*`、`acp_session_complete`），默认 `mcp:self` 只能管理自己会话的触发器/Webhook、读取自己的状态/升级、**声明本会话完成**；**不能**回复 escalation、**不能**修改 supervision policy；发件器、通道、消息发送需要 `mcp:operator`，高风险动作进入 Approval。审批决定、出站回调订阅、身份管理**不暴露**给 agent（[09 §5.4/§5.5](09-config-and-mcp.md)）。

## 5.2 热更新与一致性

运行时**不需要重启**来应用配置变更：triggers / webhooks / senders / channels / bindings / sessions / supervision 的策略与凭据引用都在运行中生效。热更新只覆盖声明式配置；二进制升级走进程排空/重启，agent 会话的继续走 `resume`（§3.3），数据库 schema 迁移需显式门控。

### 5.2.1 变更入口统一

无论变更来自文件、`/v1` API 还是 MCP 工具，都进入同一个 reconciler 与同一个提交事务（§5.1.3、docs/09 §3.2）：

- **`file` provider**：fsnotify 监听 config root，500ms 防抖合并；忽略 `.acp-prod/`、临时文件与回写回声（用 `file_hash` 比对）。
- **`db` provider**：不监听文件；变更经 `config/apply` 或直接写库，Postgres `LISTEN/NOTIFY` / 轮询收敛。
- **API/MCP**：直接调用资源服务，同样经过校验、diff、CAS 与事件；`Capabilities.Writeback=true`（file）时提交后回写文件。
- 同一份配置的并发入口由 provider 串行化（file：`.acp-prod/.lock`；db：事务 / 行锁），避免两条路径交叉写。

### 5.2.2 提交协议（原子 + CAS）

1. **解析与校验**：`provider.Load()` 得到候选快照（file：目录快照；db：当前已提交快照），或一次 `config/apply` 请求，解析为候选终态，做 JSON schema + 语义校验 + 跨文件引用解析；任一资源非法则整个 bundle 拒绝，落 `.acp-prod/rejected/`，线上资源不变。校验与文件写入顺序无关；被拒快照在下一次变更、显式 apply 或重启对账时重新进入管线。
2. **diff 与 CAS**：与当前资源逐 key 比对，读取 `expected_generation`（file provider 另读 `file_hash`）；若既非幂等（内容未变）又与最新 generation 不一致 → `409 config_conflict`，保留落败版本。
3. **单事务提交**：在一个事务内更新资源行、递增每个受影响的 `generation`、追加领域事件、写 outbox；file provider 在提交后更新 `applied.json`。SQLite 用 `BEGIN IMMEDIATE`（单写者），Postgres 用行锁/CAS；要么全成，要么全不成。
4. **提交后通知**：发布一次进程内 `config.changed {keys, generation}` 信号；worker 失效各自的资源缓存。单机下信号即时；规模化下 worker 轮询 DB 变更（或 `LISTEN/NOTIFY`）收敛。
5. **回写（`Capabilities.Writeback`）**：原子写临时文件 → fsync → rename，更新 `file_hash`。回写失败标记 `writeback_pending` 并重试；重启时按 DB 的已提交 generation 修复文件，绝不把陈旧文件再 apply 回去。

### 5.2.3 生效边界（安全点）

热更新对“未来工作”生效，不撕裂“进行中的工作”：

| 资源 | 生效点 | 进行中工作的处理 |
| --- | --- | --- |
| Trigger | 下一次调度计算 | 已注入/已排队的回合按触发时快照执行；停用只停止后续调度，不取消运行中回合 |
| WebhookEndpoint | 新请求验签 | 轮换 secret 有有界双读窗口（旧 secret 在 `grace` 内仍接受）；轮换 `endpoint_key` 立即生效（旧路径 404） |
| Sender / Pool | 新消息 reserve | 已 reserve 的消息按快照完成，配额不重复扣减 |
| Channel / Binding | 新入站/出站 | `process` 模块或版本变化时排空后重启；`builtin`/`source` 随二进制发布；纯配置变化在线更新 |
| SupervisionPolicy | 下一次评估 | 已打开的 Escalation 保留其记录与 token，不被覆盖 |
| 凭据引用 | 下一次使用点解析 | 使用点已解析的句柄走完当前调用 |

MCP token 的 scope **不热更新**：收紧权限需重新签发，避免“改了配置但旧 token 仍越权”的窗口。

### 5.2.4 一致性保证

- **原子**：一个 bundle 全有或全无，读者看不到半套配置。
- **单调**：每个资源的 `generation` 严格递增；worker 永不回退到更旧 generation。
- **快照读**：一次调度、一次监督评估、一个回合注入读取同一快照；单次操作内不会读到撕裂的配置。SQLite WAL 下读事务与提交并发，读到的要么是提交前、要么是提交后。
- **幂等**：相同快照 hash / 内容不产生新 generation、不重复发事件。
- **不丢写**：CAS 失败显式 `config_conflict`，绝不静默覆盖；`take_file`/`take_api` 解决后收敛。
- **有界陈旧**：单机进程内通知即时；规模化下由轮询间隔界定，事件带 `generation` 供消费者判断滞后。
- **可回滚**：保留上一代定义；`config/rollback` 生成新的 generation（审计可追溯），不是时间倒流。
- **重启安全**：启动时由 provider 重算快照 hash 并与已提交 generation 对账；file provider 额外与 `applied.json` 对账；离线期间的变更在开始服务前应用；若冲突，以最后一次已提交 generation 服务并暴露 `config_conflict`（失败安全，不 fail-open）。

### 5.2.5 失败处理

| 情况 | 行为 |
| --- | --- |
| 快照非法（JSON/schema/引用） | 整份拒绝，保留最后良好配置；发 `config.rejected`；运行中会话不受影响 |
| 文件与 API/DB 并发冲突 | 409 `config_conflict`，两版都保留；`status` 可见；服务继续用已提交版本 |
| 提交事务失败 | 什么都不生效；provider 退避重试；重试幂等 |
| 回写失败（file provider） | DB 已提交；标记 `writeback_pending` 重试；重启对账修复 |
| 运行时读取到未知 generation | 忽略并重新拉取；不基于过期缓存决策 |

热点反复变更由防抖与批量合并吸收；apply 有最小间隔与速率上限，避免抖动风暴。

### 5.2.6 ConfigProvider 抽象（file / db）

配置的**权威源**不是一个写死的“文件模式 / DB 模式”，而是一个端口（port）：

```go
// ConfigProvider 是声明式配置的唯一权威入口。
// Reconciler 只依赖本接口，不直接读文件、不直接写 SQL。
type ConfigProvider interface {
    Name() string
    Capabilities() Capabilities

    // Load 返回当前权威快照（解析前）。
    Load(ctx context.Context) (Snapshot, error)

    // Watch 推送变更；Capabilities.Watch=false 时返回 nil。
    Watch(ctx context.Context) (<-chan Change, error)

    // Publish 把已提交快照写回权威介质；Writeback=false 时 no-op。
    Publish(ctx context.Context, snap Snapshot) error

    // Export 以 bundle 形式导出，供 GitOps / 跨环境导入。
    Export(ctx context.Context, opts ExportOptions) (Bundle, error)
}

type Capabilities struct {
    Watch      bool // fsnotify / LISTEN/NOTIFY / poll
    Writeback  bool // file provider：API 写入后回写文件
    CAS        bool // expected_generation
    Namespaces bool // envs/<env> 或 workspace+environment 列
}

// Snapshot 是权威介质的原样快照：Core 负责解析与校验，Provider 不做语义判断。
type Snapshot struct {
    Provider   string            // "file" | "db"
    Generation uint64            // 已提交代次；首次启动为 0
    Hash       string            // 整个快照的内容哈希（幂等/对账）
    Files      []RawFile         // 逻辑路径 + 原始字节；db 为行序列化
    Locators   map[string]string // key → "file:triggers.json#ci-fix" | "db:triggers"
}

type RawFile struct {
    Path  string // 逻辑路径，不含宿主机绝对路径
    Bytes []byte
}

type Change struct {
    Reason   string   // "fs" | "notify" | "poll" | "apply"
    Locators []string // 受影响文件的逻辑路径；空 = 全量
    Hash     string   // 变更后的快照哈希（若可得）
}
```

职责边界（违反即架构缺陷）：

| 归 Provider | 归 Core（Validator + Reconciler） |
| --- | --- |
| 介质 I/O、原子写、文件锁 | 解析、schema、语义、跨文件引用 |
| 监听 / 防抖 / 轮询 / LISTEN | diff、generation、CAS、幂等 |
| 内容哈希、快照哈希 | 事件、outbox、审计、安全点 |
| 环境命名空间、导出 / 迁移 | 权限、审批、scope、secret 解析 |

- **Provider 永不**：解析引用、解析 secret、发事件、写 EventLog、决定策略、暴露宿主机路径。
- **Core 永不**：`import "os"` / `fsnotify` / 直接 SQL（经 ResourceStore 抽象）；不因 `authority` 分支——启动时把 `authority` 解析成 `Provider + Capabilities`，之后只问能力。
- **单一写者**：每个 `(workspace, environment)` 一个 provider 实例；file 用 `.acp-prod/.lock`，db 用事务 / 行锁。
- **错误模型**：`ErrConflict{Key, Expected, Actual}`、`ErrRejected{Files, Pointers}`、`ErrUnsupported{Capability}`；Core 映射为 409 / 422 / 501。
- **来源可信度**：`Snapshot.Locators` 只存逻辑定位（`file:triggers.json#ci-fix` / `db:triggers`），不落宿主机绝对路径。
- **依赖方向（可 CI 校验）**：`internal/config/provider` 定义端口与错误；`provider/file`、`provider/db` 各自实现；`internal/config/reconciler` 只 import 端口。`provider` 不 import `reconciler` / `validate` / `eventlog`；CI 用 `go list -deps` 断言 reconciler 不依赖 `os` / `fsnotify` / `database/sql`。

管线：

```mermaid
sequenceDiagram
    participant SRC as ConfigProvider (file | db)
    participant CORE as Validator + Reconciler
    participant STORE as ResourceStore
    participant LOG as EventLog
    participant RT as Runtime
    SRC->>CORE: Change{locators, hash}
    CORE->>SRC: Load() → 候选 Snapshot
    CORE->>CORE: schema + 语义 + 引用完整性（候选终态）
    CORE->>STORE: diff + CAS(expected_generation)
    alt 冲突
        CORE-->>SRC: ErrConflict（409，保留落败版本）
    else 提交
        CORE->>STORE: 单事务写资源 + generation++
        CORE->>LOG: config.changed + 审计(surface, source)
        CORE->>SRC: Publish(已提交快照，含新 generation)（file 回写；db no-op）
        LOG-->>RT: 安全点失效缓存
    end
```

**两种实现**：

| Provider | 适用 | Watch | Writeback | 状态 |
| --- | --- | --- | --- | --- |
| `file`（v1 默认） | 单机、开发者、GitOps | fsnotify + 500ms 防抖 | 是（原子回写 + `applied.json`） | 已定 |
| `db`（未来） | 多团队、多租户、规模化和 HA | Postgres `LISTEN/NOTIFY`；SQLite / HA 用 `poll_interval_seconds` | 否（DB 即介质） | 迁移路径已定 |

`db` 实现的数据模型：`config_resources(workspace_id, environment, kind, key, name, labels, spec, generation, source, managed_by, updated_at)` + `config_snapshots(workspace_id, environment, generation, hash, applied_at, actor, surface)`；`expected_generation` 用 `UPDATE ... WHERE generation = ?` 做 CAS；`Load` 读同一组表，`Export` 生成同一份 bundle。**`db` provider 不另建库**：它读写的 `config_resources` 就是 ResourceStore 的声明式资源表，因此 `Publish` 为 no-op；`file` provider 则在 ResourceStore 之外另写文件。**两者不双写**：`acp-prod config migrate --to db` 走 `file.Export` → 同一 apply 管线写入 DB；回滚走 `db.Export` → apply 回文件。

`authority` 字段保留为**预设**（兼容 v1）：`file_authoritative` → `file`，`db_authoritative` → `db`；未来可加 `config_provider` 显式字段。`GET /v1/config/status` 暴露 provider 名、capabilities、generation、冲突与 `writeback_pending`。

## 6. Webhook Ingress

- 独立进程/路由，不经过控制面鉴权（用 endpoint 自己的签名密钥）。
- 请求路径只含随机 `endpoint_key`，不含 workspace/session 信息。
- 处理顺序：限流 → body 上限 → 时间戳窗口 → HMAC → 去重 → 持久化 delivery → 匹配 trigger → 入队/注入 → 202。
- 响应固定 `202 {"delivery_id": "...", "status": "accepted"}`；重复投递返回同一个 `delivery_id` 和 `status: duplicate`。
- 不在这里做任何 agent 调用，保证 p99 低且可横向扩容。

## 7. Channel Host

- 每个 Channel 是一个模块：`builtin`（随二进制）与 `source`（Go 源码包构建期链接）和 Host 同进程直接调用；`process` 为独立进程，经 JSON-RPC（v1 stdio，v2 可选 WebSocket）。
- Host 只依赖模块接口的方法：`hello/welcome`、`start/stop`、`send`、`subscribe/unsubscribe`、`output`、`ack`、`health`（`builtin`/`source` 无握手，直接调用）。
- 入站消息统一成 `channel.inbound` 事件 → 解析绑定 → 去重（平台 message id）→ 注入会话。
- 出站从事件流归一成 5 类：`message / question / error / files / idle`，每绑定一个有界有序队列；慢插件不阻塞 agent。
- **单向通道必须显式声明**：如果平台没有可靠的入站，Sentinel 不允许把它作为“回复入口”，只能作为通知出口。
- **模块化**：Channel 以模块 + manifest 扩展，支持 `builtin` / `source`（Go 源码包构建期链接） / `process`（独立进程）三种形态（注册、协议/能力协商、生命周期、隔离、版本与安全点热更新），Host 不链接平台 SDK；详见 [05-mechanisms.md](05-mechanisms.md) §4.9。模块只由管理员安装/注册，MCP/agent 不能安装或改 argv。

## 8. Sender Worker

- 发送请求先落 `messages(status=accepted)`，再进入 worker。
- 发送前事务性 **reserve**：抑制名单（email）、出站 URL 策略（webhook）、幂等键、日配额、端点可用性；失败则 `suppressed / duplicate / quota_exceeded`，不投递。
- 投递成功后 `complete` 并记录 provider message id；失败释放配额并按错误类型重试（仅可重试错误）。
- 回复邮件通过 provider inbound webhook / IMAP 拉取 → 校验 → 用 conversation token 找到会话 → 注入回复 → 作为 Sentinal 的回复入口之一。

## 9. Supervision Evaluator

- 轮询 `status=waiting` 且 `wait_since + classify_after_seconds <= now` 的会话；不是事件回调。
- 判定顺序（与 Hive 对齐）：硬阻塞 → 预算耗尽 → `response_duplicate`（loop breaker）→ 分类器。
- 产出：`nudge`（注入一条提醒回合）、`escalate`（创建 Escalation 并通知）、`noop`（只记录）。**完成不由 Evaluator 推断**：`end_turn`、无 open plan、分类器结论都不产生完成；完成只来自显式声明（agent 经 `acp_session_complete`，或人经 API/CLI）（[15 §7.1](15-pause-vs-done.md)）。
- 状态 `nudge_count / held / last_report_sig / completed_at` 持久化，重启不重复；完成后不再 nudge/escalate，新外部回合开启新 episode。
- 通知通过 Notifier registry；默认 `callback + inbox`，可切 `email / channel`。
- **模块化**：Sentinel 是管道——detector / classifier / action 内建在 Kernel，**Notifier 是唯一可插拔模块**；内置确定性 detector 优先，失败不动作。Notifier 支持 `builtin` / `source` / `process` 三种集成形态（§4.9），per-session 选择。Kernel/Notifier 边界与不变量 K1–K6 见 [05-mechanisms.md](05-mechanisms.md) §5.11 / §5.12。

## 10. 存储模型

| 数据 | v1 存储（单机） | 规模化存储 | 说明 |
| --- | --- | --- | --- |
| Workspace / user / API key | SQLite | Postgres | 密钥只存哈希 |
| Agent / Session / Turn | SQLite | Postgres | 会话含 assignment、status、wait_reason、usage |
| Trigger / WebhookEndpoint / Delivery | SQLite | Postgres | `next_run_at` 索引；delivery 唯一键去重 |
| Channel / ChannelBinding | SQLite | Postgres | 凭据引用加密存储 |
| Sender / Pool / Message / Suppression | SQLite | Postgres | 配额行加锁预留 |
| Supervision / Escalation / Approval | SQLite | Postgres | 升级记录 durable，token 索引 |
| Event | SQLite 表 + 归档 | Postgres 分区表（按天/周） | 保留 30 天；`(workspace_id, seq)` 唯一 |
| Outbox / 回调投递 | SQLite | Postgres | 状态机 + 退避时间 |
| 转录 / 附件 / 原始审计 | 本地对象目录（可选 S3） | 对象存储 | 事件只存引用 |
| agent 工作目录 | 本地盘 | runtime 节点本地盘 | 每会话独立工作目录；不跨节点共享（fs 回调禁用，不做 root set） |
| 队列 / 租约 | SQLite 事务 + 租约列 | Postgres 表 + `SKIP LOCKED` | 单机单写者；语义一致 |

两档存储承载同一份资源与事件语义：单机是 v1 的默认路径，规模化只替换后端与拓扑，不改变 API、事件目录与状态机。

## 11. 部署拓扑

### 11.1 单机模式（v1 默认 / 基线，参考 Hive）

**这是 v1 的默认与首选形态。** 一个进程内跑 API、Ingress、Scheduler、Supervisor、Channel Host、Sender、Evaluator；JSON 配置文件为权威（`file` provider），SQLite（WAL）+ 本地目录承载资源、事件、队列、outbox 与转录引用。同一进程可选承载 **ACP 网关 HTTP 监听**（设 `ACP_PROD_GATEWAY_ADDR` 时，按 `/acp/agents/{key}` 暴露，§3.7）；stdio 网关前端由 TUI/IDE 按 agent 条目拉起，薄桥接到该 runtime。优点是零外部依赖、单命令启动、改完文件即热更新（§5.2）；限制是单点与单写者容量，需要更高吞吐或 HA 时切规模化形态，资源与事件语义完全一致。没有内置 UI：客户端（TUI/SDK）从另一侧连入。

### 11.2 规模化模式（可选，后置）

需要多副本、HA 与更大吞吐时启用；不是 v1 的前置条件。资源与事件语义与单机一致，配置变更经数据库变化 + 通知让各 worker 收敛到新 generation（§5.2）。

```mermaid
flowchart TB
    LB["TLS / LB"] --> API1["api-1"]
    LB --> API2["api-2"]
    LB --> ING["ingress (N)"]
    API1 --> PG[(Postgres HA)]
    API2 --> PG
    ING --> PG
    PG --> SCH["scheduler (leader)"]
    PG --> W1["runtime-1<br/>supervisor + channels + senders"]
    PG --> W2["runtime-2<br/>supervisor + channels + senders"]
    PG --> EV["supervision evaluator"]
    W1 --> S3[(Object Storage)]
    W2 --> S3
    API1 --> S3
```

- API 无状态；不托管任何前端静态资源。
- runtime 节点承载常驻进程，按会话粘性分配；节点数由 `max_resident_sessions` 和内存决定。
- scheduler 用 leader 选举或数据库锁，避免重复调度。
- 事件 SSE 可由 API 直接读数据库；规模更大时增加 fanout（NATS/Redis）作为加速层，但数据库（Postgres）仍是事实源。

### 11.3 环境隔离（dev / test / uat / prod）

默认并推荐**一环境一部署**：每个环境有独立的进程组、数据库（或独立 schema）、对象存储桶/前缀、密钥命名空间、config root、ingress host 与 API Key。隔离由部署拓扑保证，而不是仅靠查询过滤——即使代码有 bug，也无法跨环境读写。

- runtime 节点标记 `environment`；session 只落在本环境节点，永不跨环境迁移或接管。
- ingress host 与 webhook endpoint key 按环境生成；dev 的 endpoint 不会被 prod 流量命中。
- 密钥：不同环境用不同 secret（如 `env:PROD_SLACK_TOKEN` / `cred://prod-slack-token`，仅示意命名约定，须符合 [14 §11.1](14-config-reference.md) 的 `SecretRef` 语法），禁止复用。
- 可选同实例多环境：所有表带 `environment_id`，查询双过滤，跨环境 404；但生产仍建议物理隔离。
- 提升：`config/export`（低环境）→ `config/apply --dry-run` → `config/apply`（高环境）；运行态不共享。
- prod 守卫：更严默认（非交互 deny、配额、审批），显式 `is_production` 标记，禁止 dev seed 数据。

## 12. 技术选型

| 层 | 选择 | 理由 |
| --- | --- | --- |
| 语言 | **Go** | 单二进制、进程管理成熟、与 ACP/stdio/网络并发契合；可直接参考 Hive 的 `internal/acp` 设计 |
| ACP | **自研纯 Go ACP v1 client**（stdlib） | 不引入 Node；进程/会话/权限/事件完全可控；可测试 fake agent |
| API | net/http（Go 1.22+ 路由）或 chi | 标准库足够；减少依赖 |
| 数据库 | **SQLite（WAL，v1 默认）** / Postgres 16（规模化） | 单机零外部依赖、单写者事务；规模化用 JSONB、SKIP LOCKED、分区 |
| 队列 | **SQLite 事务 + 租约列（v1 默认）** / Postgres 表 + `SKIP LOCKED`（规模化） | 单机不引入额外基础设施；规模化保留同一语义 |
| 对象存储 | S3 兼容 | 转录/附件/审计 |
| 客户端 SDK | TypeScript（主）/ Go | 核心 runtime 无自带特权 UI；`app` 内嵌 WebUI/CLI；SDK + WS/SSE 供 TUI 与第三方自建界面 |
| 可观测 | OpenTelemetry + Prometheus | 标准化 |
| 契约 | OpenAPI 3.1 + JSON Schema | 生成客户端与契约测试 |

## 13. 非功能约束

- **背压**：每会话队列、每通道队列、每 SSE 客户端缓冲、每 endpoint 限流，全部有界；溢出行为显式（429 / `resync` / 丢最旧 + 缺口事件）。
- **超时**：所有跨进程调用都有 deadline；禁止无限等待。
- **幂等**：写操作支持 `Idempotency-Key`；webhook delivery、出站消息、触发器运行都有天然唯一键。
- **优雅停机**：停止接收新回合；等待进行中回合到安全点或 cancel；保存会话；回收进程组。
- **滚动升级**：API 可随时替换；runtime 节点排空（drain）后再下线；会话在 resume 后继续。
