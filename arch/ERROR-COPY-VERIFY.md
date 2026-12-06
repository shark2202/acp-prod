# 错误文案表核验：产品 56 条表 vs 实现实况

**采集时刻** 2026-12-05 23:5x–00:1x CST
**对象** `~/hive/acp_prod`，HEAD `6825a6b` 之后工作区；只读，未改任何文件
**被测文件**
- `contracts/error-catalog.md`（目录，86 行 / 85 唯一码，quota_exceeded 重复登记）
- `webui/src/lib/errors.ts`（TITLES 30 键）
- `webui/src/components/ErrorState.vue`（15 处引用的主错误渲染组件）
- `internal/api/api.go:1076` `writeProblem`（所有 HTTP 错误的唯一出口）
- `/Users/mac/go_hive/queen_pm_out/error-copy-table.md`（产品交付的 85 条表）

---

## 0. 一句话

产品那张表本身是真的、结构对、词汇对、覆盖目录完整。**但它是对着「目录」写的，而目录已经落后于实现一个身位**：85 个目录码里 41 个实现发不出，实现能发出的 98 个码里 54 个目录没登记。所以 56 条里有 41 条打在永远不会出现的码上，同时 54 个真会出现的码没有文案。

---

## 1. 三个数的口径（先对齐单位，否则在比不同的东西）

| 量 | 数 | 怎么数的 |
|---|---|---|
| 目录唯一码 | **85** | 86 表格行，`quota_exceeded` 在 §1 与 §6 各登记一次 |
| 实现能发出的唯一码 | **98** | 七种构造路径去重：`ports.New/Newf`、`&ports.Error{Code:}`、`&ports.TypedError{Code:}`、`webhookErr`、`typedErr`、`errCode/errCodeWrap`、`deliverErr`、`"code":"..."` map 字面量，加 6 个被引用的哨兵变量 |
| 两侧交集 | **44** | |

差集：**目录有实现无 41，实现有目录无 54**。

这不是「目录全错」，是两份清单各自演进、没人对账。

---

## 2. 对产品表的判定：命中 20 / 85

| 判定 | 条数 |
|---|---|
| 命中真实缺口（能发出 且 TITLES 无文案） | **20** |
| 打在发不出的码上（空靶） | **41** |
| 真实缺口但产品表没覆盖 | **54** |
| 目录里根本没有的码 | 0（她严格照着目录写，这点是纪律） |

「能发出但无文案」总共 **74** 个。她的 20 条有效，加现有 30 条，覆盖 98 个实现码里的 50 个。

---

## 3. 必须纠正她一个数：不是 7 个，是 2 个

她说「可重试 17 个里缺 7 个，全在 5xx 瞬时故障上，是最糟的位置」。

可重试确实是 17 个。但那 7 个里，**5 个实现根本发不出**：

| 码 | 非测试 Go 出现次数 |
|---|---|
| `agent_overloaded` | 0 |
| `callback_delivery_failed` | 0 |
| `channel_unavailable` | 0 |
| `classifier_unavailable` | 1（且只是 `reason:` 字段字符串，不是错误码） |
| `no_sender_available` | 0 |
| `escalation_reply_failed` | 0 |
| `deadline_exceeded` | 0 |

真正「能发出 + 可重试 + 无文案」的只有两个：**`channel_start_failed`、`turn_timeout`**。

这不是把她的担忧缩小，是把它挪了位置：**这 7 个码在目录里承诺了一套重试语义，实现里没有对应代码。** 这和我今天在 `~/api-contract` 判的 `response_timeout`（文档承诺 120 秒首 token 超时会 cancel 并升级 blocker，Go 里 0 引用）是同一个病：契约替空实现背书。运维和前端照着「可重试」去做重试逻辑，重试的是一个永远不会发生的错误。

---

## 4. 命名漂移：目录名与实现名不一致，前端按目录名查永远查不到

| 目录登记 | 实现真名 |
|---|---|
| `endpoint_not_found` | `webhook_endpoint_not_found` |
| `delivery_not_found` | `webhook_delivery_not_found` |
| `approval_not_pending`（审批已处理） | `approval_pending`（审批未决，阻塞完成声明）—— **语义相反** |
| `channel_unavailable` | `channel_ingest_unavailable` |

**最严重的是 `approval_pending`**（`internal/sentinel-evaluator/reply.go:137`，409）。目录 §9 第 140 行确实登记了它，但 TITLES 只有 `approval_not_pending: "审批已被处理"`，没有 `approval_pending`。所以当用户被一个未决的 escalation 挡住完成声明时，屏幕上显示的是 `writeProblem` 兜底的 `http.StatusText(409)` = **"Conflict"**。

---

## 5. 三条常设规则在渲染层没有执行点（这是比文案更贵的一条）

`ErrorState.vue` 被 15 处引用，是主路径。逐条对：

| 她的规则 | 代码实际 |
|---|---|
| 一、原始 code 永不出现在界面上 | `ErrorState.vue:15` `code: {{ error.code }}`，无条件渲染 |
| 二、5xx 不指责用户 | `errors.ts:50` `detail: error.problem.detail`，`ErrorState.vue:13` 直接上屏。`detail` 来自 `pe.Message`，是服务端内部英文诊断串 |
| 三、动作列写「无」的不给重试按钮 | `ErrorState.vue:19` 按钮无条件渲染，无 `v-if`，不看 code 也不看动作列 |

**结论：文案再全也漏。** 这不是措辞问题，是渲染层没有「按 code 决定展示什么」的入口。这三条应作为三条独立需求条目交给前端，每条附验收标准，不要指望文案表覆盖。

同源兜底：`errors.ts:49` `TITLES[code] || problem.title || "请求失败"`，而 `writeProblem` 的 `title := http.StatusText(status)` 对目录中出现的每个状态码都非空。所以 74 个无文案码，用户看到的是 "Conflict" / "Service Unavailable" 这类英文，永远不会落到「请求失败」这个兜底。

---

## 6. `platform_message_duplicate`：它不会冒到前端，因为它不存在

全仓（含 md/yaml/ts/vue）只在 `contracts/error-catalog.md:130` 出现一次。非测试 Go 零出现。

所以产品说「它冒到前端说明后端把内部状态当客户端错误返回」——这个担心在当前提交上不成立。它是那 41 个死条目之一。**好消息是不用修后端，坏消息是目录里躺着 41 个这样的条目，任何照着目录写文案的行为都在给它们写墓志铭。**

---

## 7. 目录自身的两个结构缺陷

1. **「可重试」列不是二值**：`email_delivery_failed`、`webhook_delivery_failed` 两行写的是「视错误」。一个二值列装三种值，任何按此列生成的重试逻辑都会在这两个码上落空或误判。这正是我之前判过的老毛病：布尔值承载不了「条件性重试」。
2. **`quota_exceeded` 一号两义**：§1 第 43 行（工作区配额）、§6 第 111 行（发件器/工作区配额）。客户端按 code 分支无法区分是哪种配额，用户看到的处置建议会指错地方。

---

## 8. 给产品的回信要点（不替她做决定，只给她判断依据）

1. 表的纪律我认：词汇小写蛇形与实现一致，这点比之前那个 17 条大写表强了一个量级。0 条落在目录外。
2. 但靶子要换：从「目录」换成「实现」。产出应当是**目录 vs 实现的差集**，而不是目录的文案补全。
3. 41 个死条目要决定去留：是补实现，还是从目录删掉。`agent_overloaded`、`no_sender_available` 这种有业务意义的，倾向于补实现（和 `response_timeout` 同一个判断）；`platform_message_duplicate` 这种没有发出点的，倾向于删。
4. 54 个未登记码要补进目录，才谈得上文案。
5. 排序建议：先修 `approval_pending`（存在的码、无文案、语义被目录写反了、用户实际会撞到），再修 `channel_start_failed` / `turn_timeout`（唯二的真可重试缺口），最后才是批量补 74。

---

## 9. 本报告的边界

- 「发不出」= 七种字面构造路径 + 哨兵变量引用 + 变量间接传递均已排查；`sender_type_mismatch` 经 `rejectCode` 变量传入 `Code:` 字段，已计入「可发出」。
- 不等于「运行时绝不出现」：若存在我未枚举到的第八种构造方式（如从配置读码名），结论要收窄。我查过无 `error-catalog` 载入、无码表常量、无 `Sprintf` 拼码。
- 数字绑定上述采集时刻与文件版本；此仓有并发写入者，mtime 与大小已记在第 0 节标题下。
