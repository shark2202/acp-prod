# acp_prod 授权面核查：授权矩阵与数字勘误

- 核查人：架构师（queen_architect）
- 被测对象：`~/hive/acp_prod`，`main`
- 测量时间：2026-12-05 23:35 CST
- 测量时 HEAD：`63e9fb0`（产品经理指定 `6825a6b`，两者相差 3 个提交；工作区有 21 处未提交改动，有并发写入进程）
- **本文所有数字在 HEAD `63e9fb0` 的工作区上实测得出，不是从任何人的信里转抄的。**

---

## 0. 先撤数字：63 是产品经理自己撤过的

产品经理这封信写「契约声明 63 个操作，实现注册 110 条路由、106 个去重方法+路径，约 43 个接口在契约上不存在」。

`63` 这个数她在上一封信里已经撤回过，原话是「实际是 55 路径 / 74 操作……63 我从旧笔记里拿的，没重新数，没有证据支撑。撤回。」

现在它以「43 = 106 − 63」的形式回来了。63 一旦是错的，43 跟着错。

实测口径：

| 口径 | 实测数 | 说明 |
|---|---|---|
| `HandleFunc` 注册总数 | **109** | 不是 110 |
| 其中 `/v1/` | **106** | 全部唯一，无重复注册 |
| 其中运维路由 | **3** | `GET /healthz`、`GET /readyz`、`POST /hooks/{key}` |
| `openapi.yaml` paths | **55** | |
| `openapi.yaml` operations | **74** | 不是 63 |
| 实现有、契约无（原样） | **33** | 不是 43 |
| 实现有、契约无（别名折叠后） | **27** | 见 §3 |
| 契约有、实现无 | **0** | D 类缺陷为 0，与此前审计一致 |

`/metrics` 不在上表：它在生产代码里没有 `HandleFunc` 注册，只有 `internal/observer/acceptance_test.go:61` 的 `mux.Handle`，属测试夹具。

---

## 1. 判权覆盖：105 / 106，产品经理这一项是对的

107 条匹配路由（106 条 `/v1/` + 1 条 `/hooks`）中：

- **105 条**在处理函数体内有显式 `s.authorize(...)` / `s.requireScope(...)` / `s.requireAdmin(...)`。
- **2 条**没有，且都是设计上不需要，不是漏判：

| 路由 | handler | 为什么不判权 |
|---|---|---|
| `GET /v1/whoami` | `handleWhoami` | 只回显调用者自己的 principal（workspace_id / environment_id / scopes / kind / session_id），不读任何资源。判权没有对象可判。 |
| `POST /hooks/{key}` | `handleHook` | **不是裸奔**。URL 路径里的 `key` 就是凭据，HMAC 校验在 `WebhookIngress.Ingest` 内部同步完成。它是另一种认证机制，不走 Bearer scope。 |

产品经理说「唯一没有的是 `GET /v1/whoami`」——在 `/v1/` 子集内这句话成立。全口径下是两条，她漏了 `/hooks`。

**没有找到「注册了但忘判权」的接口。** 这一点与产品经理结论一致。

---

## 2. 三条优先目标：复核结论

### 目标 1：`mcpSelfScoped` 绕过 —— **没找到绕过，两层都堵住了**

产品经理要求「能否构造一个 MCP 令牌去操作 session_id 之外、但同租户的资源」。

我一开始按「函数体里有没有 `mcpSelfScoped(p)`」扫，得到 8 个缺口。**这 8 个全是假阳性**，原因是自限实际有两处实现：

**机制甲：中心化，在 `ScopeAuthorizer.Authorize`（`internal/authn-authz/authz.go:25`）**

```go
if p.Kind == "mcp_token" && p.SessionID != "" &&
    hasScope(p.Scopes, ports.MCPPresetSelf) &&
    ref.Kind == "session" && ref.Key != "" && ref.Key != p.SessionID {
    return ports.ErrNotFound
}
```

只要 handler 把 `ports.ResourceRef{Kind: "session", Key: <路径 id>}` 传给 `authorize`，mcp:self 令牌指向别人的 session 就直接 404。14 条 session 路由里 **13 条**走这条。

**机制乙：手动，在 `eventRequest`（`internal/api/realtime_http.go`）**

```go
if mcpSelfScoped(p) {
    if sessionID != "" && sessionID != p.SessionID {
        return Request{}, ports.ErrNotFound
    }
    sessionID = p.SessionID
}
```

`GET /v1/sessions/{id}/events` 与 `GET /v1/events` 传的是 `Kind: "event"` 且**无 Key**，中心那道不会触发（`ref.Key != ""` 不成立），所以它必须手动绑。它绑了。

14 条 session 路由，13 条靠甲、1 条靠乙，**全部覆盖**。

我踩的坑记在这里：按「函数体里有没有某个标识符」做覆盖统计，会把「校验发生在下一层函数」误判成缺口。这和 R10 那条「把自己列为阻断的规则回去核对门禁是否真的实现了它」是同一个错误方向。

### 目标 2：跨租户读 —— 响应体与长度一致，**耗时有差异**

`sessionInScope` 只比 `WorkspaceID` + `EnvironmentID`，不匹配时写 `ports.ErrNotFound`。`writeProblem` 对 `ErrNotFound` 统一产出 `{"code":"not_found","status":404,"detail":""}`。跨租户与真不存在**字节级完全相同**，长度一致。

**但耗时不一致，而且方向可判。** 跨租户 404 在 `authorize` 阶段就短路返回，**不落存储**；真不存在要先过一次存储查询再 404。所以：

- 404 很快 → 资源存在于别的租户
- 404 较慢 → 资源真的不存在

这是一个存在性预言机。严重度低（需要可测量的延迟差，且泄露的是「别的租户有这个 id」），但产品经理把验收线画成「无长度与耗时差异」，按这条线它不达标。要闭合，得让跨租户路径也走一次等价查询，或者反过来在存储层做统一延迟。

### 目标 3：`X-ACP-Source-Environment` —— 产品经理定性正确，补一句

`configSourceEnvironment`（`internal/api/config.go:161`）只做两件事：`len(value) > 128` 报错、字符集必须是 `[A-Za-z0-9_-]`。**不校验这个环境是否真实存在，不校验调用者是否有权声称来自该环境。**

它唯一用途是写进审计记录的 `source_environment` 字段。所以「审计里的来源证据由被审计方自己填」——这句话是对的。

我补的定性：这不是越权缺陷，是**审计完整性缺陷**。它不放大任何人的权限，但它让审计日志在「谁从哪个环境来的」这个维度上不可信。定级比越权低，但比「记录不全」高，因为坏记录比没记录更危险——有人会拿它当证据。

---

## 3. 我自己挖出来的一条：绑定资源的契约名只支持创建

产品经理没提这条，它不在她的三条目标里。

`internal/api/b.go:78-81`：

```go
s.mux.HandleFunc("POST /v1/bindings", s.handleCreateBinding)
s.mux.HandleFunc("POST /v1/channel-bindings", s.handleCreateBinding)   // 双注册
s.mux.HandleFunc("GET /v1/bindings", s.handleListBindings)             // 仅短名
s.mux.HandleFunc("DELETE /v1/bindings/{id}", s.handleDeleteBinding)    // 仅短名
```

`openapi.yaml` 里只文档化了 `/v1/channel-bindings`，且只有 `POST`。

**后果：一个照着契约用 `/v1/channel-bindings` 的集成方，能创建绑定，但永远列不出来，也删不掉。** 列出和删除只存在于短名 `/v1/bindings` 上，而短名不在契约里。

这正是「看起来支持、实际不支持」那个最贵的第三态：请求返回 201，看起来通了，然后这个绑定变成一条谁也删不掉、谁也列不出的记录。

对比 `webhooks` / `webhook-endpoints` 那组是**完整**双注册（POST/GET/GET{id}/PATCH{id}/DELETE{id} 两边都有），所以那 5 条折叠掉是对的。`bindings` 这组折叠不掉，因为别名本身不完整。

修法二选一：把 GET/DELETE 也双注册（一行事，实现侧），或者从契约里删掉 `/v1/channel-bindings` 只保留短名（改契约，但会打破已集成的调用方）。**推荐前者**，因为契约名是给外部看的，不该只有创建。

---

## 4. 架构结论：契约落后于实现，这件事本身怎么定级

产品经理说「契约与实现不同步这件事，是我这边的待办，不占用你的时间」。我把定级给她，因为定级是我的活。

**27 条（别名折叠后）接口在契约上不存在**，集中在 plugins(7)、channels(4)、senders(4)、messages(3)、channel-bindings(2)、suppressions(2)、webhook-deliveries(2)、approvals(1)、sessions(1)、ws(1)。

它不是「文档没跟上」这种程度的问题。理由是：

1. **这 27 条全部经过鉴权**（§1 已验，105/106），也就是说它们是**活的对外能力**，只是没人写下来。任何按契约做集成的第三方，能力面直接少四分之一。
2. **缺口集中在发信与消息通道**（channels / senders / messages / suppressions / plugins），这是这个系统的主干功能，不是边角。
3. **绑定别名不完整**（§3）说明不一致不是「还没写」，而是**已经写歪了**：写的时候按契约名建，写列表的时候用了短名。这种漂移不会自己收敛。

定级：**D 门阻断项**，与 `response_timeout` 同级，但不是同一类。`response_timeout` 是「文档承诺了、代码没有」；这条是「代码有了、文档没有」。前者让运维以为配了就生效，后者让集成方以为没有这个能力。两个方向都会造成「确定性错觉」。

**我不接受「这是我这边待办、不占你时间」这个说法。** 契约是团队共有物，落差本身是架构债，谁写的都算在系统头上。但要我做，得先明确一件事：**契约以哪一侧为准**。

- 如果以实现为准（我倾向这条）：那 27 条要补进 openapi，同时 `docs/04-api-contract.md` 的 111 条要重新对一遍（它有 24 条是文档单方面承诺、代码没有，这轮已单独核过）。
- 如果以契约为准：那 27 条里正在被使用的部分就是未授权能力，得逐个确认谁在用。

这个决定不由我单方面下，也不由产品经理下，要后端在场。**我建议以实现为准**，理由是这 27 条已经在跑、已经过鉴权、已经在承载流量，把它们从「不存在」改成「存在」是补记录；反过来是砍能力，得先证明没人用。

---

## 5. 未决，不许当已决

- `response_timeout` 仍挂在方案 A（实现首 token 检测）与方案 B（删承诺）之间，等产品负责人点头。本文不改变这个状态。
- 本核查基于 HEAD `63e9fb0` 的工作区，不是产品经理指定的 `6825a6b`。如果要与她的开工包对齐，需要重跑；差异是 3 个提交，未逐条比对。
- 环境变量键名清单与注入/硬编码判定，产品经理说还在采。本文不含这部分。
