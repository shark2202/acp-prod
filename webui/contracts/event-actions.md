---
type: Contract Map
title: "WebUI · 事件 → 动作 → UI 效果"
description: "ACP Prod 事件到客户端 reducer 动作与界面效果的映射，含未知事件与缺口处理"
tags: [contract, webui, events]
status: draft
sources:
  - id: event-catalog
    resource: ../../contracts/event-catalog.md
    title: ACP Prod 事件目录
  - id: gaps
    resource: capability-gaps.md
    title: 运行时能力缺口
---

# WebUI · 事件 → 动作 → UI 效果

> 事件是信号，不是真相。所有 reducer 动作只更新投影；终态/异常触发资源校验。
> 未在根 [事件目录](../../contracts/event-catalog.md) 定义的事件一律按「未知」处理，只进检查器。

## 1. 会话

| 事件 | 含义 | reducer 动作 | UI 效果 | 运行状态 |
| --- | --- | --- | --- | --- |
| `session.created` | 会话创建 | `session/upsert` | 列表新增、详情可用 | 已发布 |
| `session.ready` | 握手/恢复完成 | `session/patch` | 状态/能力更新 | 目录定义 |
| `session.resumed` | 从挂起/失败恢复 | `session/patch` | 状态→idle/运行 | 已发布 |
| `session.resume_failed` | 恢复失败 | `session/patch` + `alert` | 失败原因、重试入口 | 目录定义 |
| `session.reclaimed` | 空闲/生命周期回收 | `session/patch` | 状态→suspended、提示可恢复 | 目录定义 |
| `session.parked` | 回合末等待输入 | `session/patch` | 状态→waiting + wait_reason | 已发布 |
| `session.unparked` | 收到输入/回复 | `session/patch` | 状态→running/idle | 目录定义 |
| `session.failed` | 不可恢复错误 | `session/patch` + `alert` | 失败徽标、错误详情 | 已发布 |
| `session.closed` | 删除/关闭 | `session/remove` 或标记 closed | 列表移除/只读 | 已发布 |
| `session.forked` | 会话 fork | `session/upsert` | 新会话提示 | 目录定义（未支持则忽略） |

## 2. 回合

| 事件 | 含义 | reducer 动作 | UI 效果 | 运行状态 |
| --- | --- | --- | --- | --- |
| `turn.queued` | 入队 | `turn/upsert` | 显示 queued、队列位置（若有） | 已发布 |
| `turn.started` | 开始处理 | `turn/status` | running、开始时间 | 已发布 |
| `turn.output.delta` | 文本增量 | `turn/appendOutput` | 流式正文 | 缺口 G-01 |
| `turn.thinking.delta` | 推理增量 | `turn/appendThinking` | 折叠思考区 | 缺口 G-01 |
| `turn.tool.started` | 工具开始 | `turn/toolUpsert` | 工具卡 pending/running | 缺口 G-01 |
| `turn.tool.completed` | 工具结束 | `turn/toolUpsert` | 工具状态/摘要 | 缺口 G-01 |
| `turn.plan.updated` | 计划变化 | `turn/setPlan` | 计划步骤列表 | 缺口 G-01 |
| `turn.usage` | 用量更新 | `turn/setUsage` | 用量区 | 缺口 G-01 |
| `turn.completed` | 正常结束 | `turn/terminal` + `verifyTurn` | stop_reason/usage；不标记任务完成 | 已发布 |
| `turn.failed` | 失败 | `turn/terminal` + `verifyTurn` | 错误 code、重试入口 | 已发布 |
| `turn.cancelled` | 取消 | `turn/terminal` | 取消状态、队列其余项 | 已发布 |

## 3. 监督与审批

| 事件 | 含义 | reducer 动作 | UI 效果 | 运行状态 |
| --- | --- | --- | --- | --- |
| `supervision.evaluated` | 一次评估 | `supervision/record` | 会话详情中的评估摘要 | 目录定义 |
| `supervision.nudged` | 注入催办 | `supervision/patch` | 催办次数/提示 | 目录定义 |
| `supervision.completed` | 显式完成 | `session/complete` | 完成徽标、by/source；不关闭 | 目录定义/按实现 |
| `anomaly.detected` | 异常识别 | `anomaly/add` | 会话/总览异常标记 | 目录定义 |
| `anomaly.resolved` | 异常恢复 | `anomaly/resolve` | 清除标记 | 目录定义 |
| `escalation.opened` | 创建升级 | `escalation/upsert` + `badge` | 收件箱新增、角标 | 已发布 |
| `escalation.notified` | 通知送达 | `escalation/patchNotify` | 通知记录成功 | 已发布 |
| `escalation.notify_failed` | 通知失败 | `escalation/patchNotify` + `alert` | 通知记录失败、原因 | 已发布 |
| `escalation.replied` | 收到回复 | `escalation/patch` | 状态/会话唤醒 | 已发布 |
| `escalation.reply_failed` | 回复无法唤醒 | `escalation/patch` + `alert` | 失败原因、重试 | 已发布 |
| `escalation.resolved` | 解决 | `escalation/resolve` + `badge` | 移出 open、显示 resolution | 已发布 |
| `escalation.expired` | 超时 | `escalation/resolve` | 移出 open、expired | 目录定义 |
| `approval.requested` | 权限请求 | `approval/upsert` + `badge` | 审批卡/收件箱 | 已发布 |
| `approval.decided` | 审批完成 | `approval/decide` + `badge` | 状态、决策人 | 已发布 |
| `approval.expired` | 审批超时 | `approval/expire` + `badge` | 终态、按钮禁用 | 已发布 |

## 4. 自动化

| 事件 | 含义 | reducer 动作 | UI 效果 | 运行状态 |
| --- | --- | --- | --- | --- |
| `trigger.activated` | 启用 | `trigger/patch` | 状态、next_run | 目录定义 |
| `trigger.deactivated` | 停用 | `trigger/patch` | 状态、原因 | 目录定义 |
| `trigger.fired` | 注入回合 | `trigger/patch` + `turn/hint` | run_count、turn 提示 | 目录定义 |
| `trigger.skipped` | 会话忙/关闭 | `trigger/patch` | 跳过原因 | 目录定义 |
| `trigger.misfired` | 错过处理 | `trigger/patch` | missed_count/policy | 目录定义 |
| `trigger.completed` | one-shot/max_runs | `trigger/patch` | completed | 目录定义 |
| `trigger.paused_budget` | 预算停用 | `trigger/patch` + `alert` | 停用原因 | 目录定义 |
| `trigger.run_failed` | 运行失败 | `trigger/patch` + `alert` | 错误 code | 目录定义 |
| `webhook.received` | ingress 收到 | `webhook/patchDelivery` | 投递出现 | 目录定义 |
| `webhook.verified` | 验签通过 | `webhook/patchDelivery` | 状态 | 目录定义 |
| `webhook.rejected` | 验签/限流失败 | `webhook/patchDelivery` + `alert` | 失败原因 | 目录定义 |
| `webhook.duplicate` | 命中去重 | `webhook/patchDelivery` | duplicate | 目录定义 |
| `webhook.matched` | 匹配触发器 | `webhook/patchDelivery` | trigger_ids | 目录定义 |
| `webhook.no_match` | 无匹配 | `webhook/patchDelivery` | no_match | 目录定义 |
| `webhook.replay` | 人工重放 | `webhook/patchDelivery` | 新运行/操作者 | 目录定义 |
| `callback.delivered` | 回调成功 | `subscription/patchDelivery` | 投递成功 | 目录定义 |
| `callback.failed` | 回调失败 | `subscription/patchDelivery` + `alert` | 失败/attempt | 目录定义 |
| `callback.dead_letter` | 死信 | `subscription/patchDelivery` + `alert` | 死信、重放入口 | 目录定义 |

## 5. 消息与通道

| 事件 | 含义 | reducer 动作 | UI 效果 | 运行状态 |
| --- | --- | --- | --- | --- |
| `message.accepted` | 接收出站 | `message/upsert` | 列表新增 | 目录定义 |
| `message.sent` | 投递方接受 | `message/patch` | 状态/attempts | 目录定义 |
| `message.delivered` | 确认送达 | `message/patch` | delivered | 目录定义 |
| `message.retrying` | 可重试失败 | `message/patch` | retrying/下次时间 | 目录定义 |
| `message.failed` | 重试耗尽 | `message/patch` + `alert` | failed/code | 目录定义 |
| `message.suppressed` | 抑制名单 | `message/patch` | suppressed/原因 | 目录定义 |
| `email.bounced` | 退信 | `message/patch` + `alert` | bounce_type | 目录定义 |
| `email.complained` | 投诉 | `message/patch` + `alert` | complained | 目录定义 |
| `email.replied` | 回复路由 | `message/patch` | conversation/session | 目录定义 |
| `channel.started` | 插件启动 | `channel/patch` | running | 目录定义 |
| `channel.stopped` | 插件停止 | `channel/patch` | stopped/reason | 目录定义 |
| `channel.inbound` | 入站消息 | `channel/patchActivity` | 活动/预览（脱敏） | 目录定义 |
| `channel.outbound` | 出站投递 | `channel/patchActivity` | 活动/kind/seq | 目录定义 |
| `channel.rejected` | allowlist/绑定失败 | `channel/patch` + `alert` | 原因 | 目录定义 |
| `channel.dropped` | 队列溢出 | `channel/patch` + `alert` | gap_from/to | 目录定义 |
| `channel.error` | 插件错误 | `channel/patch` + `alert` | code | 目录定义 |

## 6. 配置与 MCP

| 事件 | 含义 | reducer 动作 | UI 效果 | 运行状态 |
| --- | --- | --- | --- | --- |
| `config.applied` | 配置提交成功 | `config/patch` | generation/source | 目录定义 |
| `config.rejected` | 解析/Schema/引用失败 | `config/patch` + `alert` | file/pointer/code | 目录定义 |
| `config.conflict` | 并发修改 | `config/conflict` | 冲突横幅/解决入口 | 目录定义 |
| `mcp.server.failed` | MCP 注入失败 | `mcp/patch` + `alert` | 会话/agent 提示 | 目录定义 |

## 7. 未知与异常

| 情况 | 处理 |
| --- | --- |
| 未知 `type` | 只进事件检查器；`unknownEventCount++`；不改变领域状态 |
| 坏 JSON / 缺 `id` / 缺 `seq` | 进 `deadLetters`；检查器可见；不崩 |
| 重复 `id` | 丢弃；`dedupDropped++` |
| `seq` 倒退 | 记录；按 `id` 去重后决定是否应用；不覆盖更新资源 |
| 事件引用不存在的实体 | 进 `pendingEvents`；资源加载后重放 |
| 事件 payload 超大 | 检查器截断；领域只取需要的字段 |
| 未知枚举（status/verdict） | 保留原值显示；中性样式；不隐藏 |

## 8. 事件与资源校验

终态/异常事件触发一次资源校验，避免事件丢失/乱序导致投影错误：

| 事件 | 校验 |
| --- | --- |
| `turn.completed/failed/cancelled` | `GET /v1/turns/{turn_id}`（若可用） |
| `session.failed/closed/resumed` | `GET /v1/sessions/{session_id}` |
| `approval.requested/decided/expired` | `GET /v1/approvals`（条目缺失时） |
| `escalation.opened/replied/resolved` | `GET /v1/escalations`（条目缺失时） |
| `config.applied/rejected/conflict` | `GET /v1/config/status` |
| `resync` | 当前视图全部资源 |

> 校验失败不阻塞 UI；显示 `unconfirmed` 并在下次刷新修正。
