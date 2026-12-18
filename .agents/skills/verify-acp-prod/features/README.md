# Feature map · verify-acp-prod

每条 journey 就是"用户怎么走到这个功能、怎么驱动、什么可观察状态算通过"。驱动入口统一是
`$BASE_URL` + `Authorization: Bearer $TOKEN`（见 `../SKILL.md` 的 up/doctor/down）。

| 功能 | 文件 | 关键路由 | 追溯 FR |
|---|---|---|---|
| 会话生命周期 | [session-lifecycle.md](session-lifecycle.md) | `POST/GET/DELETE /v1/sessions` | FR-S1 FS-S3 FR-S6 |
| 回合执行与读取 | [turns.md](turns.md) | `POST /v1/sessions/{id}/turns`、`GET /v1/turns/{id}` | FR-T1..T6 |
| 权限审批 | [approvals.md](approvals.md) | `GET /v1/approvals`、`POST /v1/approvals/{id}/decide` | FR-A1..A5 |
| Webhook 入站 | [webhook-ingest.md](webhook-ingest.md) | `POST /hooks/{endpoint_key}` | FR-W1..W8 |
| 终端看板 | [tui.md](tui.md) | `acp-tui --once` | FR-CLI1（新） |

验收基准（门禁阈值 / 指标阈值 / 证据契约）：[../baseline.md](../baseline.md)；一键复跑：
`bash .agents/skills/verify-acp-prod/scripts/baseline.sh`。

新功能先加文件再驱动；不要改 journey 去迁就实现——失败就写在 Gotchas 里。
