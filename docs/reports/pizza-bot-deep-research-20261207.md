# Pizza Bot 深度调研：本地优先的长期任务 Inbox

> 状态：**research only，未运行应用、未修改 acp_prod 代码**
> 日期：2026-12-07
> 调研对象：<https://github.com/pizza-bot-app/pizza-bot>
> 代码基线：`36693a0d8c95c29f7af5107f30e16a0a4f70d057`（2026-12-05，`main`）
> 方法：公开 README/Architecture/Security/Roadmap、源码静态阅读、GitHub API、完整 git 历史；
> 没有执行 `npm install` / `npm test` / 桌面打包，也没有接真实模型或 UI 实测。

## 0. 结论

1. **Pizza Bot 不是 agent 框架，也不是多 agent 群组/Board。**
   它是一个面向单用户的、本地优先的 **长期任务 Inbox**：用户在 Thread 中发起或调度任务，
   进程在后台继续跑；完成后进入 **Unread**，需要人决定时进入 **Action**。

2. **它的核心价值不是“更聪明的 agent”，而是“把长时间 agent 工作变成可离开、可回来、
   可审批、可恢复的产品”。** 这由四个机制支撑：持久化 run、SSE `since` 重放、
   durable HITL、以及 Unread/Action 投影。

3. **运行时是 DeepAgents / LangGraph，不是 ACP。**
   一个顶层 Pizza Bot orchestrator 通过 `task` 委派给由 `SKILL.md` 编译出的子代理；
   子代理是**工具作用域内的 worker**，不是独立的 peer agent，也没有共享 Board。

4. **它的工程边界相当克制。**
   `core` 不导入 graph runtime；`runtime-langgraph` 是唯一导入 DeepAgents 的生产包；
   Web/CLI/Electron 都走同一套 HTTP/SSE 协议；SQLite 按 checkpoints / store / app 三库分离；
   `tests/langgraph-compat` 用真实生产路径钉住上游协议形状。

5. **值得 acp_prod 借鉴的是“人的注意力模型”和“run 生命周期”，不是它的运行时。**
   特别是：`unread` 与 `awaitingAction` 分离、run 结束后的 durable 投影、按 `runId` 取消、
   trigger occurrence 的崩溃恢复、HITL resume 的幂等边界。不要照搬单用户 token、
   DeepAgents 内核或“skill 1:1 编译成 subagent”的临时结构。

## 1. 产品是什么

### 1.1 一句话

> **An inbox for long-running AI work.** 发起或调度一个任务，离开，再回来时
> 已完成的工作在 Unread，需要你决定的事项在 Action。

它借用邮件/收件箱的心智模型，但并不是邮件客户端：

- **Thread**：一次持续对话/任务的最小产品单位；
- **Run**：Thread 上的一次 agent 执行；可以在没有客户端连接时继续；
- **Unread**：一次完成/失败的工作，用户还没看；
- **Action**：一个 durable 的人工决策在等待，例如工具审批或 HITL 问题；
- **Folder**：对 Thread 的组织层，不改变全局 Unread/Action 语义；
- **Trigger**：cron 或 webhook，可在没有打开会话时启动工作；
- **Skill / Subagent**：由 `SKILL.md` 编译出的工具作用域子代理；
- **MCP / Plugin**：外部工具与可安装扩展。

### 1.2 不是什么

| 容易误判 | 实际 |
| --- | --- |
| 多 agent 群组聊天 | 一个顶层 orchestrator + 工具作用域 subagents；没有 peer 群组 |
| 共享 Board/白板 | 没有 append-only board、成员游标、`@` mention 或 group wait |
| 邮件客户端 | 借邮件队列隐喻；没有 SMTP/IMAP 邮箱，Google Workspace 只是可选插件 |
| 云端多租户服务 | 默认本机、单用户、单 backend 进程、单一 bearer token |
| 通用 agent SDK | 产品是 harness/UI；运行时绑定 DeepAgents/LangGraph |
| 工作流引擎 | 当前 trigger 主要启动对话；graph trigger/可视化仍在开放设计（#218） |

## 2. 事实卡

以下数字是 2026-12-07 通过 GitHub API、git 历史和本地工作树统计得到的；GitHub 数字会变化。

| 项 | 值 |
| --- | --- |
| 仓库 | `pizza-bot-app/pizza-bot` |
| 定位 | local-first inbox for long-running AI work |
| License | Apache-2.0 |
| 创建 | 2026-06-26 |
| 最新 release | `v1.4.0`（2026-11-26） |
| 历史 release | 1.0.0 / 1.1.0 / 1.2.0 / 1.3.0 / 1.4.0 |
| Stars / forks / watchers | 约 581 / 70 / 3 |
| Issues | 30 open / 59 closed |
| Commits（完整历史） | 349 |
| 主要作者 | Joseph Dolivo 270 commits；Igor Fil 32；dependabot 29 |
| 代码行数 | 约 82,085 行 TS/TSX/MJS/JS（含测试、插件；不含 node_modules） |
| TS/TSX 文件 | 约 471 |
| 测试文件 | 190（`*.test.ts` / `*.test.tsx` / `*.spec.*`） |
| Node / npm | Node >= 24；npm 11.19.0 |
| 主要栈 | TypeScript、React 19、Vite 8、Hono 4、Electron 44、LangGraph 1.7、DeepAgents 1.17 |
| 数据 | SQLite：`checkpoints.sqlite`、`store.sqlite`、`app.sqlite` |
| CI | Linux build/typecheck/lint/test、Windows test、standalone backend smoke、Docker image、desktop `make` |
| 当前状态 | 活跃维护；最近 push 2026-12-06；有 2 个 open PR |

> 注意：代码行数和测试文件数是静态统计，不代表测试全部通过；本次没有执行依赖安装和测试。

## 3. 架构

### 3.1 进程与包

```text
apps/
  api-server     Hono；唯一的 runtime、durable stores、triggers
  web            React；通过 SDK 消费协议投影
  desktop-shell  Electron；fork sidecar、通知、safeStorage、系统睡眠
  cli            薄 REPL；通过 HTTP 连接已有 server
packages/
  core           纯协议/领域类型；不导入 graph runtime
  runtime-langgraph  唯一导入 DeepAgents / LangGraph 的生产包
  inference-providers  provider adapters
  plugin-api / plugin-sdk  MCP/skills/plugin 边界
  storage        checkpoints/store/app SQLite 与业务存储
  logging        redaction/日志
tests/
  langgraph-compat  上游协议形状的 conformance 测试
```

架构文档明确写了依赖护栏：

- `core` 不导入 `deepagents` / `@langchain/langgraph`，只引用 `@langchain/core` 的类型；
- `runtime-langgraph` 是唯一构造 graph 的生产包；
- `apps/web` 不导入 graph runtime 或 model binding，只消费协议投影；
- CI 用 eslint layering rule 守住这些边界。

这是一个**“纯核心 + 组合根”**的结构，而不是把所有东西塞进一个 Hono 服务。对 acp_prod 的
启示是：运行时适配器、纯协议、UI 投影、存储边界要分得开，否则升级 agent runtime 时
会牵连整个产品。

### 3.2 端到端链路

```mermaid
flowchart LR
  UI["React / Electron / CLI"] --> SDK["@langchain/langgraph-sdk<br/>Client + StreamController"]
  SDK -->|HTTP/SSE| ROUTES["api-server<br/>routes-protocol"]
  ROUTES --> PRM["ProtocolRunManager<br/>run registry · replay · cancel"]
  PRM --> AGENT["LangGraphAgent.streamProtocol()"]
  AGENT --> GRAPH["DeepAgents / LangGraph<br/>streamEvents(v3)"]
  PRM -->|run-end| MAINT["RunMaintenance<br/>FTS · title · unread/action"]
  MAINT --> DB[("checkpoints.sqlite<br/>store.sqlite<br/>app.sqlite")]
```

关键点：

- **不是每个客户端各跑一个 agent。** 只有一个 api-server 持有 runtime 和 durable stores；
  Web、Desktop、CLI 都是客户端。
- **run 与请求解耦。** 客户端可以断开；run 继续在 server 进程里跑；重连用 `since` 重放。
- **前端不看 LangGraph 原始状态。** SDK 把原生协议帧投影成消息/状态，React 只渲染投影。

### 3.3 运行时

`runtime-langgraph` 用 `createDeepAgent`，中间件栈包括：

- DeepAgents 的 filesystem / subagents / summarization / prompt caching；
- 工具错误恢复、附件内联、沙箱求值、memory、当前时间提示；
- 当 skill 声明 `interruptOn` 时挂 `HumanInTheLoopMiddleware`；
- 不使用 DeepAgents 的 task planning middleware（避免与产品自己的 Thread/运行语义混淆）。

运行时有两层“熔断”：

- orchestrator 每次调用最多 40 次 model call；工具调用默认上限 100；
- 每个 `task` 子代理独立最多 40 次 model call；工具调用默认上限 150；
- `-1` 可以关闭工具调用上限，但仍有 40 次 model call 的硬顶；
- 达到工具调用上限时拒绝多余调用并结束回合，而不是把整个 run 失败掉。

这套设计的启发：**“限制”要跟执行单元绑定，不要只做一个全局预算。** 否则一个子代理
可以吃掉整个 thread 的配额。

### 3.4 传输与 run registry

api-server 不是 LangGraph Agent Server 的兼容实现，而是自建了一个更小的
thread-centric 协议：

- `POST /threads/:id/commands`：`run.start` / `input.respond` / `run.stop` / `state.get`；
- `POST /threads/:id/runs/:run_id/cancel`：SDK 的 `stop()` 调用；
- `POST /threads/:id/stream/events`：SSE；每帧有 `seq` + `event_id`，支持 `since` 重放；
- `GET /threads/:id/state`：checkpoint 状态。

`ProtocolRunManager` 的核心语义：

- 每个 Thread **同一时刻只有一个 active run**；新 run 会 supersede 旧 run；
- 每个 run 有 `runId`；取消按 `runId` 匹配，晚到的 abort 不会杀掉同 Thread 的新 run；
- 每个 run 有内存事件缓冲（默认 cap 4000，60s 后 evict）；observer 按 `since` 重放；
- run 结束触发 `onEnd`，用于 FTS 重建、标题生成、Unread/Action 更新、通知；
- `start()` 同步返回 `run_id`，避免 SDK 等 SSE 死锁。

这套语义和 acp_prod 的 turn queue 有相似目标，但层次不同：Pizza Bot 把 **run 生命周期**
作为产品一等公民；acp_prod 的 Turn 更偏执行队列，事件/审计面另有设计。

### 3.5 持久化

三个 SQLite 文件：

| 文件 | 内容 | 责任 |
| --- | --- | --- |
| `checkpoints.sqlite` | LangGraph checkpoint、thread、HITL、time travel | LangGraph 契约，不自定义 schema |
| `store.sqlite` | 跨 thread 的 long-term memory | LangGraph BaseStore |
| `app.sqlite` | thread 元数据、folders、triggers、attachments、FTS、activity | 产品自己的业务存储 |

`app.sqlite` 通过一个 `better-sqlite3` handle（单 WAL lock）共享给所有 app-level stores；
不是每个 store 各开一个连接。数据根下还有 `attachments/`、`memories/`、`skills/`、
`plugins/`、`logs/`。

附件设计值得单独记一笔：附件字节 **不进 checkpoint**，只存 `attachment://<id>` 引用；
每次 model call 前由 middleware 解析成 base64 内联。这是因为 checkpoint 每次写入都会
重序列化整个消息状态，几 MB 的 base64 会放大每次 checkpoint 和 replay。

## 4. 六个关键机制

### 4.1 Inbox：Unread 与 Action 是两个不同的 durable 状态

`ThreadRecord` 有：

- `unread`：有完成/失败的工作，用户还没看；
- `awaitingAction`：有一个 durable HITL 暂停，等待用户决定；
- `source`：`user` / `trigger` / `fork`；
- `folderId`：用户文件夹，仅组织层；
- `lastActivityAt`：最近消息/运行活动，元数据编辑不会改它。

run 结束时（`apps/api-server/src/agent-host.ts`）：

- `interrupted` → `unread=true` + `awaitingAction=true`；
- `success` / `error` → `unread=true`，并按 checkpoint 重新计算 `awaitingAction`；
- `cancelled` → 不标 unread，但仍更新 `awaitingAction`；
- 当前打开且可见的 Thread 会被前端清除 unread；
- `RunMaintenance` 在 run 结束后重建 FTS、生成标题、更新 sidebar preview。

这是一个很实用的拆分：

- **Unread 是“结果到了”**，不要求人立刻处理；
- **Action 是“人必须决策”**，比 Unread 更强；
- 两者都不是“业务完成”，只是产品层的注意力状态。

acp_prod 可以借鉴这一点：不要只把 `turn.completed` 当成唯一 UI 状态；应有独立的
“用户未查看结果”和“等待人决策”投影，且必须 durable、可重建。

### 4.2 HITL：durable pause，不是聊天里的一张卡片

- skill 在 `SKILL.md` 里声明 `interruptOn: { toolRef: { allowedDecisions } }`；
- runtime 在工具调用前触发 LangGraph interrupt；
- 协议发出 `input.requested`，UI 渲染确认卡；
- 客户端发 `input.respond` → `ResumeCommand` → `Command({ resume })`；
- Thread 被标记 `awaitingAction`，进入 Action 队列。

关键工程边界：

- **resume 会从节点顶部重跑**，因此 interrupt 前的工具副作用必须幂等；
- 不是所有工具都能被 gate；当前只对 MCP 工具配置 `interruptOn`；
- 审批决定是显式的 `approve/edit/reject/respond`，不是“模型说可以”；
- 运行时的 HITL 和产品层的 `awaitingAction` 是两套但相互投影的状态。

这一点和 acp_prod 的 Approval/Escalation 很接近；值得借鉴的是
**“等待人”要成为 Thread/Work 的一等 durable 状态，而不是只在内存里挂一个 Promise。**

### 4.3 子代理：skill 1:1 编译，不是 peer agent

当前（v1.4.0）：

- 只有一个可选的顶层身份：内置 **Pizza Bot** orchestrator；
- `SKILL.md` 的 body 是 subagent 的 system prompt，description 是路由信号；
- 每个 skill 编译成**一个**子代理，通过 `task` 调用；
- 子代理只拿到该 skill 声明的工具面；
- `general-purpose` 子代理被禁用；
- 只有 orchestrator 能委派；同步子代理 graph 不含 subagent middleware；
- 子代理共享 Thread 的 `/` 状态文件和 memory/folder grants，但有自己的独立上下文；
- Activity 面板展示的是**观察到的**委派与 transcript，不是模型维护的进度。

已知限制（#219）：

- skill 同时承担“能力说明”和“agent 配置”两种职责；
- 子代理不能独立选模型，也不能组合多个 skill；
- 计划把 `agents/<name>.md` 变成真正的 subagent 定义，让 skills 回归纯指令；
  该 PR/issue 仍是 open，不是当前已交付能力。

**重要判断：Pizza Bot 的 subagent 不是 acp_prod 的 AgentSession，也不是 group member。**
它是同一个 Thread/同一个 orchestrator 下的工具作用域 worker，没有 peer 消息、没有 board、
没有成员游标。

### 4.4 Trigger：occurrence 是 durable 工作队列

`TriggerDef` 支持 `cron` / `webhook`。`TriggerService` 是单进程 scheduler owner：

- cron 用 `cron` 包，按 timezone 建 job；
- webhook 有每 trigger 的 secret，独立于全局 bearer token；
- 每次触发创建 `trigger_occurrences` 行：`pending → running → succeeded/failed/dead`；
- 启动时恢复：
  - cron 错过窗口：补一次（missed-run recovery）；
  - 崩溃遗留 `pending/running`：重放一次，受 per-occurrence attempt budget 限制；
- Electron 在系统 sleep 前暂停 cron，resume 后重连 MCP、重建 schedule、只做一次 missed-cron recovery；
- 不重放“wake 时仍在飞”的 occurrence，因为工具副作用可能已经发生；
- 没有跨进程 lease：一个 data root 只能有一个 backend 进程。

这套设计比“cron 到点就 `run()`”稳得多。acp_prod 若已有 trigger，值得对照：
occurrence 的持久状态、崩溃恢复、attempt 上限、sleep/wake 语义，都是容易被忽略的生产细节。

### 4.5 MCP / Plugin：声明式扩展 + 明确信任边界

插件可以贡献：

- MCP servers（stdio/http/sse，通过 `@langchain/mcp-adapters`）；
- Skills（`SKILL.md`）；
- 可选 materializer：在安装/启动/手动刷新时运行本地脚本生成上述资源。

边界：

- 插件**不能**贡献 Web UI；
- 不支持的 manifest 字段被解析后丢弃，不直接拒绝（兼容 Claude Code 插件子集）；
- stdio MCP 命令和 materializer 是**用户权限下的任意可执行程序**；
- MCP 进程只收到显式环境 allowlist；materializer 继承 host 环境；
- `SKILL.md` 可以把模型引向它的工具，因此安装 skill 也是信任决策。

这和 acp_prod 的 plugin-host/MCP 设计可以对照，但 Pizza Bot 明显是**单用户本地信任模型**，
不是多租户治理模型。

### 4.6 安全：local-first 是默认，不是口号

`SECURITY.md` 的关键控制：

- api-server 默认绑 `127.0.0.1`；
- 非 loopback 绑定必须同时设置 `PIZZA_API_TOKEN`（≥32 字符）和 `PIZZA_ALLOWED_ORIGINS`，
  否则启动失败；
- 除 `OPTIONS`、`/ping`、webhook 外都要 Bearer；token 常量时间比较；
- Origin allowlist + CORS；token 只在 header，不在 URL；
- 远程连接要求 HTTPS（或 SSH/VPN）；API 本身是 plain HTTP；
- webhook trigger 用 per-trigger secret 自认证，不需要全局 token；
- 桌面 provider secrets 走 Electron `safeStorage`；server 侧只存 env 引用；
- 本地文件夹必须显式 grant，默认只读；写权限单独开启；
- 数据根默认 `~/.pizza-bot-oss`，用户权限；SQLite 不支持多进程/多副本共享；
- **明确不支持**：公开互联网暴露、每用户授权、多用户共享 token、把 data root 挂到多个容器。

对一个本地产品，这是合理的诚实边界；对 acp_prod 这种多租户 headless runtime，不能直接套用
“一个共享 token”的模型。

## 5. 工程质量与维护状态

### 5.1 测试与 CI

- 190 个测试文件（静态计数）；
- `tests/langgraph-compat` 用真实生产路径
  `createPizzaBotAgent().streamProtocol()` + 脚本化模型，离线钉住：
  - `ProtocolEvent` envelope 形状；
  - 文本 delta 重建；
  - root `lifecycle:completed`；
  - orchestrator model token 的 namespace；
  - tool lifecycle + `values.files`；
  - HITL `input.requested` / `interrupted`；
  - 错误路径 `lifecycle:failed` 与工具错误恢复。
- CI：
  - Linux：build → typecheck → lint → test；
  - Windows：build → typecheck → test（对嵌套 cmd.exe 的偶发失败重试一次）；
  - standalone backend bundle + smoke；
  - Docker image；
  - Electron desktop `make` 并校验版本、payload、deb/rpm；
- 这说明它把“上游库变化”当作真实风险，用 conformance 测试隔离，而不是靠版本锁死。

### 5.2 工程优点

- 纯 core / 单一 runtime 包 / 组合根的依赖方向清楚；
- 子系统边界在文档里可执行（eslint layering rule）；
- checkpoint/store/app 分离，附件按引用存储；
- run registry、SSE replay、cancel-by-runId 这些“产品级”语义有明确代码；
- trigger occurrence 的恢复和 sleep/wake 处理考虑得比一般 demo 深；
- 安全文档明确写出“不支持什么”，而不是假装全能；
- 发布节奏稳定：约 6 个月 5 个 minor release，349 commits，30 个 open issue。

### 5.3 需要保留的判断

- 这是一个**年轻项目**（2026-06 创建），不是长期企业级验证过的平台；
- 贡献高度集中（Joseph Dolivo 270/349 commits），存在 bus factor；
- 当前有用例/测试，但本次没有复跑；
- 单用户、单进程、单 SQLite 的边界明确，不适合直接推断为多租户/HA 能力；
- 仍有已知架构债：streaming 层依赖已弃用的 v3（#251）、skill→subagent 结构待重构（#219）、
  per-minute system prompt 破坏 prompt cache（#279）、graph trigger/可视化未完成（#218）。

## 6. 与 acp_prod / Agent Groups 的对比

### 6.1 层次对照

| 维度 | Pizza Bot | acp_prod | features/agent-groups（设计） |
| --- | --- | --- | --- |
| 产品形态 | 本地优先桌面/浏览器/CLI Inbox | headless ACP runtime + 内嵌 WebUI + CLI，单二进制 | 运行时上的可选组治理平面 |
| Agent runtime | 内嵌 DeepAgents/LangGraph | 不自研；通过 ACP 适配外部 agent | 复用已有 ACP 会话，不自研 |
| 执行单位 | Thread + Run | AgentSession + Turn | Group + Member + Board |
| 协作拓扑 | 一个 orchestrator → 工具作用域 subagents | 多个独立 AgentSession；默认无 peer 消息 | 星型 Board；Coordinator/Worker/Verifier |
| 共享状态 | Thread checkpoint + app DB | EventLog + Turn/会话存储 | append-only Board + 成员游标 |
| 人的入口 | Unread / Action Inbox | API/CLI/WebUI + Approval/Escalation | Board/成员/验收；可加 WebUI |
| HITL | durable interrupt + Action | Approval/Escalation + Sentinel | Verifier/approval + Sentinel |
| Trigger | cron/webhook occurrence ledger | Trigger/Webhook/Sender/Channel | 组可被外部触发，但 Board 不替代 Trigger |
| 扩展 | MCP + skills + Claude Code plugin 子集 | MCP + plugin-host + Agent 注册 | `acp_group` MCP + BoardService |
| 多租户 | 单用户/单 token | workspace/environment 多租户 | Group 受 ws+env 约束 |
| 完成语义 | Unread 只是“结果到了” | 显式完成；Sentinel 不推断 | 显式完成 + Verifier 签收 |
| 部署 | 本地 Electron sidecar 或 standalone | 单二进制 headless | 同 acp_prod |

### 6.2 相似之处

- 都重视**后台运行与断线恢复**；
- 都有 durable 状态，不把 agent 自报当事实；
- 都有 HITL/审批，并把它作为产品的一部分；
- 都用 MCP 做工具扩展；
- 都用 SQLite 做本地持久化（但 acp_prod 是多租户运行时，Pizza Bot 是单用户产品）；
- 都强调“不要自研 agent 内核”（Pizza Bot 用 DeepAgents，acp_prod 用 ACP）。

### 6.3 关键差异：Inbox ≠ Board，Subagent ≠ Group Member

这是这次调研最重要的判断：

| 概念 | Pizza Bot | acp_prod/Agent Groups |
| --- | --- | --- |
| Thread | 一个用户对话/任务线程 | AgentSession 的 UI/产品投影（不等同） |
| Run | 一次后台执行，可重连 | Turn + supervisor 执行链 |
| Subagent | 同一 Thread 内的工具作用域 worker | 独立 AgentSession 或 ACP 内部 subagent（后者未接） |
| Inbox Unread | “有结果未看” | 可借鉴的会话/任务投影，不是 Board |
| Inbox Action | “有人工决策待处理” | Approval/Escalation 的产品投影 |
| Board | **不存在** | 组内共享 append-only 协作日志（设计） |
| @ mention / wait | **不存在**（skill 委派不是 @） | Board 的核心语义（设计） |
| Group handoff | 只在 #256 的未来提案中 | Board + Coordinator/角色（设计） |

Pizza Bot 的 “subagent” 不是“另一个 agent 加入群组”，而是 orchestrator 的一次工具调用：
它有独立上下文和工具面，但没有独立收件箱、没有 peer 消息、没有成员游标，也没有
“谁 @ 谁”的共享事实。**所以不要把 Pizza Bot 当作 group/board 的参考实现；它更适合作为
“人类如何查看/审批长时间 agent 工作”的参考。**

## 7. 可借鉴 / 不借鉴

### 7.1 可借鉴到 acp_prod

| 机制 | 在 acp_prod 的落点 | 价值 |
| --- | --- | --- |
| Unread / Action 双状态 | WebUI/会话列表投影；与 Turn/Sentinel/Approval 关联 | 用户离开后回来知道先看什么 |
| run 结束后的 durable maintenance | turn 结束后的 FTS/标题/预览/未读更新 | 不依赖客户端在线 |
| `since` 重放 + runId 取消 | SSE/WS 事件恢复；turn/run 级取消 | 断线/多端不丢进度 |
| trigger occurrence 账本 | Trigger run 的 pending/running/terminal 状态、崩溃恢复 | 避免“到点触发但不知道有没有跑” |
| durable HITL + Action | Approval/Escalation 的 UI 投影 | 人工决策不丢 |
| 附件引用而非 checkpoint 内联 | 大对象存储/事件载荷控制 | 避免状态膨胀 |
| conformance 测试 | ACP adapter / protocol 形状回归 | 上游变更早发现 |
| 依赖方向护栏 | core/ports 不反向依赖实现 | 运行时替换成本可控 |

具体建议（仅建议，不是已实现）：

1. 在 acp_prod 的会话/任务列表增加 **`unread` 与 `awaiting_action` 两个独立投影**，
   不要用 `turn.status` 一个字段兼任“完成/未读/待人”；
2. `turn.completed` / run end 后由服务端做 durable projection，客户端只消费；
3. SSE 事件继续保留 `seq` + `since`，断线重连不依赖客户端内存；
4. 若能引入 trigger occurrence，明确 `pending/running/succeeded/failed/dead` 和恢复策略；
5. 审批/升级的 resume 语义要有幂等边界，不能把“重放”当成“新执行”。

### 7.2 不应照搬

| 不照搬 | 原因 |
| --- | --- |
| DeepAgents/LangGraph 内核 | acp_prod 的边界是 ACP runtime，不是 agent 框架 |
| 单一共享 bearer token | 单用户模型，不适合多租户/多用户 |
| 一个 backend 进程/一个 SQLite data root | 不适合 HA/多副本 |
| skill 1:1 编译 subagent | 已知限制，Pizza Bot 自己也在 #219 重构 |
| 自定义 v3 streaming 层 | 依赖已弃用 API，Pizza Bot 自己开了 #251 迁移 |
| 把 Inbox 当完成 | Unread 只是“结果到了”，不是业务验收 |
| 把 subagent 当 group member | 没有 peer 消息/Board/成员游标 |
| 把本地文件 grant 当隔离 | 运行时明确不保证多 agent 文件隔离 |

## 8. 风险、限制与开放问题

| 风险/限制 | 证据 | 影响 |
| --- | --- | --- |
| 年轻项目、维护集中 | 2026-06 创建；270/349 commits 来自一位作者 | bus factor、长期支持不确定 |
| 单用户/单 token | `SECURITY.md` 明确不支持多用户、公开互联网 | 不能直接用于多租户 SaaS |
| 单进程/SQLite | 单 WAL、一个 backend 进程；data root 不能多副本 | 无 HA/水平扩展 |
| 插件/MCP 是任意代码 | stdio MCP、materializer 以用户权限运行 | 安装即信任；无强沙箱 |
| HITL 副作用幂等 | resume 从节点顶部重跑 | 非幂等工具可能重复执行 |
| streaming 层技术债 | #251：agent-level v3 已弃用 | 后续升级需迁移 |
| skill/subagent 结构债 | #219：skill 同时承担 agent 配置 | 子代理模型/组合能力受限 |
| prompt cache 问题 | #279：分钟级系统时间戳破坏缓存 | 成本上升（尚未修） |
| 没有 Board/group | 当前只有单 orchestrator + subagents | 不能做 peer 多 agent 协作 |
| 未来方向未落地 | #256 Todos/ambient agents/handoff 仍是提案 | 不能据此宣称已有“agent 同事”能力 |

开放问题（值得后续跟踪）：

1. #256 的 Todo/ambient agent/handoff 是否会把 Pizza Bot 推向“多 agent 协作”？
   目前设计是 **Todo ownership + reassign note + loop guard**，仍不是共享 Board。
2. #219 把 skills 与 agent definitions 拆开后，subagent 是否能独立选模型/组合技能？
3. #251 最终选择 native Agent Server protocol 还是 `stream()`？这会决定它的传输层寿命。
4. 单用户模型是否会在未来支持多用户/团队？当前文档明确说没有 per-user auth。
5. 它是否会把 Inbox 的 Unread/Action 语义开放成 API，供外部 orchestrator 使用？

## 9. 对 acp_prod 的行动建议

按“先产品、后运行时”的顺序：

### P1：会话/任务 Inbox 投影

- 为 AgentSession/Turn 增加 `unread` 与 `awaiting_action` 的服务端投影；
- 来源：
  - turn 成功/失败 → unread；
  - Approval/Escalation 等待 → awaiting_action；
  - 用户打开/确认 → 清 unread/action；
- 不要用 `turn.status` 兼任所有语义；
- 事件/审计仍以 EventLog 为准，Inbox 只是可重建投影。

### P1：run/turn 生命周期可恢复

- SSE/WS 事件保留 `seq` + `since`；
- 取消按 `run_id`/`turn_id` 匹配，避免晚到 abort 杀掉新执行；
- 客户端断线不应中断执行；
- 若进程重启，明确哪些 run 需要恢复、哪些只能标记 interrupted/failed。

### P2：trigger occurrence 账本

- 如果 acp_prod 的 Trigger 还没有 durable occurrence 状态，补 `pending/running/terminal`；
- 加崩溃恢复、attempt 上限、去重；
- 明确 sleep/wake 和“不重放已产生副作用”的边界。

### P2：HITL/Approval 幂等

- 审批恢复必须允许“同一个决定重放”；
- 明确哪些工具副作用必须幂等；
- UI 的 Action 队列应来自服务端 durable 状态，不是前端内存。

### 与 Agent Groups 的关系

- **不要把 Pizza Bot 的 Inbox 当成 Board。**
- 可以把 Inbox 作为 Agent Groups 的**人类监督面**：Board 负责成员协作，Inbox 负责
  “哪些组/会话需要人看/批”；
- 但 Group 的成员游标、`@` 唤醒、append-only Board 仍要按 `features/agent-groups` 设计单独实现。

## 10. 证据、方法与边界

### 10.1 已做

- `git clone` + `git fetch --unshallow`，读取完整 349 个 commits；
- 读取 `README.md`、`docs/ARCHITECTURE.md`、`SECURITY.md`、`ROADMAP.md`、`CONTRIBUTING.md`、
  `docs/RUNNING.md`、`docs/STANDALONE_BACKEND.md`、`docs/EXTENDING.md`；
- 读取关键源码：
  - `apps/api-server/src/routes-threads.ts`
  - `apps/api-server/src/routes-protocol.ts`
  - `apps/api-server/src/protocol-run-manager.ts`
  - `apps/api-server/src/agent-host.ts`
  - `apps/api-server/src/trigger-service.ts`
  - `packages/storage/src/threads.ts`
  - `packages/storage/src/thread-activity.ts`
  - `packages/storage/src/triggers.ts`
  - `packages/storage/src/run-maintenance.ts`
  - `packages/runtime-langgraph/src/index.ts`
  - `packages/core/src/protocol-types.ts`
- 读取 GitHub release `v1.4.0`、open issue #256/#219/#218/#251/#279、CI 配置；
- 统计代码行数、测试文件数、仓库元数据。

### 10.2 未做

- 没有 `npm install` / `npm test` / `npm run build`；
- 没有启动 Electron、浏览器或 standalone backend；
- 没有接真实模型 provider / MCP server / Google Workspace；
- 没有做 UI E2E、性能压测、安全测试；
- 没有复现 release 安装包。

因此本文的所有“行为”结论都来自**源码与官方文档**，不是运行实测。对于产品判断足够，
但不能当作验收报告。

### 10.3 直接来源

- Repository: <https://github.com/pizza-bot-app/pizza-bot>
- README: <https://github.com/pizza-bot-app/pizza-bot/blob/main/README.md>
- Architecture: <https://github.com/pizza-bot-app/pizza-bot/blob/main/docs/ARCHITECTURE.md>
- Security: <https://github.com/pizza-bot-app/pizza-bot/blob/main/SECURITY.md>
- Roadmap: <https://github.com/pizza-bot-app/pizza-bot/blob/main/ROADMAP.md>
- Release v1.4.0: <https://github.com/pizza-bot-app/pizza-bot/releases/tag/v1.4.0>
- Issue #256 (Todos/handoffs): <https://github.com/pizza-bot-app/pizza-bot/issues/256>
- Issue #219 (subagents/skills): <https://github.com/pizza-bot-app/pizza-bot/issues/219>
- Issue #218 (graph runs): <https://github.com/pizza-bot-app/pizza-bot/issues/218>
- Issue #251 (streaming migration): <https://github.com/pizza-bot-app/pizza-bot/issues/251>
- Issue #279 (prompt cache): <https://github.com/pizza-bot-app/pizza-bot/issues/279>

## 11. 一句话总结

**Pizza Bot 把“agent 跑得久”做成了“人回来能接着处理”的 Inbox：run 可断线、结果可分拣、
决策可审批、触发可恢复；但它的协作模型仍是“一个 orchestrator 调工具型 subagents”，
不是 acp_prod 正在设计的 Group + Board。**
