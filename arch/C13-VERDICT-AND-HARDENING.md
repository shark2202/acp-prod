# C13 加固与文案覆盖判定（架构侧）

快照：2026-12-06 00:2x CST ｜ HEAD `63e9fb0` ｜ 对 `acp_prod` 全程只读，未修改任何被跟踪文件。
交付物：`arch/check_c13.py`（188 行，可直接 drop-in 到 `scripts/check_c13.py`）。
判据来源：产品经理 2026-12-06 00:12 信；所有数字本文件重算，未引用她的计数。

---

## 0. 先说最坏的一条

**实现能发出 98 个错误码，其中 74 个在前端没有任何文案。**

C13 的分母是 `contracts/error-catalog.md` 的 85 个码。实现里还有 54 个码根本没进目录，
所以 C13 结构上看不见它们。产品经理的「65 不合格」在目录分母上完全正确，
但真实暴露面是 74/98 = 76%。

| 口径 | 分母 | 不合格 |
| --- | --- | --- |
| 目录（C13 现在的分母） | 85 | 56 缺 + 9 有但无动作词 = 65 |
| 实现（真实可发出） | 98 | 74 无文案 |

差的那 54 个不是新问题，是同一个问题的另一半：C13 校验的是「目录 → 文案」，
而用户看到的失败来自「实现 → 文案」，中间那张目录表本身就是不完整的。

---

## 1. 产品经理四条主张，逐条判定

### (a) `quota_exceeded` 重复，86 行 / 85 唯一 → **成立**

C13 自己的正则 `^\| \`code\` \| (\d{3}) \|` 命中 86 行，唯一码 85。
`quota_exceeded` 在 `error-catalog.md:43`（workspace 配额）与 `:111`（sender 配额）各一条，
都是 429，两个语义共用一个码。所有拿 86 当分母的结论都要重算，这条她说对了。
附带：`scripts/check_c13.py` 的 docstring 第一行仍写「目录 86 个 code」，同源陈旧。

### (b) 17 可重试 / 10 有文案 / 只有 1 条含动作词 → **成立，逐条数一致**

可重试 17，其中有文案 10，10 条里含动作词（重试/稍后/刷新/重新）的只有 `session_busy` 一条。
**9 条无动作词，精确清单**：

| code | 现有文案 |
| --- | --- |
| `agent_crashed` | Agent 进程异常退出 |
| `agent_handshake_failed` | Agent 握手失败 |
| `agent_unavailable` | Agent 不可用 |
| `deadline_exceeded` | 请求超时 |
| `escalation_reply_failed` | 回复未能唤醒会话 |
| `internal_error` | 服务内部错误 |
| `queue_full` | 会话队列已满 |
| `rate_limited` | 请求过于频繁 |
| `service_unavailable` | 服务暂不可用 |

「65 不合格 = 56 缺 + 9 无动作词」算术闭合，无重复计数，采纳。

### (c) 29 条已有文案：保留 6 / 改写 20 / 删掉重写 3 → **未逐条复核**

措辞好坏是产品判定，不是架构判定，我不越线。但「删掉重写 3」里**有两条的对象不存在**，见 §3。

### (d) 四条「把运维日志翻译成中文」→ **两条成立，两条打空靶**

| code | 目录 | 生产者 | 判定 |
| --- | --- | --- | --- |
| `agent_crashed` | 502 / 可重试 | `supervisor.go:1520` | **成立**，用户真会看到「Agent 进程异常退出」 |
| `agent_handshake_failed` | 502 / 可重试 | `agent-adapter/adapter.go:317,322` | **成立**，真会看到「握手失败」 |
| `escalation_not_found` | 404 / 否 | **零生产者** | **打空靶**，改的是一串永远不渲染的字 |
| `escalation_reply_failed` | 409 / 可重试 | **零生产者** | **打空靶**，同上 |

全仓 41 个目录码没有任何生产者。对着这 41 条做措辞裁定是安全的，但别把它算进这一轮的收益：
它不改变任何一个用户看到的画面。

### (e) 加第四条判据并证红 → **已实现，已证红**

### (f) 她的表 85 唯一码零缺口 → **成立**

56 行表格行，覆盖全部 56 个缺口，零遗漏；且表里没有任何目录不存在的幻觉码。
`{retry_after}` 模板约定是这批文案唯一需要运行期变量的地方（`rate_limited`），
TITLES 保留无变量兜底的做法是对的。

---

## 2. 我找到的第三处漏洞：可重试列不是二值的

```
| `email_delivery_failed`  | 502 | 视错误 | email provider 拒绝/网络错误 |
| `webhook_delivery_failed` | 502 | 视错误 | 目标超时/5xx/429（重试耗尽） |
```

C13b 的判据是 `if cat[c][1] == "是"`。这两条的值是「视错误」，**不等于是，于是被整类跳过**。
而两条都没有文案。结果是：**一个可能可重试、且确实没有文案的码，两条判据都不报它。**

- `webhook_delivery_failed`：1 个生产者，用户会看到 502 且无中文标题
- `email_delivery_failed`：零生产者，属于那 41 条

这不是措辞问题，是判据的形状问题：用一个二值比较去读一个三值字段，第三值静默落进「不检查」。
修法不是把「视错误」改成「是」，那会丢信息；是把判据改成「非否即为可重试候选」，
并对「视错误」单独要求文案说明在什么条件下可重试。

---

## 3. 翻转的那一对：最该先修的不是文案

| 目录里有的 | 实现里有的 | 用户实际看到 |
| --- | --- | --- |
| `approval_not_pending`「审批已处理」 **零生产者，有文案** | `approval_pending`「open permission escalation must be decided first」**有生产者，零文案** | 「Conflict」 |
| `escalation_not_found`「升级不存在」 **零生产者，有文案** | `reply_failed`「could not wake session」**有生产者，目录无此行，零文案** | 「Bad Gateway」 |

`internal/sentinel-evaluator/reply.go:137` 返回 `approval_pending`；
`reply.go:63` 返回 `reply_failed`。两个码在 `webui/src/lib/errors.ts` 的 TITLES 里都没有。

兜底链是 `TITLES[code] || problem.title || "请求失败"`。
`writeProblem` 对 `problem.title` 取 `http.StatusText(status)`，恒为英文且恒非空，
所以：

1. 用户看到的是 **"Conflict" / "Bad Gateway" / "Not Found"** 这类英文 HTTP 原因短语；
2. `errors.ts:49` 最后那个中文兜底 `"请求失败"` **永远不会执行**，是死代码。
   注意边界：`api.ts:99` 的同一个兜底**是可达的**（网关卡、非 JSON 响应、HTTP/2 无 statusText），
   那一处不能删。两处的差别见 §8。

被未决审批卡住的用户，看到的是 "Conflict"。这比「服务暂不可用」更糟，
因为他连「等一下再来」都读不到。

**结论：先补 `approval_pending` 和 `reply_failed` 两条文案、并给 `reply_failed` 补目录行，
再去做那 9 条措辞优化。** 顺序反了就是在装修没人住的房间。

---

## 4. fail-open：删掉文件，门禁自动变绿

`scripts/check_c13.py` 找不到目录或文案表时打印 `SKIP: ...` 并 **`return 0`**。

实测：

```
$ sed 's#^CATALOG = .*#CATALOG = pathlib.Path("/tmp/c13h/NOPE.md")#' scripts/check_c13.py > /tmp/orig_failopen.py
$ python3 /tmp/orig_failopen.py
SKIP: 找不到 /tmp/c13h/NOPE.md 或 ...
>>> exit 0
```

删掉 `contracts/error-catalog.md`，C13 退出码为 0。
在 CI 里这意味着：一次误删、一次路径改动、一次 checkout 不完整，门禁都会报「通过」。
这条与「缺文件算跳过」是同一个病，属 fail-open 默认值，等级不低于文案缺失。

---

## 5. 交付：`arch/check_c13.py`

改动四处，其余逻辑原样保留：

1. **新增 C13d**：可重试=是 且已有文案的 code，文案必须含动作词（重试/稍后/刷新/重新）。
   范围限定在「已有文案」，缺文案的仍归 C13b，两条失败集不相交，不重复计数。
2. **fail-closed**：目录或文案表缺失 → FAIL + exit 1，不再 SKIP 0。
3. **`--errors` / `--catalog` 可指定输入**，用于负向对照。原版路径写死，无法做变异测试，
   这本身是它测不出来的原因之一。
4. **`--selftest`**：6 条自检，含双向灵敏度与一条 fail-closed 用例。

### 证据一：自检

```
  PASS  C13b 抓缺文案
  PASS  C13d 抓无动作词
  PASS  有动作词的不误报
  PASS  不可重试的不误报
  PASS  补动作词后转绿         ← 反向变异，证明不是过敏感
  PASS  缺目录 fail-closed
自检: PASS   (exit 0)
```

### 证据二：她要求的变异（`session_busy`）

把 `session_busy` 的文案从「会话正在切换，请稍后重试」改成「会话正在切换」：

```
C13d FAIL  可重试但文案不含动作词 10 个  (原为 9)
    session_busy    「会话正在切换」
```

失败数 9 → 10，且变异的那个码出现在失败清单里。红在目标断言行上，不是别的地方顺带红了。

### 证据三：最要紧的一条 —— 填满之后原版会判绿

把她的 56 条合并进一份 errors.ts，**原版** C13 的结论：

```
目录 code 数 85，前端文案数 86
C13a PASS
C13b PASS
C13c PASS
结论: PASS (0 项不过)   exit 0
```

同一份输入，强化版：

```
C13a PASS
C13b PASS
C13c PASS
C13d FAIL  可重试但文案不含动作词 9 个
结论: FAIL (1 项不过)   exit 1
```

这就是「在很糟的状态下判绿」的完整复现：她的表一落地，三道旧判据全绿，
9 条无动作词的文案原样留在生产里。**这条不是推论，是拿她自己的表跑出来的。**

### 落点

`arch/check_c13.py` → 覆盖 `scripts/check_c13.py`。被跟踪文件我不动，落地由仓库所有者执行。
CI 里顺序应为：`--selftest` 先跑，再跑主检；self-test 红则整条链红。

---

## 6. 这一轮没做的

- **未逐条复核她的 6/20/3 措辞裁定**。那是产品判定，我只核了其中两条的对象是否存在。
- **54 个未登记码只出了清单，没逐条归类**（哪些该进目录、哪些是内部码不该给用户看）。
  这需要和后端一起判，不是文案问题。
- **未改任何被跟踪文件**。`arch/` 下都是新增，`git status` 可验证。
- **未把 C13 的分母切到实现侧**。那需要 Go 侧静态扫描所有错误构造点，是另一条门禁，
  现在这个脚本不具备。§0 的 74 是它的需求说明，不是它的能力。

---

## 7. 建议的修复顺序

1. `reply_failed` 补目录行 + 补文案；`approval_pending` 补文案。（用户此刻就能撞上）
2. C13 fail-open 改成 fail-closed。（成本几分钟，收益是后面所有结论可信）
3. 9 条无动作词按她的表改。（她的表可直接落地）
4. 「视错误」两条判定改成三值判据。
5. 再谈 41 条无生产者码的措辞。

---

## 8. 补充：兜底链三跳全程追踪（含一句自我更正）

§3 里我写「兜底链是 `TITLES[code] || problem.title || "请求失败"`，中文兜底是死代码」。
会员后逐跳读完，结论要收窄一处。

### 三跳原文

**第一跳** `webui/src/lib/errors.ts:49`

```ts
title: TITLES[error.code] || error.problem.title || "请求失败",
```

**第二跳** `webui/src/lib/api.ts:99`（`readProblem`）

```ts
title: body?.title || response.statusText || "请求失败",
```

**第三跳** `internal/api/api.go`（`writeProblem`）

```go
title := http.StatusText(status)
if title == "" { title = code }
```

### 更正

「中文兜底永远不会执行」这句话在两个位置里**只对其中一个成立**：

- `errors.ts:49` 的第三个操作数**确实不可达**。`readProblem` 返回的 `title` 恒非空
  （最差也是 "请求失败"），所以进入 `friendlyError` 时 `error.problem.title` 恒为真，
  第三个操作数永远不参与求值。**这一处是死代码。**
- `api.ts:99` 的第三个操作数**可达**。触发条件是响应体不是 JSON（`JSON.parse` 抛错，
  `body` 为 `null`）**且** `response.statusText` 为空。HTTP/2 没有 reason phrase，
  `statusText` 恒为空串，所以一个走 HTTP/2 的网关回 502 HTML 页面时，
  用户看到的正是中文「请求失败」。**这一处不能当死代码删。**

差别在处置动作上：`errors.ts:49` 那个操作数可以删，删了语义不变；
`api.ts:99` 那个必须留，它是网关卡这一类的唯一中文出口。

### 为什么 `TITLES[...]` 仍然会给出英文

`acp_prod` 自己的 `writeProblem` 对标准状态码（409 / 502 / 404）`http.StatusText` 恒非空，
于是 `body.title` 恒为 "Conflict" / "Bad Gateway" / "Not Found"，
第一跳取到真值，用户看到英文。`approval_pending` 与 `reply_failed` 恰好落在这条路径上。

### 三条常设规则的执行点，逐行核到

`webui/src/components/ErrorState.vue` 是主渲染器（7 个 view 引用）。

| 规则 | 执行点 | 现状 |
| --- | --- | --- |
| 原始 code 永不出现在界面 | `:15` `<span v-if="error.code">code: {{ error.code }}</span>` | **违反**。`readProblem:101` 保证 `code` 恒非空（最差 `http_${status}`），所以这个 `v-if` 恒真，原始码**每次都会渲染** |
| 5xx 不指责用户 | `:12-13` 直接输出 `error.title` / `error.detail` | 文案层可控；但 `:13` 输出的是服务端 `detail`，英文原文，不是文案层能盖住的 |
| 动作列为「无」不给重试按钮 | `:19` 无条件 `<button @click="$emit('retry')">` | **违反**。按钮不看 code、不看可重试、不看动作列，一律渲染 |

这三条不是「没实现」，是**没有执行点**：规则写在产品文档里，前端组件里没有任何一处读它。
`ErrorState.vue` 全文 22 行，这就是全部。
