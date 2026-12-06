# 覆盖基线裁定与 §13 残余风险复核

测量时刻：2026-12-06 00:0x CST
仓库：`~/hive/acp_prod`，HEAD `63e9fb0`，工作区未清理（多写者）
`contracts/openapi.yaml`：88278 B，sha256 前 16 位 `f7ed763cce838b22`
只读核查，未修改仓库任何文件。

---

## 0. 结论先行

| 问题 | 结论 |
|---|---|
| 越权矩阵的覆盖基线 | **文档 ∪ 实现的并集（136）**，不是 docs 的 111 |
| 「docs/04 的 111 条每条带所需 scope」 | **不成立（第三次）**。13 条有记载，其中 3 条端点不存在；真正存在的 85 条里 75 条零记载 |
| 「openapi 63 个操作」 | **复现不出来**。当前 74，最近 8 个提交区间 67–74，全文搜不到 63 |
| §13 残余第 5 条（Sentinel 出站无 SSRF 校验） | **已关闭**，文档陈旧于代码 |
| §13 残余第 2 条（MCP 传输头注入） | **不成立**，且 `/mcp` 不在主 API server 上 |
| `X-ACP-Source-Environment` 非跨环境写入洞 | **成立**，她的判断正确，补证据如下 |

---

## 1. 三源实测

单位必须分开报，否则这四个数互不相等且都真。

| 源 | 单位 | 数 |
|---|---|---|
| `docs/04-api-contract.md` | 表格里的方法行 | **111** |
| Go 代码 | 注册调用点（`mux.Handle(…"METHOD /path")`） | **110** |
| Go 代码 | 其中 `/v1` 前缀 | **106** |
| Go 代码 | 业务面之外（`/healthz` `/metrics` `/readyz` `/hooks/{key}`） | **4** |
| `contracts/openapi.yaml` | operations（方法+路径） | **74** |
| `contracts/openapi.yaml` | paths | **55** |

集合关系（路径参数归一为 `{p}` 后比对）：

```
docs ∩ code = 85
docs - code = 26   ← 文档空承诺，测它们稳定 404
code - docs = 25   ← 实现未登记，其中 /v1 业务面 21 条
openapi ⊆ code      ← 零幽灵操作；反向 code - openapi = 36
并集 docs ∪ code = 136
```

`openapi ⊆ code` 这一条值得单说：openapi **没有一条是代码里不存在的**，它不是错，它只是只覆盖了 67%。所以「用 openapi 生成类型会丢接口」这个判断成立，而「openapi 里有假端点」这个判断不成立。

**26 条文档空承诺**包含整块 `GET/POST/DELETE /v1/keys`（含 rotate-secret）、`/v1/sender-pools` 四条、`/v1/escalations`、`/v1/channel-bindings`、`GET /v1/approvals` 等。这些路由在代码里零命中。

**25 条实现未登记**里，成族的是：

- `webhooks` 一族 6 条（`/v1/webhooks` 的 GET/POST、`{p}` 的 GET/PATCH/DELETE）
- `bindings` 3 条、`messages` 3 条、`plugins` 7 条、`approvals` 2 条、`escalations` 1 条、`webhook-deliveries` 1 条、`/v1/ws` 1 条
- 业务面之外 4 条

`plugins` 那 7 条含 `start` / `stop` / `upgrade` 三个写操作，是这一片里风险最高的。

**基线裁定**：按 docs 111 做越权矩阵会**攻击 26 条不存在的路由并把 404 读成「被授权拦住了」**，这是假阴性；按 openapi 74 做会**漏掉 36 条**。正确基线是 `docs ∪ code` 的 136 条，别名按 handler 聚合，缺陷按 handler 报一次。

---

## 2. 文档的 scope 记载实况（第三次纠正同一句）

`docs/04-api-contract.md` 共 12 张端点表。只有 §2.1 Agents（表头在 102 行）是四列，带独立 `Scope` 列，7 条。从 114 行起其余十一张表都是三列。

三列表里，说明列内联提到 scope 的只有 6 条：

| 行 | 端点 | scope | 端点是否存在 |
|---|---|---|---|
| 119 | `PATCH /v1/sessions/{session_id}` | `supervision:write` | 存在 |
| 259 | `GET /v1/keys` | `admin:*` | **不存在** |
| 260 | `POST /v1/keys` | `admin:*` | **不存在** |
| 261 | `DELETE /v1/keys/{key_id}` | `admin:*` | **不存在** |
| 262 | `POST /v1/mcp-tokens` | `admin:*` | 存在 |
| 274 | `POST /v1/config/apply` | `config:write` | 存在 |

合计有记载 13 条，**其中真实存在的只有 10 条**。而文档与实现都存在的路由是 85 条。

**所以：85 条真实路由里，75 条（88%）没有任何权威的 scope 记载。** 越权矩阵的判权点必须从代码读（`authorize` / `requireScope` / `requireAdmin` 三处入口），文档的 §1.2 只提供 scope 词汇，不提供端点映射。

`/v1/keys` 三条带 `admin:*` 是会直接误导的：它们看起来是最高危的端点，却根本不存在。任何按文档做的越权矩阵会把这三条排在最前面然后全绿。

---

## 3. §13 残余第 5 条：Sentinel notifier 出站 SSRF ， 已关闭

`internal/notifier/notifier.go`：

- 第 67 行：构造时用 `netpolicy.SafeClient(...)` 包住 client，拨号层与重定向层都受策略约束
- 第 113 行：`netpolicy.CheckURL(ctx, n.opt.CallbackURL, n.opt.AllowPrivate)`，发信前再检一次
- `AllowPrivate` 是 `Option` 字段，**生产装配不设置**（`internal/app/runtime.go:424-427` 只设 `CallbackURL` 与 `Timeout`），零值 false，走严格策略。更硬的一点：全仓没有任何配置项能为这个通道打开 `AllowPrivate`（`EventCallbackAllowPrivate` 与 `SupervisionClassifierAllowPrivate` 都有开关，这一路没有）

`SupervisionCallbackURL` 的来源是进程级配置：`internal/appserver/config.go:126` 的 `-supervision-callback-url` 或环境变量 `ACP_PROD_SUPERVISION_CALLBACK_URL`。装配点 `internal/app/runtime.go:424-427` 的字面量只有 `CallbackURL` 与 `Timeout`，不设 `AllowPrivate`。

**租户可达性：不存在。** 全仓没有任何写路径可影响这个 URL，它只在进程启动时读一次。

**定性：已核，未触发。** `docs/07` §13 第 5 条「出站没做 SSRF 校验」是**文档陈旧**，代码已经做了，而且是双层的（拨号层 + 发信前）。这条应从残余风险清单里撤掉，否则安全侧按文档去修一个已经修好的东西。

---

## 4. §13 残余第 2 条：MCP 传输层头注入 ， 不成立

分三段，每段都独立成立：

**一、`/mcp` 不在主 API server 上。** `internal/api/` 与 `internal/app/` 里对 `/mcp` 零注册。它只由独立进程 `cmd/acp-mcp` 自己的 listener 提供（`cmd/acp-mcp/main.go:64` `Handler: mcptransport.NewHTTPHandler(srv, token)`）。令牌来自 `ACP_PROD_MCP_TOKEN`，回落到 `ACP_PROD_TOKEN`，是运维在启动该进程时给的，不是租户可申请的。

**二、入站面已加固。** `internal/mcp-transport/http.go`：常量时间比较、路径精确匹配、请求体大小上限、方法白名单、拒绝 batch。

**三、出站面无注入点。** `internal/mcp-transport/bridge.go`：

- 请求头全部是常量，唯一的变量是 `Authorization: Bearer <b.token>`，token 来自运维配置
- 路径来自工具目录 `t.Path`，参数用 `url.PathEscape` 转义
- 查询串走 `url.Values.Encode()`
- baseURL 是运维配置的 `ACP_PROD_API_URL`

**定性：已核，未触发。** 唯一会改变这个结论的前提是**有人把 `/mcp` 挂到公开监听器上**并在其上叠加多租户令牌。当前代码里没有这件事，但这是一条应当写进部署约束的禁令，而不是靠代码偶然性防住。

---

## 5. `X-ACP-Source-Environment` ， 她的判断正确

`internal/api/config.go` `handleConfigApply`：

```go
sourceEnvironment, err := configSourceEnvironment(r)   // 来自请求头
...
"source_environment": sourceEnvironment,
"target_environment": p.EnvironmentID,                 // 来自 principal
```

- 写入目标取 `p.EnvironmentID`，来自令牌，**不读该头** → 不是跨环境写入洞
- `configSourceEnvironment` 只做长度（≤128）与字符集校验，缺失或空即记空，不从其它请求状态猜
- 唯一用途是审计事件里的 `source_environment`

她的定性正确：严重度低，风险是审计失真而非越权。**但要把话说得更准一点**：这不只是「来源由被审计方自填」，而是**这条审计字段在合规意义上应当被读作「调用者声称的来源」而不是「观测到的来源」**。建议把字段语义在 `docs/07` 里改成 `claimed_source_environment`，或明确注明为未经核验的自述。改名比加校验便宜，且不会挡住正常的 promotion 流程。

---

## 6. 我自己的一处口径错误

上一轮报「111 个唯一路由字符串，其中 /v1 下 107」时，命令是：

```
grep -rhoE '"..."' internal/ --include=*.go | grep -v _test.go
```

`-h` 已经抹掉文件名，后面那个 `grep -v _test.go` **过滤不掉任何东西**。多算进了一条来自 `internal/api/api_a1_test.go:230` 的 `"GET /v1/ws HTTP/1.1\r\n"`。

按文件名正确过滤后：注册点 **110**，`/v1` 下 **106**，业务面外 **4**。上表用的是修正后的数。

记这条不是为了自我批评，是因为它和今天在 `api-contract` 上判的「用副本断言」是同一类错误：**测量口径本身也要被验一次**。凡是 `grep -h` 之后接的过滤器，都只能过滤内容，不能过滤来源。

---

## 7. 待产品经理回填的一处

「openapi 63 个操作」这个数在本仓复现不出来：

- HEAD `63e9fb0`：74
- 最近 8 个涉及该文件的提交：67、68、68、69、69、70、72、72、74
- `docs/04`、`docs/07`、`contracts/*.md` 全文搜「63」+「操作/operations/端点」：零命中

请给出数 63 时的命令、单位（operations 还是 paths 还是 operationId）与提交号。在这个数对齐之前，任何按它算的覆盖缺口都会算不平。
