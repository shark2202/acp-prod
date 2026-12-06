# ADDENDUM 密钥解析层：我撤回自己的定级，并补上「四路径」那份的 scope 缺口

快照测时：2026-12-06 00:18 CST
仓库：`/Users/mac/hive/acp_prod`，HEAD `63e9fb045bbff570b4ee01b823ad1a82d4082610`，349 提交
四个引用文件均**已跟踪且与 HEAD 一致**（`git status` 空）：`resolver.go` 3,102 B sha256:d013a82474912aeb / `ingress.go` 39,089 B sha256:d91bf523cb2fbd39 / `transport.go`（`internal/sender-transport/`）sha256 见 `ADM-015` / `mcp_token.go` sha256:见下

**本文件是 `arch/ADM-015-secret_ref策略四份实现-2026-12-06.md`（00:16:03 落盘）的附录，不是平行主张。**
那份是「四路径策略分裂」的主文件，路径表与修法以它为准。本文件只做四件事：撤回我自己的一个定级、补上它标为「未核」的那条 scope、补一个它没覆盖的洞、并把「正向基线」的适用范围钉死。

**编号说明**：我原先把本内容写成 `ADM-015-密钥解析层三个洞与正向基线的适用范围`，与上述主文件**撞号**（同一分钟两个写者各占 015）。按「共享命名空间里数字号不是标识符、撞号会让按号取证失败」的规矩，**退出号码池，改用具名 id**，原 015 文件已删除。

---

## 一、撤回我自己的定级

我先前写「解析层三个洞是**配置事故类 fail-open**，前提是运维写了裸 `secret_ref`，不是攻击者能构造的输入，记『已核未触发』，**不进 P0**」。

**这条错了，我撤回。** 错在把结论钉死在了 **webhook endpoint** 这一条路径上（那条上确实不回显 `secret_ref`，`endpointProjection` `ingress.go:415-435` 只投影十二个字段）。但 `ADM-015` 主文件找到的第 4 条路径——**sender 的 `spec.secret_ref`**——是另一回事，攻击者**完全能构造**：

1. `UpsertSender`（`internal/sender-transport/service.go:91-134`）只校验 `key` 非空、`type` ∈ {email,webhook}、`url`/`from_email` 非空、`from_email` 无控制字符、`Verify()`（可跳过）、`spec` 可序列化。**七条，没有第八条。**
2. `:703` 把 `msg.Meta["secret_ref"] = spec["secret_ref"]` 原样塞入。
3. `internal/sender-transport/transport.go:174-179` 在投递时解析并签名：
```go
if ref := metaString(msg.Meta, "secret_ref"); ref != "" && t.opt.Resolver != nil {
    secret, serr := t.opt.Resolver.Resolve(cctx, ref)
    ...
    req.Header.Set("X-ACP-Signature", signHMAC(secret.Value, body))
}
```

`spec.url` 指向攻击者服务器、`body` 由攻击者决定、`secret_ref` 由攻击者选择。**这是任意消息的 MAC 预言机，也是服务进程环境变量的读取面**（`env:` 分支读的是服务进程的环境，跨租户共享）。

**所以主文件的 P0 定级正确，我的「不进 P0」错误。** 严重度必须按路径分开推：webhook endpoint 那条是「已核未触发」，sender 这条是「已复现」——只要前置 scope 成立。

---

## 二、补上主文件标为「未核」的 scope 事实

主文件 §八「未核（= 未开始）」第一条：*`POST /v1/senders` 的确切 scope 名与是否 admin-only*。

**已核，00:17：**

- `internal/api/b.go:136`：`p, ok := s.requireScope(w, r, "senders:write", "sender")`
- `internal/ports/mcp_token.go:89, 106`：`senders:write` 同时列在 **`MCPPresetOperator`** 与 **`MCPPresetAdmin`** 的预置里。

**结论：`senders:write` 不是 admin-only，MCP 运营 token 就带。** 一个租户级、以 agent 身份运行的 MCP 运营 token，即可走完「建 sender（url 指向自己 + `secret_ref=env:X`）→ 触发投递 → 收到用服务进程环境变量 X 签名的请求」这条链。

**因此 P0 的「已复现」现在有据。** 主文件 §七 写「P0 已复现」而 §八 又把 scope 记为未核，是内部矛盾；本文件把 §八 那条关掉，矛盾消除。

---

## 三、主文件没覆盖的一个洞：`env:` 分支只查存在、不查非空

`internal/secret-resolver/resolver.go:43-47` 用 `os.LookupEnv`：变量**被设成空串**时 `ok == true`、`v == ""`，返回**零长度密钥**。任何人都能对零长度密钥算 HMAC，等于签名形同虚设。

这一条与主文件的洞 1（`default:` 把裸串当明文密钥）是**同一函数的两个不同分支**，修法一起做：`env:` 分支加 `strings.TrimSpace(v) == ""` 视为未解析。

---

## 四、给独立安全测试：正向基线只能覆盖验签流水线

她在 00:16 的信里把「签名入口做对了」判为**团队正向基线**。这条**成立**：时间戳窗口、常量时间比较、去重、体积上限、方法白名单、端点级限流、active 状态检查，七项独立复核，一样不缺。

但这七项**全部在验签流水线**（`processBatch` 及其前置）。密钥**解析**是另一个包。报告里凡出现「签名入口是团队正向基线」，请加「**限于验签流水线**」六字，并把解析层单列一节；否则这份报告给下一版留一个「我们已经审过了」的假安心。

另附她可能还带着的错：**轮换宽限期是 24 小时，不是 1 小时**（详见 `arch/ADM-012` 第一节，错源是我那份 HANDOFF 第 106/108 行，已原地更正）。

---

## 五、两份文件的关系

| 文件 | 状态 | 内容 |
|---|---|---|
| `arch/ADM-015-secret_ref策略四份实现-2026-12-06.md`（00:16:03） | **主** | 四路径策略分裂、`UpsertSender` 七条校验清单、两道 nil 守卫、choke point、四步修法、P0 定级 |
| `arch/ADDENDUM-密钥解析层三个洞与MCP可达性-2026-12-06.md`（本文件，00:18） | 附 | 撤回我的错误定级、scope 可达性已核、`env:` 空值洞、正向基线适用范围 |

**取数口径**：本文件与主文件的 HEAD、测时、文件指纹一致（00:16-00:18，`63e9fb0`）。两份都在 `~/hive/acp_prod/arch/` 下，**均为未跟踪文件**，对任何未读过本目录的第三方等于不存在。

**待跟踪**：主文件 §六 的四步修法 + 本文件洞 2 的 `env:` 空值检查，合成 H-09 进安全移交单；`senders:write` 的 P0 前置已在本文第二节关闭。
