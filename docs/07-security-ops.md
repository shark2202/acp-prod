---
type: Operations
title: "07 · 安全与运维"
description: "威胁模型、安全控制、可观测性、SLO、容量与运行手册"
tags: [ops, security]
status: stable
---

# 07 · 安全与运维

## 1. 威胁模型

系统里有五类“不受信任”的输入，必须分别处理：

| 输入 | 为什么不可信 | 信任边界 |
| --- | --- | --- |
| **agent 输出** | 模型会生成任意文本、路径、命令、链接 | 只作为展示/任务输入；不自动执行、不自动打开 |
| **外部 webhook** | 任何人都能打到入口 | 签名 + 时间戳 + 去重；验签前不解析业务 |
| **聊天平台消息** | 群成员可能不是授权用户 | allowlist + 绑定校验；不信任文本 |
| **邮件回复** | 发件人可伪造 | provider 验签 + token 路由；不信任正文 |
| **API 调用方** | key 可能泄露/越权 | scope + workspace 隔离 + 速率限制 |
| **agent 的 MCP 自服务** | agent 可能借工具回复自己的升级、改监督策略、无限自触发或虚假声明完成 | scope 收敛（self 不能 reply/改 policy）、完成声明审计、自触发预算、审批不可自批 |

**最重要的一条**：ACP 权限不是沙箱。我们作为 client **不提供任何 `fs/*` / `terminal/*` 回调**（全部禁用，见 [10 §7](10-acp-capabilities.md)），因此 ACP 权限只约束 `session/request_permission` 审批边界；agent 自己的工具仍按它自己的权限运行。产品文案和 UI 不能暗示“已隔离”。

## 2. 身份、密钥、租户

### 2.1 API Key

- 明文只在创建时返回一次；服务端存 Argon2id 哈希 + 前缀。
- 支持过期、撤销、最后使用时间；泄露后可快速轮换。
- scope 最小化；默认 key 不含 `admin:*`。
- 每个 key 绑定 workspace；不接受“跨 workspace key”。

### 2.2 交互式 CLI / TUI 会话

- OIDC（企业）或邮箱魔法链接（小团队）登录，换取短期 Bearer token；产品无浏览器前端，不使用 cookie 会话。
- 登录流程用设备码或 loopback PKCE；token 不出现在 URL、日志或终端回显里。
- token 短过期（默认 1h）+ 可撤销；scope 最小化；客户端把 token 存在系统 keychain 或 0600 文件。
- 无内置前端，因此没有 CSP / 点击劫持面；第三方若自建 Web 界面，由第三方自行负责这些响应头。

### 2.3 密钥存储

- 所有第三方凭据（agent API key、SMTP、Slack/Telegram token、webhook secret）加密存储。
- 加密：envelope encryption；DEK 由 KMS 或主密钥保护；单机模式用本地主密钥文件（0600）。
- 解密只发生在使用点；日志、事件、API 响应永不返回明文。
- 轮换：webhook secret 支持双密钥窗口；发件器/通道凭据支持“新增后停用旧值”。

### 2.4 租户隔离

- 每张表带 `workspace_id`；所有查询强制注入过滤。
- 跨租户访问返回 404（不泄露资源存在性）。
- 后台任务、worker、事件订阅都带 workspace 上下文；禁止“全局扫描所有会话”的代码路径。
- **环境隔离**：workspace 下有 dev/test/uat/prod；资源与密钥按 `environment_id` 命名空间隔离，跨环境访问 404；prod 独立凭据、独立 ingress、更严默认；配置提升只经显式 export/apply，运行态不提升。
- 企业版可选 per-tenant 加密密钥与数据驻留。

### 2.5 MCP token 与配置文件

- MCP token 绑定 workspace + environment + session + scopes；默认 `mcp:self`，短过期、可撤销；提权只能由人经 API 完成。
- `mcp:self` **不能**回复 escalation、**不能**修改 supervision policy；只能声明本会话完成（`acp_session_complete`），完成声明入审计但**不能**代替审批。升级回复只属于人（API/WS/channel/email）。
- 完成声明是 agent 的自我判断，运行时只记录不推断；虚假完成是残余风险，用审计、事件与抽查控制（不承诺完成正确性）。
- token 只经 ACP `session/new` 的 `mcpServers.env` 注入；不进日志、不进事件、不写进配置文件。
- 配置文件（含 `secret_ref` 的）权限 0600、目录 0750；只存引用不存明文；`config_root` 建议在 agent 工作目录之外或只读挂载，agent 的唯一配置入口是 MCP。
- 文件监听与 API/MCP 写入通过锁与 `generation` CAS 串行化；变更在单事务内原子提交并在安全点生效（不撕裂运行中回合/消息），冲突显式报 `config_conflict`，不静默覆盖线上触发器或发件器（docs/02 §5.2）。

## 3. Agent 执行安全

| 控制 | 做法 |
| --- | --- |
| 可执行文件 | 只能来自 Agent Registry 或管理员配置；API 不接收任意 argv |
| 参数 | argv 数组，不经过 shell；禁止字符串拼接 |
| 环境变量 | allow/block 列表；默认不继承宿主全部环境；凭据按需注入 |
| 工作目录 | 每会话独立工作目录；不提供 fs 回调（禁用），不做 root set / symlink/hardlink 检查 |
| 终端 | Agent 用自身工具执行；ACP `terminal/*` 客户端方法禁用，Runtime 不提供终端执行/生命周期 |
| 进程 | 每会话独立进程组；优雅关闭 → terminate → kill；无孤儿 |
| 网络 | 默认允许 agent 自身出网（它需要），但可通过网络策略限制；文档明确 |
| 可选隔离 | 企业版支持容器/命名空间/独立 uid 运行 agent；v1 不承诺 |
| 审计 | 每次启动记录 agent、argv（脱敏）、cwd、env 名称（不记值） |

**禁止的行为**：

- 不从 agent 文本里自动执行命令、打开链接、下载文件。
- 不把 API key、SMTP 密码、通道 token 放进事件、WS/SSE 或前端。
- 不在错误信息里回显完整请求体或环境变量。

## 4. Webhook 安全

- 强制 HMAC-SHA256；时间戳 ±5 min；常量时间比较。
- 去重：`X-ACP-Delivery` / `Idempotency-Key` / body hash；24h 窗口。
- endpoint key 32 bytes 随机；404 不区分“不存在/停用/删除”。
- body 上限 1 MiB（可配 10 MiB）；读超时；连接上限。
- 每 endpoint 限流；每 workspace 总限流。
- 可选 IP allowlist；可选 JSON Schema 校验（校验失败 422，仍记录 delivery）。
- 重放只允许工作区内有 `webhooks:write` 的用户；记录审计。
- 出站回调（EventSubscription）：
  - 只允许 HTTPS；`secret` 只接受 `env:`/`file:` 引用，不落明文；
  - 默认拒绝 RFC1918/loopback/link-local 地址，除非显式 `ACP_PROD_EVENT_CALLBACK_ALLOW_PRIVATE=1`；
  - 校验 DNS 解析结果，防止 DNS rebinding；
  - 超时、响应体上限、重定向逐跳复检（最多 10 跳，每跳重新做 SSRF 校验）；拨号层只连接已校验 IP；
  - HMAC-SHA256 签名（`X-ACP-Timestamp` + `X-ACP-Signature: v1=...`）；1m/5m/30m/2h/6h/24h 重试，6 次后死信并暂停订阅；
  - 指标：`acp_event_subscriptions_active`、`acp_event_subscription_deliveries_total`、`acp_event_subscription_dead_total`。

## 5. Sender 安全与滥用（email + outbound webhook）

### 5.1 email

- 发件域名必须验证 SPF/DKIM/DMARC；未验证的 sender 不能启用。
- 抑制名单：硬退信、投诉、手工拉黑；发送前强制检查。
- 三层限流：sender、workspace、recipient domain。
- 新 workspace 默认低配额；投诉率超阈值自动暂停发送并告警。
- 附件：类型白名单、大小上限、对象存储隔离、下载签名 URL 有短过期。
- HTML 清洗：移除脚本、事件处理器、外部追踪像素（除非显式允许）。
- 入站回复：provider 验签；IMAP 使用 TLS；token 只用于路由，不暴露会话内部 ID。
- 不提供“查询地址是否存在”的 API；退信信息只对工作区可见。

### 5.2 outbound webhook

- **URL 固定**：创建后不可原地修改；改地址=新建 Sender 并重新审批，防止 agent 把出口改到自己的服务器外传数据。
- **SSRF**：出站前解析并二次校验 IP，拒绝私有/环回/链路本地/保留网段（`allow_private_ip=false` 默认）；强制 HTTPS；重定向逐跳重新校验且最多 10 跳；拨号层解析一次、只连接已校验 IP（防 DNS rebinding）。
- **签名**：出站带 `X-ACP-Timestamp` + `X-ACP-Signature`（HMAC-SHA256），目标可验真、可去重。
- **出口内容**：`payload` 上限（默认 256 KiB）；只发事件摘要与引用，不发密钥、完整路径或其他租户数据。
- **重试**：仅对 `timeout / 5xx / 429` 重试；目标响应体有界读取且视为不可信，不回灌会话、不驱动状态机。
- **配额与限流**：per sender、per workspace；异常高频外发触发告警并降级。

## 6. Channel 安全

- 插件以最小权限运行；凭据通过环境变量/临时文件注入，不进入 argv。
- 自定义插件属于“改变执行面”的写操作，仅管理员可配置；插件来源需可信。
- channel 名做路径校验；state_dir 限制在 workspace 目录内。
- 入站：allowlist + 绑定校验 + 平台消息去重；不信任文本。
- 出站：不携带 session_id/内部路径；只带 binding id / thread anchor。
- 插件崩溃隔离：单插件失败不影响宿主与其他通道。
- 插件日志走 stderr；stdout 只允许协议帧；非协议行判定失败。

## 7. 可观测性

### 7.1 指标（Prometheus）

| 域 | 指标 |
| --- | --- |
| API | 请求数、错误率、p50/p95/p99 延迟、限流次数、幂等命中 |
| 会话 | 活跃/空闲/等待/失败会话数、常驻进程数、被回收次数、resume 成功率 |
| 回合 | 入队/运行/成功/失败/取消、队列深度、排队时长、回合时长、首 token 延迟 |
| ACP | 握手失败、协议不符、权限请求/批准/拒绝、fs/terminal 请求拒绝（`-32601`）、认证方法请求拒绝、进程崩溃 |
| Trigger | 到期数、执行数、跳过数、错过数、注入失败 |
| Webhook | 接收/验签失败/重复/无匹配/入队失败、接收延迟、delivery 积压 |
| Message | email/webhook 发送/送达/重试/退信/投诉/抑制/配额拒绝、投递延迟 |
| Channel | 入站/出站/去重/拒绝、插件重启、队列溢出（seq 缺口） |
| Sentinel | 评估次数、nudge/escalate/noop、分类器失败、完成声明次数与来源、升级打开/解决时长、重复升级 |
| Outbox | 待投递、重试、死信、投递延迟 |

### 7.2 日志

- 结构化 JSON；必备字段：`ts`、`level`、`service`、`workspace_id`、`request_id`、`trace_id`、`session_id`、`turn_id`、`event`。
- 敏感字段脱敏：token、密码、Authorization、cookie、完整 email body。
- 审计日志独立存储，只追加；可按 workspace 导出。

### 7.3 追踪

- OpenTelemetry：API → DB → 队列 → supervisor → agent（通过 turn/trace id 关联）。
- 一次 webhook 的完整链路：ingress → delivery → trigger → turn → escalation → notification。
- 采样：默认 10%，错误全采。

## 8. SLO

| SLO | 目标 | 测量 |
| --- | --- | --- |
| API 可用性 | 99.9% / 月 | 非 5xx 比例 |
| API 读延迟 | p99 < 300ms | 不含 WS/SSE |
| 回合入队 | p99 < 200ms | `POST turns` |
| Webhook 接收 | p99 < 100ms | ingress 到 202 |
| 事件实时延迟（WS 主 / SSE 降级） | p99 < 1s | 事件写入到客户端收到 |
| 升级通知 | p95 < 30s | 判定到首个 notifier 成功 |
| 常驻恢复 | p95 < 5s | 输入到首个 token（已回收会话） |
| 重复升级率 | < 0.1% | 同会话同窗口 |
| 消息重复执行率 | < 0.01% | 同 delivery/message id |

错误预算：每月 0.1% 不可用。预算耗尽时冻结非必要发布，优先稳定性。

## 9. 容量规划

| 资源 | 估算方式 |
| --- | --- |
| 常驻 agent 进程 | 每会话 100–500 MB（取决于 agent）；按 `max_resident_sessions` 与节点内存反推 |
| runtime 节点 | 目标 70% 内存水位；预留 30% 给突发与回收 |
| Postgres | 事件量 = 回合数 × 每回合事件数；按 30 天保留估算；分区 |
| 对象存储 | 转录/附件；按活跃会话与保留策略估算 |
| 通道 | 每插件进程 50–200 MB；按绑定数限流 |
| 邮件 | 按 provider 配额与 sender 数；预留 20% 余量 |

容量测试必须覆盖：1000 并发 webhook、N 个常驻会话、慢 WS/SSE 客户端、通道队列溢出、邮件突发。

## 10. 运行手册（关键场景）

### 10.1 会话卡在 `running`

1. 查 `GET /v1/sessions/{id}` 与最近事件。
2. 查 agent 进程是否存在、CPU/内存。
3. 调用 `POST /v1/turns/{id}/cancel`；观察 `cancel_grace`。
4. 若进程无响应：标记失败 → 杀进程组 → 下次输入 resume。
5. 记录事件与审计；必要时临时停用该 agent。

### 10.2 Webhook 积压

1. 查 ingress 指标：接收量、验签失败、入队失败。
2. 查 outbox/队列深度；确认数据库与 scheduler 健康。
3. 临时提高 endpoint 限流或扩容 ingress；不要关闭验签。
4. 对 `failed` delivery 手动重放；确认无重复注入。

### 10.3 升级风暴

1. 查 Sentinel 指标：评估次数、分类器失败、活跃升级数。
2. 检查是否同一 `last_report_sig` 反复触发；确认持久化状态生效。
3. 临时调大 `classify_after_seconds` / `max_nudges`；暂停 supervision。
4. 修复后逐个解决升级，避免批量误唤醒。

### 10.4 邮件退信率升高

1. 查 sender 维度退信/投诉。
2. 暂停问题 sender；检查 SPF/DKIM/DMARC。
3. 清理列表/抑制名单；降低发送速率。
4. 通知受影响工作区；记录审计。

### 10.5 数据库故障

1. API 快速失败（503 + `retry_after`），不进入半写状态。
2. Supervisor 停止领取新回合；进行中回合等待或 cancel。
3. 恢复后：outbox 重放；幂等键防止重复；检查 delivery/turn 一致性。

## 11. 备份与恢复

- 单机（v1 默认）：SQLite 在线备份 / `VACUUM INTO` 快照 + 配置目录与本地对象目录同步打包；RPO = 快照间隔，RTO = 还原文件；主密钥文件（0600）一并备份。
- Postgres（规模化）：每日全量 + WAL 归档；RPO ≤ 5 min，RTO ≤ 30 min。
- 对象存储：版本化 + 生命周期；转录/附件可重建索引。
- 配置：Agent Registry、通道/发件器凭据引用纳入备份；密钥单独托管。
- 恢复演练：每季度一次，覆盖“只剩数据库”和“只剩对象存储”两种场景。

## 12. 合规与数据

- 数据最小化：只存运行所需；事件保留 30 天可调。
- 删除：删除会话时级联删除转录/附件/事件（或按保留策略），审计保留。
- PII：邮件正文/附件按敏感数据处理；日志不记录正文。
- 数据驻留：企业版按 region 部署；跨区不回传。
- 导出：工作区可导出资源与审计；导出任务异步 + 签名 URL。

## 13. D6 安全评审结论（生产加固，2026-12-01）

范围：SSRF / 路径穿越 / 命令注入 / 密钥脱敏 / 依赖扫描。结论：**覆盖面无已知高危**；逐项如下（证据可复核）。

- **SSRF（出站 webhook/sender）**：**D-G3 两轮发现并修复真实缺陷**——(1) 原 `WebhookTransport` 用默认 `http.Client` 跟随 302，且 `Send` 不重验 URL，已校验的公网地址可跳转到 `169.254.169.254`/私网（D-G3 以真实 302 链复现）；(2) 地址分类未归一化 IPv4-mapped IPv6，`https://[::ffff:0.0.0.0]:port/` 可连到本机（D-G3 以真实 TCP listener 复现）。修复：`NewWebhookTransport` 始终安装 `CheckRedirect`（每跳用同一 `CheckURL` 复验、最多 10 跳）与 `safeDialContext`（解析一次、只连接已校验 IP，防 DNS rebinding）；`Send` 在拨号前也独立复验 URL；`isForbiddenIP` 先 `Unmap()`，并覆盖 IPv4 特殊用途段（0/8、100.64/10、192.0.2/24、198.18/15、192.88.99.0/24、240/4 等）、IPv4-compatible `::/96`、Teredo、本地用途 NAT64 `64:ff9b:1::/48`，以及 NAT64/6to4 **嵌入 IPv4** 的递归判定；策略拒绝归为 `invalid_outbound_url`（**终态、不重试**）。`AllowPrivate` 仍默认 false（仅进程内测试/显式放行时绕过）。回归：`internal/sender-transport/d6_ssrf_redirect_test.go`（302→metadata 被拒且第二跳未发出、Send 直调被拒、mapped-unspecified 真实 listener 零连接、逐跳策略、AllowPrivate 下真实 TLS 302 仍跟随、拨号层拒绝环回/元数据/私有/mapped/本机名/特殊用途段）+ SND3。**post-D**：同一策略已抽到 `internal/platform/netpolicy`（`CheckURL`/`IsForbiddenIP`/`RedirectPolicy`/`SafeTransport`），sender 与 **notifier callback** 共用——callback 亦为 https-only、默认拒绝私网/环回/元数据/映射/NAT64 嵌入、逐跳复验，拒绝归 `callback_url_blocked`（422，无外连）；`internal/notifier` 与 `internal/sender-transport` 均有默认阻断回归。
- **路径穿越（object key）**：**修复真实缺陷**——`internal/object-store/store.go` 原先对 `ObjectRef` 的 sha256 不做校验，`blobPath` 取 `sum[:2]` 并 `filepath.Join`，恶意 ref（如 `SHA256:"../../../../etc/passwd"`）可越出对象根读文件、短 ref 还会 `sum[:2]` panic。已加 `validSHA256`（64 位小写 hex）守卫，Get/Stat/Delete 对非法 ref 一律 `object_not_found`。回归：`internal/object-store/d6_test.go`（6 类恶意/畸形 ref 均拒）。该 ref 当前不经 HTTP 入参，属纵深防御修复。
- **路径穿越（config key）**：配置经 `os.DirFS(cfg.ConfigDir)` + `config.NewFileProvider` 读取，`io/fs` 语义拒绝越出根（`..` 返回 invalid），结构性不可穿越。
- **命令注入（plugin/channel argv）**：`internal/plugin-host/process.go` 用 `exec.Command(entrypoint[0], entrypoint[1:]...)`，不经 shell；子进程环境走 `filteredEnv` allowlist；**省略 `env_allow` 时只继承最小基础集（fail-closed）**，不再继承整个服务端环境（D-G3 指出的 fail-open 已修）。回归：`internal/plugin-host/b_test.go` PL3（非 allowlist 环境变量不泄露）+ `d6_env_failclosed_test.go`（未声明 allowlist 不泄露 secret、PATH 保留）。
- **密钥不落日志/审计/指标**：`internal/observer/observer.go` 递归脱敏（键名与值形）后再入有界日志队列；审计只记 actor/action/resource/result，不记请求体；指标为计数/计量，无内容。回归：`TestOB2_NestedRedaction`。
- **依赖扫描**：`govulncheck ./...`（Go 1.26.11，2026-12-01）→ **No vulnerabilities found**。依赖面小（modernc sqlite / google-uuid / x-sys 等，均 indirect）。

残余低危（如实列出，非阻断）：
1. `buildRFC5322` 头值路径仅挡 CR/LF，未覆盖其余 C0/DEL；`Accept` 是唯一写者且一律 `validation_failed`，生产不可达（B 阶段记录，可选加固）。
2. MCP stdio/HTTP 传输已接线（`/mcp` Bearer + `Mcp-Session-Id`），scope 过滤与 `surface=mcp` 审计已落；`mcp_token` 的 create/list/revoke 与动态 Bearer 鉴权已接（明文只回一次、只存 hash）；`session/new` 的 `acp_prod` 注入与自动签发/撤销已接；`resume`/`load` 重新注入已接；后续需复核请求串/头注入面。
3. 限流为单节点内存桶（多副本 HA 属规模化后置，见 STATUS §3.8 诚实延后）。
4. API 密钥走 0600 文件；系统 keychain 未接（能力边界）。
5. Sentinel notifier 的 `SupervisionCallbackURL` 出站为运维配置面（非租户可达），未做 SSRF 校验；若未来暴露给租户配置，需接入同一 `CheckURL`/拨号层策略（D-G3 记录为残余）。
