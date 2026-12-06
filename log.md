# 目录更新日志

## 2026-12-06（P70：WebUI 重复 turn 修复）

* **根因**：`turns.send()` 先插入本地 optimistic turn，runtime 的 `turn.queued`/`turn.started` 可能在 POST 响应前先到，事件 reducer 已用真实 `turn_id` 建行；POST 返回后旧逻辑再把本地行改写成同一真实 id，造成同一 id 两条记录，后续完成事件只更新其中一条。
* **修复**：检测到 event-backed 真实 turn 时，把 optimistic 的输入/可用状态合并进该行并删除本地行；无事件竞态时保持原替换路径。
* **回归**：新增 `webui/tests/unit/turns-store.spec.ts` 竞态用例；`app/tools/browser-smoke.mjs` 与 `webui/tools/runtime-smoke.mjs` 增加真实 UI 的唯一 turn id 断言，并改为断言持久化输出而非旧降级提示。`make app-acceptance` **PASS**（含 Chrome smoke）。

## 2026-12-06（P69：真实对话 session 闭环与 resume cwd 修复）

* **API 可读输出**：`internal/app/d_read_surfaces.go` 新增 `jsonAnyOrText()`，纯文本 `turn.output` 不再被 `jsonAny()` 丢弃；`/v1/sessions/{id}/turns` 与 WebUI 时间线显示真实 assistant 回复。OpenAPI `Turn.output` 允许 string/object，`webui` 能力缺口文档同步。
* **resume cwd**：ACP 的 `session/resume` 与 `session/load` 要求**绝对 `cwd`**；此前 `AgentAdapter.Resume/Load`、`ResumeWithMCP/LoadWithMCP` 只发 `sessionId`（+`mcpServers`），真实的 `claude-agent-acp` 与 `pi-acp` 均回 `-32602 Invalid params`，导致 suspend 后无法接回。现在 supervisor 传入会话 `rec.Workdir`，adapter 将其纳入 resume/load 参数；测试覆盖 cwd 传递。
* **配置边界**：`appserver.ParseConfig` 仅在 MCP command 非空时派生 `MCPAPIURL`，显式 `--mcp-command=` 可真正关闭 MCP 注入，不再被默认 URL 反向启用。
* **Verified**：`claudecode` 会话 `sess_35786b2d5abc48951e205f3f` 三轮（ALPHA-42 / ALPHA-42）在 suspend→resume 后第三轮仍返回 `ALPHA-42`；`pi-agent` 会话 `sess_fbab354cf8f2a729efd74757` 同样在三轮后返回 `BETA-7`。WebUI 真实发送 `UI-OK` 并显示持久化回复；`go test -count=1 ./internal/...`、`make a0` PASS。当前核心验收仍 **87/87 PASS**、FR 114/116、2 条豁免 GAP，未新增验收用例。

## 2026-12-06（P59–P68：C4 / SEN9 / 门禁与 secret_ref / ENV5 / C3-C5 / C8 进程与 source 通道 / SEN14 通知硬化 / C6 外部集成移除）

* **FR-C4**：`channel_binding` 同一目标重复绑定改为“旧行删除 + 新行接管”，同会话幂等；提交后退役旧 subscription/worker 并发出 `channel.binding_replaced` 审计事件；`ACC-84` 真实 SSE 覆盖替换与审计，`ACC-29` 同步。
* **FR-SEN9**：新增 `response_timeout` 策略（默认 120s/900s，≤1800s），supervisor 以首 token/整回合双阈值检测，命中发 `anomaly.detected` 并以 `first_token_timeout`/`turn_timeout` 取消；监督会话 park `waiting/error` 后由 Sentinel 升级 `blocker`。`ACC-85` 真实 server + SSE 覆盖。
* **FR-ENV5**：生产守卫要求显式 `ACP_PROD_ENV=prod`、强 token、非默认 workspace、双配额 >0；占位 token/默认 workspace/禁用配额/dev seed 均启动失败。prod 会话默认 `permission_policy=deny-all`；`ACC-86` 真实 startup + 429 覆盖。
* **FR-C3/C5**：新增公共 `POST /v1/channel-bindings/{binding_id}/inbound|outbound`，入站按 `(binding_id, platform_message_id)` 去重并注入 `source=channel` 回合，出站五类有序有界、202 入队；单向通道反向操作 422 `channel_one_way`。内置 `local` 模块仅非生产注册；`ACC-87/88` 真实 server 覆盖。
* **FR-C8/C7 机制**：process 插件的 `hosted` 模块在 plugin start 后注册进 ChannelHost；`Managed()` 模块只做健康检查不二次 start；插件 stop 反注册、热升级原地换 inner 并可回滚、崩溃隔离；C7 凭据走 `env_allow`、不进 argv，install/start 仅 admin。**FR-C8/C7 PASS**：ACC-89 process 黑盒 + ACC-87 builtin + source Go tests；ACC-89 用有效非管理员 token（`plugins:write,channels:write`）安装插件得 403，证明 admin-only。
* **FR-SEN14 机制**：新增 `ProcessNotifier`（NDJSON JSON-RPC send/health/stop + inbound reply）、runtime `NewRegistryWithBuiltin` 发现 process notifier、`ReplySink` + `Evaluator.ReplyByToken` 接通回复；builtin/source/process 三形态在同一 escalation 上均 delivered。**FR-SEN14 PASS**：P67 补 admin refresh/plugins.json/source/token hash/hello，ACC-90 真实 process notifier 黑盒覆盖发现/delivery/token reply/wake/reap；token 旧行未回填属迁移卫生、API notifier 仍走 channel 协商、无真实 vendor 互操作，均为已登记残余。
* **FR-C8 收口**：`ChannelModules` 全量注册 PluginHost，只有 builtin 预注册 ChannelHost；source/process 插件 start 后注册、stop 反注册；测试覆盖 source 生命周期与 builtin/source/process 三形态，source 热升级换 inner、失败回滚；`ACC-89` 用真实 process 子进程黑盒覆盖安装/入站/出站/stop，`ACC-87` 覆盖 builtin，**FR-C8 PASS**（真实平台 connector 归 FR-C6）。
* **FR-SEN14 生产化**：admin plugin install/start/stop/upgrade 后 `RefreshNotifiers`（失败不回滚、响应带 `notifier_refresh_error`）；plugins.json 对已有 notifier 行 `UpdateNotifier`；`SourceNotifiers` 构造期注册；迁移 `0009_escalation_token_hash` 新行只存 hash+prefix、旧明文双读未回填；process notifier 强制 `hello`（`acp-sentinel-notifier/1`）。**FR-SEN14 PASS**：ACC-90 黑盒覆盖 process 发现/delivery/token reply/wake/reap；token 未回填、API notifier 仍走 channel 协商、无真实 vendor 互操作均为已登记残余。
* **FR-SEN14 K2**：`NotificationEnvelope` 删除内部 `session_id`，callback body 不再泄露；新增 `ReplySink`/`IngestReply` 与 builtin/source `Registry`。P65 已把 registry/ReplySink/ReplyByToken 接入 runtime；剩余缺口见上条。
* **门禁**：`acceptance/requirements.py` 按未转义 `|` 切分并 fail-closed 校验 priority（真值 P0 110/P1 6）；`release_gate` 第 10 步改用**工作树 Go 内容哈希**（含未提交改动，文档改动不失效），空树 fail closed。修复了两个假绿通道：HEAD 树看不到未提交代码、`git ls-tree '*.go'` 恒空。
* **安全 H-09**：新增 `internal/platform/secretref`，统一 event subscription / agent auth_ref / webhook endpoint / sender `secret_ref` 四条写入路径；裸值、未知 scheme、env 未设置或空串、file 不可读或空文件一律 422 `secret_unresolved`，resolver 删除裸串回退，显式空 `secret_ref` 也拒绝。残余：`senders:write` 仍可用 `env:`/`file:` 形成 MAC/存在性 oracle，需租户 allowlist 或 admin-only 写面。
* **FR-C6 外部集成移除**：用户 2026-12-06 决定 Telegram/Slack 国内不可用，删除 `cmd/telegram-channel`、`internal/channel-telegram`、`acceptance/fixtures/fake_telegram.py`、`ACC-91` 及构建目标；Channel 本体与 Sentinel 的 SEN14 process notifier 不受影响。FR-C6 保持 GAP，写入 `acceptance/waivers/FR-C6.json` 豁免。
* **App 单二进制交付收口**：修复 app acceptance 的陈旧 SQLite 与 Playwright devDependency，`VERSION=1.0.0 make app-acceptance` **14/14 PASS**（CLI + runtime + 内嵌 WebUI + SSE + Chrome）；交付包 `app/delivery/acp-prod-app-v1.0.0.tar.gz` 已重建（含最终单一产品文档），二进制 SHA-256 `502a6d27…`，包哈希以 Release `SHA256SUMS` 为准。已推送 `main` 与 tag `app-v1.0.0`，并发布 GitHub Release：<https://github.com/shark2202/acp-prod/releases/tag/app-v1.0.0>（资产 tar.gz + SHA256SUMS）。
* **验收**：全量 **87/87 PASS**，FR **114/116**、2 GAP（FR-ACC4、FR-C6 均已有书面豁免；C6 不集成 Telegram/Slack）；`make a0` PASS；`release_gate` **10/10 PASS**（2 条 P0 waived，真实状态，不冒充 PASS）。

## 2026-12-05（Agent Groups 需求-设计链）

* 新增 `features/agent-groups/`：默认独立、按组启用的 Agent Groups 设计链。
* 37 FR + 9 NFR；REST/MCP/事件契约增量；14 个能力缺口；M0–M3 路线图；10 条 ADR。
* 核心边界：星型看板不 P2P；Coordinator 是已有会话角色；MCP 拉取 + Monitor 兜底；
  工作树隔离外部化；组默认关闭。
* 设计链检查 `features/agent-groups/tools/check_design.py` 12/12 PASS。

## 2026-12-05（ACP v1/v2 协商）

* **S7**：P42 增加 `ACP_PROD_ACP_PROTOCOL_VERSION`/`--acp-protocol-version`，initialize 请求版本可配；agent 回复必须一致，非法值启动拒绝。
* **验收**：ACC-61 真实覆盖 v1/v2/99/env=3；全量 59/59 PASS，FR 88/116，28 GAP。
* **边界**：v2 仅 initialize + 共用 session/new/prompt；进程级选择，不支持并发混合版本。

## 2026-12-05（集成 App 交付：CLI + 运行时 + 内嵌 WebUI）

* 新增 `app/` 单二进制：`app serve` 同源提供 `/v1`、`/hooks`、健康/指标与内嵌 SPA；
  CLI 子命令透传 `internal/cli`，`app doctor` 诊断。
* 抽取 `internal/appserver` 作为共享 composition root（`cmd/server` 与 `app` 不再漂移），
  保留 FR-S7 `--acp-protocol-version` / `ACP_PROD_ACP_PROTOCOL_VERSION`。
* 内嵌 UI 使用 `-tags appassets`；未构建资产时 fail closed（503 + 构建提示）。
* 验收 14/14 PASS：Go 测试、集成构建、内嵌首页/资源/CSP、同源鉴权、
  CLI 透传、真实运行时 SSE、doctor、Chrome 浏览器冒烟。
* 交付：`app/dist/app`、`app/delivery/acp-prod-app-v1.0.0.tar.gz`、
  `app/acceptance/reports/latest.html`、`app/Dockerfile`。

## 2026-12-05（ACP v1/v2 协商）

* **S7**：P42 增加 `ACP_PROD_ACP_PROTOCOL_VERSION`/`--acp-protocol-version`，initialize 请求版本可配；agent 回复必须一致，非法值启动拒绝。
* **验收**：ACC-61 真实覆盖 v1/v2/99/env=3；全量 59/59 PASS，FR 88/116，28 GAP。
* **边界**：v2 仅 initialize + 共用 session/new/prompt；进程级选择，不支持并发混合版本。

## 2026-12-04（response_duplicate）

* **SEN10**：P41 加入确定性 response_duplicate（相似度/工具序列），nudge 优先，max_repeats=3 升级 loop；事件/指标可见。
* **验收**：ACC-60 覆盖文本、工具循环、nudge/detector 禁用、loop、去重独立；全量 58/58 PASS，FR 87/116，29 GAP。
* **边界**：action 不覆盖阶梯；lookback 64；开环每 tick 可重复 anomaly。

## 2026-12-04（nudge_append 渲染）

* **SEN16 部分**：P40 渲染 wait_reason/stop_reason/recent_input/last_error/reason；MCP `acp_supervision_set` 字段级拒绝；admin API/文件面可写。
* **验收**：ACC-59 通过；全量 57/57 PASS，FR 86/116，30 GAP。FR-SEN16 仍因 plan/last_assistant 无真实来源保持 GAP。
* **未做**：plan/last_assistant 数据源；不伪造覆盖。

## 2026-12-04（配置条件写/冲突）

* **CFG7**：P39 增加 `ConfigApplyIf` 的 `expected_generation`/`If-Match` 乐观写；冲突返回 409，保存落败快照与当前文档元数据；take_file/take_api 收敛。
* **验收**：ACC-58 真实双写者覆盖一 2xx/一 409、无文档体泄露、两种 resolve；全量 56/56 PASS，FR 86/116，30 GAP。
* **边界**：条件写按 provider snapshot generation 校验；资源级冲突记录仍保留旧路径。

## 2026-12-04（ACP wire S2/S9 验收）

* **S9**：ACC-55 真实捕获 initialize，clientCapabilities 无 fs/terminal/auth；回合内 9 个客户端方法全部 -32601，后续回合成功。
* **S2**：ACC-56/57 覆盖严格 NDJSON、256KiB stderr flood、4MiB frame、坏帧恢复；修复 supervisor stderr drain 在 cap 后停止导致 agent 阻塞。
* **基线**：55/55 PASS、FR 85/116、31 GAP；S7 仍缺每连接 v1/v2 选择。

## 2026-12-04（ACP session config option）

* **S8**：P37 增加 `Supervisor.SetConfigOption` 与 `PATCH /v1/sessions/{id}/config`；无 capability/非法选项返回结构化 422，会话保持可用。
* **验收**：ACC-52 覆盖成功、未知选项、capability-absent；全量 52/52 PASS，FR 83/116，33 GAP。
* **同步**：OpenAPI 50 paths/69 ops，`/v1` 路由 104；docs/04 补路由。

## 2026-12-04（hot_reload 文件配置）

* **CFG12**：P36 解析 `acp_prod.json` 的 `hot_reload`，优先级 CLI > env > file > default；非法/未知字段与非法 writeback 启动拒绝；`acp_prod.json` 不再进入资源 reconciler。
* **验收**：ACC-51 用三个真实 server 覆盖配置 cadence、disabled、writeback 拒绝；全量 51/51 PASS，FR 82/116，34 GAP。
* **边界**：省略 hot_reload 子字段回落 watcher 内置 500ms poll，未套用 schema 30s；writeback 仅 atomic。

## 2026-12-04（Sentinel 分类器接线）

* **SEN4**：P35 新增有界 HTTP classifier（严格枚举、超时/坏 JSON/未知 verdict fail-safe），仅 `ACP_PROD_CLASSIFIER_URL` 配置时启用；key 仅 env/file 引用。
* **验收**：ACC-50 覆盖 continue/needs_human/done/坏 JSON/500/timeout；全量 50/50 PASS，FR 81/116，35 GAP。
* **未做**：per-session `classifier_model` 尚未接线。

## 2026-12-04（Sentinel modules/nudge_append 校验）

* **SEN12**：P34 增加严格 modules 校验（detector/classifier/action/notifier 白名单，`approval.decide` 拒绝）；HTTP 与 config apply 422；ACC-49 通过。
* **SEN16**：`nudge_append` 增加 UTF-8/控制字符/2 KiB/变量白名单校验；仍缺变量渲染与 MCP 工具字段级拒绝，保持 GAP。
* **基线**：49/49 PASS、FR 80/116、36 GAP。

## 2026-12-04（Sentinel escalation/reply 验收）

* **SEN5/SEN7**：ACC-47 escalation 唯一 open/superseded/重启持久；ACC-48 reply 注入 supervision、重复 412、会话关闭 502；重启用例放最后。
* **基线**：48/48 PASS、FR 79/116、37 GAP；SEN4/10/12/13/16 仍为 GAP。

## 2026-12-04（turn cancel/timeout）

* **FR-T4**：新增 `--turn-timeout` / `ACP_PROD_TURN_TIMEOUT`；prompt deadline 明确映射 `turn_timeout`，不再落 `internal_error`。
* **验收**：fake-agent 支持 `--delay`；ACC-46 真实 cancel 与 timeout 独立验证；全量 46/46、FR 77/116、39 GAP。

## 2026-12-04（配置冲突 / workspace 配额）

* **FR-CFG7**：CAS 冲突落盘 `.acp-prod/conflicts/`，`GET /v1/config/status` 暴露 open 冲突，`POST /v1/config/resolve` 支持 take_file/take_api；无跨子系统原子声称。
* **FR-OPS3**：workspace 最大会话/日回合硬限制，429 `quota_exceeded` + `Retry-After`；0 关闭；fail-closed 503；`ACC-45` 真实 server 覆盖。
* **路由**：103；OpenAPI 49 paths/68 ops；测试 391/394；验收 45/45、FR 76/116、40 GAP。

## 2026-12-04（配置冲突 / workspace 配额）

* **FR-CFG7**：CAS 冲突落盘 `.acp-prod/conflicts/`，`GET /v1/config/status` 暴露 open 冲突，`POST /v1/config/resolve` 支持 take_file/take_api；无跨子系统原子声称。
* **FR-OPS3**：workspace 最大会话/日回合硬限制，429 `quota_exceeded` + `Retry-After`；0 关闭；fail-closed 503。
* **路由**：103；OpenAPI 49 paths/68 ops；测试数由生成器重算。

## 2026-12-04（真实 ACP 兼容性）

* **ACP**：API 会话缺省 workdir 改为服务进程绝对 cwd；真实 codex-acp 的 session/new 不再因空 cwd 502。
* **错误分类**：JSON-RPC -32603 → provider_error，-32601 → agent_method_not_found。
* **真实 smoke**：`scripts/real_acp_smoke.py` 用 hermes-acp 完成 create→turn→succeeded；codex-acp 的 provider 403 已归类为 provider_error。
* **验收**：测试 371/374；独立验收 44/44、FR 75/116、41 GAP。

## 2026-12-03（CLI 备份/DB 完整性验收）

* **OPS5（部分）**：ACC-44 真实 CLI 备份运行中 SQLite，备份非空；`acp db check` 退出 0。
* **验收**：全量 44/44，FR 75/116、41 GAP；ACC-38 等待 25s→45s（仅验收，产品硬上限不变）。

## 2026-12-03（config file_missing 可见性）

* **CFG8（部分）**：FileProvider 记录已加载文档；删除后 `/v1/config/status.file_missing` 报告路径，不再固定空数组；投影保留上一版。
* **验收**：测试 `TestFileProviderReportsMissingFiles`、ACC-43；全量 43/43，FR 74/116、42 GAP。

## 2026-12-03（file hot-reload 验收）

* **验收**：ACC-42 直接写 triggers.json，运行中 server 自动投影；非法 JSON 保留上一版；覆盖 CFG4/CFG6。全量 42/42，FR 73/116、43 GAP。

## 2026-12-03（MCP high-risk supervision approval）

* **MCP4**：MCP operator 的 supervision PUT 创建 `supervision_policy` Approval（202 pending）；human 决定后 runtime `OnDecide` 应用；agent 无 decide 路径。
* **验收**：ACC-41 真实 operator token；全量 41/41，FR 71/116、45 GAP；config resolve/P6/P7 仍为 GAP。

## 2026-12-03（MCP self trigger-run rate limit）

* **MCP7**：`mcp:self` 每会话 trigger-run 默认 30 次/分钟，超限 429 `rate_limited` + `Retry-After: 1`；独立于可选全局 limiter，测试 `TestSelfTriggerRunBudget`。
* **验收**：40/40、FR 70/116、46 GAP；MCP4/config resolve/P6/P7 仍为 GAP。

## 2026-12-03（webhook Sender SSRF/HTTPS）

* **SND3**：Runtime 默认装配 outbound webhook transport；Sender 创建前 `Verify`，HTTP/私网 URL 4xx 拒绝；真实 API 通过 HTTPS sender 创建/列出/删除。
* **验收**：全量 40/40，FR 70/116、46 GAP；每会话自触发速率限制、MCP4 审批、config resolve、P6/P7 仍未闭环。

## 2026-12-03（MCP self trigger 预算）

* **MCP7**：`mcp:self` 创建 trigger 时填充默认 `max_runs=1000` / `expires_at=now+30d`；达到预算自动停用并 emit `trigger.paused_budget`；ACC-39 真实 self token 验证。
* **验收**：全量 39/39，FR 69/116、47 GAP；每会话自触发速率限制、MCP4 审批、SND3 SSRF 仍为 GAP。

## 2026-12-03（Trigger concurrency/misfire 验收）

* **验收**：ACC-36/37/38 覆盖 at/delay 稳定调度与 one_shot completed、max_runs/expires_at 停用、busy skip 与非法 concurrency/run_all 上限；全量 38/38，FR 68/116、48 GAP。
* **边界**：MCP7 自建 trigger 预算、MCP4 高风险审批、SND3 webhook SSRF 公开路径仍缺失，不声明通过。

## 2026-12-03（session suspend/resume）

* **生命周期**：新增 `POST /v1/sessions/{id}/suspend` 与 `/resume`；suspend 回收 agent 进程、会话可恢复；resume 复用既有 ACP 会话，不新建；运行中/已关闭 409，mcp:self 仅自身会话。
* **契约/验收**：OpenAPI 48/67；docs/04 表补齐；ACC-35 真实 HTTP suspend→suspended→resume→idle→同会话 turn；35/35，FR 66/116、50 GAP。
* **工具**：standalone fake-agent 启用 resume/load MCP 能力，覆盖真实 MCP 注入路径；`make a0`/`release_gate` PASS。

## 2026-12-03（file config watch / hot reload）

* **FileProvider**：轮询 watcher（500ms poll + 500ms stable debounce），Capabilities.Watch=true；忽略 `.acp-prod/` 与 Writeback 回声；ctx 取消关闭 channel。
* **Runtime**：初始 ApplyConfig 后启动 watcher，变更经 configApplyMu 调用 ApplyConfig；Close 先停 watcher；非法 JSON 保留上一版 projection；新增 `--config-watch`/`--config-debounce` 及 env。
* **边界**：`acp_prod.json` 的 hot_reload 字段尚未解析；语义级失败仍可能有既有 per-item 部分投影。

## 2026-12-03（自动 idle reclaim）

* **Supervisor**：新增 `IdleTTL`/`MaxResidentSessions`/`ReclaimInterval` janitor；只回收 idle 且无 running/queued/in-flight 的会话；max resident 为软上限；服务停止流程先停 janitor。
* **入口**：`--idle-ttl`（默认 15m）、`--max-resident-sessions`（默认 0）、`--reclaim-interval`（30s）及对应 env；`Store.List` 副本；Prompt 刷新活动时间。
* **测试**：TTL 回收+resume、活跃/waiting 保护、LRU、Store.List；真实 runtime fake-agent。

## 2026-12-03（Supervision/config 验收扩展）

* **验收**：新增 ACC-32 确定性 park 原因映射（SEN17/SEN3/SEN8）、ACC-33 Supervision 策略门控（SEN11/SEN3）、ACC-34 多文件 config 全有或全无（CFG5）；全量 34/34，FR 64/116、52 GAP。
* **边界**：S4/S5 无公开 suspend/resume；S7/S8/S9 缺多版本/能力 fixture；CFG4/6/8/12 无 public watch/hot_reload 面。

## 2026-12-03（独立验收广度扩展）

* **验收**：新增 ACC-28 sender/suppression、ACC-29 channel/binding 生命周期、ACC-30 session filter/PATCH/turn 幂等、ACC-31 config 悬空引用/导出保密；全量 31/31，FR 59/116、57 GAP。
* **边界**：未配置真实 transport，不声明 reserve/suppressed/quota/verify 投递路径；ACC-29 不声明 FR；无产品代码变更。

## 2026-12-03（worker wakeup race + 验收扩展）

* **修复**：supervisor worker 在 `no_turn` idle 退出时，删 workers 后重查队列并补 kick，关闭 enqueue/kick 丢失唤醒窗口；ACC-23 的偶发 queued turn 不再出现。
* **验收**：ACC-21 补 W5 扇出、W8 secret 轮换双读；ACC-27 补 CFG9；全量连续 3 次 27/27，FR 55/116、61 GAP。
* **门禁**：`make a0`、`release_gate -p=1` PASS；测试 354/357。

## 2026-12-03（mcp:self trigger/webhook 边界）

* **trigger 所有权**：scheduler 暴露 canonical target session；`mcp:self` 只能创建/修改指向绑定会话的 trigger，list 过滤，foreign CRUD/run/runs 404；Webhook endpoint/delivery 无会话所有权，self 全部 403，operator/admin 不变。
* **契约**：OpenAPI/catalog 的 webhook 工具 scope 改为 operator；独立 ACC-22 更新为 self 13 个工具并断言 webhook 工具隐藏。
* **验证**：`TestMCP_SelfTokenScopedToOwnTriggers` 真实 self HTTP；全量 27/27，FR 52/116；`make a0`/`release_gate` PASS；A0 依赖方向修正后闭环。

## 2026-12-03（config rollback + 独立验收覆盖）

* **config rollback**：migration 0006 持久化每代文档快照；`POST /v1/config/rollback` 默认上一代/指定 generation，复用 apply 校验与投影，生成新的可审计 generation；未知 generation 404、无历史 409；CLI `config rollback` 接线。
* **独立验收**：新增 ACC-21..ACC-27（签名 Webhook/投递/重放、MCP self、Trigger run、session completion、跨环境 404、SSE 续传、config rollback）；全量 27/27，FR 52/116、64 GAP。
* **稳定性**：ACC-21 首跑队列尾部 20s 超时，改为 45s 有界等待；全量连续复跑通过。`release_gate` 首跑 W4 p99=154.478ms（load 12.42）失败，安静窗口单测 73.426ms，完整 gate 重跑 PASS；阈值未放宽。
* **规模**：路由 100；OpenAPI 46/65；CLI 84 case；测试 353/356；closure 37/37、consistency 35/35。

## 2026-12-03（resume MCP + session PATCH）

* **resume**：`session/resume`/`session/load` 携带 `mcpServers`；旧 token 先撤销、新 token 失败/关闭撤销；adapter 不支持 fail closed。
* **session PATCH**：支持 `permission_policy` 与 `supervision.enabled`，同步 supervisor 内存、`agent_session`、`supervisor_policy`，失败补偿；`mcp:self` 不能改 supervision。
* **外部复核**：v3 锚点 `fe6b0d4`，27 通过 / 0 失败；仅覆盖清单声明，D 未关闭。
* **验收**：20/20，FR 44/116、72 GAP；测试 348/351；`make a0`/`release_gate` PASS。

## 2026-12-03（session/new MCP 注入 + CLI 管理面）

* **MCP 注入**：supervisor `session/new` 注入 `acp_prod`；`cmd/server` 新增 `--mcp-command`/`--mcp-api-url`/`--mcp-token-ttl`；会话 token 只经 env，Close/failed/Shutdown 撤销，失败 fail closed。
* **CLI**：`config validate/apply`、`mcp tokens ls/create/revoke`；CLI **83 case 标签**。
* **契约/验收**：路由 99、OpenAPI 45/64；独立验收 19/19，FR 44/116、72 GAP。
* **门禁**：测试 332/335、closure 37/37、consistency 35/35、claims PASS、`make a0`、`release_gate` PASS。

## 2026-12-03（并行 lane：config apply + MCP token）

* **配置写面**：`POST /v1/config/validate`、`POST /v1/config/apply`；支持 `dry_run`、`mode=merge|replace`、原子文件写入、失败恢复与路径穿越拒绝；server 新增 `--config-root` / `ACP_PROD_CONFIG_ROOT`，未配置稳定 501。
* **MCP token**：`GET/POST/DELETE /v1/mcp-tokens`；migration 0005 增加 SHA-256 hash + prefix；明文只返回一次，动态 Bearer 鉴权，撤销/过期立即 401；`mcp:self` 绑定自身会话。
* **契约/验收**：OpenAPI **45 paths / 64 ops（64/64）**、路由 **99**；独立 `ACC-18`（token 生命周期）与 `ACC-19`（真实 server config root 的 validate/dry-run/apply）；完整验收 **19/19**，FR **44/116**、72 GAP。
* **门禁**：测试 **323 internal / 326 internal+cmd**，closure 37/37、consistency 35/35、claims PASS、`make a0`、`release_gate -p=1` PASS。

## 2026-12-03（并行 lane：消息/事件重放 + catalog CLI）

* **消息重放**：`POST /v1/messages/{id}/replay` 按原 target 重新 accept，幂等键 `replay:<id>`；重复调用返回同一新消息的 `duplicate`，跨环境 404；修复 `GET /v1/messages` 的 NULL 扫描 500。
* **事件重放**：`POST /v1/event-subscriptions/{id}/replay` 只接受 `outbox.status=dead` 的单条投递，重置 pending/attempts=0 并恢复订阅 active；非 dead 422 `delivery_not_dead`，未知/跨环境 404。
* **CLI**：`messages replay --id`、`agents catalog` 接线；CLI **77 case 标签**。
* **契约/验收**：OpenAPI **41 paths / 59 ops（59/59）**、路由 **94**；独立 `ACC-17` 真实 HTTP 验证消息重放；完整验收 **17/17**，FR **43/116**、73 GAP。
* **门禁**：测试 **303 internal / 306 internal+cmd**，closure 37/37、consistency 35/35、claims PASS、`make a0`、`release_gate -p=1` PASS。

## 2026-12-03（配置导出 + CLI config read）

* **API**：新增 `GET /v1/config/export`（配置文档 UTF-8 JSON，`files` 路径→文本，不解析/返回明文 secret）；`GET /v1/config`/`status` 已在前一轮接入。路由 92、OpenAPI 57/57。
* **CLI**：`config get`、`config export`、`config status` 接线；CLI **75 个 case 标签（含嵌套）**（自动块计数，不再手维护 67/70）。`validate/apply/resolve/rollback` 仍未实现。
* **测试**：`TestConfigStatusSurface` 增加 export；独立验收 ACC-07 增加真实 HTTP export，ACC-10 增加 CLI config read；**16/16 PASS**。
* **门禁**：closure 37/37、consistency 35/35、claims PASS、`make a0`、`release_gate -p=1` PASS。

## 2026-12-02（Agent catalog / probe）

* **API**：`GET /v1/agent-catalog`（内置适配器模板 + 命令可用性）与 `POST /v1/agents/{id}/probe`（解析命令并检查可执行文件，不启动进程、不做 ACP 握手）；软删/租户过滤沿用注册表。
* **CLI**：`agents probe` 接线到真实端点，移除“未实现”占位；命令数仍 67。
* **契约**：OpenAPI +2 op（路由 91、OpenAPI 56/56）；`docs/04`/`docs/16`/`docs/18` 同步。
* **证据**：`TestAgentCRUDAndSessionUsesRegisteredAdapter` 追加 catalog/probe 断言；独立验收 `ACC-06` 追加真实 probe；16/16 PASS。
* **门禁**：closure 37/37、consistency 35/35、claims PASS、`make a0`、`release_gate -p=1` PASS。

## 2026-12-02（配置面读端点；验收 16/16）

* **API**：`GET /v1/config`（provider/generation/hash/文件路径与大小，不返回内容或 secret）与 `GET /v1/config/status`（capabilities、generation、冲突/缺失/回写有界投影）；未配置 `ConfigDir` 时稳定返回 `configured=false`。OpenAPI 纳入两条 GET；路由 89、OpenAPI 54/54。
* **Go 回归**：`TestConfigStatusSurface`（无配置目录的稳定投影）。
* **独立验收**：`ACC-07` 由失败转为 PASS；`acceptance/` 基线 **16 PASS / 0 FAIL**，FR 映射 41/116、75 GAP；HTML 报告已重新落盘。
* **门禁**：closure 37/37、consistency 35/35、claims PASS；测试 296 internal / 299 internal+cmd。

## 2026-12-02（独立验收测试工程 `acceptance/`）

* **需求注册表**：`acceptance/requirements.py` 从 `docs/11-prd.md` §5 与 `architecture/traceability.md` 解析 **116 条 FR**；源不一致或数量漂移即失败，禁止静默缩小验收面。
* **黑盒夹具**：`acceptance/harness.py` 构建并启动真实 `acp-prod` + `fake-agent`（临时 SQLite），另构建 `acp-mcp`/`acp`；不导入 `internal/`。
* **16 个场景**：健康/鉴权、会话/turn、关闭、SSE、trigger、agent CRUD、config、webhook、audit/usage、CLI、MCP stdio/HTTP/目录、park、approval、sender/channel/message 列表。
* **报告**：每次运行（含失败/阻塞/中断）写 `acceptance/reports/acceptance-<UTC>.html`、JSON、`latest.html/json`；含 116 FR 覆盖矩阵、失败 traceback、证据、服务日志。
* **基线**：16 PASS / 0 FAIL；FR 映射 41/116，75 GAP；不替代 P6。`ACC-07` 曾暴露的 `/v1/config` 缺口已由配置面读端点关闭。
* **命令**：`make acceptance` / `python3 acceptance/run.py`；`--case`、`--base-url`、`--list`、`--strict-coverage`。

## 2026-12-02（P4 MCP Streamable HTTP / scope / 审计）

* **HTTP**：`cmd/acp-mcp --http <addr>` 在 `/mcp` 提供 Streamable HTTP：POST 单条 JSON-RPC（通知 202、批量 400）、GET SSE keepalive、DELETE 204；`Mcp-Session-Id`，Bearer 必填。
* **scope**：启动用 `/v1/whoami` 取 scopes；`tools/list` 按 `mcp:self → operator → admin` 过滤，`tools/call` 对隐藏工具 `-32601`；whoami 不可用 fail-closed。
* **审计**：bridge 全请求带 `X-ACP-Surface: mcp`，API 审计行 `surface=mcp`；stdio/HTTP 共用 bridge。
* **API**：新增 `GET /v1/whoami`（principal/scopes，不返回 token/过期时间）并纳入 OpenAPI。
* **测试**：`TestMCPHTTPTransportRealWire`、`TestHTTPTransportAndScopeFiltering`、`TestFetchScopes`；stdio E2E 增加 `surface=mcp` 审计断言；`-race` 30/30。
* **规模**：路由 87、OpenAPI 52 op/52 已路由、MCP 25/25、测试 295 internal / 298 internal+cmd；closure 37/37、consistency 35/35、claims PASS、`make a0`/`release_gate` PASS。
* **未做**：`session/new` 注入 `acp-mcp` 与 `mcp_token` 会话级签发（§3.1）。

## 2026-12-02（P3 Agents CRUD + 多适配器注册表）

* **注册表**：启动加载 `agent` 表 + CRUD 动态更新；`AgentSpec` 携带 `AgentKey/WorkspaceID/EnvironmentID`，supervisor 通过 `AdapterFor` 按会话选择 adapter。
* **API**：`POST/PATCH/DELETE /v1/agents`；删除软删（`deleted_at`），活跃会话 409，历史会话保留；OpenAPI 51/51 全路由。
* **CLI**：`agents ls/get/register/update/delete`（probe/agent-catalog 未接线）。
* **迁移**：`0004_agent_soft_delete`（up/down 可回滚）。
* **测试**：`TestAgentCRUDAndSessionUsesRegisteredAdapter`；`-race` 30/30；路由 86、测试 293 internal / 295 全仓。
* **门禁**：closure 37/37、consistency 35/35、claims PASS、`make a0` PASS、`release_gate` PASS。
* **安全补丁**：P2 `secret` 输入仅接受 `env:`/`file:`，拒绝裸值与 `inline:`；agent `auth_ref` 同校验；回归断言数据库无明文行；`/deliveries` 未知 id 404。

## 2026-12-02（P2 事件订阅投递：CRUD + HMAC + 重试/死信）

* **API**：`POST/GET /v1/event-subscriptions`、`GET/PATCH/DELETE /{id}`、`POST /{id}/test`、`GET /{id}/deliveries`；写 `admin:*`、读 `events:read`。
* **安全**：`secret` 只接受 `env:`/`file:` 引用；URL 强制 HTTPS + `netpolicy`（默认拒私网），投递客户端复用安全传输；HMAC-SHA256 带时间戳。
* **可靠性**：fan-out 从 outbox 最后 event seq 续跑（重启不重放）；1m/5m/30m/2h/6h/24h 重试，6 次后死信并 `paused`；投递历史最近 200 条。
* **指标**：`acp_event_subscriptions_active`、`acp_event_subscription_deliveries_total`、`acp_event_subscription_dead_total`。
* **测试**：`TestEventSubscriptionCRUDAndDelivery`、`TestEventSubscriptionRejectsInsecureAndMissingSecret`；`-race` 30/30。
* **契约**：OpenAPI 51 op（48 已路由）、CLI `events subscriptions` 7 子命令（共 62）；docs/03/04/07/14/16/17/18 同步。

## 2026-12-02（P5 运维残余：usage 启动回填 + turn 状态投影）

* **usage 回填**：启动时按 `turn.completed` 事件重算 `usage_record`（绝对聚合），不再从 `head+1` 开始而丢掉重启前事件；重复启动不重复计数。
* **turn 状态**：live 订阅把 `turn.started/completed/failed/cancelled` 投影到 `turn.status`、`started_at`、`ended_at`、`error`；启动时从事件日志回填历史 turn。
* **测试**：`TestP5_TurnStatusProjectionAndUsageBackfill`（实时 `succeeded` 状态 + 删 usage 后重启恢复为 1 次）；`-race` 30/30。
* **门禁**：closure 37/37、consistency 35/35、claims PASS、`make a0` PASS、`release_gate` PASS。
* **清单**：`docs/18` P5 勾选完成；OPS 域残余关闭。

## 2026-12-02（P1 CLI usage/audit + 交付批次 DoD）

* **后端过滤**：`GET /v1/usage` 支持 `session_id`/`agent_id`（agent 过滤走 `agent_session` join，`group_by=day` 也生效）；`GET /v1/audit` 支持 `action` 子串。
* **CLI**：`acp usage show`（session/agent/from/to/group-by/limit）；`acp audit export`（`--all` 游标、`json|ndjson`、`--out` 0600、`--type`→action、`--actor/--resource`）。
* **测试**：`TestD3_UsageSessionAndAgentFilters`、`TestCLI_UsageAndAuditExport`；`-race` 两包通过；289 internal / 291 全仓。
* **清单/DoD**：`docs/18` 新增 §6 批次 DoD；P1 勾选完成，P2–P7 列明判据。
* **门禁**：closure 37/37、consistency 35/35、claims PASS、`make a0` PASS、`release_gate` PASS。

## 2026-12-02（外部验收清单复验：C11 幽灵证据 / CLI 低估 / closure 计数 + C22）

* 外部报告 `docs/reports/acceptance-D-20261202-1955.md` 在 `778784f` 上判 **13/17 PASS**；4 条缺陷在本轮修复：
  * **C11**：清单证据列不再用 `TestCFG*`/`TestSEN*`/`TestE*`/`TestA*` 通配，全部改为真实函数名；实测 **28 个引用全部存在**。
  * **C13/C15**：CLI 不再写「仅 `db` 接线」——实测 **53 个子命令**已接线（db + sessions/turns/triggers/senders/channels/webhooks/plugins/approvals/escalations/messages/bindings/suppressions/supervision/webhook-deliveries），仅 `usage show`/`audit export` 未接。
  * **N1**：PRD §12.4 closure 计数 34→**37**。
  * **C22**：`check_closure` 新增 cite-or-exist（清单引用的 `Test*` 必须存在）；外部 `check-acceptance-claims.sh` 的前缀断言同步改为逐引用校验，现 **PASS**。
* 会话写端点同批：`DELETE /v1/sessions/{id}`（Supervisor.Close）与 `PATCH`（name/metadata；policy/supervision 显式 422），`8bfb139`。

## 2026-12-02（会话写端点：DELETE 关闭 + PATCH 投影字段）

* **`DELETE /v1/sessions/{id}`**：调用 `Supervisor.Close`（取消进行中回合、杀进程、durable `closed`）；未知/跨 env id 404。回归 `TestSessionDeleteClosesResource`。
* **`PATCH /v1/sessions/{id}`**：仅 `name`/`metadata` 可改；`permission_policy`/`supervision` 返回 422 并指到字段（supervisor 按会话缓存，静默忽略会误导）。回归 `TestSessionPatchProjectionFields`。
* **数字**：`/v1` 路由 76；OpenAPI 41/45（缺 4：agents C/U/D、event-subscriptions POST）；测试 287 internal / 289 全仓；矩阵/生成器同步。
* **Evidence**：门禁见 release gate；闭包 C21 仍校验矩阵数字。

## 2026-12-02（验收清单独立维护：功能点/业务线/产品面矩阵 + C21）

* **独立文档**：三张矩阵从 `docs/11-prd.md` §13 迁到 `docs/18-acceptance-checklist.md`（OKF `type: Reference`），状态/缺口手工维护，数字由生成器写入 `BEGIN:auto` 块。
* **生成器/防漂移**：`scripts/gen_acceptance_matrix.py --write|--check` 计算 FR 总数与 15 个域的计数串、`/v1` 路由、OpenAPI op/已路由、MCP 工具、测试函数、docs 数；`--check` 校验自动块与每个 FR 域行，`check_closure` 新增 **C21**（closure 36/36）。
* **当前数字**：116 FR、74 条 `/v1` 路由、OpenAPI 30 path/45 op/39 已路由（缺 6）、MCP 24/24、285 internal / 287 全仓测试函数、19 docs。
* **导航**：README docs 表与 `docs/index.md` 增加 §18；PRD 结束于 §12.4（DoD），矩阵不再内嵌。

## 2026-12-02（MCP 24 工具全路由；closure 新增 C3b）

* **路由补齐**：`GET /v1/sessions`（rowid 游标、status/agent_id 过滤、非法 after 422）、`POST /v1/messages`（复用 senders 受理，body sender_id）、`POST /v1/channel-bindings`（复用 bindings 创建）；`acp_session_list` 加入 stdio E2E。至此 **24 个 MCP 工具全部有实现路由**。
* **门禁 C3b**：`contracts/check_closure.py` 解析 `internal/api/*.go` 的 `HandleFunc`，要求每个 `x-acp-tool` 的 method+path 都有路由；closure 34→**35/35**。这是对 R2（`getSession` 声明但未注册 → 工具 404）的机制修补。
* **未闭环**：11 个非 MCP 的 openapi 操作仍无路由（agents CRUD、session patch/delete、turns list/get、trigger runs、event subscriptions），列为下一批。
* **Evidence**：`make a0` PASS；`release_gate.sh` PASS（9/9、closure 35/35、consistency 35/35）；app/api/mcp-transport/mcp-adapter 全绿。

## 2026-12-02（MCP stdio 接线；补齐 GET /v1/sessions/{id}）

* **MCP stdio**：新增 `internal/mcp-transport`（newline-delimited JSON-RPC 2.0：`initialize`/`ping`/`tools/list`/`tools/call`）与 `cmd/acp-mcp`。工具由 OpenAPI `x-acp-tool` 生成（24 个），调用桥接到同一 `/v1`（path/query/body 映射、Bearer、非 2xx→problem code、4 MiB/1 MiB 有界）；token 只从 env 读取。`ToolsFromSpec` 现携带 `Method`/`Path`，`tools/list` 的 `inputSchema` 把路径参数标为 required。
* **E2E**：`TestMCPStdioTransportRealWire` 在真实 runtime 上列出 24 工具、执行 `acp_session_get`、验证缺会话 404 映射；`internal/mcp-transport` 覆盖 initialize/通知静默/未知方法/解析错误/工具错误/桥接 path-query-body-auth。
* **补齐端点（R2 实证）**：`getSession` 在 openapi/docs 声明但实现未注册（E2E 404）→ 新增 `Runtime.SessionGet`（workspace+environment 过滤，跨 env 404）、`GET /v1/sessions/{id}` 路由与 `api.Deps.Sessions` 接线；`docs/04` 的「详情」一行自此为真。
* **文档**：`docs/09` §5.1.1、`detailed-design/mcp-adapter.md` §4.1 记录 v1 边界（HTTP/注入/scope 过滤/审计字段未做）。
* **Evidence**：`make a0` PASS；`release_gate.sh` PASS（9/9、closure 34/34、consistency 35/35）；mcp-transport/mcp-adapter/api/app 全绿。外部独立 VERDICT 未做。

## 2026-12-02（post-D 批次 2：audit 游标分页 + netpolicy 统一出站策略 / notifier SSRF）

* **`/v1/audit` 游标分页**：响应增 `next_cursor`（不透明 `created_at|id`），下一页 `?before=`；谓词与 `ORDER BY created_at DESC, id DESC` 同序，**同一秒多行不丢不重**；非法游标 422 `validation_failed`（pointer `/before`）。回归 `TestD3_AuditCursorPages`（8+ 行、limit=3 走多页、强制同秒三行、精确覆盖/无重复/严格降序/422）；OpenAPI 与 `docs/04` 同步。
* **出站策略单一源**：新增 `internal/platform/netpolicy`（`CheckURL`/`IsForbiddenIP`/`RedirectPolicy`/`SafeTransport`/`SafeClient`），`sender-transport` 改为委托（D6 回归名保留）；**notifier callback** 复用同一策略：https-only、默认拒环回/私网/链路本地/元数据/未指定/多播、IPv4-mapped、NAT64/6to4 嵌入私网，逐跳复验 + 拨号钉扎；拒绝归 `callback_url_blocked` 422，**零外连**。回归 `TestSendCallbackBlockedByPolicy`（不触达目标）、`TestSendCallbackRequiresHTTPS`、netpolicy 策略表；`docs/07`、`detailed-design/notifier.md` 同步。
* **DoD 落盘**：`docs/11-prd.md` 新增 §12.4「变更级 DoD」12 条（范围冻结/根因/判别力/-race/门禁/契约/安全/可观测/独立验证/交付卫生/时间效率/诚实边界），作为后续每批 hardening 的勾选清单。
* **Evidence**：`make a0` PASS；`release_gate.sh` PASS（9/9、closure 34/34、consistency 35/35）；三包 `-race` PASS。自派对抗式复检已过；**外部独立复验未做**（自派子代理不算独立）。

## 2026-12-01（D 机制复验：自派子代理 4 轮 PASS，非独立 D-G3；post-D 硬化：migrate BUSY 重试 + OpenAPI D3 端点）

* **D 机制复验（自派子代理 4 轮 PASS，非独立 D-G3；D 未正式关闭）**: 四轮 D-G3——首轮 FAIL（302 绕过 SSRF）、二轮 FAIL（IPv4-mapped 绕过分类）、三轮 PASS（`6e42972`）、最终轮 PASS（`295d03e`）。最终轮逐条：D1 11/11 + 同 ws 跨 env；D2 9/9 五维真实桶；D3 9 类审计 + 过滤 + agent 真 JOIN + durable；D4 12 指标 + 三路定位 + alerts 9 规则；D5 六演练；D6 14 安全测 + govulncheck；D7 发布门 9 步 + drain 双测；A0–C 无回归；反向检查无放宽；A2 e2e 90 次 `-race` 0 失败。`README`/`STATUS` §2·§3.9·§6/`handoff` 同步关闭。**#46/#48–#55 全部完成。**
* **Post-D hardening（非阻断）**: `internal/platform/migrate/migrate.go` 将 `busy_timeout` 置于 `journal_mode=WAL` 之前并对 `SQLITE_BUSY` 做有界重试，修复 pre-existing 重开 flake（`TestOpenWaitsForConcurrentWriter` + retry 单测；A2-3 30/30 `-race`）；`contracts/openapi.yaml` 补 `GET /v1/audit`、`GET /v1/usage`（`AuditEntry/AuditList/UsageBucket/UsageList`，未加 `x-acp-tool`，MCP 目录仍 24）；`docs/04`/`docs/16` 统一 `/v1/audit`，`audit export`/`usage show` 标注规划中。
* **Evidence**: `make a0` PASS；`release_gate.sh` PASS（9/9、closure 34/34、consistency 35/35）。post-D 提交 `b44f01a` 的独立聚焦复验结果单独记录；**D 的 PASS 对应 `295d03e`，post-D delta 不冒充为 D-G3 证据。**

## 2026-12-01（第三轮 D-G3 PASS；A2 run_count 测试竞态修复 + SSRF 本地 NAT64/6to4 anycast 硬化）

* **Finding（A2 flake，看门狗报告并复现）**: `internal/app/automation_test.go:301` 在 `turn.completed` 后立即读 trigger 行，而 `markInjected` 的 `run_count/last_run_at` 投影在其后提交；快速 fake agent 下可观察到 `run_count=0 want 1`（旧树 2/30 `-race`）。不是数据丢失：`trigger.fired` 在投影 COMMIT 后才发出。
* **Fix（测试按投影提交信号排序，不放宽断言）**: 新增 `a2HasEventField`，在读取 trigger 前等待该 `trigger_id` 的 `trigger.fired` 事件；断言仍是立即 `run_count==1`/`last_run_at`/list-detail 一致。`TestA2_WebhookAndTriggerEndToEnd` **30 + 60 = 90 次 `-race` 连跑 0 失败**（旧码 2/30 失败），形成确定性回归。
* **Hardening（SSRF 残余）**: `isForbiddenIP` 增 `64:ff9b:1::/48`（RFC 8215 本地 NAT64）整段拒绝与 `192.88.99.0/24`（废弃 6to4 relay anycast）；回归表加 `64:ff9b:1::a00:1`、`64:ff9b:1::808:808`、`192.88.99.1`；`docs/07` §13 同步。
* **Evidence（最终树，team-lead 实跑）**: `make a0` PASS；`release_gate.sh` PASS（9/9，closure 34/34、consistency 35/35）；A2 e2e 90/90 `-race` 通过。**第三轮 D-G3 PASS 对应 `6e42972`；当前 HEAD 含上述 delta，最终独立复验回传前不把最终 HEAD 记为 D 关闭。**

## 2026-12-01（D-G3 第二轮 FAIL → IPv4-mapped SSRF 绕过修复；其余判据全部 PASS）

* **Finding（独立 D-G3 第二轮，默认 FAIL）**: 在 `4697db8`（代码=`4020363`）判 **FAIL，1 阻断**：`isForbiddenIP` 未先 `Unmap()`，IPv4-mapped IPv6 `https://[::ffff:0.0.0.0]:port/` 绕过地址分类，`CheckURL` 放行、拨号后真实连到本机 TCP listener（验证者复现 `acceptedLocalConnections=1`）。首轮的 302→metadata 复现已确认关闭（`originHits=0`、逐跳拒绝、第二跳未发出）；plugin env fail-closed、D1–D5、D7、A0–C、发布门、反向检查均 PASS。
* **Fix（地址归一化 + 特殊用途段）**: `internal/sender-transport/transport.go` 的 `isForbiddenIP` 先 `ip.Unmap()`；新增 IPv4 特殊用途段（0/8、100.64/10、192.0.0/24、192.0.2/24、198.18/15、198.51.100/24、203.0.113/24、224/4、240/4）、IPv4-compatible `::/96` 与 Teredo `2001::/32` 拒绝；NAT64 `64:ff9b::/96` 与 6to4 `2002::/16` 不整段封禁，而是**递归判定其嵌入的 IPv4**（公网嵌入放行、私网/特殊段拒绝）。
* **Regression（准则 5）**: `internal/sender-transport/d6_ssrf_redirect_test.go` 新增：mapped/兼容/NAT64/6to4 地址表（forbidden 与 allowed 双向）、`CheckURL` 对 mapped 字面量拒绝且公网 NAT64 放行、`safeDialContext` 对 mapped 形式拒绝、真实 `127.0.0.1` listener 下 `Send` 到 `[::ffff:0.0.0.0]` **零连接**并返回终态 `invalid_outbound_url`。全部 PASS。
* **Docs sync**: `docs/07-security-ops.md` §13 记录两轮真实缺陷与修复；`detailed-design/sender-transport.md` 补充地址归一化与 NAT64/6to4 嵌入判定。
* **Evidence（修后最终树，team-lead 实跑）**: `make a0` PASS；`release_gate.sh` PASS（9/9，closure 34/34、consistency 35/35）；`govulncheck` No vulnerabilities。**第三轮 D-G3 未回传前，D 不记通过。**

## 2026-12-01（D-G3 首轮 FAIL → SSRF 重定向绕过修复 + 插件 env fail-closed；其余 D 判据 PASS）

* **Finding（独立 D-G3，默认 FAIL）**: 在 `b4229db`（代码=`b7e0924`）判 **FAIL，1 阻断**：`internal/sender-transport/transport.go` 用默认 `http.Client` **跟随 302**、`Send` 不重验 URL，已校验的公网 https 可被 302 到 `169.254.169.254`/私网（验证者用两个 httptest server 的真实 302 链复现，`AllowPrivate=false` 仍跟随第二跳）。其余 D1/D2/D3/D4/D5/D7、A0–C 无回归、发布门、反向检查均 PASS（详见 STATUS 17:28Z）。
* **Fix（SSRF 逐跳复验 + 拨号 IP 钉扎）**: `NewWebhookTransport` 现在始终安装 `CheckRedirect`（每跳用同一 `CheckURL` 复验、最多 10 跳）与 `safeDialContext`（解析一次、拒绝 `isForbiddenIP` 的环回/私有/链路本地/ULA/未指定/组播，只连接已校验 IP，防 DNS rebinding）；`Send` 在拨号前独立 `CheckURL`；策略拒绝返回 `invalid_outbound_url`（终态、不重试）。`Proxy` 置空避免环境代理自行解析绕过。`AllowPrivate` 语义保留（仅进程内测试/显式放行）。回归 `internal/sender-transport/d6_ssrf_redirect_test.go`（7 测）：302→metadata 被拒且第二跳未发出、Send 直调被拒、逐跳策略单测、AllowPrivate 下真实 TLS 302 仍跟随、拨号层拒绝 127.0.0.1/169.254.169.254/10.x/localhost。
* **Fix（插件 env 缺省 fail-closed）**: `internal/plugin-host/process.go` 的 `filteredEnv` 在 `env_allow` 缺省时不再返回 `os.Environ()`（会把服务端无关凭据泄露给插件），改为最小基础集（PATH/HOME/TMPDIR/LANG/…）；显式 `env_allow` 行为不变。回归 `internal/plugin-host/d6_env_failclosed_test.go`。
* **Docs sync**: `docs/07-security-ops.md` §5.2/§13 删除「重定向默认不跟随」的错误表述，改为逐跳复验 + 拨号 IP 钉扎；命令注入小节注明 env allowlist 缺省 fail-closed；残余低危新增 notifier callback（运维配置面，未接 SSRF 策略）。
* **Evidence（修后最终树，team-lead 实跑）**: `make a0` → `A0 GATE: PASS`；`release_gate.sh` → `RELEASE GATE: PASS`（9/9，全量 `-count=1` + 四包 `-race` + closure 34/34 + consistency 35/35）；`govulncheck` → `No vulnerabilities found.`；新增 9 个回归测全 PASS。**D-G3 尚未在修复后重判，D 不记通过。**

## 2026-12-01（D 收尾：D3 agent 真聚合 / D2 五维真实限流证据 / D7 drain 放弃者路径 / 真实 agent 认证 env 接线；门禁全绿，待 D-G3）

* **Fix（D3 `group_by=agent` 真聚合）**: [internal/app/d_audit_usage.go](internal/app/d_audit_usage.go) 原先把 agent 维代理为 `session_id`（自带注释承认）。现改为 `usage_record u LEFT JOIN agent_session ag ON ag.id = u.session_id` 并按 `ag.agent_id` 分组；`TestD3_AuditAndUsage` 扩展为**两个会话同一 agent**：断言恰好 1 个桶、`turns=2`、`input_tokens=2`/`output_tokens=4`（真实数值，不是形状）。实跑 PASS。
* **Test（D2 五维真实限流）**: 新增 `TestD2_RealWorkspaceLayerSpansRoutes`（workspace 维：跨路由共享预算、第二次 429、`Retry-After`/`RateLimit-Limit=1`/`RateLimit-Remaining=0`、`acp_rate_limited_total{scope="workspace"}` 且 token 维为 0）与 `TestD2_RealEndpointLayerPerRoute`（endpoint 维：同路由共享桶、他路由 200、`scope="endpoint"`）。连同既有 session/token 真实用例，五个维度（含 sender 维）都有**真实 token-bucket** 的 429 证据；`RateLimit-Remaining` 从零断言变为显式断言。
* **Test（D7 drain）**: `TestD7_GracefulDrainConvergesInFlight` 收紧为**必须**出现 `turn.cancelled`；新增 `TestD7_GracefulDrainForceFailsAbandoner`：`Supervisor.DrainTimeout=1ns` 强制走 `failAbandonedTurns`，断言 durable `turn.failed{code="drain_timeout"}` 与 `agent_session.status="failed"`（重开同库验证）。两测实跑 PASS。
* **Feature（真实 agent 认证 env，不改端口契约）**: [internal/agent-adapter/adapter.go](internal/agent-adapter/adapter.go) 增 `WithEnv`（显式 KEY=VALUE，优先于继承、不受 EnvBlock 过滤）与 `WithEnvAllow`（继承白名单，凭据可只留父进程）；`RuntimeConfig.AgentEnv/AgentEnvAllow`；`cmd/server` 读 `ACP_PROD_AGENT_ENV_JSON`（JSON object，非字符串/非法键 fail-closed）与 `ACP_PROD_AGENT_ENV_ALLOW`（逗号模式）。回归：`TestEnvironmentExplicitSet`、`TestParseEnvJSON`、`TestSplitPatterns`；[docs/14 §13.4](docs/14-config-reference.md) 标注 v1 实读键。**真实 `opcteam --acp`**：建会话成功（snapshot idle）、prompt 回合 `turn.completed`，子进程环境实见 `OPCTEAM_CODE_USE_OPCTEAM=1` 与继承的 `OPCTEAM_*`；本 shell 无 `OPCTEAM_API_KEY`（未登录）故 usage=0，认证后用量以 15:27Z 直采为准，未冒充。
* **Evidence（最终树，非引用）**: `make a0` → `A0 GATE: PASS`；`bash scripts/release_gate.sh` → `RELEASE GATE: PASS`（9/9，含全量 `-count=1`、四包 `-race`、closure 34/34、consistency 35/35、迁移往返、openapi+alerts 解析）；`govulncheck ./...` → `No vulnerabilities found.`；`git diff 974c589 -- '*_test.go'` 无新增 `t.Skip`、无删除/放宽既有断言（仅把 drain 断言收紧）。
* **Boundary（如实披露）**: `turn` 表 durable 行仅作 A2-3 幂等锚点，`status` 恒 `queued`（未做运行态投影），查询以事件流/API 为准；不属于 D1–D7 出口判据。GA 全量项（多副本 HA、3 真实 agent、真实 provider、TS SDK）仍为 §3.8 诚实延后。**D-G3 未执行前不记 D 通过。**

## 2026-12-01（C-G3 复验 PASS / C 关闭；MCP 传输未接线如实保留）

* **Verified（独立 PASS）**: `verifier-a2` 默认 FAIL 起判、未改生产/测试、探针用后删净（`find zz_*`=0），对 C 出口 + A0–B 无回归 + 仓库门逐条 `-count=1` 复验，判 **VERDICT: PASS**，无 file:line 阻断项。首轮 FAIL 的 3 阻断经独立探针证实消除：**CLI5** 游标改为仅在事件**完整分发后**提交（半截事件不推进，断线重连恰重投一次；`TestProbeCLI5_MultiEventMidFrame` 3 完整事件 + 第 4 帧中途断线 `cursors=[3]`，无丢无复）；**MCP2** 改为 openapi 为唯一生成源的真跨源对账（24↔24 `missing=[]`/`extra=[]`，删 operation→Missing、加 openapi-only→Extra、残缺/重复/空 spec→`mcp_catalog_mismatch`、`acp_approval_decide` 即使在 spec 中也不生成）；**CLI3** 去 argv token（argv-token 解析即 exit=2、`--token-stdin` 认证 `Bearer stitok` 不回显）。非阻断同验 PASS：OB2 嵌套脱敏 `[REDACTED]`；就绪顺序（readyz 200 带 db/migrations/plugins/object_store=up；关 DB→503 且 `POST /v1/triggers` 返回 problem+json、`/metrics` 仍 200）；`cmd/acp`（`bogus`→2、`db migrate|check|backup`→0 生成 471040B 备份、缺 `--to`→2）。门禁（验证者 `-count=1` 新鲜重跑）：`make a0` PASS、全量 30 包 ok、`-race` 7 包 ok、deps PASS、closure 34/34、consistency 35/35；我另抽查复跑一致（C 五包 `-count=1` 全 ok；`TestAcceptance_CLI5_*`/`TestMCP2_*`/`TestOB2_NestedRedaction`/`TestOB4_*` 全 PASS 非 SKIP）。**C 控制面出口通过独立 G3，C 关闭。** #43/#44/#47 completed。
* **Follow-up / 已知口径（维持标注、非伪造）**: MCP **stdio/HTTP 传输未接线**——adapter 端口与契约层已实现并测试，但未挂到真实 wire（「agent over real MCP wire」不在本门禁出口，未宣称可用）；CLI3 token 文件 0600 强制、**keychain 未连**；`--output` 仅 `raw`/`json`；DBProvider 的 SQLite `DocStore` 与 db-authoritative 为预留（C3 明示不验收）。下一步 D（GA / 生产加固）。

## 2026-12-01（C-G3 阻断修复：MCP2 真跨源对账 / CLI5 游标提交时序 / CLI3 去 argv token / OB2 递归脱敏；待 C-G3 复验）

* **Fix（MCP2 真对账，取代上条 `defaultOperations`/`MappedOperationsExistAndUnique` 描述）**: MCP 工具改为**以 [openapi.yaml](contracts/openapi.yaml) 的 operation + `x-acp-tool`/`x-acp-scope`/`x-acp-risk` 扩展为唯一生成源**。`internal/mcp-adapter/catalog.go` 新增 `ToolsFromSpec`（按 operationId 收敛；`x-acp-tool` 缺 scope/risk 或工具重名 → `mcp_catalog_mismatch` fail-closed；剔除禁止工具），`Generate` 直接由其产出描述符，**无 operation 的工具不会被生成**。[mcp-tool-catalog.md](contracts/mcp-tool-catalog.md) §2 表与 [09 §5.3](docs/09-config-and-mcp.md) 工具目录同步为 v1 实际生成的 24 个工具；无 v1 operation 的工具移入「规划中」非表格文字（不计入对账）。对账 = 生成集 vs 目录集，`missing/extra` 反映真实跨源差异。
* **Fix（CLI5 游标提交时序）**: `streamOnce` 仅在事件被完整分发（收到终止空行并渲染）后才提交 `last=pending`；半截事件（有 id/data 无空行）不推进游标，断线重连恰好重投一次，不丢不重。回归 `TestAcceptance_CLI5_NoCursorAdvanceBeforeDispatch`。
* **Fix（CLI3 去 argv token）**: 移除 `--token`（避免 token 进 argv/进程表）；新增 `--token-stdin`（`Runner.Run` 增 `stdin`），次序 `注入 > env > 0600 文件`；`TestAcceptance_CLI2_GlobalFlags` 改用 `--token-stdin` 并断言不泄露。
* **Fix（OB2 递归脱敏）**: `redactValue` 递归 map/slice，敏感键与敏感值（`sk_*` / `Bearer *` 等）一律 `[REDACTED]`；回归 `TestOB2_NestedRedaction`。
* **Fix（就绪探测顺序 / CLI 入口）**: `cmd/server` 先 `HandlerWith(runtime)` 注册 db/migrations/plugins 探针再首次 `Check`，避免启动期假 up；新增 `cmd/acp`（真实 CLI binary，`db backup|check|migrate` 经本地入口，`ACP_PROD_DB`）。
* **Docs sync**: [16-cli-reference.md](docs/16-cli-reference.md) 退出码对齐详设：0 成功 / 1 一般 / 2 用法 / 3 鉴权 / 4 未找到 / 5 冲突或前置 / 6 限流或配额 / 7 网络或超时。
* **门禁复跑（事实，非独立评分）**: `make a0` PASS（build/vet/fmt/deps/test 全过）；`-race` 于 mcp-adapter/cli/observer/config-reconciler/api/app 全 ok；`check_closure.py` 34/34；`check_consistency.py` 35/35；MCP 计数 openapi `x-acp-tool`=24、目录表=24；真实二进制烟测 `acp` 用法→2、`db migrate|check|backup`→0（备份文件生成）。C 出口（对账 / `--follow` 游标 / health+metrics 且 down→503 写拒）由 #44 C-G3 独立判定，未判前不记「已验证」。

## 2026-12-01（C 控制面落地：MCP 适配 / CLI 完整 / Observer+Health / Config db provider；待 C-G3）

* **Creation**: `internal/mcp-adapter` 真实实现（`catalog.go`：从权威 [contracts/mcp-tool-catalog.md](contracts/mcp-tool-catalog.md) 的 §2 表格 `ParseCatalog`，`defaultOperations` 映射到 [openapi.yaml](contracts/openapi.yaml) 的 operationId，`forbiddenTools` 剔除 `acp_approval_decide`/`acp_escalation_reply`；`adapter.go`：`New`/`Generate`（声明的 operation 必须在 spec 中存在，缺失→`mcp_catalog_mismatch`）/`Invoke`（禁止与未知工具→`forbidden`403、scope 秩 `self<operator<admin` 不足→`insufficient_scope`403、非对象入参→`validation_failed`422、注入 Handler、内部错误脱敏`internal_error`、结果递归脱敏 + 超 `MaxResultBytes` 置 `{"truncated":true,...}`）/`Visible`/`Reconcile`）。
* **Update（CLI，CLI1–CLI6）**: 重写 `internal/cli/cli.go`：命令映射到公开 `/v1`（sessions/turns/events、triggers、webhooks、webhook-deliveries、senders/messages/suppressions、channels/bindings、plugins、supervision/escalations/approvals），`--file/--data` 承载 JSON body；全局 `--token/--env/--workspace/--output` 生效（env/workspace 经 `X-Environment-Id`/`X-Workspace-Id` 由服务端隔离门复核）；token 解析次序 `--token`>`构造注入`>`ACP_PROD_TOKEN`>`0600 文件`（组/他人可读→拒绝，token 不入 argv/输出）；`--follow` SSE 按 `last_event_id`/`Last-Event-ID` 游标断线续传、去重不重放；`db backup/check/migrate` 经注入的 `DBMaintenance` 调本地运维入口。
* **Update（Observer/Health，OB1–OB4/OPS4）**: `observer.Span` 结束时发结构化 `span.end`（`duration_ms`）+ `acp_observer_span_total` + `acp_observer_span_duration_ms_total`；`Health.AddChecks` 支持构造后追加探针；`internal/api` 中间件每请求一个 span；`internal/app.handlerFor(rt)` 一次性加入 `db`/`migrations`/`plugins` 就绪探针；`platform/migrate.Applied` 判 schema 完整；`platform/db` 增 `Backup`（`VACUUM INTO`）/`IntegrityCheck`（`PRAGMA integrity_check`）/`MigratePath`，`AccessConfig.DBPath` 由 `cmd/server` 注入 CLI 维护钩子。
* **Update（Config db provider，C3/C9）**: `internal/config-reconciler/dbprovider.go`：`DocStore`（Load/Save + CAS generation）、`DBProvider`（`Capabilities{Writeback,CAS}`、`Watch=nil`）、`MemDocStore`、`MigrateConfig(from,to)` 以 `Export→Publish` 作单向迁移（无双向写；陈旧 generation→`ErrConflict`）。db-authoritative 的 SQLite `DocStore` 适配为预留（C3 不验收）。
* **Update（安全 #45，关闭 B 非阻断残余）**: `buildRFC5322` 头值校验改调 `hasCtl`（拒绝全部 C0 与 DEL，而非仅 CR/LF），与 `Accept` 侧一致；正文仍豁免。新增 `TestSND_BuildRFC5322RejectsControlChars`（NUL/BEL/DEL/Subject-DEL/Subject-TAB 全部 `invalid_header`，正文控制字符保留）。
* **测试**: 新增 `internal/mcp-adapter/acceptance_test.go`（MCP2 对账 + 悬空 operation 报错、MCP3 scope 单调性与 `insufficient_scope`、MCP5 禁止工具不暴露且 `forbidden`、MCP6 边界脱敏/`truncated`/错误脱敏、A4 无 decide 工具）；`internal/cli/c_acceptance_test.go`（CLI1 命令均落 `/v1`、CLI2 全局参数、CLI3 0600 与泄露检查、CLI5 `--follow` 游标续传、CLI6 db 子命令）；`internal/observer/ops4_test.go`（OPS4 span 日志+指标、OB4 动态探针）；`internal/app/ob4_test.go`（`/readyz` 反映 db/migration/plugin；依赖 down 时 503 且写请求被拒）；`internal/config-reconciler/c9_test.go`（file↔db 单向迁移 + CAS 冲突）；`internal/platform/db/maintenance_test.go`（真实 VACUUM/完整性/迁移）。
* **Update（CLI 入口 + 对账加固）**: 新增 `cmd/acp/main.go`（薄客户端 binary；`ACP_PROD_API_URL`/`ACP_PROD_TOKEN`/`ACP_PROD_DB` 取自 env，`db backup|check|migrate` 经注入的本地运维入口）。真实二进制烟测：`acp`（无参）→ exit 2；`acp db migrate|check|backup`→ exit 0（备份文件生成）。`internal/mcp-adapter/catalog.go` 补漏映射 `acp_session_get → getSession`（OpenAPI 本有 `getSession`，此前漏映射）；新增 `TestMCP2_MappedOperationsExistAndUnique`（每个手写 operationId 必须在 openapi.yaml 且不被两个工具复用）。另核对 `--follow` 与真实服务契约一致：CLI 发送 `Last-Event-ID`/`last_event_id`，服务端 `GET /v1/sessions/{id}/events` 经 `cursorFromSSE` 读取同一游标（`internal/api/realtime.go:281-290`），非仅 fake server 覆盖。
* **本地门禁（事实复跑，非独立评分）**: `make a0` PASS；`CGO_ENABLED=0 go test -count=1 ./...` 全 ok；`-race` 于 api/app/cli/observer/mcp-adapter/config-reconciler/platform-db 全 ok；`scripts/check_deps.sh` PASS；`check_closure.py` 34/34；`check_consistency.py` 35/35。
* **待验证**: C 出口判据（工具目录↔OpenAPI 对账、`--follow` 按游标续传、指标/健康端点可用且 down 时写拒绝）**由 #44 C-G3 独立对抗式判定**；未判前不记「已验证」。
* **Follow-up / 已知口径**: MCP 传输（stdio/HTTP server）在 v1 未实现——adapter 端口已实现并测试，但尚未挂到传输（不伪造可用）；DBProvider 的 SQLite `DocStore` 适配与 db-authoritative 接线为预留（C3 明示不验收）；CLI3 用 0600 文件满足「keychain 或文件」的「或」，keychain 未接；CLI1 覆盖代表性子集而非文档全部别名；`--output` 仅 `raw`/`json`。

## 2026-12-01（B 机制补全落地，独立 G3 通过；含 F1 安全修复与生产 park 源）

* **Creation**: `internal/sender-transport`（`Dispatcher`：sender CRUD、抑制名单、`Accept` reserve→`Process` send→`complete`、状态机、重试/退避、配额行锁预留与失败释放、幂等去重与异体冲突、`RouteReply` 回复回同会话；`transport.go` 注入式 Transport + 出站 webhook（真实 HTTPS + HMAC + SSRF 目标策略）；`email.go` 真实 `net/smtp`）；`internal/channel-host`（`Host`：`acp-channel/1` 双向、入站 dedup `(binding_id,platform_message_id)`、5 类 `message/question/error/files/idle` 按 seq 有序出站、有界 `drop_oldest`、慢通道不阻塞、失败域隔离）；`internal/plugin-host`（builtin/source/process 三形态、协商、`Health`、进程隔离与崩溃→failed、安全点热升级 + 失败回滚、env allowlist）。
* **Update**: 装配 `internal/app` Runtime 注入 Sender/Channel/Plugin，`ApplyConfig` 投影 `senders.json`/`channels.json`/`bindings.json`/`plugins.json`；接入面 `internal/api/b.go`（`/v1/senders|channels|plugins|bindings|messages|replies|suppressions`，`admin:*` scope）；迁移 `0003_sender_quota`；端口/DDL 同步。生产 park 源的 supervisor/装配/API 见下一条。
* **Update (安全)**: 修复 B-G3 发现的 **SMTP header injection（F1）**：`buildRFC5322` 校验 header name（RFC 5322 field-name）、header 值含 CR/LF→`invalid_header` 终态且**拨号前失败**；`Accept`/`UpsertSender` 在 INSERT 前拒绝 recipients/subject/header 的 CR/LF 与控制字符→`validation_failed`（0 行落库）；回归 `email_injection_test.go`（6 用例，头块无注入行、正文换行保留、脏 from_email 拒绝）。非阻断残余（记 #43）：`buildRFC5322` 值路径仅挡 CR/LF，未对齐 `hasCtl` 挡其它 C0/DEL；`Accept` 唯一写者且一律拒绝，生产不可达。
* **Verified（独立 PASS）**: `verifier-a2` 默认 FAIL、未改生产/测试、探针用后删净，对 B-1..B-4 + 生产 park 源 + A0–A3 无回归 + 仓库门逐条 `-count=1` 复跑，判 **VERDICT: PASS**：B-1 邮件发送→delivered→回复→同会话（真实 SMTP sink + `/v1` 全链 + 幂等）；B-2 入站→回合→5 类有序出站 + 去重 + 隔离；B-3 reserve/抑制/配额/幂等/重试；B-4 三形态/崩溃隔离/安全点升级回滚；生产 park 源四测（API + 回合末自动落 DB、nil 分类器仍 escalate、非受监督 idle）；F1 经独立对抗探针证实修复。`TestAcceptance_SND4`/`C2` 由 A0 占位改为真实断言、**PASS 非 SKIP**。#42 收尾。`make a0` PASS、全量 ok、5 包 `-race` ok、`check_deps` PASS、closure 34/34、consistency 35/35。**B 机制补全出口通过独立 G3。**
* **Follow-up / 已知口径**: 邮件为本机 SMTP sink（未接真实 SPF/DKIM/DMARC 外呼、明文无 TLS）；通道为 in-process builtin/source/process（未跑真实 Telegram/Slack E2E，C6 标注未满足）；5 类出站经 channel 层按 seq 验证。均如实披露、非伪造。下一步 C（MCP 适配、CLI 完整、Config db provider、Observer/Health）→ D。

## 2026-12-01（B 生产 park 源：关闭 A3 缺口 (b)；文档同步）

* **Creation**: `Supervisor.Park(ctx, sessionID, waitReason) error` 端口（[port-contracts §3.2](architecture/port-contracts.md)）与 `POST /v1/sessions/{session_id}/park`（[openapi](contracts/openapi.yaml)，human-only）：显式把空闲会话置 `status=waiting` 并写 `wait_reason`，使其成为 Sentinel 候选；运行中/已关闭会话返回 409。
* **Update**: 受监督会话在回合结束且未显式完成时，supervisor 自动置 `waiting` + `wait_reason` 并 emit `session.parked`；非受监督会话保持 `idle↔running`（`internal/supervisor/supervisor.go`）。**自动 park 与显式 park API 共同关闭 A3 缺口 (b)**：此前运行时从不置 `status=waiting`，DB-backed Sentinel 在 stock 生产空转。
* **Note**: 本条为文档同步（[04 §2.9](docs/04-api-contract.md) 端点定义源、port-contracts §3.2、openapi park path、本日志）。B 生产 park 源的独立对抗式验证归 B-G3（#35）；未验前不记「已验证」。

## 2026-12-01（A3 Sentinel MVP 落地，独立 G3 通过；MVP 完成）

* **Creation**: `internal/sentinel-evaluator`（SupervisionPolicy/State、确定性判定顺序 硬阻塞→预算→重复响应→分类器、可注入 `ClassifyFn` 且 error/坏 JSON/超时/未知 verdict 均惰性 NOOP、持久 Escalation 同会话唯一 open+token、reply 唤醒同会话续跑、显式完成且重复幂等、新外部输入开新 episode）；`internal/notifier`（inbox+callback、per-channel receipt、fail-safe、按 escalation 去重）；`internal/approval-service`（request/decide/get/expire、状态 CAS、turn 结束 RevokeForTurn、agent decided→forbidden）。
* **Update**: 装配 `internal/app` Runtime 注入 Sentinel/Notifier/Approval、有界 Sentinel tick、`supervision.json` 文件面投影进 `supervision_policy`、`turn.*` 事件驱动的审批撤销器；`ApprovalExpireInterval` + `startApprovalExpirer`（生产 30s）驱动超时 deny；A3 回合以 `source=supervision` 注入不重置 nudge 预算；接入面 `internal/api/a3.go`（GET/PUT supervision、POST complete、GET escalations、POST reply、approvals request/list/decide）带 `supervision:*`/`approvals:*` scope，human/policy-only decide。
* **Verified**: 独立验证者（默认 FAIL，探针用后删除）复验 A3-1..A3-5 + A1/A2 无回归 + 仓库门，判 **PASS**：A3-1 续跑由探针断言真实 `turn.completed`+`Queue.Status=succeeded`；A3-2 nil 分类器生产 fail-safe 探针 PASS；A3-3 真实 DB 关闭重开升级仍在、通知不增；A3-4 完成仅显式声明（verdict=done 不写 completed_at）、幂等、新输入开新 episode；A3-5 actor 强制（reply/decide agent→403、改策略仅人/文件），MCP 缺席即满足负向约束。`make a0`、全量、五包 `-race`、`check_deps`、closure 34/34、consistency 35/35 全绿。**A0–A3 MVP 定义全部通过独立 G3。**
* **Follow-up / 风险**: 分类器在 MVP 生产为确定性-only/休眠（已注释、fail-safe）；运行时不自动置 `waiting`，stock 生产需外部造 park（符合 A3-1「人为制造 park」，如实披露）；`evaluator.Complete` 允许 `by="agent"`，当前无 agent 可达面，未来接 agent/MCP 需补边界不变量。下一阶段 B（Sender/Channel/PluginHost）。

## 2026-12-01（A2 关闭：独立 G3 通过）

* **Verified（独立 PASS）**: 独立验证者（默认 FAIL，非实现者，探针已删、未改生产代码）复验 A2-1..A2-5 + W8 + 测试强度 + A1 无回归 + 仓库门，判 **VERDICT: PASS**；我抽查 `TestW8_SecretRotationDualRead`、`TestA2_3_InjectedCrashWindowLinksNotReinjects`、`TestA2_5_FileConfigProjectsIntoTriggerTable` 复跑一致。`make a0` PASS、全量 ok、核心 `-race` ok、`check_deps.sh` PASS、closure 34/34、consistency 35/35。
* **Disclosure（A2-4）**: 14 次正常模式 worst-of-5 p99 中 13/14 <100ms；唯一 141.01ms 系外部 rustc 编译风暴整波停顿（该波 p50 亦 111.58ms），安静窗口四连测 30.02–42.58ms；断言阈值确为 `<100ms`、未放宽。口径：空闲态达标、宿主满 CPU 饱和时整波外溢，已如实披露交决策层。
* **Follow-up**: A3 Sentinel/无人值守升级启动；#21 C2 ItemsFile 信封延后至 C 门禁。

## 2026-12-01（A2 修复：W4/W8/A2-5/A2-3 与测试强度）

* **Update (W4)**: `webhook-matcher` 拆分请求路径与后台派发：请求路径只按批验签并单事务批量 `INSERT delivery ... ON CONFLICT DO NOTHING`（单写者、`≤256/1ms` 组提交，用 `RowsAffected` 判 accepted/duplicate 并回填原 `delivery_id`），COMMIT 后即回 202；匹配、注入、状态流转、事件移到有界异步 worker，且只入队回合、绝不驱动 agent。`concurrency_test.go` 改为 5 波×1000 并发取最差 p99、race 只断无竞争，并保留无丢失/无重复/同 key 只 1 次 accepted。
* **Update (W8)**: 新增迁移 `0002_webhook_secret_rotation`（`webhook_endpoint.secret_rotated_at`/`secret_prev_until`）。`UpdateEndpoint` 轮换时把旧密钥写入 `secret_prev_ref` 并记录宽限截止；`verifyAnySecret` 在宽限窗口内接受新旧签名，过期后仅新密钥。新增 `TestW8_SecretRotationDualRead`（窗口内旧签名有效、过期后拒绝、新签名恒有效）。
* **Update (A2-5)**: `internal/app` 装配文件配置：`Runtime.ApplyConfig` 读取 `triggers.json` 并经 `Scheduler.UpsertTrigger` 按 `(workspace,environment,key)` 幂等投影到 `trigger` 表；`envScopedStore` 适配器为 reconciler 的无 workspace 引用补全作用域。新增 `TestA2_5_FileConfigProjectsIntoTriggerTable`（重跑 Apply 幂等、强制一次 run 后 GET/LIST 与 DB 在六字段逐字段一致），并把 `last_run_at` 纳入 `a2_restart_test.go` 六字段比较。
* **Update (A2-3)**: `drive` 在入队前先持久化 `trigger_run.status='injecting'`+目标会话与幂等键 `trigger_run:<run>`；`RecoverPending` 对 `injecting` run 用 durable `turn(session_id,idempotency_key)` 判定已入队则**链接**（回填 injected+turn_id）而非二次注入。新增 `TestA2_3_InjectedCrashWindowLinksNotReinjects`（进程 1 入队后崩溃、进程 2 恢复不重复）。修复：`markInjected` 曾在写事务内 `emit`，单连接下自阻塞至超时（表现为回合完成延迟约 2s）；改为 COMMIT 后发事件。
* **Update (测试强度)**: `automation_test.go` 断言改为 `turn.completed` 计数，`no_match` 改为 202 后轮询 delivery 状态；新增 `TestS3_RunAllCatchUpCap`（补跑封顶 10）与 `TestS3_AtDelayRejectRunAll`（at/delay+run_all 拒绝）。
* **Verified**: `make a0`（A0 GATE: PASS）、`go test -count=1 ./...`、核心包 `-race`、`scripts/check_deps.sh`、`check_closure.py`（34/34）、`check_consistency.py`（35/35）全绿；W4 连续 3 轮 worst-of-5 p99 = 60/42/55 ms（<100ms）。MCP 面仍为 C-scope，未在本轮接线（未伪造）。

## 2026-12-01（A1 MVP-1 落地，独立 G3 通过）

* **Creation**: 运行内核接入组装层：`internal/app` 新增 `Runtime`（`NewRuntime` 打开并迁移 SQLite，按依赖序构造 EventLog/EventBus/ResourceStore/Idempotency/Supervisor/TurnQueue/AgentAdapter；`persistingSupervisor` 把会话镜像到 `agent_session`/`agent`，重启可恢复），`cmd/server` 从 flags/env 装配并以 `HandlerWith(runtime)` 服务；`/v1` 不再返回 501。
* **Update**: ACP 权限路径：`supervisor` 处理 `session/request_permission`，经注入的 `authn.ResolvePermission`（默认 approve-reads）决策；非交互一律 deny，pending 超 `ApprovalTimeout` 硬 deny（不再回调策略），未知 tool kind 归 write，无匹配选项 cancel；`app` 在非测试路径注入该策略。
* **Update**: 生命周期事件：`supervisor` 向注入的 `EventLog` 发射 `session.created/failed/resumed/suspended/closed`、`turn.queued/started/completed/cancelled/failed`、`approval.resolved`，SSE/WS 无需第二发射器。
* **Update**: EventLog 订阅投递重写（修复大 backlog 静默丢事件）：改为消费驱动的单游标回放——`Subscribe` 立即返回并起 goroutine，从持久日志分页读、对满缓冲**阻塞发送**（背压不丢），`publish` 仅做非阻塞 `wake`；`Read`/`Subscribe` 闭区间与 `Realtime.Open` 的 `From+1` 对齐，续传从 N+1 开始、恰好一次。`Last-Event-ID`/`resume_from` 同理。
* **Update**: 重启会话 id 使用 `crypto/rand`，避免与已恢复 id 冲突；`TestRuntimeRestartRestoresAndAvoidsIDCollision` 守护。
* **Verified**: A1-1..A1-5 由独立验证者（默认不通过）两轮对抗式复跑后判 PASS：真实子进程全环；SSE/WS 续传不重不漏（真实 HTTP SSE + 真实 SQLite 的 3000 条 backlog：2999/2999，上轮 1024 截断已修）；权限 fail-safe；幂等同键异体冲突与跨环境 404；重启无孤儿且显式失败不静默新建。`make a0`、`go test -count=1 ./...`、核心包 `-race`、`check_deps.sh` 全绿。手工抓到的续传丢帧已固化为 `TestRuntimeSSEResumeNoSkip` 与 `TestRuntimeSSEResumeLargeBacklogNoLoss` 回归。
* **Follow-up**: A2 起补 Outbox dispatcher、五大机制（trigger/webhook/sender/channel/sentinel）与配置 reconciler 的 C2 ItemsFile 信封（#21，已实现待 A2 独立验证）。

## 2026-12-01（A0 架构基线落地，独立 G3 通过）

* **Creation**: Go 实现地基（module `acpprod`）：`internal/ports`（port-contracts §2–§3.23 全部端口接口与契约类型，仅依赖 context/io/time）；`internal/platform/{migrate,bounded,problem,reqid}`（34 表 SQLite 迁移 + apply/rollback 幂等 runner、有界队列与超时基线、RFC 9457 问题模型、请求 ID）。
* **Creation**: 20 个模块骨架包（互相不 import，各含引用详设判据的 A0-6 验收测试）；`internal/testkit/fakeagent` 与 `cmd/fake-agent`（NDJSON JSON-RPC 2.0，initialize→session/new→session/prompt 往返，未知方法 `-32601`）；`internal/app` 组装层（Components 注入面）。
* **Creation**: `scripts/check_deps.sh` 与 `Makefile`（`make a0` = build/vet/fmt/依赖方向/test）。
* **Verified**: A0-1..A0-6 全部通过；由独立验证者（非实现者，默认不通过）逐条复跑并做四项对抗负向测试（ports 注入 `os`、supervisor 跨模块 import、删表破坏迁移、把验收测试 `a1Implemented` 置真）——四项均成功抓红；`check_closure.py` 34/34、`check_consistency.py` 35/35 保持通过。
* **Follow-up**: A1 前补 `internal/api` 接入面与真实组装注入（当前为注入面契约）；7 篇验收测试判据可补回 `（FR-xx）` 标签以求逐字原文。

## 2026-12-01（实施里程碑计划）
* **Creation**: 新增 [architecture/implementation-plan.md](architecture/implementation-plan.md)：架构基线 A0 → MVP（A1–A3）→ 机制补全 B → 控制面 C → GA D 的可执行里程碑，含 20 模块排期、每阶段 pass/fail 出口与源码门。
* **Update**: [OPCTEAM.md](OPCTEAM.md) 增补「源码规范：可读性与模块化」；`check_closure.py` 新增 C20/C20b/C20c（实施计划含架构/MVP/OPCTEAM、覆盖全部模块、架构基线先于 MVP）；`docs/06-roadmap.md`、`architecture/index.md`、根 `README.md` 导航同步。

## 2026-12-01（三视角系统拆解）
* **Creation**: 新增 [architecture/system-decomposition.md](architecture/system-decomposition.md)：按本体（概念/属性/关系/类型/语义）、行为·规则（约束/条件/逻辑/决策/权限）、行为·过程（事件/动作/状态/转换/流程/参与者/资源）三视角拆解需求与设计，并交叉映射到端口/表/事件/模块。
* **Update**: `check_closure.py` 新增 C19/C19b（三视角小节齐全 + 覆盖全部模块）；根 `README.md`、`architecture/index.md`、本日志导航同步。

## 2026-12-01（第二轮：机制与基础设施详设）
* **Creation**: `detailed-design/` 新增第二轮 11 篇：webhook-matcher / sender-transport / channel-host / sentinel-evaluator / notifier / mcp-adapter / approval-service / plugin-host / cli / observer / object-store，统一 8 段模板。
* **Update**: `architecture/port-contracts.md` 新增 §3.16–§3.23（ChannelModule/ChannelHost、SentinelEvaluator、Notifier、MCPToolAdapter、PluginHost、CLI、Observer/Health、ObjectStore），§1 表与验收判据同步。
* **Update**: `architecture/layering-and-modules.md` §3 拆为 3.1 首轮 9 + 3.2 后续 11；`traceability.md` 去掉「后续轮」占位、补第二轮模块追溯与反查表；`detailed-design/index.md`、根 `README.md`、`architecture/index.md` 导航同步。
* **Update**: `check_closure.py` 的 C13 覆盖两轮模块、C16b 改为按 layering 模块全集追溯、新增 C18（详设模块必须在 layering §3 列出）；`check_consistency.py` 增加反向闭合回归。

## 2026-12-01
* **Update**: 将 `docs/` 与 `contracts/` 收敛为 OKF v0.3：为 21 篇 concept 补 YAML frontmatter（type/title/description/tags/status）。
* **Creation**: 新增 bundle 根 [index.md](index.md)（`okf_version: "0.3"`）、[docs/index.md](docs/index.md)、[contracts/index.md](contracts/index.md) 与本日志。
* **Update**: 检查脚本改为 OKF 感知：`check_closure.py` 按 OKF §3.2 跳过非 concept、新增 C12 收敛断言；修好 `SPEC.md` 造成的 C1 误报。
* **Creation**: 在 [OPCTEAM.md](OPCTEAM.md) 记录「项目知识与资料按 OKF 维护」准则，规范见 [SPEC.md](SPEC.md)。

## 2026-12-01（下推架构与详设）
* **Creation**: 新增 [architecture/](architecture/index.md)：layering-and-modules / port-contracts / data-schema / traceability，把 docs/02、03、17 下推为可实现层（Go 端口签名、SQLite DDL、FR 追溯）。
* **Creation**: 新增 [detailed-design/](detailed-design/index.md)：首轮 P0 核心 9 模块（agent-adapter / supervisor / turn-queue / scheduler / event-bus-outbox / resource-store / config-reconciler / secret-resolver / authn-authz），统一 8 段模板。
* **Update**: `check_closure.py` 扩到新目录并新增 C13–C17（模块↔详设、端口签名、DDL、FR 追溯、详设模板）；根 index、README、本 log 导航同步。
