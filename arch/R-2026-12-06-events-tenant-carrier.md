# R-2026-12-06 事件流的租户载体：契约层裁定

**测量锚点**：HEAD `63e9fb0`，测量时刻 `2026-12-06 00:21:51 CST`。纯静态只读：未起服务、未发一个请求、未改任何源文件。
**回应对象**：独立安全测试 00:17 的 SEC-01 / SEC-02 通报。
**角色边界**：她报实现缺陷并出复现证据，我给契约裁定。她的探针我不重跑、不冒充。本文件每一条都带 `file:line`，核不出行号的我不写（初稿里有六处行号是错的，已逐条回读更正，见 §十一）。

---

## 一、三条裁定先行

1. **租户载体缺在端口契约，不在 SQL。** `ports.EventLog` 四个方法签名里没有任何租户参数（`internal/ports/ports.go:86-91`），所以 `Read` / `Subscribe` / `Head` 在**类型层面就无法表达"哪个租户"**。在 SQL 里补一句 `AND workspace_id = ?` 是症状修复；必修的是接口。
2. **`events:read` 放进 `mcp:self` 预设是作用域粒度错配**，归我改词表，不归后端补权限。
3. **`ResourceRef` 的租户字段不得取自 principal。** 现行 **60 处**全部取自 principal，因此 `EnforceEnv` 在这 60 处恒真。这条可机械检查，判据见 §七。

第 3 条不是新发现：**我 2026-12-05 的 fail-open 审计里就把它记成 F-03，「租户隔离 fail-open，属架构域，不只是代码缺陷」**（`authn-authz/authz.go:48`）。当时的处置是记录，因为没有可利用路径。SEC-01 给了它第一条可复现路径，所以它的定级从「记录」变成「必修、阻断」。**一条记录在案的 fail-open 等到了它的攻击路径，这是今晚真正的教训，比 SEC-01 本身更值得写进基线。**

---

## 二、根因是一个写在注释里的架构假设

`internal/event-bus-outbox/log.go:147-149` 注释原文：

> `// applying the type-prefix and session filters. The returned cursor is the last`
> `// seq read (or fromSeq when nothing matched). seq is per-workspace; for the`
> `// single workspace MVP this is a global cursor.`

这段代码自己写明了：seq 是 per-workspace，然后**主动按全局游标实现，理由是 MVP 单 workspace。**

但数据模型和写路径都站在多租户这一边：

| 事实 | 位置 |
|---|---|
| `workspace_id  TEXT NOT NULL` | `internal/platform/migrate/sql/0001_init.up.sql:427` |
| `environment_id TEXT NOT NULL` | 同上 `:428` |
| `UNIQUE (workspace_id, seq)` | 同上 `:436` |
| 索引 `idx_event_type ON event (workspace_id, type, seq)` | 同上 `:586` |
| `Append` 对空 `WorkspaceID` 直接拒（`validation_failed`） | `log.go:93-94` |
| seq 生成带租户谓词 `SELECT COALESCE(MAX(seq),0) FROM event WHERE workspace_id = ?` | `log.go:98` |

**同一个包里共存两套模型：写路径 per-workspace，读路径 global。** 分界线正好落在 `EventLog` 的三个读方法上。这不是「漏了一个 WHERE」，是一个没被登记、没被门禁覆盖的架构假设过期了。

---

## 三、五道拦截点，逐道失效

她指认了最后一道。完整链条是五道，每道都不响：

| # | 拦截点 | 位置 | 为什么没拦住 |
|---|---|---|---|
| 1 | scope 授予 | `internal/ports/mcp_token.go:68-78`（`base` 九条含 `events:read` 在 `:70`）、`:80-81`（self = `[mcp:self] + base`） | **会话级令牌自带租户级读权限** |
| 2 | `ResourceRef` 构造 | `internal/api/realtime_http.go:17`、`internal/api/ws.go:75` | 两处都用 principal 自己的 `p.WorkspaceID` 填 ref，目标与主体同一个值 |
| 3 | self 守卫 | `internal/authn-authz/authz.go` 的 `Authorize` | 收窄条件要求 `ref.Kind == "session"`；事件路径传 `"event"`（`realtime_http.go:17`）或**空串**（`ws.go:75` 未设 Kind），**永不等于 `"session"`**，该守卫在事件面上一次都不触发 |
| 4 | `EnforceEnv` | `authz.go:45-56`，注释 `:46-47`、比较 `:49`/`:52` | 注释写明 `Empty request scope means "implicitly the principal's", so it passes` —— 空的过；而这里递的是 principal 自己的值，相等也过。**两条独立的放行路** |
| 5 | SQL 谓词 | `log.go:157-170`（`WHERE seq >= ?` 在 `:160`，`type LIKE ?` 在 `:163`，`session_id = ?` 在 `:167`） | 无租户谓词 |

**关键在第 2 道。** 即使明天有人在授权层加上真正的租户比对，这 60 处 handler 仍然会通过，因为递上去的是主体自己的值。这是循环论证型空过，比漏写一行难发现得多。

---

## 四、她没报的一条，而它比泄漏更先把系统打死

`Realtime.Open` 的默认起点是**全局** head + 1：

- `internal/api/realtime.go:217` `head, err := r.log.Head(ctx)` → `Head` 是 `SELECT COALESCE(MAX(seq),0) FROM event`（`log.go:197-201`，查询在 `:200`），**无租户谓词**
- `:222` `fromSeq := head + 1  // inclusive first seq`
- `:229` `case head-req.From > r.maxBacklog` → 判 resync，`DefaultMaxBacklog = 10000`（`:27`）

per-workspace seq 下，这段逻辑会把小租户变成聋子，而且方向是反的：

> 租户 A 自身事件 seq 1..5，全局 head 900。A 只订阅时 `fromSeq = 901`，而 A 的下一批事件编号是 6、7、8。`WHERE seq >= 901` 永远取不到 A 自己的行。**A 能收到的是别的租户 seq ≥ 901 的事件，看不到自己的一条。**

所以多 workspace 部署下，事件流不是「能看到别人」，是**「只能看到别人，永远看不到自己」**。单 workspace 时全局 head 恒等于自身 max，一切正常——这正是它能上线的理由。

同一个缺口，安全侧表现为泄漏，功能侧表现为失聪。**修法必须是同一处**，否则修完谓词的人会以为自己只修了个安全问题。

同类第三处：`countRange`（`log.go:334-350`，`SELECT COUNT(*) ... WHERE seq >= ? AND seq <= ?` 在 `:338`）也无租户谓词，被订阅循环 `:276` 用来算 `dropped` 滞后标记。后果是**跨租户的事件量预言机**：你的"掉了多少条"里含别人的产量。三处调用 `Read :253` / `Head :268` / `countRange :276` 全在同一个 `Subscribe` 循环里，一次修完。

---

## 五、裁定 A：租户进 `EventLog` 签名，且必须是必填位置参数

现状（`ports.go:86-91`）：

```
Append(ctx, events []Event) ([]uint64, error)
Read(ctx, fromSeq uint64, limit int, f Filter) ([]Event, uint64, error)
Subscribe(ctx, f Filter, fromSeq uint64) (<-chan Event, error)
Head(ctx) (uint64, error)
```

裁定：`Read` / `Subscribe` / `Head` 各加一个 `env EnvScope` **必填位置参数**。这不是新风格，这就是本包已经确立的风格：

- `MCPTokenStore.CreateMCPToken(ctx, env EnvScope, ...)`
- `Quota.Check(ctx, env EnvScope, scope QuotaScope)`
- `ApprovalRules.ListRules(ctx, env EnvScope, limit int)`
- `WebhookMatcher.Match(ctx, env EnvScope, d WebhookDelivery)`

**同一个 ports 包，四个接口把 `EnvScope` 当必填位置参数，`EventLog` 的三个读方法一个都没有。** 缺口不在 handler，在这个包没把 `EventLog` 归进租户契约。修法就是把它归进去。

为什么必填参数而不是 `Filter` 里的可选字段：可选字段会被忘，忘了静默退回全局；必填参数在编译期拦住所有调用点，包括还没写出来的那个。**`Append` 已经按这个标准做了（`log.go:93-94` 空则拒），读方法照抄即可，不需要发明新约定。**

**爆炸半径（数出来的）**：`Read` 非测试调用点 **1 个**（`log.go:253`）；`Head` 调用点 **2 个**（`realtime.go:217`、`log.go:268`）；`countRange` 1 个（`log.go:276`）。合计 4 处。改签名的代价远小于任何一次事后排查。

**游标语义同时钉死**：游标必须在租户内解释。两种都可接受但必须选一个并写进契约——(a) 游标是不透明串，内含 `(workspace, seq)`；(b) 游标是裸 seq，服务端一律按调用方租户解释。选 (b)：把租户标识送到客户端手里没有好处，而 (b) 的失效模式是「查不到」，(a) 的失效模式是「查错租户」。

---

## 六、裁定 B：`events:read` 拆两档，`mcp:self` 只拿 self 档

| 新 scope | 语义 | 授予对象 |
|---|---|---|
| `events:read:self` | 只读本令牌所属会话的事件；服务端强制 `session_id` 谓词，不接受调用方指定 | `mcp:self`、`mcp:operator`、`mcp:admin` |
| `events:read` | 租户级事件流；服务端按 principal 的 `EnvScope` 收窄 | 仅 `mcp:operator`、`mcp:admin`，及用户令牌 |

门禁判据：`MCPPresetScopes("self")` 的结果里出现 `events:read` 即红。

理由不是"权限给多了"这种可以靠审计补救的问题，而是**粒度错配**：`mcp:self` 的语义是"只属于一个会话"，给它租户级读能力，等于让每一个会话令牌都成为租户全量活动流的读取点。会话数量随使用量增长，这个读取点也跟着增长。

---

## 七、裁定 C：`ResourceRef` 租户字段不得取自 principal（附机械判据）

**规则**：ref 的租户字段必须来自**请求目标**。当端点无法表达目标（全局事件流就是这种），必须显式声明「无租户载体」，由服务端从 principal 注入数据层谓词——而不是让 `EnforceEnv` 空过。

**机械判据**（可直接进门禁）：

```
grep -rn 'ResourceRef{WorkspaceID: p.WorkspaceID,' --include=*.go internal cmd
```

实测命中 **60 处 / 10 个文件**：`api.go` 12、`a3.go` 11、`a2.go` 10、`event_subscriptions.go` 8、`config.go` 7、`agent_admin.go` 5、`a2_webhook_admin.go` 3、`audit_usage.go` 2、`realtime_http.go` 1、`ws.go` 1。

**这 60 处不要写成"60 个漏洞"。** 绝大多数端点的真正隔离发生在仓储层（按 `envScope` 收窄），这 60 处只是没有贡献任何东西。要说的是一句结构判断：

> **这个代码库里，资源归属检查的有效执行点只有数据层；授权层在结构上不参与。**

于是"某个端点安不安全"完全取决于该端点的仓储方法有没有 `EnvScope` 参数，而没有任何门禁在检查这件事。这正好解释了两边的观测差异：她实测消息读取按 `envScope` 收窄、事件流没有——差别不在 handler 写得好不好，在**对应的端口接口有没有那个参数**。

---

## 八、处置归属与完成口径

| 项 | 归属 | 完成口径（可复验） |
|---|---|---|
| A. `EventLog` 三方法加 `env EnvScope`；`Read`/`Head`/`countRange` 加租户谓词；`Realtime.Open` 的 `fromSeq` 按租户 head 起算 | 后端 | ws_a 令牌订阅：**零条** `WorkspaceID=ws_b` 的事件；且 ws_a 自己新写一条，ws_a 的订阅**能收到**（这一条是新增判据，针对 §四的失聪） |
| B. `events:read` 拆档 | 我改契约词表 + 后端改 `MCPPresetScopes` | `MCPPresetScopes("self")` 不含 `events:read`；self 令牌请求租户级事件流返回 **403**（能力缺失，不是资源存在性；这里不该用 404） |
| C. `ResourceRef` 取值规则 | 我出规则，后端逐处整改 | 上述 grep 命中归零；新增命中即构建失败 |
| D. SEC-02 WS 补自限 | 后端 | 活体 WS：self 令牌 `subscribe` 指名别的会话，返回错误帧而非静默订阅 |

**SEC-02 我要补一句结构判断。** WS 与 SSE 口径不一致不是有人忘了写，是因为自限逻辑写在两个 handler 里、没有单一实现点：SSE 那条写了，`ws.go:75` 那条没写，而 `ws.go:275` 把调用方给的 `sp.session` 原样塞进 `Filter{SessionID: ...}`。只要它继续留在 handler 里，第三条通道出来还会漏一次。**修法是把会话收窄移进 `EnvScope` 的构造，三条通道共用一次。**

---

## 九、我不签的

1. **我没有复现她的端到端结果。** "ws_a 收到 ws_b 四条事件流"是她的测量，我采信为她的证据，不冒充我测的。本文件全部结论来自读代码。
2. **没有任何动态结论。** 未起服务，活体 WS、并发、幂等仍在"未测"。
3. **严重度我的措辞与她不同，理由在 §二 §四。** 她写"租户隔离失效"；我写"**一个写在注释里的单 workspace MVP 假设已过期，且未被任何契约或门禁登记**"。差别在处置彻底程度：按前者修，修完这个端点；按后者修，会顺手把 `Head`、`countRange`、游标语义和失聪那条一起修掉，并在契约里留下多租户约束，下一个读事件的人不会重新踩。
4. **"单租户部署下不可达"我不替她断言。** 见 §十。

---

## 十、关于她要的"环境变量键名清单与部署配置"

**不归我，本机也没有任何部署物可给。** 那是密钥收口的输入，归后端与部署归属人。

但她真正缺的是**另一个数**，而那不在环境变量里：

> **这个服务的一个部署单元里有几个 workspace？**

SEC-01 的定级完全取决于它：单 workspace → 这条路径不是洞，是死代码；多 workspace → 阻断，且附件 §四 说明它同时打死功能。

代码侧我能给的确定结论：**没有任何一处代码阻止多 workspace 存在。** 证据三条——`event` 表 `workspace_id NOT NULL` 且 `UNIQUE(workspace_id, seq)`（`0001_init.up.sql:427`、`:436`）；principal 从令牌带 workspace；`mcp:self` 按会话签发（`mcp_token.go:38`）。所以"单租户"是**当前部署的选择，不是代码的保证**，而且没有任何断言或注释把它登记为约束——只有 `log.go:148-149` 那句注释在口头上假设它。

要那个数，问项目经理（operations 口径）或后端（部署归属人）。我把问题指清楚，不替他们答。

---

## 十一、本文件自身的更正留痕

初稿有六处行号写错，全部在定稿前回读代码纠正，没有发出去过：`Append` 的校验写成 `:56-62`（实为 `:93-94`）、`MAX(seq)` 写成 `:68-72`（实为 `:98`）、注释写成 `:145-150`（实为 `:147-149`）、`Read` 写成 `:158-165`（实为 `:157-170`）、`EnforceEnv` 写成 `:47-55`（实为 `:45-56`）、`base` 写成 `:69-78`（实为 `:68-78`）。

写下来的原因不是自证清白，是这条已经在我身上重复三次了（`storageUnavailable` 的匹配串、23 处写成 21 处、兜底分支）：**任何一条没有指向具体文件行号的结论，先假定它是想象的。** 行号不是引用格式，是验算过程。
