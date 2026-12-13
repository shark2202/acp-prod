# 关键流程序列图

由 `modeling/arch_diagrams.py` 从 `processes.yaml` 的 `steps[].actor/action/next` 生成；
参与者是步骤的 `actor`，箭头按 `next` 的线性顺序排列（分支/重试在 BPMN 图里保留完整形态）。

## 常驻会话建立与多轮对话（P-SESSION）

```mermaid
sequenceDiagram
  autonumber
  participant API
  participant ResourceStore
  participant Supervisor
  participant AgentAdapter
  participant EventLog
  API->>ResourceStore: 鉴权并解析 workspace/environment；校验 scope、会话配额与 agent 可用性 [S1→S2]
  ResourceStore->>Supervisor: 持久化 AgentSession(status=provisioning)，写 outbox [S2→S3]
  Supervisor->>AgentAdapter: 启动 agent 子进程（argv 数组，不经 shell）；按连接协商 ACP 版本 [S3→S4]
  AgentAdapter->>Supervisor: managed 发起 session/new；gateway 透传外部 ACP client 的会话创建 [S4→S5]
  Supervisor->>API: 握手成功进入 idle；能力快照写入 Agent.capabilities [S5→S6]
  API->>EventLog: 接受 POST turns，交给回合管线（P-TURN）；返回 202 + turn_id [S6→S7]
  EventLog->>Supervisor: 回合与流式增量按 seq 追加，投影到 WS（主）/SSE（降级） [S7→S8]
  Supervisor->>API: 回合结束：成功回 idle；等待输入回 waiting 并记录 wait_reason [S8→S6]
  API->>API: DELETE /v1/sessions/{id} 关闭会话；结束进程、保留审计与事件 [S9→完成]
```

## 回合执行管线（单执行原语）（P-TURN）

```mermaid
sequenceDiagram
  autonumber
  participant API
  participant ResourceStore
  participant TurnQueue
  participant Supervisor
  participant ACP Agent
  participant ApprovalService
  API->>ResourceStore: 鉴权；按 (session_id, idempotency_key) 查重；校验会话状态与队列余量 [T1→T2]
  ResourceStore->>TurnQueue: INSERT turn(status=queued) + outbox；返回 202 + turn_id [T2→T3]
  TurnQueue->>Supervisor: Supervisor 按 FIFO 领取 queued 回合；保证每会话单活跃 [T3→T4]
  Supervisor->>ACP Agent: 向 agent 发 session/prompt；记录首内容增量计时与整回合墙钟 [T4→T5]
  ACP Agent->>ApprovalService: 产出 session/update（text/thought/tool/plan/usage），由 Supervisor 投影为事件 [T5→T6]
  ApprovalService->>ACP Agent: 收到 session/request_permission 时创建 Approval 并等待决定（P-APPROVAL） [T6→T5]
  Supervisor->>TurnQueue: prompt response 到达：按 stopReason / 错误 / 取消写终态与 usage [T7→T8]
  TurnQueue->>TurnQueue: 释放活跃槽；领取下一条 queued 回合；队列保留其余条目 [T8→T3]
```

## 权限审批（P-APPROVAL）

```mermaid
sequenceDiagram
  autonumber
  participant ApprovalService
  participant User
  participant Supervisor
  ApprovalService->>ApprovalService: 创建 Approval(kind=permission)，记录工具、参数摘要、风险与原始请求引用 [A1→A2]
  ApprovalService->>User: 策略裁决：读类按 approve-reads 自动批准；写/执行进入人工；无人值守默认 deny [A2→A3]
  User->>ApprovalService: 经 API/WS/CLI 决定 allow/deny；可带 remember per-tool 规则；agent 无 decide 工具 [A3→A4]
  ApprovalService->>Supervisor: 超时默认 deny（5 min）；回合结束撤销未决；迟到批准不能授权新操作 [A4→A5]
  Supervisor->>Supervisor: 把决定回给 agent：allow→工具继续；deny→拒绝；审批记录保留审计 [A5→完成]
```

## Webhook 入站与匹配（P-WEBHOOK）

```mermaid
sequenceDiagram
  autonumber
  participant WebhookIngress
  participant ResourceStore
  participant WebhookMatcher
  participant TurnQueue
  WebhookIngress->>WebhookIngress: 限流、方法校验、body 上限检查；超限快速拒绝 [W1→W2]
  WebhookIngress->>WebhookIngress: 校验时间戳在 ±5 min 窗口 [W2→W3]
  WebhookIngress->>WebhookIngress: HMAC-SHA256 常量时间比较；失败 401 [W3→W4]
  WebhookIngress->>ResourceStore: 去重键优先级 X-ACP-Delivery > Idempotency-Key > body sha256（默认 24h） [W4→W5]
  ResourceStore->>WebhookMatcher: 持久化 WebhookDelivery（request 摘要 + 原文引用）；验签通过置 verified [W5→W6]
  WebhookMatcher->>TurnQueue: 按 endpoint+method+JSONPath 条件匹配多个触发器；无匹配记 no_match（非错误） [W6→W7]
  TurnQueue->>WebhookIngress: 为每个匹配触发器注入回合（P-TURN）；单 endpoint 可扇出多条 [W7→W8]
  WebhookIngress->>WebhookMatcher: 返回 202 accepted + delivery 状态；ingress 不调用 agent [W8→W9]
  WebhookMatcher->>WebhookMatcher: 人工重放：重新匹配并注入，不重新验签；新 run_id 沿用 delivery_id [W9→完成]
```

## 监督评估、升级与回复（P-SENTINEL）

```mermaid
sequenceDiagram
  autonumber
  participant SentinelEvaluator
  participant ResourceStore
  participant Notifier
  participant ChannelHost
  participant Supervisor
  SentinelEvaluator->>SentinelEvaluator: 选取候选会话；completed_at 非空或 enabled=false 直接 NOOP [E1→E2]
  SentinelEvaluator->>SentinelEvaluator: 确定性命中：硬阻塞→BLOCKED；nudge_count ≥ max_nudges→STUCK；不调 LLM [E2→E3]
  SentinelEvaluator->>SentinelEvaluator: 按 wait_reason 分流：ask_user→question；permission→permission；channel_reply [E3→E4]
  SentinelEvaluator->>SentinelEvaluator: 仅模糊停车调分类器：严格 JSON continue|needs_human|errored；done 视为未知→errored [E4→E5]
  SentinelEvaluator->>ResourceStore: 动作选择：continue→nudge（若启用）；needs_human/blocker→escalate；errored→noop [E5→E6]
  ResourceStore->>Notifier: 创建 Escalation（同会话最多一个 open）；新升级把旧 open 置 superseded [E6→E7]
  Notifier->>ChannelHost: 按 notify_order（inbox/callback/email/channel）投递；至少一个成功→awaiting_reply [E7→E8]
  ChannelHost->>Supervisor: 回复解析 token→唯一 open→thread→丢弃；allowlist 校验；去除引用内容 [E8→E9]
  Supervisor->>SentinelEvaluator: 回复作为新回合注入（source=supervision_reply）；会话已回收则 resume，失败明确报错 [E9→E10]
  SentinelEvaluator->>SentinelEvaluator: 升级终态：resolved/expired/cancelled；通知失败不改变升级状态 [E10→完成]
```
