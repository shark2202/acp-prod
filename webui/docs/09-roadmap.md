---
type: Roadmap
title: "09 · WebUI 路线图"
description: "W0–W7 里程碑、工作分解、关键路径、发布策略与下一步"
tags: [roadmap, webui, plan]
status: draft
sources:
  - id: requirements
    resource: 02-requirements.md
    title: WebUI 需求
  - id: gaps
    resource: ../contracts/capability-gaps.md
    title: 运行时能力缺口
---

# 09 · WebUI 路线图

## 1. 里程碑总览

| 里程碑 | 目标 | 主要 FR | 退出判据 |
| --- | --- | --- | --- |
| W0 设计冻结 | 需求/设计/缺口/验收闭合 | 全部 | `check_design.py` PASS；GATE-01/02 决策冻结；评审通过 |
| W1 基础 | 可连接、可导航、可测试 | CONN1–6、SESS1、OBS4 | 连接→whoami→列表；fake server；设计令牌；CI |
| W2 会话与实时 | 会话生命周期 + 事件流 | SESS2–6、SESS8、RT1–4、RT6–7、OBS1 | 打开会话→快照→SSE→resync；断线恢复 |
| W3 回合与审批 | 发送/取消/投影 + 审批 | TURN1–9、APP1–4 | E2E-05/07/08；降级路径可验收 |
| W4 收件箱与 Agent | 升级 + agent 只读 | ESC1–4、AGT1 | E2E-09；总览角标一致 |
| W5 自动化与投递 | 资源管理 | SESS7、APP5、ESC5、AGT2–3、AUTO1–4、MSG1–3、RT5 | E2E-10/11；安全确认 |
| W6 配置与观测 | 配置/审计/用量 | CFG1–4、OBS2–3 | E2E-12；冲突/回滚 |
| W7 加固与发布 | 性能/安全/可访问性/发布 | NFR 全部 | v1.0/v1.1 发布门 |

> W1–W4 构成 **v1.0（P0）**；W5–W6 构成 **v1.1（P1）**；W7 对两者都门禁。

## 2. 关键路径

```text
W0 决策冻结（G-01/G-02/G-13）
  └─ W1 API 客户端 + 连接 + fake server
       └─ W2 SSE + 会话 + 快照
            └─ W3 回合投影 + 审批
                 ├─ W4 升级 + Agent
                 └─ W5 自动化/投递（可并行）
                      └─ W6 配置/观测
                           └─ W7 加固发布
```

**最长的外部依赖**：G-01（流式事件）与 G-02（transcript/输出持久化）。
若运行时未在 W3 前补齐：

- 按 [GATE-01/GATE-02](08-acceptance.md#8-运行时依赖门) 接受降级；
- TURN9 必须先行，确保 UI 不伪造内容；
- v1.0 可发布为「生命周期 + 审批/升级 + 资源管理」，但必须显式标注「流式对话降级」。

## 3. 工作分解

### W0 · 设计冻结

| 任务 | 产出 | 依赖 |
| --- | --- | --- |
| T-W0-1 设计评审 | 评审记录、修改项 | 本 bundle |
| T-W0-2 缺口决策 | G-01/G-02/G-13 的补齐/降级决定 | 运行时负责人 |
| T-W0-3 契约基线 | OpenAPI + docs/04 的 UI 子集清单 | 契约负责人 |
| T-W0-4 验收基线 | 08 矩阵、E2E 场景、证据格式 | 独立验收人 |

### W1 · 基础

| 任务 | 产出 | 验收 |
| --- | --- | --- |
| T-W1-1 Vite/Vue/TS 工程 | `package.json`、构建、lint、CI | `npm run build` |
| T-W1-2 设计令牌与 AppShell | 主题、布局、响应式 | 多视口截图 |
| T-W1-3 API 客户端 | fetch、problem、幂等、分页、abort | 单测/契约 |
| T-W1-4 Auth/Connection | W-00、whoami、状态机、存储策略 | E2E-01 |
| T-W1-5 能力登记 | registry + 探测 | 单测 |
| T-W1-6 Fake server | MSW 场景（正常/错误/SSE） | 契约测试 |
| T-W1-7 路由与导航 | 深链、守卫、命令面板骨架 | E2E-01 |

### W2 · 会话与实时

| 任务 | 产出 | 验收 |
| --- | --- | --- |
| T-W2-1 SSE 传输 | fetch 解析、游标、退避、visible/online | `sse.spec.ts` |
| T-W2-2 事件 reducer | 去重/排序/未知/投影 | `reducer.spec.ts` |
| T-W2-3 会话列表/详情 | W-02、W-03 头部 | E2E-02 |
| T-W2-4 生命周期动作 | suspend/resume/park/complete/delete | E2E-03 |
| T-W2-5 快照与 resync | 组合查询、重建 | E2E-04/06 |
| T-W2-6 总览 | 四卡 + attention | E2E-01 |
| T-W2-7 事件检查器 | W-12、HTTP 诊断、脱敏 | E2E-06 |

### W3 · 回合与审批

| 任务 | 产出 | 验收 |
| --- | --- | --- |
| T-W3-1 Composer | 多行/IME/快捷键/队列满 | `composer.spec.ts` |
| T-W3-2 回合投影 | timeline、工具、计划、usage | `reducer.spec.ts` |
| T-W3-3 发送/取消 | 乐观 queued、202、幂等、终态 | E2E-05 |
| T-W3-4 安全渲染 | Markdown 消毒、链接白名单 | XSS fixtures |
| T-W3-5 降级模式 | TURN9 文案/状态 | E2E-07 |
| T-W3-6 审批收件箱 | W-04、角标、决策 | E2E-08 |
| T-W3-7 审批过期/撤销 | 410/409、实时移除 | E2E-08 |

### W4 · 收件箱与 Agent

| 任务 | 产出 | 验收 |
| --- | --- | --- |
| T-W4-1 升级收件箱 | W-05、回复、实时 | E2E-09 |
| T-W4-2 升级失败/只读 | 错误、scope、resolve 能力 | E2E-09 |
| T-W4-3 Agent 只读 | W-06、capabilities、安全展示 | E2E-10 |
| T-W4-4 总览联动 | 角标、跳转、过滤 | E2E-01 |

### W5 · 自动化与投递

| 任务 | 产出 | 验收 |
| --- | --- | --- |
| T-W5-1 Triggers | W-07、CRUD、run/runs | E2E-10 |
| T-W5-2 Webhooks | W-08、secret 一次、replay | E2E-10 |
| T-W5-3 Subscriptions | W-11、test/replay/deliveries | E2E-11 |
| T-W5-4 Senders/Messages | W-10、verify/replay | E2E-11 |
| T-W5-5 Channels/Bindings | W-09、health/start/stop | E2E-11 |
| T-W5-6 Agent 管理 | 注册/更新/删除/探测 | E2E-10 |
| T-W5-7 会话 config | SESS7 能力门控 | `config-options.spec.ts` |
| T-W5-8 remember/resolve | APP5/ESC5 | 组件/契约 |

### W6 · 配置与观测

| 任务 | 产出 | 验收 |
| --- | --- | --- |
| T-W6-1 Config | W-13、validate/preview/apply/rollback | E2E-12 |
| T-W6-2 冲突 | 409、resolve 选项 | E2E-12 |
| T-W6-3 Audit | W-14、过滤/导出 | E2E-12 |
| T-W6-4 Usage | 分组/图表/表格 | E2E-12 |
| T-W6-5 MCP tokens | W-15、创建/撤销 | 组件/安全 |

### W7 · 加固与发布

| 任务 | 产出 | 验收 |
| --- | --- | --- |
| T-W7-1 性能 | 虚拟化、批处理、预算 | Lighthouse/ trace |
| T-W7-2 可访问性 | axe、键盘、对比度 | 0 serious/critical |
| T-W7-3 安全 | CSP/头、XSS、token、依赖 | 安全清单 |
| T-W7-4 真实运行时冒烟 | 关键 E2E 对真实 `/v1` | 报告 |
| T-W7-5 部署 | 反代配置、缓存、SSE | 部署检查表 |
| T-W7-6 发布 | 版本、变更日志、回滚 | v1.0/v1.1 门 |

## 4. 并行与依赖

可并行：

- W2 的 SSE/reducer 与 W1 的 API 客户端（同一接口契约）。
- W4 升级与 W5 自动化（不同资源）。
- W6 配置与审计（不同端点）。

不可并行/需协调：

- W3 回合投影依赖 W2 事件层。
- W5 资源管理依赖 W1 API/表单/确认组件。
- W7 性能依赖 W3 的列表/时间线实现。

## 5. 发布策略

| 版本 | 范围 | 发布形态 | 回滚 |
| --- | --- | --- | --- |
| v1.0 | P0（W1–W4） | 静态 bundle + 同源反代 | 保留上一版静态资源；无状态，回滚即换包 |
| v1.1 | P1（W5–W6） | 同上 | 同上 |
| 补丁 | 修复/安全 | 同上 | 同上 |

- 客户端无状态：回滚不涉及数据迁移。
- 与运行时解耦：能力探测决定功能；不要求同版本。
- 发布说明必须列出：缺口/降级、已知限制、所需 scope、部署要求。

## 6. Definition of Ready

- FR 有验收判据与测试层；
- 依赖端点在运行时可用或已登记 G-* 并有降级；
- UI 文案（zh/en）与错误映射确定；
- 设计令牌/组件可复用；
- 数据形状 fixture 已就绪。

## 7. 下一步（W0 行动项）

1. 评审并冻结本设计链（尤其三条基线决定）。
2. 运行时负责人对 G-01/G-02/G-13 给出补齐或降级决定与日期。
3. 契约负责人确认 UI 使用的端点子集与形状（G-09/G-10）。
4. 建立 W1 工程骨架与 fake server，先跑通 E2E-01。
5. 独立验收人按 08 建立报告模板与首个失败基线。
