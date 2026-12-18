# Webhook 入站

## Sub-features
- 注册 endpoint（`POST /v1/webhook-endpoints`，key 由服务端生成）
- 入站投递（`POST /hooks/{endpoint_key}`，HMAC-SHA256 + 时间戳 ±5min）
- 匹配到触发器 → 注入回合
- 投递记录与重试（`SM-WEBHOOK-DELIVERY`）

## How to get to it (user POV)
外部系统（IM、CI、工单）往 endpoint 打一条签名请求，产品把它变成一次回合。

## Driving it with curl
签名 = `hex(hmac_sha256(secret, timestamp + "." + body))`，**secret 在创建 endpoint 时由调用方给出**：
```bash
curl -sH "Authorization: Bearer $TOKEN" -H 'Content-Type: application/json' \
  -d '{"name":"my-hmac","secret":"<自定义 secret>"}' "$BASE_URL/v1/webhook-endpoints"
# → {id, endpoint_key}；endpoint_key 拼进 /hooks/{endpoint_key}
TS=$(date +%s)
SIG=$(python3 -c "import hmac,hashlib,sys;print(hmac.new(b'$SECRET',(b'$TS'+b'.'+sys.argv[1].encode()),hashlib.sha256).hexdigest())" "$BODY")
curl -s -X POST "$BASE_URL/hooks/$ENDPOINT_KEY" \
  -H "X-ACP-Timestamp: $TS" -H "X-ACP-Signature: $SIG" -H 'Content-Type: application/json' -d "$BODY"
```

## Gotchas
- 时间戳超出 ±5min 一律拒绝；用 `date +%s`，不要手工拼（服务端窗口 ±5 min）。
- 投递记录读 `GET /v1/webhook-deliveries`，信封键是 **`deliveries`**（不是 `data`）；一次成功入站应看到 `status=injected`、`matched_triggers` 非空、`error` 为空。
- `event_callback_allow_private=1` 只对**出站**回调的内网地址放行，不影响入站鉴权。
- endpoint key 是资源的一部分，删除再建会换 key，旧签名请求全部 404。
