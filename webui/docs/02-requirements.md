---
type: Requirements
title: "02 · WebUI 需求（FR/NFR）"
description: "61 条编号功能需求、13 条非功能需求、优先级、里程碑与可判定验收"
tags: [requirements, webui, fr, nfr]
status: draft
sources:
  - id: acp-prod-prd
    resource: ../../docs/11-prd.md
    title: ACP Prod PRD
  - id: acp-prod-api
    resource: ../../docs/04-api-contract.md
    title: ACP Prod API 契约
  - id: acp-prod-access
    resource: ../../docs/12-access-plane.md
    title: ACP Prod 接入平面
  - id: acp-prod-events
    resource: ../../contracts/event-catalog.md
    title: ACP Prod 事件目录
---

# 02 · WebUI 需求（FR/NFR）

## 应用级 GenUI 目标

[GenUI 需求与验收](../../features/genui/README.md) 定义下一阶段的默认构建方式。导航、首页、路由、布局、数据绑定、交互和主题均可生成。现有三栏布局是初始模板。G01 至 G10 为独立提案编号，未计入已发布的功能覆盖。

## 可选扩展 · MCP Apps

规划中，未纳入当前版本的必交范围。用户可在会话内查看 MCP Server 提供的交互界面。仅在资源读取、会话关联和受控交互均可用时启用，见 [G-19](../contracts/capability-gaps.md#g-19)。

验收时分别关闭扩展、模拟资源加载失败和断开 WebUI。前两种情况下仍可查看已有文本或结构化结果，无可用结果时明确提示原因。断开后后台任务继续执行。重连不得自动重复调用工具。

## 0. 文档角色与约定

本文是 WebUI 的**需求单一事实源**。它回答「客户端必须做什么」，不回答「怎么实现」；
实现依据见 [03-architecture.md](03-architecture.md)，接口依据见 [05-interface-contract.md](05-interface-contract.md)。

| 约定 | 说明 |
| --- | --- |
| FR ID | `FR-UI-<域><序号>`；域：CONN 连接、SESS 会话、TURN 回合、RT 实时、APP 审批、ESC 升级、AGT agent、AUTO 自动化、MSG 消息/通道、CFG 配置、OBS 观测、GEN 生成式 UI |
| 优先级 | `P0` = v1.0 必须；`P1` = v1.1 快速跟随；P2 不进入 v1 |
| 里程碑 | `W1`–`W7`，定义见 [09-roadmap.md](09-roadmap.md) |
| 验收 | 每条都是 pass/fail 判据；证据与测试映射见 [08-acceptance.md](08-acceptance.md) |
| 依赖缺口 | 运行时未提供的能力以 `G-*` 引用，登记在 [capability-gaps.md](../contracts/capability-gaps.md) |
| 角色 | 角色只是 scope 投影；服务端始终是唯一裁决者 |

**不变量**（所有 FR 隐含）：

1. 只调用公开 `/v1`（含 `/v1/ws` 若启用）或文档定义的 SSE；不读数据库、不直连 agent。
2. 写请求带稳定 `Idempotency-Key`；UI 不因重复点击产生第二次副作用。
3. 事件按 `event.id` 去重、按 `seq` 排序；资源状态以查询结果为准。
4. 未知字段/事件/枚举不得导致崩溃；显示原始值或降级。
5. 不推断任务完成；完成只来自显式声明。
6. 不渲染未消毒 HTML；不把 token/secret 写入 URL、日志或默认持久化。

## 1. 范围

### 1.1 v1.0（P0，W1–W4）

连接与身份、会话列表/详情/创建/生命周期、回合发送与终态、实时事件与续传、
审批收件箱与决策、升级收件箱与回复、agent 只读、事件检查器、全局注意力总览、
生成式 UI 渲染与动作白名单（GEN）。

### 1.2 v1.1（P1，W5–W6）

会话配置项、审批 remember、升级 resolve/reopen、agent 管理、触发器、Webhook、
事件订阅、Sender/Message、Channel/Binding、抑制名单、配置 validate/apply/rollback、
审计与用量。

### 1.3 明确不在范围

ACP 直连、Tauri/桌面/移动、本地 agent 进程、文件系统 RPC、工作流编排、
prompt 评测、多人协作、自动审批/自动完成策略、运行时数据库运维。

## 2. 角色与权限

| 角色 | 典型 scope | 能看到的写动作 |
| --- | --- | --- |
| Viewer | `sessions:read`、`events:read` | 无 |
| Operator | + `sessions:write`、`turns:write` | 建/改/删会话、发/取消回合、park/complete |
| Approver | + `approvals:read/write` | 批准/拒绝 |
| Supervisor | + `supervision:read/write/policy` | 回复升级、改监督策略 |
| Automation | + `triggers:*`、`webhooks:*`、`channels:*`、`senders:*`、`messages:write` | 管理自动化资源 |
| Config Admin | + `config:read/write`、`agents:write`、`admin:*` | 配置 apply/回滚、agent 管理 |
| Auditor | + `audit:read`、`usage:read` | 无（只读导出） |

UI 规则：缺少 scope 的动作**显示为禁用并给出原因**，而不是静默隐藏；`403` 始终以服务端为准。

## 3. 核心用例

| 用例 | 主路径 | 成功判据 |
| --- | --- | --- |
| UC-UI-1 值班接手 | 打开 Overview → 看到 waiting 会话与待办 → 进入会话 → 看事件/回合 → 采取动作 | 3 次点击内到达上下文；状态与原因可见 |
| UC-UI-2 审批高风险动作 | 审批角标 → 打开详情 → 看工具/参数/风险/倒计时 → 批准或拒绝 | 决策落库；重复点击不重复；过期有明确终态 |
| UC-UI-3 回复升级 | 升级角标 → 看问题/通知记录 → 回复 → 会话续跑 | 回复成功与会话唤醒可见；失败可重试 |
| UC-UI-4 调 prompt | 打开会话 → 发回合 → 看流式/工具/终态 → 取消或再发 | 回合不丢不重；终态与 turn 资源一致 |
| UC-UI-5 建/回收会话 | 新建 → 选 agent/policy → suspend/resume/delete | 生命周期动作与 409 处理正确 |
| UC-UI-6 排查事件 | 打开事件检查器 → 过滤类型/会话 → 暂停/复制 | 原始事件可读；不泄漏 secret |
| UC-UI-7 管自动化 | Trigger/Webhook/订阅 CRUD → 手动运行/重放 | 校验、确认、secret 一次显示正确 |
| UC-UI-8 复核 | 审计筛选 → 复制 request_id → 用量分组 | 结果可导出；数字与资源一致 |

## 4. 功能需求（FR）

### 4.1 连接、身份与能力（CONN）

| ID | 需求 | 优先级 | 里程碑 | 验收（pass/fail） |
| --- | --- | --- | --- | --- |
| FR-UI-CONN1 | 连接向导：输入 Base URL 与 Bearer token，调用 `GET /v1/whoami` 验证后进入主界面 | P0 | W1 | 有效凭据进入；无效凭据显示 401 且不进入 |
| FR-UI-CONN2 | 凭据存储：默认仅内存；可选 `sessionStorage`；禁止 URL/`localStorage` 默认持久化；登出清除 | P0 | W1 | 代码/网络/URL 无 token；刷新后默认重新认证；登出后无残留 |
| FR-UI-CONN3 | 连接状态机：`disconnected/validating/connected/degraded/reauth`；401/403/网络错误分别处理 | P0 | W1 | 五态可观测；401 进入 reauth；403 显示 scope；网络错误可重试 |
| FR-UI-CONN4 | 身份展示：workspace/environment/kind/scopes；不做隐式环境切换 | P0 | W1 | 四项可见；切换环境必须重新认证；无跨环境请求 |
| FR-UI-CONN5 | 能力登记：按端点/事件/scope/运行时版本决定功能可用性；不可用显示原因 | P0 | W1 | 不支持的能力不崩溃、不假成功；原因可见 |
| FR-UI-CONN6 | 部署兼容：同源反代与 CORS 直连两种模式；启动探测与可操作诊断 | P0 | W1 | 两种模式可启动；失败诊断含检查项与 request_id（若有） |

### 4.2 会话（SESS）

| ID | 需求 | 优先级 | 里程碑 | 验收（pass/fail） |
| --- | --- | --- | --- | --- |
| FR-UI-SESS1 | 会话列表：分页、按 `status`/`agent_id` 过滤、状态/等待原因徽标、空/加载/错误态 | P0 | W1 | 游标可继续；过滤生效；三态完整 |
| FR-UI-SESS2 | 创建会话：agent key、name、workdir、permission_policy、supervision；校验与幂等 | P0 | W2 | 201/202 后进入详情；重复提交不建第二会话；422 字段高亮 |
| FR-UI-SESS3 | 会话详情：status、wait_reason、agent、workdir、usage、metadata、supervision | P0 | W2 | 字段可见；未知字段不崩；缺失显示「未知」 |
| FR-UI-SESS4 | 生命周期：suspend/resume/delete；确认与 404/409 处理 | P0 | W2 | 动作成功可验证；`session_busy`/`session_closed` 有对应文案 |
| FR-UI-SESS5 | park 与 complete 语义分离；complete 不关闭会话 | P0 | W2 | 两个动作独立；`approval_pending` 有解释；不把 complete 写成 close |
| FR-UI-SESS6 | 会话首屏：先 snapshot/资源查询，再按 `seq` 订阅；resync 重建 | P0 | W2 | 首屏不依赖事件回放；resync 后状态一致 |
| FR-UI-SESS7 | 会话配置项（模型/模式）：仅在 catalog 暴露时显示；422 不破坏会话 | P1 | W5 | 无 catalog 时隐藏并说明；设置成功当前值更新；422 显示原因 |
| FR-UI-SESS8 | 深链与路由状态：`/sessions/{id}` 可刷新、前进后退；无效 id 显示 not found | P0 | W2 | 刷新恢复；无效 id 有明确空态 |

### 4.3 回合与对话（TURN）

| ID | 需求 | 优先级 | 里程碑 | 验收（pass/fail） |
| --- | --- | --- | --- | --- |
| FR-UI-TURN1 | 发送回合：`text` + 可选 resources + `Idempotency-Key`；乐观 `sending` 占位；202 合并 | P0 | W3 | 立即出现 sending；同键重试不产生第二回合；失败保留草稿 |
| FR-UI-TURN2 | 事件投影：output/thinking/tool/plan/usage 按序归并；终态与 turn 资源一致 | P0 | W3 | 乱序/重复被归并；完成后与 `GET /turns/{id}` 一致（有则） |
| FR-UI-TURN3 | 取消：queued/running 可取消；终态错误处理 | P0 | W3 | `turn_not_cancellable` 显示终态；取消不丢队列其余项 |
| FR-UI-TURN4 | 队列满：429 `queue_full` 显示队列满与 `retry_after`；不自动重发 | P0 | W3 | 草稿保留；用户明确重试；无重复回合 |
| FR-UI-TURN5 | 断线续传：按 `event.id` 去重、`seq` 排序；缺口显式 | P0 | W3 | 重连后无重复消息；缺口有 resync 横幅 |
| FR-UI-TURN6 | 回合详情：stop_reason、usage、error、source、时间；失败显示 code | P0 | W3 | 字段齐全；不把 stop_reason 当任务完成 |
| FR-UI-TURN7 | 输入与键盘：Enter/Shift+Enter、IME、粘贴、多行、长度限制、发送中取消 | P0 | W3 | 中文输入法不误发；Shift+Enter 换行；超长有提示 |
| FR-UI-TURN8 | 安全渲染：Markdown 消毒；禁用原始 HTML；代码转义；链接白名单；工具参数按文本 | P0 | W3 | XSS fixture 不执行；`javascript:` 链接被拒；代码块保留 |
| FR-UI-TURN9 | 诚实降级：无 delta/transcript 时显示「流式不可用」与真实生命周期/摘要 | P0 | W3 | 不生成占位文本；降级原因可见；有数据时自动恢复 |

### 4.4 实时事件（RT）

| ID | 需求 | 优先级 | 里程碑 | 验收（pass/fail） |
| --- | --- | --- | --- | --- |
| FR-UI-RT1 | fetch-SSE 传输：Authorization、`Last-Event-ID`、`id/event/data` 解析、错误可见 | P0 | W2 | 手工构造 SSE 可解析；401/网络错误可区分；游标正确回传 |
| FR-UI-RT2 | 单工作区连接 + 类型/会话过滤；客户端缓冲有界；暂停保留游标 | P0 | W2 | 多视图共享一条流；缓冲超限有丢弃计数；暂停后恢复不丢游标 |
| FR-UI-RT3 | resync：重拉快照/列表、重置游标、显示缺口原因 | P0 | W2 | 收到 resync 后不静默继续；数据与查询一致 |
| FR-UI-RT4 | 重连：指数退避+抖动；online/offline/visibility；401 停止并 reauth | P0 | W2 | 断网恢复自动续传；切回可见恢复；401 不无限重试 |
| FR-UI-RT5 | 可选 WS 适配器：仅部署提供 WS 鉴权时启用；行为与 SSE 等价 | P1 | W5 | 能力关闭时完全隐藏；开启时同一 reducer；无第二套语义 |
| FR-UI-RT6 | 事件检查器：原始 JSON、类型过滤、暂停、复制、脱敏、清空 | P0 | W2 | 原始事件可读；Authorization/secret 不出现；复制内容准确 |
| FR-UI-RT7 | 流健康：最后事件时间、连接态、重连次数、stale 阈值 | P0 | W2 | 超阈值显示 stale；不把 stale 当实时 |

### 4.5 审批（APP）

| ID | 需求 | 优先级 | 里程碑 | 验收（pass/fail） |
| --- | --- | --- | --- | --- |
| FR-UI-APP1 | 待处理审批列表与全局角标；实时新增/移除；空态明确 | P0 | W3 | 角标与 `?status=pending` 一致；事件到达 5s 内更新 |
| FR-UI-APP2 | 审批详情：工具、请求摘要、风险、过期倒计时、会话/回合上下文 | P0 | W3 | 字段可见；可跳转会话；倒计时准确 |
| FR-UI-APP3 | 决策：approve/deny + 幂等键；无乐观成功；过期/已处理有终态 | P0 | W3 | 重复点击不重复决策；`approval_expired`/`approval_not_pending` 显示终态 |
| FR-UI-APP4 | 过期/撤销实时移除；已处理不可再点；列表与详情一致 | P0 | W3 | 事件后条目消失或标记；详情同步 |
| FR-UI-APP5 | remember 规则：仅 API 明确支持时出现；范围与撤销入口可见 | P1 | W5 | 不支持时隐藏；支持时规则可读、可撤销 |

### 4.6 升级（ESC）

| ID | 需求 | 优先级 | 里程碑 | 验收（pass/fail） |
| --- | --- | --- | --- | --- |
| FR-UI-ESC1 | open 升级列表与全局角标；实时更新；空态明确 | P0 | W4 | 角标与 `?status=open` 一致；事件更新可见 |
| FR-UI-ESC2 | 升级详情：kind、status、reason、question、通知记录、年龄 | P0 | W4 | 字段可见；可跳会话；通知失败可见 |
| FR-UI-ESC3 | 人类回复：幂等；成功后会话唤醒；失败可重试 | P0 | W4 | `escalation_reply_failed` 有原因；重复回复不重复注入 |
| FR-UI-ESC4 | 实时生命周期：opened/replied/resolved；不保留过期项 | P0 | W4 | 列表与详情同步；无幽灵条目 |
| FR-UI-ESC5 | resolve/reopen：仅在端点可用时显示；否则说明只读 | P1 | W5 | 端点缺失时不发请求；可用时状态正确 |

### 4.7 Agent（AGT）

| ID | 需求 | 优先级 | 里程碑 | 验收（pass/fail） |
| --- | --- | --- | --- | --- |
| FR-UI-AGT1 | Agent 列表/详情：status、access_mode、capabilities、last_error；缺失字段不崩 | P0 | W4 | 状态可见；未知字段降级；空态明确 |
| FR-UI-AGT2 | 注册/更新/删除/探测：需对应 scope；破坏性确认 | P1 | W5 | 无 scope 禁用；409/422 有文案；删除前确认 |
| FR-UI-AGT3 | 凭据安全展示：只显示 env 键名，不显示 secret 值 | P1 | W5 | 网络与 DOM 无 secret 值；无编辑密钥入口 |

### 4.8 自动化（AUTO）

| ID | 需求 | 优先级 | 里程碑 | 验收（pass/fail） |
| --- | --- | --- | --- | --- |
| FR-UI-AUTO1 | Trigger：CRUD、启停、手动运行、runs；schedule 四选一校验；next_run 可见 | P1 | W5 | 非法 schedule 422；next_run 与列表一致；手动运行有结果 |
| FR-UI-AUTO2 | Webhook：CRUD、secret 轮换（仅一次显示）、deliveries、replay | P1 | W5 | secret 只显示一次；重放状态正确；secret 不落日志 |
| FR-UI-AUTO3 | 事件订阅：CRUD、test、replay、deliveries；URL/secret_ref 校验 | P1 | W5 | 非 HTTPS/私网被拒并显示 code；死信可见 |
| FR-UI-AUTO4 | 危险动作：删除/轮换/重放确认与影响说明；部分失败逐项显示 | P1 | W5 | 无静默破坏；失败可定位 |

### 4.9 消息与通道（MSG）

| ID | 需求 | 优先级 | 里程碑 | 验收（pass/fail） |
| --- | --- | --- | --- | --- |
| FR-UI-MSG1 | Sender/Message：列表、创建、验证、详情、重放；kind/type 校验 | P1 | W5 | 422 `sender_type_mismatch` 可见；重放不重复副作用 |
| FR-UI-MSG2 | Channel/Binding：列表、详情、启停、健康、绑定/解绑；单向标记 | P1 | W5 | `channel_unavailable` 可见；绑定冲突 409 有文案 |
| FR-UI-MSG3 | 抑制名单：列表、添加、移除；仅允许 manual 移除 | P1 | W5 | 非 manual 移除被禁；错误按 code |

### 4.10 配置（CFG）

| ID | 需求 | 优先级 | 里程碑 | 验收（pass/fail） |
| --- | --- | --- | --- | --- |
| FR-UI-CFG1 | 配置总览：inventory/status/export、generation、authority、冲突 | P1 | W6 | 数据与 API 一致；冲突可见；导出可下载 |
| FR-UI-CFG2 | 配置变更：validate → preview → apply/rollback；显示 would_change/changes | P1 | W6 | 无预览不 apply；失败不部分应用；回滚有结果 |
| FR-UI-CFG3 | 冲突：`config_conflict` 409 显示冲突键与 resolve 选项；不自动覆盖 | P1 | W6 | 冲突不静默；用户明确选择 take_file/take_api |
| FR-UI-CFG4 | Secret 引用：只显示引用名；不渲染解析值；未解析显示 code | P1 | W6 | DOM/网络无明文；`secret_unresolved` 可见 |

### 4.11 观测（OBS）

| ID | 需求 | 优先级 | 里程碑 | 验收（pass/fail） |
| --- | --- | --- | --- | --- |
| FR-UI-OBS1 | Overview：waiting 会话、pending approvals、open escalations、流健康；数字可点击 | P0 | W2 | 四个数字与对应列表一致；点击可跳转 |
| FR-UI-OBS2 | 审计：按 surface/actor/action/result/时间过滤、导出、复制 request_id | P1 | W6 | 过滤准确；导出格式稳定；request_id 可复制 |
| FR-UI-OBS3 | 用量：按 day/session/agent 分组；图表 + 可访问表格；空数据明确 | P1 | W6 | 数字与 API 一致；图表有表格替代 |
| FR-UI-OBS4 | 全局健康与错误：连接/运行时 ready/降级；错误含 request_id 与重试 | P0 | W1 | 健康状态可见；错误可恢复；不吞错 |

### 4.12 生成式 UI（GEN）

| ID | 需求 | 优先级 | 里程碑 | 验收（pass/fail） |
| --- | --- | --- | --- | --- |
| FR-UI-GEN1 | 回合输出为合法 OpenUI Lang 时用 `Renderer` 渲染为生成式组件；非法或渲染失败回退 Markdown，不崩溃 | P0 | W3 | 合法 Lang 渲染为组件；非法 Lang 回退 Markdown 并提示；无白屏 |
| FR-UI-GEN2 | 生成式动作只走白名单 mutation（`approval_decide`/`escalation_reply`/`session_suspend`/`session_resume`），参数经 zod 校验并检查 scope；破坏性动作不出现生成式入口 | P0 | W3 | 白名单动作成功；缺 scope 返回 forbidden 不发请求；park/complete/delete/cancel 仅原生控件 + 确认 |
| FR-UI-GEN3 | 生成式 UI 开关按会话生效；首次启用注入完整 OpenUI 指令、后续精简；展示时剥离注入块；关闭后发送原文 | P0 | W3 | 开关可切换并持久化；注入块不出现在消息流；关闭后请求体为原文 |

## 5. 非功能需求（NFR）

| ID | 需求 | 判据 |
| --- | --- | --- |
| NFR-UI-PERF1 | 首屏性能 | 首屏路由 JS ≤ 350 KiB gzip；P75 可交互 < 2.5s（宽带） |
| NFR-UI-PERF2 | 大列表/事件 | 1,000 条消息、10,000 事件下无长任务 > 100ms（虚拟化后）；内存 ≤ 200MB |
| NFR-UI-REL1 | 健壮性 | 未知事件/字段/枚举不崩；错误边界可恢复；无未捕获 Promise |
| NFR-UI-RT1 | 实时正确性 | 重连后按 `event.id` 100% 去重；无重复渲染；缺口显式 |
| NFR-UI-A11Y1 | 可访问性 | WCAG 2.2 AA；键盘可达；焦点陷阱；对比度 ≥ 4.5:1；支持减少动效 |
| NFR-UI-RESP1 | 响应式 | 360–1920px 可用；无水平滚动；触控目标 ≥ 44px |
| NFR-UI-SEC1 | 安全 | CSP 无 `unsafe-eval`；Markdown 消毒；token 不入 URL/日志；依赖审计通过 |
| NFR-UI-PRIV1 | 隐私 | 默认无遥测；错误上报 opt-in；脱敏 Authorization/secret/内容 |
| NFR-UI-COMPAT1 | 兼容 | 最新两个 Chrome/Edge/Firefox/Safari；不支持 IE |
| NFR-UI-I18N1 | 国际化 | zh-CN 默认、en-US；无硬编码文案；时间本地化且可看 UTC |
| NFR-UI-OBS1 | 客户端可观测 | 错误带 request_id；连接状态可观测；诊断导出脱敏 |
| NFR-UI-TEST1 | 可测试 | reducer/client 纯函数关键分支单测；contract/E2E 可复跑 |
| NFR-UI-MAINT1 | 可维护 | 模块依赖单向；单文件 ≤ 400 行（SFC ≤ 600）；依赖升级需审批 |

## 6. 需求依赖与发布范围

### 6.1 关键运行时依赖

| 依赖 | 影响的 FR | 状态 | 处理 |
| --- | --- | --- | --- |
| 流式回合事件（`turn.output.delta` 等） | TURN2、TURN5、TURN8 | 缺口 G-01 | 运行时补齐前降级（TURN9）；W3 门 |
| transcript/历史与 turn 输出持久化 | TURN2、TURN6 | 缺口 G-02 | 运行时补齐或由事件重建；W3 门 |
| 浏览器 WS 鉴权 | RT5 | 缺口 G-03 | v1 不做 WS；SSE 已满足 |
| CORS | CONN6 | 缺口 G-13 | v1 同源反代；跨源直连需运行时补 |
| 会话配置 catalog | SESS7 | 缺口 G-05 | 未暴露时隐藏 |
| 快照完整性 | SESS6 | 缺口 G-04 | 客户端组合查询 |
| 审批/升级详情端点 | APP2、ESC2、ESC5 | 缺口 G-06/G-07 | 用列表数据；详情增强延后 |
| 创建会话/回合的形状漂移 | SESS2、TURN1 | 缺口 G-09 | 适配层 + 契约测试 |
| 目录外 `session.suspended` 事件 | SESS3、SESS6 | 缺口 G-15 | 忽略未知事件 + 资源校验 |
| SSE 大写事件信封 | RT1、RT6、TURN5 | 缺口 G-16 | 双形状归一 + 测试 |
| events 无 JSON 历史 | RT6、OBS1 | 缺口 G-17 | SSE 有界缓冲；不声称完整历史 |
| 创建会话忽略 name | SESS2、SESS3 | 缺口 G-18 | 创建后 PATCH 名称 |

### 6.2 发布范围

- **v1.0 发布门**：P0 全部通过；G-01/G-02 的运行时决定已冻结（补齐或接受降级）；同源部署验证通过。
- **v1.1 发布门**：P1 全部通过；自动化/配置/审计的安全与确认路径通过；无新增 P0 回归。
- 任何 FR 延期必须记录在 [08-acceptance.md](08-acceptance.md) 的豁免表，并由独立验收人签字。

## 7. 变更控制

- 新增/删除/改语义 FR：先改本文，再改 08 的验收行与追踪；`check_design.py` 必须保持 PASS。
- 新增运行时依赖：在 [capability-gaps.md](../contracts/capability-gaps.md) 登记 `G-*`，给出决策、责任与门。
- 优先级变更：必须说明发布影响，不允许「悄悄降级」。
