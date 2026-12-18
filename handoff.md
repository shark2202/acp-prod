# ACP Prod 交接文档（Handoff）

> 写于 2026-12-01T13:45Z。用途：从零冷启动即可继续推进本项目。本文件保留交接时的操作记录。当前入口见 [README](README.md)，旧步骤须按当期版本复核；详细状态以 `STATUS.md`、变更以 `log.md` 为准，二者是单一事实源。
> 注意：本文件 `README.md`/`OPCTEAM.md`/`SPEC.md`/`STATUS.md` 均无 OKF frontmatter，不是 concept，OKF 校验跳过。

---

## 1. 这是什么 / 目标

交付 **ACP Prod**：headless 核心 + 单二进制 App（runtime + 内嵌 WebUI + CLI）的常驻智能体运行时（harness as a service）。不自研 agent 引擎，把外部 ACP agent 变成可常驻、可编排、可观测、可审计的服务端资源。核心交互始终是 JSON 文件 + HTTP API（含 WS/SSE）；app 内嵌 WebUI/CLI 只是公开 API 的默认客户端。

**交付模型（关键）**：按 `architecture/implementation-plan.md` 逐门推进 **A0 → A1 → A2 → A3 → B/C → D**。**每一门必须由独立对抗式验证者（默认 FAIL）复验 PASS 才算关闭**；实现者永不自评通过。详见 `OPCTEAM.md`「五条验证准则」。

仓库：`/Users/mac/hive/acp_prod`，Go 1.26，module `acpprod`，`CGO_ENABLED=0`，纯 Go sqlite（modernc.org/sqlite），WAL，单写者。

---

## 2. 当前阶段与精确状态

| 阶段 | 状态 | 说明 |
|---|---|---|
| A0 架构基线 | ✅ 已完成（独立 PASS） | 端口契约、20 模块骨架、34 表迁移、RFC9457、fake agent、依赖方向 CI、`make a0` |
| A1 运行内核 | ✅ 已完成（独立 PASS） | 真实 agent 全环、SSE/WS 游标续传不丢不重、权限 fail-safe、重启恢复 |
| A2 自动化入口 | ✅ 已完成（独立 PASS） | trigger/webhook（HMAC/去重/匹配/replay/密钥轮换双读）；p99 负载依赖已如实披露 |
| A3 Sentinel MVP | ✅ 已完成（独立 PASS） | park→escalate→reply→resume、显式完成、审批超时驱动 |
| B 机制补全 | ✅ 已完成（独立 PASS） | Sender/Channel/PluginHost + 生产 park 源 + F1 SMTP 头注入修复 |
| C 控制面 | ✅ 已完成（独立 PASS，13:10Z） | MCP 适配器（openapi 为唯一生成源、25 工具真跨源对账）、CLI（`--follow` 游标、`--token-stdin`、`db`、`cmd/acp`）、Observer/Health（healthz/readyz/metrics、down→503 写拒、递归脱敏）、Config db provider |
| **D 生产加固 / GA** | **机制 PASS @`295d03e`；独立 VERDICT 未成立（D 未正式关闭）** | D1–D7 机制 clean-room 复跑全绿；4 轮复验由实现方自派子代理执行，主体独立性不成立（外部复核判「不通过（来源）」）；见 STATUS §3.9 |

> **DoD**：发布级判据见 `docs/11-prd.md` §12.1；**变更级 DoD** 见 §12.4（12 条，含「独立验证必须是实现者之外的主体，自派子代理只算对抗式复验」）。

### D 阶段逐条状态（出口判据见 `STATUS.md` §3.8）

| 判据 | 任务 | 状态 | 证据/缺口 |
|---|---|---|---|
| D1 多租户/环境隔离审计 | #50 | ✅ 机制已落（D 未正式关闭） | `internal/app/tenant_isolation_test.go` 11 子测；修了 sessions 快照/turns 注入/cancel/supervision GET/park/complete 越权，新增端口 `Supervisor.SessionScope/TurnScope` |
| D2 五层限流 | #48 | ✅ **机制已落（D 未正式关闭）** | `internal/api/api.go:403-406` 分层（workspace/token/endpoint/session）+ `runtime.go` sender 维 + `cmd/server` env；`TestD2_*` 全 PASS（api: 维度顺序/短路/关闭/endpoint-session 隔离；sender: defer dispatch；app: session/token/workspace/endpoint 四维真实 token-bucket 429 + `RateLimit-Remaining`），提交 `b9cc63e`/`07748b0`/`b7e0924` |
| D3 审计导出+用量+计费 | #55 | ✅ 机制已落（D 未正式关闭） | `internal/api/audit_usage.go`（GET /v1/audit、/v1/usage）；`internal/app/d_audit_usage.go`（usage_record 录制）；**`internal/app/d3_audit_usage_test.go` 专用数值测试**；`group_by=agent` 已改为 `agent_session` JOIN 的**真 agent 聚合**（两会话同 agent → 1 桶 turns/tokens 求和断言） |
| D4 可观测闭环+告警 | #49 | ✅ 机制已落（D 未正式关闭） | `internal/app/access.go` refreshMetrics 12 series + `/metrics`；`acp_rate_limited_total` 接线；修 escalations_open 状态误报；`alerts.yml`(9 规则) 解析 OK；`internal/app/d4_test.go` |
| D5 故障演练 | #52 | ✅ 机制已落（D 未正式关闭） | crash 恢复无重复升级 / DB 断 503 恢复 / 写失败 503 干净 / sender 死信不丢不重 / 慢消费者隔离 / 重复 webhook 单回合 |
| D6 安全评审 | #53 | ✅ 机制已落（两轮 SSRF 修复；D 未正式关闭） | SSRF `CheckURL`、插件 no-shell argv+env_allow、内容寻址、OB2 递归脱敏；`internal/object-store/d6_test.go`；`docs/07-security-ops.md` §13 评审结论/残余低危/依赖扫描；**`govulncheck ./...` 复跑 = No vulnerabilities（2026-12-01）** |
| D7 发布门+drain | #54 | ✅ **机制 PASS；独立 VERDICT 未成立** | `scripts/release_gate.sh`(9 步 fail-closed) 实跑 `RELEASE GATE: PASS`；`TestD7_GracefulDrainConvergesInFlight`（必须 `turn.cancelled`）+ `TestD7_GracefulDrainForceFailsAbandoner`（`DrainTimeout=1ns` → durable `turn.failed{code=drain_timeout}` + session failed）均 PASS |
| D-G3 独立验证 | #51 | **未成立：4 轮均为自派子代理（非独立）** | 四轮对抗式复验：302 SSRF FAIL→修、mapped-unspecified FAIL→修、三轮 PASS、最终轮 PASS；机制绿，但主体独立性不成立 → D 未正式关闭 |

**一句话**：A0–C 全部独立 PASS 并关闭；**D 的 D1–D7 机制在 `295d03e` 复跑全绿，但 4 轮复验由实现方自派子代理执行，独立 VERDICT 未成立、D 未正式关闭**（待外部独立验证方署名 PASS）；post-D 硬化继续推进，GA 全量项按 §3.8 诚实延后。

---

## 3. 立即续作清单（从零开始，按序执行）

> 你（接手的 agent）是 **team-lead**。纪律：**唯一写者** 做实现，**独立只读验证者** 做判定，**你不自评通过**。

### 第 0 步：确认树可编译（可能因上次关机中途写入而半成品）
```bash
cd /Users/mac/hive/acp_prod
go build ./... && go vet ./...
```
若报错，先修完在途编辑（最可能涉及 `internal/api/api.go`、`internal/ports/types.go`、`internal/object-store/store.go`）。

### 第 1 步：补 D2 逐维测试 + 收尾 D3/D6/D7（**已完成，b7e0924**）
D2 五维接线（`internal/api/api.go:403-406` workspace/token/endpoint/session + `internal/app/runtime.go` sender 维 + `cmd/server` env）已由单写者收尾：
- **`TestD2_*` 逐维真实测试**：api 四测（层序/短路/关闭/endpoint-session 隔离）+ app 真实 token-bucket 四维（session/token/workspace/endpoint；含 `Retry-After`/`RateLimit-Limit`/`RateLimit-Remaining` 与 `scope` 指标）+ sender 维（defer dispatch）。全部 PASS。
- 各维语义核查完成：session 维作用于 `/{id}/...` 会话级路由；endpoint 维按 method+路由模板共享桶；sender 维在 Reserve 前回流 `retrying/rate_limited`（不扣配额、不调 transport）。

已完成收尾：
- D3：`group_by=agent` 已按 `agent_session` JOIN **真聚合**（不再是 session 代理），数值断言 turns/tokens 求和。
- D6：`docs/07` §13 评审结论+残余低危+`govulncheck`（复跑 No vulnerabilities）已落。
- D7：`scripts/release_gate.sh` 已实跑 `RELEASE GATE: PASS`；drain 收敛（必须 `turn.cancelled`）+ 放弃者（`turn.failed{code=drain_timeout}`）两测 PASS。

### 第 2 步：team-lead 亲自跑门（树静默后，不要在写入中跑）
**2026-12-01T17:08Z 已在 b7e0924 实跑：`make a0` → PASS；`release_gate.sh` → `RELEASE GATE: PASS`（9/9，closure 34/34、consistency 35/35）；`govulncheck` → No vulnerabilities。** 复跑命令：
```bash
make a0
CGO_ENABLED=0 go test -count=1 ./...
CGO_ENABLED=0 go test -count=1 -race ./internal/{scheduler,webhook-matcher,api,app,supervisor,sender-transport,channel-host,plugin-host,mcp-adapter,cli,observer}/
bash scripts/check_deps.sh
python3 contracts/check_closure.py          # 期望 37/37
python3 contracts/check_consistency.py      # 期望 35/35
bash scripts/release_gate.sh                # 期望打印 RELEASE GATE: PASS
```
再抽跑各判据命名测：`TestTenantIsolation`、`TestD5_*`、`TestD3_*`、`TestD4_*`、`TestD6_*`、`TestD7_GracefulDrain*`、`TestD2_*`（D2 新增）。

### 第 3 步：派独立 D-G3（默认 FAIL，只读，探针 /tmp 用后删）
**2026-12-01T17:12Z 已派独立 verifier 在 b7e0924 上复验**（D1–D7 + A0–C 无回归 + `release_gate.sh` 实跑 + 反向检查），等待 `VERDICT`。若需重派，让独立验证者（`verifier-a2` 或新起）逐条复验 `STATUS.md` §3.8 D1–D7 + A0–C 无回归 + `release_gate.sh` 实跑，出 `VERDICT`。
- **未 PASS 前**：#46 不关闭、不得宣称「D 通过 / GA 可发布」。
- 若 FAIL：按 file:line 修，重复第 2/3 步。

### 第 4 步：关闭 D（仅当 D-G3 PASS）
更新 `STATUS.md`（§2 D 行→已完成、§3.9 D 独立复验 PASS、§6 关闭快照）、`README.md` 状态行、`log.md` 顶部条目；标记 #46/#48/#53/#54/#51 完成。

---

### 第 5 步：post-D 硬化（须先取得独立验证结论）
D 机制在 `295d03e` 全绿，但独立 VERDICT 未成立、**D 未正式关闭**。之后只做非阻断硬化，不重开 D 机制：
- `migrate.Open`：`busy_timeout` 先于 `journal_mode=WAL` + BUSY 有界重试，修复 pre-existing 重开 flake；回归 `internal/platform/migrate/migrate_busy_test.go`。
- `contracts/openapi.yaml`：补 `/v1/audit`、`/v1/usage`；`docs/04`/`docs/16` 命名对齐；`usage show`/`audit export` 已于 P1（`59b8da5`）接线。
- 产品口径待定：选项 B（W4 时延断言门控到专用 perf 作业）；usage 回填与 turn 状态投影已由 P5 关闭。

## 4. 团队与协作设置（冷启动需重建）

上次会话团队 `acp-prod`（配置在 `.opcteam/teams/acp-prod/config.json`，任务板在 `.opcteam/tasks/acp-prod/`）。角色：
- **team-lead**（你）：不写业务代码；定义判据、收 owner、跑门、派验证、落报告。
- **b-impl**：**唯一写者**（承担 C、D1/D3/D4/D5/D6/D7 实现）。
- **verifier-a2**：**独立验证者**，默认 FAIL、只读、探针用后删。
- 冻结 worker：`p1-runtime / p2-automation / p3-integrations / p5-platform / p6-access / a3-impl`——**全部硬冻结**，只许拒绝自动派单，不许写。

**已知噪声与对策**：
1. **自动派单**持续把任务误派给冻结 worker → 它们已按冻结令拒绝。对策：把任务 `owner` 收紧到 b-impl/verifier-a2，并广播「D 由 b-impl 单写者，其余冻结」。
2. **时区错觉**：本机时钟 `date` 显示 UTC，但文件 mtime 是本地 **UTC+8**。`ls -l` 看到的 21:29 = 13:29Z。曾导致 b-impl 误判「有第二个写者」——实际只有它一个。核对用 `ls -l --time-style=+%s` 换算。
3. **Watchdog cron**：`3da8608d`（`2-59/5 * * * *`，durable）每 5 分钟要求把五段报告**追加**到 `STATUS.md` §6（只追加不覆盖），7 天自动过期。冷启动若要恢复，可重建同等 cron；不需要则忽略。协议文本明确要求「A2 未独立验证通过就写未通过」，沿用同精神对当前门。

---

## 5. 仓库地图（关键路径）

- 状态与证据（单一事实源）：
  - `STATUS.md` — 运行状态快照；**§3.8 = D 出口判据（开工前写定）**；§6 变更记录（追加）。
  - `log.md` — 目录更新日志（最新在前）。
  - `README.md` — 产品/架构总览 + 当前状态行。
- 计划与设计：`architecture/implementation-plan.md`（阶段出口）、`architecture/{port-contracts,data-schema,layering-and-modules,traceability}.md`、`detailed-design/*.md`、`docs/00..18*.md`、`docs/06-roadmap.md` §5 发布门。
- 契约：`contracts/openapi.yaml`（含 `x-acp-tool/scope/risk`）、`contracts/mcp-tool-catalog.md`、`contracts/check_closure.py`(37/37)、`contracts/check_consistency.py`(35/35)。
- 代码（**已提交**：`85046c0` 整体 A0–C + D 检查点、`1f2d3de` D2 接线、`b9cc63e`/`07748b0` D2 逐维测试、`b7e0924` D3 agent 真聚合/D2 真实桶/D7 放弃者/agent env、`4020363` SSRF 逐跳+拨号钉扎+插件 env fail-closed、`6e42972` IPv4-mapped 归一化、`295d03e` A2 投影确定性 + SSRF 硬化；提交时门禁均通过、工作树干净）：
  - 组装根 `internal/app`；接入面 `internal/api`；端口 `internal/ports`（只含接口/契约类型）。
  - 20 实现包互不 import，依赖单向：接入面→控制面→运行时→存储。
  - D 新增文件：`internal/app/{tenant_isolation_test.go,d_audit_usage.go,d3_audit_usage_test.go,d2_test.go,d4_test.go,d5_fault_test.go,d7_drain_test.go}`、`internal/api/audit_usage.go`、`internal/object-store/d6_test.go`、`internal/sender-transport/d5_fault_test.go`、`cmd/server/main_test.go`、`alerts.yml`、`scripts/release_gate.sh`。

---

## 6. 源码硬约束（违反即阻断，见 `OPCTEAM.md`）

- 跨模块只经 `internal/ports`；`internal/api` 只 import ports；组装只在 `internal/app`；20 实现包互不 import。
- 单 SQLite 写者（`SetMaxOpenConns(1)`）；**事件一律在 COMMIT 之后发送**（A2 曾因事务内发事件在单连接自阻塞约 2s）。
- 可能阻塞的调用带 `ctx` 截止时间；队列/缓冲/响应体有界；错误带稳定 `code`。
- **不改松或删除既有测试/断言**；每个手工抓到的错误固化为回归（准则 5）。
- 先改端口/DDL 文档（`architecture/port-contracts.md`、`architecture/data-schema.md`）再改实现；保持 `check_closure`/`check_consistency` 绿。
- 端点/机制同步 `contracts/openapi.yaml` + docs。

---

## 7. 诚实边界（已知、非伪造；禁止宣称已满足）

- **MCP stdio/HTTP 传输已接线**：`cmd/acp-mcp` 支持 stdio 与 `--http /mcp`（Bearer、`Mcp-Session-Id`、scope 过滤、`surface=mcp` 审计）；**未接** `session/new` 注入与 `mcp_token` 会话级签发，故「agent 经真实 MCP 线上跑」仍不宣称。
- CLI token 用 0600 文件，**keychain 未连**；`--output` 仅 `raw/json`。
- DBProvider 的 SQLite `DocStore` 与 db-authoritative 为**预留**（C3 明示不验收）。
- 邮件为本机 SMTP sink（**无真实 SPF/DKIM/DMARC、明文无 TLS**）；通道为 in-process（**无真实 Telegram/Slack E2E**）。
- **GA 全量项本环境不可达**（按 `STATUS.md` §3.8「诚实延后」）：多副本 HA / scheduler leader（需 Postgres，v1 是单机）、3 个真实 ACP agent E2E、真实 Telegram/Slack/外呼邮件 provider、TypeScript SDK、公开 API 站点。
- 因此 **D 的通过口径 = 加固机制落地 + 发布门绿 + 故障演练过 + 安全评审无高危**，**不是**完整 GA 产品。报告必须显式列延后清单，不冒充。

---

## 8. 一分钟速览（TL;DR）

1. A0–C 独立 PASS；**D 机制在 `295d03e` 全绿，但独立 VERDICT 未成立（自派子代理 4 轮复验），D 未正式关闭**——待外部独立验证方署名 PASS。
2. 冷启动先 `go build ./...`，确认工作树干净；HEAD 见 `git log`（post-D 硬化提交在其后）。
3. post-D 只剩非阻断硬化（migrate 重开 flake、openapi D3 端点、审计 cursor 等），**不再重开 D**。
4. 验收以独立验证者回传的 VERDICT 与可复跑证据为准；看门狗/自报不作为验收。
5. GA 全量项（多副本 HA/Postgres、3 真实 agent、真实 provider、TS SDK、公开 API 站点）如实列为延后。
6. 不做：自评通过、放宽断言、伪造证据、把模拟当真实。
