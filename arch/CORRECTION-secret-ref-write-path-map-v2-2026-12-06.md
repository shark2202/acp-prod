# 更正：secret_ref 写入路径地图 v2（acp_prod，2026-12-06 00:4x CST 实测）

> 本文**作废并替换** `arch/R-2026-12-06-secret-ref-closed-type-and-gate.md` 与技能
> `secret-ref-write-path-map-acp-prod/SKILL.md` 中关于「5 个写入点」「webhook_endpoint 只有
> 一个写入点」「secretRefFrom 把裸值包装成 `literal:`」的全部表述。那三处都错。
> 触发这次更正的，是独立安全测试 00:34 信里的三条线索。方向对，我给她的底数错。

## 0. 结论

- 落库语句 **9 条**，覆盖 **4 张表**。不是 5 个写入点。
- 其中**未校验的 4 条**（此前报 2 条），全部集中在 `webhook_endpoint` 与 `sender`。
- `webhook_endpoint` 有**两个**可达写入路径，两条都裸值直落，且**更新路径根本不经过
  `secretRefFrom`**。
- `secretRefFrom` **不包装** `secret_ref`，原样返回（`ingress.go:1093`）。
- `checkSecretRefAt` 的字面调用点确实是 3 个，但这个数**不能当「已校验写入点」的分母**，
  因为有一个两行的包装器 `checkSecretRef`（`event_subscriptions.go:111-113`）在中间。
  按调用点数会漏掉 2 条真实写入。

## 1. 四条线索逐条裁决

| 线索 | 位置 | 裁决 | 依据 |
|---|---|---|---|
| PATCH 更新路径 | `internal/webhook-matcher/ingress.go:363-364` | **真·新写入点，我漏了** | `if v := str(body["secret_ref"]); v != "" { nextSecret = v }` → `:371 e.SecretRef = nextSecret` → `:376 UPDATE ... secret_ref = ?`。零前缀校验、零 `Present()` |
| 第四条签名路径 | `internal/app/event_subscriptions.go:574` | **不是写入点，是消费点** | `:574` 是 `req.Header.Set("X-ACP-Signature", ...)`，出站 HTTP 头。密钥来自 `:549 resolver.Resolve(ctx, sub.SecretRef)`，值从库里读（`:148`/`:179`/`:493`）。该表两条写入路径 `:100`（INSERT）与 `:224`+`:242`（UPDATE）**都**经过校验 |
| 非 API 写入路径 | `internal/app/config_fs.go:119-126` | **不是闸门** | `containsSecretRef` 全文是子串扫描，返回 `bool`，不返回 error、不拒绝任何值；只决定落盘 mode 是 0600 还是 0644 |
| 自动生成判断 | `internal/api/a2.go:371-377` | **确认不是校验** | 只判断「`secret` 与 `secret_ref` 都没给」才 `randomToken(32)`；给了 `secret_ref` 就原样透传。同行的读法正确 |

## 2. 落库语句全表（9 条，4 张表）

| # | 表 | 语句 | 承载列 | 校验 | 判定 |
|---|---|---|---|---|---|
| 1 | `agent` | `internal/app/agent_admin.go:95` INSERT | `auth_ref` | `checkSecretRefAt` `:79` | 已校验 |
| 2 | `agent` | `internal/app/agent_admin.go:86` UPDATE（同一 handler 的更新分支） | `auth_ref` | `checkSecretRefAt` `:79` | 已校验 |
| 3 | `agent` | `internal/app/agent_admin.go:196` UPDATE（UpdateAgent） | `auth_ref` | `checkSecretRefAt` `:165` | 已校验 |
| 4 | `event_subscription` | `internal/app/event_subscriptions.go:100` INSERT | `secret_ref` | `checkSecretRef` `:94` | 已校验 |
| 5 | `event_subscription` | `internal/app/event_subscriptions.go:242` UPDATE（`:224` 拼列） | `secret_ref` | `checkSecretRef` `:221` | 已校验 |
| 6 | `webhook_endpoint` | `internal/webhook-matcher/ingress.go:265` INSERT | `secret_ref` | `secretRefFrom` `:249`，只拒空 | **未校验** |
| 7 | `webhook_endpoint` | `internal/webhook-matcher/ingress.go:376` UPDATE | `secret_ref` | **无** | **未校验** |
| 8 | `sender` | `internal/sender-transport/service.go:149` INSERT | `spec`（JSON 内含 `secret_ref`） | **无** | **未校验** |
| 9 | `sender` | `internal/sender-transport/service.go:141` UPDATE | `spec`（同上） | **无** | **未校验** |

**两个分母都报，别混用：**

- 按**落库语句**：9 条，已校验 5 / 未校验 4（56%）。
- 按**调用方可达的写入入口**：7 个（agent 建、agent 改、订阅建、订阅改、webhook 建、
  webhook 改、sender 建改合一），已校验 4 / 未校验 3。
- 按 `checkSecretRefAt` 的**字面调用点**：3 个。这个数**是真实存在的**，但拿它当
  「已校验写入点」会漏 2 条，因为包装器 `checkSecretRef` 在中间。

## 3. `secretRefFrom` 到底做了什么（我上一版说错了）

```go
// ingress.go:1091
func secretRefFrom(body map[string]any) (string, error) {
	if ref := str(body["secret_ref"]); ref != "" {
		return ref, nil              // :1093  原样返回，无前缀、无 Present
	}
	if s := str(body["secret"]); s != "" {
		return "literal:" + s, nil   // :1095  只有这一个字段被包装
	}
	return "", webhookErr(...)       // 两个都没有才 422
}
```

我上一版写「静默包装成 `literal:<裸值>`」，是把 `:1095` 那个分支当成了 `secret_ref` 的分支。
真实情况相反：`secret_ref` 是**唯一完全不包装**的那个，`secret` 才包装。

## 4. 更新路径的不对称比创建路径更难辩解

同一个 handler（`UpdateEndpoint`，`:359-372`）里并排三句：

```go
nextSecret := e.SecretRef                              // :359
if v, ok := body["secret"]; ok && str(v) != "" {
	nextSecret = "literal:" + str(v)                     // :361  包装
}
if v := str(body["secret_ref"]); v != "" {
	nextSecret = v                                       // :364  不包装
}
```

**同一个 handler、同一个字段、相邻两行，一个加 `literal:` 一个不加。** 这不是设计取舍，
是没有人在中间拉一条线。而更宽的那条在 `secret_ref` 上。

第 6 条（创建）至少还经过一个叫 `secretRefFrom` 的函数，可以争论「它是个弱校验器」。
第 7 条连这个都不成立：它自己在 handler 里手写轮换逻辑，`secret_ref` 分支就是一句赋值。

## 5. 落地能力与爆炸半径

`ingress.secret()`（`:998-1006`）优先 `opt.Secrets`，否则退 `resolveSecretValue`；
两条路都通到 `internal/secret-resolver/resolver.go:61-62`：

```go
default:
	return ports.Secret{Ref: ref, Value: []byte(ref), Source: "inline"}, nil
```

所以第 7 条存进去的 `secret_ref: "PARTNER-KEY-2026"`，验签时就是
`[]byte("PARTNER-KEY-2026")` 当 HMAC 密钥。`verifyWith` → `verifyHMAC` 的七道防护全在下游，
而密钥是什么，由调用方说了算。

**一条容易漏的加重项：** `:366-371` 在值变化时会把旧值写进 `secret_prev_ref`，并保留到
`secret_prev_until`（宽限期，见 `ing.secretGrace`）。所以裸值落库后**同时存在两列**，
且轮换一次不会清掉，要等宽限期自然过期。

## 6. 门禁口径（据上表重算）

- 断言对象是**落库语句集合**，不是表、不是函数名、不是 handler 数。
- 断言形态：`{持久化 secret-ref 列的语句}` ⊆ `{调用闭类型构造器的语句}`。当前 9 vs 5，缺口 4 条：
  `ingress.go:265`、`ingress.go:376`、`service.go:149`、`service.go:141`。
- 两个方向各做一次真实破坏：新增一条未校验语句必须报 1 条且行号精确；从
  `agent_admin.go:79` 摘掉校验必须报 1 条。空集必须退出非零。
- **本轮我自己踩的三条口径坑，写成判据**：
  1. 按表名记账会漏——同一张表的创建与更新是两条语句（webhook 漏一条）。
  2. 按调用函数名记账会漏——两行包装器 `checkSecretRef` 在中间，3 个调用点背后是 5 条语句。
  3. 按 handler 记账会漏——一个 handler 可含多个分支语句（`agent_admin.go` 的建与改各一条）。
  唯一稳的分母是**持久化语句**：`INSERT INTO <t>` / `UPDATE <t> SET ... <col> = ?`。
