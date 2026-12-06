# 独立验收测试工程

从**原始需求**（`docs/11-prd.md` §5）与**验收基准**（`docs/18-acceptance-checklist.md`、`architecture/traceability.md`）出发的黑盒验收工程。它不导入 `internal/` 包，只通过真实二进制、HTTP、stdio 和 CLI 验证产品。

## 快速开始

```bash
# 构建并启动本地真实服务（临时 DB + fake-agent），跑全部用例
python3 acceptance/run.py

# 只跑一个用例
python3 acceptance/run.py --case ACC-02

# 对已有服务做黑盒验收（仍会构建本地 MCP/CLI 客户端）
python3 acceptance/run.py --base-url http://127.0.0.1:8080

# 列出用例与 FR 映射
python3 acceptance/run.py --list

# 演示：任何失败也必须落盘报告
python3 acceptance/run.py --case ACC-07
```

`make acceptance` 等价于完整本地运行。

## 产物

每次运行**无论通过、失败、被中断还是夹具启动失败**，都会写入时间戳 HTML/JSON；**全量运行**还会更新 `latest.html`/`latest.json`：

```text
acceptance/reports/acceptance-<UTC>.html   # 时间戳报告（自包含 HTML，始终写入）
acceptance/reports/acceptance-<UTC>.json   # 机器可读结果（始终写入）
acceptance/reports/latest.html             # 最新全量 HTML 副本
acceptance/reports/latest.json             # 最新全量 JSON 副本
```

HTML 包含：

- 运行元数据（HEAD、目标 URL、主机、Python、耗时）
- 用例结果与逐条证据
- 失败详情（错误 + traceback）
- **116 条 FR 的需求覆盖矩阵**（PASS / FAIL / GAP）
- 按功能域分组的覆盖表
- 服务端日志尾部（截断）
- 复跑命令

报告不写入 token、密码或任何 secret；测试 token 是固定的非敏感占位值。使用 `--case` 跑单个用例时只写时间戳报告，**不覆盖 `latest.html/json`**，避免冒烟结果冒充全量基线。

## 需求到用例

| 用例 | 覆盖范围 | 主要 FR |
| --- | --- | --- |
| ACC-01 | 健康、就绪、metrics、身份/鉴权 | ACC1 ACC2 ACC6 OPS1 OPS4 |
| ACC-02 | 建会话、真实 turn、回合列表 | S1 S3 T1 T2 T3 T6 |
| ACC-03 | 关闭会话、缺失资源 404 | S1 S3 S6 |
| ACC-04 | SSE 事件流 | E1 E2 E3 |
| ACC-05 | Trigger CRUD/投影 | TR1 TR2 TR7 |
| ACC-06 | Agent 注册、catalog、probe、软删 | CFG1 CFG3 |
| ACC-07 | Config inventory/export/status | CFG1 CFG10 |
| ACC-08 | Webhook endpoint 生命周期 | W1 W3 |
| ACC-09 | Audit/usage 在一轮后可见 | OPS1 OPS2 ACC5 |
| ACC-10 | CLI usage/audit/config read 映射 | CLI1 CLI2 CLI4 |
| ACC-11 | MCP stdio 25 工具 + whoami | MCP2 MCP5 MCP6 |
| ACC-12 | MCP Streamable HTTP | MCP2 MCP6 |
| ACC-13 | MCP 目录禁止项 | MCP2 MCP5 |
| ACC-14 | Park → waiting/wait_reason | SEN1 SEN2 |
| ACC-15 | Approval 请求/待办/人工拒绝 | A1 A2 A3 A4 |
| ACC-16 | Sender/channel/message 列表面 | SND1 SND2 C1 C2 |
| ACC-17 | Message replay 幂等、原消息关联、列表可读 | SND5 SND6 |
| ACC-18 | MCP token 生命周期 + 动态鉴权 | MCP1 |
| ACC-19 | Config validate/dry-run/apply | CFG1 CFG10 |
| ACC-20 | Event dead-delivery replay | E1 |
| ACC-21 | Webhook 签名入口、扇出、投递生命周期与重放 | W2 W6 W7 |
| ACC-22 | MCP self 预设工具过滤与完成边界 | MCP3 |
| ACC-23 | Trigger 手动 run、run 历史与注入信封 | TR5 TR6 |
| ACC-24 | 会话完成幂等、外部回合重开 episode | SEN18 |
| ACC-25 | 跨环境/跨工作区读取 404 隔离 | ENV1 |
| ACC-26 | SSE Last-Event-ID 续传不重不漏 | E3 |
| ACC-28 | Sender 资源与 suppression 控制面 | SND1 SND9 |
| ACC-29 | Channel/binding 生命周期（无 FR 声明：replace/模块路径未实现） | — |
| ACC-30 | 会话列表过滤、PATCH 投影与回合幂等 | T5 |
| ACC-31 | Config 悬空引用与文件/导出保密 | CFG2 CFG11 |
| ACC-35 | Session suspend/resume 生命周期 | S4 S5 |
| ACC-32 | 确定性 park 原因映射与升级种类、同签名去重 | SEN17 SEN3 SEN8 |
| ACC-33 | Supervision 策略门控：关闭/抑制硬阻塞、nudge 预算优先 | SEN11 SEN3 |
| ACC-34 | 多文件 Config 候选全有或全无 | CFG5 |
| ACC-36 | `at`/`delay` 终态调度的稳定时刻与自动完成 | TR4 |
| ACC-37 | `max_runs`/`expires_at` 停用与生命周期事件 | TR4 |
| ACC-38 | 并发 skip、misfire 策略校验与补跑上限 | TR3 |

覆盖矩阵只把**本轮映射且全部通过**的 FR 标为 PASS；有映射但失败的标 FAIL；没有本轮用例的标 GAP。GAP 不会因为仓库里存在其他单测而被算作通过。

## 当前基线

- 88 个黑盒用例：**88 PASS / 0 FAIL**。`GET /v1/config`、`/v1/config/export`、`/v1/config/status` 与 `POST /v1/config/validate|apply|rollback` 已接线；本工程用临时 `--config-root` 启动 server，未配置 `ConfigDir` 时读取端点返回稳定的 `configured=false`。
- FR 覆盖为**已映射子集**（114/116），其余 2 条明确列为 GAP（FR-ACC4、FR-C6，均已有书面豁免）。本轮新增 `at`/`delay` 终态调度（TR4）、`max_runs`/`expires_at` 停用（TR4）与并发 skip/misfire 校验/补跑上限（TR3）；确定性 park 原因映射（SEN17）、同签名去重（SEN3 SEN8）、Supervision 策略门控（SEN11）与多文件 Config 原子性（CFG5）继续由既有用例覆盖。SEN12 模块/`nudge_append` 写入校验由 ACC-49 覆盖；S4/S5 已由 ACC-35 覆盖（manual suspend/resume）；S8 由 ACC-52 覆盖，S9 由 ACC-55 覆盖，S2 由 ACC-56/57 覆盖，CFG12 由 ACC-51 覆盖，CFG7 由 ACC-58 覆盖；**ENV4 由 ACC-80 覆盖，ENV5 由 ACC-86 覆盖**；S7 已由 ACC-61 覆盖。fake-agent 现已支持 `configOptions`、fs/terminal/auth probe 与 `--first-token-delay`；MCP7 自触发预算已由 ACC-39 覆盖默认 `max_runs`/`expires_at` 与 `trigger.paused_budget`，且 P24 已加每会话速率限制；SND3 webhook HTTPS/SSRF 由 ACC-40 覆盖；MCP4 高风险审批由 ACC-41 覆盖；文件 hot reload 由 ACC-42 覆盖；文件删除可见性由 ACC-43 覆盖；CLI 备份/DB 完整性由 ACC-44 覆盖；workspace 配额由 ACC-45 覆盖；turn cancel/timeout 由 ACC-46 覆盖；SEN5/SEN7 由 ACC-47/48 覆盖；SEN12 由 ACC-49 覆盖；SEN4 分类器由 ACC-50 覆盖；CFG12 hot_reload 文件配置由 ACC-51 覆盖；S8 session config option 由 ACC-52 覆盖；S9 客户端能力拒绝由 ACC-55 覆盖，S2 NDJSON/stderr/坏帧由 ACC-56/57 覆盖；SEN16 由 ACC-59/ACC-70 覆盖（ACC-70 渲染真实 last_assistant、校验白名单/长度/表达式，FR-SEN16 PASS；plan 无来源时为空）；SEN10 response_duplicate 由 ACC-60 覆盖并通过；S7 v1/v2 协商由 ACC-61 覆盖；WS 握手/心跳/续传/关闭码/双订阅由 ACC-62 覆盖，事件过滤与脱敏由 ACC-63 覆盖，CLI `events tail --follow` 断线续传由 ACC-64 覆盖；sender reserve 可观察面由 ACC-66 覆盖，配额 fail-closed 机制由 ACC-67 覆盖，配额耗尽 429 契约由 ACC-68 覆盖；email 回复 conversation-token 回会话由 ACC-69 覆盖（仅公共 `/v1/replies` provider-webhook 面，未验 IMAP/签名摄取）；SEN16 完整 nudge_append 由 ACC-70 覆盖；SEN15 nudge 可选性/source/预算/不单独升级由 ACC-71 覆盖；SEN13 detector 确定性/禁网络与模块管理员边界由 ACC-72 覆盖；CLI6 本地 db backup/check/migrate/vacuum/只读 shell 由 ACC-73 覆盖；ENV3 会话环境钉定由 ACC-74 覆盖（ENV2 由 ACC-77 以独立 token/端口/DB/object/config 覆盖）；CLI3 profile/0600 token_file 由 ACC-75 覆盖（keychain/OIDC login 未实现）；SND4 email reserve/抑制由 ACC-76 覆盖（SMTP sink，未验真实 ESP/DNS）；ACC-79 提供 SQLite 本地/CLI/迁移门控证据，但 FR-ACC4 因 single-writer 不可黑盒证明仍 GAP；ENV2 独立部署面由 ACC-77 覆盖；SEN6 默认 inbox+callback 与单通道失败隔离由 ACC-78 覆盖（未验真实 TLS 回调成功）；ENV4 跨环境 config 提升审计由 ACC-80 覆盖；A5 remember 规则由 ACC-81 覆盖（跨租户隔离由单测覆盖）；W4 签名 ingress p99 由 ACC-82 覆盖；E4 有界订阅 lag/resync 由 ACC-83 覆盖；**C4 替换+审计由 ACC-84 覆盖；SEN9 首 token 超时由 ACC-85 覆盖；C3 五类出站有序由 ACC-87 覆盖；C5 单向拒绝由 ACC-88 覆盖；C8 process 通道与 C7 env-not-argv/admin-only 由 ACC-89 覆盖（builtin 由 ACC-87、source 由 Go 测试）；SEN14 process notifier 由 ACC-90 覆盖**。除 ACC-76 的 loopback SMTP sink 外未配置真实 transport；真实 ESP/通道 provider 未配置，process notifier 无真实 vendor 互操作。Telegram connector 代码与本地假 vendor 测试仅作机制参考（`cmd/telegram-channel`）；产品决定不集成 Telegram/Slack，FR-C6 已书面豁免。
- 运行使用临时 SQLite、真实 `acp-prod`/`fake-agent`/`acp-mcp`/`acp` 二进制；不修改仓库数据。

## 目录

```text
acceptance/
├── run.py            # CLI、夹具生命周期、报告落盘（finally 保证）
├── requirements.py   # 从 PRD + traceability 解析 116 条 FR，漂移即失败
├── harness.py        # 真实二进制、HTTP/stdio/CLI 黑盒夹具
├── cases.py          # 59 个验收场景与 FR 映射
├── report.py         # 自包含 HTML/JSON 报告
└── reports/          # 每次运行的报告（latest + 时间戳）
```

## 加一个用例

1. 在 `cases.py` 写 `case_xxx(ctx) -> list[str]`，只使用 `CaseContext.http` / `cli` / `mcp`；
2. 失败用 `harness.require(condition, message)`，证据作为字符串列表返回；
3. 在 `CASES` 中登记 `id/title/requirements/fn`；FR id 必须存在于 116 条注册表，否则 runner 在启动前失败；
4. 运行 `python3 acceptance/run.py --case ACC-XX`，确认失败也会生成 HTML；
5. 报告中的矩阵会自动更新，不需要手工维护覆盖率。

## 边界

- 这是**工程可执行证据**，不是外部独立验收方的签名；P6/D 的正式关闭仍需实现方之外的主体。
- 需要外部环境的项（真实 provider、真实 Telegram/Slack、HA/Postgres、TS SDK）不在本套件的自动化范围；它们在矩阵中以 GAP/文档缺口呈现。
