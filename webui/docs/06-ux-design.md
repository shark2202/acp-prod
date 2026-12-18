---
type: UX Design
title: "06 · WebUI UX 设计"
description: "信息架构、16 个屏幕、关键流程、组件、设计令牌、状态语言与可访问性"
tags: [ux, webui, design]
status: draft
sources:
  - id: acp-ui-chat
    resource: https://github.com/formulahendry/acp-ui/blob/main/src/components/ChatView.vue
    title: acp-ui ChatView（交互参考）
  - id: acp-ui-permission
    resource: https://github.com/formulahendry/acp-ui/blob/main/src/components/PermissionDialog.vue
    title: acp-ui PermissionDialog（交互参考）
  - id: acp-ui-traffic
    resource: https://github.com/formulahendry/acp-ui/blob/main/src/components/TrafficMonitor.vue
    title: acp-ui TrafficMonitor（交互参考）
---

# 06 · WebUI UX 设计

## 1. 设计原则

1. **注意力优先。** 首页回答「现在需要我做什么」，而不是「系统里有什么」。
2. **真实优先。** 状态、完成、等待原因都来自服务端；缺数据时显示「未知/不可用」，不推断。
3. **上下文不丢。** 审批/升级能直接跳到会话/回合；返回保持筛选与滚动。
4. **动作可逆/可确认。** 破坏性动作二次确认；完成 ≠ 关闭；拒绝 ≠ 取消。
5. **键盘与屏幕阅读器同等可用。** 高频操作有快捷键，所有动作可 Tab 到达。
6. **密度可调，但不牺牲可读性。** 运维视图偏紧凑；正文/对话保持舒适行宽。
7. **安全默认。** 不自动展开敏感参数；不把 token/secret 放进 DOM/复制区。

## 2. 信息架构

```text
W-00 连接
└─ W-01 总览（Attention）
   ├─ W-02 会话列表 ── W-03 会话工作区
   ├─ W-04 审批收件箱
   ├─ W-05 升级收件箱
   ├─ W-06 Agents
   ├─ W-07 Triggers
   ├─ W-08 Webhooks ── 投递详情/重放
   ├─ W-09 Channels ── Bindings
   ├─ W-10 Delivery（Senders / Messages / Suppressions）
   ├─ W-11 Event Subscriptions
   ├─ W-12 Events（实时检查器）
   ├─ W-13 Config
   ├─ W-14 Audit & Usage
   └─ W-15 Settings（连接/偏好/关于）
```

### 2.1 屏幕清单

| ID | 名称 | 主要数据 | 主要动作 | 优先级 |
| --- | --- | --- | --- | --- |
| W-00 | 连接 | whoami | 输入 URL/token、验证、登出 | P0 |
| W-01 | 总览 / Attention | sessions、approvals、escalations、health | 四张注意力卡（waiting 会话、pending 审批、open 升级、流健康）+ 最近会话 | P0 |
| W-02 | 会话侧栏 / 列表 | sessions、agents | 侧栏常驻会话列表、状态/wait 徽标、过滤、新建会话对话框 | P0 |
| W-03 | 会话工作台（三栏中栏） | session、turns、events、approvals、escalations | 消息流（OpenUI 生成式卡片 / Markdown 回退）、Composer（IME 安全、32k 上限、生成式开关）、原生动作条、park/complete、suspend/resume；右栏检查器（details/approvals/escalations/events/usage，320–480px，可收起） | P0 |
| W-04 | 审批收件箱 `/inbox/approvals` | approvals | 列表 + 详情 + 批准/拒绝 + 倒计时 | P0 |
| W-05 | 升级收件箱 `/inbox/escalations` | escalations | 列表 + 详情 + 回复 + 通知记录 | P0 |
| W-06 | Agents `/agents` | agents、agent-catalog | 只读列表/详情、capabilities、last_error（管理动作 P1） | P1（只读 P0） |
| W-07 | Triggers | triggers、runs | CRUD、启停、手动运行 | P1 |
| W-08 | Webhooks | endpoints、deliveries | CRUD、轮换 secret、重放 | P1 |
| W-09 | Channels | channels、bindings | CRUD、启停、健康、绑定 | P1 |
| W-10 | Delivery | senders、messages、suppressions | 创建、验证、重放、抑制 | P1 |
| W-11 | Event Subscriptions | subscriptions、deliveries | CRUD、test、replay | P1 |
| W-12 | Events `/events` | 事件流、HTTP 诊断 | 类型过滤、暂停、复制、清空、脱敏、HTTP 日志 | P0（检查器） |
| W-13 | Config | inventory/status/export | validate/apply/rollback/resolve | P1 |
| W-14 | Audit & Usage | audit、usage | 过滤、导出、图表 | P1 |
| W-15 | Settings `/settings` | 身份、连接、偏好、版本 | 主题/语言/生成式默认值/登出 | P0（基础） |

## 3. 全局应用壳

```text
┌────────────────────────────────────────────────────────────────────┐
│ Topbar: [Logo] Workspace/Env · 连接状态 · 全局搜索 · 命令面板 · 帮助 │
├──────────┬──────────────────────────────────────┬──────────────────┤
│ Sidebar  │ Main                                 │ Inspector (可选) │
│          │                                      │                  │
│ 总览      │  屏幕内容（列表/详情/表单）             │  事件/详情/用量   │
│ 会话      │                                      │                  │
│ 收件箱    │                                      │                  │
│  · 审批   │                                      │                  │
│  · 升级   │                                      │                  │
│ 资源      │                                      │                  │
│  · Agents │                                      │                  │
│  · 自动化 │                                      │                  │
│  · 投递   │                                      │                  │
│ 观测      │                                      │                  │
│  · 事件   │                                      │                  │
│  · 审计   │                                      │                  │
│ 设置      │                                      │                  │
└──────────┴──────────────────────────────────────┴──────────────────┘
```

- 侧栏可折叠；窄屏变抽屉；Inspector 可关闭，宽度可拖拽（280–480px）。
- 顶栏固定：身份、连接状态（颜色 + 文案，不仅颜色）、全局搜索（`/`）、命令面板（`Ctrl/Cmd+K`）。
- 角标：审批/升级使用数字；超过 99 显示 `99+`；流异常用独立图标，不混入业务角标。
- 页面标题与面包屑在 Main 顶部；深链可直达。

## 4. 导航、键盘与命令

| 操作 | 快捷键（桌面） | 说明 |
| --- | --- | --- |
| 命令面板 | `Ctrl/Cmd+K` | 导航、创建、刷新、打开设置 |
| 全局搜索 | `/` | 搜会话名称/ID、审批、升级 |
| 跳转 | `g` 然后 `o/s/i/a/e` | 总览/会话/收件箱/Agents/事件 |
| 新建会话 | `c` | 在会话页 |
| 发送 | `Enter`（桌面）/ `Ctrl/Cmd+Enter` | 可配置；移动端 Enter 换行 |
| 换行 | `Shift+Enter` | — |
| 关闭对话框 | `Esc` | 焦点归还触发元素 |
| 切换 Inspector | `i` | 会话页 |
| 帮助 | `?` | 快捷键表 |

- 命令面板列出可用动作，并按 scope/能力禁用（显示原因）。
- 不劫持浏览器保留快捷键；输入框内不触发全局单键。

## 5. 屏幕规格

### W-00 · 连接

**目的**：建立会话，验证身份，显示环境。
**布局**：居中卡片；Logo/名称；Base URL（默认当前 origin）；token（密码输入，可粘贴，不可见）；
「记住到本标签页（sessionStorage）」复选框（默认关）；连接按钮；帮助链接（同源部署/CORS）。
**状态**：

- 空：提示输入；显示所需 scope 的最小集合。
- 验证中：按钮 loading，禁用重复提交。
- 401：`凭据无效或已过期`；清空 token；不保留在内存。
- 403：`凭据缺少读取权限`；显示 whoami 返回的 scopes（若可）。
- 网络/5xx：`无法连接 <origin>`；显示错误码/request_id；重试。
**安全**：token 不显示、不写 URL、不自动聚焦到剪贴板；提交后清空输入框的 DOM 值（保留在内存 store）。
**A11y**：表单 label、错误 `aria-describedby`、焦点到首个错误。

### W-01 · 总览 / Attention

**目的**：一眼看到需要人的事与系统健康。
**区块**：

1. 四个统计卡：等待中会话、待审批、开放升级、流状态；数字可点击进入过滤列表。
2. Attention 队列：审批（按过期时间）、升级（按创建时间）、失败会话、流异常；每项显示会话名/ID、原因、年龄、主按钮。
3. 最近会话：最近活跃 5–10 个；状态/等待原因。
4. 健康条：运行时 ready（若可探测）、SSE 状态、最后事件时间。
**状态**：空（全部清零，显示「当前没有需要处理的事项」）；部分失败（某卡错误，其他可用）；权限不足（卡显示锁与 scope）。
**动作**：刷新、进入列表、打开会话、处理审批/升级。
**A11y**：统计卡用 `role=status` 汇总；数字变化不频繁播报（避免噪音）。

### W-02 · 会话列表

**目的**：浏览、过滤、创建、进入会话。
**布局**：工具栏（搜索、状态过滤、agent 过滤、创建）+ 表格/卡片列表 + 分页/加载更多。
**列**：名称/Key、Agent、状态、等待原因、监督、最后活跃、用量（若有）、待办标记。
**行交互**：点击进入 W-03；键盘上下移动、Enter 打开；`Shift+Click` 新标签页。
**创建对话框**：Agent（必填，key/name）、名称、workdir、permission_policy（默认 approve-reads）、
监督开关；说明每个 policy 的行为；提交后进入详情。
**状态**：空（引导创建/检查 Agent）；加载骨架；错误（code/request_id/重试）；无权限（scope）。
**注意**：不显示跨环境资源；`not_found` 不回显存在性。

### W-03 · 会话工作区

**目的**：一个会话的全部上下文与动作。
**布局**：

```text
┌ Header: 名称 · 状态徽标 · wait_reason · Agent · 监督 · 用量 · 动作菜单 ┐
├───────────────────────────────┬───────────────────────────────────────┤
│ Turn Timeline                 │ Inspector（可关）                      │
│  - 用户输入                    │  [详情] [事件] [审批] [用量] [配置]     │
│  - 助手输出/思考（折叠）        │                                       │
│  - 工具调用时间线              │                                       │
│  - 计划步骤                    │                                       │
│  - 内联审批卡                  │                                       │
│  - 终态：stop_reason/usage     │                                       │
├───────────────────────────────┴───────────────────────────────────────┤
│ Composer: 文本域 · 发送 · 取消 · 队列状态 · 快捷键提示                  │
└───────────────────────────────────────────────────────────────────────┘
```

**Header 动作**：suspend/resume、park、complete（仅监督开启时）、删除（菜单，危险色）；complete 文案明确
「声明完成，不关闭会话」；park 说明「置为等待，成为监督候选」；删除说明「关闭并回收进程」。
**Timeline**：

- 每个 Turn 一个区块；不是聊天气泡。用户输入、输出、思考、工具、计划、终态分区。
- 流式输出追加；自动滚动仅当用户在底部；否则显示「有新内容」跳转按钮。
- 思考默认折叠；工具卡显示 kind/status/标题/位置/摘要；可展开原始参数（脱敏）。
- 审批卡内联显示工具/风险/倒计时/批准/拒绝；点击展开详情或去 W-04。
- 缺口：显示「流式内容不可用（运行时未提供 delta）」；只有生命周期时明确说明。
**Composer**：多行、自适应高度、字符计数（接近上限提示）、发送/取消、队列满提示、离线禁用。
**Inspector**：

- 详情：session 字段、metadata、supervision、时间。
- 事件：当前会话事件（与 W-12 同组件，过滤 session）。
- 审批：该会话 pending/history。
- 用量：session usage。
- 配置：config options（仅能力可用）。
**状态**：加载骨架（header/timeline）；404（not found）；403（scope）；流断开（横幅 + 重连）；
resync（缺口横幅 + 重建）；空会话（引导发第一条）。
**A11y**：新消息不强制播报每条；提供「跳到最新」；工具卡可聚焦；倒计时不每秒播报。

### W-04 · 审批收件箱

**目的**：处理所有 pending 审批。
**布局**：列表（左）+ 详情（右，窄屏为下/抽屉）；过滤 status/session；排序过期时间。
**列表项**：工具标题、风险、会话、剩余时间、创建时间。
**详情**：kind、session/turn 链接、request 摘要（工具、参数、位置）、风险、expires_at 倒计时、
决策按钮（批准/拒绝）、remember 复选框（仅能力可用）、请求 ID。
**决策**：点击后禁用；成功移除/标记；410 显示已过期；409 显示已处理并刷新。
**状态**：空（全部处理完）；加载；错误；无权限。
**注意**：不提供批量批准（避免误批）；不自动批准；记住规则需明确范围。

### W-05 · 升级收件箱

**目的**：回复/解决无人值守升级。
**布局**：列表 + 详情；过滤 open/all。
**详情**：kind（blocker/heartbeat/loop/question/permission）、status、reason、question、通知记录
（渠道/成功/失败/时间）、创建时间、会话链接；回复文本域 + 发送；resolve/reopen（若能力可用）。
**回复**：发送后显示「已提交」但状态等事件；失败显示 code 与重试；重复回复用幂等键。
**状态**：空；加载；错误；只读（无 supervision:write）。
**注意**：完成不是升级；不要用「完成」按钮代替回复。

### W-06 · Agents

**目的**：查看 agent 注册与能力；可选管理。
**列表**：name/key、adapter、status、access_mode、last_error、更新时间。
**详情**：argv（管理员可见？默认折叠）、cwd、env_allow/env_block 键名、capabilities、probe 结果。
**动作**：probe；注册/编辑/删除（P1，需 agents:write/admin）；删除前确认活跃会话 409。
**安全**：不显示 secret 值；env 仅键名；argv 可能含敏感路径，默认折叠。
**状态**：空（引导注册/检查配置）；错误；无权限。

### W-07 · Triggers

**目的**：管理定时/手动触发。
**列表**：名称、类型、schedule 摘要、target（session/agent）、状态、next_run、run_count、last_error。
**详情/表单**：cron/interval/at/delay 四选一（互斥校验）、时区说明（UTC）、并发/错过策略、
one_shot/max_runs/expires_at、target、任务模板；高级 JSON 预览。
**动作**：创建/编辑/删除、activate/deactivate、run now（可带 payload）、查看 runs。
**状态**：空；422 字段定位；409 trigger_disabled/limit；运行失败显示 run error。
**注意**：删除/停用确认；不在 UI 执行表达式；模板变量按文档白名单显示。

### W-08 · Webhooks

**目的**：管理入站入口与投递。
**列表**：名称、endpoint key（可复制）、状态、创建时间、最近投递。
**创建**：返回 key + secret（仅一次）；提示「立即保存，之后不可再查看」；复制按钮；关闭后不再展示。
**详情**：配置、状态、轮换 secret（确认，显示旧 secret 失效时间）、deliveries 列表。
**投递**：状态、attempts、next_attempt、匹配结果、request 摘要；replay（确认）。
**状态**：空；404（不存在/停用同码）；422（URL/过滤）；无权限。
**安全**：secret 不落 DOM 历史/日志；复制后提示；轮换需强确认。

### W-09 · Channels

**目的**：管理通道与绑定。
**列表**：名称、kind（builtin/source/process）、状态、方向（双向/单向）、健康、最近错误。
**详情**：配置（脱敏）、health、bindings；start/stop；删除（先解绑）。
**绑定**：创建（channel + session + target + allowlist + direction）、删除；冲突 409 显示占用。
**状态**：空；unavailable；start_failed；单向通道禁止回复入口。
**注意**：凭据只显示引用名；不显示明文。

### W-10 · Delivery（Senders / Messages / Suppressions）

**目的**：管理出站投递。
**Tabs**：Senders、Messages、Suppressions。
**Senders**：列表（type、name、status、配额）、创建（email/webhook）、verify、删除；webhook URL 不可原地改。
**Messages**：列表（kind、status、attempts、target、时间）、详情（尝试记录、错误）、replay。
**Suppressions**：列表、添加、移除（仅 manual/source 允许）。
**状态**：空；422 sender_type_mismatch/sender_unverified；429 quota；502 delivery_failed。
**注意**：目标地址/URL 脱敏可选显示；重放确认；不提供批量发送。

### W-11 · Event Subscriptions

**目的**：管理出站回调。
**列表**：URL、event_types、状态、最近投递/死信。
**创建/编辑**：URL（HTTPS）、event_types（前缀选择器）、secret_ref（env:/file:）；test；replay dead。
**详情**：deliveries（status/attempts/next_attempt）、test 结果。
**状态**：空；422 callback_url_invalid/blocked；409 dead_letter；无权限。
**安全**：secret_ref 只显示引用；不在 UI 解析 secret。

### W-12 · Events

**目的**：实时检查事件与 HTTP 诊断，排障。
**布局**：过滤器（类型前缀、session、仅错误）+ 暂停/自动滚动/清空 + 事件列表 + 详情 JSON。
**事件行**：时间、type、session/turn、seq、摘要；点击展开完整 JSON（脱敏）。
**HTTP 诊断**：method/path/status/duration/request_id；不显示 Authorization/body secret。
**状态**：流断/重连/stale/resync 横幅；缓冲丢弃计数；空。
**注意**：默认只对 `events:read` 开放；debug 事件需 admin（G-14）；不提供「重放事件」动作。

### W-13 · Config

**目的**：查看/验证/应用/回滚配置；处理冲突。
**布局**：Tabs（概览、文件/资源、变更、冲突）。
**概览**：generation、authority（file/db）、files、最近 apply、health。
**变更**：选择 bundle/编辑（raw JSON 或表单，二选一）→ validate → 显示 valid/changes/would_change →
apply（确认）；rollback（选择上一代）。
**冲突**：冲突键、file_generation/db_generation、resolve 选项（take_file/take_api）；不自动覆盖。
**状态**：model 错/引用错/secret_unresolved；apply 失败整份回退；无 config:write 只读。
**安全**：secret_ref 只显示引用；不渲染明文；apply 前强确认。

### W-14 · Audit & Usage

**目的**：复核与用量。
**Audit**：过滤 surface/actor/action/result/时间；表格；复制 request_id；导出 JSON/CSV。
**Usage**：分组 day/session/agent；时间范围；turns/tokens/cost 图表 + 表格；空数据明确。
**状态**：加载/错误/无权限；导出失败提示。
**注意**：审计是只读；不提供删除；数字与 API 一致。

### W-15 · Settings

**目的**：连接、偏好、token、关于。
**区块**：连接（origin、身份、scope、断连/换 token）、偏好（主题/语言/密度/事件缓冲/快捷键）、
MCP tokens（列表/创建/撤销，P1）、关于（版本、构建、文档链接、设计链检查命令）。
**安全**：不在设置中显示 API key；MCP token 创建后仅显示一次；撤销需确认。
**状态**：保存成功/失败；断连确认。

## 6. 关键流程

### 6.1 值班接手

```mermaid
sequenceDiagram
    participant U as 值班
    participant O as W-01
    participant S as W-03
    U->>O: 打开总览
    O-->>U: 等待会话 / 待审批 / 升级
    U->>S: 点击会话
    S-->>U: 状态 + 回合 + 事件 + 待办
    U->>S: 审批/回复/取消
    S-->>U: 结果 + 审计 request_id
```

### 6.2 审批

```mermaid
sequenceDiagram
    participant U as 审批人
    participant I as W-04
    participant A as /v1
    U->>I: 打开待办
    I->>A: GET /approvals?status=pending
    U->>I: 查看工具/风险/倒计时
    U->>I: 批准（可 remember）
    I->>A: POST /approvals/{id}/decide
    alt 成功
        A-->>I: Approval
        I-->>U: 移除待办 + 成功提示
    else 过期/已处理
        A-->>I: 410/409
        I-->>U: 终态 + 刷新
    end
```

### 6.3 resync

```mermaid
sequenceDiagram
    participant R as SSE
    participant C as Connection
    participant V as View
    R-->>C: event: resync
    C-->>V: 显示缺口横幅
    V->>V: 重拉 session/turns/approvals
    V-->>C: 新游标
    C->>R: 继续/重连
    V-->>V: 清除横幅
```

## 7. 组件清单

| 组件 | 复用自 acp-ui | 说明 |
| --- | --- | --- |
| AppShell / Sidebar / Topbar | App.vue 结构 | 三栏、抽屉、折叠 |
| SessionList | SessionList.vue | 改为服务端分页/过滤 |
| ChatTimeline | ChatView.vue | 改为 Turn 时间线；Markdown 消毒 |
| Composer | ChatView 输入区 | IME、快捷键、队列状态 |
| ToolCallCard | ToolCallCard.vue | 状态/参数/位置；脱敏 |
| ApprovalCard / Dialog | PermissionDialog.vue | 改为 Approval 资源；倒计时/过期 |
| EscalationCard | — | 新组件 |
| EventInspector | TrafficMonitor.vue | 事件 + HTTP 诊断；暂停/过滤 |
| ResourceTable | — | 通用表格/空态/分页 |
| JsonEditor | Settings/模式 | 配置/高级表单；校验 |
| CommandPalette | CommandPalette.vue | 导航/动作 |
| ConnectionBanner | App.vue 错误/重连 | 状态机驱动 |
| EmptyState / ErrorState / Skeleton | StartupProgress 部分 | 统一三态 |
| ConfirmDialog | — | 破坏性确认；输入名称二次确认 |
| SecretReveal | — | 仅一次显示；复制；关闭即销毁 |
| Badge / StatusChip | — | 状态 + 文案 + 图标 |
| Toast / InlineAlert | — | 成功/失败/警告；request_id |

## 8. 设计令牌

### 8.1 颜色（语义）

| Token | Light | Dark | 用途 |
| --- | --- | --- | --- |
| `--bg` | `#f7f8fa` | `#0f1115` | 页面背景 |
| `--surface` | `#ffffff` | `#171a21` | 卡片/面板 |
| `--surface-2` | `#f0f2f5` | `#1f242e` | 次级背景 |
| `--text` | `#1c1f24` | `#e6e8ec` | 主文本 |
| `--text-muted` | `#5b6472` | `#9aa4b2` | 次要文本 |
| `--border` | `#d9dee6` | `#2c3340` | 边框 |
| `--accent` | `#2563eb` | `#60a5fa` | 主行动 |
| `--success` | `#15803d` | `#4ade80` | 成功/完成 |
| `--warning` | `#b45309` | `#fbbf24` | 等待/风险 |
| `--danger` | `#b91c1c` | `#f87171` | 失败/拒绝/删除 |
| `--info` | `#0e7490` | `#22d3ee` | 信息/准备中 |

状态色必须与文案/图标同时出现，不能只靠颜色。

### 8.2 字体与间距

- 正文：系统 UI 字体（`-apple-system, "Segoe UI", Roboto, "Noto Sans SC", sans-serif`）。
- 等宽：`ui-monospace, SFMono-Regular, Menlo, Consolas, monospace`（ID、事件、代码、token 前缀）。
- 字号：12/13/14/16/20/24；正文 14，聊天正文 15，行高 1.55。
- 间距：4 的倍数（4/8/12/16/24/32/48）；圆角 6/10；阴影克制。
- 桌面密度：表格行 40px；紧凑模式 32px；触控 ≥ 44px。

### 8.3 动效

- 150–200ms ease-out；尊重 `prefers-reduced-motion`；流式追加不使用打字机动画。

## 9. 状态语言

| 场景 | 文案要点 | 禁止 |
| --- | --- | --- |
| 等待 | 「等待审批/回复/用户」+ 具体原因 | 「忙碌」 |
| 回合完成 | 「本回合结束（stop_reason）」 | 「任务完成」 |
| 任务完成 | 「已声明完成（by agent/human）」 | 由回合结束推断 |
| 关闭会话 | 「关闭并回收进程」 | 与完成混用 |
| 挂起 | 「已挂起，可恢复」 | 「暂停」 |
| park | 「置为等待，接受监督」 | 「停止」 |
| 拒绝审批 | 「拒绝本次请求」 | 「取消」（取消是另一动作） |
| 过期 | 「已过期，未执行」 | 「已拒绝」 |
| 降级 | 「流式内容不可用：运行时未提供」 | 空白/假内容 |

## 10. 响应式

| 宽度 | 布局 |
| --- | --- |
| ≥ 1280 | 三栏（侧栏 240 + 主区 + Inspector 360） |
| 1024–1279 | 侧栏 220 + 主区；Inspector 抽屉 |
| 768–1023 | 侧栏抽屉；列表/详情可上下或主从切换 |
| < 768 | 单栏；底部导航/抽屉；表格变卡片；输入区固定底部 |
| < 480 | 统计卡两列；工具栏折叠为图标 + 菜单 |

- 不出现水平页面滚动；宽表格用横向容器并保留首列。
- 移动端 Enter 换行，发送用按钮；避免软键盘遮挡输入。

## 11. 可访问性

- 语义 HTML：`nav/main/aside/table/dialog`；标题层级不跳。
- 所有图标按钮有 `aria-label`；状态徽标有文本。
- 对话框：焦点陷阱、`Esc` 关闭、关闭后焦点归还；`aria-modal`。
- 表单：label 关联、错误 `aria-describedby`、`aria-invalid`。
- 动态：新审批/升级用 `aria-live=polite` 汇总，不逐条打断；倒计时不播报每秒。
- 键盘：列表支持方向键；时间线可聚焦；跳过链接。
- 对比度：文本 4.5:1，非文本 3:1；焦点环可见。
- 动效：`prefers-reduced-motion` 关闭非必要动画。
- 测试：axe-core 关键屏幕 0 serious/critical。

## 12. 内容与危险动作

- 破坏性动作（删除会话/agent/channel、轮换 secret、配置 apply/rollback、重放）：
  显示影响、对象名称、不可逆性；必要时输入名称确认。
- 审批：批准按钮不使用默认焦点；拒绝/批准措辞明确；不提供「全部批准」。
- 错误：一句人话 + 一个下一步 + 可复制的 `code`/`request_id`。
- 时间：相对时间（“3 分钟前”）+ `title` 绝对时间；详情显示 UTC 原文。
- ID：等宽、可复制、中间省略；复制反馈。

## 13. 线框

核心屏幕 ASCII 线框见 [design/wireframes.md](../design/wireframes.md)。

## 14. UX 开放问题

| 问题 | 影响 | 暂定 |
| --- | --- | --- |
| 审批是否需要批量？ | 效率 vs 误批风险 | v1 不做 |
| 会话工作区是否显示完整 transcript 还是仅当前回合？ | 性能/上下文 | 分页加载最近 200 回合 |
| 事件检查器对非 admin 是否开放？ | 排障/泄漏 | 仅 `events:read`，不显示 debug |
| 移动端是否支持完整管理页？ | 范围 | 只读/轻管理优先 |
| 是否提供 PWA/离线？ | 范围 | v1 不做 |
| 深色模式是否必须？ | 体验 | v1 提供 |
| 中英文文案谁维护？ | i18n | 代码内词典，zh-CN 默认 |
| 配置编辑用表单还是 JSON？ | 易用性/完整性 | 两者并存，JSON 为高级 |
