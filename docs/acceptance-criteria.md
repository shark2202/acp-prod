---
type: Reference
title: "验收判据矩阵（ATDD）"
description: "每条验收用例覆盖哪些 FR、判据原文是什么、断言落成什么、最近一次结果——由脚本生成，禁止手改。"
tags: [acceptance, atdd, traceability]
status: stable
---

# 验收判据矩阵（ATDD）

生成物：`python3 scripts/gen_acceptance_criteria.py --write`。判据原文来自 `docs/11-prd.md`（第 5 列），覆盖关系来自 `acceptance/cases.py`，结果来自 `acceptance/reports/latest.json`。

最近一次运行：`20261211T061408Z` · 代码树指纹 `843b0b17d455bbc1`（任何 `.go` 改动都会让该结果失效）。

| 用例 | 标题 | 覆盖 FR | 判据原文（首个 FR） | 断言摘要 | 结果 |
| --- | --- | --- | --- | --- | --- |
| ACC-01 | Health, readiness, metrics and authenticated … | 5: FR-ACC1, FR-ACC2, FR-ACC6… | 四写面 + 持久层映射一致 | health.status == 200 · ready.status == 200 | PASS |
| ACC-02 | Session creation, turn execution, turn listing | 6: FR-S1, FR-S3, FR-T1… | 同一会话同时只有一个持有者；进程数与会话数对应 | detail.get("status") in {"idle", "provisioning", "running", "waiting"} · bool(tid) | PASS |
| ACC-03 | Session close and missing-resource semantics | 3: FR-S1, FR-S3, FR-S6 | 同一会话同时只有一个持有者；进程数与会话数对应 | deleted.status == 204 · closed.get("status") == "closed" | PASS |
| ACC-04 | Event stream emits committed turn events | 3: FR-E1, FR-E2, FR-E3 | `(workspace_id, seq)` 唯一；`id` 为 `evt_` | bool(tid) · bool(got) | PASS |
| ACC-05 | Trigger create/get/list/delete projection | 3: FR-TR1, FR-TR2, FR-TR7 | 无隐藏创建路径 | bool(tid) · got.get("id") == tid | PASS |
| ACC-06 | Agent registration lifecycle | 2: FR-CFG1, FR-CFG3 | 三面同权，无隐藏特权通道 | bool(aid) and bool(key) · got.get("id") == aid | PASS |
| ACC-07 | Configuration status surface | 2: FR-CFG1, FR-CFG10 | 三面同权，无隐藏特权通道 | cfg.status == 200 · status.status == 200 | PASS |
| ACC-08 | Webhook endpoint lifecycle without secret dis… | 2: FR-W1, FR-W3 | 不区分“不存在/停用”（404） | bool(eid) and bool(key) · got.get("id") == eid | PASS |
| ACC-09 | Audit and usage are populated after a complet… | 3: FR-OPS1, FR-OPS2, FR-ACC5 | 所有写面（file/api/mcp/cli/ws）都留审计 | bool(tid) · bool(rows), "audit export returned no rows after writes") | PASS |
| ACC-10 | CLI usage and audit export map to the public … | 3: FR-CLI1, FR-CLI2, FR-CLI4 | 命令↔API 一一映射 | usage.returncode == 0 · isinstance(parsed, dict) and isinstance(parsed.get("data"), list) | PASS |
| ACC-11 | MCP stdio bridge lists and calls the generate… | 3: FR-MCP2, FR-MCP5, FR-MCP6 | 参数/scope/风险一致 | proc.returncode == 0 · 1 in by_id and by_id[1].get("result", {}).get("protocolVersion") | PASS |
| ACC-12 | MCP Streamable HTTP bridge | 2: FR-MCP2, FR-MCP6 | 参数/scope/风险一致 | init.status == 200 · bool(sid_header) | PASS |
| ACC-13 | MCP catalog excludes forbidden tools | 2: FR-MCP2, FR-MCP5 | 参数/scope/风险一致 | len(tools) == 25 · "acp_escalation_reply" not in tools, "forbidden escalation reply tool… | PASS |
| ACC-14 | Park transitions a session into supervision c… | 2: FR-SEN1, FR-SEN2 | 字段符合 03 §7 / schema | parked.status in (200, 202, 204) · current.get("status") == "waiting" | PASS |
| ACC-15 | Approval request, pending list and human deci… | 4: FR-A1, FR-A2, FR-A3… | 含工具、参数摘要、风险、原始请求引用 | bool(aid) · aid in [a.get("id") for a in _items(pending)] | PASS |
| ACC-16 | Sender, channel and message list surfaces | 4: FR-SND1, FR-SND2, FR-C1… | kind≠type 在 API/MCP 层拒绝 | isinstance(_items(senders), list) · isinstance(_items(channels), list) | PASS |
| ACC-17 | Message replay is scoped, idempotent and link… | 2: FR-SND5, FR-SND6 | 每 Message 有终态；attempts 可查 | bool(sender_id) · bool(original) | PASS |
| ACC-18 | MCP token lifecycle and dynamic authentication | 1: FR-MCP1 | token 绑定 workspace+env+session+scopes | bool(token) and bool(token_id) · who.status == 200 | PASS |
| ACC-19 | Config validate, dry-run and apply through th… | 2: FR-CFG1, FR-CFG10 | 三面同权，无隐藏特权通道 | valid.get("valid") is True · bad.status == 422 | PASS |
| ACC-27 | Config generation rollback restores the previ… | 3: FR-CFG1, FR-CFG9, FR-CFG10 | 三面同权，无隐藏特权通道 | first.get("applied") is True and isinstance(first_gen, int) · second.get("applied") is True and isinstance(second_gen, int) | PASS |
| ACC-20 | Event-subscription dead-delivery replay | 1: FR-E1 | `(workspace_id, seq)` 唯一；`id` 为 `evt_` | bool(sub_id) · replayed.get("replayed") is True and replayed.get("status") == "pendi… | PASS |
| ACC-21 | Signed webhook ingress, fan-out, delivery lif… | 5: FR-W2, FR-W5, FR-W6… | 错签/过期 401 | bool(endpoint_key) and bool(endpoint_id) · wrong.status == 401 | PASS |
| ACC-22 | MCP self preset filters tools and confines co… | 1: FR-MCP3 | scope 不足 → 403；`acp_escalation_reply` 不存在 → `-32601`；完成只能作用… | bool(token) and bool(token_id) · proc.returncode == 0 | PASS |
| ACC-23 | Manual trigger run injects a sourced, payload… | 2: FR-TR5, FR-TR6 | 不执行表达式/代码；payload 超限截断 + 引用 | bool(trigger_id) · bool(run1) | PASS |
| ACC-24 | Session completion is idempotent and a new ex… | 1: FR-SEN18 | agent 声明→`supervision.completed` 且不再 nudge；重复声明只有一条事件；回合失败不… | "enabled" in policy · first.get("status") == "completed" | PASS |
| ACC-25 | Cross-environment and cross-workspace reads f… | 1: FR-ENV1 | 查询强制双过滤 | bool(env) and bool(ws) · cross_who.status == 404 | PASS |
| ACC-26 | SSE Last-Event-ID resumes without gaps or dup… | 1: FR-E3 | 不重不漏（按 `event.id` 去重）；缺口显式 | bool(frames1), "first SSE stream returned no events") · any(f["event"] == "turn.completed" for f in frames1) | PASS |
| ACC-28 | Sender resource and suppression control plane | 2: FR-SND1, FR-SND9 | kind≠type 在 API/MCP 层拒绝 | bool(sid) and created.get("type") == "email" · created.get("used_today") == 0 | PASS |
| ACC-29 | Channel and binding lifecycle on the real HTT… | — | — | bool(channel_id) · channel.get("status") == "stopped" | PASS |
| ACC-30 | Session list filter, PATCH projection and tur… | 1: FR-T5 | 相同 key 同 body 返回原 turn；不同 body 409 | idle · isinstance(listing.get("data"), list) | PASS |
| ACC-31 | Config bundle dangling reference and file/exp… | 2: FR-CFG2, FR-CFG11 | 引用缺失则整份 apply 失败并返回 JSON Pointer，不落任何部分变更 | invalid.status == 422 · problem.get("code") == "config_invalid" | PASS |
| ACC-32 | Deterministic park reasons map to distinct es… | 3: FR-SEN17, FR-SEN3, FR-SEN8 | 仅 `status=waiting` 不能判定暂停或完成；工具错误或催满→escalate；`ask_user→que… | not channel · channel_session.get("status") == "waiting" | PASS |
| ACC-33 | Supervision policy gates disable actions and … | 2: FR-SEN11, FR-SEN3 | 误报可审计、可调参 | heartbeat.get("reason") == "nudge_budget_exhausted" · not rows | PASS |
| ACC-49 | Sentinel modules and nudge_append validation … | 1: FR-SEN12 | 内置、源码包与进程插件同契约 | valid.get("modules") == valid_modules · valid.get("nudge_append") == "continue {{wait_reason}}" | PASS |
| ACC-50 | Bounded HTTP classifier verdicts drive Sentin… | 1: FR-SEN4 | 限速同会话同窗口一次；返回 `done` 按未知 verdict 处理 | bool(sid) · not escalations | PASS |
| ACC-48 | Escalation reply resolves, wakes a supervisio… | 1: FR-SEN7 | resume 失败明确报错，不静默新建 | bool(esc_id) · reply.get("id") == esc_id | PASS |
| ACC-46 | Turn cancellation and configured prompt timeo… | 1: FR-T4 | 取消保留队列其余条目；事件可见 | cancelled.status == 200 · final.get("status") == "cancelled" | PASS |
| ACC-45 | Workspace session and daily-turn hard quota | 1: FR-OPS3 | 分层限流（见 07 §4/§5） | bool(sid) · denied.status == 429 | PASS |
| ACC-44 | CLI database backup and integrity check | 1: FR-OPS5 | 每季度一次恢复演练，实测 RPO/RTO 达标并留书面记录 | result.returncode == 0 · backup.is_file() and backup.stat().st_size > 0 | PASS |
| ACC-73 | CLI local db operations: backup, check, migra… | 1: FR-CLI6 | 加锁、不暴露网络 | migrate.returncode == 0 · "db migrate: ok" in migrate.stdout | PASS |
| ACC-43 | Deleted config document is reported as file_m… | 1: FR-CFG8 | 防误删线上资源 | "triggers.json" in missing | PASS |
| ACC-42 | File config hot reload projects triggers and … | 2: FR-CFG4, FR-CFG6 | `file_hash` 相同则跳过 | bool(found), "config watcher did not project triggers.json") · bool(trigger_id) | PASS |
| ACC-40 | Webhook sender HTTPS/SSRF policy | 1: FR-SND3 | URL 不可原地改；私网默认拒绝；不跟随重定向 | bad.status in (400, 422) · bool(sid) and good.get("type") == "webhook" | PASS |
| ACC-66 | Sender pre-send reserve: idempotency, URL pol… | 1: FR-SND4 | 失败 `suppressed/duplicate/quota_exceeded` 不投递，释放配额 | bool(sender_id) · bool(first_id) | PASS |
| ACC-67 | Sender daily quota fails closed with no extra… | 1: FR-SND4 | 失败 `suppressed/duplicate/quota_exceeded` 不投递，释放配额 | body.get("code") == "quota_exceeded" · obs.get("used_after_first") == 1 | PASS |
| ACC-76 | Email sender delivers through SMTP, then supp… | 1: FR-SND4 | 失败 `suppressed/duplicate/quota_exceeded` 不投递，释放配额 | bool(sender_id) · bool(message_id) | PASS |
| ACC-68 | Sender quota rejection is a structured non-2xx | 1: FR-SND8 | 不静默换身份/地址 | unknown.status == 404 · unknown.json().get("code") == "not_found" | PASS |
| ACC-69 | Email reply routes to the original session by… | 1: FR-SND7 | 找不到 token → `unrouted` 队列可关联，不丢弃 | bool(sender_id) · bool(message_id) | PASS |
| ACC-41 | MCP high-risk supervision policy requires hum… | 1: FR-MCP4 | 无 `approval.decide` 工具；`acp_supervision_set` 为 operator + A… | bool(token) and bool(token_id) · pending.status == 202 | PASS |
| ACC-39 | MCP self trigger budget defaults and paused e… | 1: FR-MCP7 | 无限自转被自动停用；事件与审计可见 | bool(token) and bool(token_id) · defaulted.get("max_runs") == 1000 | PASS |
| ACC-35 | Session suspend reclaims and resume reuses th… | 2: FR-S4, FR-S5 | 回收不删会话；下次输入触发 resume | suspended.get("status") == "suspended" · detail.get("status") == "suspended" | PASS |
| ACC-34 | Multi-file config candidate is all-or-nothing | 1: FR-CFG5 | 全有或全无；读者看不到半套 | applied.get("applied") is True · isinstance(gen1, int) and gen1 > gen0 | PASS |
| ACC-36 | Terminal at/delay triggers keep one stable in… | 1: FR-TR4 | 事件可见；`next_run_at`/`scheduled_for` 稳定 | bool(at_id) · created.get("next_run_at") == at_value | PASS |
| ACC-37 | max_runs and expires_at stop execution and em… | 1: FR-TR4 | 事件可见；`next_run_at`/`scheduled_for` 稳定 | manual.get("max_runs") == 1 · first_run.get("status") == "succeeded" | PASS |
| ACC-38 | Trigger concurrency, misfire policy validatio… | 1: FR-TR3 | 会话忙按策略；补跑有上限（默认 1，封顶 10） | bad.status == 422 · bad.json().get("code") == "invalid_schedule" | PASS |
| ACC-51 | acp_prod.json hot_reload drives watch cadence… | 1: FR-CFG12 | schema 与实现一致 | — | PASS |
| ACC-52 | Session config option applies and rejected op… | 1: FR-S8 | 不支持的选项 agent 仍能工作 | created.status == 202 · bool(tid) | PASS |
| ACC-55 | ACP client advertises no fs/terminal/auth and… | 1: FR-S9 | 请求被拒返回 `-32601`；凭据经 env / `secret_ref`；认证型 agent 明确失败 | bool(init_records) · params.get("clientCapabilities") == {} | PASS |
| ACC-61 | ACP protocol version is selected per connecti… | 1: FR-S7 | 按连接选版本；未知字段/枚举安全忽略；两套契约测试 | v1_params.get("protocolVersion") == 1 · v1_params.get("clientCapabilities") == {} | PASS |
| ACC-56 | NDJSON framing survives a stderr flood and an… | 1: FR-S2 | 分帧正确；超大帧/EOF 不崩；stderr 不污染协议 | done.get("status") == "succeeded" · wait_until(lambda: bool(_frame_records(frames_path, "session/prompt")… | PASS |
| ACC-57 | Malformed agent frame fails the turn but not … | 1: FR-S2 | 分帧正确；超大帧/EOF 不崩；stderr 不污染协议 | done.get("status") == "failed" · elapsed < 5.0 | PASS |
| ACC-58 | Public config conflict injection preserves an… | 1: FR-CFG7 | `take_file\|take_api`；不静默覆盖 | all(not thread.is_alive() for thread in threads), "cfg7 writers did n… · set(results) == {"a", "b"} | PASS |
| ACC-59 | nudge_append renders observable signals; MCP … | — | — | bool(sid) · needle in text | PASS |
| ACC-70 | nudge_append whitelist renders last_assistant… | 1: FR-SEN16 | 不配 append → 固定信封照常 nudge；配合法 append → 注入回合按变量替换追加；引用 `goal`… | bool(sid) · policy_before.get("nudge_append") == append | PASS |
| ACC-71 | nudge is an optional budgeted turn that never… | 1: FR-SEN15 | 无 goal/open plan 的会话制造模糊停车 → 仍注入一条 `source=supervision` 回合且… | bool(sid) · bool(tid) | PASS |
| ACC-72 | Detectors are deterministic/no-network and mo… | 1: FR-SEN13 | 审计与指标可见 | bool(sid) · det_policy.get("classifier_enabled") is True | PASS |
| ACC-60 | Deterministic response_duplicate loop breaker… | 1: FR-SEN10 | 先 nudge（仅当 nudge 启用），超 `max_repeats`(3) escalate(loop)；与 pa… | bool(sid) · loop_esc.get("reason") == "duplicate_loop" | PASS |
| ACC-62 | WebSocket /v1/ws handshake, subscription, hea… | 1: FR-ACC3 | 多会话多路复用；慢消费者不阻塞 | status == 400 and b"subprotocol acp.realtime.v1 required" in body · status == 400 and b"missing Sec-WebSocket-Key" in body | PASS |
| ACC-63 | Event filtering, admin-only debug and secret … | 1: FR-E5 | debug 需 `admin:*`；脱敏检查 | bool(events), "session-filtered SSE returned no events") · all(event.get("session_id") == sid_a for event in events) | PASS |
| ACC-64 | CLI events tail --follow resumes from the las… | 1: FR-CLI5 | 断线后 `--follow` 以最后 `seq` 续传，不丢事件、不重复投递 | proc.stdout is not None · proxy.first_ready.wait(10), "CLI did not establish the first SSE stre… | PASS |
| ACC-74 | Sessions stay pinned to their environment nod… | 1: FR-ENV3 | runtime 节点标记 environment | who_a.get("environment_id") == "dev" · who_b.get("environment_id") == "prod" | PASS |
| ACC-77 | Independent deployments: per-environment API … | 1: FR-ENV2 | 即使代码有 bug 也无法跨环境读写 | node_a.token != node_b.token, "the two deployments share a bearer tok… · node_a.port != node_b.port | PASS |
| ACC-75 | CLI profile config: api/env/workspace, 0600 t… | 1: FR-CLI3 | `--token-stdin`；脱敏 | dev.returncode == 0 · len(requests) == 1 | PASS |
| ACC-78 | Default inbox+callback notifier isolates a ca… | 1: FR-SEN6 | 至少一个成功即 `awaiting_reply`；通知失败不回滚升级 | bool(esc_id) · set(by_channel) == {"inbox", "callback"} | PASS |
| ACC-79 | SQLite stays local: no HTTP file exposure, CL… | — | — | proc is not None # require() above already failed on None; narrow for… · live_db.is_file() | PASS |
| ACC-80 | Cross-environment config promotion via export… | 1: FR-ENV4 | 每次 export/apply 留一条审计事件，含操作者、源/目标环境与 diff 摘要 | who_dev.get("environment_id") == "dev" · who_prod.get("environment_id") == "prod" | PASS |
| ACC-81 | Approval remember rules: scoped, visible, rev… | 1: FR-A5 | 规则生效范围可见、可撤销 | bool(ws) and bool(env) · first.get("status") == "pending" | PASS |
| ACC-82 | Signed webhook ingress sustains worst-of-5 p9… | 1: FR-W4 | ingress 不调用 agent；p99 < 100ms | bool(endpoint_key) and bool(endpoint_id) · bool(trigger_id) | PASS |
| ACC-83 | Bounded event subscription lag turns into an … | 1: FR-E4 | 缓冲上限可配；溢出有事件 | resp.status == 200 · seen_lag | PASS |
| ACC-84 | Duplicate channel target replaces the old bin… | 1: FR-C4 | 重复绑定替换旧绑定并审计 | bool(channel_id) · bool(first_id) | PASS |
| ACC-85 | response_timeout first-token threshold cancel… | 1: FR-SEN9 | 命中 `anomaly.detected` + cancel/escalate 按策略 | bool(sid) · final.get("status") == "failed" | PASS |
| ACC-86 | Production guard: weak defaults fail startup,… | 1: FR-ENV5 | 审批/配额更严 | proc.returncode != 0 · "ACP_PROD_TOKEN" in weak | PASS |
| ACC-87 | Channel data plane: five outbound kinds order… | 1: FR-C3 | 慢插件不阻塞 agent；溢出 `seq` 缺口事件 | bool(channel_id) · started.status == 200 | PASS |
| ACC-88 | Channel one-way: outbound-only binding reject… | 1: FR-C5 | 验收含真实入站 | bool(channel_id) · bool(binding_id) | PASS |
| ACC-89 | Process channel: install, inbound/outbound, e… | 2: FR-C8, FR-C7 | `process` 崩溃不影响其他通道/会话；不兼容即 `failed` | denied.status == 403 · bool(plugin_id) | PASS |
| ACC-90 | Process notifier blackbox: plugins.json disco… | 1: FR-SEN14 | 换 Notifier 不改变判定顺序与不变量 K1–K6（05 §5.12） | row is not None · bool(plugin_id) | PASS |
| ACC-47 | Escalation survives restart with unique open … | 1: FR-SEN5 | 重启后未解决升级仍在 | bool(first_id) · first.get("status") in OPEN_ESCALATION_STATUS | PASS |

## 怎么读

- **判据原文** 是业务方可读的验收标准（PRD 第 5 列），**断言摘要** 是该用例实际断言的前两条——两者不对齐就是缺口。
- 结果只有三种：`PASS` / `FAIL` / `未测`。`未测` 表示这次运行没有该用例，不得并入 PASS。
- 本文件是**投影**，不是事实源；改判据改 PRD，改用例改 `acceptance/cases.py`，然后 `--write` 重新生成本文件。
