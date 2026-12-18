// Package api is the HTTP/WS/SSE access plane. It imports only the port
// contracts (acpprod/internal/ports) and the standard library, never an
// implementation package, so the A0-3 dependency gate keeps the access
// surface decoupled from the runtime core.
package api

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"log"
	"net/http"
	"os"
	"strconv"
	"strings"
	"sync"
	"time"

	"acpprod/internal/ports"
)

// SessionReader is the session resource read surface. The runtime satisfies it.
type SessionReader interface {
	SessionGet(ctx context.Context, env ports.EnvScope, id string) (map[string]any, error)
	SessionList(ctx context.Context, env ports.EnvScope, f ports.SessionFilter) (items []map[string]any, next string, hasMore bool, err error)
	// SessionUpdate applies a partial update to the session. Nil fields are
	// unchanged. Policy fields are applied to the supervisor's in-memory record
	// (subsequent decisions see them) and to durable storage atomically per
	// request; supervision changes also rewrite the evaluator policy.
	SessionUpdate(ctx context.Context, env ports.EnvScope, id string, patch ports.SessionPatch) (map[string]any, error)
}

// ResourceReader is the read-only resource surface behind the list/get
// endpoints (turns, trigger runs, agents). The runtime satisfies it.
type ResourceReader interface {
	TurnList(ctx context.Context, env ports.EnvScope, sessionID, after string, limit int) (items []map[string]any, next string, hasMore bool, err error)
	TurnGet(ctx context.Context, env ports.EnvScope, id string) (map[string]any, error)
	TriggerRunList(ctx context.Context, env ports.EnvScope, triggerID string, limit int) ([]map[string]any, error)
	AgentList(ctx context.Context, env ports.EnvScope, after string, limit int) (items []map[string]any, next string, hasMore bool, err error)
	AgentGet(ctx context.Context, env ports.EnvScope, id string) (map[string]any, error)
}

// Deps is the port surface the access plane needs, injected by the composition
// root (internal/app). Nil optional ports degrade closed (501/503/401).
type Deps struct {
	Supervisor ports.Supervisor
	// Sessions is the session resource read surface (GET /v1/sessions/{id}).
	// Structural so api never imports the runtime implementation.
	Sessions SessionReader
	// Reads is the read-only turn/trigger-run/agent surface.
	Reads ResourceReader
	// Config is the bounded config inventory/status surface.
	Config ConfigReader
	// ConfigWriter is the config validate/apply surface (nil degrades closed).
	ConfigWriter  ConfigWriter
	TurnQueue     ports.TurnQueue
	EventLog      ports.EventLog
	EventBus      ports.EventBus
	Authenticator ports.Authenticator
	Authorizer    ports.Authorizer
	RateLimiter   ports.RateLimiter
	// Quota is the FR-OPS3 workspace hard-limit checker. nil disables quota
	// enforcement (bounded deployments opt in via config).
	Quota    ports.WorkspaceQuota
	Observer ports.Observer

	// Scheduler is the automation core (read diagnostics / API seam).
	Scheduler ports.Scheduler
	// TriggerStore is the trigger admin surface (S1/S6/S7). It is a structural
	// interface so api never imports the scheduler implementation.
	TriggerStore TriggerAdmin
	// WebhookStore is the webhook endpoint/delivery admin surface.
	WebhookStore WebhookAdmin
	// WebhookIngress is the signed inbound pipeline used by POST /hooks/{key}.
	WebhookIngress ports.WebhookIngress

	// Supervision is the Sentinel admin surface (escalations, supervision
	// policy, explicit completion). It is a structural interface so api never
	// imports the evaluator implementation.
	Supervision SupervisionAdmin
	// ApprovalAdmin is the approval request/decide/list surface. Structural for
	// the same reason.
	ApprovalAdmin ApprovalAdmin
	// GenUI is the shared GenUI semantic contract (definitions, snapshots,
	// intents, handoff tickets). Structural; nil degrades closed.
	GenUI GenUIAdmin

	// SenderAdmin is the outbound message / suppression / reply routing surface
	// (B). Structural so api never imports the sender implementation.
	SenderAdmin SenderAdmin
	// ChannelAdmin is the channel + binding admin surface (B). channel-host
	// satisfies it directly.
	ChannelAdmin ChannelAdmin
	// PluginAdmin is the plugin host surface (B). The plugin host satisfies it.
	PluginAdmin PluginAdmin
	// NotifierAdmin reconciles the process-form notifier set after a plugin
	// lifecycle change. Nil degrades gracefully.
	NotifierAdmin NotifierAdmin

	// Audit is the append-only audit log (D3). The runtime satisfies it; nil
	// disables audit writes and GET /v1/audit degrades closed.
	Audit AuditAdmin
	// Usage is the usage_record aggregate surface (D3).
	Usage UsageAdmin
	// EventSubs is the outbound event-subscription admin surface (P2).
	EventSubs EventSubscriptionAdmin
	// Agents is the agent registry write surface (P3).
	Agents AgentAdmin

	// MCPTokens is the session-scoped MCP token lifecycle (create/list/revoke).
	// The runtime DB-backed store satisfies it; nil degrades closed.
	MCPTokens ports.MCPTokenStore

	// RateLimit/RateWindow configure the per-token bucket; RateLimit<=0
	// disables limiting.
	RateLimit  int
	RateWindow time.Duration
	// D2 layered limiting. Each dimension is independent; Limit<=0 disables it.
	// Token uses RateLimit/RateWindow above (kept for back-compat).
	WorkspaceRate ports.RateSpec
	EndpointRate  ports.RateSpec
	SessionRate   ports.RateSpec

	// MaxBacklog is the replay window. A cursor older than this (or in the
	// future) triggers an explicit resync instead of a silent gap.
	MaxBacklog int

	// Ready gates writes (returns false -> 503). nil means always ready.
	Ready func() bool

	Now func() time.Time
}

// Server serves /v1 resources, SSE and the WS realtime binding.
type Server struct {
	deps    Deps
	mux     *http.ServeMux
	handler http.Handler

	// selfTriggerMu guards the per-session self-created trigger run budget
	// (FR-MCP7). The general HTTP rate limiter is configurable/optional; this
	// budget is always enforced for mcp:self runs.
	selfTriggerMu   sync.Mutex
	selfTriggerHits map[string][]time.Time
}

func NewServer(deps Deps) *Server {
	if deps.Now == nil {
		deps.Now = time.Now
	}
	if deps.MaxBacklog <= 0 {
		deps.MaxBacklog = 10000
	}
	if deps.RateWindow <= 0 {
		deps.RateWindow = time.Minute
	}
	s := &Server{deps: deps, mux: http.NewServeMux(), selfTriggerHits: make(map[string][]time.Time)}
	s.routes()
	s.handler = s.buildHandler()
	return s
}

// buildHandler routes /hooks/* to a handler that never passes through the
// Bearer authenticator or env-mismatch gate: inbound webhooks authenticate with
// HMAC inside the ingress (docs/12 §3). Everything else uses the normal
// middleware chain.
func (s *Server) buildHandler() http.Handler {
	main := s.withMiddleware(s.mux)
	hooks := http.NewServeMux()
	hooks.HandleFunc("POST /hooks/{key}", s.handleHook)
	hooksHandler := s.withHookGuard(hooks)
	appViews := http.NewServeMux()
	appViews.HandleFunc("GET /app-view/{ticket}", s.handleAppView)
	appViewHandler := s.withHookGuard(appViews)
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasPrefix(r.URL.Path, "/hooks/") {
			hooksHandler.ServeHTTP(w, r)
			return
		}
		// The sandboxed MCP App iframe loads this URL without the parent bearer;
		// a one-time short-lived ticket is the only capability it carries.
		if strings.HasPrefix(r.URL.Path, "/app-view/") {
			appViewHandler.ServeHTTP(w, r)
			return
		}
		main.ServeHTTP(w, r)
	})
}

// withHookGuard adds request-id and panic recovery without Bearer auth.
func (s *Server) withHookGuard(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		rid := requestID(r)
		r = r.WithContext(context.WithValue(r.Context(), reqIDKey, rid))
		defer func() {
			if rec := recover(); rec != nil {
				writeProblem(w, r, &ports.Error{Code: "internal_error", Message: "internal error", HTTPStatus: http.StatusInternalServerError})
			}
		}()
		next.ServeHTTP(w, r)
	})
}

// Handler returns the full middleware-wrapped handler.
func (s *Server) Handler() http.Handler { return s.handler }

func (s *Server) routes() {
	s.mux.HandleFunc("POST /v1/sessions", s.handleCreateSession)
	s.mux.HandleFunc("GET /v1/sessions", s.handleListSessions)
	s.mux.HandleFunc("GET /v1/sessions/{id}", s.handleGetSession)
	s.mux.HandleFunc("DELETE /v1/sessions/{id}", s.handleDeleteSession)
	s.mux.HandleFunc("PATCH /v1/sessions/{id}", s.handlePatchSession)
	s.mux.HandleFunc("PATCH /v1/sessions/{id}/config", s.handleSetSessionConfig)
	s.mux.HandleFunc("POST /v1/sessions/{id}/suspend", s.handleSuspendSession)
	s.mux.HandleFunc("POST /v1/sessions/{id}/resume", s.handleResumeSession)
	s.mux.HandleFunc("GET /v1/sessions/{id}/snapshot", s.handleSnapshot)
	s.mux.HandleFunc("POST /v1/sessions/{id}/turns", s.handleCreateTurn)
	s.mux.HandleFunc("GET /v1/sessions/{id}/turns", s.handleListTurns)
	s.mux.HandleFunc("GET /v1/turns/{id}", s.handleGetTurn)
	s.mux.HandleFunc("GET /v1/triggers/{id}/runs", s.handleListTriggerRuns)
	s.mux.HandleFunc("GET /v1/agents", s.handleListAgents)
	s.mux.HandleFunc("GET /v1/agents/{id}", s.handleGetAgent)
	s.mux.HandleFunc("POST /v1/agents", s.handleCreateAgent)
	s.mux.HandleFunc("PATCH /v1/agents/{id}", s.handlePatchAgent)
	s.mux.HandleFunc("DELETE /v1/agents/{id}", s.handleDeleteAgent)
	s.mux.HandleFunc("GET /v1/agent-catalog", s.handleAgentCatalog)
	s.mux.HandleFunc("POST /v1/agents/{id}/probe", s.handleAgentProbe)
	s.mux.HandleFunc("POST /v1/turns/{id}/cancel", s.handleCancelTurn)
	s.mux.HandleFunc("GET /v1/sessions/{id}/events", s.handleSSE)
	s.mux.HandleFunc("GET /v1/events", s.handleSSE)
	s.mux.HandleFunc("GET /v1/ws", s.handleWS)

	// Triggers (S1/S6/S7).
	s.mux.HandleFunc("POST /v1/triggers", s.handleCreateTrigger)
	s.mux.HandleFunc("GET /v1/triggers", s.handleListTriggers)
	s.mux.HandleFunc("GET /v1/triggers/{id}", s.handleGetTrigger)
	s.mux.HandleFunc("PATCH /v1/triggers/{id}", s.handlePatchTrigger)
	s.mux.HandleFunc("DELETE /v1/triggers/{id}", s.handleDeleteTrigger)
	s.mux.HandleFunc("POST /v1/triggers/{id}/run", s.handleRunTrigger)

	// Webhook endpoints / deliveries. Both path spellings are served so the
	// contract name (/v1/webhook-endpoints) and the short form (/v1/webhooks)
	// address the same resources.
	s.mux.HandleFunc("POST /v1/webhooks", s.handleCreateWebhook)
	s.mux.HandleFunc("GET /v1/webhooks", s.handleListWebhooks)
	s.mux.HandleFunc("GET /v1/webhooks/{id}", s.handleGetWebhook)
	s.mux.HandleFunc("PATCH /v1/webhooks/{id}", s.handlePatchWebhook)
	s.mux.HandleFunc("DELETE /v1/webhooks/{id}", s.handleDeleteWebhook)
	s.mux.HandleFunc("POST /v1/webhook-endpoints", s.handleCreateWebhook)
	s.mux.HandleFunc("GET /v1/webhook-endpoints", s.handleListWebhooks)
	s.mux.HandleFunc("GET /v1/webhook-endpoints/{id}", s.handleGetWebhook)
	s.mux.HandleFunc("PATCH /v1/webhook-endpoints/{id}", s.handlePatchWebhook)
	s.mux.HandleFunc("DELETE /v1/webhook-endpoints/{id}", s.handleDeleteWebhook)
	s.mux.HandleFunc("GET /v1/webhook-deliveries", s.handleListDeliveries)
	s.mux.HandleFunc("POST /v1/webhook-deliveries/{id}/replay", s.handleReplayDelivery)

	// Sentinel supervision: policy, park, escalations, explicit completion.
	s.mux.HandleFunc("GET /v1/sessions/{id}/supervision", s.handleGetSupervision)
	s.mux.HandleFunc("PUT /v1/sessions/{id}/supervision", s.handlePutSupervision)
	s.mux.HandleFunc("POST /v1/sessions/{id}/park", s.handleParkSession)
	s.mux.HandleFunc("POST /v1/sessions/{id}/complete", s.handleCompleteSession)
	s.mux.HandleFunc("GET /v1/escalations", s.handleListEscalations)
	s.mux.HandleFunc("POST /v1/escalations/{id}/reply", s.handleReplyEscalation)

	// Approvals: request/list/decide (decide is human/policy only; agents have no
	// tool and no /v1 credential that can reach it — A3-5).
	s.mux.HandleFunc("POST /v1/approvals", s.handleRequestApproval)
	s.mux.HandleFunc("GET /v1/approvals", s.handleListApprovals)
	s.mux.HandleFunc("GET /v1/approvals/{id}", s.handleGetApproval)
	s.mux.HandleFunc("POST /v1/approvals/{id}/decide", s.handleDecideApproval)
	// FR-A5: effective remembered rules are visible and revocable.
	s.mux.HandleFunc("GET /v1/approval-rules", s.handleListApprovalRules)
	s.mux.HandleFunc("DELETE /v1/approval-rules/{tool}", s.handleDeleteApprovalRule)

	// Audit export + usage report (D3).
	s.mux.HandleFunc("GET /v1/audit", s.handleListAudit)
	s.mux.HandleFunc("GET /v1/usage", s.handleListUsage)
	s.mux.HandleFunc("GET /v1/whoami", s.handleWhoami)
	s.mux.HandleFunc("GET /v1/config", s.handleConfigInventory)
	s.mux.HandleFunc("GET /v1/config/status", s.handleConfigStatus)
	s.mux.HandleFunc("GET /v1/config/export", s.handleConfigExport)
	s.mux.HandleFunc("POST /v1/config/validate", s.handleConfigValidate)
	s.mux.HandleFunc("POST /v1/config/apply", s.handleConfigApply)
	s.mux.HandleFunc("POST /v1/config/rollback", s.handleConfigRollback)
	s.mux.HandleFunc("POST /v1/config/resolve", s.handleConfigResolve)
	s.mux.HandleFunc("POST /v1/mcp-tokens", s.handleCreateMCPToken)
	s.mux.HandleFunc("GET /v1/mcp-tokens", s.handleListMCPTokens)
	s.mux.HandleFunc("DELETE /v1/mcp-tokens/{id}", s.handleRevokeMCPToken)
	s.mux.HandleFunc("POST /v1/event-subscriptions", s.handleCreateEventSubscription)
	s.mux.HandleFunc("GET /v1/event-subscriptions", s.handleListEventSubscriptions)
	s.mux.HandleFunc("GET /v1/event-subscriptions/{id}", s.handleGetEventSubscription)
	s.mux.HandleFunc("PATCH /v1/event-subscriptions/{id}", s.handlePatchEventSubscription)
	s.mux.HandleFunc("DELETE /v1/event-subscriptions/{id}", s.handleDeleteEventSubscription)
	s.mux.HandleFunc("POST /v1/event-subscriptions/{id}/test", s.handleTestEventSubscription)
	s.mux.HandleFunc("POST /v1/event-subscriptions/{id}/replay", s.handleReplayEventSubscription)
	s.mux.HandleFunc("GET /v1/event-subscriptions/{id}/deliveries", s.handleEventSubscriptionDeliveries)

	// Shared GenUI semantic contract (definitions, snapshots, intents, handoff).
	s.mux.HandleFunc("GET /v1/genui/registry", s.handleGenUIRegistry)
	s.mux.HandleFunc("GET /v1/genui/templates", s.handleGenUITemplates)
	s.mux.HandleFunc("GET /v1/genui/workbench", s.handleGenUIWorkbenchGet)
	s.mux.HandleFunc("PUT /v1/genui/workbench/{workbench}", s.handleGenUIWorkbenchPublish)
	s.mux.HandleFunc("POST /v1/genui/workbench/{workbench}/rollback", s.handleGenUIWorkbenchRollback)
	s.mux.HandleFunc("GET /v1/genui/workbench/{workbench}/export", s.handleGenUIWorkbenchExport)
	s.mux.HandleFunc("POST /v1/genui/workbench/{workbench}/import", s.handleGenUIWorkbenchImport)
	s.mux.HandleFunc("POST /v1/genui/query", s.handleGenUIQuery)
	s.mux.HandleFunc("POST /v1/genui/intents/confirm", s.handleGenUIIntentConfirm)
	s.mux.HandleFunc("POST /v1/genui/intents", s.handleGenUIIntentSubmit)
	s.mux.HandleFunc("PUT /v1/genui/results/{call_id}", s.handleGenUIResultPut)
	s.mux.HandleFunc("GET /v1/genui/results/{call_id}", s.handleGenUIResultGet)
	s.mux.HandleFunc("POST /v1/genui/results/{call_id}/app-ticket", s.handleGenUIAppTicket)
	s.mux.HandleFunc("POST /v1/genui/handoff/tickets", s.handleGenUIHandoffIssue)
	s.mux.HandleFunc("POST /v1/genui/handoff/tickets/{id}/redeem", s.handleGenUIHandoffRedeem)
	s.mux.HandleFunc("DELETE /v1/genui/handoff/tickets/{id}", s.handleGenUIHandoffRevoke)
	s.mux.HandleFunc("POST /v1/genui/epoch/switch", s.handleGenUIEpochSwitch)

	s.routesB()
}

// --- middleware -------------------------------------------------------------

type ctxKey int

const (
	reqIDKey ctxKey = iota
	principalKey
)

func (s *Server) withMiddleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		rid := requestID(r)
		r = r.WithContext(context.WithValue(r.Context(), reqIDKey, rid))

		// OPS4: one span per request feeds the structured span log and the
		// Prometheus span/duration series without blocking the request path.
		if s.deps.Observer != nil {
			sctx, end := s.deps.Observer.Span(r.Context(), "http.request")
			r = r.WithContext(sctx)
			defer end()
		}

		defer func() {
			if rec := recover(); rec != nil {
				writeProblem(w, r, &ports.Error{Code: "internal_error", Message: "internal error", HTTPStatus: http.StatusInternalServerError})
			}
		}()

		p, err := s.authenticate(r)
		if err != nil {
			writeProblem(w, r, err)
			return
		}
		r = r.WithContext(context.WithValue(r.Context(), principalKey, p))

		if envMismatch(p, r) {
			writeProblem(w, r, ports.ErrNotFound) // cross-env: never reveal existence
			return
		}

		// D2 layered limiting: workspace -> token -> endpoint -> session. Each
		// enabled dimension is checked independently and the first denial short-
		// circuits (a 429 from one layer never consumes budget from the others).
		for _, dim := range s.rateDimensions(r, p) {
			d, lerr := s.deps.RateLimiter.Allow(r.Context(), ports.RateKey{
				WorkspaceID:   p.WorkspaceID,
				EnvironmentID: p.EnvironmentID,
				Scope:         dim.scope,
				ID:            dim.id,
				Limit:         dim.spec.Limit,
				Window:        dim.spec.Window,
			})
			if lerr != nil {
				writeProblem(w, r, &ports.Error{Code: "service_unavailable", Message: lerr.Error(), HTTPStatus: http.StatusServiceUnavailable})
				return
			}
			w.Header().Set("RateLimit-Limit", strconv.Itoa(dim.spec.Limit))
			if d.Remaining >= 0 {
				w.Header().Set("RateLimit-Remaining", strconv.Itoa(d.Remaining))
			}
			if !d.Allowed {
				if s.deps.Observer != nil {
					s.deps.Observer.Metric(r.Context(), "acp_rate_limited_total", 1, map[string]string{"scope": dim.scope})
				}
				writeRateLimited(w, r, d)
				return
			}
		}

		if s.deps.Ready != nil && isWriteMethod(r.Method) && !s.deps.Ready() {
			writeProblem(w, r, &ports.Error{Code: "service_unavailable", Message: "runtime not ready", HTTPStatus: http.StatusServiceUnavailable})
			return
		}

		// Streaming reads (SSE/WS) pass through untouched; only writes are
		// status-recorded so the audit trail can attribute them (D3).
		if !isWriteMethod(r.Method) {
			next.ServeHTTP(w, r)
			return
		}
		sw := &statusWriter{ResponseWriter: w, status: http.StatusOK}
		next.ServeHTTP(sw, r)
		s.recordAudit(r, p, sw.status)
	})
}

func (s *Server) authenticate(r *http.Request) (ports.Principal, error) {
	if s.deps.Authenticator == nil {
		return ports.Principal{}, ports.ErrUnauthorized
	}
	cred := ports.Credential{Kind: "api_key", Token: r.Header.Get("Authorization")}
	return s.deps.Authenticator.Authenticate(r.Context(), cred)
}

func (s *Server) authorize(r *http.Request, action string, ref ports.ResourceRef) error {
	p, _ := principalFrom(r)
	return s.authorizeP(r.Context(), p, action, ref)
}

func (s *Server) authorizeP(ctx context.Context, p ports.Principal, action string, ref ports.ResourceRef) error {
	// Deliberate fail-closed boundary: webhook endpoints and deliveries are
	// environment-global and carry no session ownership column, so an mcp:self
	// token has no legitimate subset to manage. Deny the whole surface instead
	// of inventing ownership (the limitation is documented in tests).
	if mcpSelfScoped(p) && webhookSurfaceKind(ref.Kind) {
		return &ports.Error{
			Code:       "insufficient_scope",
			Message:    "mcp:self tokens cannot manage environment-global webhook resources",
			HTTPStatus: http.StatusForbidden,
		}
	}
	if s.deps.Authorizer == nil {
		return nil
	}
	return s.deps.Authorizer.Authorize(ctx, p, ports.Action{Name: action}, ref)
}

func principalFrom(r *http.Request) (ports.Principal, bool) {
	p, ok := r.Context().Value(principalKey).(ports.Principal)
	return p, ok
}

// sessionInScope reports whether the authenticated principal owns the session.
// It is the D1 multi-tenant gate: a cross-workspace/environment id is treated as
// not found so its existence never leaks. A nil Supervisor cannot resolve
// ownership, so it fails closed.
func (s *Server) sessionInScope(ctx context.Context, p ports.Principal, sessionID string) bool {
	if s.deps.Supervisor == nil {
		return false
	}
	sc, ok := s.deps.Supervisor.SessionScope(ctx, sessionID)
	if !ok {
		return false
	}
	return p.WorkspaceID == sc.WorkspaceID && p.EnvironmentID == sc.EnvironmentID
}

// turnInScope applies the same gate to a turn id via its owning session.
func (s *Server) turnInScope(ctx context.Context, p ports.Principal, turnID string) bool {
	if s.deps.Supervisor == nil {
		return false
	}
	sc, ok := s.deps.Supervisor.TurnScope(ctx, turnID)
	if !ok {
		return false
	}
	return p.WorkspaceID == sc.WorkspaceID && p.EnvironmentID == sc.EnvironmentID
}

func requestIDFrom(r *http.Request) string {
	if v, ok := r.Context().Value(reqIDKey).(string); ok {
		return v
	}
	return ""
}

func requestID(r *http.Request) string {
	if v := strings.TrimSpace(r.Header.Get("X-Request-Id")); v != "" {
		return v
	}
	var b [12]byte
	if _, err := rand.Read(b[:]); err != nil {
		return "req_fallback"
	}
	return "req_" + hex.EncodeToString(b[:])
}

func tokenID(r *http.Request) string {
	sum := sha256.Sum256([]byte(r.Header.Get("Authorization")))
	return hex.EncodeToString(sum[:8])
}

// envMismatch rejects a request whose declared workspace/environment differs
// from the authenticated principal.
func envMismatch(p ports.Principal, r *http.Request) bool {
	ws := r.Header.Get("X-Workspace-Id")
	env := r.Header.Get("X-Environment-Id")
	if ws == "" {
		ws = r.URL.Query().Get("workspace_id")
	}
	if env == "" {
		env = r.URL.Query().Get("environment_id")
	}
	if ws != "" && p.WorkspaceID != "" && ws != p.WorkspaceID {
		return true
	}
	if env != "" && p.EnvironmentID != "" && env != p.EnvironmentID {
		return true
	}
	return false
}

func isWriteMethod(m string) bool {
	switch m {
	case http.MethodPost, http.MethodPut, http.MethodPatch, http.MethodDelete:
		return true
	}
	return false
}

// rateDimension is one independently-configured limiting layer.
type rateDimension struct {
	scope string
	id    string
	spec  ports.RateSpec
}

// rateDimensions returns the ordered enabled limiting layers for a request:
// workspace -> token -> endpoint -> session (D2). A layer is skipped when its
// Limit is <= 0 (disabled) or it has no identifier (e.g. the session layer on a
// non-session path). The caller checks them in order and short-circuits on the
// first denial, so exhausting one layer never consumes another layer's budget.
func (s *Server) rateDimensions(r *http.Request, p ports.Principal) []rateDimension {
	all := []rateDimension{
		{scope: "workspace", id: p.WorkspaceID, spec: s.deps.WorkspaceRate},
		{scope: "token", id: tokenID(r), spec: ports.RateSpec{Limit: s.deps.RateLimit, Window: s.deps.RateWindow}},
		{scope: "endpoint", id: endpointKey(r), spec: s.deps.EndpointRate},
		{scope: "session", id: sessionIDFromPath(r.URL.Path), spec: s.deps.SessionRate},
	}
	var out []rateDimension
	for _, d := range all {
		if d.spec.Limit <= 0 || d.id == "" {
			continue
		}
		if d.spec.Window <= 0 {
			d.spec.Window = time.Minute
		}
		out = append(out, d)
	}
	return out
}

// endpointKey names a limiting bucket per route rather than per concrete
// resource: variable id segments are collapsed to "{id}" so requests to the same
// route share one bucket (and an attacker cannot grow the limiter unbounded by
// varying path ids). The session layer, not this one, isolates by session.
func endpointKey(r *http.Request) string {
	return r.Method + " " + pathTemplate(r.URL.Path)
}

// pathTemplate replaces id-like path segments with "{id}". Static route words
// ("v1", "sessions", "turns", "webhook-deliveries") are all two-char or letter-
// only; ids carry a digit or underscore ("sess_7", UUIDs) so they are collapsed.
func pathTemplate(path string) string {
	parts := strings.Split(strings.Trim(path, "/"), "/")
	for i, seg := range parts {
		if isIDLikeSegment(seg) {
			parts[i] = "{id}"
		}
	}
	return "/" + strings.Join(parts, "/")
}

func isIDLikeSegment(seg string) bool {
	if len(seg) <= 2 {
		return false // "v1", "ws"
	}
	for i := 0; i < len(seg); i++ {
		if c := seg[i]; c == '_' || (c >= '0' && c <= '9') {
			return true
		}
	}
	return false
}

// sessionIDFromPath returns the session id for a /v1/sessions/{id}/... route so
// the session limiting layer can bucket per session; any other path yields "".
func sessionIDFromPath(path string) string {
	parts := strings.Split(strings.Trim(path, "/"), "/")
	if len(parts) >= 3 && parts[0] == "v1" && parts[1] == "sessions" {
		return parts[2]
	}
	return ""
}

// --- handlers ---------------------------------------------------------------

func (s *Server) handleCreateSession(w http.ResponseWriter, r *http.Request) {
	p, _ := principalFrom(r)
	var req struct {
		Agent              string         `json:"agent"`
		Name               string         `json:"name"`
		Workdir            string         `json:"workdir"`
		PermissionPolicy   string         `json:"permission_policy"`
		SupervisionEnabled bool           `json:"supervision_enabled"`
		WorkspaceID        string         `json:"workspace_id"`
		EnvironmentID      string         `json:"environment_id"`
		Metadata           map[string]any `json:"metadata"`
	}
	if err := decodeJSON(r, &req); err != nil {
		writeProblem(w, r, invalidRequest("invalid JSON body"))
		return
	}
	if req.Agent == "" {
		writeProblem(w, r, validationFailed("agent is required", "/agent"))
		return
	}
	// ACP session/new requires an absolute cwd. The public contract makes
	// workdir optional (defaulting to the agent cwd); for a managed session
	// the runtime's cwd is the only stable default, and real agents such as
	// codex-acp reject an empty cwd.
	if strings.TrimSpace(req.Workdir) == "" {
		wd, err := os.Getwd()
		if err != nil {
			writeProblem(w, r, &ports.Error{Code: "internal_error", Message: "resolve default workdir", HTTPStatus: 500})
			return
		}
		req.Workdir = wd
	}
	if req.EnvironmentID != "" && p.EnvironmentID != "" && req.EnvironmentID != p.EnvironmentID {
		writeProblem(w, r, ports.ErrNotFound)
		return
	}
	if err := s.authorize(r, "sessions:write", ports.ResourceRef{WorkspaceID: p.WorkspaceID, EnvironmentID: p.EnvironmentID, Kind: "session"}); err != nil {
		writeProblem(w, r, err)
		return
	}
	if s.deps.Supervisor == nil {
		writeProblem(w, r, ports.ErrUnsupported)
		return
	}
	// FR-OPS3: enforce the workspace hard limit before a session process or
	// row is created. A storage error fails closed (503), never admits.
	if s.enforceQuota(w, r, p, ports.QuotaSessions) {
		return
	}
	h, err := s.deps.Supervisor.Ensure(r.Context(), ports.SessionSpec{
		WorkspaceID:        p.WorkspaceID,
		EnvironmentID:      p.EnvironmentID,
		AgentKey:           req.Agent,
		Mode:               "managed",
		Workdir:            req.Workdir,
		PermissionPolicy:   req.PermissionPolicy,
		SupervisionEnabled: req.SupervisionEnabled,
		Metadata:           req.Metadata,
	})
	if err != nil {
		writeProblem(w, r, err)
		return
	}
	writeJSON(w, http.StatusCreated, map[string]any{"session_id": h.SessionID, "status": h.Status})
}

func (s *Server) handleListSessions(w http.ResponseWriter, r *http.Request) {
	p, _ := principalFrom(r)
	if err := s.authorize(r, "sessions:read", ports.ResourceRef{WorkspaceID: p.WorkspaceID, EnvironmentID: p.EnvironmentID, Kind: "session"}); err != nil {
		writeProblem(w, r, err)
		return
	}
	if s.deps.Sessions == nil {
		writeProblem(w, r, ports.ErrUnsupported)
		return
	}
	// An mcp:self token is bound to its own session; never enumerate the
	// environment's other sessions (docs/09 §5.4).
	if mcpSelfScoped(p) {
		out, err := s.deps.Sessions.SessionGet(r.Context(), envScope(p), p.SessionID)
		if err != nil {
			if errors.Is(err, ports.ErrNotFound) {
				writeJSON(w, http.StatusOK, map[string]any{"data": []map[string]any{}, "next_cursor": "", "has_more": false})
				return
			}
			writeProblem(w, r, err)
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"data": []map[string]any{out}, "next_cursor": "", "has_more": false})
		return
	}
	q := r.URL.Query()
	items, next, hasMore, err := s.deps.Sessions.SessionList(r.Context(), envScope(p), ports.SessionFilter{
		Status:  strings.TrimSpace(q.Get("status")),
		AgentID: strings.TrimSpace(q.Get("agent_id")),
		After:   strings.TrimSpace(q.Get("after")),
		Limit:   queryLimit(r),
	})
	if err != nil {
		writeProblem(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"data": items, "next_cursor": next, "has_more": hasMore})
}

func (s *Server) handleGetSession(w http.ResponseWriter, r *http.Request) {
	p, _ := principalFrom(r)
	id := r.PathValue("id")
	if err := s.authorize(r, "sessions:read", ports.ResourceRef{WorkspaceID: p.WorkspaceID, EnvironmentID: p.EnvironmentID, Kind: "session", Key: id}); err != nil {
		writeProblem(w, r, err)
		return
	}
	if s.deps.Sessions == nil {
		writeProblem(w, r, ports.ErrUnsupported)
		return
	}
	out, err := s.deps.Sessions.SessionGet(r.Context(), envScope(p), id)
	if err != nil {
		writeProblem(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, out)
}

// handlePatchSession serves PATCH /v1/sessions/{id}. name/metadata are the
// projection fields; permission_policy and supervision are applied at runtime
// too: the handler updates the supervisor's in-memory record (so the next
// permission decision and turn-end park use the new value) and the durable
// session/policy rows through SessionUpdate, which compensates on failure.
//
// permission_policy requires sessions:write (the same scope as any session
// mutation); supervision additionally requires supervision:write and is never
// writable by an mcp:self token, matching PUT /v1/sessions/{id}/supervision.
func (s *Server) handlePatchSession(w http.ResponseWriter, r *http.Request) {
	p, _ := principalFrom(r)
	id := r.PathValue("id")
	if err := s.authorize(r, "sessions:write", ports.ResourceRef{WorkspaceID: p.WorkspaceID, EnvironmentID: p.EnvironmentID, Kind: "session", Key: id}); err != nil {
		writeProblem(w, r, err)
		return
	}
	if s.deps.Sessions == nil {
		writeProblem(w, r, ports.ErrUnsupported)
		return
	}
	var body map[string]any
	if err := decodeJSON(r, &body); err != nil {
		writeProblem(w, r, invalidRequest("invalid JSON body"))
		return
	}
	var (
		patch          ports.SessionPatch
		supervisionSet bool
	)
	for k, v := range body {
		switch k {
		case "name":
			sv, ok := v.(string)
			if !ok {
				writeProblem(w, r, validationFailed("name must be a string", "/name"))
				return
			}
			patch.Name = &sv
		case "metadata":
			mv, ok := v.(map[string]any)
			if !ok {
				writeProblem(w, r, validationFailed("metadata must be an object", "/metadata"))
				return
			}
			patch.Metadata = mv
		case "permission_policy":
			sv, ok := v.(string)
			if !ok {
				writeProblem(w, r, validationFailed("permission_policy must be a string", "/permission_policy"))
				return
			}
			patch.PermissionPolicy = &sv
		case "supervision":
			obj, ok := v.(map[string]any)
			if !ok {
				writeProblem(w, r, validationFailed("supervision must be an object", "/supervision"))
				return
			}
			enabled, ok := obj["enabled"].(bool)
			if !ok {
				writeProblem(w, r, validationFailed("supervision.enabled must be a boolean", "/supervision/enabled"))
				return
			}
			for sk := range obj {
				if sk != "enabled" {
					writeProblem(w, r, validationFailed("field is not mutable at runtime: supervision."+sk, "/supervision/"+sk))
					return
				}
			}
			if supervisionSet {
				writeProblem(w, r, validationFailed("supervision and supervision_enabled are mutually exclusive", "/supervision"))
				return
			}
			supervisionSet = true
			patch.SupervisionEnabled = &enabled
		case "supervision_enabled":
			bv, ok := v.(bool)
			if !ok {
				writeProblem(w, r, validationFailed("supervision_enabled must be a boolean", "/supervision_enabled"))
				return
			}
			if supervisionSet {
				writeProblem(w, r, validationFailed("supervision and supervision_enabled are mutually exclusive", "/supervision"))
				return
			}
			supervisionSet = true
			patch.SupervisionEnabled = &bv
		default:
			writeProblem(w, r, validationFailed("field is not mutable at runtime: "+k, "/"+k))
			return
		}
	}
	if patch.Name == nil && patch.Metadata == nil && patch.PermissionPolicy == nil && patch.SupervisionEnabled == nil {
		writeProblem(w, r, validationFailed("empty update", ""))
		return
	}
	// Supervision policy is a privilege boundary separate from ordinary session
	// writes (docs/09 §5.4): a self token may complete its session but must
	// never relax or tighten its own supervision.
	if patch.SupervisionEnabled != nil {
		if mcpSelfScoped(p) {
			writeProblem(w, r, insufficientScope("supervision:policy"))
			return
		}
		if err := s.authorize(r, "supervision:write", ports.ResourceRef{WorkspaceID: p.WorkspaceID, EnvironmentID: p.EnvironmentID, Kind: "session", Key: id}); err != nil {
			writeProblem(w, r, err)
			return
		}
	}
	out, err := s.deps.Sessions.SessionUpdate(r.Context(), envScope(p), id, patch)
	if err != nil {
		writeProblem(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, out)
}

// handleSetSessionConfig serves PATCH /v1/sessions/{id}/config. It forwards one
// ACP session/set_config_option to the session's resident agent and returns the
// agent's applied projection. The option catalog belongs to the agent: acp_prod
// validates only the request envelope, so an agent-rejected option is a
// structured 422 while the session remains usable.
func (s *Server) handleSetSessionConfig(w http.ResponseWriter, r *http.Request) {
	p, _ := principalFrom(r)
	id := r.PathValue("id")
	if err := s.authorize(r, "sessions:write", ports.ResourceRef{WorkspaceID: p.WorkspaceID, EnvironmentID: p.EnvironmentID, Kind: "session", Key: id}); err != nil {
		writeProblem(w, r, err)
		return
	}
	if s.deps.Supervisor == nil {
		writeProblem(w, r, ports.ErrUnsupported)
		return
	}
	if !s.sessionInScope(r.Context(), p, id) || (mcpSelfScoped(p) && p.SessionID != id) {
		writeProblem(w, r, ports.ErrNotFound)
		return
	}
	var req struct {
		ConfigID string          `json:"config_id"`
		Value    json.RawMessage `json:"value"`
	}
	if err := decodeJSON(r, &req); err != nil {
		writeProblem(w, r, invalidRequest("invalid JSON body"))
		return
	}
	if strings.TrimSpace(req.ConfigID) == "" {
		writeProblem(w, r, validationFailed("config_id is required", "/config_id"))
		return
	}
	if len(req.Value) == 0 || string(req.Value) == "null" {
		writeProblem(w, r, validationFailed("value is required", "/value"))
		return
	}
	var value any
	if err := json.Unmarshal(req.Value, &value); err != nil {
		writeProblem(w, r, validationFailed("value must be valid JSON", "/value"))
		return
	}
	switch value.(type) {
	case string, bool, float64:
	default:
		writeProblem(w, r, validationFailed("value must be a string, boolean, or number", "/value"))
		return
	}
	res, err := s.deps.Supervisor.SetConfigOption(r.Context(), id, req.ConfigID, value)
	if err != nil {
		writeProblem(w, r, err)
		return
	}
	if res.ConfigOptions == nil {
		res.ConfigOptions = []map[string]any{}
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"session_id":     id,
		"config_id":      req.ConfigID,
		"value":          value,
		"config_options": res.ConfigOptions,
	})
}

// handleSuspendSession reclaims the agent process while preserving the
// session (idle reclaim). The session stays resumable; a running turn is 409.
func (s *Server) handleSuspendSession(w http.ResponseWriter, r *http.Request) {
	p, _ := principalFrom(r)
	id := r.PathValue("id")
	if err := s.authorize(r, "sessions:write", ports.ResourceRef{WorkspaceID: p.WorkspaceID, EnvironmentID: p.EnvironmentID, Kind: "session", Key: id}); err != nil {
		writeProblem(w, r, err)
		return
	}
	if s.deps.Supervisor == nil {
		writeProblem(w, r, ports.ErrUnsupported)
		return
	}
	if !s.sessionInScope(r.Context(), p, id) || (mcpSelfScoped(p) && p.SessionID != id) {
		writeProblem(w, r, ports.ErrNotFound)
		return
	}
	if err := s.deps.Supervisor.Suspend(r.Context(), id); err != nil {
		writeProblem(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"session_id": id, "status": "suspended"})
}

// handleResumeSession explicitly resumes a suspended/failed session through the
// same supervisor path used by idle reclaim; it never creates a new ACP session.
func (s *Server) handleResumeSession(w http.ResponseWriter, r *http.Request) {
	p, _ := principalFrom(r)
	id := r.PathValue("id")
	if err := s.authorize(r, "sessions:write", ports.ResourceRef{WorkspaceID: p.WorkspaceID, EnvironmentID: p.EnvironmentID, Kind: "session", Key: id}); err != nil {
		writeProblem(w, r, err)
		return
	}
	if s.deps.Supervisor == nil {
		writeProblem(w, r, ports.ErrUnsupported)
		return
	}
	if !s.sessionInScope(r.Context(), p, id) || (mcpSelfScoped(p) && p.SessionID != id) {
		writeProblem(w, r, ports.ErrNotFound)
		return
	}
	if err := s.deps.Supervisor.Resume(r.Context(), id); err != nil {
		writeProblem(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"session_id": id, "status": "idle"})
}

func (s *Server) handleDeleteSession(w http.ResponseWriter, r *http.Request) {
	p, _ := principalFrom(r)
	id := r.PathValue("id")
	if err := s.authorize(r, "sessions:write", ports.ResourceRef{WorkspaceID: p.WorkspaceID, EnvironmentID: p.EnvironmentID, Kind: "session", Key: id}); err != nil {
		writeProblem(w, r, err)
		return
	}
	if s.deps.Supervisor == nil {
		writeProblem(w, r, ports.ErrUnsupported)
		return
	}
	if !s.sessionInScope(r.Context(), p, id) {
		writeProblem(w, r, ports.ErrNotFound)
		return
	}
	if err := s.deps.Supervisor.Close(r.Context(), id); err != nil {
		writeProblem(w, r, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (s *Server) handleSnapshot(w http.ResponseWriter, r *http.Request) {
	p, _ := principalFrom(r)
	id := r.PathValue("id")
	if err := s.authorize(r, "sessions:read", ports.ResourceRef{WorkspaceID: p.WorkspaceID, EnvironmentID: p.EnvironmentID, Kind: "session", Key: id}); err != nil {
		writeProblem(w, r, err)
		return
	}
	if s.deps.Supervisor == nil {
		writeProblem(w, r, ports.ErrUnsupported)
		return
	}
	if !s.sessionInScope(r.Context(), p, id) {
		writeProblem(w, r, ports.ErrNotFound)
		return
	}
	snap, err := s.deps.Supervisor.Snapshot(r.Context(), id)
	if err != nil {
		writeProblem(w, r, err)
		return
	}
	// Struct output with a wire-safe usage block: cost_usd is null unless the
	// cost is computable (cost_status=="ok") and context_used/context_size are
	// null when the agent never reported context occupancy. This keeps the
	// snapshot semantically identical to GET /v1/usage (never 0 for unknown).
	writeJSON(w, http.StatusOK, snapshotWireFrom(snap))
}

// snapshotUsageWire is the wire contract for a session snapshot's usage block.
type snapshotUsageWire struct {
	InputTokens       int64    `json:"input_tokens"`
	OutputTokens      int64    `json:"output_tokens"`
	CachedInputTokens int64    `json:"cached_input_tokens"`
	ActiveMinutes     int64    `json:"active_minutes"`
	Turns             int64    `json:"turns"`
	TokensReported    bool     `json:"tokens_reported"`
	CostUSD           *float64 `json:"cost_usd"`
	CostStatus        string   `json:"cost_status,omitempty"`
	Currency          string   `json:"currency,omitempty"`
	Model             string   `json:"model,omitempty"`
	Provider          string   `json:"provider,omitempty"`
	ContextUsed       *int64   `json:"context_used"`
	ContextSize       *int64   `json:"context_size"`
}

type sessionSnapshotWire struct {
	SessionID  string            `json:"session_id"`
	Status     string            `json:"status"`
	WaitReason string            `json:"wait_reason,omitempty"`
	Depth      int               `json:"depth"`
	Usage      snapshotUsageWire `json:"usage"`
}

func snapshotWireFrom(snap ports.SessionSnapshot) sessionSnapshotWire {
	w := sessionSnapshotWire{SessionID: snap.SessionID, Status: snap.Status, WaitReason: snap.WaitReason, Depth: snap.Depth,
		Usage: snapshotUsageWire{
			InputTokens: snap.Usage.InputTokens, OutputTokens: snap.Usage.OutputTokens,
			CachedInputTokens: snap.Usage.CachedInputTokens, ActiveMinutes: snap.Usage.ActiveMinutes,
			Turns: snap.Usage.Turns, TokensReported: snap.Usage.Reported,
			CostStatus: snap.Usage.CostStatus, Currency: snap.Usage.Currency,
			Model: snap.Usage.Model, Provider: snap.Usage.Provider,
		}}
	if snap.Usage.CostStatus == "ok" {
		v := snap.Usage.CostUSD
		w.Usage.CostUSD = &v
	}
	if snap.Usage.ContextSize > 0 {
		used, size := snap.Usage.ContextUsed, snap.Usage.ContextSize
		w.Usage.ContextUsed = &used
		w.Usage.ContextSize = &size
	}
	return w
}

func (s *Server) handleCreateTurn(w http.ResponseWriter, r *http.Request) {
	p, _ := principalFrom(r)
	sid := r.PathValue("id")
	var req struct {
		Text           string              `json:"text"`
		Resources      []ports.ResourceRef `json:"resources"`
		IdempotencyKey string              `json:"idempotency_key"`
	}
	if err := decodeJSON(r, &req); err != nil {
		writeProblem(w, r, invalidRequest("invalid JSON body"))
		return
	}
	if req.Text == "" {
		writeProblem(w, r, validationFailed("text is required", "/text"))
		return
	}
	if err := s.authorize(r, "turns:write", ports.ResourceRef{WorkspaceID: p.WorkspaceID, EnvironmentID: p.EnvironmentID, Kind: "session", Key: sid}); err != nil {
		writeProblem(w, r, err)
		return
	}
	// D1: a turn is a write into the session; refuse a cross-tenant session id
	// with 404 before it reaches the queue/supervisor.
	if s.deps.Supervisor != nil && !s.sessionInScope(r.Context(), p, sid) {
		writeProblem(w, r, ports.ErrNotFound)
		return
	}
	// FR-OPS3: the daily turn quota is checked before enqueue, so a rejected
	// turn has no durable row, event, or supervisor side effect.
	if s.enforceQuota(w, r, p, ports.QuotaDailyTurns) {
		return
	}
	idem := r.Header.Get("Idempotency-Key")
	if idem == "" {
		idem = req.IdempotencyKey
	}
	in := ports.TurnInput{Text: req.Text, Resources: req.Resources, Source: "api", IdempotencyKey: idem, TraceID: requestIDFrom(r)}
	if s.deps.TurnQueue != nil {
		tid, err := s.deps.TurnQueue.Enqueue(r.Context(), sid, in)
		if err != nil {
			writeProblem(w, r, err)
			return
		}
		writeJSON(w, http.StatusAccepted, map[string]any{"turn_id": string(tid)})
		return
	}
	if s.deps.Supervisor != nil {
		tid, err := s.deps.Supervisor.Prompt(r.Context(), sid, in)
		if err != nil {
			writeProblem(w, r, err)
			return
		}
		writeJSON(w, http.StatusAccepted, map[string]any{"turn_id": string(tid)})
		return
	}
	writeProblem(w, r, ports.ErrUnsupported)
}

func (s *Server) handleCancelTurn(w http.ResponseWriter, r *http.Request) {
	p, _ := principalFrom(r)
	id := r.PathValue("id")
	if err := s.authorize(r, "turns:write", ports.ResourceRef{WorkspaceID: p.WorkspaceID, EnvironmentID: p.EnvironmentID, Kind: "turn", Key: id}); err != nil {
		writeProblem(w, r, err)
		return
	}
	if s.deps.Supervisor == nil {
		writeProblem(w, r, ports.ErrUnsupported)
		return
	}
	if !s.turnInScope(r.Context(), p, id) {
		writeProblem(w, r, ports.ErrNotFound)
		return
	}
	if err := s.deps.Supervisor.Cancel(r.Context(), id); err != nil {
		writeProblem(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"status": "cancelling"})
}

// --- JSON helpers -----------------------------------------------------------

func decodeJSON(r *http.Request, v any) error {
	dec := json.NewDecoder(io.LimitReader(r.Body, 1<<20))
	return dec.Decode(v)
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

type fieldError struct {
	Field  string `json:"field"`
	Code   string `json:"code"`
	Detail string `json:"detail,omitempty"`
}

type problemDoc struct {
	Type       string       `json:"type"`
	Title      string       `json:"title"`
	Status     int          `json:"status"`
	Detail     string       `json:"detail,omitempty"`
	Code       string       `json:"code"`
	RequestID  string       `json:"request_id,omitempty"`
	RetryAfter *int         `json:"retry_after,omitempty"`
	Errors     []fieldError `json:"errors,omitempty"`
}

func writeProblem(w http.ResponseWriter, r *http.Request, err error) {
	status := http.StatusInternalServerError
	code := "internal_error"
	detail := ""
	var ptrs []string

	var pe *ports.Error
	if errors.As(err, &pe) {
		if pe.Code != "" {
			code = pe.Code
		}
		switch {
		case pe.HTTPStatus > 0:
			status = pe.HTTPStatus
		case codeStatus[code] > 0:
			status = codeStatus[code]
		default:
			status = http.StatusInternalServerError
			log.Printf("api: unmapped error code %q -> 500", code)
		}
		detail = pe.Message
		ptrs = pe.Pointers
	}

	// A storage backend that is down or refusing writes is a transient
	// availability failure, not a programming error: surface it as 503 so callers
	// retry instead of treating it as a permanent 500 (D5 write-failure drill).
	// Covers readonly/full/closed/locked/IO errors regardless of how they were
	// wrapped; the raw detail is suppressed to avoid leaking storage internals.
	if storageUnavailable(err) {
		status = http.StatusServiceUnavailable
		code = "service_unavailable"
		detail = "storage temporarily unavailable"
		ptrs = nil
	}

	title := http.StatusText(status)
	if title == "" {
		title = code
	}
	doc := problemDoc{
		Type:      "https://acp.prod/errors/" + code,
		Title:     title,
		Status:    status,
		Detail:    detail,
		Code:      code,
		RequestID: requestIDFrom(r),
	}
	for _, p := range ptrs {
		doc.Errors = append(doc.Errors, fieldError{Field: p, Code: "invalid"})
	}

	w.Header().Set("Content-Type", "application/problem+json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(doc)
}

func writeRateLimited(w http.ResponseWriter, r *http.Request, d ports.Decision) {
	secs := int(d.RetryAfter.Seconds())
	if secs < 1 {
		secs = 1
	}
	w.Header().Set("Retry-After", strconv.Itoa(secs))
	w.Header().Set("Content-Type", "application/problem+json")
	w.WriteHeader(http.StatusTooManyRequests)
	_ = json.NewEncoder(w).Encode(problemDoc{
		Type:       "https://acp.prod/errors/rate_limited",
		Title:      "Rate limited",
		Status:     http.StatusTooManyRequests,
		Detail:     "too many requests",
		Code:       "rate_limited",
		RequestID:  requestIDFrom(r),
		RetryAfter: &secs,
	})
}

// writeSenderQuotaExceeded renders the SND8 daily sender quota rejection as a
// structured 429. The message row stays failed/quota_exceeded for audit and
// idempotency; only the HTTP outcome of POST /v1/messages/{id}/process changes.
// Retry-After reflects the quota's UTC-day reset, mirroring the sender reserve.
func writeSenderQuotaExceeded(w http.ResponseWriter, r *http.Request, now time.Time) {
	secs := int((nextUTCMidnight(now).Sub(now) + time.Second - 1) / time.Second)
	if secs < 1 {
		secs = 1
	}
	w.Header().Set("Retry-After", strconv.Itoa(secs))
	w.Header().Set("Content-Type", "application/problem+json")
	w.WriteHeader(http.StatusTooManyRequests)
	_ = json.NewEncoder(w).Encode(problemDoc{
		Type:       "https://acp.prod/errors/quota_exceeded",
		Title:      "Quota exceeded",
		Status:     http.StatusTooManyRequests,
		Detail:     "sender daily quota exceeded",
		Code:       "quota_exceeded",
		RequestID:  requestIDFrom(r),
		RetryAfter: &secs,
	})
}

func nextUTCMidnight(now time.Time) time.Time {
	u := now.UTC()
	return time.Date(u.Year(), u.Month(), u.Day(), 0, 0, 0, 0, time.UTC).Add(24 * time.Hour)
}

// enforceQuota checks one workspace hard limit (FR-OPS3) before the handler
// performs its side effect. It writes the denial itself and reports true when
// the caller must stop. Nil quota disables enforcement; a checker error fails
// closed with 503 rather than admitting the request.
func (s *Server) enforceQuota(w http.ResponseWriter, r *http.Request, p ports.Principal, scope ports.QuotaScope) bool {
	if s.deps.Quota == nil {
		return false
	}
	d, err := s.deps.Quota.Check(r.Context(), envScope(p), scope)
	if err != nil {
		writeProblem(w, r, &ports.Error{Code: "service_unavailable", Message: "quota check unavailable", HTTPStatus: http.StatusServiceUnavailable})
		return true
	}
	if d.Allowed {
		return false
	}
	if s.deps.Observer != nil {
		s.deps.Observer.Metric(r.Context(), "acp_quota_exceeded_total", 1, map[string]string{"scope": string(scope)})
	}
	secs := int((d.RetryAfter + time.Second - 1) / time.Second)
	if secs < 1 {
		secs = 1
	}
	w.Header().Set("Retry-After", strconv.Itoa(secs))
	w.Header().Set("Content-Type", "application/problem+json")
	w.WriteHeader(http.StatusTooManyRequests)
	_ = json.NewEncoder(w).Encode(problemDoc{
		Type:       "https://acp.prod/errors/quota_exceeded",
		Title:      "Quota exceeded",
		Status:     http.StatusTooManyRequests,
		Detail:     "workspace " + string(scope) + " quota exceeded",
		Code:       "quota_exceeded",
		RequestID:  requestIDFrom(r),
		RetryAfter: &secs,
	})
	return true
}

func invalidRequest(msg string) *ports.Error {
	return &ports.Error{Code: "invalid_request", Message: msg, HTTPStatus: http.StatusBadRequest}
}

func validationFailed(msg, pointer string) *ports.Error {
	return &ports.Error{Code: "validation_failed", Message: msg, HTTPStatus: http.StatusUnprocessableEntity, Pointers: []string{pointer}}
}

func insufficientScope(scope string) *ports.Error {
	return &ports.Error{Code: "insufficient_scope", Message: "missing scope " + scope, HTTPStatus: http.StatusForbidden}
}

// eventEnvelope renders a ports.Event as the contract's snake_case envelope so
// SSE data and WS event frames share one wire shape.
func eventEnvelope(ev ports.Event) map[string]any {
	occ := ev.OccurredAt
	if occ.IsZero() {
		occ = time.Now().UTC()
	}
	return map[string]any{
		"id":             ev.ID,
		"seq":            ev.Seq,
		"workspace_id":   ev.WorkspaceID,
		"environment_id": ev.EnvironmentID,
		"session_id":     ev.SessionID,
		"turn_id":        ev.TurnID,
		"type":           ev.Type,
		"occurred_at":    occ.UTC().Format(time.RFC3339Nano),
		"data":           ev.Data,
		"trace_id":       ev.TraceID,
		"storage_ref":    ev.StorageRef,
	}
}

func hasAdmin(scopes []string) bool {
	for _, s := range scopes {
		if s == "*" || s == "admin:*" {
			return true
		}
	}
	return false
}

func codeOf(err error) string {
	var pe *ports.Error
	if errors.As(err, &pe) && pe.Code != "" {
		return pe.Code
	}
	return "internal_error"
}

// storageUnavailable reports whether err is a transient storage failure that
// should map to 503 rather than 500. Matched by message because the SQLite
// driver returns plain errors; the signatures are stable SQLite/SQL phrases.
func storageUnavailable(err error) bool {
	if err == nil {
		return false
	}
	s := strings.ToLower(err.Error())
	for _, sig := range []string{
		"readonly database",
		"database or disk is full",
		"database is closed",
		"disk i/o error",
		"database is locked",
		"unable to open database file",
	} {
		if strings.Contains(s, sig) {
			return true
		}
	}
	return false
}

func statusOf(err error) int {
	var pe *ports.Error
	if errors.As(err, &pe) && pe.HTTPStatus > 0 {
		return pe.HTTPStatus
	}
	return http.StatusInternalServerError
}
