# acp_prod 端点三源对账 + §13 残余复核

仓库 `~/hive/acp_prod`，HEAD `63e9fb0`，工作区干净。

## 一句话

架构师说的 **46** 复现成立，但它的口径是「代码侧路径 vs openapi 路径、**只比路径不比方法**、**未归一参数名**」。
归一参数名后：**24 条是两侧命名不一致（不是缺失）**，**22 条是真缺，按操作数计 31 个**。

## 46 的拆分

| | 数量 |
|---|---|
| 代码唯一路径（未归一） | 77 |
| openapi 唯一路径（未归一） | 55 |
| **代码有、openapi 无（未归一，忽略方法）** | **46** |
| A 类：归一后 openapi 里有 = 纯命名差异 | 24 |
| B 类：归一后仍无 = 真缺路径 | 22 |
| B 类按方法展开 = 真缺操作 | 31 |

## A 类：24 条命名差异（代码 `{id}` vs 契约 `{xxx_id}`）

| 代码写法 | 契约写法 |
|---|---|
| `/hooks/{key}` | `/hooks/{endpoint_key}` |
| `/v1/agents/{id}` | `/v1/agents/{agent_id}` |
| `/v1/agents/{id}/probe` | `/v1/agents/{agent_id}/probe` |
| `/v1/approvals/{id}/decide` | `/v1/approvals/{approval_id}/decide` |
| `/v1/escalations/{id}/reply` | `/v1/escalations/{escalation_id}/reply` |
| `/v1/messages/{id}` | `/v1/messages/{message_id}` |
| `/v1/messages/{id}/process` | `/v1/messages/{message_id}/process` |
| `/v1/messages/{id}/replay` | `/v1/messages/{message_id}/replay` |
| `/v1/senders/{id}/messages` | `/v1/senders/{sender_id}/messages` |
| `/v1/sessions/{id}` | `/v1/sessions/{session_id}` |
| `/v1/sessions/{id}/complete` | `/v1/sessions/{session_id}/complete` |
| `/v1/sessions/{id}/config` | `/v1/sessions/{session_id}/config` |
| `/v1/sessions/{id}/events` | `/v1/sessions/{session_id}/events` |
| `/v1/sessions/{id}/park` | `/v1/sessions/{session_id}/park` |
| `/v1/sessions/{id}/resume` | `/v1/sessions/{session_id}/resume` |
| `/v1/sessions/{id}/supervision` | `/v1/sessions/{session_id}/supervision` |
| `/v1/sessions/{id}/suspend` | `/v1/sessions/{session_id}/suspend` |
| `/v1/sessions/{id}/turns` | `/v1/sessions/{session_id}/turns` |
| `/v1/triggers/{id}` | `/v1/triggers/{trigger_id}` |
| `/v1/triggers/{id}/run` | `/v1/triggers/{trigger_id}/run` |
| `/v1/triggers/{id}/runs` | `/v1/triggers/{trigger_id}/runs` |
| `/v1/turns/{id}` | `/v1/turns/{turn_id}` |
| `/v1/turns/{id}/cancel` | `/v1/turns/{turn_id}/cancel` |
| `/v1/webhook-endpoints/{id}` | `/v1/webhook-endpoints/{endpoint_id}` |

这一类的处置是**改一侧统一成契约的写法**，不是补契约条目。若按 46 排期会给 24 条不存在的活。

## B 类：22 条真缺（31 个操作）

| 方法 | 路径 |
|---|---|
| GET, POST | `/v1/bindings` |
| DELETE | `/v1/bindings/{id}` |
| DELETE, GET | `/v1/channels/{id}` |
| POST | `/v1/channels/{id}/start` |
| POST | `/v1/channels/{id}/stop` |
| POST | `/v1/messages/{id}/bounced` |
| POST | `/v1/messages/{id}/delivered` |
| GET, POST | `/v1/plugins` |
| GET | `/v1/plugins/{id}` |
| GET | `/v1/plugins/{id}/health` |
| POST | `/v1/plugins/{id}/start` |
| POST | `/v1/plugins/{id}/stop` |
| POST | `/v1/plugins/{id}/upgrade` |
| GET, POST | `/v1/senders` |
| DELETE, GET | `/v1/senders/{id}` |
| GET | `/v1/sessions/{id}/snapshot` |
| GET, POST | `/v1/suppressions` |
| GET | `/v1/webhook-deliveries` |
| POST | `/v1/webhook-deliveries/{id}/replay` |
| GET, POST | `/v1/webhooks` |
| DELETE, GET, PATCH | `/v1/webhooks/{id}` |
| GET | `/v1/ws` |

其中 `/v1/ws` 是 WebSocket 升级、`/hooks/{key}` 是内部回调，若排除这两类非 REST 表面，净缺 20 条路径 / 29 个操作。

## docs/04 ↔ 代码（方法与路径，已去查询串）

| | 数量 |
|---|---|
| docs 唯一路径 | 81 |
| 代码唯一路径（归一） | 77 |
| docs 有、代码无（操作级） | 26 |
| 代码有、docs 无（操作级） | 22 |

## §13 残余复核（HEAD 上重跑）

### #5 notifier callback SSRF —— **不成立，已闭环**

- `internal/notifier/notifier.go:67` 出站客户端是 `netpolicy.NewSafeClient(false)`，`:113` 在发出前走 `netpolicy.CheckURL`。
- 生产装配 `internal/app/runtime.go:424-427` 只传 `CallbackURL` 与 `Timeout`，`AllowPrivate` 留零值 = false，回环与私网被拒。
- `TestSendCallbackBlockedByPolicy` 打 127.0.0.1 的 TLS 服务器，断言 `callback_url_blocked` / 422 **且 `hit == false`**——不只拒绝，目标确实没收到请求。这条是正确理由的红，不是外壳失败。
- `TestSendCallbackRequiresHTTPS` 证明即使放开私网也拒明文。

### #1 buildRFC5322 头注入 —— **不成立，已加固**

- `internal/sender-transport/email.go:226` 用的是 `hasCtl`，`service.go:1178` 定义为 `c < 0x20 || c == 0x7f`，覆盖全部 C0 + DEL，不只 CR/LF。
- `validateHeaderFields`（`service.go:1189`）在**入站边界**校验 to/subject/自定义头名与值，返回 422 `validation_failed`；body 豁免。
- 回归真的覆盖到新字节：`email_injection_test.go:211-214` 用 `\x00`(NUL)、`\x07`(BEL)、`\x7f`(DEL)，`-count=1` 全绿。

### #2 MCP 请求串/头注入面 —— **无注入面，可销项**

- 出站用 `http.NewRequestWithContext` 构造请求，不存在自写请求行/请求头拼接。
- 入站 `Mcp-Session-Id` 是被读进再写回响应头的（`http.go:85-89`），值不过校验；但 `net/http` 写响应头时对 CR/LF 做净化，且 `internal/mcp-transport` 里**没有任何按 sid 索引的服务端状态**，所以构成不了头注入也构成不了会话固定。
- 建议（非缺陷）：`sid` 回显前加一次字符集校验，别把客户端字符串原样回写。

## §13 文档本身的问题

1. **自相矛盾**：SSRF 主条目写「post-D 同一策略已抽到 `netpolicy`，sender 与 notifier callback 共用」，残余 #5 又写「notifier callback 出站未做 SSRF 校验」。同一节两种结论，代码是前者。
2. 残余 #1、#5 都是「代码已修、文档未跟进」的陈旧条目，会让下一次评审把已关闭的风险重新排一遍期。
3. 残余 #2 是「后续需复核」的待办，不是缺陷；复核结论如上，应改成已核无注入面。

## 复现

```
python3 /tmp/route_recon.py     # 三源计数与四种归一化变体
python3 /tmp/split46.py         # 46 的拆分
go test -count=1 ./internal/notifier/ ./internal/sender-transport/ ./internal/mcp-transport/ ./internal/platform/netpolicy/
```
