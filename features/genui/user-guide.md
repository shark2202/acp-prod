# GenUI 用户与接入指南

面向使用者与第三方接入方：如何安装、启动终端工作台与 WebUI，以及如何不重新编译就接入第三方 MCP App 适配器。

权威需求来源：[docs/11-prd.md](../../docs/11-prd.md)（GenUI 追踪表）、[features/genui/README.md](README.md)（G01–G10）、[features/genui/terminal.md](terminal.md)（TU01–TU08）。设计见 [design.md](design.md)、[terminal.md](terminal.md)。

## 1. 安装与构建

需要 Go 1.22+、Node 20+（仅 WebUI）、Python 3.9+（仅验收脚本）。

```bash
# 服务端 + CLI + 终端工作台
CGO_ENABLED=0 go build -o bin/acp-prod ./cmd/server
CGO_ENABLED=0 go build -o bin/acp      ./cmd/acp
CGO_ENABLED=0 go build -o bin/acp-tui  ./cmd/acp-tui
CGO_ENABLED=0 go build -o bin/fake-agent ./cmd/fake-agent   # 可选：本地演示 agent

# WebUI（React/OpenUI）
cd webui && npm ci && npm run build      # 产物在 webui/dist
```

> 编译产物（`acp-tui` 等）已被 `.gitignore` 忽略，不要提交进仓库。

## 2. 启动 Headless 服务

```bash
export ACP_PROD_TOKEN="$(openssl rand -hex 24)"
./bin/acp-prod --listen 127.0.0.1:8080 \
  --db ./data/acp.db --object-root ./data/objects --config-root ./config \
  --agent-key fake --agent-cmd ./bin/fake-agent
```

- `GET /healthz` 与 `GET /readyz` 都返回 200 才算可用。
- 多租户：`ACP_PROD_EXTRA_KEYS='[{"token":"tok-b","workspace_id":"ws_b","environment_id":"dev","scopes":["admin:*"]}]'` 让同一进程服务多个工作空间（各自隔离审批、工作台与审计）。
- CLI/TUI 通过 `ACP_PROD_API_URL` 与 `ACP_PROD_TOKEN` 访问服务。

## 3. 终端工作台（`app tui` 或独立 `acp-tui`）

集成包 `app` 一个二进制即包含 服务 + WebUI + CLI + TUI + MCP 桥：用 `app tui` 启动终端工作台（参数与 `acp-tui` 完全一致）；`acp-tui` 仅作为可选独立二进制保留。

```bash
export ACP_PROD_API_URL=http://127.0.0.1:8080 ACP_PROD_TOKEN=$ACP_PROD_TOKEN

./app/dist/app tui                              # 集成包入口（交互：单键 1/2/3 切屏，j/k 移动，n/p 翻页，r 刷新，q 退出）
./bin/acp-tui                                   # 可选独立二进制
./bin/acp-tui --once                            # 单帧输出（脚本/CI）
./bin/acp-tui --template incident-triage --once # 切换内置模板（会话与审批 / 异常排查）
./bin/acp-tui --workbench ops --once            # 渲染已发布工作台（含回滚后的版本）
./bin/acp-tui --width 40 --color never --unicode never --once   # 窄屏 / 无色 / ASCII
./bin/acp-tui --plan --once                     # 输出编译后的计划（含摘要）
./bin/acp-tui --project                         # 输出共享意图投影（交互式 TTY）
```

- 终端能力由客户端本地计算（`--width`、`COLUMNS`、真实 TTY 宽度、`NO_COLOR`、`LANG`、是否交互），模型无法声明。
- 只读重排、分页、重连只调用 `genui query`，不产生业务写入或模型调用。
- 模型文本/工具返回中的 C0/C1/ESC/OSC/双向控制符会被可见转义（`\x1b`、`\u202e`）。
- 风险动作走可信 CLI，页脚给出可直接复制的完整命令（窄屏自动折行，不截断）。
- 表格/列表行可用 Tab 聚焦，↑/↓ 在行间移动并选中，Enter/空格 选中当前行；可信动作作用于当前选中行。
- 分页（TU03）：列表/表格超过一页（默认每页 5 条，矮终端 3 条）时页脚显示 `第 x/y 页`，`n` 下一页、`p` 上一页；翻页是纯本地重排，不新增查询、不写入、不触发模型调用。
- 对话模式：`./bin/acp-tui --session <id> --send "hello"` 或 `./bin/acp-tui --session <id>`。

### 3.1 MCP Apps 结果（L1/L3）与显式交接（L2）

```bash
# 注册一条工具结果（真实服务提供 /v1/genui/results/{call_id}）
./bin/acp genui result put --id call_1 --data '{"structured":{"value":5,"unit":"条"},"safe_text":"摘要"}'
./bin/acp-tui --result call_1                   # 有结构化结果本地展示，否则安全摘要；仅应用资源时明确提示不可显示
./bin/acp-tui --result call_1 --trusted-bridge webui --session <session_id>
                                                # 打印显式交接命令（不会自动开浏览器/审批/重调工具）
```

浏览器侧兑换：WebUI 打开 `/handoff/redeem?ticket=<ticket_id>`，必须点击“兑换并查看原结果”才会兑换；过期、取消、已兑换、换会话/代际、不同账户均显示明确拒绝原因。

## 4. WebUI（React/OpenUI）

WebUI 只消费公开 `/v1`，必须与 API 同源（反向代理）或由集成包 `./app` 托管：

```bash
# 开发：vite dev server 代理 /v1（见 webui/vite.config.ts）
cd webui && npm run dev
# 生产：把 webui/dist 交给同源反向代理；除静态资源外，必须把
# /v1/、/hooks/、/app-view/、/healthz、/readyz 都转发到 acp-prod
# （/app-view/ 是隔离 iframe 加载第三方应用 HTML 的免 Bearer 一次性票据入口，
#   漏转发会导致 MCP Apps 宿主加载失败；/hooks/ 是入站 webhook）
# 或使用集成包（内嵌 WebUI，同源托管 API + 静态资源）：
scripts/build-app.sh            # 构建 webui/dist 并内嵌，产物是 app/dist/app（需要 Node/npm）
./app/dist/app doctor           # 应显示 ui embedded: true
ACP_PROD_TOKEN=... ./app/dist/app serve --listen 127.0.0.1:8080

# 不想跑 build-app.sh 时的手工等价步骤（默认 go build 即内嵌 app/webui/dist）：
(cd webui && npm ci && npm run build)
rm -rf app/webui/dist && mkdir -p app/webui/dist && cp -R webui/dist/. app/webui/dist/
CGO_ENABLED=0 go build -o bin/app ./app
./bin/app doctor && ACP_PROD_TOKEN=... ./bin/app serve
```

> 干净检出里 `app/webui/dist` 只有 `.gitkeep`，`go build ./app` 仍可编译但 `app serve` 会明确报 “WebUI assets are not embedded” 并给出下一步；`./app doctor` 会显示 `ui embedded: false` 与提示。

打开 WebUI → 输入 API Base URL 与 Bearer token → 连接。左侧导航：

- **工作台**（`/workbench`）：用共享 GenUI 定义驱动动态页面（模板切换、`?workbench=ops` 读取已发布工作台；路由 search 变化时立即切换/回到安全默认模板）。表格/列表提供本地筛选、排序（升/降序）与分页控件（每页 5 条），纯本地重排、不发起请求、不产生写入或模型调用。页面内“可信动作”区不在生成树内：选中待决审批后可“批准/拒绝”，先显示服务端规范化目标、参数、期望版本与后果的确认框，确认后才提交意图；服务端拒绝（412/403）会在界面呈现并刷新权威状态。
- **交接兑换**（`/handoff/redeem?ticket=...`）：L2 浏览器侧一次性票据兑换与拒绝路径。
- 其余页面（总览、会话、审批、升级、Agents、事件、设置）保持原有 React/OpenUI 能力。

## 5. 第三方接入：GenUI 定义与 MCP App 适配器

### 5.0 审批读取与决定

```bash
./bin/acp approvals list --output json              # 列表（可按 status/session 过滤）
./bin/acp approvals get --id apr_1 --output json    # 单条详情：GET /v1/approvals/{id}
./bin/acp approvals decide --id apr_1 --data '{"decision":"approve","expected_version":0,"decision_key":"web-key-1"}'
```

- 错误码遵循 [contracts/error-catalog.md](../../contracts/error-catalog.md)：缺必填字段（如 `POST /v1/approvals` 缺 `session_id`、`POST /v1/genui/intents/confirm` 缺 `operation`/`resource_id`/必填 `args`、非法枚举）返回 `400 invalid_request`；字段语义校验失败返回 `422 validation_failed`；版本/状态冲突 `412 precondition_failed`；未知资源或跨租户 `404 not_found`；不再把校验错误落成 500。
- 工作台发布冲突的 `409` 使用 `application/problem+json`，`type` 为 `https://acp.prod/errors/revision_conflict`、`title` 为 `Conflict`，响应体带 `code`/`detail` 与 `current_revision`/`current_digest`/`diff`。
- `POST /v1/genui/intents/confirm` 会交叉校验 `resource_id` 与 `args.approval_id`，不一致立即 `422 validation_failed`（不必等到提交）；未知 query 名称返回 `400 invalid_request`。
- `GET /v1/approvals/{id}` 需要 `approvals:read`；返回 `id`、`session_id`、`kind`、`status`、`version`、`decision_key`、`decided_by`、`decided_at`、`expires_at`、`request`。未知 id 或跨租户一律 404。
- 决定走版本化 CAS：`expected_version` 过期或审批已终态返回 412（`precondition_failed`），响应与审计都记录实际结果（approved/denied/rejected）、`decision_key` 与期望版本。

### 5.1 工作台定义与发布

定义协议见 [design.md](design.md)（`schema`、`theme`、`home`、`navigation`、`pages`、`nodes`、`queries`、`actions`）。发布走乐观并发（`base` 必须等于当前修订）：

```bash
./bin/acp genui registry                                  # 受信符号表（组件/查询/动作/限制）
./bin/acp genui templates                                 # 内置模板定义（两端共用）
./bin/acp genui publish --workbench ops --data '{"base":0,"template":"sessions-approvals"}'
./bin/acp genui workbench --workbench ops                 # 当前计划（含 digest / generation）
./bin/acp genui rollback --workbench ops --data '{"to_revision":1}'   # 回滚复制为新修订
./bin/acp genui query --query approvals.pending --args '{"limit":20}'
```

未知组件、重复键、环、共享子树、悬空引用、HTML/脚本/URL、超限定义在编译期被拒绝（422），不会部分生效。

发布冲突（`base` 不等于当前修订）返回 **409**，响应体除 `code: "revision_conflict"` 外还带 `current_revision`、`current_digest` 与字段级 `diff`（JSON pointer + `added/removed/changed` + before/after，仅结构/符号）。WebUI 的工作台页在“可信动作”区提供“编辑 / 发布定义”：可编辑定义 JSON、设置 base、发布、查看冲突差异并“载入当前修订并重新应用”或回滚到上一修订。

### 5.2 动作意图（授权 + 确认 + 幂等）

```bash
# 1) 取得绑定到该意图的一次性确认（显示真实资源、参数、期望版本、后果、有效期）
./bin/acp genui confirm --data '{"operation":"approval.decide","resource_id":"apr_1","expected_version":0,"args":{"approval_id":"apr_1","decision":"approve"}}'
# 2) 提交（带 confirmation_id）；相同意图重放返回原回执（replayed=true），不会二次生效
./bin/acp genui act --data '{"operation":"approval.decide","resource_id":"apr_1","expected_version":0,"args":{"approval_id":"apr_1","decision":"approve"},"confirmation_id":"cnf_..."}'
```

服务端在单一事务中完成授权（scope）、确认消费、版本 CAS 与幂等回执；决定内容（approved/denied、decision_key、expected_version）写入审计（`GET /v1/audit?action=approval.decide`），拒绝也会留审计行。

### 5.3 注册第三方 MCP App 适配器（无需重新编译）

适配器是声明式 JSON 文件，按 `(app_id, version, signature)` 匹配；签名不符或版本未知自动退回 L1（结构化/安全摘要/明确不可显示）。适配器只读取白名单字段，不执行应用脚本。

```json
{
  "adapters": [
    {
      "app_id": "thirdparty.widgets",
      "version": "3",
      "schema": "widgets-v1",
      "kind": "metrics",
      "title_field": "title",
      "unit_field": "unit",
      "items_field": "items",
      "label_field": "label",
      "value_field": "value"
    },
    { "app_id": "thirdparty.kv", "version": "1", "schema": "kv-v1", "kind": "keyvalue", "text_field": "note" },
    { "app_id": "thirdparty.list", "version": "1", "schema": "list-v1", "kind": "list", "items_field": "entries", "label_field": "name" }
  ]
}
```

- 签名：`signature` 为 64 位 sha256 hex；省略时按 `sha256(app_id + "|" + version + "|" + schema)` 推导（`schema` 必填）。服务端 `app_ref.signature` 必须与适配器签名一致。
- 映射种类：`metrics`（标题 + 指标项，保留数值与单位）、`keyvalue`（可选文本 + 全部字段）、`list`（条目列表）。
- 启用方式（任选其一）：
  - `./bin/acp-tui --result <call_id> --adapters /path/adapters.json`
  - `ACP_PROD_GENUI_ADAPTERS=/path/a.json:/path/b.json ./bin/acp-tui --result <call_id>`
- 配置错误（未知 kind、非法签名、缺字段、文件不存在）只打印“适配器配置警告”并退回 L1，不影响其他任务。

## 5.3 团队模板：导出 / 导入 / 按权限重绑（G09）

```bash
# 导出：只含结构与符号引用（schema/theme/home/navigation/pages/nodes/queries/actions），
# 不含业务结果、凭据、token、票据、租户/账户标识、审计或修订操作者信息
./bin/acp genui export --workbench ops --output json > team-template.json

# 导入到另一账户/租户的工作台（接收方按自己的 scope 重新绑定符号；base 为乐观并发修订）
./bin/acp genui import --workbench ops --file team-template.json --base 0 --output json
```

导出件 JSON 结构：

```json
{
  "format": "acp-genui-template",
  "schema": 1,
  "digest": "<definition sha256>",
  "definition": {
    "schema": 1, "theme": "default", "home": "sessions",
    "navigation": {"placement": "top", "items": ["sessions", "approvals"]},
    "pages": {"sessions": {"root": "..."}},
    "nodes": {"...": {"kind": "Table", "query": "sessions"}},
    "queries": {"sessions": "sessions.page"},
    "actions": {"approve": {"kind": "approval.decide", "params": {"decision": "approve"}}}
  }
}
```

- **按权限重绑**：导入时服务端按接收方 principal 的 scope 过滤符号——缺少 `approvals:write` 时 `approval.decide` 动作被移除、对应按钮降级为只读提示；缺少 `approvals:read` / `supervision:read` / `sessions:read` 时对应查询绑定被移除、引用节点降级为 `(无权限查看该数据)`。响应带 `rebound: {dropped_actions, dropped_queries, downgraded_nodes}`，绝不扩大权限、绝不带入导出方数据（查询在接收方作用域执行）。
- **不部分生效**：格式/符号未知或重绑后编译失败的导入整单拒绝（422），不产生新修订。
- **并发不覆盖**：两个成员从同一 `base` 导入/发布，先到者生成新修订，后到者收到 `409 application/problem+json`（`type=https://acp.prod/errors/revision_conflict`），带 `current_revision`、`current_digest` 与字段级 `diff`；载入当前修订（`base=current_revision`）重试即可合并自己的修改。
- **WebUI**：工作台页「编辑 / 发布定义」中提供「导出模板」「导入模板」按钮与冲突差异面板（载入当前修订并重新应用 / 回滚上一修订）。
- **HTTP**：`GET /v1/genui/workbench/{workbench}/export`（`genui:read`）、`POST /v1/genui/workbench/{workbench}/import`（`genui:write`，body `{base, template}`）。

## 5.3.1 MCP Apps 隔离宿主（G10）

WebUI 路由 `/mcp-app?call=<call_id>` 在浏览器内以隔离 iframe 承载第三方 MCP Apps HTML：

- **显式打开**：页面先展示 L1 结构化结果 / 安全摘要 / 「只有应用资源无法显示」；点击「在隔离宿主中打开应用」才向服务端申请一次性、短时（默认 60s，最长 120s）的 app-view 票据。
- **隔离边界**：iframe `sandbox="allow-scripts"`（不含 `allow-same-origin` / `allow-top-navigation` / `allow-popups` / `allow-forms` / `allow-fullscreen`）+ `referrerpolicy="no-referrer"`，加载 `GET /app-view/<ticket>`（不带父页 Bearer）。该响应带 `Content-Security-Policy: sandbox allow-scripts; default-src 'none'; script-src 'unsafe-inline'; style-src 'unsafe-inline'; img-src data:; connect-src 'none'; form-action 'none'; base-uri 'none'` 与 `Cache-Control: no-store` → iframe 为不透明源（`window.origin === "null"`），读不到父页 DOM/cookie/localStorage/sessionStorage，也发不出任何网络请求。
- **只传白名单结果**：父页只通过 `postMessage` 向 iframe 发送已授权的白名单结果数据（`call_id`、`result_version`、`structured`、`safe_text`），不含 token、审批、会话列表或票据；父页只接受 `mcp-app:ready` / `mcp-app:probe` / `acp:result:ack` 通知，其余消息（伪造 `approval.decide`、`acp:result`、`navigate` 等）一律忽略并记入页面的安全日志，绝不触发审批、票据或导航。
- **可信操作区**：位于 iframe 之外（`.genui-trusted`），iframe 容器有固定最大高度、无全屏权限，不能覆盖可信区域。
- **实时刷新**：工作台会在收到 `approval.*` / `escalation.*` 事件时自动（150ms 去抖）刷新当前页快照；其它事件类型仍依赖 resync 或用户显式刷新（也可按 `r`/刷新按钮重新取数）。
- **能力协商与回退**：当 iframe 能力未协商/被禁用（例如 `?cap=off` 或 `?noiframe=1`，或运行环境无 `HTMLIFrameElement`）时回退到 L1 结构化 / 安全摘要 / 明确不可显示提示，不加载第三方 HTML，也不阻塞其它页面与任务。
- **服务端**：`PUT /v1/genui/results/{call_id}` 可携带 `app_ref` + `app_html`（≤64KB）；`GET /v1/genui/results/{call_id}` 与 `POST /v1/genui/results/{call_id}/app-ticket` 需要 `genui:read` + `sessions:read`（结果信封含业务/工具输出，仅 `genui:read` 的密钥不可读取，越权 403 insufficient_scope）；`GET /app-view/{ticket}` 免 Bearer 但一次性消费、过期/重放/结果版本变化/未知票据一律 404，签发与消费/拒绝写入审计（`genui.app.ticket` / `genui.app.view`，拒绝行带正确租户作用域、call id 与 reason：`used_or_expired` / `result_changed_or_missing` / `unknown_ticket`，可在 `/v1/audit?action=genui.app.view` 对账）；`HEAD /app-view/{ticket}` 仅探测（200/404）不消费票据；不放宽任何 `/v1` 授权。
- **逐查询鉴权**：`POST /v1/genui/query` 按 `QuerySpec.Scope` 校验调用方 scope（如 `escalations.*` 需 `supervision:read`、`approvals.*` 需 `approvals:read`、`sessions.*`/`turns.*` 需 `sessions:read`），越权返回 `403 insufficient_scope`；导入重绑与裸查询接口口径一致。

## 5.4 MCP 工具桥（`app mcp` 或独立 `acp-mcp`）

```bash
export ACP_PROD_API_URL=http://127.0.0.1:8080 ACP_PROD_MCP_TOKEN=$ACP_PROD_TOKEN
./app/dist/app mcp --spec contracts/openapi.yaml                 # stdio：stdout 仅 JSON-RPC
./app/dist/app mcp --spec contracts/openapi.yaml --http 127.0.0.1:8090   # Streamable HTTP
```

- token 取 `ACP_PROD_MCP_TOKEN`，回退 `ACP_PROD_TOKEN`；绝不写入 argv/stdout/日志。
- 工具目录由 OpenAPI 的 `x-acp-*` 声明生成，scope 通过 `/v1/whoami` 内省后过滤。
- `app doctor` 显示 `tui: available` 与 `mcp bridge: available`。

## 5.5 G08 效率/质量/成本实测（T08）

固定任务集测量（首次生成 / 缓存命中 / 纯数据刷新，浏览器 + TUI，对比现有三栏基线）：

```bash
python3 features/genui/acceptance/measure_g08.py --repo .
```

- 脚本会构建真实 Go 二进制（`acp-prod`/`acp`/`app`）与 `webui/dist`，在干净数据目录启动独立服务并起同源反向代理，用真实 Chrome（Playwright）跑 GenUI 工作台与三栏基线（`/`、`/inbox/approvals`）的固定 6 项可比任务，再用真实 `app tui --once` 测 TUI 任务；输出 `features/genui/efficiency-report.md` 与 `.verify/acp-prod/<ts>-g08/g08-measurement.json`。
- 记录：每任务通过/失败、P50/P95、按期率（SLA 5s）、模型调用（`turn` 表增量对账，只读重排/刷新目标 0）、令牌（无真实模型时 0）、业务写入数、人工干预次数、DB 存储增量、单位按期通过根目标成本（模型调用/令牌/人工干预计数，不做货币换算）。
- 真实模型在环与规模测试：
  ```bash
  python3 features/genui/acceptance/measure_g08_real.py --repo .    # 1 轮真实对话 + GenUI 读路径零模型调用复测（需本机已登录 pi-acp，会产生少量费用）
  python3 features/genui/acceptance/measure_g08_scale.py --repo . --agents 1000 --triggers 20   # 1000 休眠 agent 规模与冷启动/零预生成证据
  ```
- 结论由严格门槛自动判定并写入报告：关键任务全通过、按期率不低于基线、交互 P95 不高于基线、单位成本不增加 → 达标；缺基线/零通过 → 未触发；任一不满足 → 未达标（列出原因）。**实施方不得用该报告自判通过或验收结论；验收由独立验收方判定。**

## 6. 验证与排障

```bash
make a0 && make genui-proof && make docs-check     # 门禁三件套
python3 features/genui/acceptance/run_tu.py --repo .        # TU01–TU08 真机验收
python3 features/genui/acceptance/run_crossend.py --repo .  # WebUI↔TUI 跨端、重启持久化、多租户、审计、适配器配置
python3 scripts/check_traceability.py --self-test           # 追踪门禁自检（证明能红）
```

证据写入 `.verify/acp-prod/<UTC-ts>*/`（已被 git 忽略）。验收摘要见 [terminal-acceptance.md](terminal-acceptance.md)。

## 5.6 用量与成本查询（token 来源与 cost_status）

```bash
# 按会话 / 天 / agent 汇总；scope usage:read
./bin/acp usage show --session <session_id> --output json
curl -sH "Authorization: Bearer $ACP_PROD_TOKEN" "http://127.0.0.1:8080/v1/usage?group_by=session"
```

返回字段：

| 字段 | 含义 |
| --- | --- |
| `turns` | 完成的回合数 |
| `input_tokens` / `output_tokens` / `cached_input_tokens` | agent 上报的 token（仅当 `tokens_reported=true` 时有意义） |
| `tokens_reported` | **false = agent 没上报 token**（不是 0 消耗）；此时 `cost_usd=null`、`cost_status=unreported_tokens` |
| `context_reported` / `context_used` / `context_size` | ACP `usage_update` 的上下文占用（used=已用、size=上限；单独记录，不参与计费；未上报时为 `null`；历史行即使 `context_reported=0`，只要有数值也照常返回，与 snapshot 一致） |
| `model` / `provider` | 上报或配置中的模型标识（可能为空） |
| `cost_usd` / `cost_status` / `currency` / `pricing_source` / `pricing_fetched_at` | 仅 `cost_status=ok` 时有金额（其余情况 `cost_usd=null`，**不会是 0**）；`unreported_tokens`=不可计算、`no_pricing`=无价目表、`invalid_pricing`=价目表非法（附 `pricing_error`） |

价目表配置（二选一；**不要放在 `ACP_PROD_CONFIG_ROOT` 下**，否则会被当成配置文档导致启动 `config_invalid`）：

```bash
export ACP_PROD_PRICING_FILE=/etc/acp-prod/pricing.json
# 或内联 JSON
export ACP_PROD_PRICING_JSON='{"prices":{"*":{"input_per_mtok":1.0,"output_per_mtok":2.0,"currency":"USD","source":"https://…","fetched_at":"2026-12-18"}}}'
```

字段与校验见 `docs/14-config-reference.md §10.1`。哪些 agent 会上报 token：

- **会上报**：任何在 ACP `session/prompt` 响应里带 `usage.inputTokens/outputTokens` 的 agent；验收/测试用的 `testkit/fakeagent` 会上报（可配置 0 或非 0，0 表示「已上报 0」）。
- **不上报**：本机 `pi-acp` 实测只发 `usage_update`（上下文占用），响应里没有 token usage → `tokens_reported=false`，WebUI/API 显示「未上报」与「不可计算」，不是 0/0。

WebUI 的会话用量（检查器）与回合 meta 都会显示这些语义：已上报且有价目表→金额；已上报但无价目表→「无价目表」；价目表非法→「价目表非法」；未上报→「未上报 / 不可计算」。
