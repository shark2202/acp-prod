# R-2026-12-05-01 密钥引用裸值的可达性裁定

状态：待后端实施 / 待安全复验
依据 commit：6825a6b3
裁定人：架构

## 事实

`secret.Resolver.Resolve` 的 `default:` 分支把不含前缀的 ref 本身当作密钥值返回：

    return ports.Secret{Ref: ref, Value: []byte(ref), Source: "inline"}

三个消费方，可达性不同：

| 消费方 | 写入侧校验 | 结论 |
|---|---|---|
| `internal/app/event_subscriptions.go:221` / `checkSecretRefAt` | 有。拒绝裸 ref，且要求 `Resolver.Present` 可解析 | 不可达 |
| `internal/app/agent_admin.go:79/165` (auth_ref) | 有，同上 | 不可达 |
| `config_apply.go` 的 `senders.json` 应用路径 | **无** | **可达** |

`internal/webhook-matcher/sign.go` 的 `default` 分支：生产不可达。`internal/app/runtime.go:414`
无条件注入 `Secrets: secrets`，`ingress.go:999` 短路后 `resolveSecretValue` 不被调用。
它是死代码，但仍是引信：任何以 nil Secrets 构造 Ingress 的新入口会让它复活。

## 关键缺口（架构级）

`contracts/config-bundle.schema.json` 的 `SecretRef` 定义了正确的 pattern：

    ^(env:[A-Za-z_][A-Za-z0-9_]*|file:/[^\s]+|cred://[A-Za-z0-9._-]+)$

但仓内没有引入任何 JSON schema 库（`gojsonschema` / `jsonschema` / `santhosh` 均无），
Go 代码里也没有一处引用该文件，`config_apply.go` 对 sender 的 spec 不做字段级校验。
**这份 schema 是文档，不是门禁。** 这是本裁定真正要修的东西：契约写在文件里而不在运行时执行，
等同于没有契约，而且比没有更危险，因为它让评审者以为已经覆盖。

## 影响面

`senders.json` 里写 `"secret_ref": "WEBHOOK_SECRET"`（裸值）会：
写入成功 → 落库为 sender spec → `service.go:700` 拷进 `msg.Meta["secret_ref"]` →
`transport.go:174` 用该值作 HMAC 密钥对外签名。

结果是对外请求用了一个可从源码与配置名推断的字面量当密钥。不是"任何人可伪造入站事件"，
而是"该租户的出站签名密钥退化为公开常量，接收方以为它保密"。

## 修复顺序（不可交换）

1. `config_apply.go` 应用前逐文件对候选文档做字段级校验，`secret_ref` 必须匹配上述三元前缀。
   这是唯一现在生效的洞，先堵。
2. 启动自检：配置里出现不合规 ref 直接拒绝启动，不静默降级。
3. `resolver.go` 的 `default` 改为返回错误（需先确认无历史裸值数据，见 4）。
4. 数据核查：现存 `senders.json` / 端点表是否有裸 ref。有则先迁移，再执行 2、3。
   顺序颠倒会让服务在启动时直接拒绝拉起。

## 复验标准

- 一份带裸 `secret_ref` 的 `senders.json` 被拒绝，且给出字段级错误，无部分应用。
- 进程在配置含裸 ref 时拒绝启动。
- 上述两条都要有失败用例，不能只有通过用例。
