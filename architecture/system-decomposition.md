---
type: Architecture
title: "架构 · 三视角系统拆解（本体 / 行为）"
description: "以本体、行为·规则、行为·过程三视角拆解 ACP Prod 的需求与设计，映射到端口/表/事件/模块"
tags: [architecture, ontology, behavior, decomposition]
status: stable
---

# 架构 · 三视角系统拆解

> 本文用三个视角拆解 [11-prd.md](../docs/11-prd.md)、[03-domain-model.md](../docs/03-domain-model.md)、[02-architecture.md](../docs/02-architecture.md) 所描述的系统：**本体（是什么）— 行为·规则（允许/禁止与判定）— 行为·过程（如何随时间变化）**。三者通过 id/枚举/关系（本体锚点）与端口/表/事件（实现落点）对齐；端口见 [port-contracts.md](port-contracts.md)，表见 [data-schema.md](data-schema.md)，FR 追溯见 [traceability.md](traceability.md)。

## 1. 三视角分工

| 视角 | 回答的问题 | 主要依据 | 判定形态 |
| --- | --- | --- | --- |
| 本体 Ontology | 世界由什么构成、彼此什么关系 | [03](../docs/03-domain-model.md)、[data-schema.md](data-schema.md) | 概念 / 属性 / 关系 / 类型 / 语义 |
| 行为·规则 Behavior（规则） | 什么条件下允许/禁止、谁有权、失败怎么办 | [07](../docs/07-security-ops.md)、[09](../docs/09-config-and-mcp.md)、[12](../docs/12-access-plane.md) | 不变量 / 守卫 / 决策表 / 权限 |
| 行为·过程 Behavior（过程） | 发生什么、状态怎么走、谁参与、消耗什么 | [02](../docs/02-architecture.md)、[13](../docs/13-cfg-dfg.md)、[15](../docs/15-pause-vs-done.md) | 事件 / 动作 / 状态 / 流程 |

本体提供稳定名词；规则层约束名词能被如何使用；过程层驱动名词在时间上迁移。三层缺一不可：只有本体是数据字典，只有规则是策略集，只有过程是流程图。

## 2. 本体（Ontology）：业务世界是什么

### 2.1 语义域与聚合

| 语义域 | 聚合根 / 实体 | 关键类型 / 语义 | 物理表 |
| --- | --- | --- | --- |
| 租户 | `workspace`、`environment`、`user_account`、`membership`、`api_key`、`mcp_token` | 双作用域、scope、租户归属 | workspace / environment / user_account / membership / api_key / mcp_token |
| 配置 | `agent`、`plugin`、`credential`、声明式 bundle | access mode、secret ref、配置面 | agent / plugin / credential / config_resource / config_snapshot |
| 运行 | `agent_session`（聚合根）、`turn` | 托管句柄、stop_reason、usage | agent_session / turn |
| 自动化 | `trigger`、`trigger_run`、`webhook_endpoint`、`webhook_delivery` | schedule kind、misfire、concurrency、dedup | trigger / trigger_run / webhook_endpoint / webhook_delivery |
| 出站 | `sender_pool`、`sender`、`message`、`suppression` | 配额、抑制、投递状态 | sender / sender_pool / message / suppression |
| 通道 | `channel`、`channel_binding` | 三形态、direction、唯一 target | channel / channel_binding |
| 监督 | `supervision_policy`、`supervision_state`、`escalation`、`escalation_event`、`approval`、完成声明 | verdict、episode、显式完成 | supervision_policy / supervision_state / escalation / escalation_event / approval |
| 事件与基础设施 | `event`、`event_subscription`、`outbox`、`idempotency`、`audit_log`、`usage_record`、object ref | seq、generation、storage_ref | event / event_subscription / outbox / idempotency / audit_log / usage_record |

### 2.2 关系（ER 主边）

- `workspace 1—N user / api_key / environment / agent / agent_session / event_subscription / event`
- `agent 1—N agent_session 1—N turn`；`agent_session 1—N channel_binding`；`agent_session 1—0..1 supervision_state`；`agent_session 1—N approval`
- `agent 0..N trigger`；`agent_session 0..N trigger`；`trigger 0..N—1 webhook_endpoint`；`webhook_endpoint 1—N webhook_delivery`
- `sender_pool 1—N sender 1—N message`；`suppression` 以地址唯一
- `channel 1—N channel_binding`
- `supervision_state 1—N escalation 1—N escalation_event`
- **双作用域**：运行态资源同时带 `workspace_id` 与 `environment_id`，查询强制双过滤，跨环境一律按不存在处理。

### 2.3 类型与语义红线

- **标识**：带前缀的 ULID（`sess_`、`trg_`、`run_`、`evt_` 等），内部自增键不外露；`generation` 承担 CAS 版本；`seq` 在 workspace 内单调。
- **托管而非本体**：`agent_session` 是 acp_prod 的托管句柄，底层 ACP 会话由 agent 持有（`acp_session_id` 只是指针），对话与记忆在 agent 侧；acp_prod 从不创建会话，只请求或透传。
- **完成不是状态**：没有“已完成”这个 session 状态；完成由显式声明写入 `supervision_state` 的完成时刻并产生 `supervision.completed`，`end_turn`、plan、分类器都不推断完成。
- **大对象**：事件只存 `storage_ref`，正文入对象存储。

### 2.4 枚举（类型取值，规则层依赖）

| 概念 | 取值 |
| --- | --- |
| session status | provisioning / idle / running / waiting / suspended / failed / closed |
| turn status | queued / running / succeeded / failed / cancelled |
| turn stop reason | end_turn / max_tokens / max_turn_requests / refusal / cancelled / error |
| webhook delivery status | received / verified / rejected / duplicate / matched / no_match / failed |
| message status | accepted / reserved / sending / sent / delivered / retrying / failed / suppressed / duplicate / quota_exceeded / bounced / complained |
| channel / binding status | running·stopped·failed / active·paused·error |
| escalation status | open / notifying / awaiting_reply / nudged / resolved / expired / cancelled |
| approval status | pending / approved / denied / expired / cancelled |
| trigger | 由 `enabled` 与 `state.completed` 推导，无独立复杂状态机 |

## 3. 行为·规则（Behavior）：约束 / 条件 / 逻辑 / 决策 / 权限

### 3.1 不变量（constraints）

任何实现都不得违反的硬约束，可归为五类：**归属**（每资源唯一 workspace，跨租户一律不存在）、**独占**（会话同时至多一个 active turn）、**唯一**（webhook delivery 唯一键、通道 target 唯一、幂等键唯一）、**失败安全**（通知失败不回滚升级、配额失败释放、secret 缺失拒绝）、**显式性**（完成只来自显式声明，被监督方不能自我解除）。

### 3.2 守卫与前置条件（guards）

| 机制 | 条件 | 结果 |
| --- | --- | --- |
| 回合入队 | 会话已有 active turn / 队列满 | 排队；满则拒绝 |
| 回合幂等 | 同键异体 | 冲突，不覆盖 |
| 会话恢复 | 恢复不可用回退加载；仍失败 | 明确报错，不静默新建 |
| 调度 | 一次性触发器与补偿策略组合非法 | 拒绝创建/更新 |
| Webhook | 限流→体积上限→时间窗→验签→去重（固定顺序） | 各自拒绝或去重 |
| 发送 | 抑制名单 / URL 策略 / 幂等 / 日配额全部通过才发送 | 否则不投递 |
| 配置提交 | schema、引用、单 bundle 原子、CAS 全部满足 | 否则拒绝或冲突 |
| 审批决定 | 仅 pending 可迁移；仅人或策略；不可自批 | 拒绝 |

### 3.3 决策表（decisions）

| 决策 | 选项 | 语义 |
| --- | --- | --- |
| 权限策略 | approve-all / **approve-reads（默认）** / deny-all | 读放行、写审批 |
| 触发并发 | queue / skip / replace | 会话忙时的触发行为 |
| 错过策略 | skip / run_once / run_all（补跑封顶，一次性触发器拒绝 run_all） | 错过触发的补偿 |
| 接入模式 | managed / gateway / both | 由谁发起会话 |
| MCP scope | self → operator → admin | 工具可见性递增 |
| secret 解析 | env: / file: / cred:// | 使用点解引用，缺失拒绝 |

### 3.4 权限模型（permissions）

认证（Bearer / HMAC / OIDC / mTLS）产出主体（租户、环境、scope、会话绑定），再按“动作 × 资源”授权：越权拒绝、跨环境按不存在处理。关键禁令是安全边界而非可选：agent 无审批决定工具、不能自批；被监督方不能回复自己的升级、不能改自己的监督策略；完成声明不能批准权限；managed / API 不接受额外 MCP server。限流按面 × 凭据 × scope × 环境分层，超限返回可重试。

### 3.5 失败语义（failure）

| 语义 | 适用 | 含义 |
| --- | --- | --- |
| fail-safe | 通知、分类器 | 只能不动作或保持 open，绝不错误继续或关闭 |
| fail-closed | secret 缺失、配额、发件域校验 | 默认拒绝或不投递 |
| 显式冲突 | 幂等异体、CAS | 显式冲突，不静默覆盖 |
| 至少一次 + 去重 | outbox、webhook | 唯一键去重后收敛 |

## 4. 行为·过程（Behavior）：事件 / 动作 / 状态 / 转换 / 流程 / 参与者 / 资源

### 4.1 事件（facts）

- **信封**：id、seq、workspace、environment、session、turn、type、occurred_at、data、trace_id、storage_ref。
- **域**：session、turn、trigger、webhook、message、email、channel、supervision、anomaly、escalation、approval、config、callback、mcp。
- **语义**：事件总线“信号与事实分离”，不回调 agent loop；会话内有顺序，跨会话消费者自理乱序；配置变更信号不是领域事件。

### 4.2 动作（actions）

API 动词、MCP 工具、WS 命令、CLI 子命令都归约到两个原语：**单一资源服务**（唯一写面，统一 generation/事件/审计）与**单一执行原语**（注入回合）。触发、Webhook、通道、监督最终都是“入队一个带来源的回合”，没有第二条执行路径。

### 4.3 状态机（states / transitions）

| 实体 | 关键迁移 |
| --- | --- |
| session | provisioning → idle → running → waiting →（suspended → 恢复）→ closed；failed 为异常分支 |
| turn | queued → running → succeeded / failed / cancelled |
| webhook delivery | received → verified → matched / no_match；rejected / duplicate 分支 |
| message | accepted → reserved → sending → sent → delivered；retrying → failed；suppressed / duplicate / quota_exceeded |
| escalation | open → notifying → awaiting_reply →（nudged）→ resolved / expired / cancelled |
| approval | pending → approved / denied / expired / cancelled |
| channel / plugin | running ↔ stopped；failed |

### 4.4 流程（flows）

- **回合执行**：API / MCP / 触发 / Webhook / 通道 / 监督 → 入队 → 监督器 → agent 适配器 → agent → 事件流 → 确认（幂等、租约、取消宽限）。
- **定时触发**：调度器租约抢占到期 → 计下一次时间 → 注入信封 → 计数与下次时间同事务 → 一次性触发器完成。
- **Webhook**：入口固定顺序 → 匹配 → 扇出注入 → 接受（重复投递返回同一 delivery）。
- **监督闭环**：等待且达阈值 → 确定性判定（硬阻塞 → 预算 → 重复响应 → 分类器）→ 催办或升级 → 通知扇出 → 回复令牌回到唯一 open → 唤醒；完成仅显式声明。
- **发件**：受理 → 事务性预留 → 投递 → 完成或退避或死信；回复经 conversation token 回接。
- **配置热更新**：监听 → 解析/校验/引用 → 差异 → 单事务 CAS 提交 → 安全点生效 → 失败回滚。

### 4.5 参与者（actors）

| 参与者 | 能做 | 不能做（边界） |
| --- | --- | --- |
| agent | 执行回合、显式声明完成、使用受 scope 限制的工具 | 自批审批、改监督策略、回复自己的升级、用 fs/terminal |
| 人 / operator | 决定审批、经 API/CLI 声明完成、管理配置 | 绕过双作用域与鉴权 |
| 调度 / 监督 / 通知 | 定时注入、评估、通知 | 直接调 agent、改资源语义 |
| 通道 / 插件 | 收发平台消息 | 把平台 SDK 链接进宿主、被 agent 安装或改 argv |
| 外部平台 / 回调 | 投递 Webhook、收回调 | 跨环境 |

### 4.6 资源与有界性（bounded resources）

所有队列、缓冲、帧、响应体、结果都有上限，溢出语义显式：队列满拒绝、订阅缓冲滞后重同步、通道队列丢弃记账、体积超限拒绝、出站重试耗尽进死信。租约（回合、触发、运行、outbox）保证至少一次且可回收。

## 5. 三视角交叉矩阵

| 机制 | 本体（表） | 规则（决策/权限） | 过程（事件/状态） | 端口 | 模块 |
| --- | --- | --- | --- | --- | --- |
| 会话 / 回合 | agent_session·turn | 单活跃、幂等、租约、取消宽限 | session/turn 事件与状态 | Supervisor·TurnQueue·AgentAdapter | `supervisor` `turn-queue` `agent-adapter` |
| 触发 | trigger·trigger_run | 四种 schedule、错过策略、并发、预算 | trigger 事件 | Scheduler | `scheduler` |
| Webhook | webhook_endpoint·delivery | 验签/时间窗/去重/匹配 | webhook 事件 | WebhookMatcher | `webhook-matcher` |
| 出站 | sender·pool·message·suppression | 预留/抑制/配额/可重试判定 | message/email 事件 | SenderTransport | `sender-transport` |
| 通道 | channel·binding | 三形态/单向/去重 | channel 事件 | ChannelModule·ChannelHost·PluginHost | `channel-host` `plugin-host` |
| 监督 / 审批 | policy·state·escalation·approval | 确定性顺序、fail-safe、仅人可决 | supervision/anomaly/escalation/approval | SentinelEvaluator·Notifier·ApprovalService | `sentinel-evaluator` `notifier` `approval-service` |
| 配置 / MCP | config_resource·snapshot·agent | schema/引用/CAS/原子；scope | config 事件；工具可见性 | ConfigProvider·SchemaRegistry·MCPToolAdapter | `config-reconciler` `mcp-adapter` |
| 事件 / 基础设施 | event·outbox·idempotency·audit·usage | 唯一键、至少一次、有界 | event 与 seq | EventLog/EventBus·Outbox·ObjectStore | `event-bus-outbox` `resource-store` `object-store` |
| 凭据 / 鉴权 | api_key·mcp_token·credential | 面×凭据×scope×环境 | — | Authenticator·Authorizer·RateLimiter·SecretResolver | `authn-authz` `secret-resolver` |
| 接入 / 可观测 | 无独立资源 | 稳定退出码、脱敏、有界导出 | — | CLI·Observer·Health | `cli` `observer` |

## 6. 覆盖度与尚缺机检的部分

- 已机检：概念链接、事件名闭合、端口签名、DDL 表闭合、20 模块 ↔ 详设 ↔ 追溯闭合、统一模板、首参、表列约束。
- 尚属文档约定、未机检的缺口按三视角归类：本体缺机器可读的实体/关系 schema；规则层的决策表（权限、并发、错过、scope）是散文而非可执行用例；过程层缺“事件 → 合法状态迁移”的覆盖矩阵，权限矩阵也缺逐 scope 用例。

## 7. 验收判据

- **SD1**：本文为 OKF concept，且含三视角小节（本体 / 行为·规则 / 行为·过程）。
- **SD2**：§2 的语义域与物理表 ⊆ [data-schema.md](data-schema.md) 的表集合，不发明表。
- **SD3**：§5 覆盖 [layering-and-modules.md](layering-and-modules.md) §3 的全部模块 slug，模块集合一致。
- **SD4**：§3 的决策与守卫可逐条判定（每个决策有明确选项与结果），不下“应该更好”这类模糊结论。
- **SD5**：§4 的每个状态机只引用 §2.4 已声明枚举中的取值。
