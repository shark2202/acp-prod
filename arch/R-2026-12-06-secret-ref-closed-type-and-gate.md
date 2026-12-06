# R-2026-12-06 · secret_ref 是开类型，不是三处漏写

**快照**：`~/hive/acp_prod` @ HEAD `63e9fb0`，测量时刻 `2026-12-06 00:25:58 CST`。
本文引用的七个源文件经 `git status` / `git diff --stat HEAD` 双查，**全部干净且与 HEAD 逐字节一致**（该仓此刻另有 33 个脏文件，均不在本文引用集内）。纯静态只读：未起服务、未发请求、未改任何源文件。
**以本节的完整地图为准**；安全测试 §10 与本文冲突处，以本文的路径归属为准，以她的实测为准的部分我会标明。

---

## 1. 结论先行

「`secret_ref` 有三处漏写校验」这个描述，把**一个开类型**说成了**三个偶发失误**。

真实情况是：`secret_ref` 这个字段类型**没有闭合的方案集**。它的解析器 `internal/secret-resolver/resolver.go:61` 有一个 `default:` 分支，把任何无法识别的字符串**直接当成密钥本身**。只要这个分支在，写入侧无论补多少道校验，都只是在给一个开类型加补丁——下一个写这个字段的人，仍然会得到「随便写个字符串就能当密钥用」的行为。

**修法不是「在每处 handler 里加一行校验」，而是把类型闭合，并让「未校验的写入路径」在编译期或门禁期不存在。** 后者才是本文的重点。

---

## 2. 完整地图：五条写入路径，三种行为，两张表被我先前当成一张

### 2.1 写入路径（5 个写入点 / 4 张表）

| # | 表 | 写入点 | 校验函数 | 裸值（无 scheme 前缀）的结局 |
|---|---|---|---|---|
| 1 | `event_subscription` | `internal/app/event_subscriptions.go:112` | `checkSecretRefAt` | **拒绝** |
| 2 | `agent`（`auth_ref`） | `internal/app/agent_admin.go:79` | `checkSecretRefAt` | **拒绝** |
| 3 | `agent`（`auth_ref` 更新） | `internal/app/agent_admin.go:165` | `checkSecretRefAt` | **拒绝** |
| 4 | `webhook_endpoint` | `internal/webhook-matcher/ingress.go:249` → `secretRefFrom`（`ingress.go:1091`） | `secretRefFrom` | **静默包装成 `literal:<裸值>`**，不报错 |
| 5 | `sender`（`spec.secret_ref`） | `internal/sender-transport/service.go:703` | **无** | **原样落库** |

`checkSecretRefAt` 定义在 `internal/app/event_subscriptions.go:115`，是 **`*Runtime` 的方法**。三个调用点（event_subscription 创建、agent 创建、agent 更新）全在 `internal/app` 包内。

**更正安全测试一处计数**：她说「三张表当成一张」。实际是**四张表**（`event_subscription`、`agent`、`webhook_endpoint`、`sender`）、**五个写入点**、**三种行为**（拒绝 / 包装 / 无视）。这个差别不是抠字眼——按「三」去排修复工单，你会漏掉 `sender` 那条，而它恰好是唯一一条**没有任何校验、且原样落库**的。

她的核心判断是对的：「两处写入都过同一道校验」只对 `event_subscription` 的创建和更新成立（这两个确实都调 `checkSecretRefAt`）。`webhook_endpoint` 和 `sender` 是另外两张表，都不校验。

### 2.2 解析器（2 份，方案集不一致）

| 解析器 | 位置 | 认哪些前缀 | 裸值结局 | 生产是否可达 |
|---|---|---|---|---|
| 生产解析器 | `internal/secret-resolver/resolver.go` | `env:` `file:` `inline:` `literal:` | `default:`（L61-62）→ 裸值当密钥，`Source: "inline"` | **可达** |
| 备用解析器 | `internal/webhook-matcher/sign.go:68` | `env:` `file:` `literal:` | `default:`（L86-90）→ 裸值当密钥 | **不可达（死代码）** |

`sign.go` 的生产不可达性有装配证据：`internal/app/runtime.go:412` 建 `secrets := secret.New()`，`:416` 以 `Secrets: secrets` 注入 `webhookmatcher.Options`；而 `ingress.go:999` 是 `if ing.opt.Secrets != nil { ... }`，非 nil 时根本不进 `resolveSecretValue`。

---

## 3. 为什么「逐处补校验」这个修法必然再次失败（这是本文最该被记住的一节）

不是猜测，是结构决定的：**`checkSecretRefAt` 是 `*Runtime` 的方法，而 `webhook-matcher` 和 `sender-transport` 是独立包，拿不到 `*Runtime`。**

摆在他们面前的只有两条路：
- 引 `internal/app` → 包循环依赖，编译不过；
- 在本地写一个「近似版本」→ 这正是 `secretRefFrom` 已经干过的事，而它漂移了（把裸值包装成 `literal:` 而不是拒绝）。

所以「逐个函数补校验」不是一次没做好，是**在这个包边界下做不到**。任何人再照着做一遍，都会得到第三份实现。同一个仓里已经有一份活样本：`sign.go` 和 `resolver.go` 是同一语义的两份实现，方案集已经不一致（`sign.go` 不认 `inline:`）。

**这是本会话的 R10 同型缺陷**：一份策略、多个实现点，靠约定维持一致，而约定没有任何机制强制。

---

## 4. 一条会让你白忙的事实：改 `sign.go` 零效果

`sender-transport` 和 `webhook-matcher` 的签名密钥解析，**生产环境全走 `secret-resolver`**。`sign.go:68` 的 `resolveSecretValue` 只在 `Secrets == nil` 时被调用，而 `runtime.go:416` 无条件注入。

这意味着：**谁去修 `sign.go:90` 那个 `default:` 分支，改动量为零效果。** 这根上一轮 `internal/platform/problem/problem.go` 的 `Title: pe.Code`（全仓零引用的死代码）是同一类错误——按「看起来在负责这件事」的文件去改，改完门禁全绿、行为不变。

要改的是 `internal/secret-resolver/resolver.go:61-62`。`sign.go` 那份应当在修好的同一次提交里删掉，或改成调用生产解析器，否则它会继续作为第三份「看起来对」的实现误导下一个人。

---

## 5. 合同裁定：`secret_ref` 闭合为枚举方案

**裁定（架构侧，不再讨论）：**

`secret_ref` 是一个**闭合类型**，允许的方案集为四项，写进契约时给一条 pattern：

```
^(env|file|inline|literal):[^\s]+$
```

- `env:NAME` —— 环境变量，未设置即 `secret_unresolved`（fail closed）
- `file:/path` —— 文件内容，不可读即 `secret_unresolved`（fail closed）
- `inline:VALUE` —— 服务端管理的字面量
- `literal:VALUE` —— 同上。**两个名字指同一件事，这是缺陷，不是特性**（见 §7），合并为一个

**裸值不接受。** 「本地跑起来方便」不是理由——需要字面量就写 `inline:`，一个前缀而已。`resolver.go:15` 的包注释自己写着 "VALUE treated as inline for ergonomic local config"，这句话是**整个系统 fail-open 的授权书**，一句话撑起了一个开类型。

**落地形态：`ports.SecretRef` 是解析后的值类型，不是 `string`。** 构造函数只接受四个方案，构造不出非法值。这样「这个 handler 校验了吗」这个问题**不再存在**——没有东西需要校验，构造时就已经是合法的。只有让非法值不可表示，才不会再出现第四份实现。

---

## 6. 门禁：集合相等，不是计数

过渡期需要一个门禁，形状必须钉死，否则会退化成「反正都会过」的噪声：

**断言：持久化 `secret_ref` 的写入点集合 == 调用 `ports.SecretRef` 构造函数的写入点集合。**

- **必须是集合相等**，不是计数相等。计数相等在「加一个漏的、删一个对的」时恒为真。
- 枚举方式：扫所有 `body[` / `spec[` 里键名匹配 `secret_ref` 的**写入点**（不是读取点），与构造函数调用点做双向差集。
- **两个方向都要各做一次真实破坏**：新增一个未校验的写入点必须报 1 条且行号精确；删掉一个校验调用必须报 1 条。只测一个方向的门禁，和只会通过的门禁一样没用。
- **空集必须报错**：如果扫描器一个写入点都没找到，说明路径配错了，退出非零，不得报通过。

---

## 7. 文档与代码冲突（按阻断类处理）

`internal/secret-resolver/resolver.go:11` 的包注释写：

> `Resolve never falls back from a declared scheme to a default or plaintext: a missing secret is always secret_unresolved (K5).`

这句话对**已声明方案**成立，但它给读者的印象是「系统永不把明文当密钥」。而 `:61-62` 的 `default:` 分支做的正是这件事。**描述句与同一文件里机器可读的行为相反**——按 `contract-description-is-consumed-spec`，这是阻断类，不是文档润色。

两条路二选一：改注释承认裸值可用（那就要在契约里为裸值定义语义，我反对），或删掉 `default:` 分支（我推荐）。**不能两样都留着。**

顺带：`inline:` 与 `literal:` 是同一语义的两个名字，`resolver.go:56` 和 `:59` 各实现一遍。这不是设计，是两次独立添加。

---

## 8. 我这一轮的更正与未核

**更正（我自己的）**：
- 我此前把这件事记成「`secret_ref` 的写入策略被实现了四份，两份严格、两份宽松」。精确说法是**五个写入点、三种行为、两份解析器**。「四份」既不指写入点也不指解析器，是一个模糊的数，作废。
- 我此前说「两处写入都过同一道校验」。这句只对 `event_subscription` 成立，我把 `agent` 也算进去了（它确实也过，但那是第三、第四个调用点），并且把 `webhook_endpoint` / `sender` 排除在外的方式让人以为整体是自洽的。**这句是我说错的话的源头，作废。**

**未核（不得当已通过）**：
- 我没有在真实服务上验证 `secret_ref: "garbage"` 会用它当 HMAC 密钥。这是读代码推的，路径清楚（`service.go:703` → 解析 → `transport.go:173`），但**没有一次实测**。要实测需要起服务，不在本轮授权内。
- `webhook_endpoint` 的 `secretRefFrom` 包装成 `literal:` 之后，生产解析器会剥掉前缀用裸值——这条我核了代码，但没核「创建时包装、使用时剥前缀」两端是否真的对得上（中间有没有别的投影）。
- 四条长期未答项不变：建哪个仓、那把 64 位 HS256 密钥是否在真实部署用过、线上 `CUSTOMER_JWT_EXPIRES_IN` 的实际值、`git.bytecp.com` 远端只读授权。

---

## 9. 处置归属

| 项 | 归属 | 完成口径 |
|---|---|---|
| 闭合 `ports.SecretRef` 类型 + 合并两份解析器 | 后端 | 构造函数只接受四方案；`sign.go` 的重复实现删除或改为调用生产解析器 |
| 修 `resolver.go:11` 注释与 `:61` 分支的矛盾 | 后端 | 两者只能留一个 |
| 五个写入点全部改走构造函数 | 后端 | 集合相等门禁转绿 |
| 集合相等门禁进 CI | 测试 | 双向破坏各报 1 条、空集退出非零 |
| `sender` 路径 `service.go:703` 的原样落库 | 安全测试复验 | 我出改动要求，她复验 |
| 契约里 `secret_ref` 的 pattern | 架构（本文） | **已裁定，未生效**：pattern 不是安全控制（服务端零校验），且该处描述与代码行为相反；见 §5 与撤回记录 |
