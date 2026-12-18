---
type: Reference Analysis
title: "01a · 共享白板深挖：Antigravity /swarm 的黑板机制"
description: "从协议、游标、唤醒、投影与失效模式拆解共享白板；给出 ACP Prod 的可移植边界与验证计划"
tags: [reference, shared-board, blackboard, agent-groups]
status: draft
sources:
  - id: swarm-article
    resource: https://mp.weixin.qq.com/s/KWO0LidKz5r283rUoxJJNw
    title: "Google悄悄大改了多智能体架构！（Datawhale，2026-12-02）"
    author: "team:datawhale"
    last_modified: "2026-12-02T15:56:52Z"
  - id: antigravity-swarm
    resource: https://antigravity.google/docs/swarm
    title: "Swarm (/swarm) · Google Antigravity Docs"
  - id: antigravity-blog
    resource: https://antigravity.google/blog/gemini-4-carbon-in-google-antigravity
    title: "Gemini 4 Carbon and /swarm · Google Antigravity Blog"
    last_modified: "2026-11-10T00:00:00Z"
  - id: chasen-teardown
    resource: https://duangblog.pages.dev/posts/antigravity-swarm-blackboard/
    title: "一块黑板如何承接一群 Agent：解读 Antigravity /swarm 的实现"
    author: "Duang / Chasen"
  - id: openswarm
    resource: https://github.com/neumyor/OpenSwarm/blob/HEAD/docs/ARCHITECTURE.md
    title: "OpenSwarm architecture · Antigravity swarm teardown"
---

# 01a · 共享白板深挖：Antigravity /swarm 的黑板机制

> 本文是 [01-reference-swarm.md](01-reference-swarm.md) 的加深入口，不是第二套需求，
> 也不改变 [02-requirements.md](02-requirements.md) 的 FR/NFR。它只回答一个问题：
> **Swarm 的共享白板为什么能支撑多 agent 协作，哪些机制可以移植到 ACP Prod，
> 哪些不能照搬。**
>
> 证据是分层的：Google 官方文档/博客（产品行为）、Datawhale 文章（二手拆解）、
> Chasen 的公开静态拆解（内部文件与运行时细节）、OpenSwarm（独立复刻）。
> 内部文件格式不是 Google 的公开契约，且会随版本变化；本文把它们标成“观察”，
> 不标成“协议保证”。

## 0. 结论先行

1. **共享白板不是一块可视化画布，而是一条只追加的协作日志 + 一套唤醒协议。**
   UI 上的 Board/Roster/Graph 都是这条日志的投影，不是事实来源。
2. **它是经典黑板架构（Blackboard Architecture）的 agent 版本。** 成员不互相私聊，
   只读写同一块共享工作区；Coordinator 和唤醒机制是控制组件。
3. 真正支撑协作的是五个原语：**全局 `seq`、成员游标、`@` 提及、零 token 等待、
   公开 Brief**。缺一个都会退化成“消息很多但没人知道下一步做什么”。
4. **可移植的是协作协议，不是 Antigravity 的原生内核。** ACP Prod 的正确形态是
   “运行时看板 + MCP 工具 + 现有 turn 队列”，不是再造一个 agent runtime。
5. **最危险的不是存储，而是唤醒。** 丢失唤醒、唤醒风暴、`@all`、游标回退、
   提示注入，任何一个都能让“看起来能跑”的看板在生产中失效。

## 1. 研究范围、来源与证据强度

| 来源 | 类型 | 能证明什么 | 不能证明什么 |
| --- | --- | --- | --- |
| Datawhale 文章，2026-12-02 | 二手分析 | 五层架构、看板行为、跑分与案例的叙述 | 内部文件格式、精确协议、当前版本行为 |
| Google Antigravity 官方文档/博客 | 一手产品文档 | `/swarm` 的公开行为：共享看板、Brief、Verifier、等待、Live Board/Graph | `board.jsonl` 的字段、唤醒实现、内部游标 |
| Chasen 公开拆解（Duang 转述），2026-11-22 | 第三方静态分析 | 三个文件、频道控制帧、四个游标、Stop Hook、Narrator 撤回等实现观察 | 官方契约、所有版本一致、独立复现 |
| OpenSwarm ARCHITECTURE | 独立复刻/拆解 | 星型看板、四个工具、@ 提及与 wait 的形状 | Google 内部实现细节 |
| 本机检查 | 环境核验 | 本机没有可直接复核的 `agy`/Antigravity 二进制 | 不能替代官方或第三方拆解 |

**证据边界：** 本文没有复现文章中的 SWE-sweep、Terminal-Bench 或 ts-rust 数据；
也没有在本机对 Antigravity 做二进制静态分析。凡是来自 Chasen/OpenSwarm 的文件名、
字段和时序，都应按“某一版本的实现观察”理解，不应直接写成 ACP Prod 的公开契约。

## 2. 白板到底是什么：从“聊天”到“黑板”

### 2.1 一句话定义

> **共享白板是一块只追加、带全局序号、可被成员按游标增量读取的协作消息日志；
> 成员通过点名唤醒彼此，运行时负责顺序、可见性、等待与投影。**

它同时承担三件事：

- **协作数据面**：任务 Brief、问题、diff 摘要、测试结果、验收结论都贴在同一处；
- **唤醒控制面**：`@name`/`@all`/`@#channel` 是“门铃”，不是普通抄送；
- **可观测面**：Board/Roster/Graph 从日志和成员状态投影出来，供人监督与回放。

### 2.2 它不是这些

| 容易混淆的东西 | 为什么不是 | 正确关系 |
| --- | --- | --- |
| 可视化白板/画布 | 画布是投影；事实在日志与成员游标 | UI 可替换，日志不可丢 |
| 群聊 | 群聊没有全局序号、游标、等待和成员范围 | 白板是受治理的群聊升级版 |
| Pub/Sub | Pub/Sub 不保存“谁读到哪”，也不负责成员唤醒 | 白板有持久游标与 wait |
| Workflow/DAG | 白板不规定节点依赖和自动下一步 | 编排仍由 Coordinator/Playbook 决定 |
| 共享上下文/共享记忆 | 成员仍有独立上下文；只共享显式帖子 | 帖子是数据，不是模型状态 |
| 文件系统/工作树 | 文件隔离由 workspace 模式处理 | 白板只传消息与引用 |
| 审计日志 | 审计关心谁做了什么；白板关心协作内容 | 两者可关联，但不能互相替代 |

### 2.3 星型拓扑

```mermaid
flowchart LR
    U["用户"] --> C["Coordinator<br/>已有 ACP 会话"]
    C -->|"post / read / wait"| B[("共享白板<br/>append-only log")]
    W1["Worker @parser"] <-->|"post / read / wait"| B
    W2["Worker @tests"] <-->|"post / read / wait"| B
    V["Verifier @verifier<br/>只读"] <-->|"read / verify"| B
    M["Monitor<br/>停滞巡检"] -->|"read / wake"| B
    B --> P["确定性投影"]
    P --> UI["Board / Roster / Graph"]
```

关键点：

- **没有 agent↔agent 私聊。** 所有协作消息经过白板；这使顺序、权限、审计和回放
  有一个统一入口。
- **Coordinator 不直接改业务代码。** 它拆任务、派活、判断结果、向用户汇报；
  具体执行由 Worker 完成。这样 Coordinator 的上下文不会被编译日志和大文件占满。
- **成员是独立上下文。** 每个 Worker 从干净上下文启动；它只收到自己的 Brief 和
  自己游标之后的帖子，不继承其他人的完整对话。
- **白板是星型，不是网状。** 星型牺牲一点“私聊便利”，换来顺序、可见性和治理；
  对跨厂商、跨 ACP agent 的场景，这是必要的。

## 3. 存储与消息模型

### 3.1 公开拆解观察到的文件

| 文件 | 角色 | 关键内容 | 事实性 |
| --- | --- | --- | --- |
| `board.jsonl` | 只追加日志 | 每行一条帖子：`seq`、`agent`、`text`、`time`；可带 `kind`、`channel`、`control`、`requestId` | 核心协作事实；第三方观察 |
| `members.json` | 成员花名册 | 会话 ID、角色、模型、workspace 模式、四个游标、状态 | 可重建的投影/缓存的一部分 |
| `swarm.json` | 锚点 | 版本、后端类型（本地 `local`）、`swarm_id` | 运行时定位信息 |
| `plan.json` | 静态计划 | Coordinator 写的阶段/分工/验收目标 | 新版用于确定性概览 |
| `view.json` | 旧版概览 | Narrator 生成的 ≤64KB 摘要 | 文章描述；后续拆解称已移除 |
| 成员 `transcript.jsonl` | 会话轨迹 | 每个成员的回合、工具调用、结束状态 | 判活与 UI 活动状态的输入 |

> 这些文件名和字段来自第三方拆解，不是 Google 官方 API。ACP Prod 不应把
> `board.jsonl` 当成必须兼容的外部格式；应该抽取它的**语义**，用数据库表实现。

### 3.2 一条帖子的最小字段

```json
{
  "seq": 17,
  "agent": "verifier",
  "text": "@parser #12 的路径统计有 2 处不一致，请重算后 @verifier。",
  "time": "2026-11-22T10:03:00Z",
  "channel": "main",
  "kind": "post"
}
```

建议在 ACP Prod 中显式建模，而不是把语义塞进正文：

| 字段 | 语义 | 约束 |
| --- | --- | --- |
| `seq` | 看板内全局递增序号 | 唯一、单调、不可复用；是游标与回放的锚 |
| `sender` | 发送成员 | 由会话 token 决定，客户端不能伪造 |
| `body` | 正文 | UTF-8、≤64KiB、拒绝 NUL；不可信数据 |
| `channel` | `main` 或 `#name` | 成员可见性按频道 ACL |
| `mentions` | 被点名的成员/组/频道 | 解析后存储；决定唤醒对象 |
| `refs` | 引用的历史 `seq` | 用编号引用，不复制全文 |
| `kind` | `post` / `control` | 控制帧也进日志，保证可重放 |
| `idempotency_key` | 重试键 | 同键同体返回原帖；异体冲突 |
| `created_at` | 时间 | 服务端时间；用于保留与审计 |

### 3.3 频道是事件溯源，不是配置表

公开拆解称，频道（`#parser`、`#ui` 等）的创建、订阅、退订、归档不是写一张独立配置表，
而是作为 `control` 消息追加到同一条 `board.jsonl`。侧边栏判断“某成员在某条帖子发出时
是否看得见”，靠重放日志中的控制帧（`channelsAt()` / `activeAt()`）；`members.json`
里的频道列表只是缓存。

这带来两个重要性质：

1. **单一事实来源**：频道可见性可以从日志重建；删掉缓存不会丢历史；
2. **时间点可见性**：回放时能回答“这条帖子当时对谁可见”，而不是只看当前订阅。

代价是：

- 控制帧和普通帖子共享一个 `seq` 空间，解析器必须理解版本；
- 频道操作也要权限、幂等、审计；
- 日志压缩/快照必须保留控制语义，否则回放会漂移。

> ACP Prod 的建议：**频道控制也走同一条 board 日志**，但用结构化 `kind=control`
> 字段，不把控制语义藏在正文。M1 可以先做“频道表 + 追加控制事件”的混合方案，
> 但投影必须能从事务日志重建。

### 3.4 为什么用“引用编号”而不是复制全文

文章和拆解都强调：成员用 `#12` 引用旧帖，不把对方的报告复制到自己的消息里。原因不是
省字符，而是：

- 复制会制造多个版本，后读的人不知道哪个是最新；
- 复制会把对方的上下文灌进自己的上下文，抵消“独立上下文”的隔离；
- 编号引用让白板成为唯一事实来源，讨论可以追溯；
- 对模型来说，“去读 #12”比“这是一份可能过期的摘要”更可靠。

## 4. 提及、频道与唤醒语义

### 4.1 四种提及

| 形式 | 作用 | 唤醒范围 | 建议约束 |
| --- | --- | --- | --- |
| `@name` | 点名一个成员 | 该成员 | 只有确实需要对方行动时才用 |
| `@group` | 点名一组同类成员（如 `@fix` 命中 `fix-1..fix-4`） | 组内成员 | 组名解析必须精确，避免前缀误伤 |
| `@#channel` | 点名一个频道 | 频道订阅者 | 频道 ACL 在发帖时校验 |
| `@all` | 全员广播 | 所有成员 | 仅 Coordinator/Operator；限流；默认不建议 |

另有 `#N` 引用，它**不是唤醒**，只是指向历史帖子。

### 4.2 提及是门铃，不是抄送

这是整个设计最容易被误用的地方：

- 每次 `@` 都会让被点名的成员**开始一整轮模型推理**，不是免费的通知；
- 因此规范要求“只点名下一个必须行动的人”；
- 把报告抄送给无关成员，会制造 token 成本和上下文污染；
- `@all` 是广播风暴的入口，必须单独授权和限流；
- `@#main` 被系统拦截，避免“点主频道”意外唤醒所有人（文章所述）。

### 4.3 频道可见性

- `main`：全员可见，适合 Brief、跨模块决策、验收结论；
- `#parser`、`#ui`：局部讨论，减少无关成员读板；
- 频道订阅/退订是控制帧，不是“当前配置”；
- 发帖时按**当时**的频道成员计算可见性；回放也按当时状态；
- 频道 ACL 与组成员资格是两层校验，不能只查一层。

## 5. 读、游标与等待：零 token 的关键

### 5.1 四个游标

公开拆解把成员进度拆成四个游标。它们不是重复字段，各自解决一个竞态：

| 游标 | 含义 | 为什么需要 |
| --- | --- | --- |
| `last_read_seq` | 成员实际读到的最新楼层 | `wait(since=...)` 必须传真实读过的位置；传“看板最新”会跳过工作期间的新帖 |
| `wait_since` | 从哪一楼开始等待 | 表示等待起点；失败回合也可能推进它，所以不能单独用它判断“是否静默失败” |
| `last_nudged_seq` | 系统增量催读提醒推到哪 | 防止重复注入“有新消息”提示 |
| `last_park_blocked_seq` | 最近一次休眠被拦截的楼层 | 记录丢失唤醒竞态；可用于诊断和测试 |

> ACP Prod 可以只暴露 `last_read_seq` 和 `wait_since` 给 MCP，但内部至少要保留
> “最后提醒位置”和“休眠拦截位置”，否则很难证明没有丢唤醒。

### 5.2 读语义

```text
read(since = last_read_seq, channel = main|#name, mentions_only = false)
  -> posts with seq > since, ordered by seq asc
  -> next_seq = max(seq) or since
```

- 读是幂等的；重复读同一段不会改变事实；
- 返回后客户端可能重读，消费端按 `(board_id, seq)` 去重；
- `mentions_only=true` 只返回点名自己的帖子，用于降低上下文；
- `limit` 必须有上限，避免一次拉回整块板；
- 游标只在成功消费后前进，不能因为“读请求发出”就前进。

### 5.3 `wait` 的生命周期

```mermaid
stateDiagram-v2
    [*] --> active
    active --> waiting: wait(since=N)<br/>且没有未读点名
    waiting --> active: @name / @all / @#channel
    waiting --> active: 超时或取消（ACP Prod 的有界版本）
    active --> killed: kill/remove
    waiting --> killed: kill/remove
    active --> failed: 会话失败
    waiting --> failed: 会话失败
```

Antigravity 的公开行为是：成员调用 `swarm_wait` 后进入 sleeping/waiting，等待期间
**不消耗模型 token**；只有新帖子点名它（`@name`）、广播（`@all`）或点名它所在频道
（`@#channel`）时，运行时注入一条唤醒消息，开始新回合。它不是定时轮询。

### 5.4 丢失唤醒（lost wakeup）是最关键的竞态

成员读完 #10，准备调用 `wait(since=10)`；就在“检查有没有新消息”和“真正挂起”之间，
#11 落地。如果这两步不是原子的，成员会睡死，#11 永远没人处理。

公开拆解观察到运行时用了 Stop Hook 一类的拦截：

```mermaid
sequenceDiagram
    participant W as Worker
    participant R as Runtime
    participant B as Board

    W->>B: read_board(since=10) -> #10
    W->>R: swarm_wait(since=10)
    B-->>R: #11 落地（点名 W）
    R->>R: 休眠前复查：存在未读点名
    R-->>W: 拦截休眠，注入 "new messages; read_board before waiting again"
    R->>R: last_park_blocked_seq = 11
    W->>B: read_board(since=10) -> #11
    W->>R: swarm_wait(since=11)
    R-->>W: 挂起，0 token
```

正确实现不要求照搬 Stop Hook；要求的是**检查与挂起在同一临界区**，或者用
“先注册 waiter，再复查 seq”的协议。ACP Prod 的实现应在数据库事务/内存锁内完成：

1. 读取 `head_seq` 与成员未读点名；
2. 若有未读点名，直接返回，不进入等待；
3. 否则注册 waiter；
4. 提交后再次检查 `head_seq`，若有新帖则取消等待并返回；
5. 发帖事务提交后唤醒匹配的 waiter。

这样无论“先发帖”还是“先等待”，都不会丢消息；最坏是重复唤醒，由消费端幂等吸收。

### 5.5 判活不能只信登记簿

另一个容易忽略的点：成员可能被用户消息、后台回调或其他路径唤醒，而花名册里的
`wake_mode` 还写着“等待”。公开拆解称侧边栏直接解析成员 `transcript.jsonl` 尾部：
只有停在“无工具调用的回复”或“`swarm_wait` 返回 DONE 的工具批次”才判 waiting，
否则算 working。

ACP Prod 的优势是运行时本来就知道 turn 状态：应以 Supervisor/Turn 状态为准，
而不是让 UI 或 agent 自报。Board 只提供“协作状态”，不替代执行状态。

### 5.6 零 token ≠ 零成本

- 等待期间不生成 token，是真的；
- 但每次唤醒都是完整的一轮模型推理，可能读文件、跑工具、写代码；
- 一个 `@all` 可能唤醒 N 个成员，成本是 N 轮；
- 文章给出的 5 成员网站检查案例，配额约为普通单 agent 的 4–5 倍；
- 因此必须同时有 mention 预算、组预算、速率限制和 `@all` 授权。

## 6. 观测、投影与监督

### 6.1 人看到的三块东西

官方文档和博客描述了 Swarm UI 的三个核心视图：

- **Board**：帖子流，显示发送者、接收者、楼层号、时间；未读帖子在 “New” 分隔线后；
- **Roster**：成员状态（`working` / `waiting` / `killed`）、最后发帖、所用模型；
- **Graph**：带权重的有向图，显示谁 `@` 了谁、往来次数；可拖动时间轴回放。

这些视图都应该是**确定性投影**：从 board 日志、成员状态和 transcript 计算出来，
不是由另一个模型“总结”出来。

### 6.2 Narrator 的撤回：一个值得记住的架构决定

Datawhale 文章描述了一个常驻 `@narrator`：只读 `board.jsonl`，把当前阶段、
各 workstream 状态、已完成目标和待决策问题写进 ≤64KB 的 `view.json`，供前端概览。

但 Chasen 的拆解称，最新版 `swarm_pane/SKILL.md` 明确写着 “Don’t add a narrator;
this Overview replaces it.” 原因很直接：

- 每来一条帖子就唤醒一个模型重写摘要，成本随帖子数线性增长；
- 摘要永远比日志慢半拍；
- 模型生成的 `view.html` 是不可信代码，需要一整套沙箱，复杂且不必要；
- 新版改为 Coordinator 写静态 `plan.json`，前端用确定性代码把 `board.jsonl`、
  transcript 工具步骤和 `[done]` 标记拼成实时概览。

**设计结论：能用确定性代码算出来的视图，不要交给常驻模型维护。** 这与本仓库
`03-architecture.md` 中“Narrator 是确定性投影、不调用 LLM”的决定一致。

### 6.3 Monitor：巡检的是“没人推进”，不是“有人没说话”

文章和拆解给出的 Monitor 规则：

- 每 3 分钟检查一次（cron `*/3 * * * *`）；
- 只要还有成员 `working`，本轮结束；
- 任务未 `[done]`，且包括 Coordinator 在内所有成员都 `waiting`/`stopped`，才介入；
- 五类停滞：结果没点名接收者、Coordinator 未处理新消息、被点名成员不回复、
  成员互相等待、Coordinator 未派下一步；
- 同一死锁约 10 分钟（3 个检查周期）只提醒一次；
- 连续 3 次告警无响应，或看板约 15 分钟无新消息，Monitor 休眠；新帖可再唤醒；
- 判断“被点名却没动静”看 `last_post_seq`，不是 `wait_since`，因为失败回合也会推进后者。

这里的工程含义：

- Monitor 是**兜底**，不是主调度；正常情况下靠 `@` 唤醒；
- 必须有去重、退避、休眠，否则告警本身会烧配额；
- 规则必须可测试；不要让“监控 agent”自己成为不可预测的故障源；
- ACP Prod 采用确定性 `GroupMonitor`，复杂诊断可以另开只读 agent，但不让它直接改业务状态。

### 6.4 公开 Brief 与上下文护栏

公开拆解总结了五道护栏，值得直接借鉴：

1. **任务书公开**：新增成员时把 `@name <brief>` 贴到板上；Brief 写明 owns /
   forbidden / done_when。任何成员都能看到分工，Coordinator 即使上下文被压缩也能从板上恢复。
2. **新成员游标从当前 head 之后开始**：只收到自己的 Brief，不把开局所有 Brief 读进上下文。
3. **引用而不复制**：用 `#N` 引用旧帖；`@name` 是唤醒，不是抄送。
4. **读写分离**：每 2–4 个写成员配 1 个只读 Verifier；并发写用独立 worktree/clone。
5. **fork**：可以从某个成员的对话历史 fork 出新成员，减少冷启动重读；但 fork 出来的
   成员仍是独立会话，不共享后续上下文。

另有一条权限边界：公开拆解称 Worker 会话默认没有 `<subagents>` 权限，不能直接调用
生图/浏览器子代理，需要 Coordinator 代为调用。这说明“角色工具集”不仅是提示词，
还应该是运行时权限。

## 7. 为什么这套设计有效

| 机制 | 解决的问题 | 代价 |
| --- | --- | --- |
| 单一 append-only 日志 | 事实分散、版本冲突 | 日志增长、需要保留/压缩 |
| 全局 `seq` | 顺序与引用 | 单板写入是热点 |
| 成员游标 | 重复读、上下文膨胀 | 游标状态与清理复杂 |
| `@` 门铃 | 空闲成员不轮询 | 误用会唤醒风暴 |
| 零 token 等待 | 长任务待机成本 | 唤醒延迟、丢失唤醒竞态 |
| 公开 Brief | 分工不清、文件冲突 | 公开信息可能泄漏 |
| 独立 Verifier | 自评偏差、盲区 | 额外配额与延迟 |
| 确定性投影 | 黑盒、摘要漂移 | 投影逻辑要维护 |
| 星型而非 P2P | 权限/顺序/审计 | 多一跳、Board 成瓶颈 |

文章给出的适用边界也很重要：**任务能按目录、模块或检查对象拆成互不冲突的子任务，
且有自动化测试/独立验收时，才适合 swarm；顺序型任务拆开反而更差。** 白板不会自动
让任务可并行，它只是让可并行的任务更容易协作。

## 8. 失效模式与防护

| 失效 | 触发 | 症状 | 防护 | 验收 |
| --- | --- | --- | --- | --- |
| 丢失唤醒 | read 与 wait 非原子 | 成员永久 waiting，帖子无人处理 | 事务内复查 + waiter 注册后复查 + 幂等唤醒 | 并发竞态测试 10k 次无漏 |
| 重复帖子 | 客户端重试 | 同一任务被派两次 | `idempotency_key`；同键同体返回原帖 | 重试计数与消息数一致 |
| 序号重复/空洞 | 并发写、崩溃恢复 | 回放错位、游标跳消息 | 单写者/事务分配 seq；恢复时校验连续性 | 并发发帖后 `1..N` 完整 |
| 游标回退 | 客户端传错 since | 重复读或跳过消息 | 服务端只允许前进；越界 409 | 负向测试 |
| 日志截断/半行 | 崩溃、磁盘满 | 解析失败、丢最后一条 | fsync/事务；启动校验；快照恢复 | kill -9 后恢复测试 |
| 看板无限增长 | 长期运行 | 读放大、存储膨胀 | 保留期、快照、trim 事件、未读保护 | 清理后游标仍有效 |
| 提及风暴 | 循环 @、`@all` | 配额暴涨、队列拥塞 | 速率限制、@all 仅 coordinator、去重、预算 | 压测与滥用测试 |
| 静默失败 | 成员回合失败但不发帖 | 全员等待 | Monitor 用 `last_post_seq` 判活；失败事件 | 故障注入 |
| Monitor 误报/疲劳 | 规则太敏感、重复提醒 | 打扰、额外 turn | 去重窗口、退避、休眠、人工接管 | 误报率与唤醒次数 |
| Coordinator 单点 | 崩溃/被劫持 | 全组停摆 | 人工接管；不自动选举；stalled 事件 | 崩溃 E2E |
| Verifier 橡皮图章 | 同模型/同上下文/无证据 | 假验收 | 独立上下文、只读、跨模型、重跑测试 | 写工具被拒 + 证据核对 |
| 提示注入 | 帖子正文含指令 | 成员执行危险动作 | 帖子是数据不是指令；权限/审批/预算 | 注入用例 |
| 发送者伪造 | 客户端自报身份 | 责任不清、越权 | sender 由 token/session 决定 | 伪造请求 403 |
| 敏感信息泄漏 | 公开板贴 secret | 跨成员/日志泄漏 | 禁止 secret；审计脱敏；频道 ACL | 扫描与审计 |
| 远端缺口 | NDJSON 流断档 | 本地状态落后 | 检测 seq 不连续，拉全量快照重同步 | 断网/跳号测试 |
| 文件冲突 | 多成员共享 workdir | 覆盖改动 | 独立 worktree/clone；ownership；Verifier | diff 冲突测试 |

其中“丢失唤醒”“提及风暴”“提示注入”应作为 P0 级设计约束，而不是实现后再补。

## 9. 映射到 ACP Prod：可移植与不可移植

### 9.1 当前基线

ACP Prod 已经有：

- `Agent` 共享定义与 `AgentSession` 独立实例；
- Supervisor + Turn 队列 + 持久化 turn/output；
- EventLog、SSE/WS、审计、usage、Sentinel；
- `acp_prod` MCP server 与 `acp_group` 的既有设计；
- SQLite 单一写入路径；
- 明确禁用 `fs/*` / `terminal/*`，不管理 agent 文件系统。

ACP Prod 没有：

- 会话间共享看板；
- 跨会话 `@` 唤醒；
- 组成员游标；
- 组级预算/停滞巡检/只读 Verifier 的实际实现；
- ACP 对等 agent 协议（ACP 是 1 Client ↔ 1 Agent）。

因此正确做法不是“让两个 agent 直接对话”，而是：

```text
Agent → 现有 MCP 工具 → BoardService → SQLite/EventLog
                                      ↓
                               wait / wake
                                      ↓
                         Supervisor → Turn 队列 → AgentSession
```

白板是**协作数据面**；真正执行仍然走 `P-TURN`，不新增第二套执行引擎。

### 9.2 机制映射

| Antigravity 机制 | ACP Prod 落点 | 状态 | 决定 |
| --- | --- | --- | --- |
| 共享看板 + `seq` | `group_message` + board `seq` | 设计已有，未实现 | 采用 |
| 成员游标 | `group_cursor` | 设计已有，未实现 | 采用；保留四个内部游标语义 |
| `@name/@group/@all` | mention parser + wake matcher | 设计已有，未实现 | 采用；`@all` 限权 |
| `@#channel` / 频道 | 频道 ACL + 控制帧 | 设计已有，需细化 | 采用 |
| 零 token 等待 | `acp_group_wait` 长轮询 + turn 注入兜底 | 设计已有，未实现 | 采用；必须有界 |
| 公开 Brief | `group_member.brief` | 设计已有 | 采用 |
| 独立 Verifier | `verifier` 角色 + read-only | 设计已有；缺口 G-GRP-03 | 先补只读策略 |
| Monitor | 确定性 `GroupMonitor` | 设计已有 | 采用；不调用 LLM |
| Narrator | 确定性投影/`plan.json` 风格 | 设计已有 | 采用；拒绝常驻 LLM narrator |
| 工作树 | `workspace_policy` 元数据 | 设计已有；缺口 G-GRP-02 | 外部化 |
| 模型热切换 | agent 自己的配置 | 缺口 G-GRP-05 | 不在运行时强制 |
| Board UI/Graph | WebUI 组视图 | 缺口 G-GRP-07 | M3 |
| 默认 `/swarm` | 默认不注入 `acp_group` | 设计已有 | 保持默认关闭 |

### 9.3 ACP Prod 的领域模型建议

在现有 [04-domain-model.md](04-domain-model.md) 基础上，把白板相关字段明确到可实现：

| 实体 | 关键字段 | 不变量 |
| --- | --- | --- |
| Board | id, group_id, workspace_id, environment_id, head_seq, status, retention | 一个组一个 active board；跨租户不可见 |
| BoardMember | board_id, session_id, role, status, brief, joined_at | sender 必须是 active member |
| BoardPost | id, board_id, seq, kind, sender_session_id, channel, body, mentions, refs, idempotency_key, created_at | `(board_id, seq)` 唯一；只追加；body 不进事件/审计 |
| BoardChannel | board_id, name, acl, created_seq, archived_seq | 可见性按发帖时状态计算 |
| BoardCursor | board_id, session_id, channel, last_read_seq, wait_since, last_nudged_seq, last_park_blocked_seq | 只前进；清理不能静默丢未读 |
| BoardWait | board_id, session_id, since_seq, channel, mentions_only, deadline, status | 注册/唤醒原子；超时不推进游标 |
| BoardView | board_id, plan_json, projection_json, updated_at | 只读投影；可从日志重建 |

存储建议：

- **SQLite 是事实来源**，不是 `board.jsonl`。ACP Prod 已有单写者与事务；
  用表 + 唯一约束比多进程追加文件更可控。
- 可选提供 JSONL 导出/导入，用于互操作、调试或离线回放；导出不是运行时真相。
- 如果采用事件溯源频道，`kind=control` 与普通 post 在同一事务日志中；
  另建投影表作为缓存，并提供重建命令。
- 保留期默认 7 天（与现有设计一致），清理前保护未读窗口；清理发
  `group.board.trimmed` 事件，客户端据此 resync。

### 9.4 接口与工具

不新增第二套工具名；沿用现有 `acp_group_*` 设计：

| 工具 | 用途 | 关键约束 |
| --- | --- | --- |
| `acp_group_post_message` | 发帖 | 成员身份；幂等；body ≤64KiB；`@all` 限权 |
| `acp_group_read_board` | 增量读 | `since_seq`、频道、`mentions_only`、limit |
| `acp_group_wait` | 等待唤醒 | 有界 timeout；注册/复查原子；超时不推进游标 |
| `acp_group_status` | 组/成员/预算 | 只读；按成员范围 |
| `acp_group_brief` | 读自己的 Brief | 只读；不泄漏他人 Brief |
| `acp_group_verify` | Verifier 结论 | 只读角色；证据字段 |
| `acp_group_spawn_member` / `acp_group_assign` / `acp_group_kill_member` | 成员治理 | operator/审批；M2 |

事件沿用现有 `group.message.posted`、`group.wait.woken`、`group.wait.timeout`、
`group.stalled`、`group.wake.injected`、`group.board.trimmed`；事件只带
`seq/channel/sender/mentions/body_len`，**不带正文**。看板正文通过受权限保护的
读取接口获取，不复用事件流。

### 9.5 对 ACP 现实约束的改造

| Swarm 原生 | ACP Prod 必须改造的原因 |
| --- | --- |
| 运行时可直接结束成员回合 | ACP agent 的工具调用/回合由 agent 适配器控制；`wait` 必须是 MCP 长工具或有界长轮询 |
| 运行时可直接注入系统消息 | 通过 Supervisor 的 turn 注入/恢复路径，不能绕过 turn 队列 |
| 运行时管理 worktree | ACP Prod 不做 fs/terminal；只存 `workspace_policy`，由外部执行 |
| 模型热切换 | 模型属于 agent 配置；运行时只分配 agent/角色 |
| Worker 默认无 subagent 权限 | ACP Prod 通过工具注入与 scope 控制；不假设 agent 内部权限 |
| 文件即事实 | 多进程/多租户下文件不适合做唯一事实；用 SQLite 事务 |

### 9.6 与 Sentinel 的关系：同一控制面，不同触发器

共享白板的 `@` 唤醒和 acp_prod 的 Sentinel **像，但不是同一个东西**。更准确的分类是：

- **Board 唤醒**是“有事件发生了”的**中断/路由**；
- **Sentinel**是“会话在等待中是否已经异常”的**监督/升级**；
- Swarm 的 **Monitor** 才更接近 Sentinel；`@` 门铃本身不是 Sentinel。

| 维度 | 共享白板唤醒 | Sentinel |
| --- | --- | --- |
| 触发 | 新帖子点名成员、`@all`、`@#channel` | `Tick(now)` 扫描 `waiting` 且超过 `classify_after_seconds` 的会话 |
| 信号 | 一条具体的协作消息 | 等待时长、硬阻塞、预算耗尽、循环/重复、分类器结论 |
| 作用域 | 一个组/一块板/一个频道 | 一个会话（或工作区策略覆盖的会话） |
| 状态 | `seq`、成员游标、等待游标 | `supervision_state`：`waiting`、`nudge_count`、`held`、`last_report_sig`、`completed_at`、episode |
| 动作 | 唤醒目标成员，开始一轮 turn | `nudge`（注入提醒回合）、`escalate`（开 Escalation + Notifier）、`noop` |
| 时效 | 事件驱动，通常秒级 | 周期扫描，取决于阈值/tick |
| 目标 | 让“该干活的人”立刻看到消息 | 发现“没人推进/卡住/需要人”的状态并升级 |
| 人类出口 | 默认没有；人可以看 Board | `Escalation` + Notifier/回复 token |
| 完成语义 | 帖子不等于完成 | 也不推断完成；完成只来自显式声明 |
| 失败模式 | 丢失唤醒、提及风暴、游标回退 | 漏检、误报、重复 nudge、分类器失败、通知失败 |

**为什么容易觉得像：**

1. 两者都在解决“会话停住了，怎么把它推起来”；
2. 两者最终都可能走同一条 **turn 注入**路径；
3. 两者都需要去重、幂等、持久化，不能靠 agent 自报；
4. 两者都不等于“任务完成”。

**为什么不能合并成一个概念：**

- Board 唤醒只知道“有人发了一条点名消息”，**不知道“没人发消息”**。如果 Worker 忘了
  `@verifier`，或成员静默失败，白板本身不会发现；这正是 Monitor/Sentinel 的价值。
- Sentinel 不知道频道、`@group`、引用楼层和成员游标；它按会话状态扫描，不能替代
  Board 的消息路由。
- Board 是组内协作的**正常主路径**；Sentinel 是会话治理的**异常兜底**。把正常路径
  也做成定时扫描，会引入延迟和空转；把异常兜底做成纯事件驱动，又会在“没有事件”时失效。
- Board 的动作通常由成员发帖触发；Sentinel 的 `escalate` 要开 Escalation、走 Notifier、
  等待人类回复，权限和审计边界不同。

**组合关系（建议）：**

```text
正常协作:
  Worker wait(since=N)
    └─ 新帖 @Worker  → 运行时唤醒 → Worker turn

异常兜底:
  GroupMonitor（组级，确定性）
    └─ 全员 waiting / 忘 @ / 长时间无新帖 → 注入唤醒或发 group.stalled
  Sentinel（会话级，策略驱动）
    └─ waiting 超阈值 / 硬阻塞 / 预算 / 循环 → nudge 或 escalate → Notifier/人
```

实现时要避免双唤醒：同一条“成员等待”不能同时被 Board 唤醒、GroupMonitor 注入和
Sentinel nudge 三次。建议明确优先级：

1. **Board 的定向 `@` 唤醒优先**：有明确消息时，按消息唤醒，不额外 nudge；
2. **GroupMonitor 只处理“组内没有任何定向事件”的停滞**，并记录 `group.stalled`；
3. **Sentinel 只处理会话级策略**（超时、硬阻塞、预算、循环、需要人），不重复处理
   已有 Board/GroupMonitor 动作的同一 episode；
4. 所有注入都带 `source`（`board` / `group_monitor` / `supervision`）和幂等键，
   便于审计与去重。

一句话：**Board 唤醒是“消息到了”，Sentinel 是“该有人管了”；前者是协作事件路由，
后者是监督策略引擎。** 两者共享 turn 注入通道，但不应共享触发语义。

### 9.7 Board 的作用域与 `@xxx` 语义

这里要区分三个层次，不能把“同一个 workspace”直接等同于“同一块板”：

| 层次 | 关系 |
| --- | --- |
| Workspace | 租户/资源/配额边界；同一个 workspace 只是允许协作的前提 |
| Group | Board 的归属单位；组必须属于同一个 `workspace_id + environment_id` |
| Member | 只有 `group_member` 中的 active 会话才能读/写这块 Board |

因此：

- **同一个 workspace 内的 agent 不一定能操作同一块 board。** 只有被加入同一个
  Group 的会话才有 `acp_group` 工具；非成员即使同 workspace，也没有看板权限。
- **一块 Board 属于一个 Group，不是整个 workspace。** 一个 workspace 可以有多个
  Group/多块 Board；v1 一个会话最多属于一个 active Group（见
  [04-domain-model.md](04-domain-model.md) 的不变量）。
- **不同 environment 不共享。** `dev` 与 `prod` 即使同一 workspace，也不能进同一组。
- **默认关闭。** 未编组会话没有 Board 工具、没有 Board 事件，行为与改造前一致。

关于 `@xxx`，当前设计要分清“语义”和“当前契约”：

| 形式 | 当前设计 | 说明 |
| --- | --- | --- |
| `@sess_xxx` | 支持 | `mentions` 是 session id 列表；服务端按成员表解析、唤醒 |
| `@all` | 支持但受限 | 仅 coordinator/operator；限流；不能作为普通 worker 的广播按钮 |
| `@#channel` | 参考设计，未冻结 | 频道存在；但“点名频道唤醒订阅者”的语义尚未写进当前 MCP 契约 |
| `@parser` 这类别名 | **尚未纳入当前契约** | 需要给 `GroupMember` 增加组内唯一的 handle/display_name，并在写入前解析为 session id |

如果产品要支持人类友好的 `@xxx`，建议：

1. `GroupMember` 增加 `handle`（组内唯一、大小写/空白归一化）；
2. 发帖时把 `@handle` 解析成 `mentions: ["sess_..."]` 再持久化，**板上不存裸别名**；
3. 别名冲突/前缀歧义直接 422，不做模糊匹配；
4. `@all` 仍只允许 coordinator/operator；`@#channel` 需要单独的频道 ACL；
5. `handle` 变更只影响后续解析，不改变历史消息的 session id 引用。

一句话：**Board 是“组内共享”，不是“workspace 内自动共享”；`@` 的唤醒语义成立，
但当前契约的 `@` 指向 session id，`@parser` 这种别名还需要补成员 handle 设计。**

### 9.8 当前 acp_prod 的多 Agent 协作形态盘点

必须把“当前已实现”和“本目录的设计”分开：

| 形态 | 当前状态 | 实际语义 | 是否多 Agent 协作 |
| --- | --- | --- | --- |
| 外部编排多个 AgentSession | 已实现 | Operator/API/CLI 创建多个会话并分别投递 turn；MCP 只暴露本会话/触发器，没有 peer 消息总线 | 是，但中心化、靠外部控制 |
| 共享 workdir / 文件系统 | 已实现（环境能力） | 多个会话可指向同一目录；文件是隐式协调媒介，运行时不做锁/合并 | 是，弱协作、易冲突 |
| Trigger / Webhook | 已实现 | 向目标会话注入 turn，或创建 ephemeral 会话；是入站触发，不是组消息 | 单向，不是对话 |
| Channel（外部通道） | 已实现 | 外部 IM/邮件的入站/出站；可把消息送到会话，但不是内部 Board | 外部集成，不是组协作 |
| Sentinel | 已实现 | 按会话监督 `waiting`、nudge/escalate；不做成员间消息路由 | 监督，不是协作通信 |
| EventLog / WebSocket / SSE | 已实现 | 运行时事件广播与观测；不是寻址消息，不可当成员收件箱 | 否 |
| ACP subagent / child session | 协议有描述，运行时未接 | Agent 自己拥有的父子会话；ACP Prod 当前没有 `subagent_update`/`session_message` 处理 | 否（当前不可用） |
| Group + Board | **仅设计，未实现** | 同一 Group 的 active 成员共享一块 append-only Board，支持 post/read/wait/@ | 设计目标 |
| Playbook | **仅调研/设计，未实现** | 程序化编排多个 AgentSession；不是 Board，也不是 mail | 设计目标 |

结论：

- **当前 acp_prod 没有 group mail，也没有 board。**
- 当前实际可用的多 Agent 方式只有：外部编排多个独立 AgentSession、共享 workdir、
  trigger/webhook 注入、外部 Channel、Sentinel 监督；这些都是“中心化控制/外部集成”，
  不是 agent 之间的共享会话。
- **features/agent-groups 选择的是 Board，不是 group mail。** Board 是一块共享的
  append-only 协作日志，成员按 `seq`/游标读取，用 `@` 唤醒；它没有每个成员的独立
  收件箱、投递回执或邮件线程语义。

如果产品需要“group mail”，那是另一种资源模型：每个成员一个 inbox、逐收件人投递、
未读/已读、主题/线程、重试/退信；当前设计没有这些，也不建议把 Board 硬叫成 mail。
Board 的目标是**共享事实与协作顺序**，不是替代电子邮件。

## 10. 最小可行特性切片

如果只做一件事，做 **Board + Cursor + Wait**；不要先做华丽 UI。

| 优先级 | 切片 | 验收 |
| --- | --- | --- |
| P0 | 追加/读取/幂等/全局 `seq` | 并发发帖序号连续；重试不重复 |
| P0 | 成员游标与增量读 | `since_seq` 不丢不重；重启后有效 |
| P0 | `@name/@group/@#channel` 解析与唤醒 | 只唤醒目标；`@all` 被拒/限流 |
| P0 | 有界 `wait` + 丢失唤醒防护 | 竞态测试无漏；等待 0 token |
| P0 | 成员/租户/频道隔离 | 非成员 404/403；跨租户不可见 |
| P0 | 默认关闭 | 非组会话工具列表/事件无变化 |
| P1 | 确定性 Board/Roster/Graph 投影 | 回放一致；无 LLM 摘要 |
| P1 | Monitor 停滞巡检 | 五类停滞可复现；去重/休眠 |
| P1 | Verifier 只读验收 | 写被拒；证据可核对 |
| P2 | 组预算/pause/kill | 软/硬限生效 |
| P2 | WebUI 组视图 | Board/Graph 可操作；无横向溢出 |
| P2 | 远端 NDJSON/缺口重同步 | 断流后可恢复 |

这与 [08-roadmap.md](08-roadmap.md) 的 M1/M2/M3 一致；本文不另立里程碑。

## 11. 验证计划（进入实现前必须补）

以下不是“已通过”的验收，而是实现前应冻结的判别性实验。每条都要有可复跑证据，
不能把设计文档当实现证明。

| 假设 | 实验 | 通过判据 |
| --- | --- | --- |
| H1 顺序 | 50 个并发 post | `seq` 为 `1..N`，无重复/空洞；按 seq 读与写顺序一致 |
| H2 幂等 | 同 key 同体重试 100 次；同 key 异体 | 同体返回同一消息；异体 409；消息数不膨胀 |
| H3 不丢唤醒 | 10k 次 read/wait 与 post 交错 | 不存在“有未读点名但成员 sleeping”；拦截计数可解释 |
| H4 零 token | 等待 5 分钟再唤醒 | 等待期间无 turn/token 增量；唤醒 P95 < 1s（本地） |
| H5 提及范围 | `@name`、`@group`、`@#channel`、`@all` | 只唤醒目标；`@all` 非授权 403/限流；`@#main` 被拦截 |
| H6 频道重放 | 构造创建/订阅/退订/归档控制帧 | 每个 seq 的可见性重放 = 在线投影；无漂移 |
| H7 重启/清理 | kill -9、trim、快照恢复 | 游标有效；未读不静默丢失；重复读可去重 |
| H8 压力 | 16 成员、100 msg/s、64KiB 上限 | post p99 在预算内；内存/队列有界；无热点崩溃 |
| H9 安全 | 跨租户、伪造 sender、注入正文、secret 扫描 | 404/403；不提升权限；事件/审计无正文 |
| H10 投影 | 从日志重建 Board/Roster/Graph | 与在线投影一致；无 LLM 依赖；无 XSS |

建议的测试层次：

- **单元**：seq 分配、mention parser、cursor 前进、wait 注册/复查、频道重放；
- **组件**：MCP 参数/错误、REST handler、角色/ACL；
- **集成**：真实 SQLite + 重启 + 并发 + trim；
- **E2E**：coordinator + 2 workers + verifier；一批消息、一次唤醒、一次停滞；
- **安全**：跨租户、伪造、注入、`@all` 滥用；
- **性能**：100 msg/s、16 成员、64KiB 边界。

## 12. 不建议照搬的部分

| 不照搬 | 原因 | ACP Prod 的做法 |
| --- | --- | --- |
| Antigravity 原生 harness | 不自研 agent 内核；跨厂商是产品前提 | MCP + 现有 Supervisor |
| 只把 `board.jsonl` 当唯一事实 | 多进程/事务/租户治理不足 | SQLite 事实 + 可选 JSONL 导出 |
| 常驻 LLM Narrator | 每帖一次推理、摘要慢半拍、沙箱复杂 | 确定性投影/静态 plan |
| 默认 `/swarm` | 成本 4–5 倍；顺序任务更差 | 默认关闭、按组启用 |
| 无限制 `@all` | 唤醒风暴、配额爆炸 | 仅 coordinator/operator + 限流 |
| 运行时管理 worktree | 扩大执行面，违反现有安全边界 | 外部 workspace；只存策略 |
| 模型热切换 | 模型归 agent 供应商/配置 | agent 自己决定 |
| agent 自批高风险动作 | 权限提升 | 审批 + 审计 + 预算 |
| 无界等待 | 会话/连接泄漏 | 有界 wait + timeout + 取消 |
| 文件共享当隔离 | 覆盖改动 | worktree/clone + ownership + Verifier |

## 13. 开放问题与建议

| 问题 | 选项 | 建议 |
| --- | --- | --- |
| 看板作用域 | 组 / workspace / session | v1 一组一板；跨组不共享 |
| 事实来源 | 文件 / SQLite / 混合 | SQLite 事实；JSONL 只导出 |
| 频道模型 | 配置表 / 事件溯源 / 混合 | 事件日志 + 投影表；保证可重放 |
| wait 传输 | MCP 长轮询 / SSE / turn 注入 | MCP 有界长轮询为主，turn 注入兜底 |
| Monitor | LLM agent / 确定性服务 | 确定性服务；诊断可另开只读 agent |
| 摘要 | LLM narrator / 静态 plan + 投影 | 确定性投影 |
| 保留 | 永久 / TTL / 快照 | TTL + 快照；未读保护 |
| 大正文 | 贴板 / 对象存储引用 | 大输出进对象存储，板上只放引用 |
| 跨机 | 单机 / NDJSON 远端 | 先单机；预留 seq 缺口重同步 |
| UI | 先 API / 先 Graph | 先 Board/Roster；Graph 后置 |

## 14. 与现有设计文档的关系

- [01-reference-swarm.md](01-reference-swarm.md)：五层架构与借用/改造/拒绝的宽视图；
- 本文：共享白板的协议级深挖、失效模式与验证计划；
- [03-architecture.md](03-architecture.md)：BoardService/WaitService/GroupMonitor 的模块边界；
- [04-domain-model.md](04-domain-model.md)：Group/Member/Message/Cursor/Budget 的实体与状态机；
- [05-interface-contract.md](05-interface-contract.md)：REST/MCP/事件的契约增量；
- [06-security-governance.md](06-security-governance.md)：信任边界、注入、审批与审计；
- [07-acceptance.md](07-acceptance.md)：FR/NFR 追踪与 E2E 发布门。

本文不新增 FR，不修改契约，不声称任何实现已完成。它唯一改变的是设计评审时的
**证据标准**：共享白板必须先证明唤醒正确性和隔离，再谈 UI 与体验。

## 15. 来源、引用与证据对照

### 15.1 主要来源

1. Datawhale，《Google悄悄大改了多智能体架构！》，2026-12-02，
   <https://mp.weixin.qq.com/s/KWO0LidKz5r283rUoxJJNw>。
   本文使用其五层架构、`board.jsonl`、`@#channel`、零 token wait、Graph、Monitor/Narrator
   等叙述；跑分与案例数据未独立复现。
2. Google Antigravity，《Swarm (/swarm)》，<https://antigravity.google/docs/swarm>。
   用于确认共享消息板、公开 Brief、Verifier、等待、Live Board/Roster/Graph 等公开行为。
3. Google Antigravity Blog，《Gemini 4 Carbon and /swarm》，2026-11-10，
   <https://antigravity.google/blog/gemini-4-carbon-in-google-antigravity>。
   用于确认 append-only board、zero-token idle、Graph replay、worktree 等产品描述。
4. Duang/Chasen，《一块黑板如何承接一群 Agent：解读 Antigravity /swarm 的实现》，
   <https://duangblog.pages.dev/posts/antigravity-swarm-blackboard/>。
   用于 `board.jsonl`/`members.json`/`swarm.json`、四个游标、Stop Hook、频道事件溯源、
   Narrator 撤回等实现观察；第三方来源，未独立复核。
5. OpenSwarm，《ARCHITECTURE》，
   <https://github.com/neumyor/OpenSwarm/blob/HEAD/docs/ARCHITECTURE.md>。
   用于独立复刻视角的星型看板、四工具、@ 门铃、park guard 等交叉印证。

### 15.2 冲突与取舍

| 主题 | 文章说法 | 后续拆解说法 | 本文取舍 |
| --- | --- | --- | --- |
| Narrator | 常驻 `@narrator` 写 `view.json` | 最新版移除；`plan.json` + 确定性前端 | 采用确定性投影；拒绝常驻 LLM |
| 看板文件 | `board.jsonl` | 还有 `members.json`/`swarm.json`/`plan.json` | 把文件当观察；ACP Prod 用 DB |
| Monitor | 默认后台角色 | LLM agent + cron + 休眠 | ACP Prod 用确定性服务 |
| 频道 | 可创建子频道 | 控制帧事件溯源 | 采用事件日志 + 投影 |
| 等待 | 只有 @ 才唤醒 | 默认 mentions_only，Stop Hook 防竞态 | 采用有界 wait + 原子复查 |

### 15.3 本文不声称的事情

- 不声称 ACP Prod 已实现共享白板；
- 不声称 Google 内部文件格式是稳定契约；
- 不声称文章中的性能数字已被复现；
- 不声称 `@all`、Monitor、Verifier 可以直接照搬到任意 ACP agent；
- 不声称“零 token 等待”等于“零成本协作”。
