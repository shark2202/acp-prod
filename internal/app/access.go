package app

import (
	"context"
	"io"
	"net/http"
	"os"
	"sync"
	"time"

	"acpprod/internal/api"
	"acpprod/internal/authn-authz"
	"acpprod/internal/cli"
	"acpprod/internal/genui"
	mcptoken "acpprod/internal/mcp-token"
	"acpprod/internal/object-store"
	"acpprod/internal/observer"
	"acpprod/internal/platform/db"
	"acpprod/internal/ports"
	resource "acpprod/internal/resource-store"
)

// AccessConfig configures the access-plane assembly. The composition root is
// the only place implementations are constructed (layering-and-modules §2).
type AccessConfig struct {
	ObjectRoot     string
	MaxObjectBytes int64
	APIBaseURL     string
	// DBPath is the local SQLite path the CLI's db backup/check/migrate/
	// vacuum/shell --read-only subcommands operate on (CLI6). Empty disables
	// those subcommands.
	DBPath string
	// Token is the server-side API key. It is read from the environment by the
	// binary, never from argv (docs/07 §2).
	Token         string
	WorkspaceID   string
	EnvironmentID string
	Scopes        []string
	RateLimit     int
	RateWindow    time.Duration
	// D2 layered limiting. Each is independent; Limit<=0 disables that layer.
	// The token layer uses RateLimit/RateWindow above.
	WorkspaceRate ports.RateSpec
	EndpointRate  ports.RateSpec
	SessionRate   ports.RateSpec
	// FR-OPS3 workspace hard limits. Zero disables a dimension.
	MaxSessions int
	DailyTurns  int
	LogWriter   io.Writer
	// Keys binds additional API tokens to their own (workspace, environment)
	// principals so one process can serve multiple tenants (D1 isolation). The
	// primary Token above is always loaded; Keys is additive.
	Keys []AccessKey
}

// AccessKey is an extra bearer token bound to a single tenant scope.
type AccessKey struct {
	Token         string
	WorkspaceID   string
	EnvironmentID string
	Scopes        []string
}

// Access holds the wired access-plane ports (object store, observability,
// authn/authz, rate limiting, CLI client).
type Access struct {
	ObjectStore   ports.ObjectStore
	Observer      *observer.Telemetry
	Health        *observer.Health
	CLI           ports.CLI
	Authenticator ports.Authenticator
	Authorizer    ports.Authorizer
	RateLimiter   ports.RateLimiter

	rateLimit     int
	rateWindow    time.Duration
	workspaceRate ports.RateSpec
	endpointRate  ports.RateSpec
	sessionRate   ports.RateSpec
	maxSessions   int
	dailyTurns    int

	// runtime, when attached, supplies the runtime-core ports (supervisor,
	// event log/bus) that the access plane delegates to.
	runtime *Runtime
	// authenticator is the concrete bearer verifier; the dynamic MCP token
	// lookup is attached to it once the runtime database is open. mcpTokens is
	// the same store exposed to the /v1/mcp-tokens handlers.
	authenticator *authn.BearerAuthenticator
	mcpTokens     ports.MCPTokenStore
	genui         *genui.Service
	// checksOnce adds the runtime db/migration/plugin readiness probes exactly
	// once, the first time a handler is built with an attached runtime (OB4).
	checksOnce sync.Once
}

// NewAccess constructs and wires the access-plane implementations.
func NewAccess(cfg AccessConfig) (*Access, error) {
	if cfg.ObjectRoot == "" {
		cfg.ObjectRoot = ".acp-prod/objects"
	}
	store, err := objectstore.NewLocal(cfg.ObjectRoot, cfg.MaxObjectBytes)
	if err != nil {
		return nil, err
	}

	root := cfg.ObjectRoot
	health := observer.NewHealth(observer.Check{
		Name: "object_store",
		Fn: func(context.Context) error {
			_, err := os.Stat(root)
			return err
		},
	})

	var keys []authn.KeySpec
	if cfg.Token != "" {
		keys = append(keys, authn.KeySpec{
			Token: cfg.Token,
			Principal: ports.Principal{
				Kind:          "api_key",
				WorkspaceID:   cfg.WorkspaceID,
				EnvironmentID: cfg.EnvironmentID,
				Scopes:        append([]string(nil), cfg.Scopes...),
			},
		})
	}
	for _, k := range cfg.Keys {
		if k.Token == "" {
			continue
		}
		keys = append(keys, authn.KeySpec{
			Token: k.Token,
			Principal: ports.Principal{
				Kind:          "api_key",
				WorkspaceID:   k.WorkspaceID,
				EnvironmentID: k.EnvironmentID,
				Scopes:        append([]string(nil), k.Scopes...),
			},
		})
	}

	client := cli.New(cfg.APIBaseURL, cfg.Token)
	if cfg.DBPath != "" {
		// The cli package never imports storage: the assembly injects the local
		// maintenance entry points (CLI6).
		client = client.WithMaintenance(cli.DBMaintenance{
			Backup: func(ctx context.Context, dst string) error {
				return db.Backup(ctx, cfg.DBPath, dst)
			},
			Check: func(ctx context.Context) error {
				return db.IntegrityCheck(ctx, cfg.DBPath)
			},
			Migrate: func(ctx context.Context) error {
				return db.MigratePath(ctx, cfg.DBPath)
			},
			Vacuum: func(ctx context.Context) error {
				return db.VacuumPath(ctx, cfg.DBPath)
			},
			ShellReadOnly: func(ctx context.Context, query string) (cli.DBQueryResult, error) {
				res, err := db.QueryReadOnlyPath(ctx, cfg.DBPath, query)
				if err != nil {
					return cli.DBQueryResult{}, err
				}
				return cli.DBQueryResult{Columns: res.Columns, Rows: res.Rows}, nil
			},
		})
	}

	authnVerifier := authn.NewBearerAuthenticator(keys)
	return &Access{
		ObjectStore:   store,
		Observer:      observer.New(observer.Options{LogWriter: cfg.LogWriter}),
		Health:        health,
		CLI:           client,
		Authenticator: authnVerifier,
		Authorizer:    authn.NewScopeAuthorizer(),
		RateLimiter:   authn.NewTokenBucketLimiter(),
		authenticator: authnVerifier,
		rateLimit:     cfg.RateLimit,
		rateWindow:    cfg.RateWindow,
		workspaceRate: cfg.WorkspaceRate,
		endpointRate:  cfg.EndpointRate,
		sessionRate:   cfg.SessionRate,
		maxSessions:   cfg.MaxSessions,
		dailyTurns:    cfg.DailyTurns,
	}, nil
}

// AttachRuntime merges the runtime-core ports into the access plane. It must be
// called before Handler() so /v1 stops degrading to 501.
func (a *Access) AttachRuntime(rt *Runtime) {
	a.runtime = rt
	a.ensureMCPTokenStore(rt)
}

// ensureMCPTokenStore wires the database-backed MCP token store into both the
// lifecycle handlers and the bearer authenticator. It is idempotent and only
// runs once the runtime handle exists; before that, dynamic tokens fail closed
// while static API keys keep working.
func (a *Access) ensureMCPTokenStore(rt *Runtime) {
	if rt == nil || rt.DB == nil || a.authenticator == nil || a.mcpTokens != nil {
		return
	}
	store := mcptoken.New(rt.DB)
	a.authenticator.SetMCPTokenLookup(store)
	a.mcpTokens = store
}

// Deps projects the wired components onto the access plane's port surface.
func (a *Access) Deps() api.Deps { return a.depsFor(a.runtime) }

// DepsWith is Deps with rt merged in, without replacing a.runtime. It wires the
// MCP token store the same way AttachRuntime does, so a composition root that
// only calls HandlerWith(rt) still gets dynamic token authentication.
func (a *Access) DepsWith(rt *Runtime) api.Deps {
	a.ensureMCPTokenStore(rt)
	a.ensureGenUI(rt)
	return a.depsFor(rt)
}

// ensureGenUI builds the shared GenUI service once the runtime database exists.
func (a *Access) ensureGenUI(rt *Runtime) {
	if rt == nil || rt.DB == nil || a.genui != nil {
		return
	}
	a.genui = genui.New(rt.DB, genui.Options{Authz: a.Authorizer})
}

func (a *Access) depsFor(rt *Runtime) api.Deps {
	a.ensureMCPTokenStore(rt)
	a.ensureGenUI(rt)
	d := api.Deps{
		Authenticator: a.Authenticator,
		Authorizer:    a.Authorizer,
		RateLimiter:   a.RateLimiter,
		Observer:      a.Observer,
		Ready:         a.Health.Ready,
		MCPTokens:     a.mcpTokens,
		GenUI:         a.genui,
		RateLimit:     a.rateLimit,
		RateWindow:    a.rateWindow,
		WorkspaceRate: a.workspaceRate,
		EndpointRate:  a.endpointRate,
		SessionRate:   a.sessionRate,
	}
	if rt != nil {
		// FR-OPS3: derive quota usage from the runtime's durable tables. Only
		// wire the checker when at least one dimension is enabled.
		if rt.DB != nil && (a.maxSessions > 0 || a.dailyTurns > 0) {
			d.Quota = resource.NewQuota(rt.DB, ports.QuotaLimits{
				MaxSessions: a.maxSessions,
				DailyTurns:  a.dailyTurns,
			})
			// FR-OPS3 must cover scheduler/webhook/sentinel creation paths too,
			// not only the HTTP handlers that see api.Deps.
			rt.SetQuota(d.Quota)
		}
		d.Supervisor = rt.Supervisor
		d.Sessions = rt
		d.Reads = rt
		d.EventLog = rt.EventLog
		d.EventBus = rt.EventBus
		// D3: the runtime owns audit_log/usage_record and satisfies both surfaces.
		d.Audit = rt
		d.Usage = rt
		d.EventSubs = rt
		d.Agents = rt
		d.Config = rt
		d.ConfigWriter = rt
		if rt.Scheduler != nil {
			d.Scheduler = rt.Scheduler
			d.TriggerStore = rt.Scheduler
		}
		if rt.Webhook != nil {
			d.WebhookStore = rt.Webhook
			d.WebhookIngress = rt.Webhook
		}
		if rt.Sentinel != nil {
			d.Supervision = rt.Sentinel
		}
		if rt.Approval != nil {
			d.ApprovalAdmin = rt.Approval
		}
		if rt.SenderAdmin != nil {
			d.SenderAdmin = rt.SenderAdmin
		}
		if rt.Channel != nil {
			d.ChannelAdmin = rt.Channel
		}
		if rt.Plugin != nil {
			d.PluginAdmin = rt.Plugin
		}
		// Admin plugin mutations change the notifier plugin rows; the runtime
		// reconciles the process-form set so an API install goes live without a
		// restart. The method is fail-safe and a no-op without a registry.
		d.NotifierAdmin = rt
		// TurnQueue is intentionally NOT injected: the api prefers a raw
		// Enqueue over supervisor.Prompt when it sees one, which would bypass
		// the worker kick and leave turns unexecuted. The supervisor owns
		// enqueue+kick, so it is the single correct entry point.
	}
	return d
}

// Handler serves /v1 (api) plus /healthz, /readyz and /metrics, with writes
// gated by readiness.
func (a *Access) Handler() http.Handler { return a.handlerFor(a.runtime) }

// HandlerWith is Handler with rt merged in, without mutating a.
func (a *Access) HandlerWith(rt *Runtime) http.Handler { return a.handlerFor(rt) }

func (a *Access) handlerFor(rt *Runtime) http.Handler {
	if rt != nil {
		// OB4: readiness reflects db, migrations and the plugin subsystem, not
		// just the object store. Added once so repeated Handler() calls do not
		// accumulate duplicate probes.
		a.checksOnce.Do(func() {
			a.Health.AddChecks(
				observer.Check{Name: "db", Fn: rt.DBPing},
				observer.Check{Name: "migrations", Fn: rt.MigrationsApplied},
				observer.Check{Name: "plugins", Fn: rt.PluginsReady},
			)
		})
	}
	root := http.NewServeMux()
	apiHandler := api.NewServer(a.depsFor(rt)).Handler()
	root.Handle("/v1/", apiHandler)
	// Inbound webhooks live outside /v1 and authenticate with HMAC inside the
	// ingress; the api handler special-cases /hooks/ so Bearer never applies.
	root.Handle("/hooks/", apiHandler)
	// One-time MCP App view tickets are loaded by the sandboxed iframe without
	// the parent bearer; the API handler serves them under /app-view/.
	root.Handle("/app-view/", apiHandler)
	a.Health.Register(root)
	root.Handle("GET /metrics", a.metricsHandler(rt))
	return observer.WriteGuard(a.Health.Ready, root)
}

// metricsHandler refreshes the durable, DB-derived metric series at scrape time,
// then renders the in-memory counters/gauges. Pulling at scrape keeps the totals
// exact across restarts and avoids double counting (D4).
func (a *Access) metricsHandler(rt *Runtime) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		a.refreshMetrics(r.Context(), rt)
		w.Header().Set("Content-Type", "text/plain; version=0.0.4; charset=utf-8")
		_, _ = io.WriteString(w, a.Observer.RenderMetrics())
	})
}

// refreshMetrics publishes the D4 metric set. Counters come from durable rows
// (turn events, webhook_delivery, message); gauges are current counts. A failing
// query (e.g. DB down) is skipped, so /metrics still serves the in-memory series.
func (a *Access) refreshMetrics(ctx context.Context, rt *Runtime) {
	if a.Observer == nil {
		return
	}
	// rate_limited is an in-memory counter incremented at the 429 site; adding 0
	// registers the series so the name appears even before the first rejection.
	a.Observer.Metric(ctx, "acp_rate_limited_total", 0, map[string]string{"scope": "token"})
	// Live readiness as a gauge so alerting can fire on "readyz down" without a
	// separate probe exporter.
	if a.Health != nil {
		rep, _ := a.Health.Check(ctx)
		ready := 0.0
		if rep.Status == "up" {
			ready = 1
		}
		a.Observer.SetGauge("acp_ready", ready, nil)
	}
	if rt == nil || rt.DB == nil {
		return
	}
	count := func(sql string) (float64, bool) {
		var n int64
		if err := rt.DB.QueryRowContext(ctx, sql).Scan(&n); err != nil {
			return 0, false
		}
		return float64(n), true
	}
	counter := func(name, sql string) {
		if v, ok := count(sql); ok {
			a.Observer.SetMetric(name, v, nil)
		}
	}
	gauge := func(name, sql string) {
		if v, ok := count(sql); ok {
			a.Observer.SetGauge(name, v, nil)
		}
	}
	gauge("acp_sessions_active", `SELECT COUNT(*) FROM agent_session WHERE status <> 'closed'`)
	counter("acp_turns_total", `SELECT COUNT(*) FROM turn`)
	counter("acp_turns_completed_total", `SELECT COUNT(*) FROM event WHERE type = 'turn.completed'`)
	counter("acp_turns_failed_total", `SELECT COUNT(*) FROM event WHERE type = 'turn.failed'`)
	counter("acp_anomalies_detected_total", `SELECT COUNT(*) FROM event WHERE type = 'anomaly.detected'`)
	counter("acp_anomalies_resolved_total", `SELECT COUNT(*) FROM event WHERE type = 'anomaly.resolved'`)
	counter("acp_webhook_deliveries_total", `SELECT COUNT(*) FROM webhook_delivery`)
	counter("acp_webhook_dead_total", `SELECT COUNT(*) FROM webhook_delivery WHERE status = 'matched' AND error IS NOT NULL AND error <> ''`)
	gauge("acp_event_subscriptions_active", `SELECT COUNT(*) FROM event_subscription WHERE status = 'active'`)
	counter("acp_event_subscription_deliveries_total", `SELECT COUNT(*) FROM outbox WHERE kind = 'event_subscription'`)
	counter("acp_event_subscription_dead_total", `SELECT COUNT(*) FROM outbox WHERE kind = 'event_subscription' AND status = 'dead'`)
	// "open" is the unresolved backlog: the open-like set the schema's partial
	// index and reply path treat as live. A delivered escalation advances to
	// awaiting_reply rather than resolved, so filtering on status='open' alone
	// would report zero for any escalation that was actually sent.
	gauge("acp_escalations_open", `SELECT COUNT(*) FROM escalation WHERE status IN ('open','notifying','awaiting_reply','nudged')`)
	gauge("acp_approvals_pending", `SELECT COUNT(*) FROM approval WHERE status = 'pending'`)
	counter("acp_sender_sent_total", `SELECT COUNT(*) FROM message WHERE status = 'sent'`)
	counter("acp_sender_failed_total", `SELECT COUNT(*) FROM message WHERE status = 'failed'`)
}

// Components exposes the wired access-plane ports for the shared dependency
// container.
func (a *Access) Components() Components {
	c := Components{
		ObjectStore:   a.ObjectStore,
		Observer:      a.Observer,
		Health:        a.Health,
		CLI:           a.CLI,
		Authenticator: a.Authenticator,
		Authorizer:    a.Authorizer,
		RateLimiter:   a.RateLimiter,
	}
	if a.runtime != nil {
		c.ResourceStore = a.runtime.ResourceStore
		c.Idempotency = a.runtime.Idempotency
		c.EventLog = a.runtime.EventLog
		c.EventBus = a.runtime.EventBus
		c.Supervisor = a.runtime.Supervisor
		c.TurnQueue = a.runtime.TurnQueue
		c.AgentAdapter = a.runtime.Agent
		c.Scheduler = a.runtime.Scheduler
		c.SecretResolver = a.runtime.SecretResolver
		c.Sentinel = a.runtime.Sentinel
		c.Notifier = a.runtime.Notifier
		c.Approval = a.runtime.Approval
	}
	return c
}

// Close flushes and stops background observers.
func (a *Access) Close() {
	if a.Observer != nil {
		a.Observer.Close()
	}
}
