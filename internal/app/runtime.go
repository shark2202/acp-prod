package app

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	agent "acpprod/internal/agent-adapter"
	approvalservice "acpprod/internal/approval-service"
	"acpprod/internal/authn-authz"
	channelhost "acpprod/internal/channel-host"
	"acpprod/internal/classifier"
	config "acpprod/internal/config-reconciler"
	event "acpprod/internal/event-bus-outbox"
	mcptoken "acpprod/internal/mcp-token"
	"acpprod/internal/notifier"
	"acpprod/internal/platform/db"
	"acpprod/internal/platform/migrate"
	pluginhost "acpprod/internal/plugin-host"
	"acpprod/internal/ports"
	resource "acpprod/internal/resource-store"
	"acpprod/internal/scheduler"
	secret "acpprod/internal/secret-resolver"
	sender "acpprod/internal/sender-transport"
	sentinolevaluator "acpprod/internal/sentinel-evaluator"
	"acpprod/internal/supervisor"
	turn "acpprod/internal/turn-queue"
	webhookmatcher "acpprod/internal/webhook-matcher"
)

// RuntimeConfig configures the v1 runtime core (storage + event log + supervisor
// + turn queue + agent adapter) that the access plane delegates to.
type RuntimeConfig struct {
	// DBPath is the SQLite DSN. Empty selects in-memory storage.
	DBPath string

	// AgentKey is the adapter key sessions are created under (must match the
	// `agent` field clients send). Required.
	AgentKey string
	// AgentArgv overrides the adapter argv template. Empty falls back to the
	// builtin registry template for AgentKey.
	AgentArgv []string
	// AgentEnv is a static KEY=VALUE set injected into every agent child process
	// (explicit values win over inherited ones). Operators use it for fixed
	// switches a real agent needs, e.g. OPCTEAM_CODE_USE_OPCTEAM=1. Empty leaves
	// the child environment untouched.
	AgentEnv map[string]string
	// AgentEnvAllow adds inherited-environment allow patterns for the agent child
	// (on top of AgentSpec.EnvAllow). Operators use it to pass a real agent's
	// credentials (e.g. `OPCTEAM_*`) without copying secrets into AgentEnv.
	AgentEnvAllow []string
	// ACPProtocolVersion is the ACP protocolVersion requested in initialize for
	// every connection. Zero keeps the stable default (v1); only 1 (stable) and
	// 2 (Preview) are accepted, and any other value fails startup closed.
	ACPProtocolVersion int

	// EventCallbackAllowPrivate permits private callback targets for outbound
	// event subscriptions. Production keeps this false (HTTPS + public only);
	// tests/local deployments may opt in explicitly.
	EventCallbackAllowPrivate bool
	// EventSubBuffer is the per-subscription event channel capacity (FR-E4).
	// Zero uses the event default; an explicit value must be within [4,65536]
	// or startup fails closed.
	EventSubBuffer int
	// EventCallbackClient overrides the HTTP client used to deliver outbound
	// event subscriptions (tests inject a TLS-trusting client).
	EventCallbackClient *http.Client

	// TurnQueueDepth bounds a session's queued turns (<=0 uses the default 32).
	TurnQueueDepth int

	// Supervisor overrides lifecycle timings and the AgentSpec mapping. Tests
	// use it to launch a fixture subprocess with a short cancel grace.
	Supervisor supervisor.Options
	// TurnTimeout bounds one session/prompt (FR-T4/SEN9). Zero keeps the
	// supervisor's 30m default; an explicit value is applied before defaults.
	TurnTimeout time.Duration

	// IdleTTL, MaxResidentSessions and ReclaimInterval enable automatic idle
	// reclaim in the core supervisor (FR-S4). Zero values keep it disabled.
	// See supervisor.Options for the exact eviction semantics: only idle
	// sessions with no running/queued turn are suspended, and reclaimed
	// sessions stay resumable. These explicit fields win over the same fields
	// on Supervisor when nonzero, so tests may inject either.
	IdleTTL             time.Duration
	MaxResidentSessions int
	ReclaimInterval     time.Duration

	// MCPCommand and MCPAPIURL enable the acp_prod MCP server injection for new
	// sessions. When both are empty the runtime keeps the v1 empty mcpServers
	// list; setting either one enables injection. MCPCommand defaults to
	// "acp-mcp" and MCPAPIURL to http://127.0.0.1:8080 when only the other is set.
	// The injected stdio server carries a per-session mcp:self token in its env;
	// the plaintext is never persisted, emitted, or logged.
	MCPCommand string
	MCPAPIURL  string
	// MCPTokenTTL bounds the minted session token's lifetime. <=0 uses 24h; it
	// is clamped to [1m, 7d] so a misconfiguration cannot mint a long-lived
	// credential.
	MCPTokenTTL time.Duration

	// ConfigDir, when set, is the authoritative file config root. At startup and
	// on every ApplyConfig call its triggers.json is projected into the same
	// trigger table the API reads (A2-5 file/API/DB convergence).
	ConfigDir string
	// ConfigWatch enables the file provider's polling hot-reload watcher. Nil
	// means enabled (docs/14 hot_reload.enabled defaults true); an explicit
	// false disables it and keeps ApplyConfig explicit-only. It only takes
	// effect when ConfigDir is set.
	ConfigWatch *bool
	// ConfigWatchDebounce is how long a changed snapshot hash must stay stable
	// before it is applied (<=0 uses 500ms). ConfigWatchPoll is the scan
	// cadence (<=0 uses the provider default); tests use short intervals.
	ConfigWatchDebounce time.Duration
	ConfigWatchPoll     time.Duration
	// WorkspaceID/EnvironmentID scope config-projected triggers. Default
	// "default"/"dev".
	WorkspaceID   string
	EnvironmentID string

	// SupervisionClassify is the injectable, fail-safe Sentinel classifier. A nil
	// classifier never nudges and never escalates (A3-2). An explicit function
	// takes precedence over the HTTP classifier fields below.
	SupervisionClassify ports.ClassifyFn
	// SupervisionClassifierURL enables the optional bounded HTTP classifier
	// (FR-SEN4). Empty leaves the classifier unset (ambiguous parks NOOP).
	SupervisionClassifierURL string
	// SupervisionClassifierModel is the optional model name sent to the
	// classifier endpoint (ACP_PROD_CLASSIFIER_MODEL).
	SupervisionClassifierModel string
	// SupervisionClassifierAPIKeyRef is an optional env:NAME / file:/path
	// secret reference for the classifier bearer token. A raw literal is
	// rejected and the resolved value is never logged.
	SupervisionClassifierAPIKeyRef string
	// SupervisionClassifierTimeout bounds one classifier request (<=0 uses 5s).
	SupervisionClassifierTimeout time.Duration
	// SupervisionClassifierAllowPrivate permits a loopback plain-http
	// classifier (local sidecar). Production keeps this false: classifier
	// endpoints are https-only by default.
	SupervisionClassifierAllowPrivate bool
	// SupervisionClassifyTimeout bounds one classifier call (<=0 uses 5s).
	SupervisionClassifyTimeout time.Duration
	// SupervisionCallbackURL enables the notifier's outbound webhook outlet.
	SupervisionCallbackURL string
	// SupervisionTickInterval is the Sentinel poll cadence (<=0 disables the loop;
	// tests drive Tick explicitly).
	SupervisionTickInterval time.Duration
	// SupervisionTokenSecret seeds the HMAC reply token (empty = per-process).
	SupervisionTokenSecret []byte

	// ApprovalDefaultTTL is the approval expiry when a request omits expires_at
	// (<=0 uses 5m).
	ApprovalDefaultTTL time.Duration
	// ApprovalExpireInterval drives the background sweep that denies pending
	// approvals past their expires_at ("超时 deny"). <=0 disables the sweep;
	// tests call Expire directly.
	ApprovalExpireInterval time.Duration

	// B: outbound senders. SenderTransports overrides/extends the transport set
	// (tests inject fakes); SenderEmailAddr builds the default SMTP transport.
	// SenderProcessInterval>0 starts the background due-message loop (<=0 leaves
	// sending to the explicit process endpoint, e.g. in tests).
	SenderTransports      map[string]ports.SenderTransport
	SenderEmailAddr       string
	SenderProcessInterval time.Duration
	// SenderRate bounds outbound dispatch per sender (D2). Limit<=0 disables it.
	SenderRate ports.RateSpec

	// B: channels. ChannelModules registers channel factories by plugin key;
	// every factory backs a plugin, but only builtin-form manifests are
	// registered with the channel host at assembly (source-form modules are
	// registered when their plugin starts). ChannelQueueSize bounds each
	// binding's outbound queue (<=0 uses 256).
	ChannelModules   map[string]func() ports.ChannelModule
	ChannelQueueSize int

	// B: notifiers. SourceNotifiers registers compiled-in source notifier
	// factories by channel key. They are bound into the dispatch registry at
	// construction, before process discovery, so a process row with the same key
	// is rejected rather than replacing the compiled-in implementation.
	SourceNotifiers map[string]func() ports.Notifier

	// B: plugins. RuntimeVersion is compared against a manifest's
	// min_runtime_version; PluginSafePoint gates hot upgrades.
	RuntimeVersion  string
	PluginSafePoint func(ctx context.Context) bool
}

// Runtime owns the constructed runtime-core ports. Callers wire Supervisor,
// EventLog and EventBus into the access plane and must Close the runtime to
// release the database and every resident agent process.
type Runtime struct {
	DB            *db.DB
	ResourceStore ports.ResourceStore
	Idempotency   ports.IdempotencyStore
	EventLog      ports.EventLog
	EventBus      ports.EventBus
	TurnQueue     ports.TurnQueue
	// Supervisor is the persisting decorator that the access plane holds; it
	// mirrors session state to agent_session around the concrete supervisor.
	Supervisor ports.Supervisor
	Agent      ports.AgentAdapter
	agents     *agentRegistry

	// Core and Queue expose the concrete runtime for lifecycle control and
	// diagnostics (AwaitIdle, Suspend, Shutdown, turn Status).
	Core  *supervisor.Supervisor
	Queue *turn.Queue

	// A2 automation entry points. Scheduler owns trigger CRUD/claims/manual
	// runs and its background loop; Webhook is the signed ingress + matcher.
	Scheduler      *scheduler.Scheduler
	Webhook        *webhookmatcher.Ingress
	SecretResolver ports.SecretResolver

	// A3 supervision. Sentinel owns the supervision tables; Notifier is the
	// dispatch registry (builtin inbox/callback plus process notifier plugins);
	// Approval owns the approval state machine.
	Sentinel *sentinolevaluator.Evaluator
	Notifier ports.Notifier
	Approval *approvalservice.Service

	// processNotifiers are the process-form notifier plugins discovered from
	// the plugin table. They are spawned at construction/RefreshNotifiers and
	// stopped by Close.
	notifierMu       sync.Mutex
	processNotifiers map[string]*processNotifierEntry
	replySink        ports.ReplySink
	// builtinNotifier is the inbox/callback outlet; it is kept concrete so
	// inbound builtin replies (IngestReply) can reach the same ReplySink.
	builtinNotifier *notifier.Notifier

	// B: outbound senders, bidirectional channels and the plugin host. The
	// adapter lets the access plane drive the dispatcher without importing it.
	Sender      *sender.Dispatcher
	SenderAdmin *senderAdminAdapter
	Channel     *channelhost.Host
	Plugin      *pluginhost.Host

	senderStop           func()
	schedulerStop        func()
	sentinelStop         func()
	revokeStop           func()
	expireStop           func()
	usageStop            func()
	eventSubStop         func()
	eventSubAllowPrivate bool
	// mcpRevokeAll is the shutdown sweep for minted MCP tokens; it runs after
	// the supervisor drains and before the database closes.
	mcpRevokeAll   func(context.Context)
	configRec      *config.Reconciler
	configProvider ports.ConfigProvider
	configEnv      ports.EnvScope
	// configDir is the authoritative file media root; conflict records live
	// under <configDir>/.acp-prod/conflicts (FR-CFG7). Empty means no file
	// provider, so no file-side conflict can exist.
	configDir     string
	configApplyMu sync.Mutex
	// configAppliedHash is the snapshot hash of the last successful projection.
	// The watcher compares against it so an API writeback that already applied
	// is not applied a second time (and two watcher polls cannot duplicate).
	configHashMu      sync.Mutex
	configAppliedHash string
	configWatchStop   func()
	configWatchDone   chan struct{}
}

// buildSupervisionClassifier resolves the optional HTTP classifier. An explicit
// injected function wins (tests/embeds); an empty URL keeps the historical nil
// classifier so ambiguous parks stay NOOP.
func buildSupervisionClassifier(ctx context.Context, cfg RuntimeConfig) (ports.ClassifyFn, error) {
	if cfg.SupervisionClassify != nil {
		return cfg.SupervisionClassify, nil
	}
	if strings.TrimSpace(cfg.SupervisionClassifierURL) == "" {
		return nil, nil
	}
	client, err := classifier.New(ctx, classifier.Options{
		URL:          cfg.SupervisionClassifierURL,
		Model:        cfg.SupervisionClassifierModel,
		APIKeyRef:    cfg.SupervisionClassifierAPIKeyRef,
		Timeout:      cfg.SupervisionClassifierTimeout,
		AllowPrivate: cfg.SupervisionClassifierAllowPrivate,
	})
	if err != nil {
		return nil, err
	}
	return client.ClassifyFn(), nil
}

// NewRuntime opens and migrates the database, restores persisted sessions, and
// constructs the runtime-core implementations in dependency order
// (layering-and-modules §2). It returns an error if any step fails so the
// server can fail closed.
func NewRuntime(ctx context.Context, cfg RuntimeConfig) (*Runtime, error) {
	if cfg.AgentKey == "" {
		return nil, errors.New("app: RuntimeConfig.AgentKey is required")
	}
	if err := event.ValidateSubBuffer(cfg.EventSubBuffer); err != nil {
		return nil, fmt.Errorf("app: %w", err)
	}
	// Resolve the optional classifier before opening storage so a bad
	// endpoint/key reference fails startup closed without leaving a DB handle.
	classify, err := buildSupervisionClassifier(ctx, cfg)
	if err != nil {
		return nil, fmt.Errorf("app: %w", err)
	}
	database, err := db.Open(cfg.DBPath)
	if err != nil {
		return nil, fmt.Errorf("app: open db: %w", err)
	}
	if err := database.Migrate(ctx); err != nil {
		_ = database.Close()
		return nil, fmt.Errorf("app: migrate: %w", err)
	}

	eventLog := event.NewLog(database, event.WithSubBuffer(cfg.EventSubBuffer))
	eventBus := event.NewBus(0)
	resourceStore := resource.New(database)

	sessions := supervisor.NewStore()
	repo := &sessionRepo{db: database}
	if err := repo.loadInto(ctx, sessions); err != nil {
		_ = database.Close()
		return nil, fmt.Errorf("app: restore sessions: %w", err)
	}

	queue := turn.New(turn.Options{
		MaxDepth:   cfg.TurnQueueDepth,
		Gate:       sessions,
		RetryAfter: time.Second,
	})

	adapter, err := buildAdapter(cfg)
	if err != nil {
		_ = database.Close()
		return nil, err
	}
	agents, err := newAgentRegistry(ctx, database, cfg.AgentKey, cfg.AgentArgv, "managed", cfg.WorkspaceID, cfg.EnvironmentID, cfg.ACPProtocolVersion)
	if err != nil {
		_ = database.Close()
		return nil, fmt.Errorf("app: agent registry: %w", err)
	}

	opts := cfg.Supervisor
	if cfg.TurnTimeout > 0 {
		opts.TurnTimeout = cfg.TurnTimeout
	}
	// FR-SEN9: the supervisor enforces the response_timeout detector for
	// supervised sessions. The evaluator is constructed below (its nudge/reply
	// Wake needs the supervisor), so the provider is late-bound through this
	// closure instead of reordering the composition root.
	var responseTimeouts func(context.Context, string) (time.Duration, time.Duration, bool, error)
	opts.ResponseTimeouts = func(ctx context.Context, sessionID string) (time.Duration, time.Duration, bool) {
		if responseTimeouts == nil {
			return 0, 0, false
		}
		firstToken, turnTimeout, ok, err := responseTimeouts(ctx, sessionID)
		if err != nil || !ok {
			return 0, 0, false
		}
		return firstToken, turnTimeout, true
	}
	opts.AgentSpec = agents.specFor
	opts.AdapterFor = agents.adapterFor
	// Automatic idle reclaim (FR-S4): disabled unless configured. Reclaim goes
	// through the same Suspend/Resume paths the API uses.
	if cfg.IdleTTL > 0 {
		opts.IdleTTL = cfg.IdleTTL
	}
	if cfg.MaxResidentSessions > 0 {
		opts.MaxResidentSessions = cfg.MaxResidentSessions
	}
	if cfg.ReclaimInterval > 0 {
		opts.ReclaimInterval = cfg.ReclaimInterval
	}
	// The supervisor emits session.*/turn.* lifecycle events into the shared
	// log, so the realtime bindings see them without a second emitter.
	opts.EventLog = eventLog
	// Permission decisions run through the same policy the access plane
	// documents (A1-3); tests may inject their own decider.
	if opts.DecidePermission == nil {
		opts.DecidePermission = authn.ResolvePermission
	}
	// Restored sessions keep their ids across restarts; a process-local counter
	// would collide with them, so mint collision-resistant ids here.
	if opts.ID == nil {
		opts.ID = randomSessionID
	}
	// A turn-end park must reach agent_session synchronously: the Sentinel polls
	// that table for status='waiting', not the supervisor's in-memory store. This
	// is the production park sink (docs/15 §2); without it a supervised turn would
	// only park in memory and the Sentinel would never see a candidate.
	if opts.OnStateChange == nil {
		opts.OnStateChange = func(ctx context.Context, sessionID string) {
			if rec, ok := sessions.Get(sessionID); ok {
				_ = repo.save(ctx, rec)
			}
		}
	}
	// Persist the durable turn row before the worker can claim the turn. Without
	// this ordering, a fast agent can finish and park before Prompt returns,
	// saveTurnOutput updates zero rows, and a later turn.output insert leaves the
	// grounded last_assistant signal empty (FR-SEN10/FR-SEN16).
	if opts.OnTurnQueued == nil {
		opts.OnTurnQueued = func(ctx context.Context, sessionID, turnID string, in ports.TurnInput) {
			if rec, ok := sessions.Get(sessionID); ok {
				_ = repo.saveTurn(ctx, rec, ports.TurnID(turnID), in)
			}
		}
	}
	// Persist the bounded assistant output before the park is published, so the
	// deterministic response_duplicate detector reads the real per-turn text
	// from turn.output on the very next Sentinel tick (FR-SEN10).
	if opts.OnTurnEnd == nil {
		opts.OnTurnEnd = func(ctx context.Context, _ string, turnID string, res ports.TurnResult) {
			_ = repo.saveTurnOutput(ctx, turnID, res.OutputSummary)
		}
	}
	// MCP injection is opt-in at the composition root (cmd/server enables it by
	// default). The factory mints a per-session mcp:self token and the supervisor
	// releases it on provisioning failure, close, turn failure, and shutdown.
	var mcpRevokeAll func(context.Context)
	if opts.MCPServers == nil &&
		(strings.TrimSpace(cfg.MCPCommand) != "" || strings.TrimSpace(cfg.MCPAPIURL) != "") {
		opts.MCPServers, opts.RevokeMCPToken, mcpRevokeAll = newSessionMCPFactory(database, sessions, repo, cfg)
	}
	core := supervisor.New(adapter, queue, sessions, opts)
	sup := &persistingSupervisor{Supervisor: core, store: sessions, repo: repo}

	// A2 automation: the scheduler is the single write path for triggers and
	// injects through the same supervisor (never a second execution path); the
	// ingress verifies/dedups/matches and only enqueues turns (W4).
	secrets := secret.New()
	sched := scheduler.New(database, scheduler.Options{Events: eventLog})
	webhook := webhookmatcher.New(database, webhookmatcher.Options{
		Events:   eventLog,
		Secrets:  secrets,
		Injector: sup,
	})

	// The composition scope is fixed for this runtime and is also the scope a
	// process notifier reply is resolved in: the notifier never names it.
	ws, env := cfg.WorkspaceID, cfg.EnvironmentID
	if ws == "" {
		ws = "default"
	}
	if env == "" {
		env = "dev"
	}
	scopedEnv := ports.EnvScope{WorkspaceID: ws, EnvironmentID: env}

	// A3 supervision. The notifier registry is stateless; the evaluator is the
	// single writer of the supervision tables and fans escalations out through
	// it. The reply/nudge Wake re-enters the same session through the
	// supervisor, so a suspended session is resumed rather than executed on a
	// second path.
	//
	// The reply sink maps an untrusted notifier Reply back into the Kernel:
	// process/builtin notifiers only carry the opaque token (K2/K4), and the
	// evaluator owns token -> escalation resolution. sentinel is late-bound
	// because the evaluator needs the registry the sink itself is wired into.
	var sentinel *sentinolevaluator.Evaluator
	replySink := func(ctx context.Context, r ports.Reply) error {
		if sentinel == nil {
			return &ports.Error{Code: "reply_unroutable", Message: "reply sink is not ready", HTTPStatus: http.StatusNotFound}
		}
		if r.Token != "" {
			_, err := sentinel.ReplyByToken(ctx, scopedEnv, r.Token, r.Text, r.By)
			return err
		}
		// In-process callers may address the escalation directly; a notifier
		// reply never does.
		if r.EscalationID != "" {
			_, err := sentinel.Reply(ctx, scopedEnv, r.EscalationID, r.Text, r.By)
			return err
		}
		return &ports.Error{Code: "reply_unroutable", Message: "reply carries no token", HTTPStatus: http.StatusNotFound}
	}
	builtinNotifier := notifier.New(notifier.Options{
		CallbackURL: cfg.SupervisionCallbackURL,
		Timeout:     5 * time.Second,
		ReplySink:   replySink,
	})
	notif := notifier.NewRegistryWithBuiltin(builtinNotifier)
	sentinel = sentinolevaluator.New(database, sentinolevaluator.Options{
		Events:          eventLog,
		Notifier:        notif,
		Classify:        classify,
		ClassifyTimeout: cfg.SupervisionClassifyTimeout,
		TokenSecret:     cfg.SupervisionTokenSecret,
		// modules.notifiers may name a plugin registered as kind=notifier; the
		// plugin table is the registry. A query failure rejects the policy write
		// (fail closed) rather than accepting an unknown notifier.
		NotifierKeys: func(ctx context.Context, env ports.EnvScope) ([]string, error) {
			rows, err := database.QueryContext(ctx,
				`SELECT key FROM plugin WHERE workspace_id = ? AND environment_id = ? AND kind = 'notifier' ORDER BY key`,
				env.WorkspaceID, env.EnvironmentID)
			if err != nil {
				return nil, err
			}
			defer rows.Close()
			var keys []string
			for rows.Next() {
				var key string
				if err := rows.Scan(&key); err != nil {
					return nil, err
				}
				keys = append(keys, key)
			}
			return keys, rows.Err()
		},
		Wake: func(ctx context.Context, sessionID, text string) error {
			// Kernel nudge turns are source=supervision, distinct from both a
			// fresh user episode and a human reply (supervision_reply).
			_, err := sup.Prompt(ctx, sessionID, ports.TurnInput{Text: text, Source: "supervision"})
			return err
		},
		WakeReply: func(ctx context.Context, sessionID, text string) error {
			// FR-SEN15: a human escalation reply is observable as
			// source=supervision_reply, distinct from a Kernel nudge.
			_, err := sup.Prompt(ctx, sessionID, ports.TurnInput{Text: text, Source: "supervision_reply"})
			return err
		},
	})
	// The supervisor's late-bound provider now reads the real per-session
	// response_timeout policy (FR-SEN9). A missing row yields ok=false and the
	// supervisor applies the documented 120s/900s defaults.
	responseTimeouts = sentinel.ResponseTimeouts
	approval := approvalservice.New(database, approvalservice.Options{
		Events:     eventLog,
		DefaultTTL: cfg.ApprovalDefaultTTL,
	})
	// A user-originated turn opens a new supervision episode; the evaluator's own
	// supervision* turns (nudge/reply) must not, or the nudge budget would reset
	// itself.
	sup.onExternalInput = func(ctx context.Context, sessionID string) {
		_ = sentinel.ResetEpisode(ctx, sessionID)
	}

	// FR-MCP4: a high-risk MCP supervision-policy change is applied only after
	// a human approves the stored request. The approval service owns the
	// decision state; this callback is the action side.
	approval.SetOnDecide(func(ctx context.Context, a ports.Approval) error {
		if a.Kind != "supervision_policy" {
			return nil
		}
		policy, _ := a.Request["policy"].(map[string]any)
		if policy == nil {
			return &ports.Error{Code: "validation_failed", Message: "approval request has no policy", HTTPStatus: 422}
		}
		_, err := sentinel.PutSupervisionPolicy(ctx, scopedEnv, a.SessionID, policy)
		return err
	})

	// B: outbound senders, bidirectional channels, plugin host. All are
	// constructed here (the composition root) and only the ports surface leaves
	// this package.
	transports := make(map[string]ports.SenderTransport, len(cfg.SenderTransports)+1)
	if cfg.SenderEmailAddr != "" {
		transports["email"] = sender.NewEmailTransport(sender.EmailOptions{Addr: cfg.SenderEmailAddr})
	}
	for k, v := range cfg.SenderTransports {
		if v != nil {
			transports[k] = v
		}
	}
	// SND3: outbound webhook senders must always have a real transport. The
	// transport enforces HTTPS/SSRF/redirect policy; private targets are only
	// allowed when the operator explicitly enabled them for local/test use.
	if _, ok := transports["webhook"]; !ok {
		transports["webhook"] = sender.NewWebhookTransport(sender.WebhookOptions{
			AllowPrivate: cfg.EventCallbackAllowPrivate,
			Resolver:     secrets,
		})
	}
	var senderLimiter ports.RateLimiter
	if cfg.SenderRate.Limit > 0 {
		senderLimiter = authn.NewTokenBucketLimiter()
	}
	senderDisp := sender.New(sender.Options{
		DB: database, Events: eventLog, Transports: transports, Resolver: secrets, Injector: sup,
		RateLimiter: senderLimiter, SenderRate: cfg.SenderRate,
	})
	chanHost := channelhost.New(channelhost.Options{
		DB: database, Events: eventLog, Injector: sup, Idempotency: resourceStore, QueueSize: cfg.ChannelQueueSize,
	})
	pluginHost := pluginhost.New(pluginhost.Options{
		DB: database, Events: eventLog, Env: scopedEnv,
		RuntimeVersion: cfg.RuntimeVersion, SafePoint: cfg.PluginSafePoint,
	})
	for key, factory := range cfg.ChannelModules {
		if factory == nil {
			continue
		}
		// Every module is available to the plugin host as a factory, so a
		// source plugin can be installed and started by key. Only builtin-form
		// modules are registered with the channel host up front; source-form
		// modules become routable when their plugin starts (FR-C8).
		pluginHost.RegisterBuiltin(key, factory)
		if m := factory(); m != nil && m.Manifest().Integration == "builtin" {
			_ = chanHost.Register(ctx, m)
		}
	}

	rt := &Runtime{
		DB:                   database,
		ResourceStore:        resourceStore,
		Idempotency:          resourceStore,
		EventLog:             eventLog,
		EventBus:             eventBus,
		TurnQueue:            queue,
		Supervisor:           sup,
		Agent:                adapter,
		agents:               agents,
		Core:                 core,
		Queue:                queue,
		Scheduler:            sched,
		Webhook:              webhook,
		SecretResolver:       secrets,
		eventSubAllowPrivate: cfg.EventCallbackAllowPrivate,
		Sentinel:             sentinel,
		Notifier:             notif,
		Approval:             approval,
		Sender:               senderDisp,
		SenderAdmin:          &senderAdminAdapter{Dispatcher: senderDisp},
		Channel:              chanHost,
		Plugin:               pluginHost,
		configEnv:            scopedEnv,
		mcpRevokeAll:         mcpRevokeAll,
		processNotifiers:     make(map[string]*processNotifierEntry),
		replySink:            replySink,
		builtinNotifier:      builtinNotifier,
	}
	// Source-form notifiers are compiled in: their factories are registered
	// first, before any process row is discovered. A process notifier claiming
	// the same channel therefore loses the registry conflict instead of
	// replacing the in-process transport.
	for key, factory := range cfg.SourceNotifiers {
		if factory == nil {
			continue
		}
		n := factory()
		if n == nil {
			continue
		}
		if err := notif.Register(key, n); err != nil {
			rt.stopProcessNotifiers()
			webhook.Close()
			_ = database.Close()
			return nil, fmt.Errorf("app: source notifier %q: %w", key, err)
		}
	}
	// Process-form notifier plugins may already be installed (restart of a
	// durable DB). Discovery is fail-safe: a bad process never blocks the
	// builtin inbox/callback registry.
	if err := rt.RefreshNotifiers(ctx); err != nil {
		log.Printf("app: notifier discovery: %v", err)
	}
	// A2-5: file config is projected into the trigger table before the scheduler
	// loop starts, so file/API/DB all read one row per (workspace, env, key).
	if cfg.ConfigDir != "" {
		if _, err := os.Stat(cfg.ConfigDir); err != nil {
			rt.stopProcessNotifiers()
			webhook.Close()
			_ = database.Close()
			return nil, fmt.Errorf("app: config dir: %w", err)
		}
		p := config.NewFileProviderWithOptions(newConfigDirFS(cfg.ConfigDir), config.FileProviderOptions{
			Debounce:     cfg.ConfigWatchDebounce,
			PollInterval: cfg.ConfigWatchPoll,
			DisableWatch: !cfg.configWatchEnabled(),
		})
		rt.configProvider = p
		rt.configDir = cfg.ConfigDir
		// Restore the generation floor before the first projection so a restart
		// never reuses a generation that durable history already recorded.
		if err := rt.seedConfigGeneration(ctx); err != nil {
			rt.stopProcessNotifiers()
			webhook.Close()
			_ = database.Close()
			return nil, err
		}
		// The generic reconciler only understands resource-envelope files;
		// projection-only documents (supervision/plugins/bindings) are
		// projected directly by ApplyConfig.
		filtered := hideFilesProvider{ConfigProvider: p, hide: configReconcilerHiddenFiles}
		rt.configRec = config.NewReconciler(filtered, config.NewSchemaRegistry(),
			envScopedStore{ResourceStore: resourceStore, env: rt.configEnv})
		// FR-CFG7: preserve the losing file version and the committed winner
		// whenever the store rejects a file-side CAS.
		rt.configRec.SetConflictRecorder(rt)
		if err := rt.ApplyConfig(ctx); err != nil {
			rt.stopProcessNotifiers()
			webhook.Close()
			_ = database.Close()
			return nil, err
		}
		// Hot reload: the watcher projects a stable file change through the same
		// ApplyConfig path. It is started only after the initial projection so
		// the first apply is deterministic.
		if cfg.configWatchEnabled() {
			rt.startConfigWatch()
		}
	}
	if cfg.SenderProcessInterval > 0 {
		// The due-message loop drives accept -> reserve -> send -> complete;
		// callers can also drive it through the process endpoint.
		rt.senderStop = senderDisp.Run(cfg.SenderProcessInterval)
	}
	rt.schedulerStop = sched.Start(context.Background(), sup, time.Second, nil)
	if cfg.SupervisionTickInterval > 0 {
		rt.sentinelStop = startSentinelLoop(context.Background(), sentinel, cfg.SupervisionTickInterval)
	}
	// A terminal turn revokes its still-pending approvals (fail-closed: a stale
	// approval must not later validate a finished turn).
	rt.revokeStop = startApprovalRevoker(context.Background(), eventLog, approval)
	// Pending approvals past their deadline are denied on a fixed cadence; without
	// this sweep a stale approval could still be decided after it expired.
	rt.expireStop = startApprovalExpirer(context.Background(), approval, cfg.ApprovalExpireInterval)
	// Every completed turn folds into usage_record for billing/reporting (D3);
	// startup backfills from the durable event log before following live turns.
	usageStop, err := startUsageRecorder(context.Background(), eventLog, rt.DB)
	if err != nil {
		rt.Close()
		return nil, err
	}
	rt.usageStop = usageStop
	subStop, err := startEventSubscriptions(context.Background(), rt.DB, eventLog,
		rt.SecretResolver, cfg.EventCallbackAllowPrivate, cfg.EventCallbackClient)
	if err != nil {
		rt.Close()
		return nil, err
	}
	rt.eventSubStop = subStop
	return rt, nil
}

// startSentinelLoop polls the evaluator on a fixed cadence until the returned
// stop func is called. Each Tick is bounded by the interval so a slow classifier
// can never pile ticks up.
func startSentinelLoop(ctx context.Context, ev *sentinolevaluator.Evaluator, interval time.Duration) func() {
	loopCtx, cancel := context.WithCancel(ctx)
	go func() {
		t := time.NewTicker(interval)
		defer t.Stop()
		for {
			select {
			case <-loopCtx.Done():
				return
			case now := <-t.C:
				cctx, c := context.WithTimeout(loopCtx, interval)
				_, _ = ev.Tick(cctx, now.UTC())
				c()
			}
		}
	}()
	return cancel
}

// startApprovalRevoker follows turn.* events and revokes the pending approvals
// of a finished turn. It only reacts to terminal turn types and never blocks the
// emitting path (the subscription is bounded).
func startApprovalRevoker(ctx context.Context, log ports.EventLog, approval *approvalservice.Service) func() {
	subCtx, cancel := context.WithCancel(ctx)
	head, err := log.Head(subCtx)
	if err != nil {
		cancel()
		return func() {}
	}
	ch, err := log.Subscribe(subCtx, ports.Filter{TypePrefix: "turn."}, head+1)
	if err != nil {
		cancel()
		return func() {}
	}
	go func() {
		for {
			select {
			case <-subCtx.Done():
				return
			case ev, ok := <-ch:
				if !ok {
					return
				}
				switch ev.Type {
				case "turn.completed", "turn.failed", "turn.cancelled":
					if ev.SessionID != "" && ev.TurnID != "" {
						cctx, c := context.WithTimeout(context.Background(), 2*time.Second)
						_ = approval.RevokeForTurn(cctx, ev.SessionID, ev.TurnID)
						c()
					}
				}
			}
		}
	}()
	return cancel
}

// startApprovalExpirer denies pending approvals past their expires_at on a fixed
// cadence until the returned stop func is called. Each sweep is bounded by the
// interval so a slow database cannot pile ticks up. interval <= 0 disables it.
func startApprovalExpirer(ctx context.Context, approval *approvalservice.Service, interval time.Duration) func() {
	if interval <= 0 {
		return func() {}
	}
	loopCtx, cancel := context.WithCancel(ctx)
	go func() {
		t := time.NewTicker(interval)
		defer t.Stop()
		for {
			select {
			case <-loopCtx.Done():
				return
			case now := <-t.C:
				sctx, c := context.WithTimeout(loopCtx, interval)
				_ = approval.Expire(sctx, now.UTC())
				c()
			}
		}
	}()
	return cancel
}

// DBPing is the readiness probe for the shared database handle (OB4).
func (r *Runtime) DBPing(ctx context.Context) error {
	if r.DB == nil {
		return errors.New("app: database is not open")
	}
	return r.DB.PingContext(ctx)
}

// MigrationsApplied is the readiness probe for schema completeness (OB4): a node
// still applying migrations must not be marked ready.
func (r *Runtime) MigrationsApplied(ctx context.Context) error {
	if r.DB == nil {
		return errors.New("app: database is not open")
	}
	ok, err := migrate.Applied(ctx, r.DB.DB)
	if err != nil {
		return err
	}
	if !ok {
		return errors.New("app: pending migrations")
	}
	return nil
}

// PluginsReady is the readiness probe for the plugin subsystem (OB4). The plugin
// host has no required-plugin registry in v1, so readiness means its catalog is
// queryable; a plugin row in "failed" state is isolated and does not take the
// node down (single-plugin failure must not spread).
func (r *Runtime) PluginsReady(ctx context.Context) error {
	if r.Plugin == nil {
		return nil
	}
	_, err := r.Plugin.List(ctx, 1)
	return err
}

// ApplyConfig re-reads the authoritative file config and projects its trigger
// definitions into the canonical trigger table. It remains the explicit
// "apply" entry point for API callers; the watcher also calls it after a
// stable file change. Calling it twice with unchanged files is idempotent. The
// MCP face is a C-scope concern and is not wired here (mcp-adapter is not
// attached to the runtime yet).
func (r *Runtime) ApplyConfig(ctx context.Context) error {
	if r.configRec == nil || r.configProvider == nil {
		return nil
	}
	if _, err := r.configRec.Apply(ctx); err != nil {
		return err
	}
	snap, err := r.configProvider.Load(ctx)
	if err != nil {
		return err
	}
	// plugins.json projects first: a supervision policy in the same bundle may
	// name a notifier plugin it installs, and module validation consults the
	// plugin registry. Iterating the map directly would make that order random.
	for name, raw := range snap.Files {
		if filepath.Base(name) != "plugins.json" {
			continue
		}
		if err := r.applyPluginsFile(ctx, raw); err != nil {
			return err
		}
	}
	for name, raw := range snap.Files {
		switch filepath.Base(name) {
		case "agents.json":
			if err := r.applyAgentsFile(ctx, raw); err != nil {
				return err
			}
		case "triggers.json":
			if err := r.applyTriggersFile(ctx, name, raw); err != nil {
				return err
			}
		case "supervision.json":
			if err := r.applySupervisionFile(ctx, raw); err != nil {
				return err
			}
		case "senders.json":
			if err := r.applySendersFile(ctx, name, raw); err != nil {
				return err
			}
		case "channels.json":
			if err := r.applyChannelsFile(ctx, name, raw); err != nil {
				return err
			}
		case "bindings.json":
			if err := r.applyBindingsFile(ctx, name, raw); err != nil {
				return err
			}
		}
	}
	r.setAppliedConfigHash(snap.Hash)
	return nil
}

// applyAgentsFile projects agents.json into the durable agent table. The
// generic reconciler validates the document, but agent launch configuration is
// consumed by the runtime registry rather than the generic resource store, so
// it must be registered explicitly. Existing active keys are left untouched:
// config is authoritative for bootstrapping a fresh workspace and must not
// overwrite an operator's API-managed agent on a hot reload.
func (r *Runtime) applyAgentsFile(ctx context.Context, raw []byte) error {
	var doc struct {
		Items []struct {
			Key  string         `json:"key"`
			Name string         `json:"name"`
			Spec map[string]any `json:"spec"`
		} `json:"items"`
	}
	if err := json.Unmarshal(raw, &doc); err != nil {
		return fmt.Errorf("agents.json: %w", err)
	}
	for _, item := range doc.Items {
		key := strings.TrimSpace(item.Key)
		if key == "" {
			continue
		}
		// Generic config conflict fixtures intentionally carry an agent shell
		// without a launch spec. Only register launchable agents; an operator's
		// real agents.json always names an adapter.
		adapter, _ := item.Spec["adapter"].(string)
		if strings.TrimSpace(adapter) == "" {
			continue
		}
		var existing string
		err := r.DB.QueryRowContext(ctx,
			`SELECT id FROM agent WHERE workspace_id = ? AND environment_id = ? AND key = ? AND deleted_at IS NULL`,
			r.configEnv.WorkspaceID, r.configEnv.EnvironmentID, key).Scan(&existing)
		switch {
		case err == nil:
			continue
		case errors.Is(err, sql.ErrNoRows):
		default:
			return err
		}
		body := make(map[string]any, len(item.Spec)+2)
		for k, v := range item.Spec {
			body[k] = v
		}
		body["key"] = key
		if strings.TrimSpace(item.Name) != "" {
			body["name"] = item.Name
		} else {
			body["name"] = key
		}
		if _, err := r.AgentCreate(ctx, r.configEnv, body); err != nil {
			return fmt.Errorf("agents.json item %q: %w", key, err)
		}
	}
	return nil
}

// configWatchEnabled reports the hot-reload switch: unset means enabled, matching
// docs/14 (hot_reload.enabled default true).
func (c RuntimeConfig) configWatchEnabled() bool {
	return c.ConfigWatch == nil || *c.ConfigWatch
}

func (r *Runtime) setAppliedConfigHash(hash string) {
	r.configHashMu.Lock()
	r.configAppliedHash = hash
	r.configHashMu.Unlock()
}

func (r *Runtime) appliedConfigHash() string {
	r.configHashMu.Lock()
	defer r.configHashMu.Unlock()
	return r.configAppliedHash
}

// startConfigWatch consumes the provider watcher until Close cancels it. A
// change is applied under configApplyMu so it can never interleave with the
// API apply/rollback path, and a hash already projected (for example by the
// API's own writeback) is skipped instead of applied twice. A malformed file
// leaves the previous projection in place: ApplyConfig returns the error before
// updating configAppliedHash, and the watcher stays alive for the next edit.
func (r *Runtime) startConfigWatch() {
	if r.configProvider == nil || r.configWatchStop != nil {
		return
	}
	ctx, cancel := context.WithCancel(context.Background())
	ch, err := r.configProvider.Watch(ctx)
	if err != nil || ch == nil {
		cancel()
		return
	}
	done := make(chan struct{})
	r.configWatchDone = done
	r.configWatchStop = func() {
		cancel()
		<-done
	}
	go func() {
		defer close(done)
		for {
			select {
			case <-ctx.Done():
				return
			case _, ok := <-ch:
				if !ok {
					return
				}
				wctx, wcancel := context.WithTimeout(context.Background(), 10*time.Second)
				r.applyConfigFromWatch(wctx)
				wcancel()
			}
		}
	}()
	// Close the startup race: a file edited after the initial ApplyConfig but
	// before the watcher's first snapshot would otherwise be adopted silently.
	wctx, wcancel := context.WithTimeout(context.Background(), 10*time.Second)
	r.applyConfigFromWatch(wctx)
	wcancel()
}

func (r *Runtime) applyConfigFromWatch(ctx context.Context) {
	r.configApplyMu.Lock()
	defer r.configApplyMu.Unlock()
	if r.configProvider == nil || r.configRec == nil {
		return
	}
	snap, err := r.configProvider.Load(ctx)
	if err != nil {
		return
	}
	if snap.Hash == r.appliedConfigHash() {
		return
	}
	if err := r.ApplyConfig(ctx); err != nil {
		log.Printf("app: config watch: apply failed; previous projection retained: %v", err)
	}
}

// applyTriggersFile projects an ItemsFile of triggers into the canonical trigger
// table (A2-5).
func (r *Runtime) applyTriggersFile(ctx context.Context, name string, raw []byte) error {
	var file struct {
		Items []struct {
			Key  string         `json:"key"`
			Name string         `json:"name"`
			Spec map[string]any `json:"spec"`
		} `json:"items"`
	}
	if err := json.Unmarshal(raw, &file); err != nil {
		return fmt.Errorf("app: parse %s: %w", name, err)
	}
	for _, item := range file.Items {
		body := make(map[string]any, len(item.Spec)+2)
		for k, v := range item.Spec {
			body[k] = v
		}
		body["key"] = item.Key
		if item.Name != "" {
			body["name"] = item.Name
		}
		if _, err := r.Scheduler.UpsertTrigger(ctx, r.configEnv, body); err != nil {
			return fmt.Errorf("app: project trigger %q: %w", item.Key, err)
		}
	}
	return nil
}

// applySupervisionFile projects supervision.json ({version, defaults, sessions})
// into per-session supervision policy rows. Each session override is layered over
// the file defaults. Sessions that do not exist yet are skipped: a file bundle
// may declare supervision ahead of provisioning (sessions.json is not processed
// by this runtime yet).
func (r *Runtime) applySupervisionFile(ctx context.Context, raw []byte) error {
	if r.Sentinel == nil {
		return nil
	}
	var file struct {
		Version  int                       `json:"version"`
		Defaults map[string]any            `json:"defaults"`
		Sessions map[string]map[string]any `json:"sessions"`
	}
	if err := json.Unmarshal(raw, &file); err != nil {
		return fmt.Errorf("app: parse supervision.json: %w", err)
	}
	keys, err := r.registeredNotifierKeys(ctx)
	if err != nil {
		return fmt.Errorf("app: read notifier registry: %w", err)
	}
	// Validate the file's policies even when a session does not exist yet: an
	// invalid module must never be silently accepted into the projection.
	if file.Defaults != nil {
		if err := sentinolevaluator.ValidatePolicyBody(file.Defaults, keys); err != nil {
			return fmt.Errorf("app: supervision defaults: %w", err)
		}
	}
	for sessionID, override := range file.Sessions {
		if override == nil {
			return fmt.Errorf("app: supervision session %q: policy must be an object", sessionID)
		}
		if err := sentinolevaluator.ValidatePolicyBody(override, keys); err != nil {
			return fmt.Errorf("app: supervision session %q: %w", sessionID, err)
		}
	}
	for sessionID, override := range file.Sessions {
		merged := make(map[string]any, len(file.Defaults)+len(override))
		for k, v := range file.Defaults {
			merged[k] = v
		}
		for k, v := range override {
			merged[k] = v
		}
		if _, err := r.Sentinel.PutSupervisionPolicy(ctx, r.configEnv, sessionID, merged); err != nil {
			if errors.Is(err, ports.ErrNotFound) {
				continue
			}
			return fmt.Errorf("app: project supervision %q: %w", sessionID, err)
		}
	}
	return nil
}

// configProjectionOnlyFiles are valid config documents that are not generic
// resource envelopes: they are projected directly by ApplyConfig and must be
// hidden from the generic reconciler (bindings.json references operational
// agent_session ids, not config session resources).
var configProjectionOnlyFiles = map[string]bool{
	"supervision.json": true,
	"plugins.json":     true,
	"bindings.json":    true,
}

// configGlobalFiles are startup-only global settings (acp_prod.json). They are
// parsed by cmd/server before the runtime is built (FR-CFG12) and must never
// be expanded by the generic resource reconciler or the apply validator, which
// only understand resource envelopes.
var configGlobalFiles = map[string]bool{
	"acp_prod.json": true,
}

// configReconcilerHiddenFiles is the union of documents the generic reconciler
// must not see: projection-only resources (handled by ApplyConfig) and global
// process settings.
var configReconcilerHiddenFiles = map[string]bool{
	"acp_prod.json":    true,
	"supervision.json": true,
	"plugins.json":     true,
	"bindings.json":    true,
}

// hideFilesProvider wraps a ConfigProvider and removes files that are not
// resource envelopes (supervision.json) before the generic reconciler sees them.
// It is projected directly by ApplyConfig instead.
type hideFilesProvider struct {
	ports.ConfigProvider
	hide map[string]bool
}

func (h hideFilesProvider) Load(ctx context.Context) (ports.Snapshot, error) {
	snap, err := h.ConfigProvider.Load(ctx)
	if err != nil {
		return snap, err
	}
	kept := make(map[string][]byte, len(snap.Files))
	for name, raw := range snap.Files {
		if h.hide[filepath.Base(name)] {
			continue
		}
		kept[name] = raw
	}
	snap.Files = kept
	return snap, nil
}

func (h hideFilesProvider) Export(ctx context.Context, opts ports.ExportOptions) (ports.Bundle, error) {
	b, err := h.ConfigProvider.Export(ctx, opts)
	if err != nil {
		return b, err
	}
	for name := range b.Documents {
		if h.hide[filepath.Base(name)] {
			delete(b.Documents, name)
		}
	}
	return b, nil
}

// SetQuota attaches the FR-OPS3 checker to the persisting supervisor so every
// creation path (API, scheduler, webhook, sentinel) observes the same hard limit.
func (r *Runtime) SetQuota(q ports.WorkspaceQuota) {
	if ps, ok := r.Supervisor.(*persistingSupervisor); ok {
		ps.quota = q
	}
}

// Close stops the config watcher first (so no new projection can start), then
// the scheduler loop, kills every resident agent process and closes the
// database.
func (r *Runtime) Close() {
	if r.configWatchStop != nil {
		r.configWatchStop()
		r.configWatchStop = nil
	}
	if r.schedulerStop != nil {
		r.schedulerStop()
	}
	if r.sentinelStop != nil {
		r.sentinelStop()
	}
	if r.revokeStop != nil {
		r.revokeStop()
	}
	if r.expireStop != nil {
		r.expireStop()
	}
	if r.usageStop != nil {
		r.usageStop()
	}
	if r.eventSubStop != nil {
		r.eventSubStop()
	}
	if r.senderStop != nil {
		r.senderStop()
	}
	// Stop every process notifier child before the database closes: a notifier
	// must never outlive the runtime that owns its reply sink.
	r.stopProcessNotifiers()
	if r.Channel != nil {
		r.Channel.Close()
	}
	if r.Plugin != nil {
		r.Plugin.Close()
	}
	if r.Webhook != nil {
		r.Webhook.Close()
	}
	if r.Core != nil {
		r.Core.Shutdown()
	}
	// Final token sweep: the supervisor already released every session it saw
	// reach session/new; this covers a mint from an Ensure still in flight when
	// shutdown began. Run it while the database is still open.
	if r.mcpRevokeAll != nil {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		r.mcpRevokeAll(ctx)
		cancel()
	}
	if r.DB != nil {
		_ = r.DB.Close()
	}
}

// buildAdapter resolves the adapter key to an argv template. An explicit
// AgentArgv wins; otherwise the builtin registry provides the template.
// AgentEnv is applied as an explicit child-environment overlay, and the
// configured ACP protocol version is pinned on the adapter used for the
// initialize handshake.
func buildAdapter(cfg RuntimeConfig) (ports.AgentAdapter, error) {
	version := cfg.ACPProtocolVersion
	if version == 0 {
		version = agent.DefaultProtocolVersion
	}
	if err := agent.ValidateProtocolVersion(version); err != nil {
		return nil, fmt.Errorf("app: %w", err)
	}
	if len(cfg.AgentArgv) > 0 {
		return agent.NewAdapter(cfg.AgentKey, append([]string(nil), cfg.AgentArgv...)).
			WithProtocolVersion(version).
			WithEnv(cfg.AgentEnv).WithEnvAllow(cfg.AgentEnvAllow...), nil
	}
	registry := agent.NewRegistry()
	adapter, err := registry.For(cfg.AgentKey)
	if err != nil {
		return nil, fmt.Errorf("app: agent %q: %w", cfg.AgentKey, err)
	}
	return adapter.WithProtocolVersion(version).
		WithEnv(cfg.AgentEnv).WithEnvAllow(cfg.AgentEnvAllow...), nil
}

// persistingSupervisor decorates the supervisor port to mirror session state
// into the agent_session table (the durable form A1-5 restarts read back). It
// is the only writer of those rows (single writer per layering-and-modules §2).
// Lifecycle events are emitted by the supervisor itself via Options.EventLog.
type persistingSupervisor struct {
	ports.Supervisor
	store *supervisor.Store
	repo  *sessionRepo
	// quota is the FR-OPS3 workspace hard-limit checker. It is attached by the
	// access assembly after runtime construction so scheduler/webhook/sentinel
	// paths, not only public HTTP handlers, are covered.
	quota ports.WorkspaceQuota
	// onExternalInput opens a new supervision episode for a user-originated
	// turn (A3-4). The evaluator's own supervision* turns do not trigger it.
	onExternalInput func(ctx context.Context, sessionID string)
}

func (p *persistingSupervisor) checkQuota(ctx context.Context, env ports.EnvScope, scope ports.QuotaScope) error {
	if p.quota == nil {
		return nil
	}
	d, err := p.quota.Check(ctx, env, scope)
	if err != nil {
		return &ports.Error{Code: "service_unavailable", Message: "quota check unavailable", HTTPStatus: 503}
	}
	if d.Allowed {
		return nil
	}
	return &ports.Error{Code: "quota_exceeded", Message: "workspace " + string(scope) + " quota exceeded", HTTPStatus: 429}
}

func (p *persistingSupervisor) Ensure(ctx context.Context, spec ports.SessionSpec) (ports.SessionHandle, error) {
	if err := p.checkQuota(ctx, ports.EnvScope{WorkspaceID: spec.WorkspaceID, EnvironmentID: spec.EnvironmentID}, ports.QuotaSessions); err != nil {
		return ports.SessionHandle{}, err
	}
	h, err := p.Supervisor.Ensure(ctx, spec)
	if err != nil {
		return h, err
	}
	if rec, ok := p.store.Get(h.SessionID); ok {
		if perr := p.repo.save(ctx, rec); perr != nil {
			// A session that cannot be persisted is not recoverable; fail the
			// create and reclaim the just-launched process.
			_ = p.Supervisor.Close(context.WithoutCancel(ctx), h.SessionID)
			return h, perr
		}
	}
	return h, nil
}

// Prompt applies the quota gate and records external input; the supervisor's
// OnTurnQueued hook has already persisted the durable turn row before the worker
// is kicked, so a fast completion cannot outrun the row insert.
func (p *persistingSupervisor) Prompt(ctx context.Context, sessionID string, in ports.TurnInput) (ports.TurnID, error) {
	if rec, ok := p.store.Get(sessionID); ok {
		if err := p.checkQuota(ctx, ports.EnvScope{WorkspaceID: rec.WorkspaceID, EnvironmentID: rec.EnvironmentID}, ports.QuotaDailyTurns); err != nil {
			return "", err
		}
	}
	tid, err := p.Supervisor.Prompt(ctx, sessionID, in)
	if err != nil {
		return tid, err
	}
	// A user-originated turn is new external input: it opens a new supervision
	// episode. The evaluator's supervision* turns (nudge/reply) are excluded by
	// prefix; the human-reply path resets the episode explicitly instead.
	if p.onExternalInput != nil && !strings.HasPrefix(in.Source, "supervision") {
		p.onExternalInput(ctx, sessionID)
	}
	return tid, nil
}

func (p *persistingSupervisor) Resume(ctx context.Context, sessionID string) error {
	if err := p.Supervisor.Resume(ctx, sessionID); err != nil {
		return err
	}
	p.persist(ctx, sessionID)
	return nil
}

func (p *persistingSupervisor) Suspend(ctx context.Context, sessionID string) error {
	if err := p.Supervisor.Suspend(ctx, sessionID); err != nil {
		return err
	}
	p.persist(ctx, sessionID)
	return nil
}

func (p *persistingSupervisor) Close(ctx context.Context, sessionID string) error {
	if err := p.Supervisor.Close(ctx, sessionID); err != nil {
		return err
	}
	p.persist(ctx, sessionID)
	return nil
}

// Snapshot refreshes the persisted row after the caller observes the state, so
// usage accrued by completed turns is durable without a completion hook.
func (p *persistingSupervisor) Snapshot(ctx context.Context, sessionID string) (ports.SessionSnapshot, error) {
	snap, err := p.Supervisor.Snapshot(ctx, sessionID)
	if err == nil {
		p.persist(ctx, sessionID)
	}
	return snap, err
}

func (p *persistingSupervisor) persist(ctx context.Context, sessionID string) {
	if rec, ok := p.store.Get(sessionID); ok {
		_ = p.repo.save(ctx, rec)
	}
}

// MCP injection defaults. The command is intentionally a bare executable name:
// agents resolve it on PATH, and operators override it for non-standard
// deployments. The TTL is bounded so a misconfigured flag cannot mint a
// long-lived session credential.
const (
	defaultMCPCommand  = "acp-mcp"
	defaultMCPAPIURL   = "http://127.0.0.1:8080"
	defaultMCPTokenTTL = 24 * time.Hour
	minMCPTokenTTL     = time.Minute
	maxMCPTokenTTL     = 7 * 24 * time.Hour
)

// mintedMCPToken is the revoke handle for one session. Only the token id and
// its scope are kept in memory; the plaintext lives solely in the session/new
// payload handed to the agent process.
type mintedMCPToken struct {
	env ports.EnvScope
	id  string
}

// newSessionMCPFactory returns the supervisor's MCPServers seam and the matching
// RevokeMCPToken callback. The factory mints one mcp:self token per new session,
// stores only its hash through ports.MCPTokenStore, and returns the single
// reserved acp_prod stdio server entry.
func newSessionMCPFactory(database *db.DB, sessions *supervisor.Store, repo *sessionRepo, cfg RuntimeConfig) (func(context.Context, string, ports.SessionSpec) ([]map[string]any, error), func(context.Context, string), func(context.Context)) {
	store := mcptoken.New(database)
	command := strings.TrimSpace(cfg.MCPCommand)
	if command == "" {
		command = defaultMCPCommand
	}
	apiURL := strings.TrimSpace(cfg.MCPAPIURL)
	if apiURL == "" {
		apiURL = defaultMCPAPIURL
	}
	ttl := cfg.MCPTokenTTL
	if ttl <= 0 {
		ttl = defaultMCPTokenTTL
	}
	if ttl < minMCPTokenTTL {
		ttl = minMCPTokenTTL
	}
	if ttl > maxMCPTokenTTL {
		ttl = maxMCPTokenTTL
	}

	var mu sync.Mutex
	minted := make(map[string]mintedMCPToken)

	inject := func(ctx context.Context, sessionID string, spec ports.SessionSpec) ([]map[string]any, error) {
		env := ports.EnvScope{WorkspaceID: spec.WorkspaceID, EnvironmentID: spec.EnvironmentID}
		if env.WorkspaceID == "" || env.EnvironmentID == "" {
			return nil, fmt.Errorf("session scope is empty")
		}
		rec, ok := sessions.Get(sessionID)
		if !ok {
			return nil, fmt.Errorf("session state unavailable")
		}
		// CreateMCPToken only mints for an active agent_session row. Persist the
		// provisioning record first; the persisting decorator refreshes it after
		// Ensure returns, and a provisioning failure persists status=failed.
		if err := repo.save(ctx, rec); err != nil {
			return nil, fmt.Errorf("persist session: %w", err)
		}
		expiresAt := time.Now().UTC().Add(ttl)
		tok, plaintext, err := store.CreateMCPToken(ctx, env, sessionID, ports.MCPPresetSelf, expiresAt)
		if err != nil {
			return nil, fmt.Errorf("mint token: %w", err)
		}
		mu.Lock()
		prev, hadPrev := minted[sessionID]
		minted[sessionID] = mintedMCPToken{env: env, id: tok.ID}
		mu.Unlock()
		if hadPrev {
			// Defensive: Ensure must not run twice for one id, but never leave an
			// older credential usable if it does.
			_ = store.RevokeMCPToken(ctx, prev.env, prev.id)
		}
		return []map[string]any{{
			"name":    "acp_prod",
			"command": command,
			"args":    []string{"--url", apiURL},
			"env": []map[string]any{{
				"name":  "ACP_PROD_MCP_TOKEN",
				"value": plaintext,
			}},
		}}, nil
	}

	revoke := func(ctx context.Context, sessionID string) {
		mu.Lock()
		entry, ok := minted[sessionID]
		if ok {
			delete(minted, sessionID)
		}
		mu.Unlock()
		if !ok {
			return
		}
		// RevokeMCPToken is idempotent; a closed/failed session is rejected by
		// lookup even if this write is lost, so a failure here is not fatal.
		_ = store.RevokeMCPToken(ctx, entry.env, entry.id)
	}

	// revokeAll is the shutdown sweep. The supervisor covers every mint it saw
	// reach session/new; this also releases a token minted by an Ensure that was
	// still in flight when the process began shutting down.
	revokeAll := func(ctx context.Context) {
		mu.Lock()
		entries := make([]mintedMCPToken, 0, len(minted))
		for _, entry := range minted {
			entries = append(entries, entry)
		}
		minted = make(map[string]mintedMCPToken)
		mu.Unlock()
		for _, entry := range entries {
			_ = store.RevokeMCPToken(ctx, entry.env, entry.id)
		}
	}
	return inject, revoke, revokeAll
}

// sessionRepo persists supervisor.Session records to the agent_session table,
// which is the durable form A1-5 restarts read back.
type sessionRepo struct {
	db *db.DB
}

func (r *sessionRepo) save(ctx context.Context, rec *supervisor.Session) error {
	if rec == nil || rec.ID == "" {
		return nil
	}
	if rec.WorkspaceID == "" || rec.EnvironmentID == "" {
		return nil
	}
	usage, err := json.Marshal(rec.Usage)
	if err != nil {
		return fmt.Errorf("app: encode usage: %w", err)
	}
	now := time.Now().UTC().Format(time.RFC3339)
	created := rec.CreatedAt.UTC().Format(time.RFC3339)
	if rec.CreatedAt.IsZero() {
		created = now
	}
	updated := rec.UpdatedAt.UTC().Format(time.RFC3339)
	if rec.UpdatedAt.IsZero() {
		updated = now
	}
	var closedAt any
	if rec.Closed {
		closedAt = updated
	}
	supervision := 0
	if rec.SupervisionEnabled {
		supervision = 1
	}
	agentID := stableAgentID(rec.WorkspaceID, rec.EnvironmentID, rec.AgentKey)
	mode := rec.Mode
	if mode == "" {
		mode = "managed"
	}

	return r.db.Do(ctx, func(tx *sql.Tx) error {
		if _, err := tx.ExecContext(ctx, `
			INSERT INTO agent (id, key, workspace_id, environment_id, name, adapter, argv, cwd, access_mode, status, created_at, updated_at)
			VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, 'available', ?, ?)
			ON CONFLICT(workspace_id, environment_id, key) DO UPDATE SET
			  updated_at=excluded.updated_at`,
			agentID, rec.AgentKey, rec.WorkspaceID, rec.EnvironmentID, rec.AgentKey,
			rec.AgentKey, "[]", rec.Workdir, mode, created, updated); err != nil {
			return fmt.Errorf("app: upsert agent: %w", err)
		}
		if _, err := tx.ExecContext(ctx, `
			INSERT INTO agent_session (
			  id, key, workspace_id, environment_id, agent_id, name, status, mode,
			  wait_reason, acp_session_id, workdir, permission_policy, supervision_enabled,
			  metadata, usage, created_at, updated_at, closed_at)
			VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
			ON CONFLICT(id) DO UPDATE SET
			  status=excluded.status, mode=excluded.mode, wait_reason=excluded.wait_reason,
			  acp_session_id=excluded.acp_session_id, workdir=excluded.workdir,
			  permission_policy=excluded.permission_policy,
			  supervision_enabled=excluded.supervision_enabled,
			  usage=excluded.usage, updated_at=excluded.updated_at, closed_at=excluded.closed_at`,
			rec.ID, rec.ID, rec.WorkspaceID, rec.EnvironmentID, agentID, rec.ID,
			rec.Status, mode, nullable(rec.WaitReason), nullable(rec.AcpSessionID),
			nullable(rec.Workdir), rec.PermissionPolicy, supervision, nil,
			string(usage), created, updated, closedAt); err != nil {
			return fmt.Errorf("app: upsert agent_session: %w", err)
		}
		return nil
	})
}

// saveTurn records the enqueue durably. It is idempotent on
// (session_id, idempotency_key); a turn without a key gets NULL so unrelated
// turns never collide.
func (r *sessionRepo) saveTurn(ctx context.Context, rec *supervisor.Session, tid ports.TurnID, in ports.TurnInput) error {
	if rec == nil || rec.WorkspaceID == "" || rec.EnvironmentID == "" {
		return nil
	}
	input, err := json.Marshal(in)
	if err != nil {
		return err
	}
	var idem any
	if in.IdempotencyKey != "" {
		idem = in.IdempotencyKey
	}
	trace := in.TraceID
	if trace == "" {
		trace = string(tid)
	}
	source := in.Source
	if source == "" {
		source = "api"
	}
	_, err = r.db.ExecContext(ctx, `
		INSERT INTO turn
		  (id, session_id, workspace_id, environment_id, status, source, input,
		   idempotency_key, trace_id, queued_at)
		VALUES (?, ?, ?, ?, 'queued', ?, ?, ?, ?, ?)
		ON CONFLICT(session_id, idempotency_key) DO NOTHING`,
		string(tid), rec.ID, rec.WorkspaceID, rec.EnvironmentID, source, string(input),
		idem, trace, time.Now().UTC().Format(time.RFC3339))
	return err
}

// saveTurnOutput records the bounded assistant text of one completed turn.
// It writes only when a non-empty summary exists; a later retry cannot erase a
// previously persisted output. This is the signal response_duplicate reads.
func (r *sessionRepo) saveTurnOutput(ctx context.Context, turnID, output string) error {
	if turnID == "" || output == "" {
		return nil
	}
	_, err := r.db.ExecContext(ctx, `UPDATE turn SET output = ? WHERE id = ?`, output, turnID)
	return err
}

func (r *sessionRepo) loadInto(ctx context.Context, store *supervisor.Store) error {
	rows, err := r.db.QueryContext(ctx, `
		SELECT s.id, s.workspace_id, s.environment_id, a.key, s.mode, s.workdir,
		       s.permission_policy, s.acp_session_id, s.status, s.wait_reason,
		       s.usage, s.supervision_enabled, s.created_at, s.updated_at, s.closed_at
		  FROM agent_session s
		  JOIN agent a ON a.id = s.agent_id
		 ORDER BY s.created_at ASC`)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		rec, err := scanSession(rows)
		if err != nil {
			return err
		}
		store.Put(rec)
	}
	return rows.Err()
}

type rowScanner interface {
	Scan(dest ...any) error
}

func scanSession(sc rowScanner) (*supervisor.Session, error) {
	var (
		rec                supervisor.Session
		mode, workdir      sql.NullString
		permissionPolicy   sql.NullString
		acpSessionID       sql.NullString
		status             sql.NullString
		waitReason         sql.NullString
		usageRaw           sql.NullString
		supervision        int
		createdRaw, updRaw string
		closedRaw          sql.NullString
	)
	if err := sc.Scan(&rec.ID, &rec.WorkspaceID, &rec.EnvironmentID, &rec.AgentKey,
		&mode, &workdir, &permissionPolicy, &acpSessionID, &status, &waitReason,
		&usageRaw, &supervision, &createdRaw, &updRaw, &closedRaw); err != nil {
		return nil, err
	}
	rec.Mode = mode.String
	rec.Workdir = workdir.String
	rec.PermissionPolicy = permissionPolicy.String
	rec.AcpSessionID = acpSessionID.String
	rec.Status = status.String
	rec.WaitReason = waitReason.String
	rec.SupervisionEnabled = supervision != 0
	if usageRaw.Valid && usageRaw.String != "" {
		_ = json.Unmarshal([]byte(usageRaw.String), &rec.Usage)
	}
	if t, err := time.Parse(time.RFC3339, createdRaw); err == nil {
		rec.CreatedAt = t
	}
	if t, err := time.Parse(time.RFC3339, updRaw); err == nil {
		rec.UpdatedAt = t
	}
	if closedRaw.Valid && closedRaw.String != "" {
		if t, err := time.Parse(time.RFC3339, closedRaw.String); err == nil {
			rec.CompletedAt = &t
		}
		rec.Closed = true
	}
	// A process cannot survive a restart: a session restored mid-flight is
	// reported as suspended until a resume re-establishes it (A1-5).
	if rec.Status == "running" || rec.Status == "provisioning" {
		rec.Status = "suspended"
	}
	return &rec, nil
}

// envScopedStore adapts the config reconciler's workspace-less resource refs to
// the env-scoped resource store: the file config is authoritative for exactly
// one (workspace, environment), so refs are completed with that scope before
// they reach the store. This keeps the reconciler and store decoupled (neither
// imports the other's scope convention).
type envScopedStore struct {
	ports.ResourceStore
	env ports.EnvScope
}

func (s envScopedStore) scope(ref ports.ResourceRef) ports.ResourceRef {
	if ref.WorkspaceID == "" {
		ref.WorkspaceID = s.env.WorkspaceID
	}
	if ref.EnvironmentID == "" {
		ref.EnvironmentID = s.env.EnvironmentID
	}
	return ref
}

func (s envScopedStore) Get(ctx context.Context, ref ports.ResourceRef) (ports.Resource, error) {
	return s.ResourceStore.Get(ctx, s.scope(ref))
}

func (s envScopedStore) Put(ctx context.Context, r ports.Resource, expected uint64) (uint64, error) {
	r.Ref = s.scope(r.Ref)
	return s.ResourceStore.Put(ctx, r, expected)
}

func (s envScopedStore) Delete(ctx context.Context, ref ports.ResourceRef) error {
	return s.ResourceStore.Delete(ctx, s.scope(ref))
}

func (s envScopedStore) List(ctx context.Context, ref ports.ResourceRef, cursor string, limit int) ([]ports.Resource, string, error) {
	return s.ResourceStore.List(ctx, s.scope(ref), cursor, limit)
}

func (s envScopedStore) Tx(ctx context.Context, fn func(ports.Tx) error) error {
	return s.ResourceStore.Tx(ctx, func(tx ports.Tx) error {
		return fn(envScopedTx{Tx: tx, env: s.env})
	})
}

type envScopedTx struct {
	ports.Tx
	env ports.EnvScope
}

func (t envScopedTx) scope(ref ports.ResourceRef) ports.ResourceRef {
	if ref.WorkspaceID == "" {
		ref.WorkspaceID = t.env.WorkspaceID
	}
	if ref.EnvironmentID == "" {
		ref.EnvironmentID = t.env.EnvironmentID
	}
	return ref
}

func (t envScopedTx) Get(ctx context.Context, ref ports.ResourceRef) (ports.Resource, error) {
	return t.Tx.Get(ctx, t.scope(ref))
}

func (t envScopedTx) Put(ctx context.Context, r ports.Resource, expected uint64) (uint64, error) {
	r.Ref = t.scope(r.Ref)
	return t.Tx.Put(ctx, r, expected)
}

func nullable(s string) any {
	if s == "" {
		return nil
	}
	return s
}

// randomSessionID mints a session id that cannot collide with ids restored from
// a previous process (unlike the supervisor's in-process counter).
func randomSessionID() string {
	var b [12]byte
	if _, err := rand.Read(b[:]); err != nil {
		// Entropy failure is fatal for identity; a time-derived fallback would
		// be collision-prone, so surface it loudly.
		panic("app: entropy source failed: " + err.Error())
	}
	return "sess_" + hex.EncodeToString(b[:])
}

// stableAgentID derives a deterministic agent row id from its natural key so
// repeated saves are idempotent under the UNIQUE(workspace, environment, key)
// constraint.
func stableAgentID(workspaceID, environmentID, key string) string {
	sum := sha256.Sum256([]byte(workspaceID + "\x00" + environmentID + "\x00" + key))
	return "agt_" + hex.EncodeToString(sum[:8])
}
