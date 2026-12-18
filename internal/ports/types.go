package ports

import "time"

// This file holds the contract value types referenced by the port interfaces.
// Types fully specified in port-contracts.md are reproduced faithfully; types
// referenced only by name there are given minimal, intent-revealing shapes.

// ResourceRef locates a resource with dual scope. Cross-environment access is
// forced to not_found by the store layer.
type ResourceRef struct {
	WorkspaceID   string
	EnvironmentID string
	Kind          string
	Key           string
}

// Filter narrows event/resource reads by type prefix, session and debug.
type Filter struct {
	TypePrefix string
	SessionID  string
	Debug      bool
}

// EventTypeStreamLag is the synthetic, non-durable marker a subscription emits
// when its bounded buffer overflows. It is never persisted or projected as a
// normal event; the access plane converts it into a resync (FR-E4).
const EventTypeStreamLag = "stream.lag"

// Event is the in-process form of contracts/event-catalog.md envelopes.
type Event struct {
	ID            string         `json:"id"`
	Seq           uint64         `json:"seq"`
	WorkspaceID   string         `json:"workspace_id"`
	EnvironmentID string         `json:"environment_id"`
	SessionID     string         `json:"session_id,omitempty"`
	TurnID        string         `json:"turn_id,omitempty"`
	Type          string         `json:"type"`
	OccurredAt    time.Time      `json:"occurred_at"`
	Data          map[string]any `json:"data,omitempty"`
	TraceID       string         `json:"trace_id,omitempty"`
	StorageRef    string         `json:"storage_ref,omitempty"`
}

// Resource is a stored resource row plus its CAS generation.
type Resource struct {
	Ref        ResourceRef
	Generation uint64
	Spec       map[string]any
	CreatedAt  time.Time
	UpdatedAt  time.Time
}

// AuditRecord is one append-only audit entry (resource-store owns the table).
type AuditRecord struct {
	ID            string
	WorkspaceID   string
	EnvironmentID string
	Surface       string
	Actor         string
	Action        string
	Resource      string
	Result        string
	IP            string
	UserAgent     string
	RequestID     string
	// Detail is an optional JSON object (text) with event-specific context.
	// Config export/apply put operator/source/target/diff here; it must never
	// contain resolved secret values.
	Detail    string
	CreatedAt time.Time
}

// SessionFilter narrows a session list query (GET /v1/sessions). Empty fields
// are unset; After is an opaque cursor from the previous page.
type SessionFilter struct {
	Status  string
	AgentID string
	After   string
	Limit   int
}

// AuditFilter narrows an audit list query (D3). Empty/zero fields are unset.
// Before is an opaque created_at|id cursor (exclusive), returned as next_cursor.
type AuditFilter struct {
	Actor    string
	Resource string
	Action   string
	From     time.Time
	To       time.Time
	Before   string
	Limit    int
}

// UsageQuery selects an aggregate over usage_record (D3). GroupBy is one of
// day|session|agent; zero From/To are unbounded.
type UsageQuery struct {
	GroupBy   string
	SessionID string
	AgentID   string
	From      time.Time
	To        time.Time
	Limit     int
}

// Delivery is a durable outbox item awaiting at-least-once dispatch.
type Delivery struct {
	ID             string
	Kind           string
	SubscriptionID string
	Event          Event
	Attempts       int
	NextAttempt    time.Time
}

// Usage is a turn/session usage snapshot. Reported distinguishes "the agent
// actually supplied token usage" from "no usage was reported": an unreported
// turn must never be accounted as zero consumption.
type Usage struct {
	InputTokens       int64   `json:"input_tokens"`
	OutputTokens      int64   `json:"output_tokens"`
	CachedInputTokens int64   `json:"cached_input_tokens"`
	ActiveMinutes     int64   `json:"active_minutes"`
	Turns             int64   `json:"turns"`
	CostUSD           float64 `json:"cost_usd"`
	CostStatus        string  `json:"cost_status,omitempty"`
	Currency          string  `json:"currency,omitempty"`
	Reported          bool    `json:"tokens_reported"`
	Model             string  `json:"model,omitempty"`
	Provider          string  `json:"provider,omitempty"`
	// ContextUsed/ContextSize come from ACP usage_update (context occupancy),
	// which is NOT token billing usage and is reported separately.
	ContextUsed int64 `json:"context_used,omitempty"`
	ContextSize int64 `json:"context_size,omitempty"`
}

// TypedError is the structured failure carried by a TurnResult.
type TypedError struct {
	Code       string
	Message    string
	HTTPStatus int
	Pointers   []string
	RetryAfter time.Duration
}

// AgentSpec is how one agent implementation is launched and negotiated.
type AgentSpec struct {
	// AgentKey is the workspace-unique agent key (agent.key); Adapter is the
	// adapter template name used to launch it.
	AgentKey      string
	WorkspaceID   string
	EnvironmentID string
	Adapter       string
	Argv          []string
	CWD           string
	EnvAllow      []string
	EnvBlock      []string
	AuthRef       string
	AccessMode    string // managed|gateway|both
}

// AgentCapabilities is the negotiated capability snapshot after initialize.
type AgentCapabilities struct {
	ProtocolVersion string
	Resume          bool
	LoadSession     bool
	MCP             bool
	ConfigOptions   bool
	Elicitation     bool
	Raw             map[string]any
}

// SessionSpec creates or proxies a resident session.
type SessionSpec struct {
	WorkspaceID        string
	EnvironmentID      string
	AgentKey           string
	Mode               string // managed|gateway
	Workdir            string
	PermissionPolicy   string
	SupervisionEnabled bool
	Metadata           map[string]any
}

// SessionPatch is the runtime-mutable session projection. Nil pointer fields
// are unchanged; metadata replaces the whole object (PATCH semantics).
//
// PermissionPolicy and SupervisionEnabled are runtime policy fields: the
// runtime applies them to the in-memory supervisor record (so subsequent
// decisions use the new value) and to the durable agent_session row in the same
// request. SupervisionEnabled additionally rewrites the evaluator's
// per-session supervision policy, because Sentinel reads that table rather than
// the agent_session flag.
type SessionPatch struct {
	Name               *string
	Metadata           map[string]any
	PermissionPolicy   *string
	SupervisionEnabled *bool
}

// SessionHandle is returned by Supervisor.Ensure.
type SessionHandle struct {
	SessionID string
	Status    string
}

// SessionSnapshot is the WS session.snapshot projection.
type SessionSnapshot struct {
	SessionID  string `json:"session_id"`
	Status     string `json:"status"`
	WaitReason string `json:"wait_reason,omitempty"`
	Depth      int    `json:"depth"`
	Usage      Usage  `json:"usage"`
}

// ConfigOptionResult is the agent's session/set_config_option projection: the
// full ACP configOptions catalog with the newly applied currentValue. The
// entries stay maps because ACP option values are extensible (select values,
// booleans, and custom `_` types), which acp_prod must round-trip without
// reinterpreting.
type ConfigOptionResult struct {
	ConfigOptions []map[string]any
}

// TurnInput is one unit of work injected into a session queue.
type TurnInput struct {
	Text           string
	Resources      []ResourceRef
	Source         string // api|web|trigger|webhook|channel|email|supervision|...
	IdempotencyKey string
	TraceID        string
}

// TurnID identifies a queued/running turn.
type TurnID string

// Turn is a claimed queue entry.
type Turn struct {
	ID        string
	SessionID string
	Status    string
	Input     TurnInput
	QueuedAt  time.Time
}

// TurnResult is the terminal outcome of a turn.
type TurnResult struct {
	StopReason    string // end_turn|max_tokens|max_turn_requests|refusal|cancelled|error
	Usage         Usage
	OutputSummary string
	// ToolSequence is the ordered tool identifiers invoked inside this turn
	// (bounded, no raw arguments). It lets the deterministic response_duplicate
	// detector compare tool-call loops without reading agent-side state.
	ToolSequence []string
	Err          *TypedError
}

// CompletionDecl is an explicit completion declaration (agent or human).
type CompletionDecl struct {
	Summary       string
	PendingTurnID string
	By            string // agent|human
}

// TriggerSchedule is the schedule half of a trigger.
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

// TriggerRun is a claimed due trigger execution.
type TriggerRun struct {
	ID           string
	TriggerID    string
	ScheduledFor time.Time
	CatchUp      bool
}

// RunResult is the terminal outcome of a trigger run.
type RunResult struct {
	Status string
	Error  string
}

// IdemScope scopes an idempotency key.
type IdemScope struct {
	WorkspaceID   string
	EnvironmentID string
	Method        string
	Path          string
}

// StoredResponse is a cached idempotent response.
type StoredResponse struct {
	StatusCode int
	Headers    map[string]string
	Body       []byte
}

// IdemResult is the outcome of IdempotencyStore.Begin.
type IdemResult struct {
	Hit      bool
	Conflict bool
	Stored   *StoredResponse
}

// Secret is a resolved credential; Value is visible only at the use point.
type Secret struct {
	Ref    string
	Value  []byte
	Source string // env|file|cred
}

// CredScope names a cred:// credential for rotation.
type CredScope struct {
	WorkspaceID   string
	EnvironmentID string
	Name          string
}

// ConfigCapabilities advertises what a ConfigProvider can do.
type ConfigCapabilities struct {
	Watch      bool
	Writeback  bool
	CAS        bool
	Namespaces bool
}

// Snapshot is a provider-neutral config snapshot.
type Snapshot struct {
	Generation uint64
	Hash       string
	Files      map[string][]byte
}

// Change is a watch notification from a ConfigProvider.
type Change struct {
	Path string
	Kind string // add|update|delete
}

// ExportOptions scopes a config export.
type ExportOptions struct {
	WorkspaceID   string
	EnvironmentID string
}

// Bundle is an exported set of config documents.
type Bundle struct {
	Documents map[string][]byte
}

// ConfigConflict preserves both sides of a file/API CAS conflict so a later
// resolution can pick either version without silently overwriting one. The
// losing side is the file-provider candidate that failed the store CAS; the
// current side is the committed resource document that won. Documents are raw
// config text and never resolved secret values (docs/09 §3.3).
type ConfigConflict struct {
	ID                 string
	Key                string
	Kind               string
	FilePath           string
	FileHash           string
	ExpectedGeneration uint64
	CurrentGeneration  uint64
	// ProviderGeneration is the provider snapshot generation the losing
	// candidate was based on. Zero means unknown (older records); resolution
	// then skips the media-staleness check.
	ProviderGeneration uint64
	// Conditional marks a conflict created by an optimistic config apply
	// (expected_generation/If-Match), whose stale check is against the provider
	// snapshot rather than the per-resource row.
	Conditional     bool
	LosingFiles     map[string][]byte
	CurrentDocument []byte
	CreatedAt       time.Time
}

// Document is a schema-validated config/API/MCP document.
type Document struct {
	Kind     string
	Raw      []byte
	Value    map[string]any
	Pointers []string // JSON Pointer validation targets on failure
}

// Credential is one presented authentication credential.
type Credential struct {
	Kind    string // api_key|oidc|mcp_token|hmac|mtls
	Token   string
	Headers map[string]string
}

// Principal is an authenticated caller.
type Principal struct {
	Kind          string
	WorkspaceID   string
	EnvironmentID string
	Scopes        []string
	SessionID     string
}

// Action is an authorization verb, e.g. "sessions:write".
type Action struct {
	Name string
}

// RateKey identifies a rate-limit bucket.
type RateKey struct {
	WorkspaceID   string
	EnvironmentID string
	Scope         string // per-key / per-session / per-ip
	ID            string
	Limit         int
	Window        time.Duration
}

// Decision is a rate-limit / quota outcome.
type Decision struct {
	Allowed    bool
	RetryAfter time.Duration
	Remaining  int
}

// RateSpec configures one rate-limit dimension (D2). Limit<=0 disables it.
type RateSpec struct {
	Limit  int
	Window time.Duration
}

// QuotaScope names one workspace hard-limit dimension (FR-OPS3).
type QuotaScope string

const (
	// QuotaSessions caps open (non-terminal) sessions per workspace.
	QuotaSessions QuotaScope = "sessions"
	// QuotaDailyTurns caps turns accepted per UTC day per workspace.
	QuotaDailyTurns QuotaScope = "turns"
)

// QuotaLimits configures the workspace hard limits. A zero limit disables
// that dimension.
type QuotaLimits struct {
	MaxSessions int
	DailyTurns  int
}

// Message is a sender-transport payload (email/webhook share it).
type Message struct {
	Kind    string // email|webhook
	To      []string
	Subject string
	Body    string
	Headers map[string]string
	Meta    map[string]any
}

// DeliveryReceipt is a sender/channel delivery acknowledgement.
type DeliveryReceipt struct {
	ID                string
	Status            string
	ProviderMessageID string
	At                time.Time
}

// Sender is a sender configuration passed to Transport.Verify.
type Sender struct {
	ID   string
	Type string
	Spec map[string]any
}

// ApprovalRequest opens an approval.
type ApprovalRequest struct {
	SessionID string
	TurnID    string
	Kind      string // permission|escalation_decision|destructive_action
	Request   map[string]any
	ExpiresAt time.Time
}

// ApprovalID identifies an approval.
type ApprovalID string

// ApprovalDecision is a human/policy decision. Agents have no such tool.
type ApprovalDecision struct {
	Approved bool
	By       string
	Reason   string
	// Remember asks the service to persist the decision as a per-tool rule for
	// the approval's workspace/environment (FR-A5). Approve stores allow, deny
	// stores deny; the next request for the same tool is decided without a
	// human pending row.
	Remember bool
	// ExpectedVersion, when non-nil, requires the row to still be at that
	// version; a stale version fails with precondition_failed.
	ExpectedVersion *int64
	// Key is the winning request key recorded on the decision.
	Key string
}

// ApprovalRule is a remembered per-tool allow/deny rule. Scope is exactly one
// workspace+environment and one tool; it never leaks across either dimension.
type ApprovalRule struct {
	ID            string    `json:"id"`
	WorkspaceID   string    `json:"workspace_id"`
	EnvironmentID string    `json:"environment_id"`
	Tool          string    `json:"tool"`
	Decision      string    `json:"decision"` // allow|deny
	CreatedAt     time.Time `json:"created_at"`
}

// Approval is the stored approval projection.
type Approval struct {
	ID        string
	SessionID string
	Kind      string
	Status    string // pending|approved|denied|expired|cancelled
	Request   map[string]any
	DecidedBy string
	DecidedAt *time.Time
	ExpiresAt time.Time
}

// EnvScope is a workspace+environment scope for ingress.
type EnvScope struct {
	WorkspaceID   string
	EnvironmentID string
}

// WebhookDelivery is a verified inbound webhook body.
type WebhookDelivery struct {
	EndpointID string
	Method     string
	Path       string
	Headers    map[string][]string
	Body       []byte
	DedupKey   string
}

// TriggerRef references a trigger selected by a webhook matcher.
type TriggerRef struct {
	TriggerID string
}

// IngressRequest is one inbound webhook HTTP request handed to the ingress.
type IngressRequest struct {
	Method  string
	Path    string
	Headers map[string][]string
	Body    []byte
}

// IngressResult is the 202/4xx disposition for an inbound webhook.
type IngressResult struct {
	DeliveryID string
	Status     string // accepted|duplicate|no_match
	HTTPStatus int
}

// ModuleManifest describes a channel/notifier module.
type ModuleManifest struct {
	Key         string
	Kind        string // channel|notifier
	Integration string // builtin|source|process
	Version     string
	Protocol    string
}

// ModuleCapabilities is the module handshake result (process form).
type ModuleCapabilities struct {
	Inbound   bool
	Outbound  bool
	Platforms []string
	Raw       map[string]any
}

// BindingConfig starts a channel binding.
type BindingConfig struct {
	BindingID string
	ChannelID string
	Config    map[string]any
}

// BindingRef addresses a binding across scopes.
type BindingRef struct {
	WorkspaceID   string
	EnvironmentID string
	ChannelID     string
	BindingID     string
	Target        map[string]any
}

// Outbound is an ordered outbound channel message.
type Outbound struct {
	BindingRef BindingRef
	Kind       string
	Text       string
	Meta       map[string]any
}

// Inbound is an inbound channel message to be injected as a turn.
type Inbound struct {
	BindingRef        BindingRef
	Kind              string
	Text              string
	PlatformMessageID string
	Meta              map[string]any
}

// ModuleHealth reports a module's health.
type ModuleHealth struct {
	Status string // healthy|degraded|failed
	Detail string
}

// EvaluationResult is one Sentinel evaluation outcome.
type EvaluationResult struct {
	SessionID string
	Action    string // none|nudge|escalate|complete
	Reason    string
}

// ClassifyInput is the bounded input passed to a ClassifyFn.
type ClassifyInput struct {
	SessionID      string
	LastReport     string
	WaitingSeconds int
}

// ClassifyResult is the classifier verdict: continue|needs_human|errored.
type ClassifyResult struct {
	Kind       string
	Confidence float64
	Reason     string
}

// NotificationEnvelope is the only outbound data that crosses the
// Kernel/Notifier boundary (docs/05-mechanisms.md §5.12.4, invariant K2). It is
// bounded, already redacted, and deliberately carries no internal session id:
// a notifier sees an opaque reply token it must not interpret, never the
// session it belongs to.
type NotificationEnvelope struct {
	// NotificationID is the outbound idempotency key. The Kernel generates it
	// once and globally unique; re-sending the same id must not re-deliver.
	NotificationID string
	// EscalationID links the envelope to its escalation; the notifier only
	// echoes it back.
	EscalationID string
	// Channel is the delivery route ("inbox", "callback", "email", ...).
	Channel string
	// Text is the recipient-facing body (≤ 4 KiB, already redacted).
	Text string
	// Target names the delivery target ({notifier, route}); no internal IDs.
	Target map[string]any
	// ReplyToken is the opaque, Kernel-verifiable reply-routing token
	// (≤ 128 chars). The notifier forwards it and never interprets it.
	ReplyToken string
	// ThreadAnchor is the optional provider thread anchor.
	ThreadAnchor string
	// CreatedAt is when the Kernel assembled the envelope (RFC 3339 on the wire).
	CreatedAt time.Time
}

// Reply is a human reply routed back to a session.
//
// A notifier-supplied reply carries only the opaque Token it received in the
// envelope plus the recipient text; it never carries a session id (K2). The
// Kernel resolves Token to exactly one escalation. EscalationID/SessionID remain
// for in-process callers that already hold the Kernel-side identity.
type Reply struct {
	EscalationID string
	SessionID    string
	Token        string
	Text         string
	By           string
	// ReceivedAt is when the notifier observed the inbound reply. Optional.
	ReceivedAt time.Time
}

// ToolSpec is an OpenAPI/MCP source for tool generation.
type ToolSpec struct {
	Source string
	Raw    []byte
}

// ToolDescriptor is one generated MCP tool.
type ToolDescriptor struct {
	Name          string
	Description   string
	InputSchema   map[string]any
	RequiredScope string
	Risk          string
}

// ToolResult is a bounded, redacted tool invocation result.
type ToolResult struct {
	Content []byte
	IsError bool
}

// PluginSpec installs/upgrades a plugin.
type PluginSpec struct {
	Key         string
	Kind        string
	Integration string // builtin|source|process
	Version     string
	Entrypoint  []string
	Config      map[string]any
}

// PluginID identifies an installed plugin.
type PluginID string

// ObjectMeta describes a stored object.
type ObjectMeta struct {
	ContentType string
	Size        int64
	SHA256      string
}

// ObjectRef is a content-addressed object handle.
type ObjectRef struct {
	Key    string
	SHA256 string
	Size   int64
}

// HealthReport is a Health.Check result.
type HealthReport struct {
	Status string // up|down|degraded
	Checks map[string]string
}

// ExitCode is a CLI process exit code.
type ExitCode int
