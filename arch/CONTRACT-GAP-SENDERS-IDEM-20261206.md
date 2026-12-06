# 契约缺口补丁：senders 写操作 + 幂等并发承诺

**快照时刻**：2026-12-06 01:0x CST
**仓库**：`~/hive/acp_prod`，HEAD `63e9fb0`（补丁未提交，只在临时副本上验证）
**基线契约 sha256**：`f7ed763cce838b2229656943174f5d8145577c307e2eb04b1f7047c5aa824b83`
**补丁后 sha256**：`bdaf1f2eb8dd6fc10ed1221023ec431828f4dcf1b053d4227645dc1272b83586`
**门禁版本 sha256**：`2565dd8ed20c5ff893de4f5807fa78335b542a8f5cdb0b2653cf23e5d0d2c1d3`（两遍同一份，可比）

> **本文件所在目录 `arch/` 未被 git 跟踪（37 个文件、0 个被跟踪）。**
> 任何人 clone 本仓都拿不到这份文件。要落地必须由有提交权的人把它移到
> `architecture/` 并提交，否则它等于不存在。这不是提醒，是这份交付物的已知缺陷。

---

## 一、先说最坏的一条（按危害排，不按你问我什么排）

**契约里那条「幂等」是纸面的：它声明了 `Idempotency-Key` 参数，却从未声明并发时会发生什么，也从未定义服务端实际已经返回的 `Idempotency-Replayed` 响应头。**

后果不是"少写一句文档"，是**门禁在结构上不可能红**：

- 客户端按契约生成类型，`Idempotency-Replayed` 在 `schema.d.ts` 里出现 **0 次**，前端拿不到这个字段，断言它的用例在对虚构物下断言。
- 契约只写"同键不同体返 409"，没写"同时到达怎么办"。契约不要求单飞，就没人写并发用例。
- QA 实测 8 线程同键并发 **120/120 轮**出现多个 200（`mock_server.py` 的 `_IDEM_LOCK` 在 252 行取一次、287 行再取一次，检查与写入不在同一临界区）。**这条 TOCTOU 之所以能活到现在，是因为契约从没要求过它有对手。**

补丁把这两处封进契约。但要说清楚：**契约层写死承诺，不等于实现层已经做到。** 并发锁是后端的事（见第四节），本补丁只保证"假绿不再有借口"。

## 二、第二坏的一条

**`POST /v1/senders` 与 `POST /v1/webhooks` 根本不在契约里，而代码和文档都已经有了。**

三源对账（2026-12-06 01:0x）：

| 来源 | senders 操作数 | 说明 |
|---|---|---|
| 代码 `internal/api/*.go` 的 `HandleFunc` 注册 | **5** | POST/GET `/v1/senders`、GET/DELETE `/v1/senders/{id}`、POST `/v1/senders/{id}/messages` |
| 文档 `docs/04-api-contract.md` | **6** | 比代码多一条 PATCH 与 verify 描述（文档超前于代码，另案） |
| 契约 `contracts/openapi.yaml` | **1** | 只有 `/v1/senders/{sender_id}/messages` |

**代码有、契约无 4 条**，且 `Sender` schema 定义在第 2406 行、**被引用 0 次**，是个孤儿。

这不是美观问题。`secret_ref` 的写入策略在 acp_prod 里被实现了四份，两份严格、两份宽松（裸值直接落库，`secret-resolver` 的 `default` 分支 fail-open 当字面量密钥用）。**契约没有 `spec` 的具名 schema，就没有地方给 `secret_ref` 加 `pattern`，两处宽松路径的洞在契约层不可见。** 补丁把 `spec` 从 `additionalProperties: true` 换成 `SenderSpec`，`secret_ref` 与 `credential_ref` 才第一次有了类型。

## 三、补丁做了什么（3 处删除、192 行新增，全部在临时副本）

1. **`components.headers.Idempotency-Replayed`**（新建，此前该段不存在）
2. **`IdempotencyKey` 参数补五条可判定承诺**：并发至多一个副作用、同键同体返重放、同键不同体 409、缺键 422、24 小时回收
3. **4 个成功响应挂重放头**：`createSession 201` / `createTurn 202` / `sendSenderMessage 202` / `sendMessage 202`（只挂成功响应，403/422 不带）
4. **`components.schemas.SecretRef`**：`^(env|file|inline|literal):.+$`，显式拒绝裸值
5. **`SenderCreate` / `SenderSpec` / `SenderList`** 三个具名 schema
6. **`Sender.spec` 改为 `$ref: SenderSpec`**（孤儿解除，引用数 0 → 3）
7. **4 条 sender 操作** + `SenderId` 路径参数

## 四、补丁没做、也不该由契约做的（后端 / 安全侧）

| 项 | 归属 | 状态 |
|---|---|---|
| `_IDEM_LOCK` 跨读-检-写整个临界区 | 后端 | **未修**，120/120 复现 |
| `resource_id` 派生不含租户，跨租户撞车 + IDOR | 后端 | **未修** |
| `secretRefFrom` 原样透传 `secret_ref`（ingress.go:1091） | 后端 | **未修** |
| 抽 `ports.ValidateSecretRefShape` 纯函数、四路同调 | 架构+后端 | 设计见 `SECRET-REF-POLICY-SPLIT-20261206.md` |
| `resolver.go` default 改 fail-closed | 后端 | 需先盘存量裸值 |

**两个字段我一度写进补丁又删掉了**，记在这里免得下一个人重犯：`x-acp-scope-detail` 与 `x-acp-alias-paths` 在 base 里都是 **0 次**，全仓无消费方。写了不报错的扩展字段是装饰，不是修复。

## 五、验证证据（可复现）

**门禁**：整仓两份副本（`/tmp/gate_base`、`/tmp/gate_patch`），门禁脚本 sha 相同，`python3 contracts/check_closure.py` 输出 **逐字一致**：

```
34/37 passed   rc=1
红：C11 文档导航、C12 OKF 收敛、C21 验收矩阵过期
```

**这三条红是既有缺陷，不是我这次引入的，也不是契约问题** —— 且 7 个文档文件里有 6 个是我自己放进 `docs/` 的。补丁前后门禁输出 `diff` 为空，说明补丁既没弄坏门禁，也没动那三条红。

**路径对账**（归一化 `{id}` 与 `{sender_id}` 后）：

```
契约 5 条 / 代码 5 条
代码有契约无：无
契约有代码无：无
```

**SecretRef pattern 负向对照**（9 例，全过）：

```
接受  env:WEBHOOK_SIGNING_KEY   file:/etc/shadow   literal:abc   inline:xyz
拒绝  bare-secret-value   ''   :/nope   ENV:UPPER   env:
```

**引用链**：`Sender 0→3`、`SenderList 1`、`SenderCreate 1`、`SenderSpec 2`、`SecretRef 3`。

## 六、放行结论

**契约侧：有条件通过。** 条件是第四节五项后端缺陷全部落地，且本补丁由有提交权的人移出 `arch/` 提交。

**我不签"幂等已修"。** 能签的只有一句：**顺序路径已修；并发路径未修，契约现在把它写成了硬承诺，实现跟上之前这条是红的。**

---

## 七、附带裁定：三套契约的分页信号（应前端询问）

2026-12-06 01:0x 实测，`grep` 带引号精确计数：

| 契约 | 文件 sha256 前 12 | 末页判据 | 冗余/漂移信号 |
|---|---|---|---|
| acp_prod | `f7ed763cce83` | `next_cursor` | **`has_more` 9 处** |
| go_hive | `33a89bce…`（1.4 MB） | `offset` + `limit` | `has_more_older` 3 处 |
| api-contract | `697135e8df17` | `next_cursor`（`Page` 单一 schema） | **无** |

**结论：三套没有共享的分页词汇，前端必须按契约分别读，不能抽象成一套。**

- **acp_prod 自身就不自洽**：10 个 List schema 里 9 个同时导出 `next_cursor` 和 `has_more`，只有 `AuditList` 是干净的单信号。这说明「双信号」不是设计，是复制粘贴扩散出来的。
- **`has_more` 必须删**。理由是可判定性：布尔末页标志与游标可以互相矛盾（游标非空而布尔假，或反之），两个真源必然漂移。客户端只要读 `next_cursor === null` 就够。**这是 acp_prod 的契约债，不是 go_hive 的。**
- **go_hive 根本没游标**：`next_cursor` 0 处，是 `offset`/`limit` 加布尔 `has_more_older`。前端若按 acp_prod 的写法去读 go_hive 列表，会拿到 `undefined`，而 `undefined === null` 为假 —— **每页都判成"还有下一页"，翻页按钮永远不消失，且不报错。** 这就是我此前转述「has_more 三次」的错误来源：未加引号的 `grep has_more` 把 `has_more_older` 一起数了。**撤回该数字，前端数到的 0 是对的。**
- **api-contract 是三者里唯一单信号的**，`Page` 结构只有 `next_cursor`。要给三套定统一口径，从它抄而不是从 acp_prod 抄。
