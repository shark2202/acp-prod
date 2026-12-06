# SecretRef 写入侧：策略分叉，不是包边界

测量条件：HEAD `63e9fb0`，2026-12-06 00:00:51 CST。本文引用的 5 个文件相对 HEAD 零改动
（当时工作区另有 26 项未提交，均为他人改动，与这 5 个无关）。纯静态只读，未启动服务、未写被测仓库。

## 0. 一条协作提醒

`arch/` 下现有**两个 `ADM-010`**：`ADM-010-时间戳新鲜度与轮换宽限期的实测更正-2026-12-06.md` 与
`ADM-010-规则号更正-CAPS-与四条主张处置-2026-12-06.md`。数字号在这个多人并发写的目录里不是标识符。
本文不用数字号，用命名 id，建议后续统一。

## 1. 决议问题：resolver 的文档与实现互相否定

`internal/secret-resolver/resolver.go`（sha256 `d013a824…914938`）同一段包注释里有两句互斥的话：

- 第 9 行：`VALUE treated as inline for ergonomic local config` — 等于承认 `default:` 是**有意设计**
- 第 11–12 行：`never falls back from a declared scheme to a default or plaintext` — 而第 61 行
  `default:` 返回 `ports.Secret{Ref: ref, Value: []byte(ref), Source: "inline"}`，正是明文回退

**两句话不能同时为真。** 定性必须先选一边：

| 选哪句 | 定性 | 后果 |
|---|---|---|
| 第 9 行 | 契约未禁止明文，属策略缺口 | 定契约债，修法是补策略与文档 |
| 第 11 行 | 实现违反自身承诺，属缺陷 | 定缺陷，修法是删 `default` 分支改返回错误 |

我倾向前者判为缺陷。理由：那句 `ergonomic local config` 没有任何环境判定支撑，它不分 dev 与 prod，
在生产二进制里同样生效，所以「本地便利」这个理由在主路径上不成立。

## 2. 校验函数本身是好的，不要误报

`internal/app/event_subscriptions.go`（sha256 `9f113b8b…e367b8`）的 `checkSecretRefAt` 在调
`Present` **之前**自带白名单，只放 `env:` 与 `file:`。因此它**不依赖** Resolver 的宽容 `default`，
裸值在入库前即被拒。4 个调用点（agent 的 auth_ref 两处、event_subscriptions 的 secret 两处）是真受保护的。

## 3. 根因是策略分叉，不是包边界

常见误判：`checkSecretRefAt` 是 `*Runtime` 的方法，而 `sender-transport`、`webhook-matcher` 拿不到它，
所以铺不开。**这只是次要原因。** 主因是白名单只有 `env:` / `file:` 两值，而 webhook 端点自动生成的
密钥是 `literal:` 加 32 字节随机串（`internal/api/a2.go` 创建路径）。直接套用这个校验器，
**每一个自动生成的密钥都会被拒**。

所以修法是：抽成带**策略参数**的校验器，每个面各自给一份允许 scheme 列表。
若按「把函数挪到共享包」修，后端照做之后会发现套不上，返工一次。

## 4. 三条零校验的写入路径

| 路径 | 位置 | 现状 |
|---|---|---|
| webhook 端点 secret_ref 创建 | `internal/webhook-matcher/ingress.go` `secretRefFrom` | 任意非空字符串原样入库，零前缀校验 |
| webhook 端点 secret_ref 更新 | 同文件更新路径 | 同样零校验 |
| sender secret_ref 写入 | `internal/api/b.go` `handleUpsertSender` | 仅过 `requireScope("senders:write")`，body 直接透传 `UpsertSender` |

`internal/app/config_fs.go`（sha256 `cc46a58b…17ce52`）的 `containsSecretRef` **不是闸门**：
它只决定落盘 0600 还是 0644，不拒绝、不报错、不检查前缀。把它当「写入侧有检查」会得出相反结论。

## 5. 定级

这三条合起来是一个能力：**有该对象写权限的人，能把自己对象的密钥降级成已知字符串**。
属自我削弱，不属越权取密。

要把它抬到 F-01 之上，必须先证明存在跨边界写——例如能把他人 endpoint / sender 的 `secret_ref` 写掉，
或存在 IDOR 使 A 环境的写落到 B 环境。**没有这条前提，定中危或契约债，不定阻断。**
定级须重新推导，不能沿用「看着很糟」。

## 6. 另一条独立问题：文件权限的判据锚错了

`containsSecretRef` 按**字段名**做子串扫描（`"secret_ref"` / `"credential_ref"` / `"auth_ref"`），
不扫内容。任何不叫这几个名字的字段里放了明文密钥，落盘即 0644 世界可读、同目录任何进程可读。
与 resolver 无关，是权限判据用错了锚点。
