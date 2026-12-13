# 会话生命周期

## Sub-features
- 创建 managed 会话（指定 `agent`、可选 `name`/`metadata`）
- 读取单个会话（`status`、`wait_reason`、`usage`）
- 列表（游标分页）
- 关闭（幂等）、未知 id 语义（404）
- 暂停 / 恢复（`/suspend`、`/resume`）
- 补丁（`PATCH /v1/sessions/{id}` 改策略类字段）

## How to get to it (user POV)
调用控制面 API 或 `acp-prod sessions create/get/list/delete`。会话一创建就会起（或接管）一个常驻
agent 进程；没有进程时 `status` 仍可读，因为记录独立于进程。

## Driving it with curl
```bash
curl -sH "Authorization: Bearer $TOKEN" -H 'Content-Type: application/json' \
  -d '{"agent":"fake","name":"verify-lifecycle"}' "$BASE_URL/v1/sessions"        # 201 {session_id}
curl -sH "Authorization: Bearer $TOKEN" "$BASE_URL/v1/sessions/$SID"            # 200 {id,status,...}
curl -s -o /dev/null -w '%{http_code}\n' -X DELETE -H "Authorization: Bearer $TOKEN" "$BASE_URL/v1/sessions/$SID"  # 204
curl -sH "Authorization: Bearer $TOKEN" "$BASE_URL/v1/sessions/$SID"            # status=closed
curl -s -o /dev/null -w '%{http_code}\n' -X DELETE -H "Authorization: Bearer $TOKEN" "$BASE_URL/v1/sessions/sess_nope"  # 404
```

## Gotchas
- 201 只证明"记录已建"，不证明 agent 进程握过手；要看 `status` 从 provisioning 变 idle。
- `status=closed` 之后记录仍可读，只有 `POST /turns` 会 409 `session_closed`。
- 已删除的会话再删仍返回 204（幂等），别拿它当"存在性检查"。
