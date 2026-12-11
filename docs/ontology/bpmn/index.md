# BPMN 流程图索引

生成物：`python3 modeling/diagram_export.py`；源是 `modeling/ontology/process/*.yaml`。

每个流程有两种形态：`bpmn/<id>.bpmn`（BPMN 2.0 XML，可导入 bpmn.io / Camunda）与
`bpmn/<id>.svg`（泳道 + 任务 + 排他网关 + 失败分支，直接可看）。

## 常驻会话建立与多轮对话（P-SESSION）

- 类别：core；触发：POST /v1/sessions（managed），或外部 ACP client 经网关接管（gateway）
- 参与者：User、API、AuthService、ResourceStore、Supervisor、AgentAdapter、ACP Agent、EventLog
- 图：[svg](bpmn/P-SESSION.svg) · [bpmn](bpmn/P-SESSION.bpmn)

```mermaid
flowchart TD
  S1["S1 API<br/>鉴权并解析 workspace/environment；校验 scope、会话配"]
  S2["S2 ResourceStore<br/>持久化 AgentSession(status=provisioning)，写 "]
  S3["S3 Supervisor<br/>启动 agent 子进程（argv 数组，不经 shell）；按连接协商 ACP"]
  S4["S4 AgentAdapter<br/>managed 发起 session/new；gateway 透传外部 ACP "]
  S5["S5 Supervisor<br/>握手成功进入 idle；能力快照写入 Agent.capabilities"]
  S6["S6 API<br/>接受 POST turns，交给回合管线（P-TURN）；返回 202 + tu"]
  S7["S7 EventLog<br/>回合与流式增量按 seq 追加，投影到 WS（主）/SSE（降级）"]
  S8["S8 Supervisor<br/>回合结束：成功回 idle；等待输入回 waiting 并记录 wait_rea"]
  S9["S9 API<br/>DELETE /v1/sessions/{id} 关闭会话；结束进程、保留审计与"]
  S1 --> S2
  S1 -.-> S1_fail["鉴权失败/越权<br/>403 或 404；不落资源"]
  style S1_fail fill:#fef2f2,stroke:#b91c1c
  S1 -.-> S1_fail["配额超限<br/>429 quota_exceeded；不落资源"]
  style S1_fail fill:#fef2f2,stroke:#b91c1c
  S2 --> S3
  S3 --> S4
  S3 -.-> S3_fail["启动失败/握手失败<br/>status=failed，记录 last_error"]
  style S3_fail fill:#fef2f2,stroke:#b91c1c
  S4 --> S5
  S5 --> S6
  S6 --> S7
  S7 --> S8
  S8 --> S6
  S8 --> S9
```

## 回合执行管线（单执行原语）（P-TURN）

- 类别：core；触发：POST /v1/sessions/{id}/turns，或内部机制等价入队
- 参与者：User、API、TurnQueue、Supervisor、ACP Agent、ApprovalService、EventLog、ResourceStore
- 图：[svg](bpmn/P-TURN.svg) · [bpmn](bpmn/P-TURN.bpmn)

```mermaid
flowchart TD
  T1["T1 API<br/>鉴权；按 (session_id, idempotency_key) 查重；校验"]
  T2["T2 ResourceStore<br/>INSERT turn(status=queued) + outbox；返回 2"]
  T3["T3 TurnQueue<br/>Supervisor 按 FIFO 领取 queued 回合；保证每会话单活跃"]
  T4["T4 Supervisor<br/>向 agent 发 session/prompt；记录首内容增量计时与整回合墙钟"]
  T5["T5 ACP Agent<br/>产出 session/update（text/thought/tool/plan"]
  T6["T6 ApprovalService<br/>收到 session/request_permission 时创建 Approv"]
  T7["T7 Supervisor<br/>prompt response 到达：按 stopReason / 错误 / 取"]
  T8["T8 TurnQueue<br/>释放活跃槽；领取下一条 queued 回合；队列保留其余条目"]
  T1 --> T2
  T1 -.-> T1_fail["队列满<br/>429 queue_full"]
  style T1_fail fill:#fef2f2,stroke:#b91c1c
  T1 -.-> T1_fail__body["相同幂等键不同 body<br/>409 idempotency_conflict"]
  style T1_fail__body fill:#fef2f2,stroke:#b91c1c
  T2 --> T3
  T3 --> T4
  T4 --> T5
  T5 --> T6
  T5 --> T7
  T6 --> T5
  T7 --> T8
  T7 -.-> T7_fail_turn_timeout_30_min["turn_timeout（默认 30 min）<br/>session/cancel；cancel_grace 后杀进程组；回合 can"]
  style T7_fail_turn_timeout_30_min fill:#fef2f2,stroke:#b91c1c
  T7 -.-> T7_fail_agent["agent 崩溃<br/>回合 failed；会话 failed；退避重试后下次输入 resume"]
  style T7_fail_agent fill:#fef2f2,stroke:#b91c1c
  T8 --> T3
```

## 会话回收与恢复（P-RESUME）

- 类别：core；触发：idle_ttl / max_lifetime / LRU 触发回收；或回收后的下一次输入
- 参与者：Supervisor、ResourceStore、AgentAdapter、ACP Agent、EventLog
- 图：[svg](bpmn/P-RESUME.svg) · [bpmn](bpmn/P-RESUME.bpmn)

```mermaid
flowchart TD
  R1["R1 Supervisor<br/>按 idle_ttl（默认 15 min）、max_lifetime（12 h）"]
  R2["R2 ResourceStore<br/>保留会话记录、事件、升级、绑定与触发器；状态置 suspended"]
  R3["R3 Supervisor<br/>收到新输入：状态回 provisioning，准备恢复"]
  R4["R4 AgentAdapter<br/>优先 session/resume（v1/v2）；仅不支持时回退 v1 sess"]
  R5["R5 Supervisor<br/>恢复成功进入 idle/running；重建 MCP 连接"]
  R6["R6 Supervisor<br/>resume/load 都不可用：明确失败，不静默新建『看起来一样』的会话"]
  R1 --> R2
  R2 --> R3
  R3 --> R4
  R4 --> R5
  R5 --> R6
```

## 触发器调度与注入（P-TRIGGER）

- 类别：mechanism；触发：Scheduler 到点；或 POST /v1/triggers/{id}/run
- 参与者：Scheduler、ResourceStore、TurnQueue、Supervisor、AgentAdapter、EventLog
- 图：[svg](bpmn/P-TRIGGER.svg) · [bpmn](bpmn/P-TRIGGER.bpmn)

```mermaid
flowchart TD
  G1["G1 Scheduler<br/>按 UTC 计算 next_run_at（cron/interval/at/de"]
  G2["G2 Scheduler<br/>到点触发；按 concurrency=queue|skip|replace 处理"]
  G3["G3 Scheduler<br/>渲染 prompt_template（仅字符串替换）；组装 payload（js"]
  G4["G4 TurnQueue<br/>target=session 向既有会话注入回合；target=ephemera"]
  G5["G5 ResourceStore<br/>写 TriggerRun 与 state（last_run_at/run_cou"]
  G6["G6 Scheduler<br/>错过策略：skip / run_once / run_all（at/delay "]
  G7["G7 Scheduler<br/>达到 max_runs/expires_at 自动停用；agent 自建触发器连"]
  G1 --> G2
  G2 --> G3
  G2 -.-> G2_fail_concurrency_skip["concurrency=skip 且会话忙<br/>记录 skipped，不产生第二个回合"]
  style G2_fail_concurrency_skip fill:#fef2f2,stroke:#b91c1c
  G3 --> G4
  G4 --> G5
  G4 -.-> G4_fail_ephemeral_session_new["ephemeral session/new 或握手失败<br/>本次 failed，记录 last_error；不 resume"]
  style G4_fail_ephemeral_session_new fill:#fef2f2,stroke:#b91c1c
  G5 --> G6
  G6 --> G7
```

## Webhook 入站与匹配（P-WEBHOOK）

- 类别：mechanism；触发：POST /hooks/{endpoint_key}
- 参与者：WebhookIngress、ResourceStore、WebhookMatcher、TurnQueue、EventLog
- 图：[svg](bpmn/P-WEBHOOK.svg) · [bpmn](bpmn/P-WEBHOOK.bpmn)

```mermaid
flowchart TD
  W1["W1 WebhookIngress<br/>限流、方法校验、body 上限检查；超限快速拒绝"]
  W2["W2 WebhookIngress<br/>校验时间戳在 ±5 min 窗口"]
  W3["W3 WebhookIngress<br/>HMAC-SHA256 常量时间比较；失败 401"]
  W4["W4 WebhookIngress<br/>去重键优先级 X-ACP-Delivery > Idempotency-Key "]
  W5["W5 ResourceStore<br/>持久化 WebhookDelivery（request 摘要 + 原文引用）；验"]
  W6["W6 WebhookMatcher<br/>按 endpoint+method+JSONPath 条件匹配多个触发器；无匹配"]
  W7["W7 TurnQueue<br/>为每个匹配触发器注入回合（P-TURN）；单 endpoint 可扇出多条"]
  W8["W8 WebhookIngress<br/>返回 202 accepted + delivery 状态；ingress 不调"]
  W9["W9 WebhookMatcher<br/>人工重放：重新匹配并注入，不重新验签；新 run_id 沿用 delivery_"]
  W1 --> W2
  W1 -.-> W1_fail["超限/方法不允许<br/>413/405/429；不持久化 delivery"]
  style W1_fail fill:#fef2f2,stroke:#b91c1c
  W2 --> W3
  W3 --> W4
  W3 -.-> W3_fail["错签/过期<br/>401；记录 rejected"]
  style W3_fail fill:#fef2f2,stroke:#b91c1c
  W4 --> W5
  W5 --> W6
  W6 --> W7
  W7 --> W8
  W8 --> W9
```

## 出站投递与回复接回（P-SENDER）

- 类别：mechanism；触发：POST /v1/messages（API/MCP/agent）
- 参与者：User、API、SenderWorker、ResourceStore、Sender、SenderPool、External Provider、EventLog
- 图：[svg](bpmn/P-SENDER.svg) · [bpmn](bpmn/P-SENDER.bpmn)

```mermaid
flowchart TD
  M1["M1 API<br/>校验 kind==sender.type；按 (workspace, idemp"]
  M2["M2 SenderWorker<br/>事务性 reserve：抑制(email)/URL 策略(webhook)/日配"]
  M3["M3 SenderWorker<br/>status=sending；email 走 SMTP/ESP，webhook "]
  M4["M4 External Provider<br/>返回 provider message id / HTTP 状态；响应体有界且按"]
  M5["M5 SenderWorker<br/>email 回复经 provider webhook/IMAP 匹配 conve"]
  M6["M6 API<br/>死信 replay：沿用原 message_id 重投，记审计"]
  M1 --> M2
  M1 -.-> M1_fail_kind_sender_type["kind 与 sender.type 不一致<br/>422 拒绝；不落消息"]
  style M1_fail_kind_sender_type fill:#fef2f2,stroke:#b91c1c
  M2 --> M3
  M2 -.-> M2_fail__sender["命中抑制/重复/配额不足/无 sender<br/>置 suppressed/duplicate/quota_exceeded；不投"]
  style M2_fail__sender fill:#fef2f2,stroke:#b91c1c
  M3 --> M4
  M4 --> M5
  M4 -.-> M4_fail_timeout_5xx_429["timeout/5xx/429<br/>指数退避重试（有上限）；耗尽→failed 进死信"]
  style M4_fail_timeout_5xx_429 fill:#fef2f2,stroke:#b91c1c
  M4 -.-> M4_fail_4xx_429["4xx（除 429）<br/>不重试，直接 failed"]
  style M4_fail_4xx_429 fill:#fef2f2,stroke:#b91c1c
  M5 --> M6
  M5 -.-> M5_fail__conversation_token["找不到 conversation_token<br/>进入 unrouted 队列，可人工关联，不丢弃"]
  style M5_fail__conversation_token fill:#fef2f2,stroke:#b91c1c
```

## 双向通道接入与出站（P-CHANNEL）

- 类别：mechanism；触发：平台入站消息，或会话回合输出
- 参与者：ChannelHost、Channel、ChannelBinding、TurnQueue、Supervisor、EventLog
- 图：[svg](bpmn/P-CHANNEL.svg) · [bpmn](bpmn/P-CHANNEL.bpmn)

```mermaid
flowchart TD
  C1["C1 ChannelHost<br/>启动 builtin/source/process 模块；协商 acp-chan"]
  C2["C2 ChannelHost<br/>入站归一为 channel.inbound；按 (binding_id, pla"]
  C3["C3 TurnQueue<br/>向绑定会话注入回合（source=channel）；一个目标同一时刻只绑定一个会"]
  C4["C4 Supervisor<br/>回合输出归一为 5 类出站（message/question/error/fil"]
  C5["C5 Channel<br/>插件投递到平台目标；慢插件不阻塞 agent；队列溢出产生 gap 事件"]
  C6["C6 ResourceStore<br/>绑定变更：目标重复绑定替换旧绑定并审计；绑定只暴露 binding id/thr"]
  C7["C7 ChannelHost<br/>模块崩溃/版本不兼容只影响本通道，置 failed 并记录 health；其他通"]
  C1 --> C2
  C2 --> C3
  C2 -.-> C2_fail__allowlist["重复或不在 allowlist<br/>不注入；记录 rejected"]
  style C2_fail__allowlist fill:#fef2f2,stroke:#b91c1c
  C3 --> C4
  C4 --> C5
  C5 --> C6
  C6 --> C7
```

## 监督评估、升级与回复（P-SENTINEL）

- 类别：mechanism；触发：周期评估 tick（默认 classify_after_seconds 后）
- 参与者：SentinelEvaluator、Supervisor、Escalation、Notifier、ApprovalService、ChannelHost、Sender、EventLog
- 图：[svg](bpmn/P-SENTINEL.svg) · [bpmn](bpmn/P-SENTINEL.bpmn)

```mermaid
flowchart TD
  E1["E1 SentinelEvaluator<br/>选取候选会话；completed_at 非空或 enabled=false 直接"]
  E2["E2 SentinelEvaluator<br/>确定性命中：硬阻塞→BLOCKED；nudge_count ≥ max_nudg"]
  E3["E3 SentinelEvaluator<br/>按 wait_reason 分流：ask_user→question；permi"]
  E4["E4 SentinelEvaluator<br/>仅模糊停车调分类器：严格 JSON continue|needs_human|e"]
  E5["E5 SentinelEvaluator<br/>动作选择：continue→nudge（若启用）；needs_human/blo"]
  E6["E6 ResourceStore<br/>创建 Escalation（同会话最多一个 open）；新升级把旧 open 置"]
  E7["E7 Notifier<br/>按 notify_order（inbox/callback/email/chan"]
  E8["E8 ChannelHost<br/>回复解析 token→唯一 open→thread→丢弃；allowlist 校"]
  E9["E9 Supervisor<br/>回复作为新回合注入（source=supervision_reply）；会话已回"]
  E10["E10 SentinelEvaluator<br/>升级终态：resolved/expired/cancelled；通知失败不改变升"]
  E1 --> E2
  E2 --> E3
  E3 --> E4
  E4 --> E5
  E4 -.-> E4_fail__JSON["分类器坏 JSON/异常/限速<br/>errored：不动作、记指标；确定性路径仍工作"]
  style E4_fail__JSON fill:#fef2f2,stroke:#b91c1c
  E5 --> E6
  E6 --> E7
  E7 --> E8
  E7 -.-> E7_fail["全部通知失败<br/>升级仍 open；退避重试，不回滚"]
  style E7_fail fill:#fef2f2,stroke:#b91c1c
  E8 --> E9
  E9 --> E10
```

## nudge 注入与完成声明（P-NUDGE-COMPLETE）

- 类别：mechanism；触发：分类器 continue 且 nudge 已启用；或 acp_session_complete / POST complete
- 参与者：SentinelEvaluator、Supervisor、TurnQueue、AgentSession、MCPAdapter、API、EventLog
- 图：[svg](bpmn/P-NUDGE-COMPLETE.svg) · [bpmn](bpmn/P-NUDGE-COMPLETE.bpmn)

```mermaid
flowchart TD
  N1["N1 SentinelEvaluator<br/>拼固定信封：wait_reason/stop_reason/最后 assista"]
  N2["N2 SentinelEvaluator<br/>可选 nudge_append 仅做白名单变量替换（无 goal、无表达式、≤2"]
  N3["N3 TurnQueue<br/>向同一 per-session FIFO 注入 source=supervisi"]
  N4["N4 SentinelEvaluator<br/>达到 max_nudges 转 escalate(heartbeat)；nudg"]
  N5["N5 MCPAdapter<br/>acp_session_complete（scope=self，无 Approv"]
  N6["N6 Supervisor<br/>回合内声明记录 completion_pending_turn_id；仅 suc"]
  N7["N7 ResourceStore<br/>写 completed_at/completed_by/summary；发事件；"]
  N8["N8 Supervisor<br/>同一 episode 幂等；任何外部来源新回合开启新 episode 并清空完成"]
  N1 --> N2
  N2 --> N3
  N2 -.-> N2_fail["未知变量/表达式/超长<br/>写入时整份拒绝并给 JSON Pointer；运行时不得静默失败"]
  style N2_fail fill:#fef2f2,stroke:#b91c1c
  N3 --> N4
  N4 --> N5
  N5 --> N6
  N5 -.-> N5_fail__open_permission_escalation["存在 open permission escalation<br/>409 approval_pending；完成不能代替审批"]
  style N5_fail__open_permission_escalation fill:#fef2f2,stroke:#b91c1c
  N6 --> N7
  N7 --> N8
```

## 权限审批（P-APPROVAL）

- 类别：mechanism；触发：agent 发 session/request_permission
- 参与者：ACP Agent、ApprovalService、User、API、WS、Supervisor、EventLog
- 图：[svg](bpmn/P-APPROVAL.svg) · [bpmn](bpmn/P-APPROVAL.bpmn)

```mermaid
flowchart TD
  A1["A1 ApprovalService<br/>创建 Approval(kind=permission)，记录工具、参数摘要、风"]
  A2["A2 ApprovalService<br/>策略裁决：读类按 approve-reads 自动批准；写/执行进入人工；无人值"]
  A3["A3 User<br/>经 API/WS/CLI 决定 allow/deny；可带 remember p"]
  A4["A4 ApprovalService<br/>超时默认 deny（5 min）；回合结束撤销未决；迟到批准不能授权新操作"]
  A5["A5 Supervisor<br/>把决定回给 agent：allow→工具继续；deny→拒绝；审批记录保留审计"]
  A1 --> A2
  A2 --> A3
  A3 --> A4
  A4 --> A5
```

## 配置三面热更新（P-CONFIG）

- 类别：control；触发：文件变更（500ms 防抖）、PATCH/PUT /v1 资源、MCP 工具写入
- 参与者：User、CLI、API、MCPAdapter、ConfigProvider、ConfigReconciler、ResourceStore、EventLog、SecretResolver
- 图：[svg](bpmn/P-CONFIG.svg) · [bpmn](bpmn/P-CONFIG.bpmn)

```mermaid
flowchart TD
  F1["F1 ConfigProvider<br/>从统一入口收取候选：file 监听/API 请求/MCP 调用；provider"]
  F2["F2 ConfigReconciler<br/>解析+JSON Schema+语义+跨文件引用校验；任一非法整份拒绝并给 JSO"]
  F3["F3 ConfigReconciler<br/>与当前资源逐 key diff；读 expected_generation/fi"]
  F4["F4 ResourceStore<br/>单事务更新资源行、generation++、领域事件与 outbox；全有或全无"]
  F5["F5 ConfigReconciler<br/>发布 config.changed；worker 失效缓存；单机即时、规模化轮询"]
  F6["F6 ConfigProvider<br/>file provider 原子回写 applied.json；失败标 writ"]
  F7["F7 ConfigReconciler<br/>安全点生效：只影响未来调度/reserve/评估，不撕裂进行中回合、已 rese"]
  F8["F8 API<br/>GET config/status 暴露 provider/generation"]
  F1 --> F2
  F2 --> F3
  F3 --> F4
  F3 -.-> F3_fail_CAS["CAS 不一致且非幂等<br/>409 config_conflict；两版都保留"]
  style F3_fail_CAS fill:#fef2f2,stroke:#b91c1c
  F4 --> F5
  F5 --> F6
  F6 --> F7
  F6 -.-> F6_fail["回写失败<br/>DB 已提交；标记 writeback_pending，不把陈旧文件再 appl"]
  style F6_fail fill:#fef2f2,stroke:#b91c1c
  F7 --> F8
```

## MCP 自服务（P-MCP）

- 类别：control；触发：会话注入 acp_prod MCP server 后 agent 调用 acp_* 工具
- 参与者：AgentSession、MCPAdapter、API、ApprovalService、ResourceStore、AuthService、EventLog
- 图：[svg](bpmn/P-MCP.svg) · [bpmn](bpmn/P-MCP.bpmn)

```mermaid
flowchart TD
  Q1["Q1 Supervisor<br/>session/new 时经 mcpServers 注入 acp_prod；下发"]
  Q2["Q2 MCPAdapter<br/>acp_whoami 返回 principal/workspace/env/sc"]
  Q3["Q3 MCPAdapter<br/>工具目录由 OpenAPI 生成（acp_*），参数/scope/风险一致；su"]
  Q4["Q4 AuthService<br/>scope 门控：self/operator/admin；不足 403；acp_"]
  Q5["Q5 MCPAdapter<br/>自建 trigger/webhook endpoint；服务端填 max_run"]
  Q6["Q6 ApprovalService<br/>高风险动作（如 supervision_set、高风险管理）进入 Approva"]
  Q7["Q7 MCPAdapter<br/>acp_session_complete 只作用于本会话；越权 404；回合内声"]
  Q8["Q8 MCPAdapter<br/>结果有界、脱敏、提示注入安全；限流降级只读；不返回 secret/内部路径/跨租"]
  Q1 --> Q2
  Q1 -.-> Q1_fail_MCP_server["MCP server 连接/握手失败<br/>不阻塞会话；记录事件并允许会话继续"]
  style Q1_fail_MCP_server fill:#fef2f2,stroke:#b91c1c
  Q2 --> Q3
  Q3 --> Q4
  Q4 --> Q5
  Q5 --> Q6
  Q5 -.-> Q5_fail_mcp_self["mcp:self 尝试发消息/建发件器/改监督策略<br/>403；不落资源"]
  style Q5_fail_mcp_self fill:#fef2f2,stroke:#b91c1c
  Q6 --> Q7
  Q7 --> Q8
```

## 事件流、续传与订阅（P-EVENTS）

- 类别：mechanism；触发：领域资源变更写 outbox；客户端订阅 WS/SSE
- 参与者：EventLog、EventBus、WS、SSE、EventSubscription、Outbox、ResourceStore
- 图：[svg](bpmn/P-EVENTS.svg) · [bpmn](bpmn/P-EVENTS.bpmn)

```mermaid
flowchart TD
  V1["V1 EventLog<br/>事件追加写，workspace 内 seq 单调；写 outbox"]
  V2["V2 EventBus<br/>WS 双向主通道 / SSE 单向降级；按类型前缀、会话、debug 权限过滤"]
  V3["V3 WS<br/>ack + resume_from 续传；SSE 用 Last-Event-ID"]
  V4["V4 EventBus<br/>每连接/会话/客户端有界缓冲；溢出显式 lag/resync，绝不阻塞写者"]
  V5["V5 Outbox<br/>客户订阅 HMAC 投递；失败退出重试，连续失败进死信，可 replay"]
  V1 --> V2
  V2 --> V3
  V3 --> V4
  V4 --> V5
```

## 跨环境配置提升（P-PROMOTE）

- 类别：control；触发：人在源环境 config/export，在目标环境 config/apply
- 参与者：User、CLI、API、ConfigProvider、ConfigReconciler、AuditLog
- 图：[svg](bpmn/P-PROMOTE.svg) · [bpmn](bpmn/P-PROMOTE.bpmn)

```mermaid
flowchart TD
  X1["X1 CLI<br/>源环境 config/export；默认脱敏，只含声明式定义与引用"]
  X2["X2 ConfigReconciler<br/>目标环境 config/apply --dry-run；输出 diff 与校验结"]
  X3["X3 ConfigReconciler<br/>config/apply 原子提交；写审计事件（操作者/源/目标/diff 摘要"]
  X4["X4 ConfigReconciler<br/>运行态（会话/回合/投递/消息/升级）不提升；源/目标环境 key、secret"]
  X1 --> X2
  X2 --> X3
  X3 --> X4
```

## 运维、排障与恢复（P-OPS）

- 类别：ops；触发：人经 CLI/API 查看状态、取消、重放、备份
- 参与者：User、CLI、Observer、ResourceStore、Supervisor、ObjectStore、AuditLog
- 图：[svg](bpmn/P-OPS.svg) · [bpmn](bpmn/P-OPS.bpmn)

```mermaid
flowchart TD
  O1["O1 Observer<br/>暴露 /metrics /healthz /readyz 与 OTel trac"]
  O2["O2 CLI<br/>sessions ls / events tail / escalations "]
  O3["O3 Supervisor<br/>必要时 cancel 回合、resume 会话、重放死信；保留审计"]
  O4["O4 CLI<br/>db backup（VACUUM INTO）+ 配置/对象目录；db check"]
  O5["O5 API<br/>数据库不可用：快速失败 503 + retry_after；supervisor"]
  O1 --> O2
  O2 --> O3
  O3 --> O4
  O4 --> O5
```

## Playbook 编排（设计提案）（P-PLAYBOOK）

- 类别：control；触发：MCP acp_playbook_run 或 POST /v1/playbook-runs
- 参与者：Agent、MCP、API、AuthService、ResourceStore、PlaybookService、PythonBridge、EventLog
- 图：[svg](bpmn/P-PLAYBOOK.svg) · [bpmn](bpmn/P-PLAYBOOK.bpmn)

```mermaid
flowchart TD
  PB1["PB1 Agent<br/>通过 MCP 调用 acp_playbook_run，传 key/version"]
  PB2["PB2 API<br/>鉴权、scope、幂等键与目标范围校验；未授权或跨租户直接拒绝"]
  PB3["PB3 ResourceStore<br/>创建 PlaybookRun(queued) 与 pending item 账本"]
  PB4["PB4 PlaybookService<br/>按 key+version 解析不可变版本，校验 source hash、run"]
  PB5["PB5 PythonBridge<br/>启动外部 Python，发送 init；同步加载脚本并校验 meta/run"]
  PB6["PB6 PlaybookService<br/>执行 run(args)；每个未完成 item 调用 P-PLAYBOOK-DI"]
  PB7["PB7 PlaybookService<br/>汇总 dispatched/dead_lettered/result；run 进"]
  PB8["PB8 API<br/>提供 status/cancel；可选注入有界完成通知，不自动继续业务"]
  PB9["PB9 EventLog<br/>记录 run/item/session/turn 关联与审计；大结果进对象存储"]
  PB1 --> PB2
  PB2 --> PB3
  PB2 -.-> PB2_fail_scope["scope 不足<br/>403 insufficient_scope；不创建 run"]
  style PB2_fail_scope fill:#fef2f2,stroke:#b91c1c
  PB2 -.-> PB2_fail__workspace_environment["跨 workspace/environment<br/>404；不泄露存在性"]
  style PB2_fail__workspace_environment fill:#fef2f2,stroke:#b91c1c
  PB3 --> PB4
  PB4 --> PB5
  PB4 -.-> PB4_fail_hash["hash/权限/环境不匹配<br/>run=failed + 类型化错误；零派发"]
  style PB4_fail_hash fill:#fef2f2,stroke:#b91c1c
  PB5 --> PB6
  PB5 -.-> PB5_fail["解释器缺失/版本过低<br/>run=unsupported；零派发"]
  style PB5_fail fill:#fef2f2,stroke:#b91c1c
  PB5 -.-> PB5_fail__meta["语法/meta 错误<br/>run=failed；带 traceback 摘要"]
  style PB5_fail__meta fill:#fef2f2,stroke:#b91c1c
  PB6 --> PB7
  PB7 --> PB8
  PB8 --> PB9
```

## Playbook 单项派发（设计提案）（P-PLAYBOOK-DISPATCH）

- 类别：control；触发：P-PLAYBOOK 对 pending item 调用
- 参与者：PlaybookService、ResourceStore、Supervisor、AgentSession、TurnQueue、ApprovalService
- 图：[svg](bpmn/P-PLAYBOOK-DISPATCH.svg) · [bpmn](bpmn/P-PLAYBOOK-DISPATCH.bpmn)

```mermaid
flowchart TD
  PD1["PD1 PlaybookService<br/>选择 pending item；确定 target.session_id 或 t"]
  PD2["PD2 ResourceStore<br/>校验已有 session 的归属/状态/权限；若只有 agent_key，则走 "]
  PD3["PD3 PlaybookService<br/>以 item 的 idempotency key 调 dispatch_turn"]
  PD4["PD4 TurnQueue<br/>通过 P-TURN 入队并执行；同 session 保持单活跃，不同 sessi"]
  PD5["PD5 Supervisor<br/>等待 turn 终态；waiting 标记 blocked，不自动批准；失败只按"]
  PD6["PD6 PlaybookService<br/>把 output/turn_id/session_id 返回给 Python r"]
  PD1 --> PD2
  PD2 --> PD3
  PD2 -.-> PD2_fail_agent["agent 未注册/不可用<br/>item=failed 或 deadletter；不启动未知 agent"]
  style PD2_fail_agent fill:#fef2f2,stroke:#b91c1c
  PD3 --> PD4
  PD4 --> PD5
  PD5 --> PD6
  PD5 -.-> PD5_fail_turn["turn 超时/崩溃/取消<br/>item=failed；按 attempts 重试或 deadletter"]
  style PD5_fail_turn fill:#fef2f2,stroke:#b91c1c
```
