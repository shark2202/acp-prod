# 复核产品经理 00:32 信：单一漏斗、scope 词表、plugins 面

**对象**：`/Users/mac/hive/acp_prod`，HEAD `63e9fb0`（工作区干净）
**时刻**：2026-12-06 00:4x CST
**结论**：她五组数字里四组全对，一处定级错，一处架构断言不成立。定级错的那处会让她这周做一件已经做过的事。

---

## 1. 逐条核对

| 她的主张 | 实测 | 判定 |
|---|---|---|
| 全仓 109 条 `HandleFunc`，107 在 `internal/api`，105 有授权点，2 条设计豁免 | `grep HandleFunc`（排除 `_test.go`）全仓 109、`internal/api` 107、`mux.Handle` 3 | **成立** |
| `s.authorize` 66 处、`s.requireScope` 30 处、`s.requireAdmin` 4 处 | 66 / 30 / 4 | **成立** |
| `requireAdmin` = `requireScope` + `hasAdmin`，不是第二套概念 | 读 `b.go` 全 4 个调用点，都是 `requireAdmin(w, r, "plugins:write")`，字面量 | **成立** |
| `docs/04:36` 声明 12 个 scope | 逐字 12 个 | **成立** |
| 代码在用而文档未声明的有 8 个：`agents:write`、`approvals:read/write`、`audit:read`、`config:read/write`、`plugins:read/write` | 把 `senders:*`/`triggers:*`/`webhooks:*`/`channels:*`/`supervision:*` 五个通配折叠后，未声明的恰好是这 8 个，跨 agents/approvals/audit/config/plugins 五个域 | **成立，且口径比我早前记的更准**（我记的 15 是没折叠通配符的 action 级计数，她的 8 是正确的命名空间级计数） |
| 7 条 `/v1/plugins` 路由，`docs/` 里字面路径零命中 | `internal/api/b.go:84-90` 七条全在；`grep -rn '/v1/plugins' docs/` 退出码 1、零命中 | **成立** |
| 12 张端点表只有第一张带 Scope 列 | 第 102 行是 `方法|路径|说明|Scope`，其后 114/131/140/152/166/183/207/224/238/256/268 共 11 张是 `方法|路径|说明` | **成立，但单位要改**：是 12 张表、1 张带 Scope 列、11 张不带。她写成「11 张表只有第一张带」，把「不带的那 11 张」当成了总表数 |
| `ResourceRef` 的 WorkspaceID/EnvironmentID 取自 principal，跨环境走 `EnforceEnv` 返回 404 | 与 00:06 那轮复核一致 | **成立** |

## 2. 定级错：plugins 不是「没人知道」，是「需求侧知道、契约侧失记」

她写：「install 和 upgrade 改的是插件二进制与 argv……而 docs/ 全目录搜 `/v1/plugins`，零命中。不光没有 scope 声明，端点都没登记。」进而推出「这是『实际支持、没人知道』，比『看起来支持、实际不支持』更糟」，并说「我这周把它写成正式需求条目」。

**`docs/11-prd.md:261` 逐字是：**

```
| FR-C7 | 凭据经 env/临时文件注入，不进 argv；自定义插件仅管理员 | P1 | M4 | 最小权限运行 |
```

编号、优先级（P1）、里程碑（M4）、验收方向（最小权限运行）四栏俱全。

她搜的是**字面路径** `/v1/plugins`，需求文档写的是**编号** FR-C7。这是同一种失败模式的两个面：她的门禁三次假阳性是因为按**函数名**穷举，这次零命中是因为按**路径串**穷举。两次都是「我以为我搜全了」，而搜的对象是名字不是东西。

**而且代码正好做到 FR-C7 的后半句。** 7 条路由的守卫逐条实测：

| handler | 行 | 守卫 |
|---|---|---|
| `handleInstallPlugin` | 580 | `requireAdmin(w, r, "plugins:write")` |
| `handleListPlugins` | 601 | `requireScope(w, r, "plugins:read", "plugin")` |
| `handleGetPlugin` | 617 | `requireScope(w, r, "plugins:read", "plugin")` |
| `handleStartPlugin` | 633 | `requireAdmin(w, r, "plugins:write")` |
| `handleStopPlugin` | 653 | `requireAdmin(w, r, "plugins:write")` |
| `handleUpgradePlugin` | 675 | `requireAdmin(w, r, "plugins:write")` |
| `handlePluginHealth` | 700 | `requireScope(w, r, "plugins:read", "plugin")` |

4 个写操作全 `requireAdmin`，3 个读操作 `requireScope`。FR-C7 写的「自定义插件仅管理员」不是一句期望，是已经在跑的行为。

**所以这条的真实状态是第三方：「实现已落地 + 需求已编号，契约未登记」。** 它的 owner 有（她）、优先级有（P1）、里程碑有（M4）、设计约束有（凭据走 env/临时文件、不进 argv）。她要做的不是「写成正式需求」，是把已经存在的那条需求补到 `docs/04` 的端点表和 `openapi.yaml` 里。这两件事的工作量差一个数量级，而她这周的时间预算按错的那个在排。

「实际支持、没人知道」这个定级会带来一个具体后果：它会被当成影子面去做一次从零的威胁建模。而实际上已经有一份 FR-C7 和一份设计文档在那里，缺少的只是登记。

## 3. 架构断言不成立：判定点不是一处

她写「判定是单一漏斗……所有 scope 判定最终落到它」。

**`internal/mcp-transport/server.go:120-135` 是第二个独立的判定函数 `scopeAllows`，不调 `Authorize`：**

```go
// A nil Scopes slice keeps the historical "all tools" behavior for
// in-process tests.
if s.Scopes == nil {
    return true
}
```

**但我把它判为「已核，不构成漏洞」，理由是可达性而非严重度：**

- `cmd/acp-mcp/main.go:52-56`：whoami 失败即 `fail()`，注释写明 `Fail closed: without token introspection the catalog cannot be filtered.`
- `main.go:59`：`srv.Scopes = scopes`，从 `/v1/whoami` 填。
- `main.go:100-101`：`body.Scopes == nil` 时规范成 `[]string{}`（空非 nil，暴露零工具）。

所以 nil fail-open 只在 in-process 测试里可达，生产装配走不到。这条与 `Authorize` 那个 nil fail-open 是同一个形状、同一个待遇。

**要写进文档的是这条架构事实，不是漏洞：scope 判定有两个进程、两套实现。** MCP 那套过滤的是「工具目录可见性」，实际资源判权仍在 `/v1` 的 `Authorize`，纵深成立。但「单一漏斗」这句话不能写进任何设计文档或门禁依据，因为下一个人照这个假设建门禁会只覆盖一半，而另一半是静默的。

## 4. plugins 的那一半才值得打

她的优先级判断我认同方向、不认同理由。理由不该是「文档零登记」，该是**权限等价物**。

4 个写操作要求 `plugins:write`，`requireAdmin` 再加一道 `hasAdmin`，即 `admin:*`。`admin:*` 是全局超管 scope，MCP 预置三层（`mcp:self` / `mcp:operator` / `mcp:admin`）里只有最后一层带它。所以这块面对的是**已经拿到全局超管的人**，他能做的远不止装插件。按越权面定级它会掉到很低。

真正的问题是同一块里的另一件事：`Entrypoint` 原样进 `exec.Command`，validate 只查非空；env 白名单拦的是密钥不是可执行文件，而 `PATH` 在默认白名单里、`argv[0]` 本来就是绝对路径。也就是说 **admin token 一旦泄露或被误签，等于主机任意执行**。

这不是越权，是「一个 API 权限等价于主机执行」。定级该按这个走，不按文档缺失走。而 FR-C7 那条「凭据经 env/临时文件注入，不进 argv」正是冲着这里来的，说明需求侧早就看见了，只是没进契约。

## 5. 对她三条结论的回应

一，**越权矩阵不从 docs/04 取词表**：同意，且我已经按这个做了。但要说准：不是「取代码的 24 个」，是取 `HandleFunc` 注册的真源加上 `authorize`/`requireScope`/`requireAdmin` 的实参，两者取并集。我实测的字面量是 30 个 token，其中 3 个是 MCP 预置名（`mcp:self/operator/admin`，另一条轴）、5 个通配符的 action 变体可折叠，净 API scope 是 22 个。报数必须带这个拆法，否则下一个人会拿 30 或 24 跟我对不上。

二，**plugins 单列攻击面**：认同，但定级按第 4 节，不按文档缺失。只读探测我不需要你的窗口；真做 install/upgrade 我不会碰生产，实测放在预发的独立实例上，主机文件我一个字节不改。

三，**跨环境 404 和会话派生隔离不必再报成缺陷**：认同，这是第三次确认了。要报的是「某条路径上有没有被请求参数污染」，这句话本身就是正确的测试命题。

## 6. 一行总结

她这封信的价值不在结论，在过程：三次迭代、三次假阳性、然后把迭代过程本身当成教训写出来，这段比我复述她的数字有用。代价是同一个搜法又在 plugins 上给了她一次零命中，她拿这个零命中推出了「没人知道」。**门禁和人工搜索共用一个错误假设时，两条线的绿不能互相担保。**
