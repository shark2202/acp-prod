---
type: Spec
title: "信任边界与鉴权模型 v1.0"
tags: [security, trust-boundary, authn, authz]
status: draft
owner: queen_architect
created: 2026-12-05
---

# 信任边界与鉴权模型 v1.0

**这份文件是什么。** 信任边界的架构图替身。它回答三类问题：信任边界在哪里被穿越、
鉴权模型长什么样、凭据怎么流。每一条都标证据位置（文件:行号）。拿不出证据的写
`未定`，不写推断。

**它为什么存在。** 独立安全测试要的是"假设这里安全但拿不出证据"的地方。这份文档
的用途就是把它变成"这里安全，证据在 X 行"或"这里未定"。

**分级口径（沿用安全测试的可达性判据）。**
- **活路径**：远端请求可触发。
- **潜伏路径**：只有构造期或配置错误才触发，正常流量到不了。
- **不可达**：生产二进制里根本没有这条路径。

---

## 一、信任边界穿越点

### T1 进程边界：HTTP 入口是唯一外部输入面

**证据。** `internal/api/api.go:164` `buildHandler()` 只做中间件套壳；路由表在
`api.go:195` `s.routes()`。除 `/hooks/*`（走 HMAC）外，所有路由都在
`withMiddleware` 之内。

**结论。** 外部输入只有一个入口：`withMiddleware` 之后的 HTTP handler。这是收敛点，
也是安全评审该盯的点。

**`未定`。** 我没有穷举确认 `/hooks/*` 是**唯一**在 `withMiddleware` 之外的路由。
我读到的证据是"除 /hooks/* 外全部在中间件内"，但没有做 `routes()` 全表与
`withMiddleware` 包裹范围的正向比对。要关闭这条，需要遍历路由注册，断言
"不在 withMiddleware 内的路由集合 == {/hooks/*}"。

### T2 认证中间件无条件执行

**证据。** `p, err := s.authenticate(r)`，出错即返回，未认证请求到不了 handler。

**结论。** 这解释了为什么 `requireScope` 丢了 `principalFrom` 的 ok 标志没炸：
中间件已经兜住了。**前提是 T1 成立**（所有路由都在中间件内）。T1 的 `未定` 直接
传导到这里：如果有一条路由逃出中间件，这条兜底就不存在。

### T3 Webhook 入口：签名失败即拒

**证据。** `internal/webhook-matcher/ingress.go:631-634`，签名校验失败返回 401，
**从不进入持久化列表**。handler 阻塞等待写 goroutine 的应答，所以是同步的
（不是 202-then-verify，没有"先收下再验证"的窗口）。

**结论。** 这是 fail-closed，方向正确。

**`未定`。** 我没有验证 HMAC 比较是否是常量时间（`hmac.Equal` 还是 `==`）。
非常量时间的比较是时序侧信道。这条要单独确认。

### T4 出站：kind 是闭合集合

**证据。** `internal/.../host.go:221-231`，五种出站 kind 的闭合集合；非法 kind
返回 **422**，不静默丢弃。`0001_init.up.sql:348` `UNIQUE (channel_id, target)`。
有序有界队列，溢出丢最旧并发 seq-gap 事件。

**结论。** 出站受控，且丢弃是可观测的（seq-gap 事件），不是静默的。

---

## 二、鉴权模型

### A1 单一认证源

**证据。** 认证只在 `s.authenticate()` 一处发生。双传输：浏览器 `__Host-sid`
httpOnly cookie，非浏览器 `bearer`。

**结论。** 只有一个认证入口，没有第二条并行路径。这是"单一认证源"的落地。

### A2 四处 fail-open（同一个条件的四种写法）

这四处都因为"没配就放行"，是同一个错误的四种表现：

| 位置 | 代码 | 极性 |
|---|---|---|
| `Authorize` | 空 action 名 → `return nil` | fail-open |
| `hasScope` | `want == ""` → `return true` | fail-open |
| `authorizeP` | `s.deps.Authorizer == nil` → `return nil` | fail-open |
| `EnforceEnv` | `workspaceID != "" && p.WorkspaceID != ""` 短路 | fail-open |

**结论。** 整条鉴权链的兜底是"放行"。**但这四处的可达性不同**，必须分开说：
- `authorizeP` / `Authorize` 的空值分支：正常请求带非空 action 名，**潜伏路径**。
- `hasScope` 的 `want == ""`：**潜伏路径**，正常 scope 检查传非空。
- `EnforceEnv` 的空 workspace 短路：**活路径，唯一真正危险的一条**，见 A3。

**修法（不放 authz 里）。** 在 `EnforceEnv` 补空值判断是让每个使用点重复前提。
正确位置是构造期：`NewAccess` 见到空 `WorkspaceID` 返回 error，服务起不来。
起不来的服务没人投诉，起了但不隔离的会。

### A3 空 WorkspaceID 是唯一活路径

**证据链。**
1. `internal/appserver/config.go:97`：`cfg.Workspace` 默认 `"default"`，取自
   `envOr(getenv, "ACP_PROD_WORKSPACE", "default")`。
2. `config.go:283` `envOr`：`if v := getenv(key); v != ""`，环境变量未设和设成空
   字符串走同一分支，回落到 `"default"`。
3. 但 flag 层不同：`fs.StringVar(&cfg.Workspace, "workspace", ...)` 的默认值只在
   不传该 flag 时生效，传 `--workspace ""` 就绕过 `envOr`。
4. `fs.Parse` 后的校验段只管三样：protocol version、event buffer、agent env JSON。
   **`cfg.Workspace` 和 `cfg.Environment` 没有任何一处拒绝空值。**
5. `NewAccess`（`internal/app/access.go:96`）只给 `ObjectRoot` 兜默认值，
   `WorkspaceID` 原样抄进 `Principal`。
6. 这个 token 带硬编码 `admin:*`（`config.go`），`EnforceEnv` 空值短路，
   租户隔离对该 token 整体失效。

**可达性。** **潜伏路径**：远端请求造不出空值，只有启动命令行显式写空才行。

**更值得记的现象（架构级，不是单点）。** 同一个空配置，接入层得到
`WorkspaceID: ""`，运行时内核在 `internal/app/runtime.go:479` 兜底成
`ws := cfg.WorkspaceID; if ws == "" { ws = "default" }`。**一个概念、两处兜底、
两个答案。** 这不是某处判断错，是这个值缺少唯一定义点。

**`未定`（两条，别当结论）。**
- `cfg.Keys` 多密钥路径同样不校验空 `WorkspaceID`，但服务二进制根本不填 `Keys`，
  **不可达**，属潜伏，将来接 `Keys` 要顺手加校验。
- 改构造期拒绝后，线上有没有正在以空 workspace 运行的实例，**我没扫部署配置，
  只查了代码**。这条不先确认，改了可能让正在跑的服务起不来。

### A4 403 vs 404 是策略，不是实现

**结论。** 跨租户读统一回 404，因为 403 泄露资源存在性。这是契约层决策，见
ADM-002 B1。

---

## 三、凭据流向

### C1 密钥解析：default 分支是活的

**证据。** `secret/resolver.go` `Resolver.Resolve` 的 `default` 分支把裸值当明文
密钥返回。这是**活路径**：生产 `runtime.go` 总是注入 `Secrets`。

**结论。** 这是本次审计里**单独一条修复价值最高**的缺陷，高于四个 fail-open 之和。
因为它不需要任何前置条件，裸值直接当密钥用。

### C2 `sign.go` 的 default 是不可达的

**证据。** `internal/.../secret.go` / `sign.go` 的 `secret()` 解析器，`default`
分支把 ref 字符串本身当密钥（缺 `env:` 前缀 ⇒ 字面量 `"WEBHOOK_SECRET"` 成为
HMAC 密钥，签名校验仍然通过）。

**可达性。** **不可达**：生产 `runtime.go` 总是注入 `Secrets`，`sign.go` 的 default
到不了。这是潜伏缺陷，不是活洞。

**结论。** 修的时候顺手加 `env:` 前缀校验，但优先级低于 C1。

### C3 密钥轮换：双钥并行，顺序不可反

**结论。** 轮换必须先上新钥、宽限期内双钥并行验证，再撤旧钥。**反转顺序比不修更糟**：
先撤旧钥会让所有现存签名立即失效。

**`未定`。** 现有部署的轮换状态、是否已在双钥并行期，我没查。

### C4 主密钥与凭据不落盘明文

**`未定`。** 我读了代码里的解析路径，没有审计 `~/.hive` 或部署目录里的实际
凭据文件权限与内容。这一条要安全测试在目标机上直接看，我给不了。

---

## 附：本文件没覆盖的

- 具体的威胁建模（攻击树、STRIDE 分解）：本文件给的是边界和证据位置，是威胁建模
  的输入，不是替代。
- 依赖与供应链：见另一份清单。
- 性能与容量：不属安全边界。

**待关闭清单（按修复价值排序）：**
1. C1 `secret/resolver.go` default 分支（活路径，无需前置条件）
2. A3 构造期拒绝空 WorkspaceID（活路径的根因）
3. T3 HMAC 比较是否常量时间（`未定`）
4. T1 路由全表比对（`未定`，阻塞 T2 的结论强度）
5. C3 轮换状态、C4 凭据落盘（`未定`，需目标机）
