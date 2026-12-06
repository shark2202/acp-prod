---
type: Roadmap
title: "06 · 路线图"
description: "M0–M5 里程碑、验收标准、依赖与发布门"
tags: [roadmap]
status: stable
---

# 06 · 路线图

## 0. 排序原则

> 实施顺序、模块排期与源码门见 [architecture/implementation-plan.md](../architecture/implementation-plan.md)：**先过架构基线，再交付 MVP，后做机制补全与 GA**。

按**依赖**而不是按口号排序：

- **Webhook 是 Trigger 的入口**，所以 Trigger 与 Webhook 同一个里程碑交付，避免“只能定时、不能接事件”的半成品。
- **Sentinel 的逆向往返依赖 Channel/Sender**，但不应被它们阻塞：MVP 先用 `inbox + callback` 完成闭环，Channel/Sender 作为 Notifier 升级项。
- **常驻 ACP 是地基**，没有它，后面所有机制的延迟、恢复、事件都不可靠。
- **Headless 核心，交互从第一天就是 JSON + API；`app` 集成 WebUI 作为单一产品交付**：每个里程碑的能力都必须能经 JSON 文件或 API 完成，不依赖任何 UI；`app` 内嵌 WebUI、TUI（Claude Code / Codex / Pi）都只是这些能力的客户端。
- **部署基线是单机 file + SQLite（参考 Hive）**：v1 用一个进程 + JSON 文件 + SQLite 跑通全部机制；Postgres/多副本是后置的规模化形态，不阻塞里程碑。

## 1. 里程碑总览

| 里程碑 | 主题 | 核心交付 | 出口标准 |
| --- | --- | --- | --- |
| **M0** | 契约与骨架 | OpenAPI、领域模型、错误/事件目录、API 骨架、鉴权、幂等、事件日志、fake ACP agent | 契约测试可跑；API 可创建/查询空资源；事件可经 WS（主）/ SSE（降级）读取 |
| **M1** | 常驻 ACP 内核 + API 会话 | Supervisor、会话/回合、队列、取消、resume、权限、WS/SSE 实时、会话/回合 API（**fs/terminal 客户端方法与 ACP 认证禁用**） | fake agent 全绿；一个真实 ACP agent 完成多轮常驻对话 |
| **M2** | Trigger + Webhook | Scheduler、Trigger CRUD、WebhookEndpoint、签名/去重/重放、投递记录、API + JSON 管理 | 签名事件 → 回合；重复不重复执行；重启不丢 |
| **M3** | Sentinel MVP | park 检测、确定性规则、分类器注入、Escalation、inbox/callback notifier、回复唤醒、API inbox | 无人值守 park → 升级 → 回复 → 续跑；重启可恢复 |
| **M4** | Sender + Channel | 发件器/池/配额/抑制/回复路由；通道协议 + Telegram/Slack 插件 + 绑定管理 | 真实邮件送达与回复；真实双向通道；Sentinel 可用 email/channel |
| **M5** | 生产加固 | 多租户隔离、配额、审计导出、指标、HA/排空、混沌、SLO | 压测/故障演练通过；安全评审通过；发布门全绿 |

## 2. 工作流

| 工作流 | 负责 | 贯穿里程碑 |
| --- | --- | --- |
| **Runtime** | ACP supervisor、进程管理、事件归一、permissions（**禁用 fs/terminal 客户端方法与 ACP 认证**） | M1 → M5 |
| **Mechanisms** | trigger/webhook/sender/channel/sentinel 的状态机与 worker | M2 → M4 |
| **API / SDK** | OpenAPI、资源服务、WS/SSE 实时、CLI + SDK | M0 → M5 |
| **Config / MCP** | JSON 文件面、reconciler、MCP server 与工具目录（docs/09） | M0 → M5 |
| **Platform/Ops** | 数据库、outbox、限流、可观测、部署、安全 | M0 → M5 |

## 3. 各里程碑详细范围

### M0 · 契约与骨架

**目标**：先把“接口长什么样”钉死，避免边写边改协议。

交付：

- `contracts/openapi.yaml`（OpenAPI 3.1）：Agents、Sessions、Turns、Events 的核心路径 + 错误模型。
- `contracts/event-catalog.md`、`contracts/error-catalog.md`。
- Go 服务骨架：配置、日志、请求 ID、RFC 9457 错误、鉴权中间件、scope 校验、幂等中间件、游标分页。
- 数据库迁移：**v1 先上 SQLite（单机 file + SQLite，参考 Hive）**，固定 resources / events / outbox 表语义；Postgres 作为规模化后端按同一迁移语义补充。
- fake ACP agent：可脚本化 `initialize / session/new / prompt / update / permission / cancel / crash`。
- WS 端点（`/v1/ws`，子协议 `acp.realtime.v1`）与 SSE 降级端点、事件写入；二者共享 `seq` 游标（见 docs/12 §3）。
- CLI + TypeScript SDK：`acp-prod serve` / `login` / `keys` 等；登录、工作区选择、API Key 管理全部经 API 完成，无内置界面。

出口标准：

- 所有 M0 端点有契约测试（成功/错误/鉴权/幂等）。
- fake agent 可被 supervisor 启动并完成一次 `initialize`（supervisor 可先是最小实现）。
- `GET /v1/sessions/{id}/events`（SSE）与 WS 订阅都能收到手工写入的事件，且 `seq` 一致。
- CLI/SDK 能登录、创建 API Key、列出空会话；JSON 配置可被加载与校验。

### M1 · 常驻 ACP 内核 + API 会话

**目标**：让一个真实 agent 以常驻会话跑多轮，TUI/SDK 能经 WS（主）/ SSE（降级）实时看。

交付：

- ACP client：stdio JSON-RPC、分帧、请求路由、取消、stderr 环形缓冲、进程组回收。
- Supervisor：会话创建/恢复/回收、LRU、`idle_ttl`、`max_lifetime`、崩溃退避。
- 回合队列：FIFO、单活跃、`queue_full`、取消、超时。
- 事件归一：text/thought/tool/plan/usage/notice/compaction → 统一事件。
- 权限：`Approval` 资源、默认 `approve-reads`、非交互 deny、超时 deny、迟到拒绝。
- fs/terminal 客户端方法与 ACP 认证：**全部禁用**（不声明 `fs.*` / `terminal` / `auth.terminal`，请求 `-32601`）；不实现 root set / 原子写 / 终端生命周期，也不调用 `authenticate` / `auth/login` / `logout` / `auth/logout`。
- WS/SSE 实时：WS 订阅 + 轻量命令（`turn.create` / `turn.cancel` / `approval.decide` / `escalation.reply` / `session.snapshot`，写入带幂等键）；SSE 断线续传、`resync`、每会话过滤；两者共享 `seq`。
- **ACP 网关**（仅 `access_mode` 含 `gateway` 的 agent）：对外 ACP server、对内 ACP client 的双角色代理；stdio 前端 `acp-prod gateway --agent <key>` 与 HTTP `/acp/agents/{key}`（`ACP_PROD_GATEWAY_ADDR`）；外部 `session/prompt` 与 API/trigger 共用同一 per-session FIFO 与事件日志（[02 §3.7](02-architecture.md)）。
- 会话/回合 API + WS/SSE：消息流、工具事件、权限审批、取消、用量、历史，供 TUI/SDK 消费。

出口标准：

- fake agent 覆盖：握手失败、协议不符、分帧、超大帧、EOF、崩溃、取消、权限矩阵、fs/terminal 与 ACP 认证请求被拒（`-32601`）。
- 至少一个真实适配器（建议 Claude 或 Codex）完成：创建会话 → 两轮对话 → 取消 → 回收 → resume → 再对话。
- 至少一个真实 ACP client（TUI/IDE）经网关完成 `initialize → session/new → 多轮 session/prompt → 断线重连 resume`；对 `access_mode` 不含 `gateway` 的 agent 越权访问返回 404。
- 常驻 vs 冷启动的首 token 延迟对比有数据（目标 p50 降低 ≥ 60%）。
- 进程无孤儿；节点重启后会话可恢复或明确失败。

### M2 · Trigger + Webhook

**目标**：外部事件能可靠唤醒 agent。

交付：

- Scheduler：`next_run_at`、cron（UTC）、interval、one-shot、并发策略、错过策略。
- Trigger API + JSON 定义（列表、倒计时、手动运行、启停），TUI/SDK 可操作。
- WebhookEndpoint：创建/轮换/停用、key/secret、限流、来源 IP（可选）。
- Ingress：HMAC、时间戳、去重、body 上限、delivery 持久化、202。
- 触发器匹配：endpoint + method + JSONPath 条件。
- 注入：模板渲染、payload 模式、结构化元数据、批量 drain（同一时刻多事件合并成一条消息）。
- MCP 自建触发器预算：服务端填充默认 `max_runs`/`expires_at`，连续自触发达上限自动停用（`trigger.paused_budget`）。
- Webhook 投递 API + 导出：状态、匹配结果、重放。

出口标准：

- 正确签名 → 202 → 回合；错误签名 → 401；重复 → `duplicate` 且不重复执行。
- 无匹配 → `no_match`；创建触发器后重放 → 执行。
- 进程重启：已接收 delivery 不丢；调度不重复执行；错过策略正确。
- 1000 并发 webhook 压测：无丢失、无重复、p99 接收 < 100ms。
- 文件、API、MCP 看到一致的触发器与投递状态。

### M3 · Sentinel MVP

**目标**：无人值守时，卡住能被发现，人回一句话能继续。

交付：

- `SupervisionPolicy` per session；默认关闭，显式开启。
- park 检测：`status=waiting` + `wait_reason` + 空闲阈值。
- 确定性规则：硬阻塞、预算耗尽、`response_duplicate`（loop breaker）；**不做完成推断**。
- 分类器：可注入的 `ClassifyFn`、JSON 契约（`continue|needs_human|errored`）、失败不动作、独立模型可选。
- Escalation：持久记录、token、状态机、同会话唯一 open、旧升级以 `resolution=superseded` 关闭。
- Notifier：`inbox`（API 收件箱）+ `callback`（出站 webhook）；投递记录与重试。
- 回复：`POST /v1/escalations/{id}/reply`（TUI/SDK 或客户系统回传）、allowlist、resume；**MCP 不暴露 reply**。
- 完成：显式声明（agent 经 `acp_session_complete`，或人经 API/CLI）；写 `completed_at`、发 `supervision.completed`、关闭当前 episode 的 open escalation（`resolution=completed`）。
- 持久化：`held / nudge_count / last_report_sig / completed_at`。
- 升级 API + inbox：列表、详情、回复、解决（TUI/SDK 消费）。

出口标准：

- 人为制造 park → 超过阈值 → 升级出现在 inbox（API）→ 回复 → 同一会话继续 → 升级 resolved。
- 分类器坏 JSON/超时 → 不 nudge、不升级，指标可见；确定性路径仍触发。
- 重启后：未解决升级仍在；回复仍能关联；不重复通知。
- 会话被回收后回复 → resume 成功；不支持 resume → 明确失败。
- agent 声明完成 → `supervision.completed`、不再 nudge；重复声明幂等；新外部输入开启新 episode；`mcp:self` 改 supervision policy → 403，`acp_escalation_reply` 不存在（`-32601`）。

### M4 · Sender + Channel

**目标**：agent 能主动发消息（邮件 / 外部 webhook），也能在真实聊天平台双向对话。

交付：

- Sender / SenderPool / Suppression / Message（email + outbound webhook）。
- reserve/complete 配额事务、轮换策略、幂等、发送日志。
- SMTP 优先；至少一个 ESP（SES 或 SendGrid）API。
- 入站回复：provider webhook + IMAP 轮询二选一，conversation token 路由。
- 域名验证检查（SPF/DKIM/DMARC 提示）。
- Channel 协议 `acp-channel/1`、Host、插件进程管理、绑定 API + JSON 定义。
- 第一方插件：Telegram、Slack（至少一个双向；另一个可先单向但必须标记）。
- Sentinel 的 `email` / `channel` notifier 接线。

出口标准：

- 邮件：发送 → delivered → 回复 → 同一会话继续；抑制/配额/退信路径正确。
- 通道：真实入站 → 回合 → 出站 → 平台；重复消息不重复执行；插件崩溃隔离。
- 一个会话同时绑定 web channel + Slack，消息不串会话。
- Sentinel 能通过 email 和 channel 完成升级与回复。

### M5 · 生产加固

**目标**：能对外提供服务，而不是只能在演示环境跑。

交付：

- 多租户与环境隔离审计：所有查询带 `workspace_id` + `environment_id`；跨租户、跨环境测试；config 提升流程（export/apply）验证。
- 配额与限流：workspace / key / session / endpoint / sender 五层。
- 审计导出、用量报表、计费事件。
- 可观测：OpenTelemetry trace、Prometheus 指标、结构化日志、关键告警。
- 高可用：API 多副本、scheduler leader、runtime 排空、数据库故障恢复。
- 安全：密钥轮换、签名审计、SSRF/命令注入/路径穿越测试、依赖扫描。
- 混沌：杀 agent 进程、断数据库、断网络、磁盘满、慢消费者、重复 webhook。
- 文档：部署、升级、回滚、runbook、SLO。

出口标准：

- 故障演练全过：单节点宕机不影响已接收事件；会话可恢复或明确失败；无重复升级。
- 压测达到目标容量：并发会话数、回合吞吐、webhook 吞吐、邮件吞吐。
- 安全评审无高危；依赖无已知高危。
- 发布门（见 §5）全绿。

## 4. 依赖关系

```mermaid
flowchart LR
    M0["M0 契约与骨架"] --> M1["M1 常驻 ACP + API"]
    M1 --> M2["M2 Trigger + Webhook"]
    M2 --> M3["M3 Sentinel MVP"]
    M3 --> M4["M4 Sender + Channel"]
    M4 --> M5["M5 生产加固"]
    M0 --> SDK["CLI + SDK"]
    SDK --> M1
    M2 --> OPS["可观测/限流"]
    M3 --> OPS
    OPS --> M5
```

可以并行的工作：

- SDK/CLI 与对应 API 可并行（但契约先行）。
- Sender 与 Channel 可并行（都依赖 M1 的会话，不依赖 Sentinel）。
- 可观测与安全基线从 M0 就开始，不等 M5。

## 5. 发布门（每个里程碑都要过）

1. **构建**：`CGO_ENABLED=0` 多平台构建；无 Node/JS 运行时依赖；无新增未批准依赖。
2. **测试**：单元、契约、集成、fake agent 全绿；关键路径 E2E。
3. **契约**：OpenAPI diff 无破坏性变更；事件/错误目录与实现一致。
4. **安全**：依赖扫描、密钥扫描、路径/命令注入用例、权限矩阵。
5. **可观测**：新端点/worker 有指标、日志、trace；告警已配置。
6. **文档**：API 文档、迁移说明、runbook 更新。
7. **客户端**：CLI/SDK 与 API 契约测试共用 fixture；TUI 能完成端到端操作。
8. **回滚**：数据库迁移可回滚；旧版本 API 可读新数据（向前兼容窗口）。

## 6. 测试策略

| 层 | 工具/方法 | 覆盖 |
| --- | --- | --- |
| ACP 协议 | fake agent（可脚本化） | 握手、分帧、事件、权限、取消、崩溃 |
| 契约 | OpenAPI + schema 校验 | 请求/响应/错误/幂等/分页 |
| 机制 | 状态机测试 + fake provider | trigger/webhook/sender/channel/sentinel |
| 集成 | 真实 SQLite（v1 默认）+ 可选真实 Postgres（规模化） | 事务、outbox、去重、并发 |
| E2E | 真实 agent + 真实平台（可选） | 至少一个 agent、一个通道、一个邮件 provider |
| 混沌 | 注入故障 | 进程/数据库/网络/磁盘/慢消费者 |
| 安全 | fuzz + 静态分析 + 手工评审 | 签名、注入、越界、SSRF、租户隔离 |

**真实适配器 E2E 不能省略**：fake agent 证明协议正确，真实 agent 证明生态可用。两者缺一不可。

## 7. 首个可发布版本（GA）的定义

- M0–M4 完成，M5 的关键项完成。
- 支持至少 3 个 ACP agent，能力差异在 API/SDK 中可见。
- Trigger、Webhook、Sentinel 在生产可用；Sender 与 Channel 至少各有一个真实 provider 完成 E2E。
- 单工作区可承载目标并发会话数；故障演练通过。
- 有公开 API 文档、SDK（至少 TypeScript）、迁移指南。
- SLO 与告警上线，能回答“现在哪个会话/投递/升级出了问题”。

## 8. 之后的方向（不进 GA）

- ACP 远程传输（等上游稳定）。
- 多 agent 协作/colony（如果用户真的需要，而不是 workflow 引擎能解决）。
- 更多通道（Discord、飞书、企业微信、WhatsApp）。
- 更多发件 provider 与入站解析。
- 策略市场（预置触发器/监督策略模板）。
- 企业治理：SCIM、审计导出到 SIEM、数据驻留。
