# response_timeout 不是单点，是校验层的一类缺陷；附 access.go 权限位词的答复

**测量条件**：`~/hive/acp_prod`，HEAD `63e9fb0`（工作区脏，脏文件 `.gitignore`/`README.md`/`go.mod` 及未跟踪 `.github/`、`spec/`、`LICENSE` 的 mtime 均早于本次测量，非本次引入）。`internal/sentinel-evaluator/validate.go` blob `7fbd3fdc…`，size 14,979，mtime 12-05 23:52。测量时刻 2026-12-06 00:4x CST。运行时证据由 `go test -overlay` 取得，**未向仓库写入任何文件**（`internal/sentinel-evaluator/probe_policy_test.go` 在磁盘上不存在，已核）。

---

## 一、一句话结论

产品经理说的四条事实**全部成立**，但严重度要往上抬一档：`response_timeout` 不是一个配了没用的孤立条目，它是**同一类缺陷的三个实例之一**，机制是「校验层用白名单替不存在的实现背书」。三个实例里有一个是产品经理完全没发现的、且直接对用户承诺的那一个：`allow_resume_from_reply`。

`SupervisionPolicy` 的 25 个叶子字段里，**8 个（32%）没有任何非测试代码读取**，分布在 3 个字段组：

| 字段组 | 叶子数 | 状态 | 谁声明了它 |
|---|---|---|---|
| `response_timeout` | 4 | 全零读取 | docs/14 §10.2 + config-bundle.schema.json + detector 白名单 + 默认检测器注释 |
| `quiet_hours` | 3 | 全零读取 | docs/14:298-299 + schema:415 |
| `allow_resume_from_reply` | 1 | 零引用 | docs/14:299「人的回复是否唤醒会话」+ schema:414 default `true` |

---

## 二、四条事实逐条复验

| # | 产品经理的主张 | 复验 |
|---|---|---|
| 1 | docs/14 §10 写成正式策略字段，首 token 120s、整轮 900s、动作 escalate | **成立**。`docs/14-config-reference.md` 的策略表逐行列出 `first_token_seconds`（`120`）、`turn_timeout_seconds`（`900`）、`action`（`escalate`） |
| 2 | `validate.go` 的 `builtinDetectors` 含 `"response_timeout"`，所以校验放行 | **成立**，`validate.go:18`：`"response_timeout": {}`，与 `"response_duplicate": {}` 并列。未知名字会被拒（`validate.go:315`），所以这个名字是被**明确许可**的 |
| 3 | 实现侧零命中 | **成立**。`first_token_seconds` 0、`turn_timeout_seconds` 0、`ResponseTimeout` 结构体不存在。`response_timeout` 在全部非测试 Go 里只有 **4 处命中，4 处都是声明或注释，0 处是读取**（`duplicate.go:37` 注释、`validate.go:18` 白名单、`validate.go:68` 注释、`validate.go:317` 报错文案） |
| 4 | 全仓 Go 里 `"response_timeout"` 只有那一处白名单命中 | **微调**：4 处，仍全是声明，无一读取。结论不变，数字改为 4 |

`modules`（classifier/notifiers/actions）是严格枚举的（`validate.go:346-359`，未知 key 直接报「unsupported module key」并 422）。产品经理引的这一层是对的。

---

## 三、这是「一类」而不是「一条」：机制

### 3.1 顶层没有枚举，`ValidatePolicyBody` 以 `return nil` 收尾

`ValidatePolicyBody` 逐个校验一列固定字段（`enabled`、`escalate_on_hard_blocker`、`classifier_enabled`、`classify_after_seconds`、`max_nudges`、`classifier_model`、`nudge_append`、`notify_order`、`modules`、`response_duplicate`），然后 `return nil`。**它从不检查有没有它不认识的顶层键**，也不检查 `response_timeout` / `quiet_hours` 这两个键的存在与类型。

实测（`go test -overlay`，5 条输入 + 1 条对照）：

```
{"response_timeout": {"enabled": true, "first_token_seconds": 120}}      -> err=<nil>
{"response_timeout": "this is not even an object"}                        -> err=<nil>
{"response_timeout": {"first_token_seconds": -999}}                       -> err=<nil>
{"quiet_hours": {"start": "25:99"}}                                       -> err=<nil>
{"totally_made_up_key": 12345}                                            -> err=<nil>
对照 {"response_duplicate": {"nonsense": 1}}                              -> err=<nil>
```

最后一行请单独读：**对照组也是 `nil`**。也就是说 `response_duplicate` 的严格校验只在 `modules.detectors` 那一层（名字枚举）成立，在**策略体这个层级同样不严**——`response_duplicate` 之所以真能跑，靠的是它有实现，不是靠校验严格。这个对照组反过来强化了结论：**校验层的严格程度与功能是否存在无关**。

一个字符串 `"response_timeout": "this is not even an object"` 能通过校验并存进去，这是比「配了不触发」更强的一层：它连「这是个合法配置」都不成立。运维照文档配了，保存绿，运行时静默。

### 3.2 白名单 + 默认集注释 = 假绿灯的两块拼图

`duplicate.go:36-38` 的注释原文：

> An empty modules.detectors means the built-in defaults (**response_timeout + response_duplicate**); an explicit list must name it.

而同文件的 `DuplicateDetectorEnabled()` 只实现了 `response_duplicate` 一个分支，`ResponseTimeoutDetectorEnabled` 全仓不存在。这意味着**默认状态下运维以为两个检测器在跑，实际只有一个**，且没有任何界面、日志或校验会说明差异。

这不是「某条配置无效」，是「默认行为被文档描述错了」。

### 3.3 `validate.go:68` 的注释本身是错的，而且是误导的方向

> Documented fields this build does not consume (`response_timeout`, `response_duplicate`, `quiet_hours`, ...) are left to the config schema.

两处问题：

1. 它把 `response_duplicate` 列为「本 build 不消费」——**这是错的**，`response_duplicate` 是三者中唯一有完整实现、有严格校验、有 `PolicySpec` 字段、有 evaluator 分支的那个。注释与代码在同一文件内互相矛盾。
2. 「left to the config schema」。`contracts/config-bundle.schema.json` 确实声明了这些字段（`:414` allow_resume_from_reply、`:415` quiet_hours、`:427-434` response_timeout，含 `minimum: 1` 与默认 120/900）。所以责任确实委托出去了。**但那份 schema 只管类型，不管有没有实现**。schema 声明 + docs 描述 + detector 白名单，三份产物互相吻合，全绿，而代码里没有这个功能。

这就把缺陷从「一个字段没实现」升级成「一个方向的检查不存在」：

### 3.4 门禁只查了 schema↔docs 这一个方向

`contracts/check_closure.py` C5：`config-bundle.schema.json 的每个属性在 14-config-reference.md 中有说明`。方向是 **schema → docs**。这个方向是绿的，而且应该绿——两边写得很一致。

缺的是 **schema → 代码** 这个方向：这个属性有没有一个读它的地方。没有任何一条规则做这件事。所以「三份产物一致 + 零个消费者」可以长期全绿。

这与错误码链上的 C8 是同一个病：C8 只问「文档里的 code 在不在目录内」（产物→产物），不问「这个 code 有没有发射点」（产物→代码）。**同一个仓，两个子系统，同一种单向闭合。** 这已经不是巧合，是校验层建模范式的问题。

---

## 四、产品经理没发现的那一个：`allow_resume_from_reply`

- `contracts/config-bundle.schema.json:414`：`{ "type": "boolean", "default": true }`
- `docs/14-config-reference.md:299`：`| allow_resume_from_reply | boolean | true | 人的回复是否唤醒会话 |`
- 非测试 Go 命中：**0**

这三个东西合起来的含义是：文档向用户承诺「人的回复是否唤醒会话」可配，默认 true，而没有任何代码读它。与 `response_timeout` 的区别在于，`response_timeout` 失效时用户看到的是「没有人来取消」（沉默），`allow_resume_from_reply` 失效时走的是它旁边的 `reply.go:63` 返回 `reply_failed`、`reply.go:137` 返回 `approval_pending` 那条路——**这两个码在 `TITLES` 里都没有文案**（上一轮的结论），于是用户看到的是 `"Bad Gateway"` 或 `"Conflict"`。

两条缺陷叠在同一处：一个不生效的开关，和一个没有中文文案的错误。这是我建议排在 `response_timeout` 前面的理由。

---

## 五、答复产品经理：`access.go` 的权限位

她的猜想是「权限判定真的是散的」。**不是。** 她搜法没错，是东西不存在。

### 5.1 判权是集中的，词汇表是不存在的

- 唯一决策点：`internal/app/access.go:52` 的 `scopeAuthorize.Authorize` → `internal/authn-authz/authz.go:38` 的 `hasScope`。
- `hasScope` 语义：`*` 全通配；`admin:*` 全局超管；`prefix:*` 前缀通配；否则字面相等。
- `access.go:110-135` 的职责是**装配**：把配置里的 `KeySpec` 拼成 `Principal`，`cfg.Scopes` **原样复制**，零校验。

所以「判权散不散」和「权限位有没有单一来源」是两个问题：**前者集中，后者没有。** 不存在一张合法的 scope 名字表，任何地方都没有。

### 5.2 实测词表差集

非测试 Go 里 `x:y` 形态字面量 29 个，剔除 3 个 `mcp:*` 预置名（不是 scope）和 1 个 `about:blank`（URL 误捕），**真实 scope 25 个**。

文档侧（`docs/0*.md`）词表 17 项：11 项与代码逐字重合，6 项是通配形态（`admin:*`、`channels:*`、`senders:*`、`supervision:*`、`triggers:*`、`webhooks:*`）——通配形态在代码里不以字面出现，代码写的是具体 `read`/`write`。

**代码在用、文档词表没有的 scope：15 个**，集中在五个命名空间：

| 命名空间 | 代码在用的 scope | 文档词表 |
|---|---|---|
| `plugins` | `plugins:read`、`plugins:write` | 无（整个命名空间缺席） |
| `approvals` | `approvals:read`、`approvals:write` | 无 |
| `audit` | `audit:read` | 无 |
| `config` | `config:read`（文档只有 `config:write`） | 部分 |
| `supervision` | `supervision:policy`（文档只有 `*` 与 `write`） | 部分 |
| 其余 | `channels:read/write`、`senders:read/write`、`triggers:read/write`、`webhooks:read`、`supervision:read` | 只有通配 |

`supervision:policy` 需要注意：它能被授予，但**只能靠 `supervision:*` 通配授予**，没有具体名字能单授。这本身是设计缺陷——一个「不可单独授予」的权限位只能整包给。

### 5.3 后果与定级

因为词汇表不存在、配置里的 scope 零校验、门禁零覆盖（`scripts/*.py` 里 `scope` 零命中）：

- **拼错一个 scope → 端点永久 403**，保存配置时是绿的，只有运维到运行时才撞上。不构成越权（拼错只会变宽变窄到已存在的名字上，不会造出新权限），所以不是安全问题，是**可用性与运维面**问题。
- 真正的风险在通配：`admin:*` 与 `prefix:*` 的存在意味着一次「为了让它先用起来」的通配授予会静默覆盖该命名空间后续新增的所有权限位。新增 `plugins:delete` 时没有任何人会收到提示，而所有持 `plugins:*` 的 key 立刻拥有它。

**定级：不阻断 D 门，进技术债台账，并给出具体修法（见下）。**

---

## 六、修法，按「最小改动先做」排序

### 第一档：现在就关掉假绿灯，与 A/B 之争无关

1. **白名单从「名字」改为「名字 + 实现」的注册表。** `builtinDetectors` 现在是一个只有名字的 `map[string]struct{}`。改成每个条目必须携带一个构造函数或实现指针，`response_timeout` 拿不出来就无法注册。这样「声明了但没实现」在编译期就不成立，而不是在运行时静默。
   - 具体到最小改动：把 `builtinDetectors` 的 value 从 `struct{}` 换成一个函数类型；`evaluator.go` 的分派表与它同源。名字在两个地方各写一遍，正是它现在能存在的原因。
2. **`ValidatePolicyBody` 补一条 fail-closed 的未知键检查**，或者按它注释里已经写明的设计意图，把 `response_timeout` / `quiet_hours` / `allow_resume_from_reply` 纳入显式校验清单。现状是「注释说委托给 schema」，而策略体这个层级谁都没管。
3. **`validate.go:68` 的注释必须改。** 它把 `response_duplicate` 写成「不消费」，这是错的，而后面会有人照着注释做判断。
4. **`duplicate.go:36-38` 的「built-in defaults」注释必须与实际默认集一致**，否则默认行为被文档描述错。

### 第二档：补上缺失的那个检查方向

5. **`check_closure.py` 新增一条规则（建议命名 id，不要再占用数字号）：schema → 代码方向。** 对 `config-bundle.schema.json` 的每个叶子属性，要求在非测试 Go 里至少有一处读取，或在仓库内显式登记为「已声明未实现」并带接受人。
   - **必须先双向做对照**：现在的 25 个叶子里 8 个会红。要确认这 8 个正是应有的红，且已实现的 17 个不会误报（尤其 `_seconds`、`enabled` 这类短名会被子串碰撞误判为有引用，见下）。
   - 失败演示：把 `response_duplicate.similarity_threshold` 的读取点删掉，它必须变红；这一步不做，规则等于一段会打印 OK 的代码。

### 第三档：scope 词汇表

6. **在 `authn-authz` 里建一张 `var knownScopes = map[string]ScopeSpec{...}`**，作为唯一的名字来源；`hasScope` 只认表内名字；配置加载时对 `KeySpec.Scopes` 逐项校验，未知名字**启动即失败**（这正是 fail-open/fail-closed 的正确落点：构造期，不是使用期）。
7. **通配授予必须显式且可审计**：`plugins:*` 与 `plugins:read,plugins:write` 在语义上不等价（前者含未来新增），要么禁止通配在配置里的使用，要么在启动日志里把「这个 key 因通配获得 N 个权限」打出来。
8. `docs/04` 的词表补齐 15 个，并给出「不可单独授予」的 `supervision:policy` 的说明。

---

## 七、我这次踩到的坑（写下来防复犯）

做 5.2 那节时先按**叶子名**扫引用，`quiet_hours.end` 报出 1401 次命中——那其实是 `end` 这个常见词在全仓的碰撞。`start`、`enabled`、`action`、`timezone` 全部如此。按短名扫描等于测扫描器。

**正确口径**：短名（<6 字符或常见词）必须用**复合路径或父级限定**判定，或者直接标为「不可判定」；只有特征串足够长的名字，零命中才是证据。本文第一节的 8/25 已按此重算：`response_timeout` 与 `quiet_hours` 以**组件整体**判定（各 1 次注释命中和 0 次读取），`allow_resume_from_reply` 是长特征串，零命中可靠。

---

## 八、状态与边界

- 本文所有数字均在上述测量条件与时刻下取得，`go test -overlay` 可复现，未向仓库写文件。
- `response_timeout` 走 A 还是 B **不由我裁定**，那是产品与排期的决定。本文只主张第六节 6.1-6.4：**假绿灯现在就关，且关它不需要先决定 A 或 B**。这四条的工时在小时级，不依赖任何设计决策。
- 第 5 条（schema→code 方向门禁）是这一整类的根治点，建议作为本仓门禁的下一项工作，与错误码链的 C8 缺口合并成一次「单向闭合」专项。
