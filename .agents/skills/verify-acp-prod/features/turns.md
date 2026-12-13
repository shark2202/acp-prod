# 回合执行与读取

## Sub-features
- 注入回合（`{"text": "..."}`，可带 `source`）
- 轮询回合终态（`succeeded` / `failed` / `cancelled`）
- 列出会话的回合（`limit`、`before` 游标）
- 取消（DELETE 回合或 `POST /v1/sessions/{id}/cancel`）

## How to get to it (user POV)
用户在会话里发一句话；API 返回 202 + `turn_id`，之后用 turn 读取接口看结果。触发器、Webhook、
通道入站、审批回复都走同一入口，所以这里的旅程覆盖所有注入机制。

## Driving it with curl
```bash
TID=$(curl -sH "Authorization: Bearer $TOKEN" -H 'Content-Type: application/json' \
  -d '{"text":"hello"}' "$BASE_URL/v1/sessions/$SID/turns" | python3 -c 'import json,sys;print(json.load(sys.stdin)["turn_id"])')
for _ in $(seq 1 200); do
  st=$(curl -sH "Authorization: Bearer $TOKEN" "$BASE_URL/v1/turns/$TID" | python3 -c 'import json,sys;print(json.load(sys.stdin)["status"])')
  case "$st" in succeeded|failed|cancelled) break;; esac; sleep 0.15
done
curl -sH "Authorization: Bearer $TOKEN" "$BASE_URL/v1/sessions/$SID/turns?limit=20"
```

## Gotchas
- **两个读取面**：公开 API（`internal/api`）的 list 与 get 都返回 `output`（实测 `"fake reply"`）；
  `internal/app` 的投影（`d_read_surfaces.go`）仍漏 `output`，这是 `make a0` 红的那个单测。断言回复文本时
  打公开 API，别拿 app 层当验收面，也别据此说 API 坏了。
- `fake-agent` 的回复内容随 `--agent-args` 变化；要断言具体文本时先看 `cmd/fake-agent`。
- 轮询要有上限（25s 足够）；无上限会在 agent 起不来时挂死。
