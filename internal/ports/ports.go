package ports

import (
	"context"
	"io"
	"time"
)

// ACPConn is the JSON-RPC connection from client to an external ACP agent.
// It is supplied to an AgentAdapter; implementations live in agent-adapter.
type ACPConn interface {
	Call(ctx context.Context, method string, params any, result any) error
	Close() error
}

// 3.1 AgentAdapter isolates how an agent implementation is launched/negotiated.
type AgentAdapter interface {
	Key() string
	Command(spec AgentSpec) (argv []string, err error)
	Environment(ctx context.Context, spec AgentSpec) (env []string, err error)
	Negotiate(ctx context.Context, conn ACPConn) (AgentCapabilities, error)
	Resume(ctx context.Context, conn ACPConn, acpSessionID string, cwd string, from uint64) error
	Load(ctx context.Context, conn ACPConn, acpSessionID string, cwd string) error
}

// MCPResumeAdapter is the optional AgentAdapter capability used when the
// supervisor re-injects session-scoped MCP servers on resume/load. Adapters
// that predate MCP re-injection do not implement it; the supervisor then fails
// resume closed instead of silently resuming without the server. Implementations
// must never fall back to a resume/load request that omits servers.
type MCPResumeAdapter interface {
	ResumeWithMCP(ctx context.Context, conn ACPConn, acpSessionID string, cwd string, from uint64, servers []map[string]any) error
	LoadWithMCP(ctx context.Context, conn ACPConn, acpSessionID string, cwd string, servers []map[string]any) error
}

// 3.2 Supervisor owns resident process/session lifecycle and turn execution.
type Supervisor interface {
	Ensure(ctx context.Context, spec SessionSpec) (SessionHandle, error)
	Prompt(ctx context.Context, sessionID string, in TurnInput) (TurnID, error)
	Cancel(ctx context.Context, turnID string) error
	Resume(ctx context.Context, sessionID string) error
	// SetConfigOption sends ACP session/set_config_option for a resident (or
	// resumable) session. An agent without the configOptions capability, or one
	// that rejects the option, yields a structured 422; the failure never
	// changes the session's status or closes its process.
	SetConfigOption(ctx context.Context, sessionID, configID string, value any) (ConfigOptionResult, error)
	// Suspend reclaims the agent process while keeping the session resumable
	// (idle reclaim). It refuses while a turn is active.
	Suspend(ctx context.Context, sessionID string) error
	Close(ctx context.Context, sessionID string) error
	Snapshot(ctx context.Context, sessionID string) (SessionSnapshot, error)
	Complete(ctx context.Context, sessionID string, decl CompletionDecl) error
	// Park moves an idle session to status=waiting with a park reason so the
	// Sentinel picks it up as a candidate (docs/15 §2). It is the explicit
	// human/policy park source; turn-end parking is automatic for supervised
	// sessions. A session with a running turn is refused.
	Park(ctx context.Context, sessionID, waitReason string) error
	// SessionScope returns the (workspace, environment) that own a session so the
	// access plane can reject cross-tenant by-id access with 404 (D1). ok=false
	// means the session is unknown to this runtime.
	SessionScope(ctx context.Context, sessionID string) (EnvScope, bool)
	// TurnScope returns the (workspace, environment) that own the session a turn
	// belongs to (D1). ok=false means the turn is unknown or not currently owned.
	TurnScope(ctx context.Context, turnID string) (EnvScope, bool)
}

// 3.3 TurnQueue is per-session FIFO, single-active, bounded, leased.
type TurnQueue interface {
	Enqueue(ctx context.Context, sessionID string, in TurnInput) (TurnID, error)
	Claim(ctx context.Context, sessionID string, lease time.Duration) (Turn, error)
	Ack(ctx context.Context, turnID string, res TurnResult) error
	Nack(ctx context.Context, turnID string, retry bool) error
	Depth(ctx context.Context, sessionID string) (int, error)
	ReapExpired(ctx context.Context, now time.Time) ([]TurnID, error)
}

// 3.4 Scheduler computes next fire time, claims due runs, injects turns.
type Scheduler interface {
	Next(ctx context.Context, spec TriggerSchedule, from time.Time) (time.Time, error)
	ClaimDue(ctx context.Context, now time.Time, limit int) ([]TriggerRun, error)
	Complete(ctx context.Context, runID string, res RunResult) error
	Reload(ctx context.Context, triggerID string) error
}

// 3.5 EventLog appends and reads by cursor; EventBus fans out in-process.
type EventLog interface {
	Append(ctx context.Context, events []Event) ([]uint64, error)
	Read(ctx context.Context, fromSeq uint64, limit int, f Filter) ([]Event, uint64, error)
	Subscribe(ctx context.Context, f Filter, fromSeq uint64) (<-chan Event, error)
	Head(ctx context.Context) (uint64, error)
}

// Subscription is a live EventBus subscription.
type Subscription interface {
	Events() <-chan Event
	Ack(ctx context.Context, seq uint64) error
	Close() error
}

// EventBus is the in-process fan-out over EventLog (not persisted).
type EventBus interface {
	Publish(ctx context.Context, events ...Event) error
	Subscribe(ctx context.Context, f Filter) (Subscription, error)
}

// 3.6 Outbox enqueues with the business write, dispatches at-least-once.
type Outbox interface {
	Enqueue(ctx context.Context, d Delivery) error
	Claim(ctx context.Context, lease time.Duration, limit int) ([]Delivery, error)
	Ack(ctx context.Context, id string) error
	Nack(ctx context.Context, id string, retryAt time.Time, dead bool) error
}

// 3.7 ResourceStore is CRUD + generation/CAS with transaction boundaries.
type ResourceStore interface {
	Get(ctx context.Context, ref ResourceRef) (Resource, error)
	Put(ctx context.Context, r Resource, expectedGeneration uint64) (uint64, error)
	Delete(ctx context.Context, ref ResourceRef) error
	List(ctx context.Context, ref ResourceRef, cursor string, limit int) ([]Resource, string, error)
	Tx(ctx context.Context, fn func(Tx) error) error
}

// Tx is a single-writer transaction: resource row + generation++ + event + outbox.
type Tx interface {
	Get(ctx context.Context, ref ResourceRef) (Resource, error)
	Put(ctx context.Context, r Resource, expectedGeneration uint64) (uint64, error)
	AppendEvent(ctx context.Context, e Event) (uint64, error)
	EnqueueOutbox(ctx context.Context, d Delivery) error
	AppendAudit(ctx context.Context, a AuditRecord) error
}

// 3.8 IdempotencyStore dedups (scope,key) for 24h; same key different body=409.
type IdempotencyStore interface {
	Begin(ctx context.Context, scope IdemScope, key string, bodyHash string) (IdemResult, error)
	Complete(ctx context.Context, scope IdemScope, key string, resp StoredResponse) error
	Abandon(ctx context.Context, scope IdemScope, key string) error
}

// 3.9 SecretResolver resolves env:/file:/cred:// at the use point, fail-closed.
type SecretResolver interface {
	Resolve(ctx context.Context, ref string) (Secret, error)
	Present(ctx context.Context, ref string) (bool, error)
	Rotate(ctx context.Context, sc CredScope, plaintext []byte) (version int, err error)
}

// 3.10 ConfigProvider is the media-neutral config source (file/db).
type ConfigProvider interface {
	Name() string
	Capabilities() ConfigCapabilities
	Load(ctx context.Context) (Snapshot, error)
	Watch(ctx context.Context) (<-chan Change, error)
	Publish(ctx context.Context, snap Snapshot) error
	Export(ctx context.Context, opts ExportOptions) (Bundle, error)
}

// ConfigBundleWriter is the optional whole-bundle write capability of a
// ConfigProvider whose media can persist documents. WriteBundle commits the
// supplied set as the media snapshot; CommitBundle advances the generation only
// after the caller has projected the bundle successfully, so a failed
// projection can restore the previous media without minting a generation.
type ConfigBundleWriter interface {
	WriteBundle(ctx context.Context, files map[string][]byte) error
	CommitBundle()
}

// 3.11 SchemaRegistry validates and resolves refs for config/API/MCP docs.
type SchemaRegistry interface {
	Validate(ctx context.Context, kind string, raw []byte) (Document, error)
	ResolveRefs(ctx context.Context, doc Document) error
}

// 3.12 Authenticator / Authorizer / RateLimiter (surface × credential × scope).
type Authenticator interface {
	Authenticate(ctx context.Context, cred Credential) (Principal, error)
}

type Authorizer interface {
	Authorize(ctx context.Context, p Principal, action Action, ref ResourceRef) error
}

type RateLimiter interface {
	Allow(ctx context.Context, key RateKey) (Decision, error)
}

// 3.12b WorkspaceQuota enforces FR-OPS3 workspace hard limits. The public API
// boundary calls Check before a quota-bearing side effect (session create,
// turn enqueue). A denial returns Allowed=false with a positive RetryAfter; an
// error fails the request closed (503) rather than admitting it.
type WorkspaceQuota interface {
	Check(ctx context.Context, env EnvScope, scope QuotaScope) (Decision, error)
}

// 3.13 SenderTransport delivers messages over email/webhook.
type SenderTransport interface {
	Type() string
	Send(ctx context.Context, msg Message) (DeliveryReceipt, error)
	Verify(ctx context.Context, s Sender) error
}

// 3.14 ApprovalService manages approval request→decide→expire state.
type ApprovalService interface {
	Request(ctx context.Context, req ApprovalRequest) (ApprovalID, error)
	Decide(ctx context.Context, id ApprovalID, d ApprovalDecision) error
	Get(ctx context.Context, id ApprovalID) (Approval, error)
	Expire(ctx context.Context, now time.Time) error
	// ListRules returns the effective remembered rules for one environment.
	// Rules are revocable through DeleteRule (FR-A5).
	ListRules(ctx context.Context, env EnvScope, limit int) ([]ApprovalRule, error)
	DeleteRule(ctx context.Context, env EnvScope, tool string) error
}

// 3.15 WebhookMatcher matches a verified delivery to triggers.
type WebhookMatcher interface {
	Match(ctx context.Context, env EnvScope, d WebhookDelivery) ([]TriggerRef, error)
}

// 3.15a WebhookIngress is the inbound webhook pipeline: verify signature,
// dedup-persist a delivery, match triggers, and inject turns. It is implemented
// by webhook-matcher and called by the access plane; the access plane never
// imports the implementation. Ingest must never call an agent — it only enqueues.
type WebhookIngress interface {
	Ingest(ctx context.Context, endpointKey string, req IngressRequest) (IngressResult, error)
	// Replay re-runs matching/injection for a stored delivery without
	// re-verifying the signature (design W7).
	Replay(ctx context.Context, deliveryID string) (IngressResult, error)
}

// 3.16 ChannelModule / ChannelHost (builtin/source/process share one interface).
type ChannelModule interface {
	Manifest() ModuleManifest
	Hello(ctx context.Context) (ModuleCapabilities, error)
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
	Ingest(ctx context.Context, in Inbound) error
	Deliver(ctx context.Context, out Outbound) error
}

// 3.17 SentinelEvaluator — poll waiting sessions; completion is declared only.
type SentinelEvaluator interface {
	Tick(ctx context.Context, now time.Time) ([]EvaluationResult, error)
	Evaluate(ctx context.Context, sessionID string, now time.Time) (EvaluationResult, error)
}

// ClassifyFn is the injectable classifier; failures must not trigger action.
type ClassifyFn func(ctx context.Context, in ClassifyInput) (ClassifyResult, error)

// 3.18 Notifier sends notifications; policy-free, stateless, fail-safe.
type Notifier interface {
	Send(ctx context.Context, n NotificationEnvelope) (DeliveryReceipt, error)
}

// ReplySink routes a human reply back to a session.
type ReplySink func(ctx context.Context, r Reply) error

// 3.19 MCPToolAdapter generates tools from OpenAPI and invokes them by scope.
type MCPToolAdapter interface {
	Generate(ctx context.Context, spec ToolSpec) ([]ToolDescriptor, error)
	Invoke(ctx context.Context, p Principal, tool string, args []byte) (ToolResult, error)
}

// 3.20 PluginHost hosts builtin/source/process plugins with hot upgrade.
type PluginHost interface {
	Install(ctx context.Context, spec PluginSpec) (PluginID, error)
	Start(ctx context.Context, id PluginID) error
	Stop(ctx context.Context, id PluginID, reason string) error
	Upgrade(ctx context.Context, id PluginID, spec PluginSpec) error
	Health(ctx context.Context, id PluginID) (ModuleHealth, error)
}

// 3.21 CLI is a thin client mapping commands to the /v1 API.
type CLI interface {
	Run(ctx context.Context, argv []string, stdin io.Reader, stdout, stderr io.Writer) (ExitCode, error)
}

// 3.22 Observer / Health; calls must not block the request path.
type Observer interface {
	Event(ctx context.Context, name string, attrs map[string]any)
	Span(ctx context.Context, name string) (context.Context, func())
	Metric(ctx context.Context, name string, value float64, labels map[string]string)
}

type Health interface {
	Check(ctx context.Context) (HealthReport, error)
}

// 3.23 ObjectStore is content-addressed large-object storage.
type ObjectStore interface {
	Put(ctx context.Context, r io.Reader, meta ObjectMeta) (ObjectRef, error)
	Get(ctx context.Context, ref ObjectRef) (io.ReadCloser, error)
	Stat(ctx context.Context, ref ObjectRef) (ObjectMeta, error)
	Delete(ctx context.Context, ref ObjectRef) error
}
