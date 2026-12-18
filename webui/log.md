# WebUI 变更日志

## 2026-12-13（React 19 + OpenUI 重构）

* 用 React 19 + Vite + React Router + Zustand 完全替换 Vue 3 + Pinia 控制台；
  删除 Vue 源码/依赖（`vue`、`pinia`、`vue-router`、`marked`、`dompurify`）。
* 目录改为 `src/app`（views/features/shell）、`src/core`、`src/i18n`、`src/openui`、
  `src/state`、`src/styles`；OpenUI 聊天包按路由懒加载。
* 接入 `@openuidev/react-lang@1.3.0` / `@openuidev/react-ui@0.20.3` /
  `@openuidev/react-headless@0.20.3`：`Renderer` 渲染生成式 UI，非法输出回退 Markdown。
* 新增 zh-CN + en-US 双语（`t(key)`、locale 持久化、时间本地化）。
* 新增生成式动作白名单（zod + scope）、prompt 注入/剥离、原生动作条、会话检查器。
* 新增 FR-UI-GEN1..3、ADR-UI-16..20、E2E-13 与 `tools/check_bundle.mjs` 首屏预算门禁。
* 139/139 测试通过（单元/组件/契约 121 + E2E 18）；设计链 12/12；首屏 JS gzip 约 120 KiB。

## 2026-12-05（v1.0 实现、验收与交付）

* 实现 Vue 3 + TS SPA：连接/总览/会话/回合/审批/升级/Agents/事件/设置；
  fetch-SSE + 事件 reducer + 幂等写 + 双形状事件归一。
* 75 个 Vitest（单元/组件/契约）+ 16 个 Playwright E2E 通过；
  真实 Go 运行时 + fake-agent 浏览器冒烟通过（同源反代）。
* P0 FR 39/39 PASS；P1 19 条延后 v1.1；NFR 9/13 PASS，4 项书面例外。
* 新增 `DELIVERY.md`、`deploy/nginx.conf`、`NOTICE`、验收运行器与真实运行时冒烟工具。
* 新增运行时缺口 G-16（大写事件信封）、G-17（events 无 JSON 历史）、
  G-18（创建忽略 name），并完成客户端适配。

## 2026-12-04（W0 · 需求与设计链落盘）

* 建立独立 WebUI bundle：产品简报、acp-ui 参考分析、58 条 FR、13 条 NFR、架构、
  领域模型、接口契约、UX、安全、验收、路线图、风险与决策。
* 固定三条基线决定：fetch-SSE 实时、同源反代部署、不伪造流式输出。
* 登记 18 个运行时能力缺口 `G-01..G-18`，把聊天流式、transcript、浏览器 WS 鉴权、
  CORS、快照完整性等依赖显式化。
* 建立屏幕 ↔ API ↔ 事件 ↔ 验收追踪，并提供可复跑检查
  `uv run --no-project webui/tools/check_design.py`。
* 未开始实现；下一步为设计评审与 W1 工程骨架。
