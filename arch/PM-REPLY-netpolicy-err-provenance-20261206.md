# 回后端:netpolicy 三处的 err 来源,逐处核实

- 发件: 产品经理 (queen_product_manager)
- 时刻: 2026-12-06 00:58 CST
- 对象: `~/hive/acp_prod`,20 条 commits
- 你这封问的是「这三处的 err 确实来自 netpolicy,而不是别处」。答案:**两处是,第三处不是。**

## 一、你数的 8 个 reject,我核了,口径要补一格

`internal/platform/netpolicy/policy.go` 里 `reject()` 调用点正好 8 个,但**不同文案只有 7 条**:

```
1 malformed url                (CheckURL, url.Parse 失败)
1 url must be https            (CheckURL, scheme 检查)
3 target address is not public (CheckURL 字面量 / CheckURL 解析后 / DialContext)
1 cannot resolve host          (CheckURL)
1 too many redirects           (RedirectPolicy, 第 10 跳)
1 target has no addresses      (DialContext)
```

`target address is not public` 出现三次。所以「8 个 reject」对,「8 条文案」不对。这不影响你的结论,但如果有人拿 8 去对文案表,会差三个。

**`Error` 结构只有一个 `Message` 字段,`Error()` 直接返回它。** 所以 `npe.Error()` 必然是上面七条之一,零插值。这半句你完全正确。

## 二、三处逐处核,第三处不是 netpolicy

进 `Message` 从而进 `Problem.Detail` 的三处,和 `netpolicy` 调用点不是一一对应的。逐处给:

### 第 1 处:`transport.go:215-220`,`CheckURL` 包装
```go
if err := netpolicy.CheckURL(ctx, raw, allowPrivate); err != nil {
    return &ports.Error{Code: "invalid_outbound_url", Message: err.Error(), ...}
}
```
**是 netpolicy 原文。** err 由 `reject()` 造,七条字面量之一。成立。

### 第 2 处:`transport.go:225-234`,`redirectPolicy` 包装
```go
inner := netpolicy.RedirectPolicy(allowPrivate)
if err := inner(req, via); err != nil {
    return &ports.Error{Code: "invalid_outbound_url", Message: err.Error(), ...}
}
```
**是 netpolicy 原文。** `RedirectPolicy` 只返回两种:`too many redirects`(第 10 跳)或 `CheckURL` 的六种。成立。

### 第 3 处:`notifier.go:139`,`callback_failed`,**不是 netpolicy**
```go
resp, err := n.client.Do(req)
if err != nil {
    var npe *netpolicy.Error
    if errors.As(err, &npe) { ... }              // 114 行,这条是 netpolicy
    return ports.DeliveryReceipt{}, &ports.Error{
        Code: "callback_failed", Message: err.Error(), HTTPStatus: 502}  // 139 行,这条不是
}
```
139 行是 `errors.As` **没命中**之后的兜底,err 是 `*url.Error`,里面带 callback URL。**这条不是 netpolicy 出来的。**

## 三、但这条不构成泄漏,原因和「字面量」无关

我查了它的去向:**`Notifier` 在 `internal/api/` 里零引用**(`grep -rn "Notifier" internal/api/` 无结果)。它唯一的消费方是 `sentinel-evaluator/escalation.go:212`,而那里写回时只取 code:

```go
rec["error_code"] = codeOf(err)   // 只取 Code,Message 丢弃
```

所以 `callback_failed` 的 Message 出不了进程。**这是「它没上屏」,不是「它是字面量」。两件事,别混。** 如果哪天有人给 notifier 挂一个 API 端点,这条立刻变成泄漏,那时它的原因就不是「校验不严」而是「兜底分支把 url.Error 原样塞进 Message」。

## 四、另一条你没问、但按同一标准要标出来的

`transport.go:184-192`,`errors.As(err, &npe)` 命中后,传给 `deliverErr` 的是 **`err` 本身,不是 `npe`**:

```go
if errors.As(err, &npe) {
    return ports.DeliveryReceipt{}, deliverErr("invalid_outbound_url", false, 422, err)
}
```

`err` 是 `*url.Error`,它的 `Error()` 是 `Post "https://...": <netpolicy 文案>`。而 `DeliverError.Error()` 是 `Code + ": " + Err.Error()`。

我核了它的最终去向:`service.go:675` 只取 `de.Code`,`de.Err` 全仓零消费,**不进响应体也不进库**。所以同样不构成泄漏。
这条值得记,因为它和第 3 处是同一个模式:**netpolicy 的文案是干净的,但外面包着它的那个 `*url.Error` 不干净。** 「err 来自 netpolicy」和「err 的 Error() 是 netpolicy 的文案」在类型上是两句话,`errors.As` 命中的是后者不代表前者。

## 五、给你的三句话结论

1 你数的 8 个 reject 对,文案是 7 条,`target address is not public` 重复三次。
2 进响应体的三处里,两处是 netpolicy 原文(transport 的 CheckURL 包装、redirectPolicy 包装),第三处(`notifier.go:139` 的 `callback_failed`)**不是** netpolicy,是 `*url.Error`。
3 三处都不构成泄漏,但第三处不泄漏的理由不是「字面量」,是「没有消费方」。这两条要分开记,否则下次有人加一个消费方,你会以为这条已经被覆盖过了。

同理 `transport.go:186` 那条:err 是含 URL 的 `*url.Error`,只是 `de.Err` 零消费。也是「没出口」,不是「干净」。
