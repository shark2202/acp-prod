---
type: Architecture
title: "架构 · 实施里程碑计划（架构优先，MVP 其次）"
description: "把产品目标与架构下推为可执行里程碑：先过架构基线，再交付 MVP，后做机制补全与 GA；含模块排期、pass/fail 出口与 OPCTEAM 代码门"
tags: [architecture, roadmap, implementation, mvp]
status: stable
---

# 架构 · 实施里程碑计划

> 本文把 [06-roadmap.md](../docs/06-roadmap.md) 的 M0–M5 产品路线、[layering-and-modules.md](layering-and-modules.md) 的 20 个模块、[port-contracts.md](port-contracts.md) 的端口、[data-schema.md](data-schema.md) 的 DDL，收敛为**可执行的实施顺序**。硬要求：**先完成架构基线（A0），再交付 MVP（A1–A3 全过），之后才做机制补全与 GA**。每个里程碑都有可复跑的 pass/fail 出口，按 [OPCTEAM.md](../OPCTEAM.md) 的验证准则判定。

## 1. 排序原则

- **架构优先于功能**：先把端口、依赖方向、DDL、错误/超时基线、fake agent 钉死，避免边写边改协议；A0 不过，不进入 A1。
- **MVP 是最小的端到端闭环，不是半成品拼盘**：单机 file + SQLite，真实 ACP agent 常驻多轮，经 API/CLI 驱动，定时与 Webhook 能唤醒，Sentinel 能 park→升级→回复→续跑；Sender/Channel 平台留到 MVP 之后。
- **单一执行原语**：触发、Webhook、通道、监督最终都注入同一回合队列，不新增第二执行路径（[17 §6](../docs/17-interface-catalog.md)）。
- **端口优先、单向依赖、单写者、环境硬边界**：见 [layering-and-modules.md §2](layering-and-modules.md)，A0 即落为 CI 断言。
- **无内置 UI**：每个里程碑的能力都必须能经 JSON 文件 / API / CLI 完成（[06 §0](../docs/06-roadmap.md)）。

## 2. 里程碑总览

| 阶段 | 主题 | 核心交付 | 出口判据（可复跑） | 对应产品路线 |
| --- | --- | --- | --- | --- |
| **A0** | 架构基线（必须先过） | ports 包、20 模块骨架、依赖方向检查、DDL 迁移、错误/超时基线、fake agent | `go build`/`go vet`/依赖检查/迁移/握手全绿 | M0 |
| **A1** | 运行内核（MVP-1） | Supervisor、TurnQueue、AgentAdapter、EventLog/Bus、ResourceStore、Auth、Config、WS/SSE、CLI 基线 | 真实 agent 多轮常驻；seq 一致；cancel/resume/reclaim | M0–M1 |
| **A2** | 自动化入口（MVP-2） | Scheduler、Trigger、Webhook 验签/去重/匹配、注入信封 | 签名→回合；重复不重跑；重启不丢；并发压测 | M2 |
| **A3** | Sentinel MVP（MVP 完整出口） | SentinelEvaluator、Notifier（inbox+callback）、Approval、显式完成 | park→升级→回复→续跑；重启恢复；显式完成 | M3 |
| **B** | 机制补全（post-MVP） | Sender、Channel、PluginHost | 邮件/通道真实 E2E；插件三形态隔离 | M4 |
| **C** | 控制面与扩展 | MCPToolAdapter、CLI 完整、db provider、Observer/Health | 工具目录对账；指标/health；`--follow` | M5 子集 |
| **D** | 生产加固 / GA | 多租户审计、五层限流、审计/用量、HA、安全、混沌 | 发布门全绿；故障演练；压测达标 | M5 / GA |

**MVP 定义**：A0–A3 的出口判据全部通过，单机 file + SQLite 跑通「常驻会话 + 回合 + 定时 + Webhook + Sentinel 最小闭环」，不含 Sender/Channel 平台与完整 MCP/插件。

## 3. 模块排期（20 个模块全覆盖）

| 里程碑 | 主要模块（slug） |
| --- | --- |
| A0 | 全部建骨架：`agent-adapter` `supervisor` `turn-queue` `scheduler` `event-bus-outbox` `resource-store` `config-reconciler` `secret-resolver` `authn-authz` `webhook-matcher` `sender-transport` `channel-host` `sentinel-evaluator` `notifier` `mcp-adapter` `approval-service` `plugin-host` `cli` `observer` `object-store` |
| A1 | `agent-adapter` `supervisor` `turn-queue` `event-bus-outbox` `resource-store` `config-reconciler` `secret-resolver` `authn-authz` `object-store` `cli` `observer` |
| A2 | `scheduler` `webhook-matcher` |
| A3 | `sentinel-evaluator` `notifier` `approval-service` |
| B | `sender-transport` `channel-host` `plugin-host` |
| C | `mcp-adapter` `cli` `observer` |
| D | 全部模块加固（不新增模块） |

每个模块的实现以其详细设计为准（[../detailed-design/](../detailed-design/)），端口以 [port-contracts.md](port-contracts.md) 为准，表以 [data-schema.md](data-schema.md) 为准。

## 4. 各阶段详细出口

### A0 · 架构基线（必须先过）

**交付**：`internal/ports`（仅接口与契约类型，对应 port-contracts §2–§3.23）；20 个实现包骨架与依赖注入组装层；`go list -deps` 依赖方向断言；SQLite 迁移（34 表、WAL、apply/rollback）；统一 RFC 9457 错误模型与请求 ID/trace；所有阻塞路径的 `context` 超时与有界队列基类；可脚本化 fake ACP agent。

**出口判据**：
- **A0-1**：`CGO_ENABLED=0 go build ./...` 与 `go vet ./...` 通过。
- **A0-2**：`go list -deps ./internal/ports` 不含 `os` / `database/sql` / `fsnotify`。
- **A0-3**：20 个实现包互不 `import`；接入面只 import 端口与 `internal/ports`（CI 断言）。
- **A0-4**：迁移 apply→rollback→apply 幂等；表集合与 [data-schema.md](data-schema.md) 一致。
- **A0-5**：fake agent 完成 `initialize → session/new → prompt` 一次往返。
- **A0-6**：每篇详设「验收判据」至少一条登记为测试用例（可 `skip`，但失败即红）。

**不包含**：业务机制行为、真实 agent 适配、任何 UI。

### A1 · 运行内核（MVP-1）

**交付**：AgentAdapter（argv/env/协商/resume/load；`fs/*`、`terminal/*`、ACP 认证一律 `-32601`）；Supervisor（常驻/回收/resume/close/失败域）；TurnQueue（FIFO、单活跃、租约、取消宽限、幂等）；EventLog/EventBus（seq、订阅、WS/SSE、断线续传）；ResourceStore/IdempotencyStore（事务、generation/CAS）；AuthN/AuthZ/RateLimiter 基线；Config file provider + SchemaRegistry；ObjectStore；CLI 基线（命令↔API）。

**出口判据**：
- **A1-1**：一个真实 ACP agent 完成 创建→两轮对话→取消→回收→resume→再对话。
- **A1-2**：WS 与 SSE 共享 `seq`，断线按游标续传，不重放、不丢失。
- **A1-3**：默认 `approve-reads`；非交互 deny；超时 deny。
- **A1-4**：`(session_id, idempotency_key)` 同键异体冲突；跨环境一律按不存在处理。
- **A1-5**：进程组无孤儿；重启后会话可恢复或明确失败，不静默新建。

### A2 · 自动化入口（MVP-2）

**交付**：Scheduler（cron 统一 UTC、interval、at、delay、one-shot、并发、错过策略）；Trigger（`prompt_template` + `payload_mode`，仅字符串替换，不执行代码）；WebhookEndpoint/Delivery（HMAC、时间窗、去重、体积上限、202）；匹配（endpoint + method + JSONPath）；注入信封（含来源与结构化元数据）；replay 不重验签。

**出口判据**：
- **A2-1**：正确签名→202→回合；错误签名拒绝；重复返回同一 delivery 且不重复执行。
- **A2-2**：无匹配记 `no_match`；创建触发器后重放可执行。
- **A2-3**：重启后已接收 delivery 不丢，调度不重复执行，错过策略正确。
- **A2-4**：1000 并发 Webhook 无丢失、无重复，入口 p99 满足设计目标。
- **A2-5**：文件、API、MCP 看到的触发器与投递状态一致。

### A3 · Sentinel MVP（MVP 完整出口）

**交付**：SupervisionPolicy/SupervisionState；park 检测（等待 + 阈值）；确定性判定顺序（硬阻塞 → 预算 → 重复响应 → 分类器）；可注入 `ClassifyFn`（`continue|needs_human|errored`，失败不动作）；Escalation（持久、token、同会话唯一 open）；Notifier（`inbox` + `callback`）；ApprovalService（权限审批）；回复唤醒与显式完成声明。

**出口判据**：
- **A3-1**：人为制造 park → 达阈值 → 升级进 inbox → 回复 → 同会话续跑 → 升级 resolved。
- **A3-2**：分类器坏 JSON/超时 → 不 nudge、不升级；确定性路径仍触发。
- **A3-3**：重启后未解决升级仍在，回复仍能关联，不重复通知。
- **A3-4**：完成只来自显式声明；重复声明幂等；新外部输入开新 episode。
- **A3-5**：MCP 不暴露回复/审批决定类工具；agent 不能自批或改监督策略。

### B · 机制补全（post-MVP）

**交付**：Sender（email + outbound webhook；reserve/complete、抑制、配额、回复路由）；Channel（`acp-channel/1`、Host、绑定、5 类有序出站）；PluginHost（builtin/source/process 三形态、隔离、安全点热更新）。

**出口判据**：邮件 发送→delivered→回复→同会话；真实双向通道入站→回合→出站；重复消息不重复执行；插件崩溃隔离，单通道失败不扩散。

### C · 控制面与扩展

**交付**：MCPToolAdapter（OpenAPI→工具、scope 过滤、有界脱敏、目录对账）；CLI 完整（`--follow`、稳定退出码、`db backup/check/migrate`）；Config db provider；Observer/Health（OTel、Prometheus、structured logs、healthz/readyz）。

**出口判据**：工具目录与 OpenAPI 对账通过；`--follow` 按游标续传；指标/健康端点可用且 `down` 时写请求拒绝。

### D · 生产加固 / GA

**交付**：多租户与环境隔离审计、五层限流、审计导出与用量报表、HA/排空/故障恢复、安全评审、混沌演练、SLO 与告警。

**出口判据**：过 [06 §5](../docs/06-roadmap.md) 发布门；故障演练全过；压测达目标容量；安全评审无高危；能回答“哪个会话/投递/升级出了问题”。

## 5. 源码门（OPCTEAM 可读性与模块化）

每个里程碑合并前都必须满足；违反即阻断，不是建议。

- **可读性**：命名即语义、函数单一职责且短小；注释只解释 why 与不变量，不复述代码；错误带稳定 `code`，不吞错。
- **模块化**：`internal/ports` 只含接口与契约类型；实现包互不 `import`；依赖单向（接入面 → 控制面 → 运行时 → 存储）；组装层集中构造，端口包无全局可变状态。
- **有界与超时**：所有可能阻塞的调用带 `context` 截止时间；队列/缓冲/响应体有上限；SQLite 单写者，agent I/O 不在 DB 关键路径。
- **验证**：每阶段出口用命令复跑；每个被手工抓到的错误固化为回归；CI 跑 `go build`/`go vet`/`go test` + 依赖方向 + 契约。
- **文档同步**：改端口先改 [port-contracts.md](port-contracts.md) 再改实现；详设「验收判据」与测试一一对应。

## 6. 依赖与风险

- **依赖**：A0 → A1 → A2 → A3 串行（A1 是地基）；B 与 C 可在 A3 后并行；D 需 A0–A3 稳定。
- **风险**：常驻进程回收/恢复语义（A1 最高风险，先做 fake agent 与崩溃用例）；Webhook 去重与时序（A2，唯一键 + 单事务）；Sentinel“完成只靠显式声明”（A3，最易误实现为推断）；代码边界腐化（靠 A0 的依赖方向 CI 拦截）。
- **降级**：MVP 的 Notifier 只用 `inbox + callback`，不阻塞在 Email/Channel；真实 agent 至少一个适配器，其余生态后补。

## 7. 验收判据

- **P1**：里程碑顺序为「架构基线（A0）→ MVP（A1–A3）→ 补全（B/C）→ GA（D）」，A0 出口未过不得进入 A1。
- **P2**：20 个模块全部在 §3 排期内，无未排期模块。
- **P3**：每阶段出口均为可复跑命令或可判定断言，不含“能用/更好”这类模糊标准。
- **P4**：§5 源码门覆盖 OPCTEAM 的可读性、模块化、有界/超时、验证、文档同步五项，且可被 CI 断言。
