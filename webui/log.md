# WebUI 变更日志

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
