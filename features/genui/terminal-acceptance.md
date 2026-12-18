# 终端 GenUI 真机验收（TU01–TU08）

[终端需求](terminal.md) · [跨端证明](terminal-proof.md) · [用户与接入指南](user-guide.md) · 验收脚本 [acceptance/run_tu.py](acceptance/run_tu.py)、[acceptance/run_crossend.py](acceptance/run_crossend.py)

本文件记录 TU01–TU08 的实际验收结果。脚本从当前检出构建真实二进制（`acp-prod`、`acp`、`acp-tui`、`fake-agent`），在干净数据目录启动独立服务，经真实 HTTP `/v1`、真实 CLI 与真实 TUI（含 PTY 交互路径）取证，不依赖静态检查。

## 复跑

```bash
python3 features/genui/acceptance/run_tu.py --repo .        # TU01–TU08（真实 acp-prod / acp / acp-tui + PTY）
python3 features/genui/acceptance/run_crossend.py --repo .  # 真实浏览器（Playwright/Chrome）↔ TUI/CLI 跨端 + 重启持久化 + 多租户 + 审计 + 适配器配置
python3 scripts/check_traceability.py --self-test           # 追踪门禁自检（4 条反例必红）
```

- 通过条件：全部检查 PASS，退出码 0。最近一次（本分支）：`run_tu.py` **57/57 PASS**；`run_crossend.py` **22/22 PASS**（浏览器场景 23/23）。
- `run_tu.py` 的 PTY 检查已修正假绿：`proc.kill()` 后等待回收，`returncode` 为 None/负值判失败；并附一条“永不退出必失败”的负对照。
- 证据目录：`.verify/acp-prod/<UTC-ts>/`（`cmd.txt`、各 TU 帧与响应、`summary.json`、`server.log`）。
- 提交前三件套：`make a0`、`make genui-proof`、`make docs-check`。

## 实现落点

| 范围 | 代码 |
| --- | --- |
| 共享契约（定义/注册表/编译/版本库/快照/意图/确认/审批 CAS/交接票据/结果） | `internal/genui`、`internal/platform/migrate/sql/0010_genui.up.sql`、`0011_mcp_apps.up.sql` |
| Headless 入口 | `internal/api/genui.go`（`/v1/genui/*`）、`internal/cli/cli.go`（`acp genui ...`） |
| 审批版本化裁决 | `internal/approval-service/service.go`（`version`、`decision_key`、`expected_version`） |
| 终端动态渲染与安全退化 | `internal/tui`（定义驱动工作台、Caps、转义、宽度、稳定 ID 选择） |
| MCP Apps 桥接（L1/L3 与 L2 显式交接提示） | `internal/mcpapps`、`internal/tui`（`--result`） |

## 结果

| 编号 | 判据 | 实测 |
| --- | --- | --- |
| TU01 | 同一二进制加载“会话与审批”“异常排查”；首屏/导航/分区/主题/动作随定义改变；恢复旧版不重做任务 | PASS：两模板帧不同；发布 rev1→rev2→回滚生成 rev3，渲染旧首页，回合数不变 |
| TU02 | 两端读同一份定义与数据快照；操作名/资源 ID/规范化参数/版本一致；受限终端只减少动作 | PASS：TUI 编译摘要 == 服务端发布摘要；`--project` 与快照逐项一致；非交互投影为空 |
| TU03 | 宽/窄/无色/非交互切换；表格转列表；图表保留数值与单位；重排/重连零写入 | PASS：窄屏 40 列内列表化；无 ANSI/Unicode 泄漏；图表 `1 个`；重排前后 turns/approvals 不变 |
| TU04 | 半截语法、未知组件、控制字符、伪造快捷键；无未授权动作/原始转义/隐式浏览器；键盘返回可信工作台 | PASS：非法定义 422 拒绝；ESC/OSC/bidi 可见转义；PTY `3` 切页 `q` 正常退出 |
| TU05 | 有结构化结果本地展示，否则安全摘要；仅应用资源明确不可显示；无适配器/浏览器不阻塞其他任务 | PASS：L1 structured / text / 明确不可显示；随后工作台正常渲染 |
| TU06 | 网页批准 + 终端 CLI 拒绝（两种顺序）、不同幂等键、超时重试、权限撤销；只有一个决定生效 | PASS：CAS 版本化裁决仅一次生效；未确认风险动作 412；同意图重放返回原回执；缺 scope 403、撤销后 401 |
| TU07 | 显式浏览器交接；不同账户/过期/换会话/重复兑换/取消均拒绝；合法打开只挂载原结果 | PASS：票据绑定 scope/call/version/host；五种拒绝均为 412/403；兑换返回原结果且 `implicit_approval=false`、`tool_reinvoked=false` |
| TU08 | 已登记应用按版本映射终端原生组件；版本未知/签名不符退 L1；适配器不执行应用脚本 | PASS：`acme.incident@2` 正确签名映射 `errors: 7 次`；错签名/未知版本退 L1；`<script>` 不出现 |

## 边界与未解决风险

- **WebUI 动态渲染不在本分支。** 设计方 codex 裁决采用 B：WebUI 以 `lane/webui-openui`（React/OpenUI 重写）为基线由另一条线集成。本分支提供共享协议（`/v1/genui/*`：注册表、模板、工作台版本、快照、意图、结果、交接）与终端侧实现；TU02 的“另一端”当前以服务端发布摘要 + 共享投影公式对齐，React 端联调与浏览器 G01–G08 属跨端集成验收待办。
- **L2 浏览器侧兑换 UI** 未在本分支；服务端原子校验/消费与各类拒绝已真机验证。
- **L3 适配器**仅内置 `acme.incident@2` 示例；注册表按 `(app_id, version, signature)` 匹配。
- 未测量真实模型调用计数；已验证的只读路径（模板、查询、渲染、重排、重连、投影）不产生任何写入，服务端亦无模型依赖。

## 阶段二补充（WebUI ↔ TUI 跨端，真机取证）

`run_crossend.py` 构建真实 Go 二进制与 `webui/dist`，启动多租户 `acp-prod`，经同源反向代理驱动真实 Chrome（Playwright）：

| 项 | 判据 | 实测 |
| --- | --- | --- |
| G01 | 同一构建包内切换模板，首页/导航/分区/主题/动作同时改变 | PASS：`sessions-approvals` ↔ `incident-triage`，DOM 断言 + 截图 `g01-*.png` |
| TU02 | 真实浏览器与真实 `acp-tui` 对同一份定义+快照投影出相同意图 | PASS：浏览器 `data-projection` 与 `acp-tui --project`（PTY）逐项相等（operation/resource_id/expected_version/canonical_args） |
| TU06 | 浏览器经可信动作条批准 vs 终端 CLI/网关拒绝，两种顺序、不同键、重放 | PASS：确认框显示真实资源/参数/期望版本；先批后拒 exit 5；先拒后批 412 并在界面呈现；权威状态 version=1 唯一决定；同意图重放 `replayed=true` |
| TU07 | 浏览器侧一次性票据兑换与拒绝路径 | PASS：加载不自动兑换；显式点击挂载原结果（只读/无隐式审批/无重调工具）；重复/取消/过期均显示拒绝原因；不产生新任务或审批 |
| G03/G07 | 移动端重排只读、无横向溢出、键盘可达可信控件 | PASS：390px 重排 0 业务写入；溢出 0px；可信控件可聚焦 |
| G04 | 重复提交不二次生效 | PASS：同意图重放返回原回执，审批版本保持 1 |
| G05 | 刷新恢复结构并重新取数 | PASS：重载后主题/首页一致且 `genui query` 计数增加 |
| G06 | 租户 B 看不到租户 A 的审批/意图 | PASS：浏览器切换 token 后投影为空且无租户 A 行 |
| 持久化 | 服务重启后工作台修订、意图回执、审批决定、票据状态保留 | PASS：修订 1 与陈旧 base 409、回执 `replayed=true`、审批 approved/denied v1、已用票据仍 412、未用票据仍可兑换 |
| 审计 | 动作与审批（含拒绝）留审计且可按租户对账 | PASS：`genui.intent.submit`、`approval.decide`（approved/denied/rejected，含 decision_key 与 expected_version）、`genui.handoff.issue/redeem`；租户 B 审计看不到租户 A 行 |
| A3-3 | 第三方适配器不重编译即可注册，签名不符退 L1，不执行脚本 | PASS：`--adapters` 与 `ACP_PROD_GENUI_ADAPTERS` 均生效；错签名退 L1；`<script>` 不出现 |
| TU07 版本绑定 | 结果升版后旧票据拒绝 | PASS（Go 测试 `TestHandoffTicketRejectsResultVersionChange` + 真机兑换校验） |

用量采集与成本（lane/usage-real）：`ports.Usage` 增加 `Reported`/`CachedInputTokens`/`ContextUsed`/`ContextSize`，supervisor 用指针解析 `session/prompt` 的 `usage`（缺失=未上报，非 0），`usage_update` 的上下文占用单独记录；`usage_record` 迁移 0013 增加 `tokens_reported`/`cached_input_tokens`/`context_tokens`/`context_reported`/`model`/`provider`；`/v1/usage` 返回来源与 `cost_status`（`ok|unreported_tokens|no_pricing|invalid_pricing`）、`cost_usd`（不可计算为 null），价格表 `config/pricing.json` 或 `ACP_PROD_PRICING_JSON`（含 currency/source/fetched_at 校验，非法降级不崩）；测试覆盖 fake agent 上报→按价目表计价并对账、不上报→unreported 且 DB `tokens_reported=0`、错价目表→invalid_pricing 且无金额。阶段 D+（lane/genui-g08b，基于 d3dee41）：新增 measure_g08_real.py（真实 pi-acp 一轮对话 + GenUI 读路径零模型调用/令牌证明，模板编译渲染与模型生成分开计量，provider/model 从本机 pi 配置读取）与 measure_g08_scale.py（1000 休眠 agent + 20 触发器：创建 202ms、DB 1.18MB、冷启动 103.8ms、重启前后 turn/usage tokens/genui_workbench 均为 0，证明不预生成工作台）；货币成本因未获取公开单价且 agent 未上报令牌 → 未触发/不给货币结论。第九轮复核修复（lane/genui-g08）：G08 计时口径改为两侧同结构（可比 5 项：首次渲染、进入审批视图、重载恢复、390px 重排、批准审批；基线无刷新控件故纯刷新仅作信息项），N=16，重跑后连续三次判定「达标（样本内）」（GenUI P95 184–187ms vs 基线 199–207ms）；`GET /v1/genui/results/{call_id}` 与 `POST .../app-ticket` 追加要求 `sessions:read`（仅 genui:read 返回 403 insufficient_scope，结果信封含业务输出）；`check_traceability.py` 否定窗口按分句符截断并加两条同行「否定+正向声明」自检反例；工作台在 `approval.*`/`escalation.*` 事件时自动刷新当前页快照（150ms 去抖），其它事件仍靠 resync/显式刷新（user-guide 已注明）；efficiency-report §6 样本量由脚本按 env.reps 生成。第八轮复核修复（lane/genui-g08）：app-view 拒绝审计改为事务外写入完整租户作用域行（ws/eid/call id/reason 保留 `used_or_expired`/`result_changed_or_missing`/`unknown_ticket`，`/v1/audit?action=genui.app.view` 可区分 served/rejected）；`HEAD /app-view/{ticket}` 改为 `PeekAppView` 探测不消费；user-guide 反向代理说明补齐 `/app-view/` 与 `/hooks/` 转发；`/v1/genui/query` 增加按 `QuerySpec.Scope` 的逐查询鉴权（越权 403 insufficient_scope）；traceability acceptance-claims 检查识别否定语境（不得/不可/不能/禁止…已验收）并加自检反例；G08 性能优化（按页懒加载快照 + 并行查询 + 内置模板结构 sessionStorage 缓存 + resync 去抖）后 P95 稳定低于三栏基线（连续三次达标样本，如 219ms vs 266ms、218ms vs 277ms、210ms vs 276ms）。阶段 D（G08 效率/质量/成本实测 · lane/genui-g08）：新增固定任务集测量脚本 features/genui/acceptance/measure_g08.py + 浏览器测量脚本 measure_g08_browser.cjs，输出 features/genui/efficiency-report.md 与 .verify/acp-prod/<ts>-g08/g08-measurement.json；测量真实 Chrome + 真实 app tui 的首次生成/缓存命中/纯数据刷新、模型调用（turn 表增量=0）/令牌(0)/写入/人工干预/P50/P95/按期率/DB 增量/单位成本，并与三栏基线（`/`、`/inbox/approvals`）6 项可比任务对照；本次样本判定为「未达标」（通过率/按期率/单位成本与基线持平，但合并可比样本交互 P95 367ms > 基线 286ms，主要来自工作台重载恢复与多快照渲染），报告已如实列出原因与改进方向；同时把工作台快照刷新改为并行查询以降低首屏/刷新/重载延迟。阶段 C 同时修掉第六轮 3 个观察项：scripts/build-app.sh 保留 app/webui/dist/.gitkeep；user-guide 去掉重复的 `app tui` 行；`app tui` 错误前缀改为 `app tui:`（internal/tui.RunCLIAs）。阶段 C（G10 MCP Apps 隔离宿主 · lane/genui-g10）：新增 `PUT /v1/genui/results/{call}` 的 `app_html`（≤64KB，需 `app_ref`）、`POST /v1/genui/results/{call}/app-ticket`（`genui:read`，一次性/短时 60s 默认、最长 120s、按票据哈希存储）、`GET /app-view/{ticket}`（免 Bearer、一次性消费、过期/重放/版本变化/未知 404、CSP `sandbox allow-scripts` 无 `allow-same-origin` + `default-src 'none'` + `connect-src 'none'` + `no-store`），签发与消费（含拒绝）写审计 `genui.app.ticket`/`genui.app.view`；WebUI 新增 `/mcp-app?call=<id>` 隔离宿主视图（显式打开、iframe `sandbox="allow-scripts"` 无 same-origin、不传 token、白名单 postMessage、忽略并记录伪造消息、可信操作区在 iframe 外、`?cap=off`/`?noiframe=1` 回退 L1）。真机断言（run_crossend G10 + browser_crossend）：恶意样本（尝试读父页 document/cookie/localStorage、fetch /v1、伪造 approval.decide/acp:result、改写父页 DOM）全部失败并被记录，iframe 内 `origin=null`、parent/storage 抛 SecurityError、cookie 空、fetch 被 CSP 阻断；父页 DOM/URL/审批不变、无隐式票据或审批请求；app-view 响应头与一次性票据由真机 HTTP 断言。

阶段 B（G09 团队模板 · lane/genui-g09）：导出端点 `GET /v1/genui/workbench/{wb}/export` 与 CLI `acp genui export` 只输出 `{format: acp-genui-template, schema, digest, definition}`（definition 仅 8 个结构/符号键，无租户/凭据/业务结果/操作者/时间）；导入 `POST .../import` 与 CLI `acp genui import` 按接收方 scope 重绑（移除无权限动作/查询并把引用节点降级为只读文本，返回 `rebound` 报告），符号未知或编译失败整单 422 不部分生效；并发编辑复用 base CAS，冲突 409 problem+json 带 `current_revision`/`current_digest`/字段级 `diff`，重试路径为载入当前修订后以新 base 重试；WebUI 编辑面板新增导出/导入按钮与冲突差异面板。真机断言（run_crossend G09）：导出无泄漏、B 导入只见 B 数据、受限 scope 的 C 显式降级、两成员并发编辑 409+diff 且重试成功、导出方工作台不受影响、B 不能导出 A 的工作台。

阶段 A 追加：`app` 单二进制补齐 `app tui`（复用 internal/tui.RunCLI，参数与 acp-tui 一致）与 `app mcp`（复用 internal/mcpbridge，stdio/--http，stdout 仅 JSON-RPC，token 取 ACP_PROD_MCP_TOKEN/ACP_PROD_TOKEN）；`go build ./app` 默认内嵌 `app/webui/dist`（干净检出仅 .gitkeep 时 Available=false 且 serve 报明确下一步，doctor 显示 ui embedded 与 tui/mcp 可用性）；真机断言 `app tui --once` 渲染共享工作台、`app doctor` 状态、`app mcp` stdio 纯 JSON-RPC 与 tools/list。阶段 A（未触发项补齐 · lane/genui-remaining）：G03 排序/筛选/分页控件（WebUI 表格/列表本地筛选、排序、分页，组件测试断言请求数与写入数不变；TUI `n`/`p` 本地翻页，测试断言查询调用数不变且无写入/无决定）；观察项：409 冲突 problem `type=https://acp.prod/errors/revision_conflict`、`title=Conflict`；confirm 交叉校验 `resource_id` 与 `args.approval_id`（不一致即 422）；未知 query 名称改为 `400 invalid_request`。

flaky 门禁修复：`internal/webhook-matcher/concurrency_test.go` 的 `TestA2_4_ConcurrentIngressNoLossNoDuplicate` 不再用墙钟 p99<100ms 作门禁（p50/p99 仅作日志基准；仅 `ACP_TEST_PERF=1` 显式开启才断言 100ms 设计目标）；“202 路径不被注入阻塞”改为语义证据 `TestA2_4_AcceptedPathDoesNotWaitForInjection`（阻塞注入器：202 返回时注入仍未完成，放行后 1 请求 == 1 delivery == 1 注入）。负载下（8 个 CPU 忙循环）`-count=5` 通过、`make a0` 通过；故意注入“重复注入”与“丢失注入”两种变异分别被断言捕获（injections=2000/0 want 1000）。两处观察项：工作台 409 冲突改为 `application/problem+json`；`POST /v1/genui/intents/confirm` 缺字段/未知 operation 统一为 `400 invalid_request`（坏枚举仍 `422 validation_failed`，契约测试未破）。

第三轮独立验收（47177f8）剩余 1 项失败 + 待补错误码映射已修复：G05 编辑面板发布成功后 URL 写入 `?workbench=<name>`（回滚同理），侧栏导航回默认模板、F5 重载仍渲染已发布工作台（组件测试覆盖）；`writeProblem` 在 `HTTPStatus<=0` 时按 `contracts/error-catalog.md` 的 code→status 表映射（未知 code 才 500 并记日志），缺必填字段/坏枚举改为 `400 invalid_request`，`POST /v1/approvals` 缺 `session_id` 返回 400（服务层测试 + 表驱动 API 测试 + 真机断言）。

第二轮独立验收（18a102a）提出的 4 项失败 + 2 个缺口也已修复：G02 服务端 409 带 `current_revision`/`current_digest`/字段级 `diff` 且 WebUI 增加编辑/发布/冲突差异/回滚 UI 与组件测试；G05 `/workbench` 响应 search 变化回到安全默认模板；G07 表格/列表行 `tabIndex` + ↑/↓/Enter 键盘选择；TU02 WebUI 投影补 `intent_id`（与 Go/TUI 逐字段一致，跨端脚本已按含 `intent_id` 比对）；`GET /v1/approvals/{id}`（`approvals:read` + 作用域校验 + 跨租户 404 + CLI `approvals get` + 测试与文档）；`POST /v1/genui/intents/confirm` 对跨租户审批 id 返回 404。

独立验收（阶段一）提出的 8 项修复落在本分支：PTY 假绿、TUI raw/cbreak 单键与退出恢复、真实终端宽度与页脚命令折行、审批审计内容（决定/decision_key/expected_version）、拒绝留审计、票据版本校验、用户向文档 [user-guide.md](user-guide.md)、移除已提交的 `acp-tui` 并 gitignore。

### 仍为边界/未覆盖（诚实标注）

- **G02 并发编辑**：服务端版本 CAS 已测（陈旧 base 409）；WebUI 侧冲突差异预览与并发编辑流程未做界面级测试。
- **G08 效率/质量/成本**：未做固定任务集对比与成本测量，仅验证只读路径无模型调用与无业务写入；不得据此宣称 T08 通过。
- **G09 团队模板**：未实现（模板导出/跨账户重绑定）。
- **G10 MCP Apps 隔离宿主**：WebUI 侧未嵌入第三方 HTML 沙箱宿主；L1/L3 终端侧与 L2 显式交接已实现。
- **设计文件状态**：`features/genui/*.md` 仍保留“状态为设计提案”措辞（设计方 codex 负责定稿标注）；本分支只补了「权威需求来源」头与机检脚本。
- 独立验收结论以验收方/owner 为准；本文件是实施方证据，不是验收结论。
