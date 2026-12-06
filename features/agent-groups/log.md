# Agent Groups 变更日志

## 2026-12-05（W0 · 需求与设计链落盘）

* 建立「默认独立、按组编排」的设计基线：Group/Board/Member/Cursor/Budget。
* 明确边界：MCP 注入 `acp_group` 工具；Coordinator 是已有会话角色；
  星型看板而非 P2P；工作树隔离不在运行时；Monitor/Narrator 确定性实现。
* 新增 37 条 FR、9 条 NFR；REST/MCP/事件契约增量；14 个能力缺口；
  M0–M3 路线图与 10 条 ADR。
* 提供可复跑设计链检查 `tools/check_design.py`。
* 未开始实现。
