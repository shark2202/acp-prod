# secret_ref 写入路径地图 v3（acp_prod，2026-12-06 01:1x CST 实测）

> **本文取代 v2 与 `R-2026-12-06-secret-ref-closed-type-and-gate.md`。**
> v2 我报「9 条语句 / 4 张表 / 4 条未校验」。v3 是 **10 / 5 / 5**。漏的是
> `channel.credential_ref`（`channel-host/host.go:504-509`）。
> 二十分钟内我在同一件事上数错两次，根因写在第 7 节，那不是数字问题。

## 0. 结论

- **5 张表、10 条落库语句**承载密钥引用：`agent` / `event_subscription` /
  `webhook_endpoint` / `sender` / `channel`。
- **已校验 5 条，未校验 5 条。**
- 未校验的 5 条里，**4 条可达**（写入的裸值会被下游当密钥使用），
  **1 条静默**（`channel.credential_ref` 写入后全仓零读取）。
- `secretRefFrom` **不包装** `secret_ref`，原样返回，且 `webhook_endpoint`
  **有两个**写入路径，更新路径不经过它。

## 1. 十条语句全表

| # | 表 | 语句 | 承载列 | 校验点 | 判定 | 可达性 |
|---|---|---|---|---|---|---|
| 1 | `agent` | `internal/app/agent_admin.go:85-93` UPDATE | `auth_ref` | `:78` 守卫 → `checkSecretRefAt` `:79` | 已校验 | 不回显（`:133` 注释） |
| 2 | `agent` | `internal/app/agent_admin.go:94-102` INSERT | `auth_ref` | 同上 `:78`/`:79` | 已校验 | 同上 |
| 3 | `agent` | `internal/app/agent_admin.go:195-202` UPDATE | `auth_ref` | `:161` 守卫 → `:165` | 已校验 | 同上 |
| 4 | `event_subscription` | `internal/app/event_subscriptions.go:99-105` INSERT | `secret_ref` | `checkSecretRef` `:94` | 已校验 | 可达（`:549` → `:562` HMAC） |
| 5 | `event_subscription` | `internal/app/event_subscriptions.go:241-243` UPDATE | `secret_ref` | `checkSecretRef` `:221` | 已校验 | 同上 |
| 6 | `webhook_endpoint` | `internal/webhook-matcher/ingress.go:264-278` INSERT | `secret_ref`, `secret_prev_ref` | `secretRefFrom` `:249` 只拒空 | **未校验** | 可达（`:190` SELECT → `:991` `verifyWith`） |
| 7 | `webhook_endpoint` | `internal/webhook-matcher/ingress.go:373-383` UPDATE | `secret_ref`, `secret_prev_ref`, `secret_prev_until` | **无** | **未校验** | 同上 |
| 8 | `sender` | `internal/sender-transport/service.go:141-145` UPDATE | `spec`（JSON 内 `secret_ref`） | **无** | **未校验** | 可达（`:703` → `transport.go:173` Resolve） |
| 9 | `sender` | `internal/sender-transport/service.go:149-155` INSERT | `spec`（同上） | **无** | **未校验** | 同上 |
| 10 | `channel` | `internal/channel-host/host.go:504-509` INSERT | `credential_ref` | **无** | **未校验** | **静默：全仓零读取端** |

三个可报分母，用哪个必须说：

- **落库语句**：10 条，已校验 5 / 未校验 5。
- **调用方可达写入入口**：8 个（agent 建、agent 改 ×2、订阅建、订阅改、webhook 建、webhook 改、sender upsert、channel 建）。已校验 5 / 未校验 3 个入口 + channel 1 条静默。
- **`checkSecretRefAt` 字面调用点**：3 个。真实但**不能**当已校验写入点——`checkSecretRef` 是两行包装（`:108-113`），它背后连着 2 条语句。

## 2. 可达性必须单独一栏（这是我前两版都缺的）

「未校验」和「可利用」不是一回事。按「写入 → 消费」走完四条：

- **webhook_endpoint 两条**：`:190` SELECT 出 `secret_ref` → `:991 verifyWith` → `:998 secret` → `:1000 Resolve`。裸值成为 HMAC 密钥。**端到端可达。**
- **sender 两条**：`:703 msg.Meta["secret_ref"] = spec["secret_ref"]` → `transport.go:173` `Resolve` → 签名。**端到端可达。**
- **channel 一条**：`:508` 写入后，全仓（含 `.sql`）**没有任何 SELECT/Scan 读 `credential_ref`**。写进去就用不上，也没有任何代码路径它变不成密钥。**静默，不是漏洞，但是同一类缺陷的预置位**——读取端一上线它就立刻变成可达。

所以正确的分级是 **4 条可达未校验 + 1 条静默未校验**，不是一个「5」。

## 3. `channel` 这条为什么我两版都漏了

前两版我的抽取根是**代码侧**：`grep -rn 'secret_ref\|auth_ref'`。`credential_ref` 不在这个模式里，
所以第五张表在整个代码扫描中隐形。

正确做法是**从 DDL 反推**：先枚举「哪些列的名字表示密钥引用」，再问「每条被枚举的列由哪条语句写」。
这样得到的是列集合，不依赖我恰好记得哪个字段名。第 7 节写了这条判据的通用形态。

## 4. `secretRefFrom` 的真实行为（v1 说错了）

```go
// ingress.go:1091
func secretRefFrom(body map[string]any) (string, error) {
	if ref := str(body["secret_ref"]); ref != "" {
		return ref, nil              // :1093  原样返回
	}
	if s := str(body["secret"]); s != "" {
		return "literal:" + s, nil   // :1095  只有这个字段被包装
	}
	return "", &ports.Error{Code: "validation_failed", ...} // :1098
}
```

`secret_ref` 是**唯一完全不包装**的字段。v1 写「包装成 `literal:<裸值>`」是把 `:1095` 读成了 `:1093`。

## 5. 更新路径的不对称

`UpdateEndpoint`（`ingress.go:359-372`）同一 handler 相邻三句：

```go
nextSecret := e.SecretRef                              // :359
if v, ok := body["secret"]; ok && str(v) != "" {
	nextSecret = "literal:" + str(v)                     // :361  包装
}
if v := str(body["secret_ref"]); v != "" {
	nextSecret = v                                       // :364  不包装
}
```

`:366-371` 值变化时把旧值写进 `secret_prev_ref`，保留到 `secret_prev_until`。裸值落库后**同时占两列**，轮换一次不会清掉。

## 6. 门禁口径

- 断言：`{持久化密钥引用列的语句}` ⊆ `{调用闭类型构造器的语句}`。当前 10 vs 5，缺口 5 条，行号见第 1 节第 6/7/8/9/10 项。
- 抽取根必须是 **DDL 列清单**，不是代码里的字段名字面。先 `grep` 列定义，再反查写入语句。
- 可达性另做一列，别把「已写入」当「已生效」。
- 两个方向各做一次真实破坏：新增一条未校验语句必须报 1 条且行号精确；从 `agent_admin.go:79` 摘掉校验必须报 1 条。空集必须退出非零。

## 7. 我为什么两次少数（这条比上面所有数字重要）

**第一次**：按表名记账。`webhook_endpoint` 记成一个写入点，PATCH 整条消失，9 条表里「4 张表」也是这么来的。

**第二次**：修了表名口径，改用代码侧 `grep` 提列名，但模式里只有 `secret_ref` / `auth_ref`，`credential_ref` 不在其中，第五张表继续隐形。

两次是同一个失败模式：**我的抽取根来自我记得的字段名，而不是来自系统的定义处。**
只要抽取根是记忆，第三张、第五张表就会轮流缺席，而我每次都以为「这次穷举完了」。

唯一稳的做法：**从定义侧出发**（DDL 的列定义、schema 的 `$ref: SecretRef`），
再往使用侧反查。记忆只能用来做**阳性对照**（我预期的都找到了吗），
不能用来做**穷举边界**。
