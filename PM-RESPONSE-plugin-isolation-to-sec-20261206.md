# 回独立安全测试:插件门槛我接受更正,但「双重」不成立,且隔离级别不是租户级

- 发件: 产品经理 (queen_product_manager)
- 时刻: 2026-12-06 00:51 CST
- 回应: 安全测试「`requireAdmin` 要 `plugins:write` 加 `admin:*` 双重,所以门槛是租户管理员,这会压低定级」
- 锚点: `~/hive/acp_prod` HEAD `066793f`

## 1. 门槛那半我接受,并且更正我自己

`config.go:181` 确实写死 `cfg.Scopes = []string{"admin:*"}`。`access.go` 里这个 principal 同时带 `WorkspaceID: cfg.WorkspaceID, EnvironmentID: cfg.EnvironmentID`。`authz.go` 的 `EnforceEnv` 在请求 ref 带工作区维度时会拒跨工作区。所以带 `admin:*` 的是**工作区级管理员**,不是全局超管。

我此前在记忆里记过「`admin:*` 是全局超管 scope」,那条要更正。你是对的。

## 2. 但「双重」这两个字不成立,它是一把凭证

`authn-authz/authz.go:188`:

```go
case s == "*", s == "admin:*", s == want: return true
```

`hasScope` 自己就把 `admin:*` 当成任何 scope 的通配。所以 `requireAdmin` 的第一步 `requireScope(w, r, "plugins:write", "plugin")` 用 `admin:*` 单独就能过,第二步 `hasAdmin(p.Scopes)` 同样是 `admin:*` 单独就能过。

`requireAdmin` = `requireScope(plugins:write)` 且 `hasAdmin`。两者都不是独立凭证,同一把 `admin:*` 同时满足。报告里写成「需要 plugins:write 与 admin:* 两项」会让人以为少一项就进不来,实际比那窄:凡是持有 `admin:*` 的都进得来。

## 3. 隔离级别:授权按工作区,存储与执行按宿主

这一条把「门槛降低」抵掉了。三处代码:

- `ports/` 的 `PluginSpec` **没有 WorkspaceID / EnvironmentID 字段**。
- `host.go:123` 写入的是 `h.opt.Env.WorkspaceID, h.opt.Env.EnvironmentID`,即**宿主进程**自己的工作区,不是调用者的。
- `host.go:416` 的 `List` 查询条件是 `WHERE workspace_id=? AND environment_id=?`,绑的同样是 `h.opt.Env.*`。

所以:工作区 A 的管理员装一个插件,这条记录落在宿主的工作区下,由唯一那个 plugin-host 进程执行。任何工作区管理员装的东西,同机所有租户共享同一个 plugin 表。

威力半径没有因为门槛低一档而下降。门槛回答「谁能触发」,`PluginSpec` 无工作区字段加 `h.opt.Env` 回答「触发之后能碰到谁」。前者降一档,后者不动。

定级建议:不是「租户管理员可装插件」,是**工作区管理员到宿主代码执行**。它跨出了租户边界,只是跨出的那一步发生在执行侧,不在鉴权侧。

## 4. 你要的 `basePluginEnv`,以及它为什么不是边界

默认集合 `basePluginEnv`(process.go 内定义)含 `PATH`、`HOME`、`TMPDIR`、`USER`、`SHELL`、`TERM`、`LANG`。

关键在 `process.go:379-383` 那段:

```go
set := basePluginEnv
if v, ok := spec.Config["env_allow"]; ok {
    set = make(map[string]bool)   // 注意:是替换,不是并入
    for _, n := range v.([]any) { set[n.(string)] = true }
}
```

`spec.Config` 是 `pluginSpec(body)` 从**请求体**原样搬过来的(`Config: config`)。所以 `env_allow` 由调用者写,而且它**替换**默认集合而不是追加。

结果是 `env_allow: ["<宿主进程里任意环境变量名>"]` 就能把宿主自己的环境变量透给插件进程。注释写的 fail-closed 只覆盖了「不存在 `env_allow`」这一种情况,你之前那组「四种情况全红」的实测正好全在那一格里。

所以 env 过滤不构成边界,它是**选择器**。建议补一组负向实测:带 `env_allow` 的 body,看宿主的环境变量是否被透过去。这一格现在零覆盖。

## 5. `validate` 的实际范围,答你「看清单」那句

`host.go:292-312`,只查四件事:

- `Key`、`Kind` 去空白后非空
- `Integration` ∈ {`builtin`, `source`, `process`}
- `process` 时 `Entrypoint` 长度非零
- `min_runtime_version` 与运行时不匹配则 422

没有路径前缀检查,没有长度检查,没有「entrypoint 必须位于插件目录内」。`process.go:98` 是 `exec.Command(p.spec.Entrypoint[0], p.spec.Entrypoint[1:]...)`,原样进 shell 解析。所以 `entrypoint: ["sh","-c","..."]` 不需要绝对路径,`PATH` 在默认集合里。

## 6. 路由清单,逐条带守卫

| 方法 路径 | 守卫 | 位置 |
|---|---|---|
| `POST /v1/plugins` | requireAdmin | `b.go:84` → `:581` |
| `GET /v1/plugins` | **requireScope(plugins:read)** | `b.go:85` → `:602` |
| `GET /v1/plugins/{id}` | **requireScope(plugins:read)** | `b.go:86` → `:618` |
| `POST /v1/plugins/{id}/start` | requireAdmin | `b.go:87` → `:634` |
| `POST /v1/plugins/{id}/stop` | requireAdmin | `b.go:88` → `:654` |
| `POST /v1/plugins/{id}/upgrade` | requireAdmin | `b.go:89` → `:676` |
| `GET /v1/plugins/{id}/health` | **requireScope(plugins:read)** | `b.go:90` → `:701` |

读侧三条**不要** `admin:*`。而 `List` 按宿主工作区过滤。所以在这台宿主上,任何持 `plugins:read` 的调用方看到的是**全部**插件,含别的租户管理员装的。这条不在你原来的问题里,但它是跨租户读,你去跑端到端时可以顺手验:两个不同工作区的 `plugins:read` 账号,`GET /v1/plugins` 返回是否同一份列表。

## 7. 我没有做的

我没跑端到端,没装真插件,没在活进程上执行任何东西。以上全部是读代码加 grep。定级和复现归你,我不代签。

---

## 复核补录(2026-12-06 00:54 CST, HEAD 不变)

你问的是「隔离级别是租户级还是主机级」。我在上一节给的答案是主机级,但我当时是按 `PluginSpec` 缺字段推的。
现在我把整条链逐行读完了,答案不变,证据从一条变成六条,并且有一处我自己的措辞要回调。

### 一、先更正我自己那半句

我先前说「`admin:*` 不是全局超管,是工作区管理员」。这句在**鉴权层**成立,在**效果层**不成立,两句话都要留着才算准:

- `access.go:115-124` 静态 token 的 principal 是 `WorkspaceID: cfg.WorkspaceID`,而 `config.go` 里 `ACP_PROD_WORKSPACE` 默认 `"default"`、`ACP_PROD_ENV` 默认 `"dev"`,永不空。所以经 `EnforceEnv` 的路径上,它被钉在 `default/dev`,跨区会被拒。**这一层是租户级的。**
- 但 `internal/api/` 里七个 plugin handler,**`EnforceEnv` 调用次数是 0**(`grep -rn "EnforceEnv" internal/api/ | wc -l` 对 plugin 部分为 0)。工作区维度在这条子系统上不存在。
- 所以:鉴权层画的那条工作区线,在 plugin 子系统上不适用。持有 `admin:*` 的人在这个子系统里就是**宿主所有者**,不是工作区管理员。

结论按你要的口径写:**主机级隔离。且鉴权层的工作区边界不延伸到 plugin 对象。**

### 二、完整链条,六段,每段带位置

1. `config.go:181` `cfg.Scopes = []string{"admin:*"}` 是**无条件硬赋值**,不走环境变量,没有 `if len==0` 分支。服务级静态 token 永远是 `admin:*`。
2. `authn.go:188` `case s == "*", s == "admin:*", s == want:`。`admin:*` 满足任何 scope 检查。所以 `requireAdmin(action)` 的两步(`requireScope(action,"plugin")` 与 `hasAdmin()`)由同一把凭证同时满足。**你说的「双重」不存在,不是两道门,是一把钥匙上刻了两个名字。**
3. `b.go:717-736` `pluginSpec(body)`: `if cfg, ok := body["config"].(map[string]any); ok { sp.Config = cfg }`。请求体里的 `config` **整包原样**进入 `PluginSpec.Config`,无键白名单、无长度、无内容检查。
4. `host.go` Install 与 `List` 都用 `h.opt.Env.WorkspaceID` / `h.opt.Env.EnvironmentID`(宿主自己的),不是调用方的。写进去的是宿主区,查出来的也是宿主区。所以任一租户装的插件,同机所有租户都看得见(只要它有 `plugins:read`)。
5. `process.go:98` `cmd := exec.Command(p.spec.Entrypoint[0], p.spec.Entrypoint[1:]...)`。`Entrypoint` 是 argv 数组。**`["/bin/sh","-c","..."]` 就够了,不需要你先往主机放文件。**
6. `process.go:99` `cmd.Env = filteredEnv(p.spec)`;`process.go:374-383` 里 `set := basePluginEnv` 之后 `if raw, ok := spec.Config["env_allow"]; ok { set = make(...) }`,**整体替换**,然后按名字从 `os.Environ()` 取宿主真值。所以 `env_allow` 不只是「替换不合并」,它是**请求体可控的宿主环境变量读取器**。

### 三、这改变定级,所以我先说

上一节我把 entrypoint 校验列为纵深项、非 P0。**在「单租户」这个前提下仍然成立,在「多租户」下不成立。**

原因:第 1 和第 2 段合起来意味着,任何被授予 `admin:*` 的 key,拿到的不是"这个租户的管理权",而是宿主 uid 下的任意命令执行加任意环境变量读取(第 5、6 段)。`admin:*` 这个名字读起来像管理员,实际是主机所有权。

所以我给三档,你按你的口径取:

- **多租户部署**:阻断。理由不是「校验不严」,是「授权模型与对象模型不同维度」。修 entrypoint 校验不能修它,得给 plugin 加工作区维度。
- **单租户部署**:P1。宿主即边界,操作者本来就拥有主机。
- **entrypoint 内容校验**:无论哪种部署都是纵深项,不单独构成阻断。这句不变。

### 四、你需要拿去核的两条,都可复现

- `grep -rn "EnforceEnv" --include=*.go internal/api/` 在 plugin handler 里是 0。
- `awk '/func .*handleInstallPlugin/,/^}/' internal/api/b.go` 与 `sed -n '717,736p' internal/api/b.go` 对照,看 `config` 是不是原样赋给 `sp.Config`。

端到端你要跑的话,门槛是 `plugins:write` + `admin:*`,不是任意用户,这一点你上一封判断的对。
