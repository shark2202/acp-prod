---
type: Design
title: "13 · 控制流图（CFG）与数据流图（DFG）"
description: "控制流图（CFG）与数据流图（DFG）：回合、生命周期、机制、热更新"
tags: [architecture, design]
status: stable
---

# 13 · 控制流图（CFG）与数据流图（DFG）

> 本文把 02/03/05/09/12 的行为与数据关系画成可核对的模型：**控制流**回答“系统按什么顺序做决定”，**数据流**回答“数据从哪来、写到哪、谁能看”。
> 图是**语义模型**，不是实现绑定；节点名对应组件职责，边对应真实调用/事件。所有图使用 Mermaid，CI 做语法校验。

相关文档：[02-architecture.md](02-architecture.md)（组件与隔离）、[03-domain-model.md](03-domain-model.md)（资源与状态机）、[05-mechanisms.md](05-mechanisms.md)（五大机制）、[09-config-and-mcp.md](09-config-and-mcp.md)（配置面）、[11-prd.md](11-prd.md)（FR 与验收）、[12-access-plane.md](12-access-plane.md)（接入面与跨面一致性）。

## 0. 记法与边界

- **节点**：`[步骤]`；**判定**：`{"条件"}`；**终止**：`(["终态"])`。
- **同步** `-->`；**异步/事件** `-.->`；**外部系统** 用 `[(...)]` 或独立 subgraph。
- **单一执行原语**：所有“让 agent 干活”的路径最终都进入 `Turn` 注入（§2），没有第二条执行路径。
- **安全点**：配置/生命周期变更只对“未来工作”生效，不撕裂进行中的回合、已 reserve 的消息、已打开的升级（§10）。
- **单写者**：SQLite 写入串行（`BEGIN IMMEDIATE`）；事件、outbox、状态在同一事务。

## 1. 组件拓扑（控制面总览）

```mermaid
flowchart TB
    subgraph Surfaces["接入面"]
        CLI["CLI"]
        API["HTTP API /v1"]
        WS["WS /v1/ws"]
        FILE["JSON 文件"]
        MCP["MCP 工具"]
    end

    subgraph Control["控制面"]
        AUTH["鉴权 / scope / 环境"]
        RES["资源服务"]
        REC["Config Reconciler"]
        EVT["EventLog + SSE/WS 投影"]
    end

    subgraph Runtime["运行时"]
        SCH["Scheduler"]
        SUP["ACP Supervisor"]
        CH["Channel Host"]
        SND["Sender Worker"]
        SEN["Supervision Evaluator"]
        NOT["Notifier"]
        OBX["Outbox Dispatcher"]
    end

    subgraph Data["持久化"]
        DB[("SQLite WAL / Postgres")]
        OBJ[("对象存储 / 本地目录")]
        FS[("agent 工作目录")]
        AGENT[("外部 ACP Agent 进程")]
    end

    CLI --> AUTH
    API --> AUTH
    WS --> AUTH
    FILE --> REC
    MCP --> AUTH
    AUTH --> RES
    REC --> RES
    RES --> DB
    RES --> EVT
    EVT --> DB
    SCH --> SUP
    CH --> SUP
    SEN --> SUP
    SEN --> NOT
    NOT --> SND
    NOT --> CH
    SUP --> AGENT
    SUP --> DB
    SUP --> FS
    SUP --> EVT
    SND --> DB
    SND --> OBJ
    CH --> DB
    OBX --> DB
    EVT -.-> WS
    EVT -.-> API
```

原则：控制面与运行时只通过**持久资源 + 事件日志 + outbox** 耦合；进程重启不改变正确性。

## 2. 回合控制流（核心执行路径）

```mermaid
flowchart TD
    A(["POST /v1/sessions/{id}/turns<br/>或 WS 命令 turn.create"]) --> B["鉴权 + scope + 环境过滤"]
    B --> C{"会话存在且未关闭?"}
    C -->|否| C1(["404 / 409 session_closed"])
    C -->|是| D{"Idempotency-Key 命中?"}
    D -->|是, 同 body| D1(["返回原 turn 202"])
    D -->|是, 异 body| D2(["409 idempotency_conflict"])
    D -->|否| E{"队列未满?"}
    E -->|否| E1(["429 queue_full + retry_after"])
    E -->|是| F["事务: INSERT turn(queued) + event + outbox"]
    F --> G(["202 turn_id"])
    G -.-> H["Supervisor 领取 queued turn"]
    H --> I{"会话进程存活?"}
    I -->|否| I1["resume / load / 启动进程"]
    I1 --> I2{"恢复成功?"}
    I2 -->|否| I3(["turn failed + session failed + 事件"])
    I2 -->|是| J["session/prompt"]
    I -->|是| J
    J --> K["session/update* 归一为事件"]
    K --> L{"收到 prompt 响应 / state_update?"}
    L -->|取消| L1["stop_reason=cancelled"]
    L -->|超时| L2["session/cancel + 宽限 + 杀进程组"]
    L -->|错误| L3["turn failed"]
    L -->|正常| L4["stop_reason=end_turn 等"]
    L1 --> M["事务: UPDATE turn(终态) + event + outbox"]
    L2 --> M
    L3 --> M
    L4 --> M
    M --> N(["turn.completed/failed/cancelled"])
    N -.-> O["领取下一条 queued（单活跃）"]
```

关键不变式：`202 ≠ 完成`；同会话单活跃；事件按 `seq` 单调；取消只终止当前回合，保留队列其余条目。

## 3. 会话生命周期（状态机）

```mermaid
stateDiagram-v2
    [*] --> provisioning: session/new 请求（managed）或网关接管（gateway）
    provisioning --> idle: initialize + session/new 或 resume
    provisioning --> failed: 握手失败 / 版本不符
    idle --> running: 领取 turn
    running --> idle: turn 正常结束
    running --> waiting: ask_user / 等待回复
    running --> failed: 崩溃 / 超时 / 不可恢复
    waiting --> running: client input / channel reply / approval
    idle --> suspended: idle_ttl 到期，回收进程
    waiting --> suspended: idle_ttl 到期（保留 escalation）
    suspended --> provisioning: 下次输入触发 resume
    failed --> provisioning: 显式 retry 或下次输入
    idle --> closed: DELETE session
    waiting --> closed: DELETE session
    failed --> closed: DELETE session
    suspended --> closed: DELETE session
```

注意：回收（`suspended`）≠ 删除；会话记录、事件、升级、绑定、触发器都保留，下一次输入走 resume。恢复失败必须**明确失败**，不得静默新建。

## 4. Scheduler 控制流

```mermaid
flowchart TD
    T(["Scheduler tick"]) --> A["SELECT 到期的 triggers（租约抢占）"]
    A --> B{"有到期项?"}
    B -->|否| T
    B -->|是| C{"enabled 且未超 limits?"}
    C -->|否| C1["停用 / completed + 事件"] --> A
    C -->|是| D{"会话忙?"}
    D -->|是| E{"concurrency"}
    E -->|queue| E1["入队等待"]
    E -->|skip| E2["记录 skipped + last_error"] --> A
    E -->|replace| E3["取消当前回合 → 再注入"]
    D -->|否| F["计算 next_run_at（UTC）"]
    E1 --> F
    E3 --> F
    F --> G{"错过策略 misfire?"}
    G -->|skip| G1["last_run_at=now，不补跑"]
    G -->|run_once| G2["补一次 catch_up=true"]
    G -->|run_all| G3["补 N 次（默认 1，封顶 10）"]
    G1 --> H["注入 turn(source=trigger)"]
    G2 --> H
    G3 --> H
    H --> I["更新 last_run_at/run_count + 事件"] --> A
```

一次性触发器（`one_shot` / `at` / `delay`）执行后 `enabled=false` 且 `completed=true`；cron 统一 UTC，`timezone` 仅展示；`delay` 在提交时物化为 `next_run_at`，重启不重算。

## 5. Webhook 控制流

```mermaid
flowchart TD
    A(["POST /hooks/{endpoint_key}"]) --> B["鉴权前限流"]
    B --> C{"body ≤ max_body_bytes?"}
    C -->|否| C1(["413 body_too_large"])
    C -->|是| D{"时间戳在 ±5min?"}
    D -->|否| D1(["401 signature_expired"])
    D -->|是| E{"HMAC 正确?"}
    E -->|否| E1(["401 signature_invalid"])
    E -->|是| F{"endpoint 存在且 active?"}
    F -->|否| F1(["404 endpoint_not_found"])
    F -->|是| G{"去重键命中窗口?"}
    G -->|是| G1(["202 duplicate + 原 delivery_id"])
    G -->|否| H["事务: INSERT delivery(verified) + outbox"]
    H --> I["匹配 triggers（method + JSONPath）"]
    I --> J{"匹配数"}
    J -->|0| J1["delivery=no_match（仍 202）"]
    J -->|>=1| K["delivery=matched"]
    K --> L["异步: 注入 turn(source=webhook)"]
    J1 --> M(["202 accepted + delivery_id"])
    L --> M
```

Ingress **绝不调用 agent**：验签→持久化→匹配→入队→202。`no_match` 不是错误，保留投递供事后重放（`POST /v1/webhook-deliveries/{id}/replay`，不重新验签）。

## 6. Channel 控制流

```mermaid
flowchart TD
    subgraph Inbound["入站"]
        I0(["平台消息"]) --> I1["Plugin 归一 send"]
        I1 --> I2["Host: 去重 binding+platform_message_id"]
        I2 --> I3{"重复?"}
        I3 -->|是| I4(["丢弃 + 事件"])
        I3 -->|否| I5{"allowlist + binding active?"}
        I5 -->|否| I6(["channel.rejected"])
        I5 -->|是| I7["注入 turn(source=channel)"]
    end

    subgraph Outbound["出站"]
        O0["会话事件"] --> O1["归一 5 类 message/question/error/files/idle"]
        O1 --> O2{"该 binding 队列未满?"}
        O2 -->|否| O3["丢最旧 + seq 缺口事件"]
        O2 -->|是| O4["有序入队"]
        O2 --> O4
        O4 --> O5["Plugin 渲染并投递平台"]
        O5 --> O6["ack"]
    end
```

插件按三种形态运行（§4.9）：`process` 是独立进程，崩溃只影响该 channel；`builtin` / `source` 与 Host 同进程，用 panic 隔离。单向通道必须显式标记，不能作为 Sentinel 回复入口。

### 6.1 Channel 插件生命周期（插件化）

```mermaid
flowchart LR
    D["discover（plugins.json / plugins/）"] --> V{"manifest + config_schema 校验?"}
    V -->|失败| V1(["channel failed + 告警"])
    V -->|通过| SP["构造模块（process 则 spawn）"]
    SP --> H["hello/welcome：协议与能力协商"]
    H -->|不兼容| V1
    H --> ST["start + health"]
    ST --> RUN["收发：send / output / ack"]
    RUN -->|版本升级| DR["drain 绑定 → stop → 重启"]
    DR --> ST
    RUN -->|崩溃| V1
```

Host 不链接平台 SDK；插件无 DB 直连、凭据由 Host 注入、失败域仅本通道；协议/能力不足即 `failed`，不静默降级。详见 [05-mechanisms.md](05-mechanisms.md) §4.9。

## 7. Sender 控制流

```mermaid
flowchart TD
    A(["POST /v1/messages"]) --> B{"kind == sender.type?"}
    B -->|否| B1(["422 kind_type_mismatch"])
    B -->|是| C["事务: INSERT message(accepted) + 幂等"]
    C --> D(["202 message_id"])
    D -.-> E["Sender Worker 领取"]
    E --> F["事务 reserve: 抑制/URL策略/幂等/日配额/可用性"]
    F --> G{"可发送?"}
    G -->|否| G1["suppressed / duplicate / quota_exceeded + 释放配额"]
    G -->|是| H{"type"}
    H -->|email| H1["SMTP/ESP 投递"]
    H -->|webhook| H2["签名 POST（固定 URL, 防 SSRF）"]
    H1 --> I["provider 回执 / 退信 / 投诉"]
    H2 --> J{"响应状态"}
    J -->|2xx| K["delivered"]
    J -->|timeout/5xx/429| L["重试（指数+抖动）"]
    J -->|其他 4xx| M["failed"]
    L --> N{"超过 max_attempts?"}
    N -->|否| H2
    N -->|是| M
    M --> O["死信 + 可 replay（沿用 message_id）"]
    I --> K
    I --> P["bounced/complained → 抑制名单"]
```

先 reserve 再投递：并发下不超发、不越权外发；失败释放配额。email 回复经 provider webhook / IMAP + conversation token 接回同一会话，找不到 token 进 `unrouted` 不丢弃。

## 8. Sentinel 控制流（含内嵌异常识别）

```mermaid
flowchart TD
    T(["Evaluator tick"]) --> A["取 waiting 且 idle ≥ classify_after_seconds"]
    A --> A0{"completed_at 已设置?"}
    A0 -->|是| T
    A0 -->|否| B{"有候选?"}
    B -->|否| T
    B -->|是| C{"硬阻塞?"}
    C -->|是| ES1["escalate(blocker) 不调 LLM"]
    C -->|否| D{"nudge_count ≥ max_nudges?"}
    D -->|是| ES2["escalate(heartbeat) 不调 LLM"]
    D -->|否| E{"wait_reason=ask_user / permission?"}
    E -->|是| ES4["escalate(question / permission)"]
    E -->|否| F{"异常检测命中?"}
    F -->|response_timeout| F1["anomaly.detected → cancel + escalate(blocker)"]
    F -->|response_duplicate| F2["anomaly.detected → nudge；超 max_repeats → escalate(loop)"]
    F -->|否| G["分类器（一次 LLM，严格 JSON）"]
    G --> H{"verdict"}
    H -->|continue| H1["nudge（注入提醒回合）"]
    H -->|needs_human| H2["escalate(blocker)"]
    H -->|errored/坏 JSON| H4["不动作 + 指标 +1，下窗口再试"]
    ES1 --> N["Notifier 按 notify_order"]
    ES2 --> N
    ES4 --> N
    F1 --> N
    F2 --> N
    H1 --> T
    H2 --> N
    H4 --> T
    N --> R{"至少一个通知成功?"}
    R -->|是| R1["escalation.awaiting_reply"]
    R -->|否| R2["记录仍 open + notify_failed 重试"]
    R1 -.-> RP["人回复"]
    RP --> RS["token/唯一open/thread 解析 + allowlist"]
    RS --> RT{"会话存活?"}
    RT -->|是| RU["注入 turn(source=supervision_reply)"]
    RT -->|否| RV["resume；失败则 escalation.reply_failed"]
    RU --> RX(["escalation.resolved + 清 token"])
    RV --> RX
```

**没有 DONE 分支。** 完成只来自显式声明（agent 经 `acp_session_complete`，或人经 API/CLI）：应用后写 `supervision_state.completed_at`、发 `supervision.completed`、关闭当前 episode 的 open escalation（`resolution=completed`），之后 tick 直接跳过。运行时不得从 `end_turn`、plan 或分类器推断完成（[15 §7.1](15-pause-vs-done.md)）。

确定性优先：超时用计时器、重复用归一相似度，LLM 分类器只做模糊停车的补充，失败时**不**当作 continue。阈值与动作落 `SupervisionPolicy`；`enabled=false` 只记事件不动作。

### 8.1 Sentinel 模块化（只有 Notifier 可插件化）

```mermaid
flowchart LR
    P["supervision.modules（per session）"] --> DET["detectors[]：内建确定性"]
    P --> CLS["classifier：内建"]
    P --> ACT["actions[]：内建"]
    P --> NOT["notifiers[]：内建或插件"]
    DET -.-> CFG["§8 判定顺序（detector 先于 classifier）"]
    CLS -.-> CFG
    ACT -.-> CFG
    NOT -.-> CFG
```

- `detectors` / `classifier` / `actions` 只能引用内置模块，**不接受插件**；只有 `notifiers` 可含内置名或 `plugins.json` 注册的 notifier（`kind=notifier`）。
- 模块名 = 内置名或注册 key；**未知模块 → apply 整份拒绝**。模块名用点分隔命名空间（`^[a-z0-9][a-z0-9._-]{0,62}$`，不含冒号）。
- detector 确定性、禁 LLM/网络，超时/失败=不动作（fail-safe）；classifier 坏输出=`errored` 不动作；`actions` 永不含 `approval.decide`。
- 模块化 ≠ 独立进程：notifier 有三种集成形态（§4.9）——`builtin`（随二进制）、`source`（Go 源码包构建期链接）与 Kernel 同进程；只有 `process`（外置独立进程）需隔离。模块只允许管理员安装/注册，agent 不能改 `entrypoint`。
- 与 §8 的判定顺序一致：更换 notifier 不改变“确定性优先”与动作词表。详见 [05-mechanisms.md](05-mechanisms.md) §5.11。

### 8.2 Kernel ↔ Notifier 边界（控制流 / 数据流）

Kernel 拥有策略、状态与执行；**唯一跨出的接口是 Notifier**（消息发/收）。Notifier 只回答“这条通知经哪条通道发出、回复从哪条通道接回”，只通过**有界 Notification 信封**与 **Delivery/Reply 结构**与 Kernel 交汇，不触碰 DB/EventLog/session。detector/classifier/action 内建在 Kernel，不跨边界。接口定义见 [05-mechanisms.md](05-mechanisms.md) §5.12。

```mermaid
flowchart TB
    subgraph N["Notifier 模块（可替换：内置同进程 / 外部进程）"]
        SEND["Send(Notification)"]
        RECV["ReplySink(Reply)"]
    end
    subgraph K["Kernel（拥有策略、状态、执行）"]
        T["取候选 + 确定性优先判定"]
        DET["内建 detector"]
        CLS["内建 classifier"]
        V["校验输出 + 仲裁 + 决策"]
        PLAN["固定 verb 计划"]
        X["唯一执行原语（inject Turn / cancel）"]
        E["escalation 状态机"]
        ROUTE["回复路由 token→唯一 open→thread→丢弃"]
        AUD["去重 + 持久化 + 审计"]
        DB[("SQLite / Postgres（仅 Kernel）")]
        T --> DET --> V
        T --> CLS --> V
        V --> PLAN
        PLAN --> X
        PLAN --> E
        X --> AUD
        E --> AUD
        AUD --> DB
    end
    E -->|Notification 信封（≤16KiB，脱敏）| SEND
    SEND -.->|Delivery| E
    RECV -.->|Reply（不可信）| ROUTE
    ROUTE -->|按 token/thread 归属| E
```

- **数据流**：`Notification` 信封单向出 Kernel（只读、有界、脱敏，无内部 `session_id`）；`Delivery`/`Reply` 单向回 Kernel。Notifier 不能反向读取 DB 或事件日志，也不能索取信封之外的数据。
- **控制流**：判定、最终写操作（注入 Turn、cancel、状态迁移、持久化）与回复归属解析**只**发生在 Kernel 的 `T → DET/CLS → V → PLAN → X/E → AUD` 与 `ROUTE → E`；Notifier 只收发，不发起写、不解释 token。
- **失败**：Notifier 超时/坏输出/崩溃都收敛为 fail-safe（该 notifier `failed`，按 `notify_order` 下一个；全部失败则保持 `open` 重试）；入站坏回复/未知 token 丢弃。确定性路径既不依赖 classifier 也不依赖 notifier（§5.12.5）。

## 9. 审批控制流

```mermaid
flowchart TD
    A(["agent: session/request_permission"]) --> B["创建 Approval(kind=permission) + 事件"]
    B --> C{"会话策略"}
    C -->|approve-reads 且读类| C1["自动批准"]
    C -->|非交互无人值守| C2["默认 deny（fail closed）"]
    C -->|需人工| D["等待 decide"]
    D --> E{"decide 结果"}
    E -->|approve + remember?| E1["写 per-tool 规则"]
    E -->|deny| E2["拒绝"]
    E -->|超时 5min| E3["按 deny 处理"]
    E1 --> F["返回 allow 选项"]
    C1 --> F
    E2 --> G["返回 reject 选项"]
    E3 --> G
    F --> H["工具继续"]
    G --> I["工具不执行"]
    B -.-> J{"回合结束/取消?"}
    J -->|是| J1["撤销未决审批；迟到批准无效"]
```

调用 `turns` 的模型不能自批；MCP 不暴露 `approval.decide`。

## 10. 配置热更新控制流（一致性关键）

```mermaid
flowchart TD
    subgraph In["变更入口"]
        F["文件 watcher（500ms 防抖）"]
        P["POST /v1/config/apply / PATCH"]
        M["MCP 写工具"]
    end
    F --> L[".acp-prod/.lock + apply 互斥"]
    P --> L
    M --> L
    L --> A["解析 JSON"]
    A --> B["Schema + 语义校验 + 引用解析"]
    B --> V{"全部合法?"}
    V -->|否| V1["整份拒绝 → .acp-prod/rejected/ + config.rejected"] --> Z(["线上不变"])
    V -->|是| C["diff + 读 expected_generation / file_hash"]
    C --> D{"冲突?"}
    D -->|是, 非幂等| D1["409 config_conflict → .conflicts/"] --> Z
    D -->|否| E["单事务: 资源行 + generation++ + 事件 + outbox + applied.json"]
    E --> G["发布 config.changed{keys, generation}"]
    G --> H{"Capabilities.Writeback?"}
    H -->|是| H1["原子回写: tmp → fsync → rename; 更新 file_hash"]
    H -->|否| H2["仅 DB 生效"]
    H1 --> I["worker 失效缓存，在安全点收敛"]
    H2 --> I
    H1 --> H3{"回写失败?"}
    H3 -->|是| H4["writeback_pending 重试；重启对账修复"]
```

保证：原子、单调、快照读、幂等、不丢写、有界陈旧、可回滚、重启安全（02 §5.2.4）。MCP token scope **不热更新**。

## 11. 失败与恢复控制流

```mermaid
flowchart TD
    A{"失败类型"} -->|agent 崩溃| A1["回合失败 + 会话 failed + 退避重启"]
    A -->|supervisor 节点宕机| A2["租约过期 → 其他节点接管；resume 失败明确报错"]
    A -->|数据库不可用| A3["API 503 快速失败；supervisor 停止领取；不无界排队"]
    A -->|WS/SSE 客户端慢| A4["有界缓冲溢出 → lag/resync"]
    A -->|webhook 洪峰| A5["endpoint 限流 → 429；已接收不丢"]
    A -->|磁盘满| A6["写/回写失败 → 告警 + 暂停非关键写"]
    A1 --> R["恢复路径"]
    A2 --> R
    A3 --> R
    A5 --> R
    R --> B{"优雅停机?"}
    B -->|是| B1["停止接新回合 → 进行中到安全点或 cancel → 保存 → 回收进程组"]
    B -->|否| B2["重启后: 重算 hash + applied/DB 对账；outbox 重放；幂等防重复"]
```

## 12. 控制流不变量

| # | 不变量 | 验证点 |
| --- | --- | --- |
| C1 | 单一执行原语 | 所有机制都只注入 Turn；无第二执行路径 |
| C2 | ingress 不等待 agent | webhook 只到 202；agent 异步 |
| C3 | 事件不驱动 agent | 事件消费者不得直接调用 agent 进程 |
| C4 | 安全点生效 | 进行中回合/已 reserve 消息/已开升级不被撕裂 |
| C5 | 有界 | 每队列/缓冲/帧/响应体有上限，溢出显式 |
| C6 | fail closed | 无人值守未批、非法配置、DB 损坏 → 拒绝而非放行 |
| C7 | 幂等 | 回合/消息/delivery/trigger run 有唯一键 |
| C8 | 单写者 | SQLite `BEGIN IMMEDIATE`；agent I/O 不在 DB 关键路径 |
| C9 | 恢复不静默 | resume/load 失败明确报错，不新建“看起来一样”的会话 |

## 13. 数据实体与存储（DFG 视图）

```mermaid
erDiagram
    WORKSPACE ||--o{ ENVIRONMENT : stages
    ENVIRONMENT ||--o{ AGENT : registers
    ENVIRONMENT ||--o{ SESSION : owns
    AGENT ||--o{ SESSION : instantiates
    SESSION ||--o{ TURN : runs
    AGENT |o--o{ TRIGGER : targets
    SESSION |o--o{ TRIGGER : schedules
    TRIGGER }o--|| WEBHOOK_ENDPOINT : consumes
    WEBHOOK_ENDPOINT ||--o{ WEBHOOK_DELIVERY : receives
    SESSION ||--o{ APPROVAL : requests
    SESSION ||--o| SUPERVISION : supervises
    SUPERVISION ||--o{ ESCALATION : opens
    SENDER_POOL ||--o{ SENDER : contains
    SENDER ||--o{ MESSAGE : emits
    CHANNEL ||--o{ CHANNEL_BINDING : serves
    SESSION ||--o{ CHANNEL_BINDING : binds
    WORKSPACE ||--o{ EVENT : emits
    WORKSPACE ||--o{ EVENT_SUBSCRIPTION : configures
```

| 数据 | v1 存储 | 规模化 | 生命周期/保留 | 谁能读 |
| --- | --- | --- | --- | --- |
| Workspace/Env/User/Key | SQLite | Postgres | 长期 | API（脱敏） |
| Agent/Session/Turn | SQLite | Postgres | 会话删除前 | API/CLI/WS |
| Trigger/Webhook/Delivery | SQLite | Postgres | 定义长期；delivery 30d | API/CLI |
| Sender/Pool/Message/Suppression | SQLite | Postgres | 消息 30d；抑制长期 | API/CLI |
| Channel/Binding | SQLite | Postgres | 定义长期 | API/CLI |
| Supervision/Escalation/Approval | SQLite | Postgres | 升级持久；审批 30d | API/CLI |
| Event | SQLite + 归档 | Postgres 分区 | 30d 可调 | API/WS/SSE（过滤） |
| Outbox | SQLite | Postgres | 投递成功后归档 | 仅 runtime |
| 转录/附件/原始审计 | 本地对象目录（可选 S3） | 对象存储 | 按保留策略 | 签名 URL |
| agent 工作目录 | 本地盘 | 节点本地盘 | 会话生命周期 | agent + supervisor |
| 队列/租约/applied | SQLite | Postgres | 运行态 | 仅 runtime |

## 14. 写路径（谁写什么）

```mermaid
flowchart LR
    subgraph Writers["写入来源"]
        W1["API / CLI / WS"]
        W2["Webhook Ingress"]
        W3["Scheduler"]
        W4["Supervisor"]
        W5["Sender Worker"]
        W6["Channel Host"]
        W7["Sentinel"]
        W8["Reconciler"]
    end
    W1 --> RS["资源服务"]
    W8 --> RS
    RS --> TX["单事务: 资源行 + 事件 + outbox + 审计"]
    W2 --> TX
    W3 --> TX
    W4 --> TX
    W5 --> TX
    W6 --> TX
    W7 --> TX
    TX --> DB[("SQLite / Postgres")]
    TX --> EVT["EventLog（seq）"]
```

- **声明式资源**写：资源行 + `generation++` + 领域事件 + outbox + `applied.json`（一次事务）。
- **运行时记录**写：状态机迁移 + 事件 +（必要时）outbox；状态是真相，事件是信号。
- **审计**：所有写附带 `actor/surface/request_id`；只追加。

## 15. 读路径

| 读者 | 读什么 | 途经 | 一致性 |
| --- | --- | --- | --- |
| API/CLI | 资源、列表、快照 | DB 读事务（WAL 快照） | 读己之写；单次快照 |
| WS/SSE | 事件流 | EventLog 投影 → 有界 fanout | 按 `seq`；断线续传 |
| SDK/TUI | 快照 + 实时 | `GET snapshot` + WS/SSE | 先快照后订阅 |
| 运维 | 诊断/备份 | CLI `db`（只读/备份） | 锁保护 |
| agent | 自身机制状态 | MCP 工具 → API | 按 scope 过滤 |
| 外部系统 | 事件回调 | outbox → signed POST | at-least-once |

## 16. 关键数据流

### 16.1 回合数据流

```mermaid
flowchart LR
    IN["input.text + resources"] --> Q["turn_queue(idempotency)"]
    Q --> SUP["Supervisor"]
    SUP --> AG["ACP Agent（stdio）"]
    AG -->|session/update| NORM["事件归一"]
    NORM --> EVT["EventLog（seq）"]
    NORM --> OBJ["转录/大对象（storage_ref）"]
    NORM --> OUT["outbox（回调）"]
    EVT --> WS["WS/SSE"]
    SUP -->|prompt 响应| TURN["turn 终态 + usage"]
    TURN --> EVT
```

大对象（转录全文、附件、原始 JSON-RPC）**不入事件**，只放 `storage_ref`。

### 16.2 Webhook → 回合

```mermaid
flowchart LR
    EXT["外部系统（签名）"] --> ING["Ingress"]
    ING --> DEL["webhook_deliveries（唯一键）"]
    DEL --> MATCH["匹配 triggers"]
    MATCH --> TQ["turn_queue(source=webhook)"]
    TQ --> AG["Agent"]
    AG --> EVT["EventLog"]
    EVT --> CB["客户回调 / Sender"]
```

### 16.3 Sender 数据流

```mermaid
flowchart LR
    AG["Agent/API"] --> MSG["messages(accepted)"]
    MSG --> RES["reserve（抑制/配额/URL）"]
    RES --> PROV["Email Provider / 目标 HTTPS"]
    PROV --> ATT["attempts + provider_message_id"]
    ATT --> EVT["message.sent/delivered/failed"]
    PROV -->|回复| INB["provider webhook / IMAP"]
    INB --> TOK["conversation_token → session"]
    TOK --> AG
```

### 16.4 Channel 数据流

```mermaid
flowchart LR
    PLAT["平台"] --> PLUG["Plugin 进程"]
    PLUG --> HOST["Channel Host"]
    HOST --> TURN["turn(source=channel)"]
    TURN --> AG["Agent"]
    AG --> EVT["EventLog"]
    EVT --> HOST
    HOST --> PLUG
    PLUG --> PLAT
```

### 16.5 Sentinel 数据流

```mermaid
flowchart LR
    SUP["Supervisor（park/anomaly 信号）"] --> EVT["EventLog"]
    SUP --> STATE["supervision_state（held/nudge/sig）"]
    EVT --> SEN["Evaluator"]
    STATE --> SEN
    SEN --> ESC["escalations（持久 + token）"]
    ESC --> NOT["Notifier"]
    NOT --> INBOX["inbox/callback/email/channel"]
    INBOX --> REPLY["人回复"]
    REPLY --> SEN
    SEN --> TURN["turn(source=supervision_reply)"]
```

### 16.6 配置数据流

```mermaid
flowchart LR
    FILE["JSON 文件"] --> REC["Reconciler"]
    API["API/CLI"] --> REC
    MCP["MCP"] --> REC
    REC --> DB["资源 + generation + applied"]
    REC --> EVT["config.applied/rejected/conflict"]
    EVT --> WORKER["worker 失效缓存（安全点）"]
    DB --> WORKER
    REC -->|Writeback=true| FILE
```

### 16.7 事件/outbox 数据流

```mermaid
flowchart LR
    TX["资源事务"] --> DB[("events + outbox")]
    DB --> SSE["SSE/WS 投影"]
    DB --> DISP["Outbox Dispatcher"]
    DISP -->|签名 POST| CB["客户回调"]
    DISP -->|失败| DLQ["死信 + 手动重放"]
```

至少一次；消费方按 `event_id` 去重；跨会话不保证全局顺序。

## 17. 信任边界与脱敏

```mermaid
flowchart LR
    subgraph Untrusted["不可信输入"]
        A1["agent 输出"]
        A2["外部 webhook"]
        A3["平台消息"]
        A4["邮件回复"]
        A5["API 调用方"]
    end
    A1 --> S["sanitize / 不自动执行"]
    A2 --> S2["验签 + 时间窗 + 去重"]
    A3 --> S3["allowlist + 绑定 + 不信任文本"]
    A4 --> S4["provider 验签 + token"]
    A5 --> S5["scope + 租户/环境过滤 + 限流"]
    S --> SAFE["安全数据流"]
    S2 --> SAFE
    S3 --> SAFE
    S4 --> SAFE
    S5 --> SAFE
```

| 边界 | 规则 |
| --- | --- |
| agent → 运行时 | 输出是不可信内容；不自动执行/打开；事件只存摘要 + 引用 |
| 外部 → Ingress | 验签前不解析业务；`no_match` 仍 202 |
| 平台/邮件 → 会话 | allowlist/绑定/token；正文不信任 |
| 调用方 → API | Bearer + scope + 双过滤；跨环境 404 |
| 运行时 → DB | 只存哈希/引用；secrets 解密只在使用点 |
| 运行时 → 日志/事件 | 永不输出 token/密码/完整环境变量/正文 |
| 运行时 → 外部回调 | HTTPS、私网拒绝、签名、payload 上限 |

## 18. 保留与删除

| 数据 | 保留 | 删除行为 |
| --- | --- | --- |
| 事件 | 30 天（可调） | 分区/归档清理；审计保留 |
| 转录/附件 | 按策略 | 删除会话级联；审计保留 |
| 消息/投递 | 30 天 | 软删；指标聚合保留 |
| 升级/审批 | 持久 | 解决后长期保留（审计） |
| 审计 | 只追加 | 不可改；可导出 |
| 对象存储 | 生命周期 | 版本化 + 过期 |
| 配置 applied/conflicts | 长期 | 按 generation 保留上一代 |

## 19. 一致性与顺序

- **顺序**：同一 `session_id` 内事件按 `seq` 有序；跨会话不保证全局顺序；WS 只保证同一订阅内有序。
- **去重**：回合 `(session_id, idempotency_key)`；delivery `(endpoint_id, delivery_key)`；消息 `(workspace, idempotency_key)`；事件消费按 `event.id`。
- **outbox**：至少一次；失败指数退避；死信可查看（webhook/message 有 replay；event subscription 的 replay 端点尚未实现）。
- **读己之写**：写成功后同 token 的后续读看到新 `generation`；WS 订阅者经 `config.applied` 感知。
- **快照隔离**：单次调度/评估/注入读同一快照；SQLite WAL 下读事务要么提交前、要么提交后。
- **不丢写**：CAS 失败显式 409/412；`take_file/take_api` 收敛。

## 20. 数据不变量

1. 任何资源属于且只属于一个 `(workspace, environment)`；跨租户/环境 404。
2. 任何回合属于一个会话；同一会话同一时刻最多一个 active turn。
3. 一个通道目标同一时刻只绑定一个会话；重复绑定替换并审计。
4. 任何升级在解决前保持 `open/awaiting_reply`；通知失败不回滚升级。
5. 任何 delivery 有唯一键；重复请求不产生第二个 delivery。
6. 任何出站消息投递前完成配额预留；失败释放配额。
7. 事件/日志/API 永不暴露内部 session_id、宿主机路径、密钥、完整环境变量。
8. 事件顺序只在会话内保证；跨会话消费者自理乱序。
9. 声明式资源每次提交 `generation` 严格递增；worker 永不回退。
10. SQLite 只有一个写者；agent I/O 不在 DB 写关键路径。

## 21. 接入面控制流与数据流（CLI / API / WS / 文件 / SQLite）

§1–§20 描述的是**共享执行路径**（回合、生命周期、五大机制、热更新、失败恢复）与**共享数据流**。本节补上**每个接入面自身**的入口控制流与出口数据流：面适配器只做“入口解析 + 出口投影 + 审计标注”，中间一律收敛到同一个资源服务、同一 generation、同一事件日志与同一审计（对照 [12-access-plane.md](12-access-plane.md)）。

### 21.0 统一骨架：面适配器不持有语义

```mermaid
flowchart LR
    subgraph Surfaces["面适配器（入口解析 / 出口投影）"]
        CLI_A["CLI 适配"]
        API_A["HTTP 适配"]
        WS_A["WS 适配"]
        FILE_A["文件适配"]
    end
    subgraph Core["共享核心（唯一语义）"]
        AUTH["鉴权 / scope / 环境"]
        RES["资源服务 + generation CAS"]
        TXN["单事务: 资源 + 事件 + outbox + 审计"]
        EVT["事件日志 seq"]
        DB[("SQLite 单写者")]
    end
    CLI_A --> AUTH
    API_A --> AUTH
    WS_A --> AUTH
    FILE_A --> RES
    AUTH --> RES
    RES --> TXN
    TXN --> DB
    TXN --> EVT
    EVT -.-> API_A
    EVT -.-> WS_A
    EVT -.-> CLI_A
```

原则：适配器**不得**绕过资源服务直接写存储；SQLite 是核心背后的单写者，不是接入面。面间差异只体现在下一节各自的“解析/投影”节点。

### 21.1 CLI（`acp-prod`）

**CFG**：

```mermaid
flowchart TD
    A(["acp-prod <cmd> [flags]"]) --> B["解析 argv / 全局参数"]
    B --> C["加载 profile + keychain token"]
    C --> D{"env / workspace 与 token 绑定一致?"}
    D -->|否| D1(["404 → 退出码 4"])
    D -->|是| E["构造请求: REST 或 WS 命令 + Idempotency-Key"]
    E --> F["发送 / 订阅"]
    F --> G{"响应类别"}
    G -->|2xx| G1["格式化输出 (json/table/yaml)"]
    G -->|4xx| G2["problem+json → stderr + 退出码映射"]
    G -->|超时 / 5xx| G3["同一 Idempotency-Key 有限重试"]
    G1 --> H(["退出码 0"])
    G2 --> H2(["退出码 2..9"])
    G3 --> G
```

**DFG**：

```mermaid
flowchart LR
    ARGS["argv / stdin"] --> RQ["HTTP 请求 或 WS 帧"]
    PROF["profile + token"] --> RQ
    RQ --> API["/v1 或 /v1/ws"]
    API --> RESP["响应体 / 事件流"]
    RESP --> OUT["stdout / stderr / 退出码"]
```

CLI 不持有权威本地状态，也不缓存资源；它只是公开接口的薄投影（见 ADR-020）。

### 21.2 HTTP API（`/v1`）

**CFG**：

```mermaid
flowchart TD
    A(["HTTP 请求 /v1/..."]) --> B["TLS + request_id"]
    B --> C["Bearer 鉴权 + scope + 环境过滤"]
    C -->|失败| C1(["401/403/404 problem+json"])
    C --> D["路由 + 内容协商"]
    D --> E["幂等中间件 (Idempotency-Key)"]
    E -->|重复异 body| E1(["409 idempotency_conflict"])
    E --> F["schema 校验 + 授权"]
    F -->|失败| F1(["422 / 403"])
    F --> G{"同步读 还是 异步写?"}
    G -->|同步读| G1["读快照 → 200 + ETag"]
    G -->|异步写| G2["单事务: 资源+事件+outbox → 202 + Location"]
    G1 --> H(["响应"])
    G2 --> H
    C1 --> H
    E1 --> H
    F1 --> H
```

**DFG**：

```mermaid
flowchart LR
    HDR["headers / body / path"] --> DTO["校验后的 DTO"]
    DTO --> RES["资源服务"]
    RES --> T1["资源表"]
    RES --> T2["events (seq)"]
    RES --> T3["outbox"]
    RES --> T4["audit(surface=api)"]
    T1 --> RESP["响应体 + ETag + request_id"]
    T2 -.-> RESP
```

同步读返回 200 + `ETag`；异步写返回 202 + `Location`，完成态经 WS/SSE 或查询获得。

### 21.3 WebSocket（`/v1/ws`）

**CFG**：

```mermaid
flowchart TD
    A(["WS Upgrade /v1/ws"]) --> B{"子协议 = acp.realtime.v1?"}
    B -->|否| B1(["4400 bad_frame / 拒绝升级"])
    B -->|是| C["鉴权: Bearer 或一次性 ticket"]
    C -->|失败| C1(["4401 auth_expired"])
    C --> D["hello → welcome（订阅上限）"]
    D --> E["subscribe(session_id, types, debug)"]
    E --> F["循环: 读取帧"]
    F --> G{"帧类型"}
    G -->|command| G1["映射到 REST 语义 + idempotency_key"]
    G -->|ping| G2["pong"]
    G -->|ack| G3["推进每订阅游标"]
    G -->|close| G4(["bye → 关闭"])
    G1 --> H["command_result"]
    F -.-> I["服务端推送: seq → 过滤 → 有界缓冲"]
    I -->|缓冲满| I1["lag + resync（不阻塞写方）"]
    I -->|正常| I2["event 帧"]
```

**DFG**：

```mermaid
flowchart LR
    CF["客户端帧: command/ping/ack"] --> SUB["订阅状态: session/types/debug/游标"]
    SUB --> RES["资源服务（命令写）"]
    RES --> EV["事件日志 seq"]
    EV --> FAN["扇出 + 过滤"]
    FAN --> BUF["每连接有界缓冲"]
    BUF --> SF["服务端帧: event/lag/resync/pong/command_result"]
```

WS 只读事件日志 + 订阅状态，不直接写库；写只发生在命令帧被映射到 REST 语义之后，同样走资源服务与幂等。关闭码 4400–4499 语义见 [12-access-plane.md §3](12-access-plane.md)。

### 21.4 JSON 文件（`file` provider）——全生命周期

JSON 文件与 DB 是同一 **ConfigProvider** 端口的两种实现（[02 §5.2.6](02-architecture.md)）；本节只描述 `file` provider 的生命周期，`db` provider 复用同一 apply 管线，只是没有 watcher / writeback。

文件面的生命周期分五段：**生成/创建 → 使用（生效）→ 变更/冲突 → 退役/删除 → 反初始化**。生成来源只有三种：人编辑、`config export`、以及 API/MCP 写入后在 `Capabilities.Writeback=true` 下的 writeback。

**CFG（生命周期）**：

```mermaid
flowchart TD
    subgraph GEN["1 生成 / 创建"]
        H["人编辑 JSON"] --> FS["初始文件集"]
        EX["config export"] --> FS
        WB["API / MCP 写入触发 writeback"] --> FS
    end
    FS --> W["2 watcher：500ms 防抖 + 忽略临时文件"]
    W --> P["解析 + Schema 校验 + 引用检查"]
    P -->|非法| RJ(["整份拒绝 → .rejected/ + config.rejected"])
    P --> D{"与当前 generation diff"}
    D -->|无变化| SKIP(["跳过：file_hash 相同"])
    D -->|有变化| C{"并发冲突?"}
    C -->|是| CF(["409 config_conflict → .conflicts/；已提交版本继续服务"])
    C -->|否| AP["3 单事务 apply → 新 generation"]
    AP --> HR["config.changed 安全点生效"]
    HR --> RW["Writeback 回写 + 更新 file_hash"]
    RW --> USE(["4 使用中"])
    USE --> DEL{"删除方式"}
    DEL -->|默认：删除 item| OR["orphan：保留资源 + 标记 file_missing"]
    DEL -->|显式 delete| DE["删除资源 + 事件 + 审计"]
    OR --> RES{"resolve"}
    RES -->|恢复| OR2["清除 file_missing（文件重现）"]
    RES -->|回收| DE
    RES -->|保留| OR
    DE --> DEC{"5 反初始化?"}
    DEC -->|切 db provider| EX2["config export → 落库确认"]
    DEC -->|禁用热更新| DIS["关闭 watcher；文件转只读参考"]
    EX2 --> ARC["归档配置目录"]
    DIS --> ARC
```

**DFG（生命周期）**：

```mermaid
flowchart LR
    subgraph SRC["生成来源"]
        HUM["人编辑"] --> FILES["*.json 文件集"]
        EXPF["config export"] --> FILES
        WBF["API / MCP writeback"] --> FILES
    end
    FILES --> BUNDLE["解析后的 bundle"]
    BUNDLE --> VAL["校验 + diff + CAS"]
    VAL --> T["资源表（声明式）"]
    VAL --> GEN["generation"]
    VAL --> APP["applied.json + file_hash"]
    VAL --> EV["事件 + outbox + 审计 surface=file"]
    VAL -->|拒绝| REJ[".rejected/"]
    VAL -->|冲突| CON[".conflicts/"]
    T -.->|Writeback 回写| FILES
    FILES --> RM{"删除 item / 文件"}
    RM -->|orphan| ORP["保留资源 + file_missing 标记"]
    RM -->|delete| DEL["删除资源 + 事件"]
    ORP --> RES2["resolve：恢复 / 回收 / 保留"]
    DEL --> DEC["反初始化"]
    RES2 --> DEC
    DEC --> EXPO["export → db provider"]
    DEC --> ARC["本地归档目录"]
    T -.-> DEC
```

| 阶段 | 触发 | 控制流 | 数据/落盘 | 审计事件 | 不变量 |
| --- | --- | --- | --- | --- | --- |
| 生成/创建 | 人编辑 / config export / writeback | 生成文件集 → 初次 apply | `*.json`、`applied.json`、`file_hash` | `config.applied` | 文件是权威源；运行时读 DB 快照 |
| 使用 | 文件变更 | watcher → 校验 → diff → 单事务 → 安全点 | 资源表、generation、events/outbox | `config.changed` | 读者看不到半套 |
| 变更/冲突 | 并发改同一资源 | generation CAS | `.conflicts/`；拒绝进 `.rejected/` | `config.conflict` / `config.rejected` | 不静默覆盖 |
| 退役/删除 | 删除 item / 整份文件 | 默认 `orphan`，显式 `delete` | `file_missing` 标记 / 删除资源 | 资源事件 + 审计 | 默认不自动删线上资源 |
| 反初始化 | 切 `db` provider、禁用热更新 | export → 落库、关 watcher | 归档目录 | `config.*` | 切换前必须 export；文件退为只读参考 |

文件只承载**声明式定义**，不承载 delivery / escalation / message / event 等运行时事实；回写消除监听回声。

### 21.5 SQLite（本地持久层，非公共接口）——全生命周期

SQLite 的生命周期分六段：**初始化/建库 → 迁移/升级 → 运行/使用 → 备份/恢复 → 保留/清理 → 退役/销毁**。建库与迁移只由 runtime 执行；外部只能经 CLI 做只读、备份、完整性检查，任何接入面都不得直写。

**CFG（生命周期）**：

```mermaid
flowchart TD
    B(["进程启动 / acp-prod init"]) --> C{"DB 文件存在?"}
    C -->|否| CR["创建 DB（0600）+ 初始 schema"]
    C -->|是| OP["打开：WAL / synchronous=FULL / busy_timeout"]
    CR --> M
    OP --> M{"schema_version 匹配?"}
    M -->|落后| MG["先备份 → 事务迁移 → 校验 → 更新 schema_version"]
    M -->|超前或未知| MI(["拒绝启动（禁止隐式降级）"])
    M -->|匹配| RUN["2 运行：单写者 actor + 快照读"]
    MG --> RUN
    RUN --> RT["3 保留/清理：事件 30d、已投递 outbox、归档会话"]
    RT --> CK["checkpoint（WAL → 主库）"]
    RUN --> BK["4 db backup（在线备份 / VACUUM INTO）"]
    BK --> RS["db restore（离线校验 → 替换 → 重放 outbox）"]
    CK --> DEC{"5 退役?"}
    RS --> DEC
    DEC -->|归档| AR["db archive / export（配置 + 事件 + 审计）"]
    DEC -->|销毁| WIPE["停止写 → checkpoint → 安全删除 + 轮换密钥"]
    AR --> END(["退役完成"])
    WIPE --> END
```

**DFG（生命周期）**：

```mermaid
flowchart LR
    INIT["建库 + 初始 schema"] --> SCH["schema_version + 表结构"]
    SCH --> WAL["WAL + 主库: resources/events/outbox/applied"]
    WAL --> WR["runtime 单写事务"]
    WR --> WAL
    WAL --> RD["快照读 / 投影"]
    RD --> OUT["API / WS / 审计"]
    WAL --> BK["备份（db backup）"]
    BK --> RS["恢复（db restore）"]
    RS --> WAL
    WAL --> RT["保留/清理：删旧行 + vacuum"]
    RT --> WAL
    WAL --> ARCH["db archive / export → 归档存储"]
    WAL --> DEST["安全销毁：checkpoint + 删文件 + 轮换密钥"]
    RO["外部只读（CLI）"] --> RD
    RW["外部直写"] --> NO(["禁止"])
```

| 阶段 | 触发 | 控制流 | 数据/落盘 | 审计/命令 | 不变量 |
| --- | --- | --- | --- | --- | --- |
| 初始化/建库 | 首次启动 / `init` | 建文件（0600）+ 初始 schema | `schema_version`、表结构、WAL | — | 只由 runtime 创建 |
| 迁移/升级 | `schema_version` 落后 | 备份 → 事务迁移 → 校验 → 更新版本 | `schema_version`、迁移日志 | `db migrate` | 禁止隐式降级；迁移前必备份 |
| 运行/使用 | 正常服务 | 单写者 actor、快照读、事件/outbox | 资源、事件、outbox、generation | `seq` 事件 | 单写者 + `synchronous=FULL` |
| 备份/恢复 | 运维 / 故障 | 在线备份、离线恢复、重放 outbox | 备份文件、WAL | `db backup/restore` | 恢复后 `integrity_check` |
| 保留/清理 | 定时任务 | 事件 30d、已投递 outbox、归档会话、vacuum | 删除旧行、回收页 | retention 事件 | 清理不破坏引用 |
| 退役/销毁 | 环境下线 / 迁移 | 停写 → checkpoint → export/archive 或安全删除 + 轮换密钥 | 归档存储 / 删除文件 | `db archive` | 退役前必须 export；不可逆需确认 |

SQLite 只由 runtime 写（`synchronous=FULL`、单写者、`BEGIN IMMEDIATE`）；外部仅经 CLI 做只读/备份/完整性检查，任何接入面都不得直接写库。

### 21.6 面级不变量

| 面 | 关键不变量 |
| --- | --- |
| CLI | 无本地权威状态；写自动生成幂等键；退出码稳定（12 §6.5）；仅做公开接口投影 |
| API | 同步读 200 + ETag / 异步写 202 + Location；幂等先于业务；错误 RFC 9457；`surface=api` |
| WS | 订阅基于 `seq`；命令映射 REST 并带幂等键；慢消费者 `lag`+`resync` 且不阻塞写方；关闭码 44xx；`surface=ws` |
| 文件 | 生成来源=人编辑/export/writeback；全有或全无；CAS；默认 `orphan`；反初始化前必须 export；不承载运行时事实；`surface=file` |
| SQLite | 建库/迁移仅 runtime；单写者 + `BEGIN IMMEDIATE`；`synchronous=FULL`；外部不可写；迁移前备份、禁隐式降级；退役前 export/安全销毁；非业务写面 |

## 22. 验收

- 所有 Mermaid 图在 CI 中通过语法校验（`mmdc`/`mermaid-cli` 或等价）。
- §2–§11 的每条“失败/取消/超时/冲突”分支都有对应测试（与 FR 编号关联，见 11 §12.3）。
- §16 每条数据流都能在实现中定位到具体表/事件类型；事件不携带大对象与密钥。
- §19/§20 的不变量有集成测试或属性测试覆盖（重启、并发、重复投递、断线续传）。
- §21 每个接入面（CLI/API/WS/文件/SQLite）都有独立 CFG 与 DFG，节点/字段/错误码与 12 一致；面适配器不绕过资源服务。
- §21.4 / §21.5 覆盖文件与 SQLite 的**全生命周期**（生成→使用→变更→保留/清理→退役/删除），每阶段有测试（创建、迁移、冲突、orphan、备份恢复、归档销毁）。
- 图与 02/03/05/09/12 的节点/状态/字段命名一致；不一致以设计文档为准并回修本图。
