---
type: Acceptance
title: "07 · Agent Groups 验收与追踪"
description: "37 FR / 9 NFR 追踪矩阵、E2E 场景、发布门与证据"
tags: [acceptance, agent-groups]
status: draft
sources:
  - id: requirements
    resource: 02-requirements.md
    title: Agent Groups 需求
  - id: architecture
    resource: 03-architecture.md
    title: Agent Groups 架构
---

# 07 · Agent Groups 验收与追踪

## 1. 原则

沿用仓库 [OPCTEAM.md](../../../OPCTEAM.md)：完成是声明，检查才是证据；实现者不自评；
独立验收人默认不通过；手工抓到的错误固化为检查。

## 2. 测试分层

| 层 | 代号 | 覆盖 |
| --- | --- | --- |
| 单元 | U | Group/Board/Cursor/Wait/Budget/Monitor 纯逻辑 |
| 组件 | C | MCP 工具参数/错误、REST handler、角色校验 |
| 契约 | K | REST/MCP/事件 schema、幂等、分页、错误码 |
| 集成 | I | 真实 server + fake agents + DB/重启 |
| E2E | E | 3 成员组、Verifier、Stall、Budget |
| 手工/安全 | M/S | 跨租户、提示注入、审批、审计 |

## 3. FR 追踪矩阵

| FR | 验收判据（摘要） | 层 | 证据 |
| --- | --- | --- | --- |
| FR-GRP1 | CRUD；跨环境 404；默认无组 | K/I | `group_crud_test`、E2E-GRP1 |
| FR-GRP2 | 成员 add/remove；同 ws/env；一 session 一组；上限 | K/I | `membership_test` |
| FR-GRP3 | 角色唯一/合法；变更审计 | U/K | `roles_test` |
| FR-GRP4 | 默认关闭；仅成员注入 group tools | I/E | `injection_test`、E2E-GRP1 |
| FR-GRP5 | 状态机；非法转换 409；pause/resume | U/K | `state_machine_test` |
| FR-GRP6 | spawn/assign/kill 权限/审批/预算 | K/E | E2E-GRP4 |
| FR-GRP7 | 完成显式；verifier 签收；幂等 | U/E | E2E-GRP3 |
| FR-BRD1 | seq 单调；sender/频道/mentions | U/I | `board_seq_test` |
| FR-BRD2 | 增量读；过滤；不丢不重 | U/K | `cursor_test` |
| FR-BRD3 | 幂等；大小/速率/@all；空消息 | C/K | `message_limits_test` |
| FR-BRD4 | 频道/角色 ACL；跨组拒绝 | K/S | `channel_acl_test` |
| FR-BRD5 | 游标持久化；保留/清理 | I | `restart_cursor_test` |
| FR-BRD6 | 事件/审计/用量；脱敏边界 | K/S | `board_audit_test` |
| FR-WAI1 | 长轮询；超时；返回 since 之后 | U/K | `wait_test` |
| FR-WAI2 | @ 唤醒；等待 0 token；不忙轮询 | U/E | E2E-GRP2 |
| FR-WAI3 | Monitor 兜底注入；去重 | I/E | `stall_wake_test` |
| FR-WAI4 | 关闭/移除/取消唤醒；无孤儿 | U/I | `wait_cancel_test` |
| FR-WAI5 | coordinator 等待/派活；@all 受控 | K/E | E2E-GRP3 |
| FR-MCPG1 | 仅成员注入；token 绑定；能力门控 | I | `injection_test` |
| FR-MCPG2 | M1 工具 schema/权限 | C/K | `mcp_tools_test` |
| FR-MCPG3 | coordinator spawn/assign/kill | K/E | E2E-GRP4 |
| FR-MCPG4 | verifier 只读/verify | C/E | E2E-GRP3 |
| FR-MCPG5 | 默认工具列表不变 | I | `compat_tools_test` |
| FR-MCPG6 | 错误 code/幂等/超时/限流 | C/K | `mcp_limits_test` |
| FR-SECG1 | ws/env/membership 双校验 | K/S | `tenant_isolation_test` |
| FR-SECG2 | 不可信内容；大小/速率；消毒 | U/S | `untrusted_content_test` |
| FR-SECG3 | spawn/kill 审批；不自批 | K/E | E2E-GRP4 |
| FR-SECG4 | read-only 策略/工具拒绝 | C/E | E2E-GRP3 |
| FR-SECG5 | 循环/风暴防护；pause/kill | U/E | `abuse_test` |
| FR-MON1 | 停滞检测/去重/退避/休眠 | U/I | `monitor_test` |
| FR-MON2 | narrator 只读投影 | U/K | `narrator_test` |
| FR-BDG1 | 预算软/硬限；usage 归因 | U/E | E2E-GRP5 |
| FR-OBS1 | 事件/指标/审计 | K/S | `observability_test` |
| FR-API1 | REST 端点/分页/幂等/错误 | K/I | `api_contract_test` |
| FR-WS1 | 工作区元数据；无 fs 执行；外部适配器 | K/M | `workspace_policy_test`（P2） |
| FR-COMPAT1 | 默认会话不变；无 MCP 不能入组 | I | `compat_test` |
| FR-FAIL1 | coordinator/成员/DB/重启失败恢复 | I/E | `failure_test` |

## 4. NFR 追踪

| NFR | 判据 | 方法 | 证据 |
| --- | --- | --- | --- |
| NFR-GRP-PERF1 | post p99<50ms；wait P95<1s；100 msg/s | 基准/负载 | `bench_board_test` |
| NFR-GRP-DUR1 | 重启不丢不重；seq 连续 | 集成 | `restart_test` |
| NFR-GRP-SEC1 | 跨租户/跨组拒绝；sender 不可伪造 | 安全测试 | `isolation_test` |
| NFR-GRP-COST1 | 等待 0 token；预算 pause/kill | E2E/usage | E2E-GRP2/5 |
| NFR-GRP-COMPAT1 | 非组会话行为一致 | diff/回归 | `compat_test` |
| NFR-GRP-OBS1 | 组指标/事件/审计可定位 | 集成 | `observability_test` |
| NFR-GRP-TEST1 | 纯逻辑单测 + 契约/E2E | CI | 测试报告 |
| NFR-GRP-MAINT1 | 模块单向；无引擎/无 fs | 代码审查/依赖检查 | `check_deps`、adr |
| NFR-GRP-SCALE1 | 16 成员/64KiB/32 频道 | 边界测试 | `limits_test` |

## 5. E2E 场景

| ID | 场景 | 通过判据 |
| --- | --- | --- |
| E2E-GRP1 | 默认独立 → 建组 → 加入 coordinator + 2 workers | 非成员无 group tools；成员有；跨租户 404 |
| E2E-GRP2 | Coordinator 派活；worker wait/read；@ 唤醒 | 消息有序；wait 0 token；P95 唤醒 <1s |
| E2E-GRP3 | Verifier 只读验收；完成 | 写被拒；verify 入板；完成需签收 |
| E2E-GRP4 | Coordinator spawn/kill；审批/预算 | 无审批拒绝；预算不足拒绝；审计 |
| E2E-GRP5 | 预算超限；停滞 Monitor 唤醒 | soft pause、hard kill；告警去重/休眠 |
| E2E-GRP6 | 重启/Coordinator 崩溃/看板故障 | 游标有效；stalled；人工接管；503 有界 |

## 6. 发布门

### M1

- [ ] P0 FR 全部通过；
- [ ] 默认会话工具/事件/审计 diff 为空；
- [ ] 3 成员组 E2E（E2E-GRP1/2）通过；
- [ ] 跨租户/跨组/非成员拒绝；
- [ ] 看板不丢不重、wait 超时/唤醒；
- [ ] 设计链检查 PASS。

### M2

- [ ] P1 FR 全部通过；
- [ ] Coordinator/Verifier/Monitor/Budget E2E（GRP3/4/5/6）通过；
- [ ] read-only 策略/工具拒绝；
- [ ] 失败恢复与人工接管；
- [ ] 无 P0 回归。

### M3

- [ ] P2 工作区适配器/模板/UI；
- [ ] 外部适配器契约测试；
- [ ] GA 文档/运维手册。

## 7. 证据格式

```text
features/agent-groups/acceptance/reports/latest.json
features/agent-groups/acceptance/reports/latest.html
```

字段：`commit`、`group_ids`、`cases[]`（id/result/evidence）、`summary{pass,fail,blocked,skip}`。
`blocked/skip` 不算通过；失败附最小复现；报告不含 secret/消息正文。

## 8. DoD

- 需求/契约/详设先更新，再改实现；
- 单测/契约/E2E 覆盖新增行为；
- 手工错误固化为回归；
- `go test ./...`、契约检查、设计链检查通过；
- 独立验收人默认不通过，证据齐全才通过。
