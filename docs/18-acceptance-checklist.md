---
type: Reference
title: "验收清单矩阵 · 交付进度"
description: "功能点 / 业务线 / 产品面三张验收矩阵；数字由 scripts/gen_acceptance_matrix.py 生成并 --check 防漂移"
tags: [acceptance, matrix, governance]
status: living
---

# 验收清单矩阵 · 交付进度

> 独立维护的验收盘点：116 条 FR 的逐条追溯见 [architecture/traceability.md](../architecture/traceability.md)（FR → 模块 → 端口 → 表/契约）；本文件按**功能域 / 业务线 / 产品面**汇总，由 `scripts/gen_acceptance_matrix.py` 生成数字并校验，手工只维护状态与缺口。
>
> 状态列严格区分「机制已落」与「独立 VERDICT」：D 的机制在 `295d03e` clean-room 全绿，但 4 轮复验由实现方自派子代理执行，独立 VERDICT 未成立、**D 未正式关闭**；A0–C 的原始验证也来自同一派单模式，来源待外部复核。

<!-- BEGIN:auto -->
| 指标 | 实测 |
|---|---|
| FR 总数 | 116 |
| `/v1` 路由 | 108 |
| OpenAPI path / op | 59 / 80 |
| OpenAPI 已路由 | 80 / 80（缺 0） |
| MCP 工具已路由 | 25 / 25 |
| 测试函数 | 558（internal）/ 560（internal+cmd） |
| CLI case 标签（含嵌套） | 91 |
| docs（00–18） | 19 |

缺口（OpenAPI op 无实现路由）：
- 无

FR 域计数（供 §1 行校验）：
- `FR-A1–A5（5）`
- `FR-ACC1–ACC6（6）`
- `FR-C1–C8（8）`
- `FR-CFG1–CFG12（12）`
- `FR-CLI1–CLI6（6）`
- `FR-E1–E5（5）`
- `FR-ENV1–ENV5（5）`
- `FR-MCP1–MCP7（7）`
- `FR-OPS1–OPS5（5）`
- `FR-S1–S9（9）`
- `FR-SEN1–SEN18（18）`
- `FR-SND1–SND9（9）`
- `FR-T1–T6（6）`
- `FR-TR1–TR7（7）`
- `FR-W1–W8（8）`
<!-- END:auto -->

## 1. 功能点清单矩阵

### 1.1 功能域汇总

| 功能域 | FR（数量） | 主要实现 | 对外面 | 验收证据 | 状态 / 缺口 |
|---|---|---|---|---|---|
| 会话托管与生命周期 | FR-S1–S9（9） | `supervisor`、`agent-adapter` | `/v1/sessions`、MCP `acp_session_*` | `TestSessionListCursorAndFilters`、`TestA1_1_FullLifecycle`、`TestTenantIsolation` | 机制已落；`DELETE` 已路由（Close）；`PATCH` 支持 `name`/`metadata`/`permission_policy`/`supervision.enabled`（P12） |
| 回合与 FIFO | FR-T1–T6（6） | `supervisor`、`turn-queue` | `/v1/sessions/{id}/turns`、`/v1/turns/{id}`、cancel | `TestReadSurfacesTurnsAgentsTriggerRuns`、`TestA1_1_FullLifecycle` | 机制已落；读写面已补 |
| 触发与调度 | FR-TR1–TR7（7） | `scheduler` | `/v1/triggers`、`/v1/triggers/{id}/runs` | `TestA2_WebhookAndTriggerEndToEnd`、`TestReadSurfacesTurnsAgentsTriggerRuns` | 机制已落 |
| Webhook 入站 | FR-W1–W8（8） | `webhook-matcher`、`sender-transport` | `/v1/webhook-endpoints`、`/hooks/{key}` | `TestW3_DedupReturnsSameDeliveryAndInjectsOnce`、`TestD6_RedirectToMetadataRejected` | 机制已落；真实第三方验签未做 |
| 出站消息与回复 | FR-SND1–SND9（9） | `sender-transport` | `/v1/senders`、`/v1/messages`、MCP `acp_message_*` | `TestSND_AcceptRejectsHeaderInjection`、`TestD2_SenderDimensionDefersDispatch` | 机制已落；真实 provider 外呼延后 |
| 双向通道 | FR-C1–C8（8） | `channel-host` | `/v1/channels`、`/v1/channel-bindings` | `TestC3_BoundedQueueDropsOldest`、`TestC8_ChannelIsolation` | 机制已落；真实 Telegram/Slack E2E 延后 |
| 监督与升级 | FR-SEN1–SEN18（18） | `sentinel-evaluator`、`notifier` | `/v1/escalations`、supervision | `TestParkEscalateReply_A31`、`TestRestartNoDuplicateNotification_A33` | 机制已落；callback 已接 `netpolicy` |
| 审批 | FR-A1–A5（5） | `approval-service` | `/v1/approvals` | `TestApprovalLifecycle_A3`、`TestDecideRejectsAgent_A35` | 机制已落；MCP 明确不暴露 decide |
| 事件与订阅 | FR-E1–E5（5） | `event-bus-outbox`、`app` | `/v1/events`、`/v1/event-subscriptions` | `TestEventBusFanoutAndFilter`、`TestEventSubscriptionCRUDAndDelivery`、`TestEventSubscriptionReplayDeadDelivery` | 机制已落（P2：CRUD、HMAC、重试/死信、指标；P9：单条 dead 投递 replay） |
| 配置与文件面 | FR-CFG1–CFG12（12） | `config-reconciler`、`app` | `/v1/config`、`/v1/agents`、`*.json` | `TestAcceptance_C2`、`TestApplyAllOrNothing`、`TestAgentCRUDAndSessionUsesRegisteredAdapter` | 机制已落；P3 多适配器注册表已落 |
| MCP 面 | FR-MCP1–MCP7（7） | `mcp-adapter`、`mcp-transport` | stdio + Streamable HTTP、25 工具 | `TestMCPStdioTransportRealWire`、`TestMCPHTTPTransportRealWire`、`TestHTTPTransportAndScopeFiltering`、C3b | 25/25 路由；HTTP/scope 过滤/`surface=mcp` 审计已落；`mcp_token` 签发/撤销与动态鉴权已接；`session/new`/`resume` 注入已接（P12） |
| 访问控制与限流 | FR-ACC1–ACC6（6） | `authn-authz`、`resource-store` | `/v1/keys`、`/v1/whoami`、429 | `TestD2_RealTokenLayerStillLimits`、`TestTenantIsolation` | 机制已落 |
| 环境与隔离 | FR-ENV1–ENV5（5） | `authn-authz`、`netpolicy` | env scope、SSRF 策略 | `TestTenantIsolation`、`TestD6_ForbiddenIPMappedAndSpecialForms` | 机制已落 |
| CLI | FR-CLI1–CLI6（6） | `cli`、`cmd/acp`、`cmd/acp-mcp` | `acp（87 个 case 标签，含嵌套）`、`acp-mcp` | `TestAcceptance_CLI5_FollowCursorResume`、`TestCLI4RetryReusesKeyOnServerError`、`TestCLI_UsageAndAuditExport`、`TestCLI_AgentsCatalog`、`TestCLI_MessagesReplay`、`TestCLI_ConfigValidateApply`、`TestCLI_MCPTokens` | 87 个 CLI case 标签（含嵌套）；`agents probe/catalog`、`config get/export/status/validate/apply/resolve/rollback`、`messages replay`、`mcp tokens` 已接 |
| 可观测与运维 | FR-OPS1–OPS5（5） | `observer`、`object-store` | `/metrics`、`/healthz`、`/readyz` | `TestD4_MetricsCoverageAndFailureLocatable`、`TestD7_GracefulDrainConvergesInFlight`、`TestP5_TurnStatusProjectionAndUsageBackfill` | 机制已落；usage 回填与 turn 状态投影已于 P5 补齐 |

## 2. 业务线清单矩阵

| 业务线 | 用户结果 | 覆盖功能域 | 主要产品面 | 验收证据 | 状态 / 缺口 |
|---|---|---|---|---|---|
| Agent 托管与多回合 | 建会话、多回合、取消/恢复、重启不丢 | S/T | HTTP + MCP | A1、A2-3、D7 | 机制已落；会话 DELETE 已路由；PATCH 仅投影字段 |
| 自动化触发与 Webhook | 文件/API 定义、签名入站、去重、定时 | TR/W | HTTP + 文件面 | A2、D2、SSRF | 机制已落 |
| 出站消息与回复路由 | 发送、抑制、配额、回复唤醒 | SND | HTTP + MCP | B、D2、D6 | 机制已落；真实外呼延后 |
| 双向通道接入 | 入站消息→回合→有序出站 | C | HTTP + in-process | B、C1–C8 | 机制已落；真实平台 E2E 延后 |
| 人机监督与审批 | park→升级→回复→续跑；审批不可自批 | SEN/A | HTTP + inbox/callback | A3、D5、K1–K6 | 机制已落 |
| 平台治理 | 租户/环境隔离、限流、审计、用量、计费 | ACC/ENV/OPS | HTTP + metrics | D1–D4、release gate | 机制已落；审计 best-effort |
| 开发者与 Agent 界面 | 25 工具、CLI、MCP 接入 | MCP/CLI | stdio + HTTP + CLI | MCP E2E、C3b、CLI 测试 | MCP stdio/HTTP/scope 已验；CLI 87 case 标签（probe/catalog/config read/write/rollback/replay、mcp tokens 可用）；`session/new`/`resume` 注入已接（P12） |
| 运维与发布 | 健康、指标、告警、drain、发布门 | OPS | HTTP + scripts | D4/D7、10 步门 | 机制已落；独立 VERDICT 未成立 |

## 3. 产品面清单矩阵

| 产品面 | 入口 | 实现范围 | 验证 | 缺口 |
|---|---|---|---|---|
| HTTP `/v1` API | `cmd/server` | 104 条 `/v1` 路由；OpenAPI 69 op 中 69 已路由 | 门禁 + app/api 测试 | session PATCH 支持 policy/supervision；`PATCH /v1/sessions/{id}/config` 转发 ACP config option；agent DELETE 为软删（保留历史会话） |
| MCP stdio | `cmd/acp-mcp` | 25/25 工具；JSON-RPC 2.0；bridge 到 `/v1` | `TestMCPStdioTransportRealWire`（9 调用） | 无 |
| MCP Streamable HTTP | `cmd/acp-mcp --http` | `/mcp` POST/GET SSE/DELETE；Bearer + `Mcp-Session-Id`；scope 过滤；`surface=mcp` 审计 | `TestMCPHTTPTransportRealWire`、`TestHTTPTransportAndScopeFiltering` | `session/new`/`resume`/`load` 注入已接 |
| CLI | `cmd/acp` | 87 个 CLI case 标签（含嵌套；db + sessions/turns/triggers/senders/channels/webhooks/plugins/approvals/escalations/messages/bindings/suppressions/supervision/webhook-deliveries/usage/audit/events-subscriptions/agents/config read/write、mcp tokens，含 agents catalog/messages replay/config rollback/resolve） | CLI 测试 | `config resolve` 可用 |
| ACP gateway | `access_mode=gateway` | 配置/契约预留 | — | 真实 ACP server/client wire 未实现 |
| 配置文件面 | `*.json` + `ApplyConfig` | triggers/senders/channels 投影 | A2/CFG 测试 | bindings/supervision 投影待核 |
| Web UI | — | **无（headless）** | — | 无 |
| 文档/契约 | `docs/`、`contracts/` | 19 docs（00–18）+ OpenAPI + 目录 + 闭合检查 | closure/consistency 全绿 | 公开 API 站点延后 |

### 3.1 剩余机制缺口（非路由缺失）

| 操作 | 现状 | 为什么不做「只补路由」 |
|---|---|---|
| `PATCH /v1/sessions/{id}` | **已接线（P12）** | `name`/`metadata`/`permission_policy`/`supervision.enabled`；supervisor 内存记录与 durable row 同请求更新，supervision 同时重写 evaluator policy；`mcp:self` 不能改 supervision。 |
| `session/new` 注入 `acp-mcp` | **已接线（P11/P12）** | supervisor 在 `session/new` 与 `resume`/`load` 注入保留名 `acp_prod`，自动 mint `mcp:self` token；Close/failed/Shutdown 撤销；`resume` 使用新 token。 |
| `mcp_token` 会话级签发 | **已接线（P10）** | DB 只存 SHA-256 hash + prefix；create 明文只返回一次；list/delete 与动态 Bearer 鉴权已验；`session/new` 自动签发/注入已接（P11），`resume`/`load` 重新注入已接（P12）。 |

## 4. 与发布级 DoD / GA E2E 的覆盖关系

### 4.1 PRD §12.1 发布级 DoD（8 条）

| # | 发布级判据 | 本清单对应 | 状态 |
|---|---|---|---|
| 1 | 构建：CGO=0 多平台、无未批准依赖 | 产品面 HTTP/MCP 行；`release_gate` 跨平台构建 | 已验（门禁第 1 步） |
| 2 | 测试：单元/契约/集成/E2E 全绿 | 功能点矩阵「验收证据」列 | 已验（测试函数见 `BEGIN:auto` 块，0 fail） |
| 3 | 契约：OpenAPI/事件/错误/MCP 一致 | C3b/C21/C22 + consistency | 已验（closure 37/37、consistency 35/35） |
| 4 | 安全：依赖/注入/权限/SSRF/隔离 | ENV、SND 行 + `netpolicy` | 已验（D6 14 测 + govulncheck） |
| 5 | 可观测：新端点/worker 有指标/告警 | OPS 行 | 已验（D4 12 指标 + 9 告警） |
| 6 | 文档：API/迁移/runbook 更新 | 本文件 + 19 docs + C11/C21/C22 | 已验（closure C11/C21/C22） |
| 7 | 客户端：CLI/SDK 与 API 共用 fixture | CLI、MCP 行 | **部分**：MCP stdio/HTTP/scope 已验；CLI 87 case 标签（probe/catalog/config read/write/rollback/replay、mcp tokens 可用）；无 SDK |
| 8 | 回滚：迁移可回滚、旧 API 可读新数据 | `release_gate` 第 8 步 | 迁移 up/down/up 已验；数据回滚演练未做 |

### 4.2 PRD §12.2 GA 端到端验收（11 条）

| # | GA E2E | 状态 | 说明 |
|---|---|---|---|
| 1 | CLI 登录 → 3 个真实 agent → 两轮 → 首 token 延迟 | **未执行** | 3 个真实 ACP agent 未接入（§3.8 延后） |
| 2 | trigger + webhook → API 改 → MCP 读 → generation 一致 | **部分** | 文件/API/MCP 各自有测；三面同一 generation 的统一 E2E 未做 |
| 3 | 签名 webhook → 202 → 回合 → WS → email/webhook 各送达 | **部分** | fake agent + in-process 已测；真实 provider 外呼未做 |
| 4 | 重复/重放/错签/过期/超限/无匹配六分支 | 已验 | A2 分支测试 |
| 5 | park → 升级 → 回复 → 续跑；重启后仍在 | 已验 | A3 + D5 测试 |
| 6 | complete → supervision.completed；重复幂等 | 已验 | `TestAppA34_ExplicitCompletion` |
| 7 | response_timeout / duplicate → anomaly → 动作 | **部分** | fake classifier；真实判定器未接 |
| 8 | 并发改 trigger → 409 config_conflict | 已验 | C2/CFG 测试 |
| 9 | dev key 访问 prod → 404；config export/apply | **部分**：跨环境 404 已验；config 读/export/validate/apply 已接线 | D1 跨环境测试；`ACC-07` 读端点 |
| 10 | 杀 agent / 断 DB / 慢 WS / 队列溢出 | 已验 | D5 六演练 |
| 11 | db backup → 还原 → resume/不重复/outbox 不丢 | **部分** | `db backup/check` 已实现；真实还原演练未做 |

### 4.3 PRD §12.3 需求追溯

`architecture/traceability.md` 覆盖 116 条 FR（FR → 模块 → 端口 → 表/契约）；closure C16 校验覆盖，C21 校验本清单的 FR 域计数与实现一致。**结论：追溯面已覆盖；独立 VERDICT 仍未成立。**

## 6. 交付批次与完成定义（DoD）

每个批次必须同时满足：代码/契约 + 判别性测试（新码过、旧码失败）+ 必要 `-race` + 文档同步 + `make a0`/`release_gate` 绿 + 可复跑证据；未列缺口不得用「机制已落」代替交付。

### P1 CLI `usage show` / `audit export` — **已交付（本轮）**

- [x] `GET /v1/usage` 支持 `session_id`、`agent_id` 服务端过滤（含 `group_by=day` 的 agent join）。
- [x] `GET /v1/audit` 支持 `action` 子串过滤；游标分页保持不变。
- [x] `acp usage show` 映射全部过滤参数；非法 `--group-by` 本地拒绝。
- [x] `acp audit export` 实现 `--all` 游标遍历、`--format json|ndjson`、`--out` 0600、`--type`→action、`--actor/--resource/--from/--to/--limit`。
- [x] 回归：`TestD3_UsageSessionAndAgentFilters`、`TestCLI_UsageAndAuditExport`；`go test ./internal/cli ./internal/app` 通过。
- [x] `docs/04`、`docs/16`、`docs/18`、OpenAPI 参数同步。

### P2 事件订阅投递 — **已交付（本轮）**

- [x] `POST/GET/PATCH/DELETE /v1/event-subscriptions` 落库/读回；`secret` 只接受 `env:`/`file:` 引用，不落明文。
- [x] 投递 worker：按 `active` 订阅过滤事件、HMAC-SHA256 签名、1m/5m/30m/2h/6h/24h 重试、6 次后死信并 `paused`、走 `netpolicy`。
- [x] 测试：`TestEventSubscriptionCRUDAndDelivery`（真实 TLS callback、签名校验、turn.completed fan-out、重启不重放）、`TestEventSubscriptionRejectsInsecureAndMissingSecret`。
- [x] 指标：`acp_event_subscriptions_active`、`acp_event_subscription_deliveries_total`、`acp_event_subscription_dead_total`。
- [x] `docs/04`、`docs/07`、`docs/14`、OpenAPI、本清单同步。

### P3 Agents C/U/D + 多适配器注册表 — **已交付（本轮）**

- [x] `agent` 注册表：启动加载 + CRUD 动态更新；`AgentSpec` 带 `AgentKey/WorkspaceID/EnvironmentID`，supervisor 按会话选择适配器。
- [x] `POST/PATCH/DELETE /v1/agents` 与会话可用性一致；删除为软删（`deleted_at`），存在活跃会话时 409，历史会话保留。
- [x] 测试：`TestAgentCRUDAndSessionUsesRegisteredAdapter`（API 建 agent → 会话用它跑回合 → 活跃删除 409 → 关闭后软删 → 404）；`-race` 30/30。
- [x] 迁移 `0004_agent_soft_delete`；`docs/18`、OpenAPI、`architecture/data-schema` 同步。

### P4 MCP Streamable HTTP / scope / 审计 — **已交付（本轮）**

- [x] HTTP 传输（POST/GET SSE/DELETE，`Mcp-Session-Id`、Bearer）。
- [x] `tools/list` 按 token scope 过滤；`tools/call` 拒绝越权。
- [x] `surface=mcp` 审计字段；与 stdio 共用同一 bridge。
- [x] 测试：真实 HTTP 客户端 initialize/list/call/断线（`TestMCPHTTPTransportRealWire`）。
- 注：`session/new` 注入 `acp-mcp` 与 `mcp_token` 会话级签发不在本批 DoD，仍在 §3.1/§6 登记。

### P5 运维残余 — **已交付（本轮）**

- [x] usage recorder 启动时从 durable `turn.completed` 事件**重算** `usage_record`（绝对聚合，不是增量；重启不丢不重）。
- [x] `turn` 状态由 `turn.started/completed/failed/cancelled` 事件投影（live + 启动回填）；状态值为 `queued/running/succeeded/failed/cancelled`，`started_at`/`ended_at`/`error` 同步。
- [x] 回归：`TestP5_TurnStatusProjectionAndUsageBackfill`（实时状态 + 删除 usage 后重启回填为 1 次，非 2 次）。
- [x] 文档：本清单、`STATUS`、`log`、`handoff` 同步。

### P8 配置读端点 / Agent catalog-probe / 独立验收工程 — **已交付（本轮）**

- [x] `GET /v1/config`、`GET /v1/config/export`、`GET /v1/config/status`；未配置 ConfigDir 稳定返回 `configured=false`。
- [x] `GET /v1/agent-catalog`、`POST /v1/agents/{id}/probe`；probe 只检查可执行文件，不启动进程、不冒充 ACP 握手。
- [x] CLI `config get/export/status`、`agents probe` 接线；当时 case 计数见对应提交，当前为 85（§7）。
- [x] 当时 `acceptance/` 17 个黑盒场景 17/17；当前基线已扩展到 19/44（见 §7）。
- [x] 测试：`TestConfigStatusSurface`、`TestAgentCRUDAndSessionUsesRegisteredAdapter`；门禁 closure 37/37、consistency 35/35、claims PASS。
- 未做：MCP `session/new` 自动注入（后续 P11 已补）。

### P9 Message/Event replay + Agent catalog CLI — **已交付（本轮）**

- [x] `POST /v1/messages/{id}/replay`：按原 target 重新 accept，`replay:<id>` 幂等键；重复调用返回同一新消息 duplicate。
- [x] `POST /v1/event-subscriptions/{id}/replay`：只接受 dead outbox 投递，重置 pending/attempts=0，订阅恢复 active；非 dead 422、未知/跨环境 404。
- [x] CLI `agents catalog`、`messages replay --id`；独立 `ACC-17` 真实 HTTP 验证消息重放幂等与列表可读。
- [x] 列表读取修复：`GET /v1/messages` 对 accepted 消息的 NULL 列做 COALESCE，不再 500。
- [x] 测试：`TestReplay_CreatesOnceAndPreservesTarget`、`TestB5_AppMessageReplay`、`TestEventSubscriptionReplayDeadDelivery`、`TestCLI_AgentsCatalog`、`TestCLI_MessagesReplay`；目标包测试 PASS。
- [x] 独立验收 `ACC-20`：真实 HTTP replay 后 outbox `dead→pending/attempts=0`；第二次 422、未知 delivery 404。event replay 的回调后网络投递不在 handler 内触发。

### P10 Config validate/apply + MCP token lifecycle — **已交付（本轮）**

- [x] `POST /v1/config/validate` 与 `POST /v1/config/apply`：`merge|replace`、`dry_run`、原子文件写入、失败恢复；未配置 `ConfigDir` 返回 501。
- [x] `GET/POST/DELETE /v1/mcp-tokens`：会话绑定、`self|operator|admin` 预设、SHA-256 hash + prefix、明文只返回一次、撤销/过期立即 401。
- [x] 动态 Bearer authenticator：静态 API key 不受影响；`mcp:self` 绑定自身会话，不能枚举 token、不能修改 supervision policy。
- [x] 独立验收：`ACC-18` 真实 server 验证 token 生命周期；`ACC-19` 真实 server + `--config-root` 验证 validate/dry-run/apply 与文件落盘；全套 **19/19**，FR **44/116**、72 GAP。
- [x] 测试：`TestMCPTokenLifecycleAndDynamicAuth`、`TestMCPTokenExpiryValidationAndCrossEnv`、`TestConfigValidateAndApply`、`TestConfigApplyMergeAndReplace`、`TestConfigApplyRestoresOnProjectionFailure`、`TestMCPTokenSecretMigration`；目标包 PASS。
- 未做：`resume` 重新注入（后续 P12 已补）；config `resolve`（后续 P30 已补）/`rollback`（后续 P13 已补）；config apply 的跨子系统 projection 不是单事务（文件会恢复，已提交 resource-store 行不自动回滚）。
- P11 补齐：`session/new` 自动注入 + Close/failed/Shutdown 撤销；CLI config validate/apply 与 mcp tokens ls/create/revoke；事件/错误文本不含明文 token。

### P11 session/new MCP 注入 + CLI 管理面 — **已交付（本轮）**

- [x] supervisor `MCPServers`/`RevokeMCPToken` seam；`session/new.mcpServers` 注入 `acp_prod`，`--mcp-command`/`--mcp-api-url` 可用，token 只经 env。
- [x] Close、turn failed、provisioning failure、Shutdown 撤销 token；mint/注入失败 fail closed，不启动进程。
- [x] CLI `config validate --file`、`config apply --file`（`--dry-run`/`--mode`/`--yes`）；`mcp tokens ls/create/revoke`。
- [x] 真实 app/supervisor 测试捕获 `session/new.mcpServers`，验证 token 可鉴权、关闭后撤销、无明文事件；CLI 当时 83 case；独立验收当时 20/20，FR 44/116、72 GAP（当前基线见 §7）。
- 未做：resume 的第三方 gateway server 合并；`mcp tokens` 的 TTL 上限/分页。

### P12 resume MCP 注入 + session PATCH 策略 — **已交付（本轮）**

- [x] `session/resume`/`session/load` 携带 `mcpServers`，resume 前撤销旧 token、失败撤销新 token；adapter 不支持时 fail closed。
- [x] `PATCH /v1/sessions/{id}` 支持 `permission_policy` 与 `supervision.enabled`；supervisor 内存、agent_session、supervisor_policy 同步，失败补偿。
- [x] `mcp:self` 不得修改 supervision；trigger 仅可操作 target.session=绑定会话，Webhook/投递 fail-closed。
- [x] 测试：`TestMCPInjectionResumeMintsFreshToken`、`TestMCPInjectionResumeLoadFallbackCarriesServers`、`TestSessionPatchPermissionPolicyChangesDecision`、`TestSessionPatchSupervisionTogglesEvaluatorPolicy`、`TestSessionPatchRollsBackOnStorageFailure`。
- 未做：`resume` 的第三方 gateway MCP server 合并；session PATCH 对已运行进程的权限策略热重载仅影响后续决策。

### P13 Config generation rollback — **已交付（本轮）**

- [x] `config_snapshot` 持久化结构 + migration 0006；成功 apply 记录文档快照，重启后恢复 generation floor。
- [x] `POST /v1/config/rollback` 默认上一代、可选 `to_generation`；经同一 validate/write/projection 路径，生成新可审计 generation；未知/无历史 404/409。
- [x] CLI `config rollback [--to <generation>] [--yes]`；`config resolve` 已由 P30 落地。
- [x] 测试：`TestConfigRollbackGenerations`、`TestConfigRollbackErrors`、`TestConfigRollbackHistorySurvivesRestart`（真实 ConfigDir/SQLite、历史/默认/未知/未配置/文件还原）；`config` 目标包 PASS。
- [x] 独立验收 `ACC-27`：真实 HTTP 两次 apply 后 rollback，文件内容恢复到上一代，旧 generation 不可变；未知 generation 404。
- 未做（P13 时）：config `resolve` 的独立黑盒冲突注入（后续 P39 已由 ACC-58 覆盖）；rollback 仍是补偿式跨存储，不是单 SQL 事务。

### P14 mcp:self trigger/webhook 边界 — **已交付（本轮）**

- [x] `TriggerTargetSession` 用与 run loop 同一 canonical target 解析；self create/patch 只能指向绑定会话，list 过滤，foreign get/patch/delete/run/runs 404。
- [x] Webhook endpoint/delivery 无会话所有权，self 的 create/list/get/patch/delete/delivery list/replay 全部 403；operator/admin 不变。
- [x] 测试：`TestMCP_SelfTokenScopedToOwnTriggers` 真实 self token HTTP 验证 own CRUD/run、foreign 404、list 过滤、foreign/missing/ephemeral target 403、webhook 全 403。
- 未做：Webhook 端点不增加 session 所有权列；self 因此不能管理 webhook（有意 fail-closed）。

### P15 Turn worker idle wakeup race + acceptance mapping — **已交付（本轮）**

- [x] 修复 supervisor worker 在 `no_turn` 的 idle/exit 窗口：删除 `workers[sessionID]` 后重查队列并补 `kick`，避免外部 enqueue 观察到旧 worker=true 后丢失唤醒（ACC-23 偶发 queued 的根因）。
- [x] ACC-21 映射 `FR-W5`（单 endpoint 多 trigger 扇出）与 `FR-W8`（secret 轮换旧/新双读）；ACC-27 映射 `FR-CFG9`；独立验收仍 **27 个用例**。
- [x] 全量验收连续 3 次 **27/27 PASS**；FR **55/116**、61 GAP；`make a0`/`release_gate` PASS。
### P16 独立验收广度扩展 — **已交付（本轮）**

- [x] 新增 `ACC-28` Sender/suppression 控制面（`FR-SND1/FR-SND9`）、`ACC-29` channel/binding 生命周期（不声明 FR）、`ACC-30` session list filter/PATCH/turn 幂等（`FR-T5`）、`ACC-31` config 悬空引用指针与导出保密（`FR-CFG2/FR-CFG11`）。
- [x] 全量验收 **31/31 PASS**；FR **59/116**、57 GAP；连续复跑无 flake。
- 未做：未配置真实 transport，reserve/suppressed/quota/verify 投递路径与 channel replace/启动/停止未断言；ACC-29 不声明 FR。
### P17 Supervision/config 独立验收扩展 — **已交付（本轮）**

- [x] `ACC-32` 确定性 park 原因映射（ask_user→question、permission→permission、error→blocker、channel_reply 不升级、同签名 tick 不重复）；映射 `FR-SEN17/SEN3/SEN8`。
- [x] `ACC-33` Supervision 策略门控（enabled=false 不动作、escalate_on_hard_blocker=false、max_nudges=0→heartbeat）；映射 `FR-SEN11/SEN3`。
- [x] `ACC-34` 多文件 config 全有或全无（合法 senders + 悬空 sessions 整体 422，generation/hash/files/projection 不变）；映射 `FR-CFG5`。
- [x] 全量 **34/34 PASS**，FR **64/116**、52 GAP；连续两次全量复跑无 flake；`--case` 不覆盖 latest.*。
- 未做（P17 当时）：S4/S5 无公开 suspend/resume 入口；S7/S8/S9 需要能协商不同 ACP 版本/声明 configOptions/发起 fs/terminal/auth 的 fixture；CFG4/6/8/12 v1 file provider 未暴露 watch/hot_reload/file_missing 公共面。后续 **P37/P38 已覆盖 S8/S9、S2**，**P36 已覆盖 CFG12**，**CFG4/6/8 已由 ACC-42/43 覆盖**，**CFG7 已由 ACC-58 覆盖**；S7 已由 ACC-61 覆盖；ENV4/5 仍为 GAP。
### P18 Session suspend/resume public lifecycle — **已交付（本轮）**

- [x] `POST /v1/sessions/{id}/suspend`：回收 agent 进程、会话保持可恢复；运行中回合/已关闭 409；mcp:self 只能操作自身会话。
- [x] `POST /v1/sessions/{id}/resume`：复用既有 ACP 会话，不新建；持久化 `persistingSupervisor` 状态；MCP 注入路径由 fake-agent 的 resume MCP 能力覆盖。
- [x] OpenAPI 48 paths / 67 ops；docs/04 session 表补齐 suspend；独立 `ACC-35` 真实 HTTP 验证 suspend→suspended、resume→idle、同会话继续 turn。
- [x] 全量验收 **35/35 PASS**，FR **66/116**、50 GAP；`make a0`/`release_gate` PASS。
### P19 Automatic idle reclaim / resident cap — **已交付（本轮）**

- [x] supervisor janitor：`IdleTTL`（`--idle-ttl` / `ACP_PROD_IDLE_TTL`，生产默认 15m）、`MaxResidentSessions`（默认 0）、`ReclaimInterval`（默认 30s）；只回收 `status=idle` 且无 running/queued/in-flight 的会话，复用 `Suspend`，记录保留可 `resume`。
- [x] max resident 是软上限：只淘汰 idle；running/waiting/queued 不回收，活跃数可暂时超过上限。
- [x] 服务停止流程先停 janitor 再 drain；`Store.List` 返回副本；`Prompt` 更新活动时间。
- [x] 测试：`TestFR_S4_IdleTTLReclaimsAndResumes`、`TestFR_S4_ActiveTurnNotReclaimed`、`TestFR_S4_QueuedTurnNotReclaimed`、`TestFR_S4_MaxResidentEvictsLRUIdle`、`TestFR_S4_WaitingNotReclaimed`、`TestFR_S4_DisabledDoesNothing`、`TestFR_S4_ShutdownStopsJanitor`、`TestStoreListReturnsCopies`、`TestFR_S4_RuntimeIdleReclaim`；`go test -race` 目标包 PASS。
- 未做：idle 回收的独立验收黑盒用例（需要带短 TTL 启动参数的独立 server）；max resident 在持续 busy 下为软上限。

### P20 File config watch / hot reload — **已交付（本轮，CLI/env 路径）**

- [x] FileProvider 增加轮询 watcher（默认 500ms poll + 500ms stable debounce），`Capabilities.Watch=true`；忽略 `.acp-prod/` 和 Writeback 回声；ctx 取消关闭 channel。
- [x] Runtime 在初始 ApplyConfig 后启动 watcher；变更经 `configApplyMu` 调用 ApplyConfig，API apply/rollback 不会与 watcher 并发；`Close` 先 stop watcher；非法 JSON 保留上一版 projection，不崩服务。
- [x] `--config-watch` / `ACP_PROD_CONFIG_WATCH`（默认 true）、`--config-debounce` / `ACP_PROD_CONFIG_DEBOUNCE`（默认 500ms）。
- [x] 测试：`TestFileProviderWatchEmitsStableChange`、`TestFileProviderWatchSuppressesWriteback`、`TestRuntimeConfigWatchHotReload`；目标包/`-race` PASS。
- 未做：`acp_prod.json` 的 `hot_reload.enabled/debounce_ms/poll_interval_seconds` 文件字段尚未解析（当前只支持 CLI/env）；ApplyConfig 的语义级失败仍可能保留既有 per-item 部分投影。

### P21 Trigger concurrency/misfire 独立验收 — **已交付（本轮）**

- [x] `ACC-36`：`at`/`delay` 终态调度保持稳定 `next_run_at`/`scheduled_for`，不因非重排 PATCH 重算；触发一次后 auto-complete 并 emit `trigger.completed(one_shot)`；映射 `FR-TR4`。
- [x] `ACC-37`：`max_runs=1` 运行一次后 completed/disabled，后续 run skipped；`expires_at` 过期 skip 并 `trigger.deactivated(expires_at)`；映射 `FR-TR4`。
- [x] `ACC-38`：真实 busy session 上 skip-policy run 被跳过；`at/delay + run_all` 与未知 concurrency 422；interval `run_all` 补跑上限 10；映射 `FR-TR3`。
- [x] 全量 **38/38 PASS**，FR **68/116**、48 GAP；连续全量复跑无 flake；`--case` 不覆盖 latest.*。
- 未做：MCP7 自建 trigger 默认预算/paused_budget、MCP4 高风险审批、SND3 webhook SSRF 公开面（当前实现未提供相应路径）。
### P22 MCP self trigger 预算默认值 — **已交付（部分）**

- [x] `mcp:self` 创建 trigger 时服务端填充 `limits.max_runs=1000`、`limits.expires_at=now+30d`；显式 limits 保留并由 scheduler 校验；PATCH 带 limits 时补齐缺省。
- [x] 达到 `max_runs` 自动停用并 emit `trigger.paused_budget`（同时保留 `trigger.completed` reason=max_runs）；独立 `ACC-39` 真实 self token 验证默认预算、运行一次、第二次 skipped、paused 事件。
- [x] 全量 **39/39 PASS**，FR **69/116**、47 GAP；`make a0`/`release_gate` PASS。
- 未做：`acp_trigger_run` 每会话自触发速率限制；MCP4 高风险审批与 SND3 webhook SSRF 公开面仍为 GAP。
### P23 Webhook Sender SSRF/HTTPS — **已交付（本轮）**

- [x] Runtime 默认装配 outbound webhook `SenderTransport`（安全 client + redirect/dial SSRF 策略）；`UpsertSender` 在持久化前调用 `Verify`，HTTP/私网策略错误返回 4xx，不再静默保存不可投递 sender。
- [x] `ACC-40` 真实 API：`http://127.0.0.1` webhook sender 被拒；`https://example.com` 创建/列出/删除；映射 `FR-SND3`。
- [x] 全量 **40/40 PASS**，FR **70/116**、46 GAP；`make a0`/`release_gate` PASS。
- 未做（P23 时）：每会话自触发速率限制、MCP4 高风险审批（已由 P24/P25 落地）；config `resolve` 独立黑盒冲突注入（已由 P39/ACC-58 覆盖）；P6/D VERDICT、P7 GA 仍未闭环。
### P24 MCP self trigger-run rate limit — **已交付（本轮）**

- [x] `handleRunTrigger` 对 `mcp:self` 增加独立每会话窗口限流（默认 30 次/分钟）；超限返回 429 `rate_limited` + `Retry-After: 1`，不受可选全局 limiter 是否启用影响。
- [x] 测试 `TestSelfTriggerRunBudget`：窗口内 30 次允许、第 31 次拒绝、其他会话独立、非 self 不受影响、窗口后恢复。
- 未做（P24 时）：MCP4 高风险审批（已由 P25 落地）、config `resolve` 独立黑盒冲突注入（已由 P39/ACC-58 覆盖）、P6/D 外部 VERDICT、P7 GA。
### P25 MCP high-risk supervision approval — **已交付（本轮）**

- [x] MCP operator 的 `PUT /v1/sessions/{id}/supervision`（`X-ACP-Surface: mcp`）不再直接写策略，而是创建 `supervision_policy` Approval 并返回 202 `pending_approval`；human 决策后由 runtime `OnDecide` 回调应用策略。
- [x] `mcp:self` 仍在更早的 scope gate 403；MCP operator 自己也不能 decide（无工具/无 decide 授权）。
- [x] 独立 `ACC-41` 真实 operator token 验证 202、pending approval、agent decide 被拒、human approve 后策略生效。
- [x] 全量 **41/41 PASS**，FR **71/116**、45 GAP；`make a0`/`release_gate` PASS。
- 未做（P25 时）：config `resolve` 独立黑盒冲突注入（已由 P39/ACC-58 覆盖）、P6/D 外部 VERDICT、P7 GA；直接 human API 仍可即时写策略（安全边界保持）。
### P26 File hot-reload 独立验收 — **已交付（本轮）**

- [x] `ACC-42` 直接写入临时 config dir 的 `triggers.json`，运行中的 server 由 watcher 自动投影 trigger；写入非法 JSON 后上一版 trigger 仍存在；清理文件与资源。
- [x] 覆盖 `FR-CFG4`（500ms 监听/防抖）与 `FR-CFG6`（热更新不撕裂）；全量 **42/42 PASS**，FR **73/116**、43 GAP。
- 未做：`acp_prod.json` hot_reload 文件字段、CFG8 file_missing、P6/P7。
### P27 Config file_missing 可见性 — **已交付（本轮）**

- [x] `FileProvider` 记住已加载的配置文档；文档从 media 删除后 `MissingFiles` 返回缺失路径。
- [x] `GET /v1/config/status.file_missing` 不再固定空数组，而是报告已删除的 `triggers.json` 等文档；投影保留上一版，避免静默丢失。
- [x] 单元 `TestFileProviderReportsMissingFiles`；独立 `ACC-43` 真实创建/删除配置文档并检查 status。
- [x] 全量 **43/43 PASS**，FR **74/116**、42 GAP；后续 P29 扩充测试基线（当前值见 `BEGIN:auto` 块）。
- 未做：CFG8 的 trigger 本体 `file_missing` 标记、config resolve 独立黑盒注入、P6/P7。
### P28 CLI 备份/DB 完整性独立验收 — **已交付（本轮）**

- [x] `ACC-44` 用真实 `acp db backup --to` 对运行中的 SQLite 执行备份，校验备份文件非空；`acp db check` 退出 0。
- [x] 覆盖 `FR-OPS5` 的单机备份与完整性检查；全量 **44/44 PASS**，FR **75/116**、41 GAP。
- [x] `ACC-38` 的 catch-up 回合等待从 25s 调到 45s（仅验收等待，产品 10-run 硬上限不变），消除宿主高负载下的假失败。
- 未做：RPO/RTO 达标、对象/配置目录整体恢复、config resolve 独立黑盒注入、P6/P7。
### P29 真实 ACP 兼容性 — **已交付（本轮）**

- [x] `POST /v1/sessions` 及所有 `Supervisor.Ensure` 创建路径（API、sessions.json reconciler、ephemeral trigger、gateway）缺省 `workdir` 时统一使用服务进程绝对 cwd；真实 `codex-acp` 的 `session/new` 要求非空绝对 cwd，空值会 502。
- [x] `codeOfError` 将 ACP JSON-RPC `-32603` 归类为 `provider_error`（不再把所有 agent provider 失败伪装成 `internal_error`）；`-32601` 归类为 `agent_method_not_found`。新增 `TestCodeOfErrorProviderFailure`。
- [x] 新增 `scripts/real_acp_smoke.py`：真实 `hermes-acp` 二进制 + 临时 SQLite，创建会话→提交 turn→断言 `succeeded`；实跑 **REAL ACP SMOKE: PASS**。
- [x] `codex-acp` 真实 wire 验证：initialize + session/new（绝对 cwd）成功；prompt 因该账号无模型权限返回 provider 403，归类为 `provider_error`，不是产品 502/internal_error。
- [x] 全量测试（当时基线，当前值见 `BEGIN:auto` 块）；独立验收仍 **44/44 PASS**，FR **75/116**、41 GAP。
- 未做（P29 时）：OPCTEAM 专用 `acp-link` 未安装（本机没有该二进制）；P6/P7、config resolve 独立黑盒注入（已由 P39/ACC-58 覆盖）仍未关闭。
### P30 配置冲突持久化 / resolve — **已交付（本轮）**

- [x] Reconciler 在 CAS 冲突时保存落败文件快照 + 当前已提交文档到 `<config_root>/.acp-prod/conflicts/`（0600、原子写、dot dir 不参与配置扫描）。
- [x] `GET /v1/config/status.conflicts` 返回 open 冲突元数据；`POST /v1/config/resolve {key,strategy}` 支持 `take_file` / `take_api`，未知 404、非法 422、stale 409。
- [x] 测试 `TestReconcilerConflictPreservesBothVersions`、`TestConfigResolveTakeFileReappliesFileVersion`、`TestConfigResolveTakeAPIKeepsCommittedStoreState`、`TestConfigResolveStaleConflictIs409` 等。
- 未做（P30 时）：独立黑盒冲突注入（已由 P39/ACC-58 覆盖）；版本/媒体/冲突文件非跨子系统原子，已在代码注释中如实声明。CLI `config resolve` 已接线。
### P31 Workspace 硬配额 — **已交付（本轮）**

- [x] `ports.WorkspaceQuota` + `resource-store.QuotaStore`：从 `agent_session`/`turn` 派生 workspace 并发会话与 UTC 日回合用量，不新增第二计数器。
- [x] `persistingSupervisor` 在 API、scheduler、webhook、sentinel 的所有 session/turn 创建路径前 fail-closed 检查；429 `quota_exceeded` + `Retry-After` + `retry_after` body；检查器错误 503，不静默放行。
- [x] `ACP_PROD_WORKSPACE_MAX_SESSIONS` / `ACP_PROD_WORKSPACE_DAILY_TURNS`（0 关闭）；测试 `TestQuotaSessionsUnderAtOverAndIsolated`、`TestQuotaDailyTurnsUnderAtOverIsolated`、`TestEnforceQuotaDenialContract` 等；独立 `ACC-45` 真实 server 覆盖双维度 429、Retry-After 与无副作用。
- 未做：workspace 级每日邮件配额（sender 仅有 per-sender daily_limit）；检查与 session/turn 写入非共事务，瞬时并发可短暂超出（顺序硬限制已验）。
### P32 Turn cancel/timeout 独立验收 — **已交付（本轮）**

- [x] 增加服务端 `--turn-timeout` / `ACP_PROD_TURN_TIMEOUT`（默认 30m），并接入 `Supervisor.TurnTimeout`。
- [x] 修复 `sendPrompt` 在 prompt deadline 时返回 `turn_timeout` typed error（此前被归类为 `internal_error`）。
- [x] fake-agent 支持 `--delay`；独立 `ACC-46` 用真实 server 验证运行中 cancel→`cancelled`，以及 `ACP_PROD_TURN_TIMEOUT=1s` + 2s agent delay→`failed` + `turn_timeout`。
- [x] 全量 **46/46 PASS**，FR **77/116**、39 GAP；超时/取消语义有独立黑盒证据。
- 未做：配置热更新中的 timeout 变更、真实 agent 长流式首 token 超时（当前按整个 prompt 计时）。
### P33 Sentinel escalation/reply 独立验收 — **已交付（本轮）**

- [x] `ACC-47`（FR-SEN5）：真实 blocker escalation → 再 park 为 permission，验证同会话唯一 open-like escalation，旧记录 `superseded`；重启真实 server 复用同一 SQLite 后 escalation id/kind/status/created_at 持久。该用例放最后，避免重启共享 fixture 影响其他用例。
- [x] `ACC-48`（FR-SEN7）：`POST /v1/escalations/{id}/reply` 解决目标 escalation 并向同会话注入一条 `source=supervision_reply` 回合；重复回复 412；会话关闭后回复 502 `reply_failed`，escalation 保持 open、无新会话。
- [x] 全量 **48/48 PASS**，FR **79/116**、37 GAP；SEN5/SEN7 从 GAP 转为 PASS。
- 未做：SEN5 token 公共读/按 token 回复未暴露；SEN7 token→唯一 open→thread→丢弃优先级与 allowlist 无公共入口；SEN4/10/12/13/16 仍为 GAP（分类器未接 server、无 response_duplicate、模块非法值未拒绝、nudge_append 未校验等）。
### P34 Sentinel modules/nudge_append 写入校验 — **已交付（本轮）**

- [x] `internal/sentinel-evaluator/validate.go`：detector 仅 `response_timeout`/`response_duplicate`；classifier 仅 `builtin`；action 仅 `nudge/cancel/escalate/resolve`，显式拒绝 `approval.decide`；notifier 白名单/插件 key；未知或非法模块整份拒绝。
- [x] `nudge_append`：≤2 KiB、合法 UTF-8、禁止控制字符（`\n`/`\t` 例外）、变量白名单且禁止 `goal`；运行时不再静默截断。
- [x] HTTP `PUT /v1/sessions/{id}/supervision` 与配置文件 apply 都返回 422 `validation_failed`/`config_invalid`，带 JSON Pointer。
- [x] `ACC-49` 真实覆盖；全量 **49/49 PASS**，FR **80/116**、36 GAP；SEN12 PASS，SEN16 仍因变量渲染/MCP 工具字段级拒绝保持 GAP。
### P35 Sentinel 分类器接线 — **已交付（本轮）**

- [x] `internal/classifier`：严格 JSON `continue/needs_human/errored`，`done`/未知字段/坏 JSON/非 2xx/超时/传输错误全部 fail-safe `errored`。
- [x] `ACP_PROD_CLASSIFIER_URL` 存在才装配；缺失时保持 nil classifier；API key 仅 `env:`/`file:` 引用，明文拒绝；默认仅 HTTPS 公网，loopback 明文需显式 allow-private。
- [x] `RuntimeConfig` 接入，`cmd/server` 仅 env 配置；per-session `classifier_model` 尚未接线（全局模型生效）。
- [x] `ACC-50` 真实黑盒覆盖 continue/needs_human/done/坏 JSON/500/timeout；全量 **50/50 PASS**，FR **81/116**、35 GAP，FR-SEN4 PASS。
### P36 `acp_prod.json` hot_reload 文件配置 — **已交付（本轮）**

- [x] `internal/app/config_global.go` 严格解析 `hot_reload.{enabled,debounce_ms,poll_interval_seconds,writeback}`；类型/范围/未知字段/非 `atomic` writeback 启动失败。
- [x] 优先级 **CLI flag > 环境变量 > `acp_prod.json` > 内置默认**；显式 `--config-watch=false` 可保留。
- [x] `acp_prod.json` 从通用资源 reconciler/apply 校验中排除，作为启动期全局配置。
- [x] `ACC-51` 三个真实 server 覆盖配置 cadence、`enabled=false` 不 watch、非法 writeback 启动拒绝；全量 **51/51 PASS**，FR **82/116**、34 GAP，FR-CFG12 PASS。
- [ ] 诚实边界：`hot_reload` 子字段省略时回落到既有 watcher 内置值（500ms poll），不套用 schema 的 30s 规模化兜底默认；`writeback` 仅支持 `atomic`。
### P37 ACP `session/set_config_option` — **已交付（本轮）**

- [x] `Supervisor.SetConfigOption` 经现有 ACP 连接发送 `session/set_config_option`；suspend 会话按既有路径恢复。
- [x] 路由 `PATCH /v1/sessions/{id}/config`，body `{config_id,value}`；成功返回 agent `configOptions` 投影。
- [x] agent 无 `configOptions` 能力 → 422 `agent_capability_missing`；agent `-32602` → 422 `config_option_unsupported`；拒绝不关闭会话。
- [x] fake-agent 支持 `model`/`thought_level` 及 capability-absent 模式；`ACC-52` 覆盖成功、未知选项、无能力三路径；全量 **52/52 PASS**，FR **83/116**、33 GAP，FR-S8 PASS。
### P38 ACP wire 黑盒验收（S2/S9） — **已交付（本轮）**

- [x] `ACC-55`（FR-S9）：真实 server + 外部 fake ACP；`initialize.clientCapabilities={}`，无 `fs`/`terminal`/`auth` 键；回合内 `fs/read_text_file|write_text_file`、`terminal/create|output|kill`、`auth/login`、`authenticate`、`logout`、`auth/logout` 全部 `-32601`；后续回合仍成功。
- [x] `ACC-56`（FR-S2）：严格 NDJSON 捕获一行一个 JSON；256 KiB stderr flood + 4 MiB 合法 frame 不破坏回合、不污染日志；发现并修复 supervisor 在 `StderrLimit` 后停止 drain 导致 agent 阻塞的问题（继续丢弃到 EOF）。
- [x] `ACC-57`（FR-S2）：截断 frame 快速失败而非 `turn_timeout`；healthz/readyz 200，server 存活，新会话正常。
- [x] 全量 **55/55 PASS**，FR **85/116**、31 GAP；S2/S9 PASS。
- [ ] `FR-S7` 仍为 GAP：`Negotiate` 固定发送 `protocolVersion: 1`，`SupportedProtocolVersions={1,2}` 仅校验 agent 回复，缺少每连接 v1/v2 选择与双契约路径。
### P39 公共配置条件写/冲突注入 — **已交付（本轮）**

- [x] `ConfigApplyIf`：`expected_generation` 或 `If-Match` 乐观写；generation 不匹配返回 409 `config_conflict`，不覆盖已提交版本。
- [x] 冲突记录保存落败文件快照 + 当前文档元数据；`GET /v1/config/status.conflicts` 不泄露文档体；`take_file` / `take_api` 都可收敛。
- [x] `ACC-58` 真实双写者并发注入：一个 2xx、一个 409；take_file 重放落败版本，take_api 保留 API 胜者并回写；全量 **56/56 PASS**，FR **86/116**、30 GAP，FR-CFG7 PASS。
### P40 nudge_append 渲染/MCP 字段拒绝 — **部分交付（P45 补齐）**

- [x] `nudge_append` 注入时按白名单单次替换：wait_reason、stop_reason、recent_input、last_error、reason 来自真实 session/turn/event；无表达式。
- [x] MCP `acp_supervision_set`（含 self）对 `nudge_append` 字段级 422；admin API/文件面仍可写。
- [x] ACC-59 真实覆盖渲染与 MCP 拒绝；全量 **57/57 PASS**。
- [x] P45 补齐：`last_assistant` 由持久化 `turn` 表 `output` 列 渲染；`plan` 无真实来源时保持空，不编造；ACC-70 覆盖白名单/校验/渲染，FR-SEN16 PASS。
### P41 Sentinel response_duplicate loop breaker — **已交付（本轮）**

- [x] 判定顺序加入确定性 `response_duplicate`：归一化文本相似度 ≥0.95、连续 2 次，或连续相同工具序列；不调 LLM/网络。
- [x] 首次命中 nudge（仅 nudge 启用时）；超过 `max_repeats=3` 升级 `loop`；nudge 禁用/ detector 禁用分别不注入/不动作；发布 `anomaly.detected`/`anomaly.resolved` 与指标。
- [x] turn 输出字段 同步持久化，工具序列来自真实 `turn.completed` 事件；检测独立于 park 去重。
- [x] `ACC-60` 真实覆盖文本重复、工具循环、nudge 禁用、detector 禁用、loop、去重独立；全量 **58/58 PASS**，FR **87/116**、29 GAP，FR-SEN10 PASS。
- [ ] 边界：`response_duplicate.action` 仅解析/投影，不覆盖 FR-SEN10 的 nudge→loop 阶梯；仍开环检测每次 tick 可重复发 `anomaly.detected`；lookback 64 回合，`max_repeats>62` 无法到 loop。
### P42 ACP v1/v2 协商 — **已交付（本轮）**

- [x] `ACP_PROD_ACP_PROTOCOL_VERSION` / `--acp-protocol-version`（默认 1，支持 1/2）；initialize 请求使用所选版本。
- [x] agent 回复必须与请求版本一致；不匹配 502 `agent_protocol_mismatch`；未知字段安全忽略；非法启动值拒绝。
- [x] `ACC-61` 真实覆盖 v1 默认、v2 + 未知字段、agent 99 拒绝、env=3 启动拒绝；P42 当时全量 **59/59 PASS**，FR **88/116**、28 GAP，FR-S7 PASS。
- [ ] 边界：v2 仅覆盖 initialize + 共用 `session/new`/`session/prompt`；v2-only prompt lifecycle、idempotencyKey、subagent/tool cancel 语义未实现；版本为进程级，不支持并发混合版本会话。
### P43 WebSocket 完整性与发送配额 HTTP 契约 — **已交付（本轮）**

- [x] `/v1/ws` 收到 RFC6455 close 帧后回写同 code 的 close 帧（空/非法 code 归一到 1000，3000–4999 私有码保留）；close 后不再写事件帧，JSON `{"type":"close"}` 同样回写 close。
- [x] `subscribe.payload.subscriptions[]` 全部建立：逐项 `from_seq`/`resume_from`、逐项 debug 管理员校验、重复 id 拒绝、任一项 cursor 非法则整帧 resync 且不订阅；每项单独 `subscribed` 和 `subscription_id` 事件分流。
- [x] **FR-ACC3 PASS**（`ACC-62`：握手/认证/欢迎/心跳/ack/subscribe/过滤/resume/future resync/close code/双订阅多路复用）。
- [x] `POST /v1/messages/{id}/process` 配额耗尽返回结构化 **HTTP 429** `quota_exceeded`（problem+json + `Retry-After`），消息行仍为 `failed/quota_exceeded`，不额外投递；其他失败（如 `transport_unavailable`）仍为 200 投影。
- [x] **FR-SND8 PASS**（`ACC-68`：404/422 无 sender 错误、429 + code、审计行、无额外连接）；`ACC-67` 保留 fail-closed 机制验证。
- [x] 全量 **65/65 PASS**，FR **92/116**、24 GAP；当时测试基线见 `BEGIN:auto` 块。
- [ ] 边界：WS 单连接订阅上限/`unsubscribe`、显式 slow-consumer `lag` 仍未实现；`FR-E4` 保持 GAP。`Retry-After` 由下一个 UTC 午夜计算，未读取 sender 持久化 `reset_at`。
### P44 Sender 回复 conversation-token 路由 — **已交付（本轮）**

- [x] **FR-SND7 PASS**（`ACC-69`）：真实 session + email sender + `POST /v1/senders/{id}/messages`（带 `session_id`）→ `GET /v1/messages/{id}` 取得 `cnv_` token → `POST /v1/replies` 202 返回同 session、真实 turn；`GET /v1/turns/{id}` 为 `source=email`，`GET /v1/sessions/{id}/turns` 可见；SSE 收到 `email.replied`；未知 token 404 `reply_unroutable` 且不注入 turn。
- [x] 全量 **66/66 PASS**，FR **93/116**、23 GAP。
- [ ] 边界：公共入站面仅为鉴权后的 `POST /v1/replies` provider-webhook 形状；IMAP/In-Reply-To/第三方签名摄取未验证；未知 token 无持久化 `unrouted` 队列。
### P45 SEN16 last_assistant 与完整 nudge_append 校验 — **已交付（本轮）**

- [x] **FR-SEN16 PASS**（`ACC-70`）：固定信封 + 全部 7 个白名单变量；`{{last_assistant}}` 从真实 `turn` 表 `output` 列 渲染，`{{plan}}`/`{{last_error}}` 无来源时为空、不编造；无未渲染 token；`nudge_count=1`、一次 `supervision.nudged`、动作为 nudge、不产生 Escalation。
- [x] 验证 `{{goal}}`/未知变量/表达式/函数/控制字符/控制块/2049 字节 → 422 `validation_failed` + `/nudge_append`，策略不变；2048 字节可写；MCP operator/self 字段拒绝；admin API 与 `supervision.json` 可写；classifier secret 不出现在 nudge 文本。
- [x] 修复产品时序缺陷：`OnTurnQueued` 在 worker kick 前同步持久化 durable turn 行，避免快速 agent 先完成导致 `saveTurnOutput` 更新 0 行、`last_assistant` 为空；新增 `TestOnTurnQueuedRunsBeforeWorkerKick`、`TestAppTurnOutputPersistsBeforePark_SEN16`。
- [x] 全量 **67/67 PASS**，FR **94/116**、22 GAP；当时测试基线见 `BEGIN:auto` 块。
- [ ] 边界：`{{plan}}` 仍无 acp_prod 存储，按设计渲染空；不支持 agent-side plan 推断。
### P46 SEN15 nudge 语义与 human reply source — **已交付（本轮）**

- [x] **FR-SEN15 PASS**（`ACC-71`）：`actions` 不含 nudge / `enabled=false` 时不注入、不升级；`max_nudges=1/2` 时逐次 `nudge_count++`、`supervision.nudged` 可见，达到上限后仅升级 `heartbeat/nudge_budget_exhausted`，不再次 nudge；nudge 本身不创建 Escalation、不发 escalation.* 通知；固定信封不编造 goal/open tasks、无未渲染 token。
- [x] 产品修复：human escalation reply 经独立 `WakeReply` 注入 `source=supervision_reply`，与 Kernel nudge 的 `source=supervision` 可区分；ACC-71 真实覆盖，ACC-48 同步断言。
- [x] 全量 **68/68 PASS**，FR **95/116**、21 GAP；当时测试基线见 `BEGIN:auto` 块。
- [ ] 边界：无 agent-side goal/open-task 状态；nudge 正文仍为固定信封 + 受限 append。
### P47 SEN13 detector 确定性与模块管理员边界 — **已交付（本轮）**

- [x] **FR-SEN13 PASS**（`ACC-72`）：`response_duplicate` 在 classifier 已配置时产生 3 次 `anomaly.detected`、2 次 nudge 后 `escalation.kind=loop`，本地 classifier 请求数保持 **0**；text/tool 检测无 LLM/网络。
- [x] detector 关闭（`modules.detectors` 不含 `response_duplicate` 或 `response_duplicate.enabled=false`）时 0 anomaly/nudge/escalation，且 classifier 实际被调用（排除“迟到”假象）；classifier 连接拒绝时 `classifier_failed/errored`、无动作、healthz/readyz 200。
- [x] 模块管理员边界：mcp:self 无 `acp_supervision_set` 且直接 PUT 403；operator 只产生 pending Approval，批准未知 detector/notifier 返回 422 `validation_failed` + `/modules/detectors/0` 或 `/modules/notifiers/0` 且不写策略；self/operator 插件安装 403，admin 安装后 `acme.sen13` notifier 可被接受。
- [x] 全量 **69/69 PASS**，FR **96/116**、20 GAP；当时测试基线见 `BEGIN:auto` 块。
- [ ] 边界：operator MCP 调用本身返回 `pending_approval`（既有 FR-MCP4 行为），422 + Pointer 发生在 approval 应用/admin 写入边界。
### P48 CLI6 本地 DB 管理完整面 — **已交付（本轮）**

- [x] **FR-CLI6 PASS**（`ACC-73`）：真实 `acp` + 临时 DB 覆盖 `db migrate`、`backup --to`、`check`、幂等 migrate、`vacuum`、`shell --read-only SELECT`；写语句 exit 2 且行数不变；缺少 `--read-only` exit 2。
- [x] `db shell` 一次性 stdin 查询（非交互 REPL），只读连接 `mode=ro` + `PRAGMA query_only=1`，拒绝多语句/PRAGMA 赋值；无 HTTP/网络暴露。
- [x] 全量 **70/70 PASS**，FR **97/116**、19 GAP；当时测试基线见 `BEGIN:auto` 块。
- [ ] 边界：`vacuum` 在活跃写库上可能受 SQLite busy timeout 影响；`--db` 仍通过 `ACP_PROD_DB` 提供，不是独立全局 flag。
### P49 ENV3 会话环境钉定 — **已交付（本轮）**

- [x] **FR-ENV3 PASS**（`ACC-74`）：两个真实 ServerFixture（`ACP_PROD_ENV=dev`/`prod`，独立端口/DB/object/config）验证 A 的 session 与 turn 只在 A；B GET/list/turn 全部 404，事件/审计无 A 数据；B 独立运行自己的 session；停 A 后 B 健康、数据完整、仍不接管 A。
- [x] 全量 **71/71 PASS**，FR **98/116**、18 GAP；当时测试基线见 `BEGIN:auto` 块。
- [ ] 边界：P52/ACC-77 已补 ENV2 的独立 token/ingress/DB/object/config；`GET /v1/sessions/{foreign}/turns` 返回空 200 而非 404（不泄露数据，已记录）。
### P50 CLI3 profile 与 0600 token_file — **已交付（本轮）**

- [x] **FR-CLI3 PASS**（`ACC-75`）：真实 `acp` + 临时 HOME/config 验证 `--profile`/`ACP_PROD_PROFILE` 选择 `profiles.<name>.{api_url,env,workspace,token_file}`；flags/env 覆盖 profile；0600 token_file 提供 Bearer；0644 拒绝 exit 3 且不发请求；缺失 profile exit 2；内联 token/argv token 拒绝；token 不出现在输出/config。
- [x] 修复 `app` 二进制的 CLI 入口未启用 profile 的问题（`cli.New("","").WithProfiles()`），与 `cmd/acp` 一致。
- [x] 全量 **72/72 PASS**，FR **99/116**、17 GAP；测试基线见 `BEGIN:auto` 块。
- [ ] 边界：keychain/OIDC login 未实现；仅 0600 token_file。
### P51 SND4 真实 email reserve 与抑制 — **已交付（本轮）**

- [x] **FR-SND4 PASS**（`ACC-76`）：真实 server + loopback SMTP sink，`ACP_PROD_SENDER_EMAIL_ADDR` 启用 email transport；首封 email `200 status=sent` 且 sink 收到正确 envelope；抑制地址 `200 status=suppressed` 且不产生第二封/第二连接；`daily_limit=1` 耗尽返回 429 `quota_exceeded`、审计行 `failed/quota_exceeded`。ACC-66/67/76 共同覆盖 idempotency/URL policy/quota/availability/suppression。
- [x] `--sender-email-addr` / `ACP_PROD_SENDER_EMAIL_ADDR` 已接入 appserver；空值保持禁用。
- [x] 全量 **73/73 PASS**，FR **100/116**、16 GAP；测试基线见 `BEGIN:auto` 块。
- [ ] 边界：只配置 SMTP host:port，未配置认证/TLS 凭据；真实 ESP/SPF/DKIM/DMARC 外呼未验证。
### P52 ENV2 独立部署面 — **已交付（本轮）**

- [x] **FR-ENV2 PASS**（`ACC-77`）：两个真实部署节点使用不同 bearer token、端口、DB、object/config root；A 的 token 在 B 401、无 token 401、各自 token 200；B 对 A 的 session/turns/audit/SSE 全部 404 或无数据，A/B 各自独立建 session/run turn。
- [x] `ServerFixture` 支持 per-fixture token，默认行为不变；`ACC-01` 默认 token 回归 PASS。
- [x] 全量 **74/74 PASS**，FR **101/116**、15 GAP；测试基线见 `BEGIN:auto` 块。
- [ ] 边界：`healthz`/`readyz` 是进程级探针、不校验 bearer；401 断言落在 `/v1/whoami` 与 `/v1/sessions`。
### P53 SEN6 默认 inbox+callback 与失败隔离 — **已交付（本轮）**

- [x] **FR-SEN6 PASS**（`ACC-78`）：未配置 `modules.notifiers`/`notify_order` 时默认尝试 `inbox+callback`；inbox delivered、callback 失败（`callback_url_blocked`）后 escalation 仍 `awaiting_reply`，不是 `open`/回滚；事件 `escalation.notified` + `escalation.notify_failed` 同时存在；durable 读仍可见，human reply 200 并唤醒 `source=supervision_reply` turn。
- [x] `--supervision-callback-url` / `ACP_PROD_SUPERVISION_CALLBACK_URL` 接入 appserver；空值 callback `skipped`。
- [x] 全量 **75/75 PASS**，FR **102/116**、14 GAP；测试基线见 `BEGIN:auto` 块。
- [ ] 边界：callback 目标是不可解析 HTTPS 主机，错误码为 `callback_url_blocked`；未验证真实 TLS 回调成功；SEN14（Notifier/Kernel 解耦三形态互换）仍 GAP。
### P54 ACC4 黑盒证据 — **FR 仍 GAP（已登记书面豁免）**

- [x] `ACC-79` 真实 server：live SQLite 文件存在；`/acp.db`、`/data/acp.db` 以及 db/sqlite/debug 探针与 5 种 traversal 均 404 且无 SQLite 字节；运行中 `db backup/check/shell --read-only` 通过，shell 写语句 exit 2 且不落库；`db migrate` 只在备份副本上幂等执行，live DB 不作为 migrate 目标。
- [x] **FR-ACC4 书面豁免**（`acceptance/waivers/FR-ACC4.json`，用户批准 2026-12-06）：只有 runtime 写与 single-writer 是架构约束，黑盒无法证明；同用户外部 `sqlite3 BEGIN IMMEDIATE` 仍可写 live DB（文件 0644）。接受该残余风险，不以 PASS 冒充；gate 将 ACC4 记为 **WAIVED**，不再作为阻塞 P0。
### P55 ENV4 跨环境 config 提升审计 — **已交付（本轮）**

- [x] **FR-ENV4 PASS**（`ACC-80`）：dev `config/export` → prod dry-run/apply，带 `X-ACP-Source-Environment: dev`；prod 配置等于 dev 导出；审计行含操作者、source/target env、diff（file_count/added/sha256/generation）；非法 header 422 且无审计行；dev session/turn 未迁移，prod 不可读。
- [x] `audit_log.detail` 迁移 0007；export/apply 专用审计 detail 仅路径/计数/digest/generation，不含文档正文或密钥；`GET /v1/audit` 返回 `detail`。
- [x] 全量 **77/77 PASS**，FR **103/116**、13 GAP；测试基线见 `BEGIN:auto` 块。
- [ ] 边界：ENV5 prod 守卫仍 GAP；审计 detail 不替代完整配置 diff 展示。
### P56 A5 approval remember 规则 — **已交付（本轮）**

- [x] **FR-A5 PASS**（`ACC-81`）：`POST /v1/approvals/{id}/decide` 的 `remember:true` 在 approve/deny 后按 `(workspace, environment, tool)` 写入 allow/deny 规则；后续同工具审批自动 approved/denied（`decided_by=rule`），allow 走 OnDecide 动作；规则可见、可撤销；跨工具隔离；撤销后恢复 pending。
- [x] 迁移 0008 `approval_rule`；新增 `GET /v1/approval-rules`、`DELETE /v1/approval-rules/{tool}`；非法/空 tool 拒绝。
- [x] 全量 **78/78 PASS**，FR **104/116**、12 GAP；测试基线见 `BEGIN:auto` 块。
- [ ] 边界：跨 workspace/environment 的规则隔离由单元测试覆盖，未全部走真实双租户黑盒。

### P57 W4 签名 webhook ingress 延迟 — **已交付（本轮）**

- [x] **FR-W4 PASS**（`ACC-82`）：真实 server + 签名 webhook，5 波 × 20 并发 POST；100/100 返回 202，响应仅 `delivery_id/status`，不等待 agent；去重返回原 delivery_id；最终生成 `source=webhook` turn。
- [x] worst-of-5 p99 **6.81ms < 100ms**（各波 5.95/5.65/5.35/6.64/6.81ms）；slow-agent 回合 1.00s 时 ingress p99 仍 6.81ms，阈值未放宽。
- [x] 全量 **79/79 PASS**，FR **105/116**、11 GAP；测试基线见 `BEGIN:auto` 块。
- [ ] 边界：负载为单机 20 并发 × 5 波，不等于多租户生产洪峰。

### P58 E4 有界订阅 lag/resync — **已交付（本轮）**

- [x] **FR-E4 PASS**（`ACC-83`）：`ACP_PROD_EVENT_SUB_BUFFER=4`；慢 SSE 不读时事件写者不阻塞，收到 `resync reason=lag`（last_seq=1436、next_real_seq=3608、gap=2171）；快 SSE 收到 3595 个严格递增 seq；turn POST p99 6.7ms/峰值 26.2ms；healthz/readyz 200。
- [x] 订阅缓冲可配（默认 1024，范围 4..65536，非法启动失败）；溢出合成 `stream.lag` 只转 resync，不暴露为普通事件。
- [x] 全量 **80/80 PASS**，FR **106/116**、10 GAP；测试基线见当时 `BEGIN:auto` 块。
- [ ] 边界：lag 计数按匹配事件计算；WS/SSE 共用该 resync，未单独压测每连接帧队列上限。

### P59 FR-C4 重复目标绑定替换与审计 — **已交付（本轮）**

- [x] **FR-C4 PASS**（`ACC-84`）：同一 `(channel, target)` 第二次绑定到新会话时，旧绑定行在同一事务内删除、新绑定接管；同会话重复绑定幂等；提交后停止旧 subscription/worker 并发出 `channel.binding_replaced` 审计事件（含旧/新 binding 与会话、target、direction）。
- [x] 单测 `TestC4_DuplicateTargetReplacesAndAudits`、`TestC4_ReplacementStopsOldBindingRuntime` 覆盖替换、幂等、旧 worker 退役、旧 id `Deliver` 404；`-race` 通过。
- [x] `ACC-29` 同步为替换语义；全量 **82/82 PASS**，FR **108/116**、8 GAP。
- [ ] 边界：旧绑定行被删除，历史只保留在 `channel.binding_replaced` 事件中；worker 关闭为 best-effort，在途批次完成队列后退出。

### P60 FR-SEN9 response_timeout 首 token/整回合阈值 — **已交付（本轮）**

- [x] **FR-SEN9 PASS**（`ACC-85`）：监督会话的 `response_timeout` 策略默认 `enabled=true`、`first_token_seconds=120`、`turn_timeout_seconds=900`（均 ≤1800s）；首 token 超时发出 `anomaly.detected(kind=response_timeout, dimension=first_token, threshold_ms, elapsed_ms)`，回合以 `first_token_timeout` 失败，监督会话 park 为 `waiting/error`，Sentinel 下一 tick 升级 `blocker`；整回合超时走同一 detector 的 `turn` 维度与 `turn_timeout`。
- [x] 显式 `response_timeout:{enabled:false}` 真正关闭两个维度（`configured` 位区分“未配置”与“显式关闭”）；未配置仍回落 120/900；非监督会话保持 A1 超时行为且不发 anomaly。
- [x] fake agent 新增 `--first-token-delay`，supervisor/sentinel/app 定向测试与 `-race` 通过；全量验收 **82/82 PASS**。
- [ ] 边界：检测器由 supervisor 执行、Sentinel 负责升级；首 token 定义为首个非空 `agent_message_chunk` 或具名 `tool_call`，纯心跳/协议噪声不计。

### P61 门禁假绿修复与 secret_ref 策略统一 — **已交付（本轮，无 FR 声明）**

- [x] `acceptance/requirements.py` 的 markdown 单元格切分改为只按未转义 `|` 切分；priority 非 `P0–P3` 时 fail closed（负向对照 `P0x` 实测报错）。解析真值 **P0 110 / P1 6**。
- [x] `scripts/release_gate.sh` 第 10 步改用**工作树 Go 内容哈希**指纹（含未提交改动；文档改动不失效、任何 Go 改动立即失效）；空树 fail closed。此前先是用 HEAD 树导致未提交代码不可见，后用 `git ls-tree '*.go'` 恒空，两个假绿通道都已修。
- [x] 新增 `internal/platform/secretref` 统一四条写入路径：只接受 `env:`/`file:`/`inline:`/`literal:`，裸值/未知 scheme/env 未设置或空串/file 不可读或空文件一律 422 `secret_unresolved`；resolver 删除裸串回退；webhook endpoint、sender `spec.secret_ref`、event subscription、agent `auth_ref` 共用同一策略。显式空 `secret_ref` 也拒绝。
- [ ] 残余（P0 未清）：持有 `senders:write` 的调用方仍可用 `env:`/`file:` 选择服务端环境变量或文件作为 HMAC 密钥，形成 MAC/存在性 oracle；彻底关闭需要 sender secret 的租户级 allowlist 或 admin-only 写面，尚未实现。

### P62 FR-ENV5 prod 守卫 + FR-SEN14 K2 边界 — **已交付（ENV5 PASS；SEN14 后续由 P65–P67/ACC-90 关闭）**

- [x] **FR-ENV5 PASS**（`ACC-86`）：生产必须显式 `ACP_PROD_ENV=prod`（或 `ACP_PROD_IS_PRODUCTION=1` 且 env 显式 prod）；占位/短 token、默认 workspace、未启用配额、`ACP_PROD_SEED_DEV=1` 均启动失败并点名字段；有效 prod 会话默认 `permission_policy=deny-all`，workspace 日回合配额耗尽返回 429 `quota_exceeded`。
- [x] supervisor 新增 `DefaultPermissionPolicy`（非 prod 默认 `approve-reads`，prod 默认 `deny-all`），显式 per-session 值优先。
- [x] **FR-SEN14 K2 边界**：`NotificationEnvelope` 移除内部 `session_id`（含 `Meta`），改为 `notification_id/escalation_id/channel/text/target/reply_token/thread_anchor/created_at`；callback body 不再包含 `session_id`；新增 `ReplySink`/`IngestReply` 与 builtin/source `Registry`，K5 换 notifier 不改变升级结果。**P62 时未接生产路径**：`internal/app/runtime.go` 仍直接构造 `notifier.New`；P65 已把 registry/ReplySink/ReplyByToken 接入 runtime（剩余见 P65）。
- [x] **FR-SEN14 PASS（后续关闭）**：P65–P67 接入 process notifier/Registry/ReplySink/ReplyByToken、admin refresh、token hash 与 hello；`ACC-90` 真实 process notifier 黑盒覆盖 plugins.json 发现、delivery、token reply、session 唤醒与 child reap。残余 token 旧行未回填属迁移卫生，不影响本 FR 判定。
- [ ] 残余：`ACP_PROD_IS_PRODUCTION=1` 单独使用会要求 `ACP_PROD_ENV=prod` 显式设置；prod 守卫不做凭据轮换（部署层职责）。

### P63 公共 channel 数据面（C3/C5）— **已交付**

- [x] **FR-C3 PASS**（`ACC-87`）：`POST /v1/channel-bindings/{binding_id}/outbound` 接受 `message|question|error|files|idle` 五类，202 入队，`channel.outbound` 事件按 binding 严格递增 seq；未知 kind 在 `/kind` 422；每 binding 有界队列溢出仍发 `channel.dropped`（单测 `TestC3_BoundedQueueLocalModuleDelay` 5 次稳定）。
- [x] **FR-C5 PASS**（`ACC-88`）：`outbound_only` 通道的 `POST .../inbound` 返回 422 `channel_one_way`，不注入回合；`inbound` 方向 binding 的出站同样 422（单测覆盖）。
- [x] 新增内置 `local` 通道模块（`internal/channel-host/local.go`），仅非生产注册；生产 `runtimeConfig` 不注册 local，避免 `channels:write` 绕过平台连接器信任边界。
- [x] 新增 `POST /v1/channel-bindings/{binding_id}/inbound` 与 `.../outbound`，OpenAPI 2 路径 + 4 schema，`docs/04` 路由表同步；入站按 `(binding_id, platform_message_id)` 去重。
- [x] **FR-C8 PASS**：`ACC-89` 覆盖 process 通道（安装/入站/出站/stop 反注册），`ACC-87` 覆盖 builtin，source 三形态/热升级由 P66 Go 测试覆盖。
- [ ] 残余：`local` 为测试/运维通道，不实现平台 SDK；生产需安装真实 source/process 模块。

### P64 process 通道生命周期（C8/C7 机制）— **C8/C7 PASS**

- [x] plugin start 接口对 `integration=process` 的插件：PluginHost 完成 hello/start 后把 `hosted` 模块注册进 ChannelHost；注册失败即停插件，fail closed。
- [x] `ChannelHost.Start` 对 `Managed()` 模块只做健康检查并挂订阅，不再二次 `Hello/Start`（测试证明子进程只收到一次 `start`）；`ChannelHost.Stop` 只摘路由，不杀插件进程。
- [x] 插件 stop 后按 plugin key `Unregister`，通道 start/send 得到 503/`channel_module_missing`，不拖垮 server；process 崩溃只置该插件 failed，其他 builtin 通道不受影响。
- [x] 热升级走 `PluginHost.Upgrade` 的 `hosted` inner 原地替换：下一次出站到新进程/新版本，旧进程收 `stop`；升级失败回滚旧进程。
- [x] C7 机制：process 插件凭据走 `env_allow` 环境变量，子进程 argv 不含凭据；install/start 仅 admin token（403 已测）；`procClient.call` 修复了未 spawn 时 nil stdin panic。
- [x] **FR-C8 PASS**：P66 自动注册 source；ACC-89 黑盒覆盖 process，ACC-87 覆盖 builtin，source 三形态/热升级由 Go 测试覆盖；真实平台 connector 归 C6。
- [x] **FR-C7 PASS**：`ACC-89` 用有效非管理员 token（`plugins:write,channels:write`）安装插件得 403；同一用例证明凭据只经 `env_allow` 注入、子进程 argv 不含凭据；Admin `ACP_PROD_API_SCOPES` 可显式配置 scope，默认仍 `admin:*`。

### P65 process notifier + ReplySink（SEN14 收口）— **已交付（FR-SEN14 PASS，P67/ACC-90 补黑盒）**

- [x] 新增 `ProcessNotifier`（NDJSON JSON-RPC `send/health/stop`，入站 `reply`，5s/3s/5s 超时、`env_allow`、无 argv 密钥、崩溃状态）。
- [x] runtime 用 `NewRegistryWithBuiltin` 组合 inbox/callback + 从 `plugin kind=notifier integration=process` 发现 process notifier；插件行发现、refresh、Close reap，单个崩掉不影响 builtin。
- [x] `ReplySink` 接入 runtime；新增 `Evaluator.ReplyByToken`（scoped + constant-time 复核），process `reply` → sink → token 解析 → escalation resolved + `source=supervision_reply` 回合；无效 404、重复/歧义 412。
- [x] builtin/source/process 三形态在同一 escalation 上均 delivered 并到 `awaiting_reply`；K2 子进程只见 escalation id + opaque token，无 `session_id`。
- [x] **FR-SEN14 PASS**：P67 接 admin refresh、plugins.json 更新、source factory、token hash 与 hello；`ACC-90` 真实 process notifier 黑盒覆盖发现/delivery/token reply/wake/reap；token 旧行未回填属迁移卫生、API notifier 仍走 channel 协商、无真实 vendor 互操作，均为已登记残余。
- [ ] 残余：process notifier 已有 `acp-sentinel-notifier/1` hello；仍无资源上限/真实外部互操作。

### P66 source 通道自动注册（C8 收口）— **已交付（FR-C8 PASS）**

- [x] `ChannelModules` 工厂全部注册到 PluginHost；只有 `manifest.integration=builtin` 在装配期预注册到 ChannelHost，source/process 在 plugin start 后注册、stop 时按 key 反注册。
- [x] `TestC8_SourcePluginChannelLifecycle`：source 插件 start 前 `channel_module_missing`，start 后可 outbound + inbound，stop 后再次不可路由。
- [x] `TestC8_ThreeFormsAndSourceHotUpgrade`：builtin `local`、source `src-echo`、process helper 同 runtime 均可出站；source `Upgrade` 后下一次 send 到 v2；Hello 拒绝的升级回滚且 v2 继续服务。
- [x] **FR-C8 PASS**：`ACC-89` 用 admin API 安装真实 process 通道子进程，覆盖 outbound、inbound→`source=channel` 回合、插件 stop 后 503；`ACC-87` 覆盖 builtin 五类出站；source 三形态/热升级由 Go 测试覆盖。真实平台 connector 归 FR-C6，不在本 FR。

### P67 notifier 生产化加固（SEN14 机制收口）— **已交付（FR-SEN14 PASS，ACC-90 黑盒）**

- [x] admin plugin install/start/stop/upgrade 后调用 `NotifierAdmin.RefreshNotifiers`；refresh 失败不回滚已成功的插件操作，响应带 `notifier_refresh_error`；stop 的行被排除，不会复活子进程。
- [x] `plugins.json` re-apply 对已有 `kind=notifier` 行执行 `UpdateNotifier`（integration/version/entrypoint/capabilities + generation），非 notifier 行仍按 `plugin_name_conflict` 拒绝。
- [x] `RuntimeConfig.SourceNotifiers` 在构造期注册 source notifier；重复 key 保留 source 绑定并拒绝 process 行。
- [x] 迁移 `0009_escalation_token_hash`：新 escalation 只存 `sha256(token)` + digest prefix，`ReplyByToken` hash 后 constant-time 比较；旧明文行双读，未回填。
- [x] process notifier 新增强制 `hello`（`acp-sentinel-notifier/1` + inbound/outbound 能力），静默/错协议子进程 Start 失败并被 kill。
- [x] **FR-SEN14 PASS**：`ACC-90` 用真实 process notifier 黑盒覆盖 plugins.json 发现、awaiting_reply、K2 信封、token reply→resolved+`supervision_reply` 回合、child reap；残余 token 旧行回填、API notifier 仍走 channel 协商、无真实 vendor 互操作均已登记，不改变 FR 判定。

### P68 Telegram connector 代码 + 假 vendor（C6 机制）— **FR-C6 GAP（已书面豁免：不做外部平台集成）**

- [x] 新增 `cmd/telegram-channel` + `internal/channel-telegram`：process-form NDJSON JSON-RPC（hello/start/send/health/stop + inbound 通知），Telegram Bot API `getUpdates` 长轮询与 `sendMessage`；token 只从 `TELEGRAM_BOT_TOKEN` 读取，绝不进 argv/stderr，错误信息按 token 脱敏。
- [x] `Start` 不要求 `BindingID`（plugin-host 只传 `ChannelID`/`Config`）；首个 `send` 的 `Outbound.BindingRef` 学习 chat→binding 映射，inbound 用该映射寻址 host subscription，避免入站丢消息。
- [x] 测试：httptest 假 Telegram 覆盖完整协议、真实入站通知、offset 前进、429 重试、4xx 不杀进程、stop 取消长轮询、缺 token fail-closed、零/短 poll timeout 不热循环；`go test -race -count=3` 通过。
- [x] `ACC-91` 黑盒：产品把 `telegram-channel` 作为 process 插件启动，真实 HTTP `getUpdates/sendMessage` 打到本地假 Telegram；outbound 的 chat_id/text 正确，假 vendor 的 inbound 变成 `source=channel` turn，插件 stop 后模块反注册。
- [x] **FR-C6 书面豁免**（`acceptance/waivers/FR-C6.json`，用户批准 2026-12-06）：产品决定不集成 Telegram/Slack；connector 仅作为未默认启用的 process 形态参考，真实 `api.telegram.org`/Slack 双向 E2E 不做。FR-C6 保持 GAP，gate 记 **WAIVED**，不冒充 PASS。

### P6 独立 D 验收 — 待外部

- [ ] 非实现方派单的只读验证者，按 PRD §12.4 复跑 `295d03e`/当前 HEAD，产出 `VERDICT: PASS` 与证据。
- [ ] 在此之前 D 保持「未正式关闭」。

### P7 GA 全量 — 诚实延后

多副本 HA/Postgres、3 个真实 ACP agent、真实 provider（邮件/通道）、TS SDK、公开 API 站点；未完成前不得宣称 GA。

## 7. 维护与判定

- **独立黑盒验收工程**：`acceptance/`（88 个场景 + 116 FR 注册表）；每次运行写 `acceptance/reports/acceptance-<UTC>.html` 与时间戳 JSON（失败/阻塞也落盘）；只有全量运行更新 `latest.html`/`latest.json`。当前基线：**88 PASS / 0 FAIL**；FR 已映射 114/116，其余 2 条为 GAP（FR-ACC4、FR-C6，均已有书面豁免）。它不替代 P6 外部独立 VERDICT。
- 数字（FR 数、`/v1` 路由、OpenAPI op、已路由、MCP 工具、测试函数、CLI case 标签、docs 数）由 `python3 scripts/gen_acceptance_matrix.py --write` 写入 `BEGIN:auto` 块；`--check` 在门禁中失败即阻断。
- 手工维护：每行的「状态 / 缺口」、以及新增功能域时补一行；脚本会校验每个 FR 域的行含正确的 `FR-X1–Xn（n）` 计数串。
- 交付判定仍按 PRD §12.1（发布级）与 §12.4（变更级 DoD）；本矩阵只是盘点，不替代独立 VERDICT。
