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
| `/v1` 路由 | 74 |
| OpenAPI path / op | 30 / 45 |
| OpenAPI 已路由 | 39 / 45（缺 6） |
| MCP 工具已路由 | 24 / 24 |
| 测试函数 | 285 |
| docs（00–18） | 19 |

缺口（OpenAPI op 无实现路由）：
- `POST /v1/agents`（createAgent）
- `PATCH /v1/agents/{agent_id}`（updateAgent）
- `DELETE /v1/agents/{agent_id}`（deleteAgent）
- `PATCH /v1/sessions/{session_id}`（updateSession）
- `DELETE /v1/sessions/{session_id}`（deleteSession）
- `POST /v1/event-subscriptions`（createEventSubscription）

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
| 会话托管与生命周期 | FR-S1–S9（9） | `supervisor`、`agent-adapter` | `/v1/sessions`、MCP `acp_session_*` | A1/D1 测试、`TestSessionListCursorAndFilters` | 机制已落；`PATCH`/`DELETE /v1/sessions/{id}` 未路由（2） |
| 回合与 FIFO | FR-T1–T6（6） | `supervisor`、`turn-queue` | `/v1/sessions/{id}/turns`、`/v1/turns/{id}`、cancel | A1/A2、D7 drain、`TestReadSurfaces…` | 机制已落；读写面已补 |
| 触发与调度 | FR-TR1–TR7（7） | `scheduler` | `/v1/triggers`、`/v1/triggers/{id}/runs` | A2、`TestA2_*`、`TestReadSurfaces…` | 机制已落 |
| Webhook 入站 | FR-W1–W8（8） | `webhook-matcher`、`sender-transport` | `/v1/webhook-endpoints`、`/hooks/{key}` | A2/D6、`TestW*`、SSRF 回归 | 机制已落；真实第三方验签未做 |
| 出站消息与回复 | FR-SND1–SND9（9） | `sender-transport` | `/v1/senders`、`/v1/messages`、MCP `acp_message_*` | B/D2、`TestSND*`、`netpolicy` | 机制已落；真实 provider 外呼延后 |
| 双向通道 | FR-C1–C8（8） | `channel-host` | `/v1/channels`、`/v1/channel-bindings` | B、`TestC1..C8` | 机制已落；真实 Telegram/Slack E2E 延后 |
| 监督与升级 | FR-SEN1–SEN18（18） | `sentinel-evaluator`、`notifier` | `/v1/escalations`、supervision | A3/D5、`TestSEN*` | 机制已落；callback 已接 `netpolicy` |
| 审批 | FR-A1–A5（5） | `approval-service` | `/v1/approvals` | A3/K1–K6、`TestA*` | 机制已落；MCP 明确不暴露 decide |
| 事件与订阅 | FR-E1–E5（5） | `event-bus-outbox` | `/v1/events`、`/v1/event-subscriptions` | A0–A2、`TestE*` | 机制已落；`POST /v1/event-subscriptions` 未路由（1） |
| 配置与文件面 | FR-CFG1–CFG12（12） | `config-reconciler` | `/v1/config`、`*.json` | `TestCFG*`、`ApplyConfig` | 机制已落；agents 文件面投影待核 |
| MCP 面 | FR-MCP1–MCP7（7） | `mcp-adapter`、`mcp-transport` | stdio、24 工具 | `TestMCP2_*`、`TestMCPStdioTransportRealWire`、C3b | 24/24 路由；HTTP/注入/scope 过滤/`surface=mcp` 未做 |
| 访问控制与限流 | FR-ACC1–ACC6（6） | `authn-authz`、`resource-store` | `/v1/keys`、`/v1/whoami`、429 | A0/D1/D2、`TestD2_*` | 机制已落 |
| 环境与隔离 | FR-ENV1–ENV5（5） | `authn-authz`、`netpolicy` | env scope、SSRF 策略 | D1 11 子测、D6 45 形态 | 机制已落 |
| CLI | FR-CLI1–CLI6（6） | `cli`、`cmd/acp`、`cmd/acp-mcp` | `acp db …`、`acp-mcp` | `TestCLI*`、`TestAcceptance_CLI5` | **部分**：仅 `db` 与 MCP stdio 接线；docs/16 其余命令为规划 |
| 可观测与运维 | FR-OPS1–OPS5（5） | `observer`、`object-store` | `/metrics`、`/healthz`、`/readyz` | D4 12 指标、发布门 9 步、drain 双测 | 机制已落；usage 重启回填、turn 状态投影残余 |

## 2. 业务线清单矩阵

| 业务线 | 用户结果 | 覆盖功能域 | 主要产品面 | 验收证据 | 状态 / 缺口 |
|---|---|---|---|---|---|
| Agent 托管与多回合 | 建会话、多回合、取消/恢复、重启不丢 | S/T | HTTP + MCP | A1、A2-3、D7 | 机制已落；会话写端点缺 PATCH/DELETE |
| 自动化触发与 Webhook | 文件/API 定义、签名入站、去重、定时 | TR/W | HTTP + 文件面 | A2、D2、SSRF | 机制已落 |
| 出站消息与回复路由 | 发送、抑制、配额、回复唤醒 | SND | HTTP + MCP | B、D2、D6 | 机制已落；真实外呼延后 |
| 双向通道接入 | 入站消息→回合→有序出站 | C | HTTP + in-process | B、C1–C8 | 机制已落；真实平台 E2E 延后 |
| 人机监督与审批 | park→升级→回复→续跑；审批不可自批 | SEN/A | HTTP + inbox/callback | A3、D5、K1–K6 | 机制已落 |
| 平台治理 | 租户/环境隔离、限流、审计、用量、计费 | ACC/ENV/OPS | HTTP + metrics | D1–D4、release gate | 机制已落；审计 best-effort、usage 回填残余 |
| 开发者与 Agent 界面 | 24 工具、CLI、MCP 接入 | MCP/CLI | stdio + CLI | MCP E2E、C3b、CLI 测试 | 部分：MCP HTTP/注入/scope、CLI 多命令未做 |
| 运维与发布 | 健康、指标、告警、drain、发布门 | OPS | HTTP + scripts | D4/D7、9 步门 | 机制已落；独立 VERDICT 未成立 |

## 3. 产品面清单矩阵

| 产品面 | 入口 | 实现范围 | 验证 | 缺口 |
|---|---|---|---|---|
| HTTP `/v1` API | `cmd/server` | 74 条 `/v1` 路由；OpenAPI 45 op 中 39 已路由 | 门禁 + app/api 测试 | 剩 6：agents C/U/D、session PATCH/DELETE、event-subscriptions POST |
| MCP stdio | `cmd/acp-mcp` | 24/24 工具；JSON-RPC 2.0；bridge 到 `/v1` | `TestMCPStdioTransportRealWire`（7 调用） | 无 |
| MCP Streamable HTTP | — | **未实现** | — | 协议/鉴权/测试 |
| CLI | `cmd/acp` | `db backup/check/migrate` | CLI 测试 | `sessions/triggers/senders` 等命令未接线 |
| ACP gateway | `access_mode=gateway` | 配置/契约预留 | — | 真实 ACP server/client wire 未实现 |
| 配置文件面 | `*.json` + `ApplyConfig` | triggers/senders/channels 投影 | A2/CFG 测试 | agents/bindings/supervision 投影待核 |
| Web UI | — | **无（headless）** | — | 无 |
| 文档/契约 | `docs/`、`contracts/` | 19 docs（00–18）+ OpenAPI + 目录 + 闭合检查 | closure/consistency 全绿 | 公开 API 站点延后 |

## 4. 维护与判定

- 数字（FR 数、`/v1` 路由、OpenAPI op、已路由、MCP 工具、测试函数、docs 数）由 `python3 scripts/gen_acceptance_matrix.py --write` 写入 `BEGIN:auto` 块；`--check` 在门禁中失败即阻断。
- 手工维护：每行的「状态 / 缺口」、以及新增功能域时补一行；脚本会校验每个 FR 域的行含正确的 `FR-X1–Xn（n）` 计数串。
- 交付判定仍按 PRD §12.1（发布级）与 §12.4（变更级 DoD）；本矩阵只是盘点，不替代独立 VERDICT。
