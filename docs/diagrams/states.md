# 状态机图（16）

由 `modeling/arch_diagrams.py` 从 `state-machines.yaml` 生成；`[*]` 是初始/终态伪状态。

## AgentSession 生命周期（SM-SESSION · 主体 AgentSession · 字段 `status`）

```mermaid
stateDiagram-v2
  [*] --> provisioning: session/new 请求（managed）或网关接管（gateway）
  provisioning --> idle: initialize + session/new|resume 成功 / session.ready
  provisioning --> failed: 握手失败/版本不符 / session.failed
  idle --> running: turn 入队并被领取 / turn.started
  running --> idle: turn 成功结束 / turn.completed
  running --> waiting: turn 以 ask_user / 等待回复结束 / session.parked
  waiting --> running: 收到 client input / channel reply / approval / session.unparke
  running --> failed: agent 崩溃/超时/不可恢复错误 / session.failed
  idle --> suspended: idle_ttl 到期，进程回收 / session.reclaimed
  waiting --> suspended: idle_ttl 到期（保留 escalation） / session.reclaimed
  suspended --> provisioning: 下次输入触发 resume
  failed --> provisioning: 显式 retry 或下一次输入
  idle --> closed: DELETE session / session.closed
  waiting --> closed: DELETE session / session.closed
  failed --> closed: DELETE session / session.closed
  suspended --> closed: DELETE session / session.closed
```

## Turn 回合（SM-TURN · 主体 Turn · 字段 `status`）

```mermaid
stateDiagram-v2
  [*] --> queued: POST turns 或内部机制入队 / turn.queued
  queued --> running: Supervisor 领取 / turn.started
  queued --> cancelled: 入队后被取消 / turn.cancelled
  running --> succeeded: prompt response 正常返回 / turn.completed
  running --> failed: agent 错误/崩溃/不可恢复 / turn.failed
  running --> cancelled: 用户取消或 turn_timeout / turn.cancelled
```

## Escalation 升级生命周期（SM-ESCALATION · 主体 Escalation · 字段 `status`）

```mermaid
stateDiagram-v2
  [*] --> open: 确定性规则或分类器判定需要人 / escalation.opened
  open --> notifying: 选择 Notifier
  notifying --> awaiting_reply: 至少一个通知送达 / escalation.notified
  notifying --> open: 全部通知失败（退避重试） / escalation.notify_failed
  awaiting_reply --> nudged: 再次催办（可选）
  nudged --> awaiting_reply: 继续等待
  awaiting_reply --> resolved: 收到回复/人工解决 / escalation.resolved
  open --> resolved: 显式完成声明关闭当前 episode / escalation.resolved
  awaiting_reply --> expired: 超过 expires_at / escalation.expired
  expired --> resolved: 事后人工处理 / escalation.resolved
  open --> cancelled: 会话关闭/用户停止监督 / escalation.resolved
```

## Approval 审批（SM-APPROVAL · 主体 Approval · 字段 `status`）

```mermaid
stateDiagram-v2
  [*] --> pending: session/request_permission / approval.requested
  pending --> approved: 人工 allow 或策略自动批准 / approval.decided
  pending --> denied: 人工 deny 或默认策略拒绝 / approval.decided
  pending --> expired: 超时（默认 5 min） / approval.expired
  pending --> cancelled: 回合结束撤销未决
```

## Message 出站消息（SM-MESSAGE · 主体 Message · 字段 `status`）

```mermaid
stateDiagram-v2
  [*] --> accepted: POST /v1/messages / message.accepted
  accepted --> reserved: 事务性 reserve 成功
  accepted --> suppressed: email 目标命中抑制名单 / message.suppressed
  accepted --> duplicate: 幂等键重复
  accepted --> quota_exceeded: 日配额/可用性检查失败
  reserved --> sending: Sender Worker 领取
  sending --> sent: provider 接受 / webhook 2xx / message.sent
  sent --> delivered: provider 确认送达 / message.delivered
  sent --> bounced: 邮件退信 / email.bounced
  delivered --> complained: 收件人投诉 / email.complained
  sending --> retrying: timeout/5xx/429 / message.retrying
  retrying --> sending: 退避到期，下一次尝试
  retrying --> failed: 重试耗尽 / message.failed
  sending --> failed: 4xx（除 429）等不可重试错误 / message.failed
```

## WebhookDelivery 投递（SM-WEBHOOK-DELIVERY · 主体 WebhookDelivery · 字段 `status`）

```mermaid
stateDiagram-v2
  [*] --> received: ingress 接收请求 / webhook.received
  received --> verified: 时间戳与 HMAC 通过 / webhook.verified
  received --> rejected: 错签/过期/限流/超限 / webhook.rejected
  received --> duplicate: 命中去重键 / webhook.duplicate
  verified --> matched: 匹配到一个或多个触发器 / webhook.matched
  verified --> no_match: 无触发器匹配 / webhook.no_match
  matched --> failed: 入队失败 / webhook.rejected
  no_match --> matched: 人工重放并匹配 / webhook.replay
```

## Channel 通道（SM-CHANNEL · 主体 Channel · 字段 `status`）

```mermaid
stateDiagram-v2
  [*] --> running: 启动成功 / channel.started
  stopped --> running: 启动成功 / channel.started
  running --> stopped: 停止/排空 / channel.stopped
  running --> failed: 插件崩溃/不兼容 / channel.error
  failed --> running: 重启/修复后重试 / channel.started
```

## ChannelBinding 绑定（SM-CHANNEL-BINDING · 主体 ChannelBinding · 字段 `status`）

```mermaid
stateDiagram-v2
  [*] --> active: 创建绑定；目标唯一
  active --> paused: 人工暂停
  paused --> active: 恢复
  active --> error: 投递失败/平台错误
  error --> active: 修复后重试
  error --> paused: 人工暂停
```

## Trigger 派生状态（SM-TRIGGER · 主体 Trigger · 字段 `enabled + state`）

```mermaid
stateDiagram-v2
  [*] --> active: 创建且 enabled=true / trigger.activated
  active --> disabled: PATCH enabled=false / trigger.deactivated
  disabled --> active: PATCH enabled=true / trigger.activated
  active --> completed: one-shot 执行一次或 run_count 达 max_runs / trigger.completed
  active --> expired: 到达 expires_at / trigger.deactivated
```

## 配置代提交（SM-CONFIG-GENERATION · 主体 ConfigGeneration · 字段 `status`）

```mermaid
stateDiagram-v2
  [*] --> candidate: 文件/API/MCP 提交候选快照
  candidate --> rejected: 任一资源非法/引用缺失 / config.rejected
  candidate --> conflict: expected_generation/file_hash 不一致 / config.conflict
  candidate --> applied: diff+CAS+单事务成功 / config.applied
  applied --> writeback_pending: file provider 回写失败
  writeback_pending --> applied: 回写重试成功
```

## 监督 episode（SM-SUPERVISION-EPISODE · 主体 SupervisionState · 字段 `episode`）

```mermaid
stateDiagram-v2
  [*] --> active: 会话创建或外部来源新回合
  active --> held: 人暂停监督决策
  held --> active: 恢复监督
  active --> completed: acp_session_complete / POST complete / supervision.completed
  held --> completed: 显式完成声明 / supervision.completed
  completed --> active: 新的外部来源回合开启新 episode
```

## WebhookEndpoint（SM-WEBHOOK-ENDPOINT · 主体 WebhookEndpoint · 字段 `status`）

```mermaid
stateDiagram-v2
  [*] --> active: 创建入口
  active --> paused: PATCH status=paused
  paused --> active: 恢复
  active --> disabled: 停用/删除
  paused --> disabled: 停用/删除
  active --> active: 轮换 secret（grace 双读）或 endpoint_key（旧路径立即 404）
```

## Anomaly 异常（SM-ANOMALY · 主体 Anomaly · 字段 `resolved_at`）

```mermaid
stateDiagram-v2
  [*] --> detected: response_timeout/response_duplicate 命中 / anomaly.detected
  detected --> resolved: 后续回合恢复正常 / anomaly.resolved
  detected --> detected: 同 kind 再次命中（更新 detail） / anomaly.detected
```

## EventSubscription（SM-EVENT-SUBSCRIPTION · 主体 EventSubscription · 字段 `status`）

```mermaid
stateDiagram-v2
  [*] --> active: 创建订阅
  active --> paused: PATCH status=paused
  paused --> active: 恢复
  active --> disabled: 停用/删除
  paused --> disabled: 停用/删除
```

## Playbook 运行生命周期（设计提案）（SM-PLAYBOOK-RUN · 主体 PlaybookRun · 字段 `status`）

```mermaid
stateDiagram-v2
  [*] --> queued: acp_playbook_run / POST playbook-runs
  queued --> loading: resolved immutable version and verified hash/env
  queued --> stopped: cancel before load
  loading --> running: Python bridge loaded and run(args) started
  loading --> failed: load error/hash mismatch/env mismatch
  loading --> unsupported: no Python 3.8+ interpreter
  loading --> stopped: cancel during load
  running --> completed: Python run returned
  running --> failed: run exception/bridge failure/stall
  running --> stopped: cancel playbook run
```

## Playbook 工作项（设计提案）（SM-PLAYBOOK-ITEM · 主体 PlaybookItem · 字段 `status`）

```mermaid
stateDiagram-v2
  [*] --> pending: run materializes items
  pending --> dispatched: dispatch_turn accepted by runtime
  pending --> deadletter: run ends before dispatch
  dispatched --> succeeded: turn terminal success
  dispatched --> failed: turn failed/cancelled/timeout
  dispatched --> waiting: session/turn waiting for human or approval
  failed --> pending: lifecycle retry
  failed --> deadletter: retry exhausted
  waiting --> pending: human/approval resolved and retry allowed
  waiting --> deadletter: run ends while blocked
```
