---
type: Design
title: "05 · 五个机制"
description: "trigger / webhook / sender / channel / sentinel 逐项设计"
tags: [design]
status: stable
---

# 05 · 五个机制

本文逐个定义 trigger、webhook、sender、channel、sentinel。每个机制都按同一结构写：**要解决的问题 → 资源模型 → 生命周期 → API 面 → 失败与重试 → 安全 → 验收 → 与 Hive 的关系。**

## 0. 共同不变量

1. **单执行原语**：所有机制最终都调用 `POST /v1/sessions/{id}/turns`（或等价的内部入队）；没有第二套执行路径。
2. **定义与运行分离**：Trigger、WebhookEndpoint、ChannelBinding、Supervision、Sender 都是持久定义；进程/连接是运行时，可随时重建。
3. **202 非成功**：入口接收成功不等于任务成功；结果看资源状态或事件。
4. **幂等**：入口有唯一键（delivery id / platform message id / idempotency key / trigger run id），重复不产生第二次副作用。
5. **事件是信号**：机制状态以资源表为准；事件用于实时性和审计，不作为唯一真相。
6. **默认拒绝**：无人值守时未批准的权限、未验证的 webhook、未允许的通道发送者，一律拒绝。
7. **面面同权**：每个机制都能经 JSON 文件、API、MCP 管理；没有隐藏的特权通道。

## 1. Trigger

### 1.1 解决什么

让 agent **在没有人说话的时候自己开工**：每天汇总、每 30 分钟巡检、CI 失败时修复、外部系统事件到达时处理。

Trigger 不是“定时执行一段脚本”，而是“按计划给会话注入一条任务消息，让 agent 跑一个完整回合”。任务内容是自然语言，agent 拥有它自己的全部工具。

### 1.2 资源模型

```
Trigger
├── type: schedule | webhook | manual
├── schedule: { cron | interval_seconds | at | delay, one_shot, concurrency, misfire_policy }
├── webhook_filter: { endpoint_id, method, conditions[] }
├── prompt_template: string
├── payload_mode: json_block | template_only | raw
├── limits: { max_runs, expires_at }
└── state: { last_run_at, next_run_at, scheduled_for, run_count, last_error, completed }
```

- `schedule`：由 Scheduler 驱动。
- `webhook`：由 Webhook Ingress 匹配后驱动。
- `manual`：只通过 `/run` 或客户端驱动的动作触发（适合“保存一个常用任务”）。

### 1.3 调度语义

| 项 | 行为 |
| --- | --- |
| cron | 5/6/7 字段，与 croniter 兼容；**统一 UTC**；`timezone` 只用于展示 |
| interval | > 0 秒；首次触发等待一个 interval，不立即执行 |
| at | 一次性日历时间点，RFC 3339 **UTC 到秒**（如 `2026-12-01T09:00:00Z`）；创建/更新时必须是未来；`next_run_at = scheduled_for = at`。启动对账遇到已过去的 `at` 按 `misfire_policy` 处理，不回滚配置 |
| delay | 一次性延迟（`1s–365d`，`d`=24h，如 `90s` / `30m` / `2h` / `7d`）；apply 提交时物化 `next_run_at = scheduled_for = now(UTC) + delay`，截到秒；**不因重启或重复 apply 重算** |
| one_shot | 执行一次后 `enabled=false`、`state.completed=true`；`at` / `delay` 隐含 `true`，显式 `false` 非法 |
| 并发 | `queue`（默认）/ `skip`（会话忙则本次跳过并记录）/ `replace`（取消当前回合再注入） |
| 错过 | `skip`（默认，不补）/ `run_once`（补一次，`catch_up=true`）/ `run_all`（补 N 次，默认上限 1）；`at` / `delay` 不允许 `run_all` |
| 上限 | `max_runs`、`expires_at`；达到后自动停用并记事件 |
| 时区陷阱 | 北京时间 09:00 = UTC 01:00；客户端显示“下次运行”时做本地化，但计算永远 UTC |

**为什么默认不补跑**：进程宕机或会话被回收期间错过的触发，如果全部补跑，会在恢复瞬间制造雪崩。默认只校准时间戳；需要补跑的用户显式选择 `run_once`。

### 1.4 注入格式

保持 Hive 的可读性，同时增加结构化元数据：

```text
[2026-11-30 18:00 CST]
[TRIGGER: schedule/daily-summary]
Task: 汇总过去 24 小时的 CI 失败与修复情况，给出今日建议。

{"trigger_id":"trg_...","run_id":"run_...","scheduled_for":"2026-11-30T10:00:00Z","catch_up":false}
```

- 回合的 `source=trigger`，事件 `turn.started.data.source=trigger`。
- `delay` 的 `scheduled_for` 是 apply 时物化的 UTC 时间点；触发时用它，而不是重新计算 `now + delay`。
- `prompt_template` 只做变量替换（`{{payload.x}}`、`{{run.scheduled_for}}`），不支持表达式、函数或代码。
- payload 超过 64 KiB 时截断并附 `payload_truncated=true`，完整内容存对象存储并在事件里给引用。

### 1.5 API 面（API-first 修正）

Hive 的 REST 只允许创建 timer，webhook 触发器只能由 queen 工具创建。ACP Prod 修正为：

- `POST /v1/triggers` 支持三种类型，body 用 `target` 选 `kind=session`（复用既有会话）或 `kind=ephemeral`（每次触发新建一次性会话）。
- `kind=ephemeral` 的执行：每次触发 `session/new(agent)` → `session/prompt` → 按 `close_on_complete` `session/close`；不复用、不 resume、默认 `permission_policy=deny-all`，受 workspace 会话配额与 `concurrency` 约束。
- `POST /v1/triggers/{id}/run` 手动执行，可带一次性 `payload`。
- `PATCH` 支持只改 `prompt_template` / `enabled` / `schedule`，不需要重建；仅当 `schedule` 内容变化时重新物化 `scheduled_for`（改 `prompt_template` 不移动一次性时间点）。
- 列表返回 `next_run_at`、`scheduled_for`、`last_run_at`、`run_count`、`last_error`、`completed`，客户端直接渲染倒计时。

### 1.6 失败与重试

| 失败 | 行为 |
| --- | --- |
| 会话不可用/已关闭 | 本次 `skipped`，记录 `last_error`；下一周期继续 |
| 会话队列满 | 按 `concurrency` 处理；`queue` 时等待，`skip` 时跳过 |
| 注入失败（数据库） | Scheduler 退避重试；超过阈值告警 |
| schedule 非法（cron、过去的 `at`、`delay` 越界、`one_shot=false`、`run_all`） | 创建/更新时 422 `invalid_schedule`，不落库 |
| 进程重启 | `next_run_at` / `scheduled_for` 从 `state` 恢复；`delay` 不重算；错过按策略处理 |
| 执行中 agent 失败 | 回合失败；触发器仍按计划继续，不因一次失败停用（除非配置 `stop_on_error`） |
| ephemeral `session/new` / 握手失败 | 本次 `failed`，记 `last_error` 与 `trigger.run_failed`；不 resume（一次性会话） |
| ephemeral 超会话配额 | 按 `concurrency` 排队/跳过；超 workspace 上限 `429 quota_exceeded` |

### 1.7 验收

- 创建一个 `interval_seconds=60` 的触发器，1 分钟后出现 `trigger.fired` 与注入回合，`run_count=1`。
- `at=now+2m` → 到点注入一次，`run_count=1`、`completed=true`；进程重启不重跑。
- `delay=90s` → `next_run_at = apply 时刻 + 90s`（UTC 到秒）；同一 schedule 重复 apply 不改时间。
- `at` 为过去时间 / `delay=0` / `one_shot=false` / `misfire_policy=run_all` → 422 `invalid_schedule`。
- 同一触发器在会话忙时按 `skip` 不产生第二个回合。
- 进程重启后 `next_run_at` 不重复执行；错过策略按配置生效。
- 文件、API、MCP 看到相同的 `next_run_at`、`scheduled_for`、`completed`、`last_error`。
- `target.kind=ephemeral` 触发：每次运行产生新的 `session_id`，跑完 `session.closed`；`GET /v1/triggers/{id}/runs` 能查到每次 run。

## 2. Webhook

### 2.1 解决什么

让**外部系统**（GitHub、CI、监控、工单、邮件网关、其他 SaaS）能可靠地把事件送进来，并决定“送进哪个会话、变成什么任务”。

Webhook 是 Trigger 的事件入口，但它本身是独立资源：一个入口可以扇出到多个触发器；secret 独立轮换；投递独立审计；失败可重放。

### 2.2 资源关系

```
WebhookEndpoint (whk_...)  ── 接收、验签、去重、限流
        │
        ▼
WebhookDelivery (whd_...)  ── 一次请求的持久记录
        │ 匹配
        ▼
Trigger (trg_..., type=webhook) ── 过滤条件 + 任务模板
        │
        ▼
Turn (source=webhook) ── 注入会话
```

### 2.3 请求处理顺序

```mermaid
sequenceDiagram
    participant E as 外部系统
    participant I as Ingress
    participant DB as 存储 (SQLite/Postgres)
    participant S as Scheduler/Supervisor

    E->>I: POST /hooks/{key}
    I->>I: 限流 / body 上限 / endpoint 状态
    I->>I: 时间戳窗口 (±5min) + HMAC 校验
    I->>DB: 查 dedup 键
    alt 重复
        I-->>E: 202 {delivery_id, status:duplicate}
    else 新请求
        I->>DB: INSERT delivery(status=verified) + outbox
        I->>DB: 匹配 triggers
        I->>S: 入队/注入 (异步)
        I-->>E: 202 {delivery_id, status:accepted}
    end
```

**在 ingress 里绝不调用 agent**；只做校验、持久化、匹配、入队。这样入口 p99 可以做到 100ms 以内，且可水平扩展。

### 2.4 签名与去重

签名：

```text
signed_payload = timestamp + "." + raw_request_body
signature      = "v1=" + hex(HMAC_SHA256(endpoint_secret, signed_payload))
```

请求头：

```text
X-ACP-Timestamp: 1764500000
X-ACP-Signature: v1=...
X-ACP-Delivery: <provider delivery id，可选>
Idempotency-Key: <可选，与 X-ACP-Delivery 二选一>
```

规则：

- `X-ACP-Timestamp` 与服务器时间差超过 300s → 401 `signature_expired`。
- 常量时间比较签名。
- 去重键优先级：`X-ACP-Delivery` > `Idempotency-Key` > body 的 SHA-256。
- 去重窗口默认 24h（可配置）；窗口内重复返回原 `delivery_id`，状态 `duplicate`。
- secret 轮换支持双密钥窗口：旧 secret 在 `grace_period` 内仍可验签，之后失效。

### 2.5 投递状态

| 状态 | 含义 |
| --- | --- |
| `received` | 已收到，尚未完成校验 |
| `verified` | 签名与时间戳通过 |
| `rejected` | 验签/限流/body 失败 |
| `duplicate` | 命中去重窗口 |
| `no_match` | 没有触发器匹配（仍然成功接收） |
| `matched` | 至少匹配一个触发器 |
| `failed` | 持久化或入队失败（可重试） |

注意：`no_match` 不是错误。调用方的 webhook 配置可能先于触发器创建；保留投递便于事后重放。

### 2.6 重放

- `POST /v1/webhook-deliveries/{id}/replay`：重新匹配触发器并注入，不重新验签。
- 重放会生成新的 `run_id`，但沿用原 `delivery_id` 做审计关联。
- 重放是显式人工/API 动作，不自动发生；自动重试只针对“入队失败”这类基础设施错误。

### 2.7 安全

| 威胁 | 控制 |
| --- | --- |
| 伪造请求 | 强制 HMAC + 时间戳；secret 只存服务端 |
| 重放 | 时间窗口 + delivery 去重 |
| 暴力枚举 endpoint key | key 32 bytes 随机；限流；404 不区分“不存在/停用” |
| Body 炸弹 | `max_body_bytes`（默认 1 MiB）；超限 413 |
| 慢连接/慢loris | 读超时、连接上限、反向代理缓冲 |
| SSRF（如果配置回调） | 出站回调只允许 HTTPS 且默认拒绝私有网段 |
| 触发风暴 | 每 endpoint 限流；触发器级 `max_runs`；会话队列上限 |

### 2.8 与 Hive 的差异

| Hive | ACP Prod |
| --- | --- |
| 只监听 127.0.0.1 | 公网 ingress + TLS |
| secret 未接线，实际无鉴权 | 强制签名 |
| 无去重/重放/投递记录 | 完整 delivery 生命周期与重放 |
| 多会话同 port 冲突 | 按 endpoint key 路由，无端口概念 |
| 202 只表示事件已发布 | 同语义，但增加 `delivery_id` 可追踪 |
| 同 path 后注册覆盖前者 | 一个 endpoint 可挂多个 trigger，显式匹配，不互相覆盖 |

### 2.9 验收

- 正确签名 → 202 `accepted`；错误签名 → 401；过期时间戳 → 401。
- 同 delivery id 重复 → 202 `duplicate`，不产生第二个回合。
- 无匹配触发器 → 202 `no_match`；创建触发器后重放 → 产生回合。
- body 超过上限 → 413；endpoint 停用 → 404。
- 并发 1000 请求不丢 delivery、不重复注入；p99 接收 < 100ms（不含注入）。

## 3. Sender（出站投递）

### 3.1 解决什么

让 agent 的产出**离开会话**，到达人或系统真正消费的地方。v1 有两类出口，共用一个机制：

- **email**：报告、审批请求、摘要、对外通知；并且能把对方回复接回同一会话。
- **webhook**：把结构化事件推送到客户系统 / 内部网关 / 告警平台。这是**出站**方向的 HTTPS 投递，与入站 `WebhookEndpoint` 对称。

Sender 不是营销平台，也不是通用 ETL。它关注：谁发的、能不能发、发出去了没有、为什么失败、重试到哪一步、如何追溯。新增一种投递类型是加一个 `type`，不是加一条执行路径。

### 3.2 资源模型

```
Sender (snd_...)        一个投递端点：type=email|webhook + spec + 配额 + 状态
SenderPool (pool_...)   一组同类型 Sender + 选择策略
Message (msg_...)       一次投递：kind、target、status、attempts、幂等键
Suppression (email)     抑制名单：硬退信、投诉、手工拉黑、退订
```

- `kind` 与所用 Sender 的 `type` 必须一致；池内 Sender 类型必须相同。
- email 的 `Message` 带 `conversation_token`（回复路由）；webhook 的 `Message` 不带，回复通过入站 `WebhookEndpoint` 触发，复用 M2 链路。

### 3.3 发送管线

```mermaid
sequenceDiagram
    participant A as Agent/API
    participant M as API
    participant DB as 存储 (SQLite/Postgres)
    participant W as Sender Worker
    participant P as Email Provider / Remote Endpoint

    A->>M: POST /v1/messages (Idempotency-Key, kind)
    M->>M: 校验 kind == sender.type
    M->>DB: INSERT accepted + 幂等检查
    M-->>A: 202 {id, status:accepted}
    W->>DB: 取待发送 (SKIP LOCKED)
    W->>DB: reserve（按 type 校验）
    alt 不可发送
        W->>DB: status=suppressed|quota_exceeded|duplicate
    else 可发送
        W->>P: 投递（email SMTP/ESP；webhook signed POST）
        P-->>W: message_id / status / error
        W->>DB: complete: sent→delivered | retrying | failed
        W->>DB: 事件 message.sent / message.delivered / message.failed
    end
```

关键：**先 reserve 再投递**。reserve 在事务里检查并占用配额（email 还查抑制名单，webhook 还查 URL 策略），失败释放；避免并发下超发或越权外发。

### 3.4 配额与轮换

- 每 Sender 有 `daily_limit`；配额以 `(sender_id, date)` 行加锁。两类投递都适用。
- Pool 选择策略：`round_robin / weighted / least_used`（email 多用于分摊配额与域名信誉；webhook 池通常只有一个端点）。
- 没有可用发件器时：默认 **fail closed**（`quota_exceeded` / `no_sender_available`），不静默改用其他身份或地址。
- 幂等键：同一 `(workspace, idempotency_key)` 只投递一次；重复请求返回原 message。

### 3.5 email 回复接回会话

- 每封可追踪邮件的 `Message-ID` 或自定义头携带 `conversation_token`。
- 入站路径：
  - Provider inbound webhook（SES/SendGrid/Mailgun/Postmark）→ 验签 → 解析 → 找 token。
  - IMAP 轮询（SMTP 发件）→ 按 `In-Reply-To` / `References` 匹配。
- 找到 token 后：解析会话 → 注入回合（`source=email`）→ 若会话处于等待，唤醒。
- 找不到 token：进入 `unrouted` 队列，API 可见，可人工关联；不丢弃。

### 3.6 webhook 投递语义

webhook Sender 把一个 `Message.target.payload` 投递到固定的外部 HTTPS URL：

```text
signed_payload = X-ACP-Timestamp + "." + raw_body
X-ACP-Signature = "v1=" + hex(HMAC_SHA256(sender_secret, signed_payload))
```

请求头：

```text
X-ACP-Timestamp: 1764500000
X-ACP-Signature: v1=...
X-ACP-Message-Id: msg_01J...
Idempotency-Key: <调用方提供或系统生成>
```

规则：

- **URL 固定**：创建后 `url` 不可原地修改；要换地址就新建 Sender（防止 agent 途中把出口改到自己的服务器，把数据外传）。
- 成功判定：响应码属于 `expected_status`（默认 `2xx`）。响应体有界读取（≤ 64 KiB），视为**不可信数据**，不回灌会话、不执行。
- 重试：仅对 `timeout / 5xx / 429` 重试；指数退避 + 抖动，`max_attempts` 上限；4xx（除 429）不重试。
- **跟随重定向**：默认不跟随（防跳转到内部地址）；最多同 host 一次。
- TLS 必须校验证书；默认拒绝解析到私有/环回/链路本地地址（`allow_private_ip=false`）。
- 重试耗尽 → `failed`，进入死信；`POST /v1/messages/{id}/replay` 人工重投，沿用原 `message_id` 做审计关联。
- **与入站对称**：客户系统若回传事件，走它的入站 `WebhookEndpoint` → Trigger，而不是在同一条出站连接上“回话”。

### 3.7 服务端投递质量（email）

- 域名验证：SPF、DKIM、DMARC 检查项在 `POST /v1/senders/{id}/verify` 返回。
- 硬退信/投诉自动加入抑制名单；`manual` 只能人工移除。
- 速率：per sender、per workspace、per recipient domain 三层限流。
- 内容：禁止高风险附件类型（可配置）；HTML 做安全清洗；不执行模板代码。

### 3.8 安全与滥用

| 威胁 | 控制 |
| --- | --- |
| 用产品发垃圾邮件 | 新工作区配额与审核；投诉率阈值自动停用；滥用告警 |
| 伪造 from | 强制 verified 域名/地址；SMTP 凭据加密 |
| 收件人枚举 | 不提供批量查询；错误不回显“地址是否存在” |
| 附件恶意内容 | 类型白名单、大小上限、对象存储隔离、下载签名 URL |
| 回复伪造 | provider 验签；IMAP 走 TLS；token 只用于路由，不泄露会话 ID |
| webhook 出站 SSRF | 固定 URL、默认拒绝私有网段、不跟随重定向、TLS 校验、DNS 解析后二次校验 IP |
| webhook 出口被篡改外传数据 | `url` 不可变；改地址需新建 Sender 并重新审批；出站内容受 `payload` 上限与审计 |
| 目标端伪造回执 | 成功只看状态码与签名链路；响应体不回灌、不驱动状态机（除 2xx/重试分类） |

### 3.9 验收

email：

- 发送 → `accepted` → `sent` → provider 回调 → `delivered`；事件链完整。
- 抑制地址 → `suppressed`，不投递，不占配额。
- 并发发送不超过 `daily_limit`；失败释放配额。
- 回复邮件进入同一会话；会话已回收时 resume；resume 失败明确报错。

webhook：

- 发送 → 目标 2xx → `delivered`；目标 5xx/超时 → 重试 → 最终 `failed` 进死信；`replay` 可重投。
- 目标解析到私有地址 → 拒绝（除非 `allow_private_ip=true`）；重定向到内部地址 → 拒绝。
- 同一 `idempotency_key` 重复提交 → 返回同一 `msg_id`，目标只收到一次。
- 无可用 Sender / 配额耗尽 → fail closed，错误可操作。

## 4. Channel

### 4.1 解决什么

让 agent 和**人**进行长期、双向、多轮的对话：Slack 频道、Telegram 私聊、企业微信、以及经 API 暴露的 inbox。

Channel 的关键不是“发消息”，而是“把一个人的回复可靠地送进同一个会话，并把会话的输出按平台规则渲染回去”。

### 4.2 分层与边界

```mermaid
flowchart TB
    P["平台 SDK / Webhook / 长轮询"] --> PL["Channel 模块<br/>(builtin/source/process)"]
    PL -->|acp-channel/1 JSON-RPC| H["Channel Host"]
    H -->|binding 解析| S["AgentSession"]
    S -->|事件| H
    H -->|output| PL
    PL --> P
```

- **插件**负责：平台连接、鉴权、消息归一化、渲染、重试、平台限速。
- **Host** 负责：插件生命周期、绑定解析、入站去重、出站有序队列、背压、状态上报。
- **内核**只看到会话；不知道 Slack/Telegram 的存在。

### 4.3 插件协议（v1）

传输：stdio，一行一个 JSON（JSON-RPC 2.0）；stderr 只做日志。v2 可选 WebSocket，复用同一方法表。

| 方向 | 方法 | 说明 |
| --- | --- | --- |
| Host → Plugin | `hello` | 协议版本、channel 名、config、state_dir |
| Plugin → Host | `welcome` | 插件版本、能力 |
| Host → Plugin | `start` / `stop` | 启停 |
| Host → Plugin | `output` | `{binding_id, kind, text, questions, files, seq}` |
| Plugin → Host | `send` | 入站消息 `{binding_id, sender, text, images?, platform_message_id}` |
| Plugin → Host | `subscribe` / `unsubscribe` | 订阅会话输出 |
| Plugin → Host | `set_title` | 可选 |
| Plugin → Host | `ack` | 确认某条 output 已送达平台 |
| Plugin → Host | `health` | 心跳 |

限制：

- 帧上限 16 MiB；单图 4 MiB；每次最多 8 张；总计 8 MiB。
- 每 binding 一个有序队列（默认 256）；满则丢最旧并记录 `seq` 缺口事件。
- 握手 10s，start/stop 30s，普通请求 60s。
- 插件崩溃 → 该 channel `failed`，关闭其所有绑定；不影响其他通道与会话。

### 4.4 入站

```mermaid
sequenceDiagram
    participant U as 用户
    participant P as 平台
    participant PL as Plugin
    participant H as Host
    participant S as Session

    U->>P: 发消息
    P-->>PL: webhook / WS / long-poll
    PL->>H: send {binding_id, sender, text, platform_message_id}
    H->>H: 去重 + allowlist + binding 状态
    H->>S: 注入 turn (source=channel)
    S-->>H: events
    H-->>PL: output {kind, seq}
    PL->>P: 渲染发送
```

规则：

- 去重键：`(binding_id, platform_message_id)`；重复不注入。
- allowlist：不在名单的发送者被拒绝，事件 `channel.rejected`。
- 一个平台目标只绑定一个会话；重复绑定替换旧绑定并审计。
- 会话被 colony/其他机制锁定时不适用（本产品无 colony）；会话关闭时入站返回明确错误，不静默丢弃。

### 4.5 出站

会话事件归一为 5 类：

| 事件 | 输出 |
| --- | --- |
| 文本增量完成 | `message` |
| `ask_user` / 待回答问题 | `question` |
| 可见错误 | `error` |
| 附件 | `files` |
| 回合结束且等待输入 | `idle` |

- `question` 不是普通 message：平台应渲染成可回复的问题；用户下一条消息就是回答。
- `idle` 用于关闭“正在输入”状态。

### 4.6 默认通知出口：inbox（API）

- `web` 不是控制面 UI，而是一个可选通道：WS/SSE 推送 output，`POST /v1/turns`（或 WS 命令）作为入站。TUI 或第三方可以消费它；核心运行时不自带界面，`app` 的内嵌 WebUI 是公开 API 客户端。
- Sentinel 的默认 `notify_order` 第一项是 `inbox`——一个经 `GET /v1/escalations` 暴露的逻辑收件箱；不依赖任何外部平台即可完成“升级 → 人回复 → 续跑”。
- 因此 Channel 可以在 M4 才完整落地，但 Sentinel 的闭环在 M3 就能成立。

### 4.7 安全

- 插件以最小权限运行；凭据通过环境变量/临时文件注入，不写在命令行。
- channel 名做路径校验（不能含 `/`、`..`、NUL）。
- 自定义插件等同“改变执行面”的写操作，仅管理员可配置，且需可信来源。
- 出站不携带内部 session_id；只用 binding id / thread anchor。
- 入站不信任平台文本：不自动执行命令、不自动打开链接。

### 4.8 验收

- 入站 → 回合 → 出站 → 平台收到；重复平台消息不产生第二个回合。
- allowlist 外发送者被拒绝。
- 插件崩溃只影响自身；重启后订阅恢复。
- 慢插件不阻塞其他通道；队列溢出有 `seq` 缺口事件。
- Slack/Telegram 至少一个完成真实双向 E2E；单向通道必须显式标记且不能用于 Sentinel 回复。

### 4.9 模块化模型（内置 / 源码包 / 独立进程）

Channel 与 Sentinel Notifier 以**模块**为扩展单位。模块化不等于“独立进程”：同一逻辑接口支持三种集成形态，按需选择。

| 形态 | 说明 | 注册方式 | 隔离 |
| --- | --- | --- | --- |
| `builtin` | 随二进制内置的默认实现（`inbox`/`callback`/`email`/`channel` 等） | 随版本，无需 manifest | 同进程，直接调用 |
| `source` | Go 源码包在构建期链接进二进制，按 key 注册构造函数 | `plugins.json` 声明 `integration=source`（无 `entrypoint`），构造函数来自编译期注册表 | 同进程，直接调用 |
| `process` | 外置独立进程，stdio + 一行一帧（NDJSON）JSON-RPC 2.0 | `plugins.json` 声明 `integration=process` + `entrypoint` | 进程隔离 |

三种形态实现**同一逻辑接口**：Channel 用 `acp-channel/1` 的方法集；Notifier 用 `Send(Notification)` + `ReplySink(Reply)`（§5.12）。Host 只依赖接口，不链接平台 SDK。默认只用 `builtin`；需要故障隔离、独立发版或非 Go 实现时才用 `process`。

manifest（`plugins.json` 或插件目录的 `plugin.json`）——`process` 形态必填 `entrypoint` 与 `protocol`；`builtin`/`source` 可只给 `key`/`kind`/`integration`/`version`：

| 字段 | 说明 |
| --- | --- |
| `key` | 模块唯一名；`channels.json` 的 `plugin` 或 `supervision.modules.notifiers` 引用它 |
| `kind` | `channel` 或 `notifier`（Sentinel 只有 notifier 可外部化，见 §5.11） |
| `integration` | `builtin` / `source` / `process`（默认 `process`） |
| `protocol` | `process`：`acp-channel/1` 或 `acp-sentinel-notifier/1`；`builtin`/`source` 省略 |
| `version` | 语义版本（`builtin` 随二进制） |
| `platforms` | 支持的平台标识（channel） |
| `capabilities` | channel：`inbound` / `outbound` / `threads` / `attachments` / `reactions` / `edit`；notifier：`send` / `receive` |
| `entrypoint` | `process` 的 argv（管理员配置；API/agent 不可改） |
| `config_schema` | 配置的 JSON Schema 引用（不含 secret） |
| `min_runtime_version` | 运行时最低版本 |

生命周期：

- `process`：`discover → validate(manifest/schema) → spawn → 握手（协议/能力协商） → start → health → drain → stop → unload`。崩溃只置该模块 `failed`，不影响其他通道、会话或 notifier。
- `builtin` / `source`：编译期注册 → `validate(config)` → 构造实例 → 直接调用；无握手、无进程。版本随二进制，升级需重新构建/发布。

- **隔离**：`process` 不得直接访问数据库/配置文件，只经 stdio JSON-RPC 与 Host 通信；`builtin`/`source` 与 Host 同进程，但同样只能经接口访问，不得绕到 DB/EventLog/session。
- **凭据**：Host 由 `credential_ref` 解析后在握手时（`process`）或构造时（`source`/`builtin`）注入，不写配置、不进日志、不回显。
- **网络**：出站按平台 allowlist；帧/图片大小与队列上限沿用 §4.3。
- **版本**：`process` 协商协议与能力，未知字段安全忽略；不兼容或能力缺失 → `failed` 并告警，不静默降级。`source`/`builtin` 依赖二进制版本。
- **热更新**：`process` 升级是安全点操作——先 drain，再重启；`source`/`builtin` 随二进制发布。
- **信任**：模块只允许管理员安装/注册；**不对 MCP/agent 暴露**安装、卸载、任意 argv；`process` 建议签名/allowlist 与资源上限。

## 5. Sentinel

### 5.1 解决什么

Agent 在无人值守时会“停下来”：问问题、卡住、失败、或者以为自己做完了。Sentinel 的职责是**在正确的时机做正确的动作**：催一下、升级给人，或者什么都不做。**完成判定归 agent**：运行时不做完成推断，只接收显式完成声明（agent 经 `acp_session_complete`，或人经 API/CLI）（[15 §0](15-pause-vs-done.md)）。

### 5.2 状态来源

- 会话 `status=waiting` + `wait_reason`（`ask_user / permission / channel_reply / supervision / empty`）。
- 回合结束时的 `stop_reason`、是否有未完成计划（**仅当 agent 暴露 plan 时已知**）、最近工具错误、运行中的子任务（若 agent 暴露）。
- 这些由 Supervisor 在回合结束时写入，并在 `session.parked` 事件中发布。

### 5.3 判定顺序（确定性优先）

```text
每 tick 取 waiting 且 idle >= classify_after_seconds、且 last_report_sig 未在本窗口评估过、
且 supervision_state.completed_at is null 的会话：
  0. completed_at != null               → NOOP（episode 已完成，不再 nudge/escalate）
  1. 硬阻塞（工具错误/失败停止）        → escalate(blocker)      不调 LLM
  2. nudge_count >= max_nudges          → escalate(heartbeat)    不调 LLM
  3. 其余模糊停车                        → classifier（一次 LLM 调用）
       continue    → nudge（注入提醒回合）
       needs_human → escalate(blocker)
       errored     → 不动作，记录指标，下个窗口再试
```

**没有 DONE 分支。** `end_turn`、无 open plan、分类器结论都不产生完成；完成只来自 `acp_session_complete`（[15 §7.1](15-pause-vs-done.md)）。

这个顺序直接继承 Hive 的 Sentinel 设计：**确定性路径必须独立于 LLM 工作**。

### 5.3.1 内嵌异常识别（响应超时 / 响应重复）

Sentinel 内建两个**确定性**检测器，独立于 LLM，命中即产生 `anomaly.detected` 并驱动动作；它们也是 `session.parked` 之外的唤醒源，避免“回合还在跑，但其实已经卡死或空转”。

| 检测器 | 判定 | 默认阈值 | 默认动作 |
| --- | --- | --- | --- |
| `response_timeout` | 回合内首个内容增量（text/thought/tool）迟迟不来 → 首 token 超时；或整回合超出墙钟 → 回合超时 | `first_token_seconds=120`；`turn_timeout_seconds=900`（检测器自身的更严阈值，须 ≤ supervisor 的 `turn_timeout` = 30 min，见 [02-architecture.md](02-architecture.md) §3.2；命中即提前升级） | `session/cancel` + `anomaly.detected` → `escalate(blocker)` |
| `response_duplicate` | 本回合最终 assistant 文本与上一回合归一化（去空白/markdown 噪声）后相似度 ≥ 阈值且连续 N 回合；或连续 N 个完全相同的工具调用序列（即 loop breaker） | `similarity_threshold=0.95`、`consecutive=2`、`max_repeats=3` | 先 `nudge`；超过 `max_repeats` 仍重复 → `escalate(loop)` |

规则：

- **只认确定性信号**：超时用计时器，重复用归一化哈希/相似度；分类器只可选参与“为什么重复”，不参与“是否超时/是否重复”的判定。
- 超时不等于失败：命中后按策略取消当前回合，但会话、队列与升级记录保留，下一条输入照常执行。
- 去重窗口按会话维护最近 K 个回合的归一化指纹；与 `session.parked` 的 `last_report_sig` 去重相互独立。
- 动作（`notify / cancel / nudge / escalate`）由 `SupervisionPolicy.response_timeout` 与 `response_duplicate` 控制；`enabled=false` 时只记事件不动作。

### 5.3.2 暂停 / 完成判定（摘要，完整设计见 [15](15-pause-vs-done.md)）

仅对 `status=waiting` 的会话，回答两件事：**暂停待处理 / 还能继续**。**完成不是 Sentinel 的判定结果**——它由显式完成声明（agent 经 `acp_session_complete`，或人经 API/CLI）产生。

- 确定性优先（不调 LLM）：硬阻塞→`escalate(blocker)`；催满→`escalate(heartbeat)`。
- 再按 `wait_reason`（`ask_user`/`permission`→待人，`channel_reply`→等通道）与 `stop_reason` 分流；`end_turn` 不等于完成、`waiting` 不等于卡住。
- 仅模糊停车才调分类器（LLM 可选，输出 `continue|needs_human|errored`，失败 NOOP）。
- 完成以 `supervision_state.completed_at` + `supervision.completed` 表达，不是 `AgentSession.status`，也不是 `Escalation.kind`；运行时不得从 `end_turn`/plan/分类器推断完成。

完整信号、判序、动作、去重、验收与开放问题见 [15-pause-vs-done.md](15-pause-vs-done.md)。

### 5.4 分类器契约

- 输入：§5.2 的可观测信号——`wait_reason`、`stop_reason`、最后一条 assistant 文本、最近用户文本、待回答问题、最近错误、open plan（**仅当已暴露**）、运行中子任务（若 agent 暴露）；**不喂 `goal` / `open tasks`，不得假设或编造**（[15 §2](15-pause-vs-done.md)）。
- 输出：严格 JSON `{"verdict":"continue|needs_human|errored","reason":"..."}`；**不包含 `done`**，返回 `done` 视为未知 verdict → `errored`。
- 调用形态：一次性、无工具、无历史、JSON mode、输出预算受限。
- 模型：默认复用会话的模型；可配置独立小模型（`classifier_model`）。
- 失败：nil/异常/坏 JSON/未知 verdict → `errored`，**不**当作 continue；记录事件与指标。
- 限速：同一会话同一窗口最多一次；`classify_after_seconds` 控制。

### 5.5 升级生命周期

```mermaid
stateDiagram-v2
    [*] --> open: 判定需要人
    open --> notifying: 选择 Notifier
    notifying --> awaiting_reply: 至少一个通知送达
    notifying --> open: 全部失败（退避重试）
    awaiting_reply --> nudged: 再次催办（可选）
    awaiting_reply --> resolved: 收到回复 / 人工解决
    nudged --> awaiting_reply: 继续等待
    awaiting_reply --> expired: 超过 expires_at
    open --> cancelled: 会话关闭 / 用户停止监督
    expired --> resolved: 事后人工处理
```

- 同一会话同一时刻最多一个 `open/awaiting_reply` 升级；新的升级会把旧的置为 `resolved` 且 `resolution=superseded`（保留审计）。
- 通知失败不代表升级失败：记录仍 open，事件 `escalation.notify_failed`，按退避重试。
- 升级记录落持久存储（SQLite/Postgres）；回复在进程重启后仍能关联。

### 5.6 通知：Notifier Registry

| Notifier | 用途 | 依赖 |
| --- | --- | --- |
| `inbox` | API 收件箱（默认，`GET /v1/escalations`） | 无外部依赖 |
| `callback` | 客户出站 webhook | 客户订阅 |
| `email` | 发到值班邮箱 | Sender |
| `channel` | Slack/Telegram 等 | Channel |
| `sms`（未来） | 紧急升级 | 第三方 |

规则：

- 按 `notify_order` 顺序尝试；至少一个成功即进入 `awaiting_reply`。
- 每个 notifier 记录：目标、provider message id、thread anchor、状态、错误。
- 平台消息只带 token/thread，不带内部 session_id。
- 默认 `inbox + callback`，不依赖外部平台即可上线。

### 5.7 回复与唤醒

```mermaid
sequenceDiagram
    participant P as TUI/Slack/Email
    participant H as Host/Sender/API
    participant M as Sentinel Manager
    participant S as Session

    P->>H: 回复文本
    H->>M: resolve(token | thread | unique open)
    M->>M: allowlist / strip quote
    M->>S: 注入 turn (source=supervision_reply, client_input=true)
    alt 会话存活
        S-->>M: 新回合开始
    else 会话已回收
        M->>S: resume
        S-->>M: 恢复成功 / 明确失败
    end
    M->>M: escalation.resolved + 删 token
```

- 回复解析优先级：token → 该通道唯一 open 升级 → thread anchor → 丢弃并记录。
- allowlist 必须校验；不在名单的回复不唤醒会话。
- 回复作为新的 user 消息注入同一会话，不是“恢复旧回合”。
- 回复成功后：`escalation.resolved`，清除 `held`、`nudge_count`；会话继续跑新回合。
- 回复失败（resume 不支持）：升级保持 `awaiting_reply`，事件 `escalation.reply_failed`，API 可见。

### 5.8 持久化与去重

- `supervision_state` 持久化 `held / nudge_count / last_report_sig / last_evaluated_at / completed_at / completed_by / completion_summary`，重启不重复升级；完成声明幂等，新外部回合开启新 episode（[15 §3](15-pause-vs-done.md)）。
- 同一 `last_report_sig`（相同 park 原因 + 相同最后文本）在一个窗口内只评估一次。
- 通知投递有 `notification_id` 唯一键；重试不重复发送同一条平台消息。
- 升级 token 是 HMAC 短串，一次性；解析成功后删除。

### 5.9 安全与体验

- 分类器输出不被信任：只接受枚举值；未知值按 `errored`。
- 升级问题文本会脱敏（不包含密钥、完整路径、内部 ID）。
- 免打扰窗口：仍记录升级，但不发送；窗口结束后汇总发送一次。
- 用户显式停止（`POST /v1/turns/{id}/cancel` 或客户端停止动作）→ 本轮不做 Sentinel 动作。

### 5.10 验收

- 会话 park 超过阈值 → 产生 `session.parked` → 评估 → 通知 → `escalation.awaiting_reply`。
- 人在 TUI/Slack/Email 回复 → 同一会话继续 → `escalation.resolved`；重启后回复仍能关联。
- 分类器失败 → 不 nudge、不升级，指标 +1，确定性路径仍工作。
- agent 调用 `acp_session_complete` → `supervision.completed`、open escalation `resolution=completed`、不再 nudge；重复调用幂等；回合失败不完成；存在 open permission escalation → `409 approval_pending`。
- 同一会话不出现两个 open 升级；重复窗口不重复通知。
- 会话被回收后回复能 resume；不支持 resume 时明确失败，不静默新建。

### 5.11 模块化：内建机制 + 唯一可替换的 Notifier

Sentinel 是**模块化**的，但不是“全部解耦”：判定与执行（detector、classifier、决策、动作、escalation 状态机）都是 Kernel 内建模块，按策略配置；**只有消息发/收的 Notifier 是可替换的 Provider 模块**。模块化不等于独立进程——Notifier 有三种集成形态（§4.9）：`builtin`（inbox/callback/email/channel，随二进制）、`source`（Go 源码包构建期链接）默认与 Kernel 同进程；`process`（外置独立进程）才需要隔离。

```mermaid
flowchart LR
    EV["回合事件 / park / 计时"] --> DET["detector 模块（内建，确定性）"]
    DET -->|anomaly| ARB["仲裁 / 决策"]
    DET -->|无法判定| CLS["classifier 模块（内建，一次 LLM）"]
    CLS -->|verdict| ARB
    ARB --> ACT["action 模块（内建，固定词表）"]
    ARB --> FSM["escalation FSM"]
    FSM <--> NOT["Notifier 模块（可替换：发 / 收）"]
```

| 模块 | 归属 | 可替换 | 说明 |
| --- | --- | --- | --- |
| detector（`response_timeout` / `response_duplicate`） | Kernel 内建 | 否 | 确定性、禁 LLM/网络；阈值与动作可配 |
| classifier | Kernel 内建 | 否（模型可配） | 单次 LLM、严格 JSON；坏输出=`errored` 不动作 |
| action | Kernel 内建 | 否 | 固定词表 `nudge/cancel/escalate/resolve`；`approval.decide` 永不作为动作 |
| notifier | 可插拔模块（builtin/source/process） | 是 | 消息发/收的具体传输；幂等、不改状态 |

内置 notifier：`inbox`（API 收件箱）、`callback`（webhook）、`email`、`channel`（复用 Channel 机制，§5.6），均为 `builtin`。自定义 notifier 可选：`source`（Go 源码包构建期链接）或 `process`（外置独立进程），经 `plugins.json`（`kind=notifier` + `integration`）注册，但**都不是默认形态**。

选择与组合（per-session，`supervision.json`）——只有 `notifiers` 可引用外部模块：

```json
"ci-fixer": {
  "modules": {
    "detectors": ["response_timeout", "response_duplicate"],
    "classifier": "builtin",
    "notifiers": ["inbox", "callback"],
    "actions": ["nudge", "cancel", "escalate", "resolve"]
  }
}
```

- `detectors` / `classifier` / `actions` 只能选内置模块，**不接受外部 Provider**。
- `notifiers` 可含内置名或注册的 notifier 模块；未知名称 → apply 时整份拒绝。模块名用点分隔命名空间（如 `acme.oncall`），须符合 `^[a-z0-9][a-z0-9._-]{0,62}$`（**不含冒号**）。
- 判定顺序不变（§5.3）：确定性 detector 先于 classifier；classifier 失败不当 continue。
- Notifier 失败只影响投递：按 `notify_order` 尝试下一个；全部失败时升级保持 `open` 并重试，不丢状态。
- 热更新：notifier 配置变更在安全点生效；进行中的 escalation 用已提交版本，不撕裂。
- 每个 notifier 的发送/接收有超时与并发上限；超时=该 notifier 失败，不影响 Kernel 判定。

### 5.12 机制与实现的解耦：Kernel / Notifier 边界与接口

Sentinel 用 **Kernel（机制）+ 模块化 Provider** 两层：判定、状态与执行全部在 Kernel；唯一跨出的接口是 **Notifier**——消息发/收的传输模块。这里的“解耦”只针对通知传输，不针对 detector/classifier/action：它们内建在 Kernel，避免为每个组件都引入独立进程与额外故障面。Notifier 可以是同进程内置模块，也可以是外部实现，但都遵守同一逻辑接口。

```mermaid
flowchart LR
    subgraph K["Sentinel Kernel（机制，全部内建）"]
        SCH["tick 调度 / 候选"]
        ORD["确定性优先判定"]
        ARB["仲裁 / 决策"]
        FSM["escalation 状态机"]
        EXEC["唯一执行原语"]
        ROUTE["回复路由 token→唯一 open→thread→丢弃"]
        AUD["去重 / 持久化 / 审计"]
    end
    subgraph P["Notifier 模块（唯一可替换边界）"]
        SEND["Send（发）"]
        RECV["Receive（收）"]
    end
    SCH --> ORD --> ARB
    ARB --> FSM --> EXEC
    FSM --> AUD
    FSM -->|Notification 信封| SEND
    SEND -.->|Delivery| FSM
    RECV -.->|Reply（不可信）| ROUTE
    ROUTE -->|按 token/thread 归属| FSM
```

**边界一句话**：Kernel 决定“做什么、何时做、做完状态怎么变”；Notifier 只回答“这条通知经哪条通道发出、回复从哪条通道接回”。Notifier 永远不能做五件事：写 DB/EventLog；直接注入 Turn 或取消会话；改变 escalation 状态；决定 verdict 或动作 verb；看到内部 session 结构（它只拿到有界信封）。

#### 5.12.1 职责矩阵

| 能力 | 归属 | 说明 |
| --- | --- | --- |
| tick 调度、候选选择（`waiting` 且 idle ≥ 阈值） | Kernel | 轮询，非事件回调 |
| 确定性优先判定顺序（§5.3） | Kernel | 内建 detector，顺序固定 |
| signal 仲裁、去重、优先级 | Kernel | — |
| 模糊停车分类（一次 LLM） | Kernel 内建 classifier | 严格 JSON；坏输出=`errored` |
| 决策 → 固定动作计划（`nudge/cancel/escalate/resolve`） | Kernel | 动作词表归 Kernel |
| escalation 状态机、同会话唯一 open、`superseded` | Kernel | Notifier 不可写 |
| park/升级/通知去重 | Kernel | `last_report_sig` / `notification_id` |
| 回复归属解析（token→唯一 open→thread→丢弃） | Kernel | Notifier 只转发不可信 Reply |
| 持久化、事件发布、审计 | Kernel | Notifier 无 DB/EventLog 直连 |
| 安全闸（输出不可信、脱敏、quiet hours、显式 stop） | Kernel | — |
| 会话副作用（注入 Turn / cancel） | Kernel | 唯一执行原语 |
| “是否超时 / 是否重复”的事实判定 | Kernel 内建 detector | 计时器 / 归一相似度 |
| 通知发送（outbound） | Notifier 模块 | 幂等；返回 Delivery |
| 回复接收（inbound） | Notifier 模块 | 只交给 Kernel 的 Reply sink，不自行处理 |

#### 5.12.2 Notifier 模块接口契约

接口是**逻辑契约**，不绑定某一种传输：

- **形态**：`builtin`（`inbox`/`callback`/`email`/`channel`）与 `source`（Go 源码包）与 Kernel 同进程，直接调用 Go 接口；`process` 才进入独立进程、复用 `plugins.json` 的插件传输（与 Channel 同构，stdio + NDJSON JSON-RPC，见 §4.9）。三种形态实现同一逻辑接口；绝大多数部署只用 `builtin`。
- **两个方法**：出站 `Send(Notification) → Delivery`；入站由 notifier 把 `Reply` 交给 Kernel 提供的 sink（`ReplySink(reply)`），Kernel 负责归属解析，notifier 不自行处理。
- **幂等**：以 `notification_id` 幂等；同一 id 重复 `Send` 不得重复外发，应返回同一 `Delivery`（同 `provider_message_id`）。
- **无状态**：notifier 不持有跨会话状态（除声明的有界连接缓存）；所有权威状态归 Kernel，崩溃重启不丢决策依据。
- **超时**：每次 `Send` 有硬 deadline（默认 15s，可按 notifier 配置）；超时 = 该 notifier `failed`。
- **错误**：坏输出、未知枚举、异常一律 = 该 notifier `failed`；**不重试同一 `notification_id` 到同一 notifier**（避免重复外发），交由 Kernel 按 `notify_order` 走下一个。
- **并发**：同一 notifier 的并发上限由 Kernel 控制，超限排队。
- **版本**：`process` notifier 声明 `protocol_version`（落在 Kernel 支持集内）与 `module_version`（审计/兼容检查）；`builtin`/`source` 随二进制版本。

#### 5.12.3 Notifier 接口（Send / Receive）

只有两类交互：Kernel 让 notifier **发**一条通知，或 notifier 把收到的 **回复** 交给 Kernel。下表是逻辑接口：`builtin`/`source` 直接实现 Go 接口，`process` 用等价的 JSON 结构承载。

| 方向 | 接口 | 入参 | 出参 | 归属 |
| --- | --- | --- | --- | --- |
| outbound | `Send(notification)` | `Notification`（信封，§5.12.4） | `Delivery{status, provider_message_id?, thread_anchor?, error?}` | notifier 执行，Kernel 聚合 |
| inbound | `ReplySink(reply)` | `Reply{reply_token?, thread_anchor?, text, received_at}` | `ack`（Kernel 接收即可） | notifier 转发，Kernel 路由 |

`Delivery.status ∈ {delivered, failed}`。Kernel 汇总同一 escalation 的多家 notifier：**至少一个 `delivered` → escalation 进入 `awaiting_reply`**；全部 `failed` → 保持 `open` 并重试（§5.12.5）。

出站信封（逻辑形态，外部 notifier 等价 JSON）：

```json
{"notification_id":"ntf_01J...","escalation_id":"esc_01J...",
 "text":"会话已空闲 143s，仍等待你的输入。回复 continue 继续，stop 停止。",
 "target":{"notifier":"inbox","route":"ops-oncall"},
 "reply_token":"rt_7f3a","thread_anchor":"th_9c1","created_at":"2026-11-30T10:12:00Z"}
```

入站回复（notifier 交给 `ReplySink`）：

```json
{"reply_token":"rt_7f3a","thread_anchor":"th_9c1","text":"continue","received_at":"2026-11-30T10:15:03Z"}
```

notifier 只见 token/thread 与外发文本，**不见**内部 `session_id`；回复里的 `reply_token` 只是 Kernel 可核验的不透明串，notifier 不得解释其含义。

#### 5.12.4 NotificationEnvelope（跨边界的唯一外发数据）

notifier 看不到运行时内部结构，只拿到 Kernel 组装的**只读、有界、脱敏**信封：

| 字段 | 说明 | 约束 |
| --- | --- | --- |
| `notification_id` | 外发幂等键 | Kernel 生成，全局唯一 |
| `escalation_id` | 关联升级 | Kernel 生成；notifier 仅回传 |
| `text` | 展示给接收人的文本 | ≤ 4 KiB，已脱敏 |
| `target` | 投递目标 | `{notifier, route}`；不含内部 ID |
| `reply_token` | 回复归属令牌（可选） | 不透明串，≤ 128 字符 |
| `thread_anchor` | 线程锚点（可选） | 由 notifier 首条投递生成或由 Kernel 指定 |
| `created_at` | 生成时间 | RFC 3339 |

信封总大小 ≤ 16 KiB，**不含**密钥、绝对路径、内部凭据、内部 `session_id`；notifier 不能索取信封之外的数据。这是“解耦”的物理边界：换 notifier 只换“哪条通道发、回复从哪条通道接回”，不改 Kernel 决策。

#### 5.12.5 失败与安全语义（fail-safe）

| 场景 | 判定 | 处理 | 结果 |
| --- | --- | --- | --- |
| `Send` 超时 | 该 notifier `failed` | 按 `notify_order` 尝试下一个 | 其余 notifier 照常 |
| `Send` 坏输出/异常 | 该 notifier `failed` | 同左；**不重发同一 id 到同一 notifier** | 同上 |
| 外部 notifier 进程崩溃 | 该 notifier `failed` | 仅该 notifier 退避重启；Kernel 用下一个 | 同上 |
| 全部 notifier 失败 | 无人收到通知 | escalation 保持 `open`，按退避重试 | 不丢状态，不误关 |
| 入站回复坏 JSON / 未知 token | 回复不可信 | 丢弃并计指标，**不回写状态** | 不误继续/误关闭 |
| 入站 token 命中多条 open | 归属歧义 | 丢弃，记审计，转人工 | 不误继续/误关闭 |

铁律：**Notifier 的任何失败只能导致“不动作 / 保持 open”，绝不能导致“错误地继续”或“错误地关闭”。** 确定性判定路径不依赖 notifier，也不依赖 classifier。

#### 5.12.6 不变量（K1–K6）

- **K1** 只有 Kernel 能迁移 escalation 状态、注入 Turn、取消会话；notifier 永不产生这些副作用。
- **K2** notifier 只收发消息、只返回 `Delivery`/`Reply`；无 DB/EventLog/session 直连，不见内部 `session_id`。
- **K3** 同一 `notification_id` 最多一次外发；同一窗口同签名只评估一次。
- **K4** 入站回复一律不可信，由 Kernel 路由 `token→唯一 open→thread→丢弃`；notifier 不解释 token、不改状态。
- **K5** 换任何 notifier（内置或外部）都不改变判定顺序、verdict 与动作 verb；notifier 失败恒为 fail-safe（不动作 / 保持 open）。
- **K6** 完成只能由显式声明（`acp_session_complete` 或 API/CLI）产生；classifier、detector、notifier 与 `end_turn` 都不能产生完成；完成声明不能批准 permission。

## 6. 机制组合：一条完整业务链

```mermaid
sequenceDiagram
    participant GH as GitHub Actions
    participant WH as Webhook Ingress
    participant TR as Trigger
    participant S as AgentSession
    participant SE as Sentinel
    participant SL as Slack
    participant EM as Email
    participant W as TUI/API

    GH->>WH: CI failed (signed)
    WH-->>GH: 202 delivery_id
    WH->>TR: match ci-failure-fix
    TR->>S: 注入回合："定位并修复"
    S->>S: agent 分析、改代码、跑测试
    alt 成功
        S->>EM: 发送修复摘要邮件
        S->>SE: 回合结束、进入 waiting（未完成）
        Agent->>SE: acp_session_complete（回合成功结束）
        SE->>SE: 记录 supervision.completed → 关闭 episode 监督
        SE->>W: 事件 + 收件箱归档
    else 需要人确认（改依赖版本）
        S->>SE: park(ask_user)
        SE->>SL: 升级："是否允许升级依赖？"
        SL-->>SE: "可以，升到 2.4.0"
        SE->>S: 回复注入 → 继续
        S->>W: WS/SSE 实时展示
    end
```

这条链路同时用到了五个机制，但它们之间没有硬编码依赖：Webhook 只产生事件；Trigger 只决定注入；Sentinel 只订阅 park；Notifier 只负责送达。

## 7. 机制验收矩阵

| 机制 | 最小闭环 | 必须证明的失败路径 |
| --- | --- | --- |
| Trigger | cron 到点 → 回合 → 事件 | 会话忙/关闭/重启/错过 tick |
| Webhook | 签名请求 → 202 → 回合 | 错签/过期/重复/超限/无匹配/重放 |
| Sender | 发送 → delivered → 回复回会话 | 抑制/配额/退信/resume 失败 |
| Channel | 入站 → 回合 → 出站 → 平台 | 重复消息/allowlist/插件崩溃/队列溢出 |
| Sentinel | park → 升级 → 回复 → 续跑 | 分类器失败/通知失败/重启/冷恢复/重复升级 |
