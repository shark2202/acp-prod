# ACP Prod WebUI（独立客户端）

> 一个**独立部署、只调用 ACP Prod 公开 `/v1` API** 的浏览器控制台。
> 它不嵌入运行时、不直连 ACP agent、不持有特权通道；参考 [acp-ui](https://github.com/formulahendry/acp-ui) 的交互与 Web 架构，但按 ACP Prod 的资源语义重写。

## 当前状态

**v1.1（React 19 + OpenUI 重构）已实现并通过自动化验收**（2026-12-13）。

- 技术栈：React 19 + TypeScript + Vite 6 + React Router 7 + Zustand 4.5 + zod 4，
  渲染层 `@openuidev/react-lang@1.3.0` / `@openuidev/react-ui@0.20.3` /
  `@openuidev/react-headless@0.20.3`（精确锁版本）。
- 形态：聊天优先的三栏工作台（左：导航 + 会话侧栏；中：路由内容；右：会话检查器），
  首版交付 zh-CN + en-US。
- 生成式 UI：回合输出为合法 OpenUI Lang 时用 `Renderer` 渲染为组件；非法或渲染失败
  回退 Markdown 并提示；生成式动作走白名单（ADR-UI-19）；每会话可开关，注入块展示时剥离。
- **42/42 P0 FR PASS**（新增 FR-UI-GEN1..3），19 条 P1 FR 明确延后到 v1.1；
- 自动化测试：139/139 通过（单元/组件/契约 121 + E2E 18，含 E2E-13 生成式 UI、语言切换）；
- NFR：10/13 PASS；首屏 JS gzip ≤ 350 KiB（`tools/check_bundle.mjs`）；A11Y1（未跑 axe）/COMPAT1/PERF2 为书面例外；
- 18 个运行时能力缺口 `G-01..G-18` 已登记并适配。

交付细节、构建产物、部署与回滚见 [DELIVERY.md](DELIVERY.md)；验收报告在
`acceptance/reports/latest.html`（每次 `npm run acceptance` 重新生成）。

## 运行与验收

```sh
# 安装（首次）
npm ci

# 开发：Vite 代理 /v1 到本地运行时（默认 127.0.0.1:8080）
ACP_PROD_DEV_URL=http://127.0.0.1:19090 npm run dev

# 生产构建
npm run build

# 验收（不跑真实运行时冒烟）
npm run acceptance

# 验收 + 真实运行时浏览器冒烟
ACP_PROD_BASE_URL=http://127.0.0.1:19090 \
ACP_PROD_TOKEN=<token> \
ACP_PROD_AGENT_KEY=fake \
npm run acceptance
```

部署拓扑（强制同源）见 [deploy/nginx.conf](deploy/nginx.conf)；运行时无 CORS（G-13）。

## 已交付屏幕

八个路由：`/connect`（连接）、`/`（总览）、`/sessions`（会话列表）、
`/sessions/:id`（会话工作台 + 检查器）、`/inbox/approvals`（审批）、
`/inbox/escalations`（升级）、`/agents`（Agents 只读）、`/events`（事件检查器）、
`/settings`（设置），以及 `*` NotFound。P1 屏幕（Trigger/Webhook/订阅/
Sender/Channel/Config/审计/用量）未交付，导航中不出现，避免假入口。

## 它是什么 / 不是什么

| 是 | 不是 |
| --- | --- |
| ACP Prod 的**可选参考 Web 客户端** | 运行时的内置 UI |
| 只经 `/v1` REST + 实时事件工作的**普通 API 消费者** | ACP 直连客户端（不经运行时） |
| 面向值班、审批、运营的**操作台 + 会话工作区** | agent 引擎、工作流/DAG 编排器 |
| 静态 SPA，可独立部署、同源反代 | 需要改运行时才能启动的耦合前端 |

ACP Prod 的核心 headless 原则不变：本工程是 `app` 内嵌的默认 WebUI 参考实现，不是独立控制台，也不是绕过 `/v1` 的特权入口。

## 与 acp-ui 的关系

- 参考快照：`formulahendry/acp-ui`，`main` @ `cd9c3cb`（2026-12-04），v0.1.16，MIT。
- 借用：三栏应用壳、会话列表、会话工作区、权限对话框、工具调用卡、流量监视器、命令面板、响应式/重连交互、Vue 3 + Vite + Pinia 技术选型。
- 改造：ACP JSON-RPC 传输 → ACP Prod REST + SSE；客户端会话 → 服务端 Session 资源；agent 权限请求 → Approval 资源；模型/模式 → capability-gated 的 session config；本地 agent 配置 → 服务端 Agent 注册表。
- 不取：Tauri、stdio、本地文件 RPC、移动打包、把 API key 写进 `localStorage`、未消毒的 Markdown `v-html`。
- 许可证与逐项取舍见 [docs/01-reference-acp-ui.md](docs/01-reference-acp-ui.md)。

## 文档链

```
00 产品简报 → 01 acp-ui 参考分析 → 02 需求（FR/NFR） → 03 架构
   → 04 领域模型 → 05 接口契约 → 06 UX 设计 → 07 安全与运维
   → 08 验收与追踪 → 09 路线图 → 10 风险与决策
```

| 文档 | 内容 |
| --- | --- |
| [docs/00-product-brief.md](docs/00-product-brief.md) | 问题、用户、价值、定位、指标、边界 |
| [docs/01-reference-acp-ui.md](docs/01-reference-acp-ui.md) | acp-ui 架构与功能拆解：借用/改造/不取 |
| [docs/02-requirements.md](docs/02-requirements.md) | 58 条 FR + 13 条 NFR，含优先级、里程碑、可判定验收 |
| [docs/03-architecture.md](docs/03-architecture.md) | SPA 分层、模块、数据流、实时、契约适配、部署 |
| [docs/04-domain-model.md](docs/04-domain-model.md) | 客户端实体、状态机、事件投影、缓存与游标 |
| [docs/05-interface-contract.md](docs/05-interface-contract.md) | `/v1` 映射、SSE 协议、错误/幂等/分页、契约漂移 |
| [docs/06-ux-design.md](docs/06-ux-design.md) | 信息架构、16 个屏幕、关键流程、组件与设计令牌 |
| [docs/07-security-ops.md](docs/07-security-ops.md) | 威胁模型、Token、XSS/CSP、CORS、部署与运行手册 |
| [docs/08-acceptance.md](docs/08-acceptance.md) | 追踪矩阵、测试分层、E2E 场景、发布门与证据格式 |
| [docs/09-roadmap.md](docs/09-roadmap.md) | W0–W7 里程碑、工作分解、关键路径 |
| [docs/10-risks-decisions.md](docs/10-risks-decisions.md) | 12 条 ADR、风险登记、开放问题 |
| [contracts/ui-api-map.md](contracts/ui-api-map.md) | 屏幕/动作 → 端点 / scope / 事件 / 状态 |
| [contracts/event-actions.md](contracts/event-actions.md) | 事件类型 → reducer 动作 → UI 效果 |
| [contracts/capability-gaps.md](contracts/capability-gaps.md) | 运行时缺口、影响、决策、责任与门 |
| [design/wireframes.md](design/wireframes.md) | 核心屏幕 ASCII 线框与响应式规则 |

## 验证设计链

```sh
uv run --no-project webui/tools/check_design.py
```

检查项（全部 pass/fail，非零退出即失败）：

1. 每篇 concept 有合法 frontmatter 与 `type`；
2. 相对链接全部可解析；
3. FR / NFR / G / W / ADR / Q ID 无重复定义；
4. 02 的每条 FR/NFR 在 08 有验收行；
5. 06 的每个屏幕在 08 与 `ui-api-map` 出现；
6. `ui-api-map` 的每个端点能在根 `contracts/openapi.yaml` 或 `docs/04`/`12` 找到；
7. `event-actions` 的每个事件类型在根 `contracts/event-catalog.md` 有定义；
8. 所有 `G-*` 引用都有登记，且登记含决策/责任/门；
9. 每个 FR 都有 P0/P1 与 W1–W7 里程碑；
10. 文档中无未完成的占位标记（D11）；
11. 每篇 concept 都能从 README 或 index 找到（D12）。

## 关键设计决定（先读这三条）

1. **实时走 fetch-SSE，不走浏览器 WebSocket。** 运行时的 `/v1/ws` 只接受 `Authorization` 头，浏览器 WebSocket 无法设置；且无 ticket 端点。v1 用带 `Authorization` 的 `fetch` 流读取 `/v1/events` SSE，REST 承担全部写操作。WS 适配器保留为能力门控的可选项。见 [ADR-UI-03](docs/10-risks-decisions.md#adr-ui-03)。
2. **同源反代是 v1 的默认部署。** 运行时没有 CORS 处理；浏览器直连跨源 `/v1` 会被预检挡住。WebUI 静态资源与 `/v1` 必须同源（反代只转发，不代持 token）。见 [ADR-UI-04](docs/10-risks-decisions.md#adr-ui-04)。
3. **不伪造流式对话。** 当前运行时尚未发布 `turn.output.delta` / `turn.tool.*`，但 `turn.output` 已持久化，回合结束后可在刷新/重进时显示真实完整回复。缺口期 UI 不生成 token 级占位内容；只显示真实的生命周期和可读取的回合输出。见 [G-01](contracts/capability-gaps.md#g-01) / [G-02](contracts/capability-gaps.md#g-02)。

## 下一步

1. 评审本设计链，冻结 W0（尤其是 G-01/G-02 的运行时排期与降级口径）；
2. 按 [docs/09-roadmap.md](docs/09-roadmap.md) 的 W1 建立 Vite 工程、设计令牌、API 客户端、fake ACP Prod server；
3. 先打通「连接 → 会话列表 → 会话工作区 → 事件流」纵切，再扩审批/升级与资源管理。

---

本工程沿用仓库根 [OPCTEAM.md](../OPCTEAM.md) 的验证准则：完成是声明，检查才是证据；实现者不自评，独立检查器默认不通过。
