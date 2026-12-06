---
type: Roadmap
title: "08 · Agent Groups 路线图"
description: "M0–M3 里程碑、工作分解、关键路径与发布门"
tags: [roadmap, agent-groups]
status: draft
sources:
  - id: requirements
    resource: 02-requirements.md
    title: Agent Groups 需求
---

# 08 · Agent Groups 路线图

## 1. 里程碑

| 里程碑 | 目标 | 主要 FR | 退出判据 |
| --- | --- | --- | --- |
| M0 设计冻结 | 需求/架构/契约/缺口闭合 | 全部 | 设计链检查 PASS；评审通过 |
| M1 核心组/看板/等待 | 默认独立 + 可选组 + 共享看板 | P0 | E2E-GRP1/2；默认会话 diff 为空 |
| M2 角色/监控/预算 | Coordinator/Verifier/Monitor/Budget | P1 | E2E-GRP3/4/5/6 |
| M3 工作区/GA | 外部工作树适配器/模板/UI | P2 | 适配器契约；GA 文档 |

## 2. 关键路径

```text
M0 设计冻结
  └─ M1 Group/Board/Store/API
       ├─ MCP 注入 + 成员校验
       ├─ wait/唤醒 + 默认关闭
       └─ 审计/事件/隔离
            └─ M2 Coordinator/Verifier
                 ├─ read-only 策略
                 ├─ Monitor/Narrator
                 └─ Budget
                      └─ M3 工作区适配器/UI
```

**最长外部依赖**：Agent 对 MCP/长工具调用的支持（G-GRP-01）、只读策略
（G-GRP-03）、工作树外部适配器（G-GRP-02）。

## 3. 工作分解

### M0

| 任务 | 产出 |
| --- | --- |
| T-G0-1 设计评审 | 本 bundle 冻结 |
| T-G0-2 契约增量评审 | API/MCP/事件/错误码 |
| T-G0-3 产品边界确认 | 组是治理原语，不做引擎/P2P |

### M1

| 任务 | 产出 | 验收 |
| --- | --- | --- |
| T-G1-1 Group/成员存储 | 表/迁移/CRUD | `group_crud_test` |
| T-G1-2 Board/seq/游标 | post/read/幂等/ACL | `cursor_test` |
| T-G1-3 WaitService | 长轮询/超时/取消 | `wait_test` |
| T-G1-4 MCP 注入 | `acp_group` 仅成员 | `injection_test` |
| T-G1-5 REST API | 16 端点/scope/错误 | `api_contract_test` |
| T-G1-6 事件/审计 | 组事件/审计/usage | `observability_test` |
| T-G1-7 默认兼容 | 非组会话不变 | `compat_test` |
| T-G1-8 隔离 | 跨租户/跨组/成员 | `isolation_test` |

### M2

| 任务 | 产出 | 验收 |
| --- | --- | --- |
| T-G2-1 Coordinator 工具 | spawn/assign/kill | E2E-GRP4 |
| T-G2-2 Verifier + read-only | 策略/工具拒绝/verify | E2E-GRP3 |
| T-G2-3 Monitor | 停滞/去重/退避/休眠/兜底 | `monitor_test` |
| T-G2-4 Narrator | view 投影 | `narrator_test` |
| T-G2-5 Budget | 软/硬限/pause/kill | E2E-GRP5 |
| T-G2-6 完成/签收 | group.completed | E2E-GRP3 |
| T-G2-7 失败恢复 | coordinator/成员/DB/重启 | E2E-GRP6 |

### M3

| 任务 | 产出 | 验收 |
| --- | --- | --- |
| T-G3-1 工作区适配器 | inherit/share/branch 外部契约 | `workspace_policy_test` |
| T-G3-2 组模板 | 按目录/模块拆分建议 | 模板测试 |
| T-G3-3 跨模型验收 | agent/model 选择 | 适配器测试 |
| T-G3-4 组 UI | WebUI 组视图 | 组件/E2E |
| T-G3-5 GA 文档 | 运维/安全/容量 | 评审 |

## 4. 并行与依赖

可并行：

- M1 存储/Board 与 MCP 注入；
- M2 Monitor/Narrator 与 Budget；
- M3 UI 与工作区适配器。

不可并行：

- wait 依赖 Board seq/通知；
- MCP 注入依赖 membership；
- Monitor 依赖 wait/Board 状态；
- Verifier 依赖 read-only 策略。

## 5. 发布策略

| 版本 | 范围 | 形态 |
| --- | --- | --- |
| M1 | P0 | 默认关闭；显式启用组 |
| M2 | P1 | Coordinator/Verifier/Monitor/Budget |
| M3 | P2 | 工作区/模板/UI |

- 组功能是增量资源；回滚只需关闭组/停止注入，不影响普通会话；
- 数据表迁移可回滚；
- 组默认关闭，发布风险可控。

## 6. Definition of Ready

- FR 有验收与测试层；
- MCP/agent 能力门控明确；
- read-only 策略方案确定；
- 工作区外部边界明确；
- 事件/审计/预算契约冻结。

## 7. 下一步

1. 评审并冻结 M0；
2. 确认 G-GRP-01/02/03 的决策与责任；
3. 进入 M1，先做 Group/Board/Wait + 默认关闭 + fake agents E2E。
