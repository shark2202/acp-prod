# ACP Prod 产品功能模块清单

生成于 2026-12-13 · 数据源：`docs/11-prd.md`（116 FR）、`architecture/traceability.md`、`detailed-design/*`（21 篇）、`internal/`（17 模块）、`acceptance/reports/latest.json`（87 用例）、`modeling/ontology/*`（17 过程 / 16 状态机 / 12 对外面）。

## 0. 概览

- 需求：**116 条 FR**（P0 110 / P1 6），覆盖 15 个功能域
- 实现：**17 个模块**，非测试 Go 39,718 行，测试 32,549 行
- 设计：**21 篇模块详设** + 7 篇架构文档 + `contracts/openapi.yaml`（59 path / 80 op）
- 验收：**87 个黑盒用例**，87 PASS / 0 FAIL / 2 WAIVED（FR-ACC4、FR-C6）
- 对外面 12 个 · 业务过程 17 个（其中 2 个为设计提案）· 状态机 16 个

## 1. 功能模块清单（17）

| # | 模块 | 职责 | FR | 用例 | 实现行数 | 状态 |
|---|---|---|---|---|---|---|
| 1 | `supervisor` | ACP Supervisor | 16 | 10 | 2305 | PASS |
| 2 | `config-reconciler` | ConfigProvider / Reconciler | 12 | 11 | 1143 | PASS |
| 3 | `sentinel-evaluator` | Sentinel Evaluator | 11 | 10 | 2980 | PASS |
| 4 | `resource-store` | ResourceStore / IdempotencyStore | 9 | 5 | 656 | WAIVED: FR-ACC4 |
| 5 | `authn-authz` | Authenticator / Authorizer / RateLimiter | 8 | 9 | 401 | PASS |
| 6 | `event-bus-outbox` | EventLog / EventBus / Outbox | 8 | 8 | 817 | PASS |
| 7 | `scheduler` | Scheduler / Trigger | 8 | 6 | 2158 | PASS |
| 8 | `sender-transport` | Sender / Transport | 8 | 9 | 1846 | PASS |
| 9 | `webhook-matcher` | Webhook Ingress / Matcher | 8 | 3 | 1620 | PASS |
| 10 | `channel-host` | Channel Host | 7 | 5 | 1281 | WAIVED: FR-C6 |
| 11 | `turn-queue` | TurnQueue | 5 | 3 | 413 | PASS |
| 12 | `secret-resolver` | SecretResolver | 4 | 4 | 65 | PASS |
| 13 | `agent-adapter` | AgentAdapter | 4 | 5 | 488 | PASS |
| 14 | `cli` | CLI 薄客户端 | 3 | 1 | 1623 | PASS |
| 15 | `mcp-adapter` | MCP Tool Adapter | 2 | 3 | 457 | PASS |
| 16 | `notifier` | Notifier | 2 | 2 | 905 | PASS |
| 17 | `observer` | Observer / Health | 1 | 1 | 454 | PASS |

## 2. 需求域清单（15）

| 域 | 名称 | FR | 用例 | 主责模块 | 状态 |
|---|---|---|---|---|---|
| A | 权限审批 | 5 | 2 | authn-authz, resource-store, supervisor | PASS |
| ACC | 接入面与一致性 | 6 | 3 | authn-authz, event-bus-outbox, resource-store | WAIVED:FR-ACC4 |
| C | 通道（Channel） | 8 | 5 | channel-host, secret-resolver | WAIVED:FR-C6 |
| CFG | 配置（Config） | 12 | 10 | config-reconciler, secret-resolver | PASS |
| CLI | 命令行 | 6 | 4 | cli, event-bus-outbox, resource-store… | PASS |
| E | 事件流 | 5 | 5 | event-bus-outbox | PASS |
| ENV | 环境隔离 | 5 | 5 | authn-authz, config-reconciler, secret-resolver… | PASS |
| MCP | MCP 工具协议 | 7 | 7 | authn-authz, mcp-adapter, scheduler… | PASS |
| OPS | 运维与审计 | 5 | 4 | authn-authz, observer, resource-store | PASS |
| S | 会话（Session） | 9 | 8 | agent-adapter, supervisor | PASS |
| SEN | 监督与升级（Sentinel） | 18 | 15 | notifier, sentinel-evaluator, supervisor | PASS |
| SND | 出件与投递（Sender） | 9 | 9 | event-bus-outbox, sender-transport | PASS |
| T | 回合（Turn） | 6 | 3 | supervisor, turn-queue | PASS |
| TR | 触发器（Trigger） | 7 | 5 | scheduler | PASS |
| W | Webhook | 8 | 3 | webhook-matcher | PASS |

## 3. 对外面（12）

| ID | 名称 | 路径/协议 | 追溯 FR |
|---|---|---|---|
| S-REST | HTTP /v1 控制面 API | `/v1` | FR-ACC1, FR-ACC2, FR-ACC5, FR-ACC6 |
| S-WS | WebSocket 实时通道 | `/v1/ws（子协议 acp.realtime.v1）` | FR-ACC3, FR-E2, FR-E3, FR-E4 |
| S-SSE | SSE 事件流（降级） | `/v1/sessions/{session_id}/events` | FR-E2, FR-E3, FR-E4 |
| S-CLI | acp-prod CLI | `acp-prod` | FR-CLI1, FR-CLI2, FR-CLI3, FR-CLI4 |
| S-FILE | JSON 配置目录 | `<config_root>/*.json` | FR-ACC1, FR-CFG1, FR-CFG2, FR-CFG4 |
| S-SQLITE | SQLite 本地持久层 | `<data_dir>/acp.db` | FR-ACC1, FR-ACC4, FR-OPS5 |
| S-MCP | acp_prod MCP server | `session/new.mcpServers` | FR-MCP1, FR-MCP2, FR-MCP3, FR-MCP4 |
| S-WEBHOOK-INGRESS | Webhook 入站入口 | `/hooks/{endpoint_key}` | FR-W1, FR-W2, FR-W3, FR-W4 |
| S-ACP-GATEWAY | ACP 网关 | `/acp/agents/{key}` | FR-S3, FR-S5, FR-ACC6 |
| S-CHANNEL-PROTOCOL | Channel 插件协议 | `acp-channel/1` | FR-C1, FR-C5, FR-C7, FR-C8 |
| S-NOTIFIER-PROTOCOL | Notifier 插件协议 | `acp-sentinel-notifier/1` | FR-SEN12, FR-SEN14 |
| S-ACP-WIRE | ACP 线协议 | `stdio NDJSON JSON-RPC` | FR-S2, FR-S7, FR-S8, FR-S9 |

## 4. 业务过程（17）

| 过程 | 类别 | 步骤 | 追溯 FR | 名称 |
|---|---|---|---|---|
| `P-SESSION` | core | 9 | 7 | 常驻会话建立与多轮对话 |
| `P-TURN` | core | 8 | 7 | 回合执行管线（单执行原语） |
| `P-RESUME` | core | 6 | 4 | 会话回收与恢复 |
| `P-TRIGGER` | mechanism | 7 | 8 | 触发器调度与注入 |
| `P-WEBHOOK` | mechanism | 9 | 8 | Webhook 入站与匹配 |
| `P-SENDER` | mechanism | 6 | 9 | 出站投递与回复接回 |
| `P-CHANNEL` | mechanism | 7 | 8 | 双向通道接入与出站 |
| `P-SENTINEL` | mechanism | 10 | 15 | 监督评估、升级与回复 |
| `P-NUDGE-COMPLETE` | mechanism | 8 | 4 | nudge 注入与完成声明 |
| `P-APPROVAL` | mechanism | 5 | 7 | 权限审批 |
| `P-CONFIG` | control | 8 | 13 | 配置三面热更新 |
| `P-MCP` | control | 8 | 7 | MCP 自服务 |
| `P-EVENTS` | mechanism | 5 | 6 | 事件流、续传与订阅 |
| `P-PROMOTE` | control | 4 | 4 | 跨环境配置提升 |
| `P-OPS` | ops | 5 | 11 | 运维、排障与恢复 |
| `P-PLAYBOOK` | control | 9 | 0 | Playbook 编排（设计提案） |
| `P-PLAYBOOK-DISPATCH` | control | 6 | 0 | Playbook 单项派发（设计提案） |

## 5. 状态机（16）

| 状态机 | 主体 | 状态数 | 名称 |
|---|---|---|---|
| `SM-SESSION` | `AgentSession` | 7 | AgentSession 生命周期 |
| `SM-TURN` | `Turn` | 5 | Turn 回合 |
| `SM-ESCALATION` | `Escalation` | 7 | Escalation 升级生命周期 |
| `SM-APPROVAL` | `Approval` | 5 | Approval 审批 |
| `SM-MESSAGE` | `Message` | 12 | Message 出站消息 |
| `SM-WEBHOOK-DELIVERY` | `WebhookDelivery` | 7 | WebhookDelivery 投递 |
| `SM-CHANNEL` | `Channel` | 3 | Channel 通道 |
| `SM-CHANNEL-BINDING` | `ChannelBinding` | 3 | ChannelBinding 绑定 |
| `SM-TRIGGER` | `Trigger` | 4 | Trigger 派生状态 |
| `SM-CONFIG-GENERATION` | `ConfigGeneration` | 5 | 配置代提交 |
| `SM-SUPERVISION-EPISODE` | `SupervisionState` | 3 | 监督 episode |
| `SM-WEBHOOK-ENDPOINT` | `WebhookEndpoint` | 3 | WebhookEndpoint |
| `SM-ANOMALY` | `Anomaly` | 2 | Anomaly 异常 |
| `SM-EVENT-SUBSCRIPTION` | `EventSubscription` | 3 | EventSubscription |
| `SM-PLAYBOOK-RUN` | `PlaybookRun` | 7 | Playbook 运行生命周期（设计提案） |
| `SM-PLAYBOOK-ITEM` | `PlaybookItem` | 6 | Playbook 工作项（设计提案） |

## 6. 保留 vs 移除

- **保留（不得连带移除）**：sender、channel、sentinel、trigger 四族机制——由 `modeling/closure_check.py` 的 `RETAINED` 硬检查守护（类/过程/FR 组缺失即失败）。
- **已移除（书面豁免）**：Telegram / Slack 连接器（`acceptance/waivers/FR-C6.json`，code 侧 0 残留）；FR 仍记 WAIVED，release gate 不计 blocking。
- **设计提案（未实现）**：`P-PLAYBOOK`、`P-PLAYBOOK-DISPATCH`、`SM-PLAYBOOK-RUN`、`SM-PLAYBOOK-ITEM` —— 无 FR 追溯、无验收用例。

## 7. 已知缺口

| 缺口 | 位置 | 影响 |
|---|---|---|
| 单元门禁红：turn 读取面漏 plain-text output | `internal/app` `TestReadSurfacesTurnsAgentsTriggerRuns`；**无 ACC 用例覆盖** | `make a0` 红，黑盒无法发现 |
| 验收密度偏低 | `cli` 3 FR/1 用例、`webhook-matcher` 8 FR/3 用例 | 一条用例扛多条需求 |
| 文档自相矛盾 | `docs/18-acceptance-checklist.md:394`（FR-S7 旧 GAP 条目 vs 417 行 PASS） | 追溯结论互相打架 |
| 模型侧硬缺口 2 | `P-PLAYBOOK*` 无 FR 追溯（`make closure-check` 退出 1） | 本体不算闭环 |
| 本体散文残留 | `classes.yaml:972`、`relations.yaml:197` 仍提已移除集成 | 类名/示例与产品不符 |

版本：HEAD `9c6bce2` 附近 · 重生成方式：见 `make model-check` / `make acceptance` / `make closure-check`
