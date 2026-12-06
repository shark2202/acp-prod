---
type: Architecture
title: "架构 · 运行时端口契约"
description: "规范化 Go 端口签名：收敛 17 §4 建议签名，全部 P0、横切与机制/基础设施端口"
tags: [architecture, ports, go]
status: stable
---

# 架构 · 运行时端口契约

> 本文把 [17-interface-catalog.md §4](../docs/17-interface-catalog.md) 的「建议签名（未实现）」收敛为**可实现的 Go 端口契约**，并把 [17 §7](../docs/17-interface-catalog.md) 标为 P0 缺口的 9 个端口全部形式化。端口是模块间唯一耦合面：实现包互不 `import`，只经由本文件定义的接口协作（见 [layering-and-modules.md](layering-and-modules.md) §2）。

## 1. 约定

- **首参 `context.Context`**：所有可能阻塞或跨进程的方法以 `ctx context.Context` 为首参，遵循取消/截止时间语义（[02 §13](../docs/02-architecture.md)：禁止无限等待）。
- **错误**：端口返回的错误映射到 [contracts/error-catalog.md](../contracts/error-catalog.md) 的稳定 `code`。冲突用哨兵错误（`ErrConflict` 等），由接入面统一映射为 HTTP/JSON-RPC。
- **无全局状态**：端口无包级可变状态；实例由组装层（依赖注入）构造。
- **端口 vs 实现**：本文件只定义接口与契约类型；具体算法在 [../detailed-design/](../detailed-design/) 对应模块。
- **P0 缺口覆盖**：[17 §7](../docs/17-interface-catalog.md) P0 列的 `AgentAdapter / Supervisor / Scheduler / TurnQueue / SenderTransport / ResourceStore / EventLog / Outbox / SecretResolver` 在本文 §3 全部给出 `type Xxx interface {` 定义。

| 端口 | 17 形式化 | 首轮模块 | 本文件 |
| --- | --- | --- | --- |
| AgentAdapter | ✗ → ✅ | agent-adapter | §3.1 |
| Supervisor | ✗ → ✅ | supervisor | §3.2 |
| TurnQueue | ✗ → ✅ | turn-queue | §3.3 |
| Scheduler | ✗ → ✅ | scheduler | §3.4 |
| EventLog / EventBus | ◐ → ✅ | event-bus-outbox | §3.5 |
| Outbox | ✗ → ✅ | event-bus-outbox | §3.6 |
| ResourceStore | ✗ → ✅ | resource-store | §3.7 |
| IdempotencyStore | ✗ → ✅ | resource-store | §3.8 |
| SecretResolver | ◐ → ✅ | secret-resolver | §3.9 |
| ConfigProvider | ✅ | config-reconciler | §3.10 |
| SchemaRegistry | ◐ → ✅ | config-reconciler | §3.11 |
| Authenticator / Authorizer / RateLimiter | ✗ → ✅ | authn-authz | §3.12 |
| SenderTransport | ✗ → ✅ | sender-transport | §3.13 |
| ApprovalService | ✗ → ✅ | approval-service | §3.14 |
| WebhookMatcher | ✗ → ✅ | webhook-matcher | §3.15 |
| WebhookIngress | ✗ → ✅ | webhook-matcher | §3.15a |
| WebhookStore | ✗ → ✅ | webhook-matcher | §3.15b |
| ChannelModule / ChannelHost | ◐ → ✅ | channel-host | §3.16 |
| SentinelEvaluator | ✗ → ✅ | sentinel-evaluator | §3.17 |
| Notifier | ✅（17 §3.3） | notifier | §3.18 |
| MCPToolAdapter | ✗ → ✅ | mcp-adapter | §3.19 |
| PluginHost | ✗ → ✅ | plugin-host | §3.20 |
| CLI | ✗ → ✅ | cli | §3.21 |
| Observer / Health | ✗ → ✅ | observer | §3.22 |
| ObjectStore | ✗ → ✅ | object-store | §3.23 |

## 2. 共享契约类型

```go
package ports

import (
    "context"
    "io"
    "time"
)

// ResourceRef 双作用域资源定位（跨环境 404 由存储层强制）。
type ResourceRef struct {
    WorkspaceID   string
    EnvironmentID string
    Kind          string
    Key           string
}

// Filter 事件/资源读取过滤（类型前缀 + 会话 + 游标）。
type Filter struct {
    TypePrefix   string   // e.g. "turn."
    SessionID    string   // 空 = 不过滤
    Debug        bool     // 需 admin scope（事件层强制）
}

// 稳定哨兵错误；接入面映射为 409 / 422 / 501 / 404。
var (
    ErrNotFound     = errorNew("not_found")        // 404
    ErrConflict     = errorNew("conflict")         // 409
    ErrRejected     = errorNew("validation_failed")// 422
    ErrPrecondition = errorNew("precondition_failed") // 412
    ErrUnsupported  = errorNew("service_unavailable") // 501/503
)
```

```go
// Event 是 [contracts/event-catalog.md] 的信封在进程内的表示。
type Event struct {
    ID            string         // evt_...
    Seq           uint64         // workspace 内单调
    WorkspaceID   string
    EnvironmentID string
    SessionID     string         // 可空
    TurnID        string         // 可空
    Type          string         // domain.entity.action
    OccurredAt    time.Time
    Data          map[string]any
    TraceID       string
    StorageRef    string         // 大对象引用
}
```

## 3. 端口定义

### 3.1 AgentAdapter（P0）

封装「一个 agent 实现如何被启动与协商」，隔离 Claud/Codex 等差异（[03 §3](../docs/03-domain-model.md)、[14 §3.2](../docs/14-config-reference.md)）。

```go
type AgentAdapter interface {
    Key() string                                           // 内置 registry key 或自定义
    Command(spec AgentSpec) (argv []string, err error)     // argv 数组，不经 shell
    Environment(ctx context.Context, spec AgentSpec) (env []string, err error) // env_allow/env_block + 注入凭据
    Negotiate(ctx context.Context, conn ACPConn) (AgentCapabilities, error)    // initialize 协商
    Resume(ctx context.Context, conn ACPConn, acpSessionID string, cwd string, from uint64) error // session/resume 优先
    Load(ctx context.Context, conn ACPConn, acpSessionID string, cwd string) error            // session/load 回退（v1）
}

type AgentSpec struct {
    AgentKey       string   // workspace-unique agent.key
    WorkspaceID    string
    EnvironmentID  string
    Adapter        string   // adapter template name (Key())
    Argv           []string
    CWD            string
    EnvAllow       []string
    EnvBlock       []string
    AuthRef        string   // SecretRef
    AccessMode     string   // managed|gateway|both
}

type AgentCapabilities struct {
    ProtocolVersion string
    Resume          bool   // session/resume
    LoadSession     bool   // session/load（仅 v1）
    MCP             bool
    ConfigOptions   bool
    Elicitation     bool
    Raw             map[string]any
}
```

契约：`fs/*` / `terminal/*` / ACP 认证方法**不声明**、请求一律 `-32601`（[FR-S9](../docs/11-prd.md)、[10 §7](../docs/10-acp-capabilities.md)）。

### 3.2 Supervisor（P0）

常驻进程与会话生命周期、回合执行、权限回调（[02 §3](../docs/02-architecture.md)）。

```go
type Supervisor interface {
    Ensure(ctx context.Context, spec SessionSpec) (SessionHandle, error)       // 请求/代理 session/new
    Prompt(ctx context.Context, sessionID string, in TurnInput) (TurnID, error) // 入队并异步执行
    Cancel(ctx context.Context, turnID string) error                            // cancel + grace + 杀进程组
    Resume(ctx context.Context, sessionID string) error
    Close(ctx context.Context, sessionID string) error
    Snapshot(ctx context.Context, sessionID string) (SessionSnapshot, error)    // WS session.snapshot
    Complete(ctx context.Context, sessionID string, decl CompletionDecl) error  // 完成声明
    Park(ctx context.Context, sessionID, waitReason string) error               // 人工/策略 park：置 waiting（运行中回合拒绝）
    SessionScope(ctx context.Context, sessionID string) (EnvScope, bool)        // D1 归属：接入面在此 404 跨租户 by-id 访问
    TurnScope(ctx context.Context, turnID string) (EnvScope, bool)              // D1 归属：回合→所属会话 (ws, env)
}

// Park 是显式的人工/策略 park 来源（`POST /v1/sessions/{id}/park`，human-only）：把空闲会话
// 置为 status=waiting 并写入 wait_reason，使其成为 Sentinel 候选。另一路生产 park 源是
// 「受监督会话在回合结束且未显式完成」——supervisor 自动置 waiting 并 emit session.parked；
// 非受监督会话保持 idle↔running，不自动 park。两者共同消除 A3 缺口 (b)：运行时此前从不
// 置 status=waiting，DB-backed Sentinel 因而在 stock 生产空转。

// D1 多租户隔离：SessionScope/TurnScope 供接入面在按 id 读/写会话与回合前校验归属；
// 不一致一律 404（不泄露存在性）。其余资源（trigger/webhook/sender/channel/escalation/
// approval）的各方法已带 EnvScope，由 store 查询按 (workspace, environment) 过滤。
// D3 审计/用量：接入面写成功后经 AuditAdmin.AuditAppend 落 audit_log；GET /v1/audit
// （AuditAdmin.AuditList，端口类型 AuditFilter）与 GET /v1/usage（UsageAdmin.UsageList，
// 端口类型 UsageQuery）均按 EnvScope 过滤，仅返本 (workspace, environment)。

type SessionSpec struct {
    WorkspaceID, EnvironmentID string
    AgentKey                    string
    Mode                        string // managed|gateway
    Workdir                     string
    PermissionPolicy            string
    SupervisionEnabled          bool
    Metadata                    map[string]any
}

type TurnInput struct {
    Text            string
    Resources       []ResourceRef
    Source          string // api|web|trigger|webhook|channel|email|supervision|supervision_reply|approval_reply
    IdempotencyKey  string // 唯一 (session_id, idempotency_key)
    TraceID         string
}
```

### 3.3 TurnQueue（P0）

每会话 FIFO、单活跃、有界、租约（[03 §3 Turn](../docs/03-domain-model.md)、[05 §1](../docs/05-mechanisms.md)）。

```go
type TurnQueue interface {
    Enqueue(ctx context.Context, sessionID string, in TurnInput) (TurnID, error) // 满 → ErrConflict(queue_full)
    Claim(ctx context.Context, sessionID string, lease time.Duration) (Turn, error) // 空 → ErrNotFound
    Ack(ctx context.Context, turnID string, res TurnResult) error                   // 终态成功
    Nack(ctx context.Context, turnID string, retry bool) error                      // 失败/放回/丢弃
    Depth(ctx context.Context, sessionID string) (int, error)                       // 队列余量（决定 429）
    ReapExpired(ctx context.Context, now time.Time) ([]TurnID, error)               // 租约过期回收
}

type TurnResult struct {
    StopReason string    // end_turn|max_tokens|max_turn_requests|refusal|cancelled|error
    Usage      Usage
    OutputSummary string
    Err        *TypedError
}
```

### 3.4 Scheduler（P0）

计算下次时间、抢占到期、missed 处理、注入回合（[02 §5](../docs/02-architecture.md)、[05 §1](../docs/05-mechanisms.md)）。

```go
type Scheduler interface {
    Next(ctx context.Context, spec TriggerSchedule, from time.Time) (time.Time, error)
    ClaimDue(ctx context.Context, now time.Time, limit int) ([]TriggerRun, error) // 租约抢占
    Complete(ctx context.Context, runID string, res RunResult) error
    Reload(ctx context.Context, triggerID string) error                            // 配置变更后重算 next_run_at
}

type TriggerSchedule struct {
    Kind            string // cron|interval|at|delay
    Cron            string
    IntervalSeconds int64
    At              time.Time
    Delay           time.Duration
    OneShot         bool
    MisfirePolicy   string // skip|run_once|run_all
    Concurrency     string // queue|skip|replace
}
```

### 3.5 EventLog / EventBus（P0）

追加、读游标、订阅（[03 §8](../docs/03-domain-model.md)、[02 §4](../docs/02-architecture.md)）。

```go
type EventLog interface {
    Append(ctx context.Context, events []Event) ([]uint64, error)                 // 与业务写同事务
    Read(ctx context.Context, fromSeq uint64, limit int, f Filter) ([]Event, uint64, error)
    Subscribe(ctx context.Context, f Filter, fromSeq uint64) (<-chan Event, error) // 有界；溢出 lag/resync
    Head(ctx context.Context) (uint64, error)                                       // 当前最大 seq
}

// EventBus 是 EventLog 之上的进程内扇出（WS/SSE 投影 + 进程内信号），不持久化。
type EventBus interface {
    Publish(ctx context.Context, events ...Event) error
    Subscribe(ctx context.Context, f Filter) (Subscription, error)
}

type Subscription interface {
    Events() <-chan Event
    Ack(ctx context.Context, seq uint64) error // 推进 per-subscription 游标
    Close() error
}
```

### 3.6 Outbox（P0）

状态变更同事务入 outbox，dispatcher 至少一次外发（[02 §4](../docs/02-architecture.md)）。

```go
type Outbox interface {
    Enqueue(ctx context.Context, d Delivery) error                  // 与资源写同事务
    Claim(ctx context.Context, lease time.Duration, limit int) ([]Delivery, error)
    Ack(ctx context.Context, id string) error
    Nack(ctx context.Context, id string, retryAt time.Time, dead bool) error // 退避或死信
}

type Delivery struct {
    ID          string
    Kind        string // callback|websocket|...
    SubscriptionID string
    Event        Event
    Attempts    int
    NextAttempt time.Time
}
```

### 3.7 ResourceStore（P0）

资源 CRUD + generation/CAS，事务边界（[02 §10](../docs/02-architecture.md)、[03](../docs/03-domain-model.md)）。

```go
type ResourceStore interface {
    Get(ctx context.Context, ref ResourceRef) (Resource, error)
    Put(ctx context.Context, r Resource, expectedGeneration uint64) (uint64, error) // CAS；0 = 创建
    Delete(ctx context.Context, ref ResourceRef) error
    List(ctx context.Context, ref ResourceRef, cursor string, limit int) ([]Resource, string, error)
    Tx(ctx context.Context, fn func(Tx) error) error // 单事务：资源行 + generation++ + 事件 + outbox
}

type Tx interface {
    Get(ctx context.Context, ref ResourceRef) (Resource, error)
    Put(ctx context.Context, r Resource, expectedGeneration uint64) (uint64, error)
    AppendEvent(ctx context.Context, e Event) (uint64, error)
    EnqueueOutbox(ctx context.Context, d Delivery) error
    AppendAudit(ctx context.Context, a AuditRecord) error
}
```

### 3.8 IdempotencyStore（P0）

`(scope, key)` 去重，24h 保留；同 key 异 body 冲突（[04 §1.3](../docs/04-api-contract.md)）。

```go
type IdempotencyStore interface {
    Begin(ctx context.Context, scope IdemScope, key string, bodyHash string) (IdemResult, error)
    Complete(ctx context.Context, scope IdemScope, key string, resp StoredResponse) error
    Abandon(ctx context.Context, scope IdemScope, key string) error
}

type IdemScope struct { WorkspaceID, EnvironmentID, Method, Path string }

type IdemResult struct {
    Hit      bool            // true = 已有结果
    Conflict bool            // true = 同 key 异 body → 409 idempotency_conflict
    Stored   *StoredResponse
}
```

### 3.9 SecretResolver（P0）

`env:` / `file:` / `cred://` 解析，使用点解引用、fail closed（[14 §11](../docs/14-config-reference.md)）。

```go
type SecretResolver interface {
    Resolve(ctx context.Context, ref string) (Secret, error) // 缺失 → ErrRejected(secret_unresolved)
    Present(ctx context.Context, ref string) (bool, error)   // 仅存在性（API/MCP 返回用）
    Rotate(ctx context.Context, sc CredScope, plaintext []byte) (version int, err error) // cred:// 写入一次
}

type Secret struct {
    Ref    string // 引用名，错误只报此名，绝不回显值
    Value  []byte // 仅使用点可见
    Source string // env|file|cred
}
```

### 3.10 ConfigProvider（已形式化，搬运）

（[02 §5.2.6](../docs/02-architecture.md)、[17 §3.1](../docs/17-interface-catalog.md)）

```go
type ConfigProvider interface {
    Name() string
    Capabilities() ConfigCapabilities
    Load(ctx context.Context) (Snapshot, error)
    Watch(ctx context.Context) (<-chan Change, error)            // Capabilities.Watch=false → nil
    Publish(ctx context.Context, snap Snapshot) error            // Writeback=false → no-op
    Export(ctx context.Context, opts ExportOptions) (Bundle, error)
}

type ConfigCapabilities struct { Watch, Writeback, CAS, Namespaces bool }
```

### 3.11 SchemaRegistry（P0）

配置 / API / MCP 共用校验（[02 §5.2](../docs/02-architecture.md)、[14](../docs/14-config-reference.md)）。

```go
type SchemaRegistry interface {
    Validate(ctx context.Context, kind string, raw []byte) (Document, error) // 失败 → ErrRejected{Pointers}
    ResolveRefs(ctx context.Context, doc Document) error                     // 跨文件引用；JSON Pointer
}
```

### 3.12 Authenticator / Authorizer / RateLimiter（P0）

面×凭据×scope×环境（[07](../docs/07-security-ops.md)、[12 §6](../docs/12-access-plane.md)、[09 §5.4](../docs/09-config-and-mcp.md)）。

```go
type Authenticator interface {
    Authenticate(ctx context.Context, cred Credential) (Principal, error) // 失败 → ErrUnauthorized(401)
}

type Authorizer interface {
    Authorize(ctx context.Context, p Principal, action Action, ref ResourceRef) error // 越权 403 / 跨环境 404
}

type RateLimiter interface {
    Allow(ctx context.Context, key RateKey) (Decision, error) // 超限 → ErrConflict(rate_limited)+retry_after
}

type Principal struct {
    Kind        string // api_key|oidc|mcp_token|hmac|mtls
    WorkspaceID string
    EnvironmentID string
    Scopes      []string // sessions:read, triggers:*, supervision:*, mcp:self|operator|admin …
    SessionID   string   // mcp_token 绑定
}

type Decision struct { Allowed bool; RetryAfter time.Duration; Remaining int }
```

### 3.13 SenderTransport（P0）

（[05 §3](../docs/05-mechanisms.md)）email / webhook 共用 Message。

```go
type SenderTransport interface {
    Type() string // email|webhook
    Send(ctx context.Context, msg Message) (DeliveryReceipt, error) // 仅 timeout/5xx/429 可重试
    Verify(ctx context.Context, s Sender) error                    // SPF/DKIM/DMARC / URL 策略
}
```

### 3.14 ApprovalService（P0）

（[03 §7 Approval](../docs/03-domain-model.md)）

```go
type ApprovalService interface {
    Request(ctx context.Context, req ApprovalRequest) (ApprovalID, error)
    Decide(ctx context.Context, id ApprovalID, d ApprovalDecision) error // 仅人/策略；agent 无此工具
    Get(ctx context.Context, id ApprovalID) (Approval, error)
    Expire(ctx context.Context, now time.Time) error               // 超时 deny；回合结束撤销未决
}
```

### 3.15 WebhookMatcher（P0）

（[05 §2](../docs/05-mechanisms.md)、[FR-W5](../docs/11-prd.md)）

```go
type WebhookMatcher interface {
    Match(ctx context.Context, env EnvScope, d WebhookDelivery) ([]TriggerRef, error) // endpoint+method+JSONPath
}
```

### 3.15a WebhookIngress（P0，入站流水线）

封装「验签 → 去重持久化 → 匹配 → 注入回合」，由 **webhook-matcher** 实现、由**接入面 api** 调用；api 不 import 实现包。`Ingest` 绝不同步调用 agent，只入队（W4）。`Replay` 对已存 delivery 重新匹配并注入，**不重新验签**（W7）。

```go
type WebhookIngress interface {
    Ingest(ctx context.Context, endpointKey string, req IngressRequest) (IngressResult, error)
    Replay(ctx context.Context, deliveryID string) (IngressResult, error)
}

type IngressRequest struct { Method, Path string; Headers map[string][]string; Body []byte }
type IngressResult struct { DeliveryID, Status string; HTTPStatus int }
```

### 3.15b WebhookStore（P0，端点管理）

`WebhookStore` 是接入面的 webhook endpoint CRUD 与 delivery 读取（审计/replay）端口，由 **webhook-matcher** 实现。

```go
type WebhookStore interface {
    CreateEndpoint(ctx context.Context, ep WebhookEndpoint) (WebhookEndpoint, error)
    GetEndpoint(ctx context.Context, workspaceID, environmentID, id string) (WebhookEndpoint, error)
    ListEndpoints(ctx context.Context, workspaceID, environmentID string) ([]WebhookEndpoint, error)
    GetDelivery(ctx context.Context, workspaceID, environmentID, deliveryID string) (WebhookDeliveryRecord, error)
}
```

### 3.16 ChannelModule / ChannelHost（P0，通道）

（[02 §7](../docs/02-architecture.md)、[05 §4.9](../docs/05-mechanisms.md)）三种形态（`builtin`/`source`/`process`）实现同一逻辑接口；Host 不链接平台 SDK。

```go
type ChannelModule interface {
    Manifest() ModuleManifest                              // builtin|source|process
    Hello(ctx context.Context) (ModuleCapabilities, error) // process 形态握手
    Start(ctx context.Context, cfg BindingConfig) error
    Stop(ctx context.Context, reason string) error
    Send(ctx context.Context, out Outbound) (DeliveryReceipt, error)
    Subscribe(ctx context.Context, b BindingRef) (<-chan Inbound, error)
    Unsubscribe(ctx context.Context, b BindingRef) error
    Health(ctx context.Context) (ModuleHealth, error)
}

type ChannelHost interface {
    Register(ctx context.Context, m ChannelModule) error
    Start(ctx context.Context, channelID string) error
    Stop(ctx context.Context, channelID string, reason string) error
    Ingest(ctx context.Context, in Inbound) error   // → channel.inbound → binding → 注入
    Deliver(ctx context.Context, out Outbound) error // 5 类有序有界队列
}
```

契约：模块只由管理员安装/注册；`process` 崩溃只置该 channel `failed`；单向通道必须显式声明，Sentinel 不得作为回复入口。

### 3.17 SentinelEvaluator（P0，监督）

（[02 §9](../docs/02-architecture.md)、[05 §5](../docs/05-mechanisms.md)、[15 §7.1](../docs/15-pause-vs-done.md)）

```go
type SentinelEvaluator interface {
    Tick(ctx context.Context, now time.Time) ([]EvaluationResult, error) // 轮询 waiting 会话
    Evaluate(ctx context.Context, sessionID string, now time.Time) (EvaluationResult, error)
}

type ClassifyFn func(ctx context.Context, in ClassifyInput) (ClassifyResult, error)
```

契约：判定顺序「硬阻塞 → 预算耗尽 → `response_duplicate`（loop breaker）→ 分类器」；完成只来自显式声明；detector/classifier 不联网、不调 LLM。

### 3.18 Notifier（P0，通知）

（[17 §3.3](../docs/17-interface-catalog.md)、[05 §5.12.6](../docs/05-mechanisms.md)）

```go
type Notifier interface {
    Send(ctx context.Context, n NotificationEnvelope) (DeliveryReceipt, error)
}

type ReplySink func(ctx context.Context, r Reply) error
```

契约：Notifier 无策略、无状态、不直连 DB/EventLog/session；失败 fail-safe，只能「不动作 / 保持 open」；不变量 K1–K6。

### 3.19 MCPToolAdapter（P0，MCP 工具）

（[09 §5.3](../docs/09-config-and-mcp.md)）

```go
type MCPToolAdapter interface {
    Generate(ctx context.Context, spec ToolSpec) ([]ToolDescriptor, error) // OpenAPI → 工具
    Invoke(ctx context.Context, p Principal, tool string, args []byte) (ToolResult, error)
}
```

契约：输出有界/脱敏；不暴露禁止工具与内部错误；scope 随 `Principal`；工具目录 ↔ OpenAPI 对账进 CI。

### 3.20 PluginHost（P0，插件宿主）

（[05 §4.9](../docs/05-mechanisms.md)）

```go
type PluginHost interface {
    Install(ctx context.Context, spec PluginSpec) (PluginID, error)
    Start(ctx context.Context, id PluginID) error
    Stop(ctx context.Context, id PluginID, reason string) error
    Upgrade(ctx context.Context, id PluginID, spec PluginSpec) error
    Health(ctx context.Context, id PluginID) (ModuleHealth, error)
}
```

契约：`builtin`/`source`/`process` 三形态；注册、协议/能力协商、生命周期、隔离、版本与安全点热更新；agent/MCP 不能安装或改 argv。

### 3.21 CLI（P0，薄客户端）

（[04](../docs/04-api-contract.md)、[12 §6](../docs/12-access-plane.md)）

```go
type CLI interface {
    Run(ctx context.Context, argv []string, stdin io.Reader, stdout, stderr io.Writer) (ExitCode, error)
}
```

契约：命令↔API 映射；全局参数（`--env`/`--workspace`/`--token`）；稳定退出码；`--follow` 续传；token 存 keychain/0600。

### 3.22 Observer / Health（P0，可观测）

（[07 §8](../docs/07-security-ops.md)、[17 §4](../docs/17-interface-catalog.md)）

```go
type Observer interface {
    Event(ctx context.Context, name string, attrs map[string]any)
    Span(ctx context.Context, name string) (context.Context, func())
    Metric(ctx context.Context, name string, value float64, labels map[string]string)
}

type Health interface {
    Check(ctx context.Context) (HealthReport, error) // /healthz /readyz /metrics
}
```

契约：可观测调用不阻塞请求关键路径；属性脱敏；导出缓冲有界。

### 3.23 ObjectStore（P0，对象存储）

（[02 §10](../docs/02-architecture.md)）事件只存 `storage_ref`，大对象走对象存储。

```go
type ObjectStore interface {
    Put(ctx context.Context, r io.Reader, meta ObjectMeta) (ObjectRef, error) // 内容寻址
    Get(ctx context.Context, ref ObjectRef) (io.ReadCloser, error)
    Stat(ctx context.Context, ref ObjectRef) (ObjectMeta, error)
    Delete(ctx context.Context, ref ObjectRef) error
}
```

契约：v1 本地对象目录（可选 S3）；内容寻址去重；大小上限；按引用计数/保留策略回收。

## 4. 端口 → 错误码映射

| 端口/场景 | 哨兵/错误码 | HTTP | 依据 |
| --- | --- | --- | --- |
| TurnQueue.Enqueue 满 | `queue_full` | 429 | [error-catalog §2](../contracts/error-catalog.md) |
| TurnQueue idempotency 异体 | `idempotency_conflict` | 409 | §1 |
| ResourceStore.Put CAS 失败 | `precondition_failed` / `config_conflict` | 412/409 | §1/§10 |
| ConfigProvider 冲突 | `ErrConflict` → `config_conflict` | 409 | §10 |
| SchemaRegistry 校验失败 | `ErrRejected` → `validation_failed`/`config_invalid` | 422 | §1/§10 |
| SecretResolver 缺失 | `secret_unresolved` | 422 | §10 |
| Authenticator 失败 | `unauthorized` | 401 | §1 |
| Authorizer 越权/跨环境 | `insufficient_scope`/`forbidden`/`not_found` | 403/404 | §1 |
| RateLimiter 超限 | `rate_limited` | 429 | §1 |
| Supervisor resume 失败 | `session_not_resumable` | 409 | §2 |
| ApprovalService 自批 | `forbidden` | 403 | §1（agent 无 decide 工具，[FR-MCP3](../docs/11-prd.md)） |

## 5. 验收判据

- **P1**：§3.1–§3.23 的全部端口均有 `type Xxx interface {` 定义，且每个接口块含至少一个 `ctx context.Context` 首参方法。
- **P2**：所有返回错误的端口方法，其错误可映射到 §4 的稳定 `code`；实现测试断言哨兵错误可被 `errors.Is` 识别。
- **P3**：`go vet` / `go build` 通过；端口包只含接口与契约类型，不含实现或 `os`/`database/sql` 导入。
- **P4**：`go list -deps internal/config/reconciler` 不含 `os`/`fsnotify`/`database/sql`（[layering §2](layering-and-modules.md) 约束 4）。
- **P5**：`EventLog.Append` 与业务写处于同一事务（`ResourceStore.Tx` 内调用），测试断言回滚时事件不落库。
