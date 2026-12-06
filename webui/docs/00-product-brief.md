---
type: Product Brief
title: "00 · WebUI 产品简报"
description: "ACP Prod 独立 WebUI 的问题、用户、价值、定位、指标与边界"
tags: [product, webui]
status: draft
sources:
  - id: acp-prod-brief
    resource: ../../docs/00-product-brief.md
    title: ACP Prod 产品简报
  - id: acp-ui
    resource: https://github.com/formulahendry/acp-ui
    title: formulahendry/acp-ui（main @ cd9c3cb）
    author: "human:formulahendry"
    last_modified: "2026-12-04T00:00:00Z"
---

# 00 · WebUI 产品简报

## 1. 问题

ACP Prod 把外部 ACP agent 变成常驻、可编排、可观测、可审计的服务端资源。核心 runtime 刻意保持 **headless**：配置与操作走 JSON + HTTP API；2026-12-06 起单二进制 `app` 内嵌 WebUI 作为单一产品交付，WebUI 只是公开 API 的默认客户端，不是特权入口。开发者仍可在自己惯用的 TUI 里工作。早期“不捆绑 UI”的决定对人留下三个空档：

1. **注意力没有落点。** 会话在无人值守时 park、升级、等待审批；值班人员需要一个跨会话的「现在需要我做什么」视图，而不是逐个会话 `tail` 事件。
2. **审批与升级需要共享界面。** 权限审批、升级回复、完成声明是带责任的人类动作；把它们塞进某个人的终端，无法交接、无法审计地展示上下文，也无法让非工程角色参与。
3. **运行时的语义在通用 ACP 客户端里丢失。** [acp-ui](https://github.com/formulahendry/acp-ui) 已证明「会话列表 + 流式对话 + 权限对话框 + 流量监视」是好的 Web 交互；但它直连 ACP agent，把 agent 当成唯一事实源，看不到 ACP Prod 的 Approval、Escalation、Supervision、Trigger、Webhook、Audit、Usage 等一等资源，也无法复用运行时的持久化、幂等与续传语义。

因此需要一个**独立的 Web 客户端**：它不改变「headless runtime」定位，只作为公开 API 的一个消费者，把「需要人」的部分做成可共享、可审计、可降级的工作台。

## 2. 产品主张

**ACP Prod WebUI 是一个只经公开 `/v1` 工作的浏览器控制台：把运行时的会话、审批、升级与自动化资源，收敛成一张「注意力队列」和一张「会话工作区」。**

三条主张：

- **看真相，不看推测。** 会话是否完成只认 `supervision.completed` / `SessionCompletion`；UI 不从「没有新事件」推断完成，不把「回合结束」写成「任务完成」。
- **做动作，不做旁路。** 所有写操作都是 `/v1` 上的普通请求，带 `Idempotency-Key`、scope 与审计；没有隐藏 RPC、没有直连 agent、没有客户端特权字段。
- **缺能力就明说。** 运行时没发布的事件、没实现的端点、没暴露的配置项，UI 不伪造；用能力登记与降级状态如实呈现。

一句话：**核心交互仍用公开 API/JSON，事实由运行时 API 提供；`app` WebUI 是把两者接起来的默认客户端。**

## 3. 目标用户

| 用户 | 场景 | 关心什么 |
| --- | --- | --- |
| **平台值班 / on-call** | 盯会话、处理卡住与失败、在告警后接手 | 一张跨会话的待办；状态与原因；一键进入上下文；不丢事件 |
| **审批人 / 团队负责人** | 批准高风险工具调用、回复升级 | 请求是什么、风险多大、还剩多久；批准/拒绝可追溯 |
| **Agent 开发者** | 调 prompt、看工具调用、切模型/模式、排查失败 | 流式输出、思考/工具时间线、turn 终态、原始事件 |
| **自动化运营** | 管 trigger、webhook、订阅、通道 | 下次运行、最近失败、重放、密钥只显示一次 |
| **审计 / 安全** | 复核谁在何时做了什么 | 审计筛选、请求 `request_id`、动作来源与 scope |
| **平台集成者** | 把 ACP Prod 嵌进内部平台 | 可独立部署的静态 SPA；只依赖公开 API；可替换主题/品牌 |

非用户：终端重度用户（继续用 TUI/CLI）、需要本地 agent 进程管理的人（用桌面 ACP 客户端）。

## 4. 价值

- **缩短「发现需要人」到「人做出决定」的时间**：审批/升级进入同一个收件箱，带倒计时与上下文。
- **把会话从终端搬到可交接的界面**：状态、回合、工具、审批、升级、用量在同一工作区，刷新/换设备可恢复。
- **让运行时语义可见**：`wait_reason`、`stop_reason`、`park`、`complete`、`suspend/resume` 不再埋在 JSON 里。
- **为第三方客户端提供参考实现**：证明「headless runtime + 独立 Web 客户端」可以既不强耦合，也不丢能力。

## 5. 定位与关系

| 关系 | 说明 |
| --- | --- |
| 与 ACP Prod 运行时 | **外部消费者**。只调用 `/v1`；不改运行时；不读 SQLite；不使用 MCP/ACP 网关的内部通道 |
| 与 TUI / CLI | 平级客户端。TUI 仍是开发主入口；WebUI 补共享、可视化与审批场景 |
| 与 acp-ui | 交互与 Web 架构的参考，不是分支。传输、会话模型、权限模型全部按 ACP Prod 重写 |
| 与第三方 UI | 参考实现。API 是契约；任何人都可以用同一套端点做出等价客户端 |

## 6. 成功标准

产品是否成立，只看六件事（均可观测）：

1. **首屏可用**：连接成功后 2 次点击内到达会话工作区或待办队列；P75 首屏可交互 < 2.5s（宽带）。
2. **注意力不丢**：新的 pending approval / open escalation 在 5s 内出现在收件箱与角标；重连后不重复、不遗漏。
3. **动作可信**：审批/回复/完成的成功与失败都能在审计中找到对应 `request_id`；重复点击不产生第二次副作用。
4. **流式不撒谎**：有 delta 事件时按序渲染；没有时明确显示「当前运行时未提供流式内容」，不生成假文本。
5. **恢复一致**：断网/切 tab/刷新后，按 `seq` 续传并去重；无法续传时显式 `resync` 并重建快照。
6. **安全可守**：agent 输出不能执行脚本；token 不进入 URL/日志/默认持久化；跨环境请求返回 404 且 UI 不泄漏存在性。

## 7. 范围原则

1. **API-only。** 任何 UI 能力必须能追溯到 `/v1` 端点或事件；没有「只有 UI 能调」的后门。
2. **合同优先。** 以 [docs/04-api-contract.md](../../docs/04-api-contract.md) 与 [contracts/openapi.yaml](../../contracts/openapi.yaml) 为契约；实现差异进入 `G-*` 登记与适配层。
3. **诚实降级。** 缺事件、缺端点、缺 scope 时显示「不可用 + 原因」，不隐藏已存在的风险，也不模拟成功。
4. **不推断完成。** 完成是显式声明；回合 `stop_reason` 只描述回合，不描述任务。
5. **最小权限。** UI 按 token scope 显示/禁用动作；服务端仍是唯一裁决者。
6. **可独立部署。** 静态资源 + 同源反代即可运行；不要求 runtime 内置前端。

## 8. 非目标

- 不做 ACP 直连客户端（不经运行时的 stdio/WS/HTTP agent 连接）。
- 不做本地 agent 进程管理、Tauri 桌面壳、移动打包、应用商店分发。
- 不做工作流/DAG 编排器、prompt IDE、agent 评测平台。
- 不做运行时管理后台的全部能力：多副本/HA、数据库运维、密钥后端管理不在 v1。
- 不做实时协作（多人光标/评论）、IM 内嵌、邮件客户端。
- 不替代审计系统；只提供筛选与导出入口。
- 不提供「自动完成」「自动批准」的默认策略；审批与完成始终是显式人类/策略动作。

## 9. 约束与假设

| 约束 | 影响 |
| --- | --- |
| 浏览器不能为 WebSocket 设置 `Authorization` | v1 实时用 fetch-SSE；WS 仅作为可选适配器（G-03） |
| 运行时当前无 CORS 处理 | v1 默认同源反代部署；跨源直连需运行时补 CORS（G-13） |
| 运行时事件目录已定义但部分事件未发布 | 聊天流式、工具时间线在缺口期降级（G-01/G-02） |
| API key 是长期凭据 | 默认只存内存；`sessionStorage` 需显式选择；不用 `localStorage` |
| 事件是信号不是真相 | UI 以资源查询/快照为准，事件用于增量与实时性 |
| 单 workspace/environment per token | 切换环境 = 重新连接/换 token，不做隐式切换 |

## 10. 与仓库其他文档的关系

- 运行时产品与需求：[`docs/11-prd.md`](../../docs/11-prd.md)；API 契约：[`docs/04-api-contract.md`](../../docs/04-api-contract.md)；接入平面：[`docs/12-access-plane.md`](../../docs/12-access-plane.md)。
- 本工程的详细需求见 [02-requirements.md](02-requirements.md)；验收见 [08-acceptance.md](08-acceptance.md)。
