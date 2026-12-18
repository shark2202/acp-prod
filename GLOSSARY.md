# GLOSSARY

产品级术语的唯一解释。代码、BRD、PRD 与验收用例用词冲突时，以本文件为准；新增术语先改这里。

## 无人率（Unattended Ratio）

**定义**：`1 − 需要任何人工输入的回合数 / 总回合数`。

"人工输入"指人通过任何通道（API / TUI / WebUI / 通道回复）向该回合提供信息或决定，**包括审批**。
v1 回合指标。Fleet 按根目标衡量自主交付，见 [PRD §1.3](docs/11-prd.md)。v1 门槛 ≥ 80%。[^brief]

## 审批介入率（Approval Intervention Rate）

**定义**：`仅因审批而需要人工输入的回合数 / 总回合数`。

与无人率分开度量：无人率衡量"整条链不用人"，审批介入率衡量"审批是不是瓶颈"。首版门槛 ≤ 5%。[^brief]

## 治理面（Governance Plane）

**定义**：平台拥有的决策与观测面——会话/回合生命周期、审批、监督与升级、配额、审计。
不含执行：agent 引擎负责跑模型、调工具、读写文件。

## 治理可达性（Governance Reach）

**定义**：平台对一项能力**能否事前拦截**、**能否事后观察**的组合，而不是"是否支持"。

- 平台拥有的能力（ACP、MCP）：事前可拦 + 事后可观察；
- 委托给引擎的能力（skill、filesystem、bash）：**不可事前拦截**，只可从 ACP `session/update` 的 `tool_call` 事后观察并处置（cancel / close / 升级）。[^adr1]

## 委托能力（Delegated Capability）

**定义**：契约由 agent 引擎保障、平台不代持也不注入的能力：**skill / filesystem / bash**。
平台在 `initialize` 里声明空 `clientCapabilities`，并拒绝为 `fs/*`、`terminal/*` 注册 handler。[^adr1]

## 策略执行点（Policy Execution Point）

**定义**：平台能自证执行策略的位置，仅限：① MCP 工具调用 ② ACP 级动作（建会话、注入回合、开监督、回复升级）③ 出口（通道/发件/Webhook）。
**不含**解码 bash 命令做启发式拦截。[^adr2]

## workspace / environment

`workspace` 是租户边界（跨 workspace 一律 404）；`environment` 是运行模式边界（dev/test/uat/prod，硬隔离）。
禁止再用"租户"泛指二者。

## approval 与 escalation

- `approval`：**阻塞回合**的权限决定（超时默认 deny，回合结束撤销未决）。
- `escalation`：回合**已经停下**之后发给人的通知。
两者状态机不同（`SM-APPROVAL` / `SM-ESCALATION`），不可混用。

## 会话（AgentSession）与回合（Turn）

会话是常驻 agent 进程的持有单元（状态机 `SM-SESSION`）；回合是一次 prompt/response（`SM-TURN`）。
一个会话同一时刻只有一个活跃回合。

[^brief]: [docs/00-product-brief.md §7](docs/00-product-brief.md)
[^adr1]: [ADR-0001 委托能力](docs/adr/0001-delegated-capabilities.md)
[^adr2]: [ADR-0002 策略执行点](docs/adr/0002-policy-execution-points.md)
