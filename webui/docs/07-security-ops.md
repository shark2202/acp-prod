---
type: Security & Operations
title: "07 · WebUI 安全与运维"
description: "威胁模型、Token 生命周期、XSS/CSP、CORS、部署、可观测与运行手册"
tags: [security, ops, webui]
status: draft
sources:
  - id: acp-prod-security
    resource: ../../docs/07-security-ops.md
    title: ACP Prod 安全与运维
  - id: acp-prod-access
    resource: ../../docs/12-access-plane.md
    title: ACP Prod 接入平面（认证/scope）
  - id: acp-prod-errors
    resource: ../../contracts/error-catalog.md
    title: ACP Prod 错误目录
---

# 07 · WebUI 安全与运维

## 1. 安全目标

1. **凭据不泄漏**：token/secret 不进入 URL、日志、默认持久化、第三方。
2. **不可执行 agent 输出**：模型/工具输出只能作为数据渲染，不能执行脚本或导航到危险协议。
3. **最小权限**：UI 只发 token 允许的请求；不缓存越权数据；不做隐式跨环境。
4. **动作可追溯**：每个写动作可对应 `request_id` + 审计；重复点击不产生额外副作用。
5. **降级不误导**：断连/缺口/无权限时明确显示，不把旧数据当实时真相。

## 2. 威胁模型

### 2.1 资产

| 资产 | 位置 | 影响 |
| --- | --- | --- |
| Bearer token | 浏览器内存（可选 sessionStorage） | 全 workspace 权限（按 scope） |
| secret（Webhook/MCP token） | 创建时一次性响应 | 伪造/越权 |
| Agent 输出/工具参数 | DOM/内存 | XSS、敏感信息展示 |
| 审批/升级正文 | DOM/内存 | 决策上下文泄漏 |
| 审计/用量 | DOM/导出 | 行为与成本泄漏 |
| 诊断日志 | 内存/导出 | 头/正文泄漏 |

### 2.2 角色与信任边界

- **可信**：同源静态资源、构建产物、运行时响应（按契约）。
- **不可信**：agent 输出、工具参数、审批 request 内容、webhook 投递摘要、用户输入。
- **半可信**：同源反代配置、部署环境、浏览器扩展。
- **边界**：浏览器 ↔ 反代 ↔ 运行时；浏览器内 store ↔ 渲染。

### 2.3 威胁与缓解

| 威胁 | 向量 | 缓解 |
| --- | --- | --- |
| XSS | agent 输出含 HTML/事件属性 | Markdown 禁用原始 HTML + DOMPurify；CSP；不用 `v-html` 未消毒 |
| Token 窃取 | XSS/扩展/日志 | 内存优先；CSP；不打印；不持久化；短时 token 优先 |
| Token 泄漏到 URL | 调试/分享 | 禁止 query/hash 携带 token；Referrer-Policy |
| Clickjacking | 第三方 iframe | `frame-ancestors 'none'` / `X-Frame-Options: DENY` |
| CSRF | 无 cookie，风险低 | Bearer 头；不使用 cookie；同源 |
| 供应链 | npm 依赖投毒 | lockfile、审计、最小依赖、版本固定、批准升级 |
| 开放重定向 | 链接跳转 | 仅允许 http/https/mailto；外链 `rel=noopener noreferrer` |
| 数据残留 | 共享设备/刷新 | 关闭 tab 即清内存；`sessionStorage` 只存游标/偏好 |
| 越权展示 | 跨环境 id | 服务端 404；UI 不缓存跨环境；切换清空 |
| 误操作 | 删除/轮换/apply | 二次确认、影响说明、默认焦点安全 |
| 假实时 | 流断/滞后 | stale 检测、横幅、最后事件时间 |
| 事件洪泛 | 大量 delta | 有界缓冲、批处理、丢弃计数 |

## 3. Token 生命周期

### 3.1 获取

- v1：用户粘贴 API key / 短期 token；`GET /whoami` 验证。
- 未来：OIDC PKCE（Q-UI-01）——浏览器换短期 token；仍只用 Bearer，不用 cookie。
- 不提供「匿名浏览」；未认证只显示 W-00。

### 3.2 存储

| 方式 | 默认 | 说明 |
| --- | --- | --- |
| 内存（Pinia） | ✅ | 刷新即丢失；最安全 |
| `sessionStorage` | 显式选择 | 同标签页刷新保留；关闭标签页清除；仍可被 XSS 读取 |
| `localStorage` | ❌ | 禁止；长期残留 |
| URL/query/hash | ❌ | 禁止；会进历史/Referer/日志 |
| Cookie | ❌ | v1 不使用 |

- UI 明示「记住到本标签页」的风险；默认关闭。
- 登出/401/切换环境：清空 token、领域缓存、游标、诊断。
- 不在错误信息、toast、复制内容中回显 token；输入框使用 `type=password` + `autocomplete=off`。

### 3.3 传输

- HTTPS 强制；不在 HTTP 下接受 token（localhost 开发例外）。
- 同源部署避免 CORS 预检与跨源泄漏；反代不记录 Authorization。
- `Referrer-Policy: no-referrer`；`Cache-Control: no-store` 用于 API 响应（由运行时/反代）。

## 4. 渲染安全

### 4.1 Markdown

- 使用 `marked`（或等价）时设置 `renderer.html = () => ''` 或 `sanitize`，再用 DOMPurify 白名单。
- 允许标签：`p/br/strong/em/code/pre/blockquote/ul/ol/li/a/h1-h6/table/thead/tbody/tr/th/td/hr`。
- 禁止：`script/style/iframe/object/embed/form/input/svg/math`、所有 `on*` 属性、`style` 属性。
- 链接：仅 `http/https/mailto`；`target=_blank` + `rel="noopener noreferrer"`；未知协议显示为文本。
- 代码块：转义 + 等宽；不做语法高亮注入（若引入，必须无 `innerHTML` 漏洞）。
- 测试 fixture：`<img src=x onerror=alert(1)>`、`<script>`、`javascript:`、`data:text/html`、SVG onload。

### 4.2 其他不可信内容

- 工具参数/审批 request：按 JSON 文本/结构化只读展示，不解析为 HTML。
- 事件 data：JSON viewer，字符串转义；超大截断。
- 文件名/路径：文本显示；不自动打开；复制而非点击执行。
- 外链：显示域名；不自动跳转。

### 4.3 React / OpenUI 规则

- 渲染只用 React 文本节点与 `MarkDownRenderer`（`react-markdown`，不启用原始 HTML）；不使用 `dangerouslySetInnerHTML`。
- 生成式 UI 的 `Renderer` 只绑定 `acpLibrary` 声明的组件与动作；参数经 zod `safeParse`，scope 不足抛 `forbidden` 且不发请求。
- 动作白名单（ADR-UI-19）：`approval_decide`、`escalation_reply`、`session_suspend`、`session_resume`；`open_url` 仅 `http(s)` 且 `noopener,noreferrer`；未知动作只提示「不支持的动作」。
- park/complete/delete/cancel 不提供生成式入口，只能经原生控件 + `ConfirmDialog`。
- `Renderer` 由 `ErrorBoundary` 包裹，崩溃或关键解析错误时回退 Markdown，不白屏。
- prompt 注入块不含 token/secret；展示时剥离 `⟦acp:openui⟧…⟦/acp:openui⟧`。

### 4.4 旧版 Vue 规则

- 禁止未消毒 `v-html`；若必须，集中在 `SafeMarkdown.vue` 并经过消毒测试。
- 不使用动态 `eval/new Function`；CSP 无 `unsafe-eval`。
- 用户输入绑定用 `{{ }}`（自动转义）。

## 5. CSP 与安全头

推荐响应头（由静态托管/反代设置）：

```http
Content-Security-Policy:
  default-src 'self';
  script-src 'self';
  style-src 'self' 'unsafe-inline';
  img-src 'self' data: blob:;
  font-src 'self';
  connect-src 'self';
  frame-ancestors 'none';
  base-uri 'none';
  form-action 'self';
  object-src 'none';
Referrer-Policy: no-referrer
X-Content-Type-Options: nosniff
X-Frame-Options: DENY
Permissions-Policy: camera=(), microphone=(), geolocation=()
Strict-Transport-Security: max-age=31536000; includeSubDomains
```

说明：

- `style-src 'unsafe-inline'` 仅用于 Vue 运行时样式注入；若构建能抽出 CSS，可去掉。
- 跨源 API 模式需把 API origin 加入 `connect-src`；不加入 `script-src`。
- 不使用内联脚本；Vite 产物默认外部脚本。
- 若引入 CDN，必须加 SRI 并显式允许；v1 默认不用 CDN。

## 6. CORS 与部署

### 6.1 现状

运行时当前**没有 CORS 处理**（无 `Access-Control-Allow-*`，无 `OPTIONS` 分支）。
浏览器从不同 origin 调 `/v1` 会在预检阶段失败。因此：

### 6.2 v1 默认：同源反代

```text
https://acp-ui.example.com/          → 静态 SPA
https://acp-ui.example.com/v1/*      → ACP Prod
https://acp-ui.example.com/hooks/*   → ACP Prod（仅当 UI 需要展示/测试）
```

反代要求：

- 透传 `Authorization`、`Idempotency-Key`、`If-Match`、`Last-Event-ID`、`X-Request-ID`。
- SSE：关闭缓冲（Nginx `proxy_buffering off`；`X-Accel-Buffering: no`），读超时足够长。
- 不缓存 `/v1/*`；`index.html` no-cache。
- 不把 token 写入访问日志（屏蔽 `Authorization`）。
- 反代**不代持** token；浏览器仍逐请求带 Bearer（不是 BFF）。

### 6.3 可选：运行时补 CORS

若要让静态站点直连跨源 API（缺口 G-13）：

- 允许明确 origin 白名单，不使用 `*`（凭据头 + 通配不兼容）。
- 允许头：`Authorization, Content-Type, Idempotency-Key, If-Match, Last-Event-ID, X-Request-ID`。
- 允许方法：`GET, POST, PATCH, PUT, DELETE, OPTIONS`。
- 预检不得要求认证；实际请求仍认证。
- 不启用 cookie；`Access-Control-Allow-Credentials` 不需要。

### 6.4 不采用 BFF（v1）

BFF（Node/Go 代持 token + 浏览器 cookie）能减少 token 暴露，但：

- 新增服务与部署面；
- 与「API-first、无 cookie 会话」原则冲突；
- 需要自己的会话/CSRF/登出实现；
- 不能替代运行时的多租户鉴权。

v1 选择「同源 + 浏览器内存 token」；若部署方要求 token 不进浏览器，优先推动 OIDC PKCE（短期 token），
而不是自建 BFF。

## 7. 供应链与依赖

- `package-lock.json` 提交；CI 使用 `npm ci`。
- 依赖白名单/评审：新增运行时依赖需说明用途、体积、许可证、维护状态。
- `npm audit` / `osv-scanner` 作为门；高危阻断。
- 许可证：MIT/Apache-2.0/BSD 允许；GPL/AGPL 需评审。
- 不引入遥测 SDK、广告、字体 CDN（默认）。
- 构建可复现：固定 Node 版本；CI 缓存仅依赖层。
- 发布产物附 SBOM（可选）与 commit hash。

## 8. 数据暴露与脱敏

| 数据 | 展示 | 复制/导出 | 日志 |
| --- | --- | --- | --- |
| token | 永不 | 永不 | 永不 |
| Webhook/MCP secret | 仅创建时一次 | 用户主动复制 | 永不 |
| env 值 | 不显示（仅键名） | 不导出 | 永不 |
| 审批 request 参数 | 摘要 + 展开 | 可复制（用户主动） | 截断/脱敏 |
| 事件 data | JSON viewer | 可复制（用户主动） | 截断 |
| Authorization 头 | 不显示 | 不导出 | 屏蔽 |
| 审计/用量 | 表格 | 导出（权限） | 可记录条数，不记录正文 |

- 诊断导出前运行 `redact()`：移除 `authorization/cookie/set-cookie/secret/token` 键，
  截断长字符串，保留 `request_id/status/path`。
- 错误上报（若启用）默认关闭；开启时只发 `code/status/path/request_id/version`，不发正文/token。

## 9. 最小权限与审计

- UI 动作可见性由 scope 驱动；服务端 403 仍可能发生（策略/环境），UI 以服务端为准。
- 不缓存超出当前 token 可见范围的数据；切换 token 清空。
- 写动作记录：动作名、资源、`Idempotency-Key`、`request_id`、时间、结果（本地诊断）。
- 审计来源：运行时记录 `surface`（当前写路径可能记为 `api`，G-12）；UI 不伪造 `surface=web`。
- 不提供「代理他人操作」；token 即身份。

## 10. 可观测性

客户端指标（本地/可选上报）：

| 指标 | 用途 |
| --- | --- |
| `ui_connect_success/failure` | 连接健康 |
| `ui_sse_reconnect_total` / `ui_sse_stale_seconds` | 实时质量 |
| `ui_event_dedup_dropped` / `ui_event_buffer_dropped` | 事件正确性 |
| `ui_api_error_total{code}` | 错误分布 |
| `ui_action_total{action,result}` | 动作成功率 |
| `ui_resync_total{reason}` | 缺口频率 |
| `ui_first_interactive_ms` | 性能 |

- 默认本地内存；上报需显式配置端点与用户同意。
- 日志分级：error/warn/info；生产默认 warn；不打印 body/token。
- 诊断面板（W-15）可导出脱敏 JSON：版本、连接状态、最近 200 条 HTTP 诊断、最近错误。

## 11. 运行手册

| 症状 | 诊断 | 处理 |
| --- | --- | --- |
| 连接 401 | token 过期/撤销 | 重新认证；检查 token 环境 |
| 连接 403 | 缺 scope | 显示所需 scope；换 token/角色 |
| 连接网络错误 | 反代/证书/DNS | 检查同源反代、TLS、`/v1` 路径 |
| 预检失败 | 跨源直连且无 CORS | 切同源反代（G-13） |
| SSE 401/403 | 事件 scope 缺失 | 补 `events:read`；否则降级轮询/手动刷新 |
| SSE 频繁断 | 反代缓冲/超时 | 关闭 buffering；检查读超时；客户端退避 |
| 事件不更新但页面可用 | stale/连接半开 | 查看最后事件时间；手动重连；resync |
| resync 循环 | 游标过旧/服务端窗口 | 重拉快照；重置游标；检查服务端保留 |
| 审批 410/409 | 已被处理/过期 | 刷新列表；不要重复提交 |
| 429 | 限流/配额 | 按 `Retry-After`；降低轮询；检查配额 |
| 写动作无审计 | `surface` 记录为 api | 已知 G-12；用 `request_id` 反查 |
| 页面空白/崩溃 | 前端异常 | 刷新；查看控制台；导出诊断；回滚版本 |
| 版本不兼容 | 未知字段/端点 | 能力探测降级；升级 UI；报告缺口 |

### 11.1 发布前检查

- [ ] `npm ci` + 构建成功；lockfile 未变。
- [ ] CSP/安全头已在目标环境验证（无 `unsafe-eval`；无内联脚本）。
- [ ] 同源反代：`/v1`、SSE、头透传、无缓冲、日志脱敏。
- [ ] token 不在 URL/localStorage/日志；登出清除。
- [ ] XSS fixtures 通过；外链协议白名单。
- [ ] 401/403/404/409/410/412/429/5xx 的 UI 文案与动作。
- [ ] SSE 断线/resync/stale 场景演练。
- [ ] 审批/升级/删除/轮换/apply 的确认路径。
- [ ] 关键屏幕 axe 0 serious/critical；键盘走查。
- [ ] 首屏预算与 Lighthouse 门槛。
- [ ] 版本/commit/SBOM（可选）记录。

## 12. 事件响应

1. **确认范围**：token 是否泄漏？是否 XSS？是否跨租户数据？
2. **止血**：撤销 token/MCP token；下线版本；启用更严 CSP；禁用相关动作。
3. **取证**：保留脱敏诊断、`request_id`、审计记录；不导出 token/正文。
4. **修复**：补消毒/权限/校验；加回归 fixture（OPCTEAM 准则 5）。
5. **复盘**：更新威胁模型、检查清单与测试；记录 ADR/风险。
6. **通知**：按组织流程；不公开未修复细节。

## 13. 安全验收

| 判据 | 方法 |
| --- | --- |
| 无未消毒 `v-html` | 代码扫描 + XSS fixtures |
| CSP 无 `unsafe-eval`，无内联脚本 | 构建产物/响应头检查 |
| token 不落 URL/localStorage/日志 | 代码扫描 + 网络/存储检查 |
| 外链协议白名单 | 单元/组件测试 |
| 诊断导出脱敏 | fixture 注入 Authorization/secret 后导出检查 |
| scope 缺失动作禁用 | 组件测试 + 真实 403 |
| 破坏性动作确认 | E2E |
| 依赖无高危 | `npm audit`/OSV |
