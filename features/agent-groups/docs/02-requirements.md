---
type: Requirements
title: "02 · Agent Groups 需求（FR/NFR）"
description: "37 条 FR + 9 条 NFR：默认独立、按组启用的协作与治理"
tags: [requirements, agent-groups, fr, nfr]
status: draft
sources:
  - id: product-brief
    resource: 00-product-brief.md
    title: Agent Groups 产品简报
  - id: swarm-reference
    resource: 01-reference-swarm.md
    title: Swarm 参考分析
---

# 02 · Agent Groups 需求（FR/NFR）

## 0. 约定

| 约定 | 说明 |
| --- | --- |
| FR ID | `FR-GRP/BRD/WAI/MCPG/SECG/MON/BDG/OBS/API/WS/COMPAT/FAIL` + 序号 |
| 优先级 | `P0` = M1 核心；`P1` = M2；`P2` = M3 |
| 里程碑 | `M1` 核心、`M2` 角色/监控/预算、`M3` 工作区/GA |
| 验收 | 每条 pass/fail；证据映射见 [07-acceptance.md](07-acceptance.md) |
| 依赖缺口 | `G-GRP-*` 见 [capability-gaps.md](../contracts/capability-gaps.md) |
| 默认行为 | 未编组的会话不注入 `acp_group`、不产生组事件、不改变现有回合/审计 |

**不变量**：

1. 运行时不自研 agent 推理/规划/执行内核；
2. 组消息只经运行时看板，不提供 agent↔agent P2P；
3. 组默认关闭；成员必须显式加入；
4. 跨 workspace/environment/组访问返回 404/403，不泄漏存在性；
5. 组内消息是不可信数据；不因消息内容执行工具/提升权限；
6. 组的 `completed` 必须显式声明，不由看板安静推断。

## 1. 范围

### 1.1 M1（P0）

Group/Member CRUD、角色、共享看板 `post/read`、`wait`、`acp_group` 注入、
默认关闭、隔离/审计、REST API、组事件、失败边界。

### 1.2 M2（P1）

Coordinator 的 spawn/assign/kill、Verifier + 只读策略、Monitor 停滞检测与兜底唤醒、
Narrator 投影、组级预算、暂停/恢复/完成、Coordinator 失败处理。

### 1.3 M3（P2）

工作区策略适配器（外部）、组模板、跨模型验收、ACP subagent 互操作、组 UI。

### 1.4 非目标

agent 内核、P2P、运行时 fs/terminal/worktree、LLM Monitor/Narrator、默认 swarm、
替代 ACP subagent。

## 2. 角色

| 角色 | 能力 |
| --- | --- |
| Coordinator | 读全板、派活、spawn/assign/kill（P1）、声明组完成 |
| Worker | 读板、发消息、提交结果；不能管理成员 |
| Verifier | 只读代码/看板；提交验收结论；不能写业务代码 |
| Observer | 只读看板/组状态（人/UI） |
| Operator | 通过 API/CLI 创建组、暂停/恢复/终止、处理失败 |
| Auditor | 读组事件/审计/用量 |

角色是组内权限，不是新 token 类型；MCP 调用仍由会话 token 识别。

## 3. 用例

| 用例 | 主路径 | 成功判据 |
| --- | --- | --- |
| UC-GRP-1 建组 | Operator 创建组 → 加入 2 个 worker + 1 个 coordinator → 写 Brief | 组成员可见；非成员看不到 group tools |
| UC-GRP-2 派活 | Coordinator post_message(@worker, brief) → worker read/wait → 提交结果 | 消息有序；worker 被唤醒；结果可见 |
| UC-GRP-3 等待 | Worker `group_wait(since, timeout)` → 被 @ 时返回 | 等待不烧 token；超时返回空 |
| UC-GRP-4 独立验收 | Verifier 只读 diff → 重跑测试 → `group_verify` | Verifier 无写权限；结论入板/审计 |
| UC-GRP-5 停滞 | Monitor 发现全员 waiting → 唤醒 actor | 10 分钟内不重复告警；3 次后休眠 |
| UC-GRP-6 预算 | 组 token/成本/turn 超限 | 自动 pause/kill；事件/审计 |
| UC-GRP-7 失败接管 | Coordinator 崩溃 → 组 stalled → Operator 重派/终止 | 状态可解释；无幽灵组 |
| UC-GRP-8 默认隔离 | 普通会话不建组、不注入 group tools | 行为与改造前一致 |

## 4. 功能需求

### 4.1 Group 生命周期（GRP）

| ID | 需求 | 优先级 | 里程碑 | 验收 |
| --- | --- | --- | --- | --- |
| FR-GRP1 | Group CRUD；组属于 workspace+environment；`key` 唯一；默认不创建 | P0 | M1 | 创建/读取/更新/删除；跨环境 404；默认无组 |
| FR-GRP2 | 成员 add/remove；会话必须存在且同 ws/env；v1 一个会话最多属于一个组；成员数有上限 | P0 | M1 | 非法/跨租户/重复成员 422/404/409；上限生效 |
| FR-GRP3 | 角色 coordinator/worker/verifier/observer；coordinator 唯一；角色变更审计 | P0 | M1 | 仅一个 coordinator；非法角色 422；变更事件可见 |
| FR-GRP4 | 组默认关闭；只有成员会话注入 `acp_group`；非成员看不到 group tools | P0 | M1 | 非组成员 tools/list 无 group 工具；成员有 |
| FR-GRP5 | 组状态 draft/active/paused/completed/failed；合法转换 | P1 | M2 | 非法转换 409；pause/resume 生效 |
| FR-GRP6 | Coordinator 可 spawn/assign/kill 成员（需 scope/审批/预算） | P1 | M2 | 无权限 403；审批门；预算不足拒绝；kill 清理状态 |
| FR-GRP7 | 组完成显式：Coordinator 声明 +（如有）Verifier 签收；不推断 | P1 | M2 | 缺签收 409；重复完成幂等；事件 `group.completed` |

### 4.2 共享看板（BRD）

| ID | 需求 | 优先级 | 里程碑 | 验收 |
| --- | --- | --- | --- | --- |
| FR-BRD1 | 看板追加写；组内 `seq` 单调；消息含 sender/channel/body/mentions/timestamp | P0 | M1 | 并发 post 的 seq 唯一递增；sender 不可伪造 |
| FR-BRD2 | 增量读：`since_seq` + channel/mentions 过滤 + limit；不丢不重 | P0 | M1 | 游标续读完整；重复 id 去重；越界返回空 |
| FR-BRD3 | post 幂等；消息大小/速率上限；`@all` 限流；空消息拒绝 | P0 | M1 | 同 idempotency_key 不重复；超限 413/429；`@all` 受控 |
| FR-BRD4 | 频道 main + 自定义；成员/角色可读范围；跨组拒绝 | P0 | M1 | 非成员 403/404；跨组消息不可见 |
| FR-BRD5 | 游标持久化；重启后继续；保留期/清理不破坏未读 | P1 | M2 | 重启游标有效；清理有事件；未读不丢 |
| FR-BRD6 | 看板动作产生事件/审计/用量；消息内容脱敏边界 | P1 | M2 | 事件可见；审计含 group/member/message；敏感内容提示 |

### 4.3 等待与唤醒（WAI）

| ID | 需求 | 优先级 | 里程碑 | 验收 |
| --- | --- | --- | --- | --- |
| FR-WAI1 | `group_wait(since_seq, timeout, filters)` 有界长轮询；返回新消息或超时 | P0 | M1 | 超时 < 回合超时；返回 since 之后的消息；空结果明确 |
| FR-WAI2 | 被 `@`/`@all` 唤醒；等待期间不产生模型 token；不忙轮询 | P0 | M1 | 等待期间无 token 增长；@ 后 P95 < 1s 唤醒 |
| FR-WAI3 | Monitor 兜底：wait 不可用/超时时注入 turn 唤醒；去重 | P0 | M1 | 注入一次；重复不重复注入；事件可见 |
| FR-WAI4 | 组关闭/成员移除/取消时唤醒 waiters；无孤儿等待 | P1 | M2 | 等待立即返回终态；无泄漏 goroutine/连接 |
| FR-WAI5 | Coordinator 的等待/派活语义与 worker 区分；不能被 @all 风暴淹没 | P1 | M2 | Coordinator 只收直接 @/关键事件；@all 受控 |

### 4.4 MCP 注入与工具（MCPG）

| ID | 需求 | 优先级 | 里程碑 | 验收 |
| --- | --- | --- | --- | --- |
| FR-MCPG1 | 仅组内成员注入 `acp_group` MCP server；token 绑定会话；能力门控 | P0 | M1 | 非成员无注入；无 MCP 能力 agent 不能入组；token 不可跨会话 |
| FR-MCPG2 | M1 工具：status/brief/post/read/wait；schema 与权限 | P0 | M1 | tools/list 正确；参数校验；越权拒绝 |
| FR-MCPG3 | Coordinator 工具：spawn/assign/kill；operator 审批/scope | P1 | M2 | 非 coordinator 403；审批门；预算检查 |
| FR-MCPG4 | Verifier 工具：verify；只读角色 | P1 | M2 | 写/执行被拒；verify 记录入板/审计 |
| FR-MCPG5 | 现有 `acp_prod` 工具不变；默认会话工具列表不变 | P0 | M1 | 改造前后 diff 为空（非组会话） |
| FR-MCPG6 | 工具错误稳定 code；幂等；超时/限流 | P1 | M2 | 同键不重复；错误 code 稳定；超时返回 |

### 4.5 安全与隔离（SECG）

| ID | 需求 | 优先级 | 里程碑 | 验收 |
| --- | --- | --- | --- | --- |
| FR-SECG1 | 组/消息/成员按 ws+env+membership 双重校验；跨租户/跨组 404/403 | P0 | M1 | 跨租户 404；非成员 403/404；不泄漏存在性 |
| FR-SECG2 | 看板内容按不可信数据；大小/速率/保留限制；UI 渲染消毒 | P0 | M1 | 超大/脚本/HTML 不执行；限制生效 |
| FR-SECG3 | spawn/kill/高风险动作需 operator/审批；agent 不能自批 | P1 | M2 | 自批 403；审批过期拒绝；审计 |
| FR-SECG4 | Verifier 只读：新增 `read-only` 策略或工具级拒绝 | P1 | M2 | 写/执行工具 403；读/测试允许 |
| FR-SECG5 | 提示注入/循环防护：最大轮次/消息速率/@all/预算/无自触发环 | P1 | M2 | 循环/风暴被 pause/kill；事件可见 |

### 4.6 监控、预算、观测（MON/BDG/OBS）

| ID | 需求 | 优先级 | 里程碑 | 验收 |
| --- | --- | --- | --- | --- |
| FR-MON1 | 确定性停滞检测：全员 waiting/无新消息/未送达 @/互相等待；去重/退避/休眠 | P1 | M2 | 3 分钟巡检；10 分钟去重；3 次/15 分钟休眠 |
| FR-MON2 | Narrator 只读投影：组/成员/阶段/待决问题；不写看板、不调 LLM | P1 | M2 | view 可读；无写事件；无模型调用 |
| FR-BDG1 | 组级预算：成员数/turn/token/cost/消息/墙钟；超限 pause/kill；usage 归因 | P1 | M2 | 软限 pause；硬限 kill；事件/审计；用量准确 |
| FR-OBS1 | 组事件、指标、审计：创建/成员/消息/等待/唤醒/停滞/预算/完成 | P0 | M1 | 事件类型齐全；审计含 actor/surface；指标可见 |

### 4.7 API / 工作区 / 兼容 / 失败（API/WS/COMPAT/FAIL）

| ID | 需求 | 优先级 | 里程碑 | 验收 |
| --- | --- | --- | --- | --- |
| FR-API1 | REST：group CRUD、members、messages、wait、pause/resume/complete、view；分页/幂等/错误码 | P0 | M1 | 端点契约测试；cursor；幂等；403/404/409 |
| FR-WS1 | 工作区策略元数据（inherit/share/branch）与 ownership；外部适配器；运行时不执行 git/fs/terminal | P2 | M3 | 元数据可见；运行时无 fs 调用；外部适配器可插拔 |
| FR-COMPAT1 | 默认会话行为不变；无 MCP 能力 agent 不能入组；能力不足明确失败 | P0 | M1 | 兼容性回归；入组 422；默认审计/事件不变 |
| FR-FAIL1 | 失败恢复：Coordinator 死亡/成员崩溃/看板重启/DB 故障；可解释、可人工接管 | P1 | M2 | 状态可见；不自动选 coordinator；重启游标有效；503 有界 |

## 5. 非功能需求（NFR）

| ID | 需求 | 判据 |
| --- | --- | --- |
| NFR-GRP-PERF1 | 看板/等待延迟 | 本地 post p99 < 50ms；wait 唤醒 P95 < 1s；100 msg/s/组 |
| NFR-GRP-DUR1 | 持久性 | 重启后 group/member/message/cursor 不丢不重；seq 连续 |
| NFR-GRP-SEC1 | 隔离与不可抵赖 | 跨租户/跨组 404/403；sender 不可伪造；审计完整 |
| NFR-GRP-COST1 | 成本 | 等待期间 0 模型 token；预算超限 pause/kill；用量可归因 |
| NFR-GRP-COMPAT1 | 兼容 | 非组会话工具/事件/审计/回合与改造前一致 |
| NFR-GRP-OBS1 | 可观测 | 组指标/事件/审计/错误 code 可定位 |
| NFR-GRP-TEST1 | 可测试 | 存储/游标/等待/监控纯逻辑单测；契约/E2E 可复跑 |
| NFR-GRP-MAINT1 | 边界 | 模块单向依赖；无 agent 引擎；无 fs/terminal 执行 |
| NFR-GRP-SCALE1 | 上限 | 默认 ≤16 成员/组；消息 ≤64KiB；频道 ≤32；保留期可配 |

## 6. 依赖与发布

### 6.1 关键依赖

| 依赖 | 影响 FR | 处理 |
| --- | --- | --- |
| ACP agent 支持 MCP + 长工具调用 | MCPG1、WAI1 | 能力门控；Monitor 兜底；不支持者不能入组 |
| 现有 MCP token 可识别会话 | MCPG1、SECG1 | 复用 `mcp:self`；组归属查成员表 |
| 现有 DB/迁移 | BRD5、DUR1 | 新增表；迁移可回滚 |
| 现有权限策略无 read-only | SECG4 | 新增策略或工具级拒绝（G-GRP-03） |
| 运行时无 fs/terminal | WS1 | 工作树外部化（G-GRP-02） |
| 现有配额 | BDG1 | 扩展组级预算（G-GRP-09） |
| 现有事件/审计 | OBS1 | 新增事件；审计 surface=mcp/api |

### 6.2 发布范围

- **M1**：P0 全部通过；默认关闭/隔离/E2E 3 成员组通过。
- **M2**：P1 全部通过；Coordinator/Verifier/Monitor/Budget 通过。
- **M3**：P2 工作区适配器/模板/UI；不阻塞 M1/M2。

## 7. 验收摘要

- 默认会话行为 diff 为空；
- 3 成员组（coordinator + 2 workers + verifier）E2E；
- 等待 0 token、超时/唤醒/兜底；
- 看板不丢不重、重启游标；
- 跨租户/跨组/非成员拒绝；
- Coordinator/Verifier/Monitor/Budget 门；
- 失败恢复与人工接管。

完整矩阵见 [07-acceptance.md](07-acceptance.md)。
