# 权限审批

## Sub-features
- agent 发 `session/request_permission` → 生成 Approval 资源（`kind=permission`）
- 列出待决（`GET /v1/approvals?status=pending`）
- 人工决定（`POST /v1/approvals/{id}/decide`，`approve`/`deny` + 原生 optionId）
- 超时（默认 5min → deny）、回合结束撤销未决、迟到批准无效

## How to get to it (user POV)
agent 要写文件/执行命令时停下来等审批；用户在客户端看到审批项并决定。生产默认 `deny-all`，
非生产默认 `approve-reads`；per-session 显式值优先。

## Driving it with curl
审批可以**直接创建**，不需要让 fake-agent 配合（实测：2026-12-13 维护运行）：
```bash
AID=$(curl -sH "Authorization: Bearer $TOKEN" -H 'Content-Type: application/json' \
  -d "{\"session_id\":\"$SID\",\"kind\":\"permission\",\"request\":{\"tool\":\"demo\"}}" \
  "$BASE_URL/v1/approvals" | jq -r .id)
curl -sH "Authorization: Bearer $TOKEN" "$BASE_URL/v1/approvals?status=pending&session_id=$SID"   # 含 $AID
curl -sH "Authorization: Bearer $TOKEN" -H 'Content-Type: application/json' \
  -d '{"decision":"deny"}' "$BASE_URL/v1/approvals/$AID/decide"                                   # status=denied/rejected
```
真实 agent 的路径：agent 发 `session/request_permission` → Supervisor 建审批（要验这条才需要能触发权限的 agent 脚本）。

## Gotchas
- 审批是**回合内阻塞**的：不决定就把回合挂在那里（直到超时 deny），不要以为请求已失败。
- `option_id` 必须原样回传 agent 给的值，否则"记住此选择"会错位。
- 想造稳定数据要显式指定 `permission_policy`，别依赖环境默认值。
