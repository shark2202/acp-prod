---
type: "Process Model"
title: "业务过程与状态机"
description: "17 个业务过程（含 2 个设计提案）与 16 个状态机，及其 FR 追溯数量。"
tags:
  - process
  - ontology
  - state-machine
sources:
  - {id: "procs", resource: "repo:modeling/ontology/process/processes.yaml", title: "过程本体 YAML"}
  - {id: "sm", resource: "repo:modeling/ontology/process/state-machines.yaml", title: "状态机 YAML"}
generated: {by: "pi/deepseek-flash-1017", at: "2026-12-13T08:42:56Z"}
---

过程本体把系统行为写成「过程 → 步骤 → 事件」，步骤图允许环（重试/退避分支是设计）。[^procs]

core：`P-SESSION`(9 步) · `P-TURN`(8) · `P-RESUME`(6)
mechanism：`P-TRIGGER`(7) · `P-WEBHOOK`(9) · `P-SENDER`(6) · `P-CHANNEL`(7) · `P-SENTINEL`(10) · `P-NUDGE-COMPLETE`(8) · `P-APPROVAL`(5) · `P-EVENTS`(5)
control：`P-CONFIG`(8) · `P-MCP`(8) · `P-PROMOTE`(4)
ops：`P-OPS`(5)
设计提案（无 FR、无验收用例）：`P-PLAYBOOK`(9) · `P-PLAYBOOK-DISPATCH`(6)

状态机 16 个，其中 `SM-MESSAGE`(12 态)、`SM-ESCALATION`(7)、`SM-SESSION`(7)、`SM-WEBHOOK-DELIVERY`(7) 状态最多；`SM-PLAYBOOK-RUN`、`SM-PLAYBOOK-ITEM` 属设计提案。[^sm]

需要人裁定的形态：`P-TURN` 无终态步骤（回合循环本就没有出口），`SM-CHANNEL`、`SM-CHANNEL-BINDING`、`SM-SUPERVISION-EPISODE` 无终态状态（控制型状态机）。
