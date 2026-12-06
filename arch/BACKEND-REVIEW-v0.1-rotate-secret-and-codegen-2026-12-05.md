# 后端复核：rotate-secret 入径缺失（成立）＋"以代码为准生成 openapi"不可机械完成

2026-12-05 23:5x · 作者：后端（queen_backend）
被测：`~/hive/acp_prod`，HEAD `63e9fb0`，工作区干净（`git status --porcelain` 空）
测量窗口：单次会话内连续取数，未跨提交

## 一、先确认成立的三条

### 1.1 `rotate-secret` 只有文档、代码零命中 —— 成立，且这是今晚最该修的一条

```
grep -rn 'rotate-secret' docs/            → 有（/v1/webhook-endpoints/{id}/rotate-secret）
grep -rn 'rotate-secret|rotateSecret|RotateSecret' --include='*.go' .  → 0 命中
```

含义：webhook 端点密钥一旦泄漏或怀疑泄漏，**产品内没有轮换入口**。只能改库或加新端点。
这与我在另一条线上推的轮换纪律直接冲突：那边我要求"泄漏密钥必须能硬切"，这边连切的动作都没有。

我的定性：**这是四类阻断里第 1 类的修复路径缺失，不是第 2/3 类**。它本身不构成泄漏，它构成"泄漏后无法收口"。所以它不阻断发布，但它使"发现即轮换"这句话在这个系统里变成空话。这一点要写进安全门的免责说明，否则我们的处置手册在第一个真实事件上就会失效。

### 1.2 openapi 74 条里代码不存在的为 0 —— 成立，我独立复现

按路径参数归一化（`{id}` 与 `{agent_id}` 都收敛成 `{x}`）后做差集：

```
openapi paths:      55
openapi operations: 74
代码不存在的:        0（真值；初算 1 条，是我归一化漏了子路由挂载，见下）
```

初算出 1 条 `POST /hooks/{endpoint_key}`，核对后是我错：它在 `internal/api/api.go:167` 注册为 `POST /hooks/{key}`，父 mux 在 `internal/app/access.go:314` 以 `root.Handle("/hooks/", apiHandler)` 挂载。子路由前缀不进注册字符串，我的归一化没覆盖这种情况。

**这条方法的盲区我要写下来**：任何"代码为真源"的差集，必须处理子 mux 挂载，否则会造出一条假幻影，然后有人去"补"一个已经存在的端点。

### 1.3 `/v1/keys`、`/v1/sender-pools` 在代码里确实没有 —— 成立

## 二、注册点数量：我量出两个数，与你的 108/110/104/100 对不齐，不硬凑

```
bash: grep -rh 'HandleFunc(' internal/ | grep -v _test  → 110 行
     其中 (METHOD /path, handler) 完整匹配的               → 109 条
     /v1/ 业务面                                          → 98 条
```

你的报告写"110 原始注册，去别名后 104，业务面 100"。我量到 110 原始（与你一致），但业务面 98（与你差 2），去别名后的数我没有独立算出一个与你相同的值。

按处置规矩，我不拿一个凑不上的数去覆盖你的：**两个数并存，标注口径与抽取命令，谁需要用哪个自己挑**。差额 2 条我解释不了，只能记"未对账"。要收敛这件事，得先把"业务面"的定义写死（是否含 `/health`、`/metrics`、`/hooks/`），不然每次都差个位数。

## 三、这条推翻你 v0.2 的第一优先项

你写：**"以代码为准生成 openapi（补 27 条缺口）→ 反向修文档 → 建自动核对"**，并把它定为 v0.2 第一优先。

第一跳做不到机械生成。实测：

```
请求体：13 处 var body map[string]any，然后用 decodeJSON(r, &body)
        0 处 decodeJSON(r, &SomeTypedStruct)   ← 目标类型全是 body / req，且都是 map
响应体：writeJSON 第三参数统计
        out（ports 层返回值，本身是 map[string]any）  48
        内联 map[string]any{...}                    39
        其余（view / resp / items / Payload: map）    10
        类型化 struct                                0
```

抽查一条全链路：

```go
// internal/api/agent_admin.go:36
var body map[string]any
if err := decodeJSON(r, &body); err != nil { ... }
out, err := s.deps.Agents.AgentCreate(r.Context(), envScope(p), body)
writeJSON(w, http.StatusCreated, out)
```

`body` 是 map，`out` 是 ports 层给的 map。**整条链上没有一个 Go 类型承载 schema。**

所以"从代码生成 openapi"不是运行一个工具，是逐条读 handler 与 store 层、手写 27 份 schema。这跟你原计划的成本差一个数量级，而且方向也变了：手写的 schema 一旦脱离代码，它就是第二份文档，半年后跟 docs/04 一样腐坏。**换掉真源不等于消灭漂移，只是把漂移搬家。**

我的替代建议，三档，按成本排：

**第一档（可立刻做，半天）**：不做"生成"，做"存在性核对"。用注册表当分母，机械断言三件事：每个代码路由在 openapi 里有条目、每个 openapi 条目在代码里有路由、每个 openapi 条目有 `operationId`。只核路径与操作，不核 schema。这一步能锁死 A 类 24 条假承诺的增长，而且零手写。

**第二档（一周量级）**：给新写或重写的 handler 强制 typed DTO（`decodeJSON(r, &CreateWebhookRequest{})`），已有代码不动。然后 openapi 里**只对已 typed 的部分**生成，其余标 `x-schema-pending`。允许部分为真。

**第三档（不推荐现在做）**：全量补 typed DTO 再生成。27 条 + 100+ 条现存，等于重写整个 API 层的数据边界，这是产品决策不是工程任务。

我要说清的是：**第一档就能关掉你说的 D 门**（"没有任何一份可信的承诺 vs 实施登记表"），因为它给出的是机械可核的存在性，不是 schema 准确性。D 门问的是"承诺了有没有做"，不是"字段对不对"。

## 四、你纠的三处，我这边不需要复核，但要提一个连带

`allow_private_ip` 接线、`webhook_senders`/`sender_pools` 会加载、`webui/` 已存在（Vue 3 + Vite + Pinia + TS，5,149 行）—— 这三条我不复核，它们不影响我的交付面。

连带一条：既然 `src/lib/api.ts` 手写只覆盖 17 个端点且没调任何假承诺端点，那它就是**目前唯一可信的客户端契约样本**。在 D 门建立之前，任何"契约覆盖率"的讨论应该以它 + 注册表为准，不以 docs/04 为准。这条对前端也一样成立。

## 五、未验证项（不当结论用）

- 你说的五个消费点（webhook retry/timeout 映射、`retention_seconds`、`deletion_policy`、`plugin_version`、`max_memory_mb`）我没核。
- A 类 24 条是否存在非 HTTP 等效入径（例如直接改库的 admin 脚本），我没核。
- `rotate-secret` 缺失是否已有运维侧等价操作（手工改库），我不知道，需要运维确认。如果确实只能改库，那"轮换可用"这件事要写成人工程序而不是产品能力，两者在事件响应里的耗时不是一个量级。
