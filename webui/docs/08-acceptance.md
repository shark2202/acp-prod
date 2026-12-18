---
type: Acceptance
title: "08 · WebUI 验收与追踪"
description: "FR/NFR 追踪矩阵、屏幕覆盖、E2E 场景、运行时门、发布门与证据格式"
tags: [acceptance, verification, webui]
status: draft
sources:
  - id: opcteam
    resource: ../../OPCTEAM.md
    title: OPCTEAM 验证准则
  - id: acp-prod-acceptance
    resource: ../../docs/18-acceptance-checklist.md
    title: ACP Prod 验收清单
  - id: capability-gaps
    resource: ../contracts/capability-gaps.md
    title: WebUI 运行时能力缺口
---

# 08 · WebUI 验收与追踪

## 1. 验证原则

沿用 [OPCTEAM.md](../../OPCTEAM.md)：

1. **完成是声明，检查才是证据。** 每条「通过」必须附可复跑命令/报告/trace。
2. **开工前写下判据。** 判据在 [02-requirements.md](02-requirements.md)，不在实现后补。
3. **实现者不自评。** 独立验收人默认「不通过」，逐条对照证据后才可改判。
4. **检查产出，不检查意图。** 跑起来、点一点、看网络/存储/DOM/报告。
5. **手工抓到的错误固化为检查。** 修复同时补回归用例或脚本。

## 2. 测试分层

| 层 | 代号 | 工具 | 负责 |
| --- | --- | --- | --- |
| 设计链检查 | D | `tools/check_design.py` | 文档一致性/闭合 |
| 单元 | U | Vitest | reducer、去重、游标、错误映射、脱敏、时间 |
| 组件 | C | Vitest + Testing Library + jest-dom + axe | 表单、状态、键盘、空/错/加载 |
| 契约 | K | MSW + fixtures（OpenAPI/实测形状） | 端点/错误/分页/幂等/SSE |
| 端到端 | E | Playwright + fake server + 真实运行时冒烟 | 关键用户路径 |
| 手工/探索 | M | 清单 | 视觉、可访问性、复杂交互 |
| 性能 | P | Lighthouse CI / Playwright trace | 预算、长任务、内存 |
| 安全 | S | 扫描 + fixtures + 响应头检查 | XSS/CSP/token/依赖 |

**Fake server** 必须覆盖：正常 CRUD、401/403/404/409/410/412/429/5xx、SSE 正常/gap/resync/断流、
审批过期、升级回复失败、配置冲突。契约测试不得只测 happy path。

## 3. 功能需求追踪矩阵

| FR | 验收判据（摘要） | 层 | 证据 |
| --- | --- | --- | --- |
| FR-UI-CONN1 | 有效凭据进入；无效 401 不进入 | C/E | `connect.spec.ts`、E2E-01 |
| FR-UI-CONN2 | token 不入 URL/日志/localStorage；登出清除 | U/S | 存储扫描、`token.spec.ts` |
| FR-UI-CONN3 | 五态可观测；401/403/网络分别处理 | U/C | `connection.spec.ts` |
| FR-UI-CONN4 | 身份四项可见；无隐式环境切换 | C/E | E2E-01、截图 |
| FR-UI-CONN5 | 不支持能力显示原因；不崩溃/不假成功 | U/C | `capabilities.spec.ts` |
| FR-UI-CONN6 | 同源与 CORS 模式可启动；失败有诊断 | E/M | 部署检查表 |
| FR-UI-SESS1 | 分页/过滤/三态完整 | C/E | E2E-02 |
| FR-UI-SESS2 | 201/202 进详情；重复提交不建第二个 | K/E | E2E-02、幂等 fixture |
| FR-UI-SESS3 | 字段可见；未知字段不崩 | C/K | `session-detail.spec.ts` |
| FR-UI-SESS4 | suspend/resume/delete 确认与 409/404 | C/E | E2E-03 |
| FR-UI-SESS5 | park/complete 语义分离；complete 不关闭 | C/E | E2E-03、文案快照 |
| FR-UI-SESS6 | snapshot-first + 订阅 + resync 重建 | K/E | E2E-04 |
| FR-UI-SESS7 | 无 catalog 隐藏；422 不破坏会话 | C/K | `config-options.spec.ts` |
| FR-UI-SESS8 | 深链刷新恢复；无效 id 空态 | C/E | E2E-02 |
| FR-UI-TURN1 | queued 即时；202 合并；同键不重复 | K/E | E2E-05、幂等 fixture |
| FR-UI-TURN2 | 事件归并；终态与资源一致 | U/E | `reducer.spec.ts`、E2E-05 |
| FR-UI-TURN3 | 取消终态；不丢队列其余项 | K/E | E2E-05 |
| FR-UI-TURN4 | 429 队列满；草稿保留；不自动重发 | C/K | `queue-full.spec.ts` |
| FR-UI-TURN5 | 重连去重/排序；缺口横幅 | U/E | E2E-06 |
| FR-UI-TURN6 | stop_reason/usage/error/source 可见 | C/E | E2E-05 |
| FR-UI-TURN7 | IME/Enter/Shift+Enter/粘贴/上限 | C/M | `composer.spec.ts` |
| FR-UI-TURN8 | XSS fixture 不执行；链接白名单 | U/S | `markdown.spec.ts`、扫描 |
| FR-UI-TURN9 | 无 delta 时明确降级；不生成假文本 | C/M | E2E-07、文案快照 |
| FR-UI-RT1 | SSE 解析/游标/错误区分 | U/K | `sse.spec.ts` |
| FR-UI-RT2 | 单连接多视图；缓冲有界；暂停保留游标 | U/C | `realtime-buffer.spec.ts` |
| FR-UI-RT3 | resync 重建；不静默继续 | K/E | E2E-06 |
| FR-UI-RT4 | 退避/抖动/online/visibility/401 | U/E | E2E-06 |
| FR-UI-RT5 | WS 关闭时隐藏；开启时同 reducer | C/K | `ws-adapter.spec.ts`（P1） |
| FR-UI-RT6 | 原始事件可读；脱敏；复制准确 | C/S | `event-inspector.spec.ts` |
| FR-UI-RT7 | stale 阈值；不把 stale 当实时 | U/C | `stream-health.spec.ts` |
| FR-UI-APP1 | 角标与 pending 一致；5s 内更新 | K/E | E2E-08 |
| FR-UI-APP2 | 工具/请求/风险/倒计时/上下文 | C/E | E2E-08 |
| FR-UI-APP3 | 决策幂等；无乐观；410/409 终态 | K/E | E2E-08 |
| FR-UI-APP4 | 过期/撤销实时移除；详情同步 | C/E | E2E-08 |
| FR-UI-APP5 | remember 仅支持时出现；范围可见 | C/K | `remember.spec.ts`（P1） |
| FR-UI-ESC1 | 角标与 open 一致；实时更新 | K/E | E2E-09 |
| FR-UI-ESC2 | kind/status/reason/question/通知/年龄 | C/E | E2E-09 |
| FR-UI-ESC3 | 回复幂等；唤醒可见；失败可重试 | K/E | E2E-09 |
| FR-UI-ESC4 | 生命周期实时；无幽灵条目 | C/E | E2E-09 |
| FR-UI-ESC5 | 端点缺失只读；可用时状态正确 | C/K | `escalation-resolve.spec.ts`（P1） |
| FR-UI-AGT1 | 状态/access_mode/capabilities/last_error | C/K | `agents.spec.ts` |
| FR-UI-AGT2 | scope/确认/409/422 | C/E | E2E-10（P1） |
| FR-UI-AGT3 | 仅键名；无 secret 值 | C/S | DOM/网络扫描（P1） |
| FR-UI-AUTO1 | schedule 校验；next_run；手动运行 | K/E | E2E-10（P1） |
| FR-UI-AUTO2 | secret 一次显示；重放；不落日志 | C/S | E2E-10（P1） |
| FR-UI-AUTO3 | URL/secret_ref 校验；死信 | K/E | `subscriptions.spec.ts`（P1） |
| FR-UI-AUTO4 | 确认/影响/逐项失败 | C/E | E2E-10（P1） |
| FR-UI-MSG1 | kind/type 422；重放不重复 | K/E | E2E-11（P1） |
| FR-UI-MSG2 | 启停/健康/绑定冲突/单向 | K/E | E2E-11（P1） |
| FR-UI-MSG3 | 仅 manual 移除；错误按 code | C/K | `suppressions.spec.ts`（P1） |
| FR-UI-CFG1 | inventory/status/generation/authority | K/E | E2E-12（P1） |
| FR-UI-CFG2 | preview→apply/rollback；不部分应用 | K/E | E2E-12（P1） |
| FR-UI-CFG3 | 409 冲突可见；不自动覆盖 | K/E | E2E-12（P1） |
| FR-UI-CFG4 | 仅引用名；明文不出现 | C/S | DOM 扫描（P1） |
| FR-UI-OBS1 | 四数字与列表一致；可点击 | C/E | E2E-01 |
| FR-UI-OBS2 | 审计过滤/导出/request_id | K/E | E2E-12（P1） |
| FR-UI-OBS3 | 用量一致；图表+表格 | C/E | E2E-12（P1） |
| FR-UI-OBS4 | 健康/错误/request_id/重试 | C/E | E2E-01 |
| FR-UI-GEN1 | 合法 OpenUI Lang 渲染为组件；非法回退 Markdown | U/C/E | `tests/openui/detect.spec.ts`、`tests/component/openui-message.spec.tsx`、E2E-13 |
| FR-UI-GEN2 | 白名单动作 + zod + scope；破坏性动作仅原生控件 | U/C/E | `tests/openui/actions.spec.ts`、E2E-13 |
| FR-UI-GEN3 | 开关按会话；注入块剥离；关闭后发送原文 | U/C/E | `tests/openui/prompt.spec.ts`、`tests/component/composer.spec.tsx`、E2E-13 |

## 4. 非功能需求追踪

| NFR | 判据 | 方法 | 证据 |
| --- | --- | --- | --- |
| NFR-UI-PERF1 | 首屏 ≤ 350 KiB gzip；P75 < 2.5s | `tools/check_bundle.mjs` / bundle 分析 | 报告 |
| NFR-UI-PERF2 | 1k 消息/10k 事件无长任务 >100ms；内存 ≤200MB | Playwright trace/Performance | trace |
| NFR-UI-REL1 | 未知值不崩；无未捕获 Promise | 单测/错误注入 | 报告 |
| NFR-UI-RT1 | 重连 100% 去重；缺口显式 | reducer 单测 + E2E-06 | 报告 |
| NFR-UI-A11Y1 | WCAG 2.2 AA；axe 0 serious/critical | axe + 手工键盘走查 | 报告 |
| NFR-UI-RESP1 | 360–1920 可用；无水平滚动 | Playwright 多视口 | 截图 |
| NFR-UI-SEC1 | CSP 无 unsafe-eval；消毒；token 不泄漏 | 响应头/扫描/XSS fixtures | 报告 |
| NFR-UI-PRIV1 | 默认无遥测；导出脱敏 | 网络检查 + 导出 fixture | 报告 |
| NFR-UI-COMPAT1 | 最新两版四大浏览器 | Playwright projects | 报告 |
| NFR-UI-I18N1 | zh-CN/en-US；无硬编码；时间本地+UTC | `tests/i18n`、`tests/e2e/i18n.spec.ts` | 报告 |
| NFR-UI-OBS1 | 错误带 request_id；诊断可导出 | 单测/手工 | 报告 |
| NFR-UI-TEST1 | 关键分支覆盖；契约/E2E 可复跑 | 覆盖率/CI 日志 | 报告 |
| NFR-UI-MAINT1 | 依赖单向；文件大小；升级审批 | 脚本/评审 | 报告 |

## 5. 屏幕覆盖

| 屏幕 | 覆盖场景 | 测试 |
| --- | --- | --- |
| W-00 | 连接/401/403/网络 | E2E-01 |
| W-01 | 总览数字/跳转/空态 | E2E-01 |
| W-02 | 列表/过滤/创建/深链 | E2E-02 |
| W-03 | 回合/流/审批/升级/动作 | E2E-05/07/08/09 |
| W-04 | 审批列表/详情/决策/过期 | E2E-08 |
| W-05 | 升级列表/回复/实时 | E2E-09 |
| W-06 | agent 列表/详情/管理 | E2E-10 |
| W-07 | trigger CRUD/运行 | E2E-10 |
| W-08 | webhook/secret/重放 | E2E-10 |
| W-09 | channel/binding | E2E-11 |
| W-10 | sender/message/suppression | E2E-11 |
| W-11 | subscription/test/replay | E2E-11 |
| W-12 | 事件检查器/过滤/暂停/脱敏 | E2E-06 |
| W-13 | config/validate/apply/冲突 | E2E-12 |
| W-14 | audit/usage/导出 | E2E-12 |
| W-15 | 设置/断连/token | E2E-01 |

## 6. 端到端场景

| ID | 场景 | 步骤 | 通过判据 |
| --- | --- | --- | --- |
| E2E-01 | 连接与总览 | 输入 URL/token → whoami → 总览 → 刷新 → 登出 | 身份正确；数字与列表一致；登出清空 |
| E2E-02 | 会话列表与创建 | 过滤 → 创建 → 详情 → 刷新深链 | 201/202 后详情；重复提交不重复；刷新恢复 |
| E2E-03 | 生命周期 | suspend → resume → park → complete → delete | 状态与文案正确；409 处理；complete 不关闭 |
| E2E-04 | 首屏与快照 | 打开已有会话（多个 turn/审批） | 先资源后事件；无重复；resync 可重建 |
| E2E-05 | 发送与取消 | 发回合 → 流式/终态 → 再发 → 取消 | 202 合并；终态一致；取消不丢队列 |
| E2E-06 | 断线与续传 | 断网 → 产生事件 → 恢复 → 注入 gap | 去重/排序；resync 横幅；重建一致 |
| E2E-07 | 流式缺口降级 | 关闭 fake delta 事件 | 显示「流式不可用」；无占位文本 |
| E2E-08 | 审批 | 新增 pending → 批准 → 重复点击 → 过期 | 角标/详情；幂等；410/409 终态 |
| E2E-09 | 升级 | 新增 open → 回复 → resolve（若可用） | 唤醒可见；失败可重试；无幽灵 |
| E2E-10 | 自动化 | trigger 创建/运行；webhook secret/重放；agent probe | 校验/确认/一次显示/逐项结果 |
| E2E-11 | 投递与通道 | sender 创建/验证；message 重放；channel 启停/绑定 | 422/409/502 文案；绑定冲突 |
| E2E-12 | 配置与审计 | validate→apply→回滚；冲突；audit/usage | 预览/不部分应用/冲突可见；数字一致 |
| E2E-13 | 生成式 UI | 发送 OpenUI Lang 回合 → 渲染卡片 → 原生动作条批准 → 发送非法 Lang | 合法 Lang 渲染；原生条可批准；非法 Lang 回退 Markdown 不崩溃 |

## 7. 设计链检查（D）

```sh
uv run --no-project webui/tools/check_design.py
```

| 检查 | 判据 |
| --- | --- |
| D1 frontmatter | 每篇 concept 有 `---` 与 `type:` |
| D2 链接 | 相对 `.md` 链接全部存在 |
| D3 ID 唯一 | FR/NFR/G/W/ADR/Q 定义不重复 |
| D4 FR 验收 | 02 的每条 FR 在 §3 出现 |
| D5 NFR 验收 | 02 的每条 NFR 在 §4 出现 |
| D6 屏幕覆盖 | 06 的每个屏幕在 §5 与 `ui-api-map` 出现 |
| D7 端点闭合 | `ui-api-map` 的端点可在根 OpenAPI/docs 04/09/12 找到 |
| D8 事件闭合 | `event-actions` 的事件在根事件目录有定义 |
| D9 缺口闭合 | `G-*` 引用有登记，登记含决策/责任/门 |
| D10 里程碑 | 每条 FR 有 P0/P1 与 W1–W7 |
| D11 占位 | 文档无未完成的占位标记 |
| D12 导航 | 每篇 concept 可从 README 或 index 找到 |

构建门：`node tools/check_bundle.mjs` 校验首屏 JS gzip ≤ 350 KiB（358,400 字节），
由 `tools/acceptance.mjs` 与 `npm run acceptance` 一并执行。

## 8. 运行时依赖门

| 门 | 依赖 | 关闭条件 | 未关闭处理 |
| --- | --- | --- | --- |
| GATE-01 | G-01 流式事件 | 运行时发布并验收 delta/tool/plan/usage | TURN2/TURN5 降级为生命周期；E2E-05/07 按降级验收 |
| GATE-02 | G-02 transcript/输出 | 端点或持久化可用；或事件可完整重建 | 只显示可用摘要；不声称完整对话 |
| GATE-03 | G-03 浏览器 WS | ticket 或反代注入方案验收 | RT5 不启用；SSE 满足 v1 |
| GATE-04 | G-04 快照完整性 | 快照含最近回合/审批/usage | 组合查询；性能可接受 |
| GATE-05 | G-05 配置 catalog | 初始 catalog 可读 | SESS7 隐藏 |
| GATE-06 | G-06/G-07 详情端点 | 审批/升级详情可用 | 用列表数据；resolve 只读 |
| GATE-07 | G-08 心跳 | SSE 定期心跳 | 客户端 stale 重连（已实现） |
| GATE-08 | G-09 形状漂移 | 运行时与契约对齐 | 适配层 + 契约测试 |
| GATE-09 | G-10 OpenAPI 覆盖 | 生成类型覆盖 UI 所用端点 | 手写类型 + 漂移测试 |
| GATE-10 | G-11 富内容 | 事件支持 image/resource | v1 文本；附件延后 |
| GATE-11 | G-12 surface | UI 写入可标识 | 接受 `api`；审计说明 |
| GATE-12 | G-13 CORS | 运行时 CORS 或同源部署 | 同源反代（默认） |
| GATE-13 | G-14 debug 事件 | admin 可控 | 检查器不依赖 debug |
| GATE-14 | G-15 目录外挂起事件 | 事件目录与实现一致 | UI 忽略未知事件 + 资源校验 |
| GATE-15 | G-16 大写事件信封 | SSE 与事件目录字段一致 | UI 双形状归一（已实现 + 测试） |
| GATE-16 | G-17 events 无历史列表 | 提供 JSON 历史/会话 history | 检查器使用 SSE 有界缓冲 |
| GATE-17 | G-18 创建忽略 name | POST 支持 name 或文档两步 | UI 创建后 PATCH（已实现） |

## 9. 发布门

### 9.1 v1.0

- [ ] P0 FR 全部通过；NFR 全部有证据。
- [ ] GATE-01/GATE-02 决策冻结（补齐或接受降级），E2E-07 通过。
- [ ] 同源部署（GATE-12）在目标环境验证；SSE 无缓冲。
- [ ] E2E-01..09 通过；关键路径在真实运行时冒烟。
- [ ] XSS/CSP/token 扫描通过；`npm audit` 无高危。
- [ ] axe 关键屏幕 0 serious/critical；多视口截图。
- [ ] 首屏预算达标；无未捕获错误。
- [ ] 独立验收人签字；豁免表为空或已批准。

### 9.2 v1.1

- [ ] P1 FR 全部通过。
- [ ] 自动化/配置/审计的安全路径与确认通过。
- [ ] 无 P0 回归；E2E-10..12 通过。
- [ ] 契约漂移（G-09/G-10）收敛或有明确延期。

## 10. 证据格式

每次验收运行落盘：

```text
webui/acceptance/reports/
  acceptance-YYYYMMDD-HHMMSS.json
  acceptance-YYYYMMDD-HHMMSS.html
  latest.json
  latest.html
```

最低字段：

```json
{
  "commit": "<sha>",
  "ui_version": "<semver>",
  "runtime_version": "<if known>",
  "started_at": "...",
  "finished_at": "...",
  "checks": [{"id":"FR-UI-TURN1","result":"pass|fail|blocked|skip","evidence":"..."}],
  "summary": {"pass": 0, "fail": 0, "blocked": 0, "skip": 0}
}
```

规则：

- `blocked`/`skip` 不算通过；必须写明原因与责任人。
- 失败附最小复现（命令、fixture、trace、截图）。
- 报告可由独立验收人重跑生成；实现者提供的截图/口述不作为唯一证据。
- 报告中不含 token/secret/正文；诊断已脱敏。

## 11. 豁免与已知限制

| ID | FR | 原因 | 批准 | 失效 |
| --- | --- | --- | --- | --- |
| EX-01 | FR-UI-TURN2 | G-01 未关闭时的流式降级 | 待评审 | GATE-01 关闭时 |
| EX-02 | FR-UI-SESS7 | G-05 未暴露 catalog | 待评审 | GATE-05 关闭时 |
| EX-03 | FR-UI-ESC5 | G-07 端点缺失 | 待评审 | GATE-06 关闭时 |
| EX-04 | FR-UI-RT5 | G-03 浏览器 WS 不可用 | 待评审 | GATE-03 关闭时 |

> 豁免必须逐条批准；不允许「整体降级」而不记录。豁免到期自动失效，重新评估。

## 12. Definition of Done（每个 PR/批次）

- [ ] 需求/设计已更新（先改文档，再改代码）。
- [ ] 单测/组件/契约覆盖新增行为；失败用例先写。
- [ ] 手工抓到的错误已固化为回归。
- [ ] `npm test`、`npm run build`、`npx playwright test` 通过。
- [ ] `uv run --no-project webui/tools/check_design.py` PASS。
- [ ] 无 token/secret 进入日志/URL/持久化。
- [ ] 变更影响已在 08 的证据中记录（命令 + 输出）。
- [ ] 独立验收人复核（默认不通过，证据齐全才通过）。
