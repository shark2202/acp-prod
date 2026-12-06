# 裁定：Authorizer 缺失必须在构造期报错，不得在运行期放行

测量条件：HEAD `63e9fb0`，2026-12-06 00:03:16 CST。`internal/api/api.go`（`6a150564…`）、
`internal/api/b.go`（`4ae065e5…`）、`internal/app/access.go`（`d129d5c3…`）、`internal/authn-authz/authz.go`（`b15f2a93…`）相对 HEAD 零改动。
`internal/api/c7_plugin_admin_test.go` 为**未跟踪**文件（QA 在用），本文只读未改。
纯静态只读，未启动服务。

## 1. 生产装配是 fail-closed 的，已闭合

| 环节 | 位置 | 结论 |
|---|---|---|
| 唯一服务入口 | `cmd/server/main.go` → `appserver.Run` | `cmd/acp` 是 HTTP 客户端，`cmd/acp-mcp` 是转发桥，都不建 handler |
| 注入点 | `internal/app/access.go` `NewAccess` | `Authorizer: authn.NewScopeAuthorizer()`，无条件 |
| 唯一 Deps 字面构造 | `internal/app/access.go` `depsFor` | 全仓 `api.Deps{` 仅此一处，`Authorizer: a.Authorizer` |
| handler 组装 | `internal/app/access.go` `handlerFor` | `api.NewServer(a.depsFor(rt))` |
| nil 判定 | `internal/api/api.go:399` | `if s.deps.Authorizer == nil { return nil }` |

`NewScopeAuthorizer()` 返回非 nil `*ScopeAuthorizer`（`authz.go:14`），接口因此恒非 nil。
**结论：`api.go:399` 那条 fail-open 分支在生产上走不到。** 与 JWT `sign.go` 那份裸兜底同属一类：
分支存在、当前不可达。

## 2. 但分支本身必须删掉，理由不是生产

`api.go:144` 的 `NewServer` 已经为 `Now`、`MaxBacklog`、`RateWindow` 三个字段设默认值，
唯独对 `Authorizer` 静默接受 nil。这个不对称就是漏洞的形状：**默认值该给的不给，该拒的不拒。**

裁定：`NewServer` 在 `deps.Authorizer == nil` 时必须 panic（或返回 error），
需要放行的测试显式传一个 `allowAll` 实现。

理由，按重要性排序：

1. **它把静默放行变成启动失败。** 一处装配遗漏会在第一个进程中暴露，不会在生产里表现为"某些人权限过大"。
2. **它让测试不能假装覆盖了鉴权。** 当前 `internal/api` 下 9 个构造 `Deps{` 的测试文件，只有
   `c7_plugin_admin_test.go` 接了真 `Authorizer`，其余 8 个跑在 fail-open 上。这 8 个文件里任何
   "某某不能做某事" 的断言都是假绿。构造期报错会强迫作者表态。
3. **删分支比加判断便宜。** 留着一个永不可达的放行分支，下次有人换装配就会踩到，而那时没人记得它。

## 3. 顺带一条：`requireScope` 丢了 ok

`internal/api/b.go:95`：`p, _ := principalFrom(r)`。取不到 principal 时 `p` 是零值，
`WorkspaceID` 与 `EnvironmentID` 均为空，而 `EnforceEnv`（`authz.go:44`）对空值一律放行。

叠加顺序是：principal 缺失 → 零值 Principal → `EnforceEnv` 跳过租户门 → 若 `Authorizer` 又是 nil，
则整条判权链返回 nil。三处单独的"合理"选择串成一个完全放行。

生产上认证中间件无条件执行且 fail-closed，所以这条今天不可达。但修法与上一条同源：
**丢掉 ok 标志本身就是把"取到了"与"没取到"混成一个值。** 建议改为
`p, ok := principalFrom(r); if !ok { 401 }`。

## 4. 给 QA 的一条可复用构造

一个**零 scope** 的 token 是区分"scope 层活着"与"scope 层被旁路"的判别式：

- Authorizer 缺失：scope 层放行，落到 `hasAdmin`，报 `admin:*`
- Authorizer 在位：scope 层拦下，报 `missing scope plugins:write`（`authz.go:36-40`）

同一个 token 在两种装配下报不同的缺失项，所以这一条断言能固定住装配，
比断言"403"强得多，因为 403 在两种装配下都成立。
