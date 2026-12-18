# Agent Groups 变更日志

## 2026-12-07（W0 · 共享白板深挖）

* 新增 `docs/01a-shared-board-deep-dive.md`：基于 Datawhale 文章、Google 官方
  Swarm 文档/博客、Chasen 公开拆解与 OpenSwarm 交叉资料，拆解共享白板的
  append-only 日志、`seq`/游标、`@` 门铃、零 token 等待、丢失唤醒防护、
  频道事件溯源、确定性投影与 Monitor/Verifier 边界。
* 明确 ACP Prod 的移植边界：运行时看板 + MCP 工具 + 现有 turn 队列；
  SQLite 作为事实来源；默认关闭；不照搬原生 harness、LLM Narrator、
  文件即事实、无界等待与工作树管理。
* 新增 H1–H10 判别性验证计划（并发顺序、幂等、丢失唤醒、零 token、
  频道重放、重启/清理、压力、安全、投影）；未新增 FR，未修改契约，
  未进入实现。
* 补充「Board 唤醒 vs Sentinel」边界：前者是消息驱动的协作事件路由，
  后者是会话级监督/升级；Swarm Monitor 才更接近 Sentinel。明确
  Board 定向唤醒 > GroupMonitor 停滞兜底 > Sentinel 策略升级的优先级，
  避免同一等待被重复唤醒。
* 补充 Board 作用域与 `@xxx`：Board 属于 Group（同 workspace+environment），
  不是 workspace 内自动共享；当前契约 `mentions` 指向 session id / `all`，
  `@parser` 这类别名需另行补 `handle`，`@#channel` 仍未冻结。
* 补充当前 acp_prod 多 Agent 协作形态盘点：当前只有外部编排、共享 workdir、
  trigger/webhook、外部 Channel、Sentinel 等中心化/外部集成；没有 group mail，
  也没有 board；Group + Board 仍只是设计。
* 新增 ADR-GRP-11：ACP subagent 是 agent-owned black box，不是 Group member；
  v1 不注册 `subagent_update`/`session_message` 子会话，agent 内部 subagent 可复用
  但运行时不可见/不可控；跨 agent 并行协作仍走独立 AgentSession + Group/Board。

## 2026-12-05（W0 · 需求与设计链落盘）

* 建立「默认独立、按组编排」的设计基线：Group/Board/Member/Cursor/Budget。
* 明确边界：MCP 注入 `acp_group` 工具；Coordinator 是已有会话角色；
  星型看板而非 P2P；工作树隔离不在运行时；Monitor/Narrator 确定性实现。
* 新增 37 条 FR、9 条 NFR；REST/MCP/事件契约增量；14 个能力缺口；
  M0–M3 路线图与 10 条 ADR。
* 提供可复跑设计链检查 `tools/check_design.py`。
* 未开始实现。
