---
type: "Verification Status"
title: "验收与门禁现状"
description: "87 个黑盒用例的结果、发布门禁各步现状，以及当前已知的红项与验收盲区。"
tags:
  - verification
  - acceptance
  - release
sources:
  - {id: "report", resource: "repo:acceptance/reports/latest.json", title: "最近一次黑盒验收（87 例）"}
  - {id: "gate", resource: "repo:scripts/release_gate.sh", title: "10 步发布门禁"}
  - {id: "checklist", resource: "repo:docs/18-acceptance-checklist.md", title: "验收清单矩阵"}
generated: {by: "pi/deepseek-flash-1017", at: "2026-12-13T08:42:56Z"}
---

最近一次运行：87 个用例、87 PASS、0 FAIL，FR 覆盖 114/116（2 条书面豁免）。[^report]

可复跑的验证命令：`make a0`（构建/vet/格式/依赖/单测）、`make acceptance`（黑盒 87 例）、`make model-check`（本体与 dist 同步）、`make ontology-check`、`make closure-check`、`make diagrams`。[^gate]

当前红项与盲区：

- `make a0` 在 `internal/app` 失败：`TestReadSurfacesTurnsAgentsTriggerRuns` 断言 turn 读取面返回持久化的 plain-text output，实际省略；**没有 ACC 用例覆盖 turn 读取面**，所以黑盒 87/87 全过。
- 验收密度偏低：`cli` 3 条 FR 只对应 1 个用例，`webhook-matcher` 8 条 FR 对应 3 个用例。
- 契约门禁 `check_closure.py` C21 失败（验收清单 auto block 过期）。
- 清单文档自相矛盾：`docs/18-acceptance-checklist.md` 一处仍写 FR-S7 为 GAP，另一处已记 PASS。[^checklist]

门禁共 10 步；第 10 步只对「无书面豁免的 P0 缺口」判红，因此两条 WAIVED 不构成阻塞。
