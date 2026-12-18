# Agent Groups（组编排平面）· 需求与设计链

> **默认每个 ACP agent 会话独立；按需把若干会话编成一个组。**
> 运行时仍然不自研 agent 内核，只通过 **MCP 工具 + 运行时共享看板** 提供
> Coordinator、成员协作、独立验收、停滞监控与预算治理。

## 状态

**W0 设计基线（draft）。** 本目录是「Agent Groups」的需求与设计链，不含实现。
实现前必须先评审并冻结本设计，尤其是：

- 组默认关闭、按需注入 `acp_group` MCP server；
- 组内通信是**星型看板**，不是 agent↔agent P2P；
- Coordinator 是**已有 ACP 会话的角色**，不是新的 agent 引擎；
- 工作树隔离不在运行时（运行时仍禁用 `fs/*` / `terminal/*`）；
- Monitor/Narrator 是确定性服务端组件，不调用 LLM。

## 文档链

```
00 产品简报 → 01 Swarm 参考分析 → 01a 共享白板深挖 → 02 需求（FR/NFR） → 03 架构
   → 04 领域模型 → 05 接口契约（REST + MCP + 事件） → 06 安全治理
   → 07 验收追踪 → 08 路线图 → 09 风险与决策
```

| 文档 | 内容 |
| --- | --- |
| [docs/00-product-brief.md](docs/00-product-brief.md) | 问题、用户、价值、边界、成功指标 |
| [docs/01-reference-swarm.md](docs/01-reference-swarm.md) | Google Antigravity Swarm 拆解：借用/改造/拒绝 |
| [docs/01a-shared-board-deep-dive.md](docs/01a-shared-board-deep-dive.md) | 共享白板深挖：日志/游标/唤醒/投影/失效模式/ACP Prod 映射 |
| [docs/02-requirements.md](docs/02-requirements.md) | 37 条 FR + 9 条 NFR，优先级/里程碑/可判定验收 |
| [docs/03-architecture.md](docs/03-architecture.md) | MCP 注入、看板、等待/唤醒、Monitor、预算、失败恢复 |
| [docs/04-domain-model.md](docs/04-domain-model.md) | Group/Member/Message/Cursor/Budget 状态机与存储 |
| [docs/05-interface-contract.md](docs/05-interface-contract.md) | REST 端点、MCP 工具、事件、scope、幂等 |
| [docs/06-security-governance.md](docs/06-security-governance.md) | 信任边界、提示注入、隔离、审批、审计 |
| [docs/07-acceptance.md](docs/07-acceptance.md) | 追踪矩阵、E2E 场景、发布门、证据格式 |
| [docs/08-roadmap.md](docs/08-roadmap.md) | M0–M3 里程碑、工作分解、关键路径 |
| [docs/09-risks-decisions.md](docs/09-risks-decisions.md) | ADR、风险、开放问题 |
| [contracts/api-additions.md](contracts/api-additions.md) | 新增 REST 端点契约 |
| [contracts/mcp-tools.md](contracts/mcp-tools.md) | 新增 MCP 工具目录 |
| [contracts/event-additions.md](contracts/event-additions.md) | 新增事件类型 |
| [contracts/capability-gaps.md](contracts/capability-gaps.md) | 依赖缺口、决策、责任、关闭门 |
| [design/sequences.md](design/sequences.md) | 创建组、派活、等待唤醒、停滞、失败恢复时序 |

## 核心边界

| 是 | 不是 |
| --- | --- |
| 运行时提供的**组治理平面** | 新的 agent 内核/推理引擎 |
| 可选、默认关闭的组 | 所有会话默认参与 swarm |
| 共享看板 + @ 提及 + 游标 | agent↔agent 点对点消息 |
| 已有 ACP 会话承担 Coordinator 角色 | 运行时替 agent 做规划 |
| MCP 拉取 + Monitor 兜底 turn 注入 | 纯推送总线 |
| 工作区策略元数据 | 运行时执行 git worktree/fs/terminal |

## 验证设计链

```sh
uv run --no-project features/agent-groups/tools/check_design.py
```

检查：frontmatter、相对链接、FR/NFR 验收覆盖、端点/MCP/事件闭合、GAP 登记、
里程碑、导航、占位符。详见 [docs/07-acceptance.md](docs/07-acceptance.md)。

## 关键决定（先读）

1. **默认独立，按组启用。** 普通会话不注入 `acp_group`；只有组内成员获得 group tools。
2. **星型看板，不做 P2P。** agent 只与运行时看板交互；运行时负责顺序、游标、权限与审计。
3. **Coordinator 是角色。** 一个已有 ACP 会话被指派为 coordinator；它的模型/harness 自己做规划。
4. **等待是拉取，唤醒有兜底。** `group_wait` 长轮询；Monitor 在停滞时注入 turn。
5. **工作树不在运行时。** 组只存 `workspace_policy`/ownership 元数据；git worktree 由 agent 工具或外部 workspace 服务完成。

## 下一步

1. 评审并冻结本设计；
2. 确认 ACP Prod 的产品边界：组是“治理原语”还是“一等协作产品”；
3. 进入 M1：Group/Board/Wait/MCP 注入/默认关闭/隔离；
4. 用 fake agents 做三成员组 E2E（coordinator + 2 workers + verifier）。
