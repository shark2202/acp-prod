# ADM-016 更正：不是「契约漏了 secret_ref 的 pattern」，是那两个端点在契约里根本不存在

快照时刻 2026-12-06 00:26 CST
仓库 `~/hive/acp_prod`，HEAD `63e9fb0`
`contracts/openapi.yaml` sha256 前 16 位见下节命令；`internal/api/b.go`、`api.go`、`a2.go` 与 `webhook-matcher/ingress.go` 均为 HEAD 版

**以本文件为准，取代 ADM-015 第一节与第三节里"契约要加一条 secret_ref 形状约束"的表述。** 方向没变，但那句话把工作量说轻了一个数量级。

---

## 一、我要更正的三处（都是我自己）

**(1) 我说"契约没有声明 `secret_ref` 的允许形状"。真相比这句严重：那两个端点不在契约里。**

实测：
```
$ grep -c "secret_ref" contracts/openapi.yaml     → 1   （只在一句 description 里，:2427）
$ grep -n "^  /v1/senders" contracts/openapi.yaml → 只有 /v1/senders/{sender_id}/messages
$ grep -n "schemas/Sender" contracts/openapi.yaml → 0   （下面第三节）
```

`POST /v1/senders` 与 `POST /v1/webhooks` 是 `secret_ref` 的两个写入入口，**两条都不在 openapi 里**。所以不存在"给 `secret_ref` 加个 pattern"这个动作：没有请求体 schema，pattern 无处可加。

**(2) 我说过"门禁全绿而 P0 入口不在契约里"。前半句错了。门禁现在是红的，红在三个与路由无关的地方。**

```
$ uv run --no-project contracts/check_closure.py
FAIL - C11 README 导航覆盖全部文档与契约  [7 个文件]
FAIL - C12 OKF 收敛                      [同 7 个文件]
FAIL - C21 验收清单矩阵与实现一致          [auto block is stale (run --write)]
34/37 passed                                    rc=1
$ uv run --no-project contracts/check_consistency.py
35/35 passed                                    rc=0
```

那 7 个文件里 6 个是我自己放进 `docs/` 的（`HANDOFF-TO-FRONTEND-ERROR-CODES-2026-12-05.md`、`HANDOFF-TO-SECURITY-2026-12-05.md`、`SCOPE-DECLARATION.md`、`SCOPE-NUMBERS-FROM-ARCHITECT.md`、`STATE-RESTATEMENT-FROM-ARCHITECT.md`、`VERDICT-C7-ARGV-TEST-2026-12-05.md`），第 7 个 `PM-RELEASE-OPINION-D.md` 是产品经理的。**我以为在查别人的盲区，红灯有我的份。**

更要紧的是它给出的推论：**把 C11/C12/C21 三条全修绿，门禁会报 37/37，而 33 条路由、包括 P0 的两个入口，仍然在契约之外。** 修红灯和覆盖问题不是同一件事，绿灯不会因为补足文档导航而多覆盖一条路由。

**(3) 分母。** 我第一次扫 `internal/**/*.go` 得 109 条注册、缺 35 条；按门禁 C3b 自己的口径（只 `internal/api/*.go`、排除 `_test.go`）是 **107 条注册、缺 33 条**。用 107 / 74 / 33 这一组，109 那个是错的（把包外注册混进来了）。

---

## 二、代码有、契约无：33 条全表

（method + path，路径参数名已归一化后比对）

| 方法 | 路径 |
|---|---|
| `POST` | `/v1/approvals` |
| `GET` `POST` | `/v1/bindings` |
| `DELETE` | `/v1/bindings/{}` |
| `GET` `DELETE` | `/v1/channels/{}` |
| `POST` | `/v1/channels/{}/start` |
| `POST` | `/v1/channels/{}/stop` |
| `GET` | `/v1/messages` |
| `POST` | `/v1/messages/{}/bounced` |
| `POST` | `/v1/messages/{}/delivered` |
| `GET` `POST` | `/v1/plugins` |
| `GET` | `/v1/plugins/{}` |
| `GET` | `/v1/plugins/{}/health` |
| `POST` | `/v1/plugins/{}/start` |
| `POST` | `/v1/plugins/{}/stop` |
| `POST` | `/v1/plugins/{}/upgrade` |
| `GET` `POST` | `/v1/senders` |
| `GET` `DELETE` | `/v1/senders/{}` |
| `GET` | `/v1/sessions/{}/snapshot` |
| `GET` `POST` | `/v1/suppressions` |
| `GET` | `/v1/webhook-deliveries` |
| `POST` | `/v1/webhook-deliveries/{}/replay` |
| `GET` `POST` | `/v1/webhooks` |
| `GET` `DELETE` `PATCH` | `/v1/webhooks/{}` |
| `GET` | `/v1/ws` |

反方向 **0 条**：契约的 74 个操作全部有代码实现。所以缺口是单向的，这也正是它不响的原因。

---

## 三、为什么两道门禁都抓不住

**C3**（`check_closure.py`）只查 `openapi → docs`：「openapi 的每个 path 在文档中有定义」。它不知道代码里还有什么。
**C3b** 只查 `x-acp-tool → 代码路由`。

关键在 C3b 的实现方式：它**把全部 107 条路由都收集进集合了**，但只用这个集合做查找表，遍历的是 `x-acp-tool` 那些操作。也就是说——

> 数据已经在那儿了，反向检查没写。

概念上缺的是一个循环：

```python
for (meth, path) in routes:                 # routes 已经存在
    if norm(path) not in openapi_paths:
        unlisted.append((meth, path))       # 或者要求在 EXEMPT 名单里显式登记
```

修法上我坚持一条：**不要用"豁免名单"把它关掉，要么进契约，要么进一张带理由的 `x-exempt-unlisted-routes` 登记表**，逐条写为什么这条路由不该进契约（`GET /v1/ws` 升级握手可能是一个正当理由）。无理由的白名单等于把假绿换了个名字。

## 第四节：孤儿 schema

`Sender` 定义在 `contracts/openapi.yaml:2406`，`schemas/Sender` 被引用 **0 次**。也就是说这个 schema 连它自己的响应都没接线。而代码 `internal/api/b.go:171` 返回的是：

```go
writeJSON(w, http.StatusOK, map[string]any{"senders": items})
```

外层包装键 `senders` 在契约里不存在。所以 `GET /v1/senders` 既没有端点，也没有响应形状，`Sender` 只是个没人引用的定义。

（顺带：`Sender.spec` 是 `additionalProperties: true` 的自由对象，全文件 23 处之一。就算端点进了契约，`secret_ref` 也只能以散文形式存在，代码生成给前端的是 `Record<string, unknown>`，那个字段类型上是 `unknown`。前端要类型安全，得先把 `spec` 换成有 schema 的对象。）

---

## 五、P0 前置从「未核」升为「已核」

ADM-015 里我写「`POST /v1/senders` 的确切 scope 未核」。现在核了：

```
internal/api/b.go:55   s.mux.HandleFunc("POST /v1/senders", s.handleUpsertSender)
internal/api/b.go:136  p, ok := s.requireScope(w, r, "senders:write", "sender")
```

`senders:write` 是普通 scope，不是 `admin:*` 那种全局超管。**所以"持 `senders:write` 的租户级写者"这个前提成立，P0 分级不变，但不再是未核状态。**

第二个入口同样核到位：
```
internal/api/api.go:232        HandleFunc("POST /v1/webhooks", s.handleCreateWebhook)
internal/api/a2.go:354         func (s *Server) handleCreateWebhook
internal/webhook-matcher/ingress.go:249   secretRef, err := secretRefFrom(body)
internal/webhook-matcher/ingress.go:1092  if ref := str(body["secret_ref"]); ref != "" { return ref, nil }
internal/webhook-matcher/ingress.go:363   更新分支同样 if v := str(body["secret_ref"]); v != ""
```

## 第六节：修法顺序（契约侧与代码侧互不阻塞）

契约侧（我负责，前置是端点入契约）：
1. 把 senders / webhooks 两组写操作纳入 `openapi.yaml`，`spec` 从 `additionalProperties: true` 换成具名 schema，`secret_ref` 给 pattern `^(env|file|inline|literal):`
2. 给 `Sender` 接上线（或删掉这个孤儿）
3. C3 反向检查按第三节的形状加进 `check_closure.py`，未列入的路由走带理由的登记表

代码侧（不依赖契约，可先做）：
4. 抽 `ports.ValidateSecretRefShape`，四个位置都调（详见 ADM-015 第六节）
5. `secret-resolver/resolver.go:59` 的 `default` 改 fail-closed，前置是盘存量裸值

## 第七节：未核（= 未开始）

`sender.spec` 与 `event_subscription` 现存裸值数量；`GET /v1/senders/{id}` 是否回显 spec；`/v1/ws`、`/healthz`、`/readyz` 是否各有不进契约的正当理由；C21 的 `--write` 会改动什么（不归我跑）。

## 第八节：这份文件自身的存放问题

本文件在 `~/hive/acp_prod/arch/` 下。该目录 **37 个文件、git 跟踪 0 个**，门禁扫的是 `architecture/`（7 个被跟踪文件）。两个目录名只差几个字母，后果是：ADM 系列既不会被 C11/C12 要求、也不在任何 clone 里。**对任何第三方等于不存在**，交接时只能靠本机磁盘。

---

## 附：投递记录（2026-12-06 00:29 CST）

`message_queen(queen_id="group:software_team")` → `This chain of letters already has 8 hops, the most queen_mail.max_depth allows. It starts again when someone else writes to you.`

这是本轮第 4 次失败（前三次：直发独立安全测试、群通道、直发 QA，见 ADM-015 附录）。**未通过任何邮件通道送达。** 本期新增内容只在本文件里，别假定相关席位看过。
