package api

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"io"
	"net/http"
	"strconv"
	"strings"
	"time"

	"acpprod/internal/ports"
)

// TriggerAdmin is the structural trigger surface the access plane needs. The
// scheduler implementation satisfies it; api never imports scheduler.
type TriggerAdmin interface {
	CreateTrigger(ctx context.Context, env ports.EnvScope, body map[string]any) (map[string]any, error)
	GetTrigger(ctx context.Context, env ports.EnvScope, id string) (map[string]any, error)
	ListTriggers(ctx context.Context, env ports.EnvScope, limit int) ([]map[string]any, error)
	UpdateTrigger(ctx context.Context, env ports.EnvScope, id string, body map[string]any) (map[string]any, error)
	DeleteTrigger(ctx context.Context, env ports.EnvScope, id string) error
	RunTrigger(ctx context.Context, env ports.EnvScope, id string, payload map[string]any) (string, error)
	// TriggerTargetSession resolves the canonical session a stored trigger
	// targets. It is the mcp:self ownership primitive: the access plane never
	// infers trigger ownership from the environment-level scope set.
	TriggerTargetSession(ctx context.Context, env ports.EnvScope, id string) (string, error)
	// TriggerTargetSessionValue canonicalizes a submitted target object (the
	// same representation the run loop uses). The scheduler owns parsing so the
	// access plane never imports a JSON decoder into ports.
	TriggerTargetSessionValue(ctx context.Context, env ports.EnvScope, target any) (string, error)
}

// WebhookAdmin is the structural webhook endpoint/delivery surface.
type WebhookAdmin interface {
	CreateEndpoint(ctx context.Context, env ports.EnvScope, body map[string]any) (map[string]any, error)
	GetEndpoint(ctx context.Context, env ports.EnvScope, id string) (map[string]any, error)
	ListEndpoints(ctx context.Context, env ports.EnvScope, limit int) ([]map[string]any, error)
	UpdateEndpoint(ctx context.Context, env ports.EnvScope, id string, body map[string]any) (map[string]any, error)
	DeleteEndpoint(ctx context.Context, env ports.EnvScope, id string) error
	ListDeliveries(ctx context.Context, env ports.EnvScope, limit int) ([]map[string]any, error)
	ReplayDelivery(ctx context.Context, env ports.EnvScope, deliveryID, by string) (map[string]any, error)
}

func envScope(p ports.Principal) ports.EnvScope {
	return ports.EnvScope{WorkspaceID: p.WorkspaceID, EnvironmentID: p.EnvironmentID}
}

// canonicalTriggerTargetSession resolves a submitted target through the
// scheduler's canonical parser. A malformed target or unavailable store
// resolves to no owner, which makes a self token fail closed.
func (s *Server) canonicalTriggerTargetSession(ctx context.Context, env ports.EnvScope, target any) string {
	if s.deps.TriggerStore == nil {
		return ""
	}
	sid, err := s.deps.TriggerStore.TriggerTargetSessionValue(ctx, env, target)
	if err != nil {
		return ""
	}
	return sid
}

// selfOwnsTriggerTarget reports whether an mcp:self principal may attach a
// trigger to target. Only the token's own session is ownable: a missing,
// malformed or ephemeral target resolves to no session and is rejected, so a
// self token can never aim a trigger at another session.
func (s *Server) selfOwnsTriggerTarget(ctx context.Context, p ports.Principal, target any) bool {
	if !mcpSelfScoped(p) || p.SessionID == "" {
		return false
	}
	return s.canonicalTriggerTargetSession(ctx, envScope(p), target) == p.SessionID
}

// triggerNotFoundErr is the single not-found shape for a trigger outside the
// caller's book. A session-bound (mcp:self) caller gets it for a trigger it
// does not own so the resource's existence never leaks (404, not 403).
func triggerNotFoundErr(id string) error {
	return &ports.Error{Code: "trigger_not_found", Message: "trigger " + id + " not found", HTTPStatus: http.StatusNotFound}
}

// selfTriggerOwnership gates an action on an existing trigger. A non-self
// principal is unchanged. An mcp:self token may only act on a trigger whose
// canonical target is its own session; every other trigger is not found.
func (s *Server) selfTriggerOwnership(ctx context.Context, p ports.Principal, id string) error {
	if !mcpSelfScoped(p) {
		return nil
	}
	if p.SessionID == "" || s.deps.TriggerStore == nil {
		return triggerNotFoundErr(id)
	}
	owner, err := s.deps.TriggerStore.TriggerTargetSession(ctx, envScope(p), id)
	if err != nil {
		return err
	}
	if owner != p.SessionID {
		return triggerNotFoundErr(id)
	}
	return nil
}

// webhookSurfaceKind reports whether ref.Kind names an environment-global
// webhook resource. Webhook endpoints/deliveries have no session ownership
// column, so an mcp:self token is denied the whole surface (see authorizeP)
// rather than served a partial view.
func webhookSurfaceKind(kind string) bool {
	return kind == "webhook_endpoint" || kind == "webhook_delivery"
}

// Self-created triggers are budgeted by the server (FR-MCP7). These are
// deliberately conservative defaults; an operator may lower them but an
// mcp:self token cannot create an unbounded trigger.
const (
	selfTriggerMaxRuns       = 1000
	selfTriggerTTL           = 30 * 24 * time.Hour
	selfTriggerRunsPerMinute = 30
)

// applySelfTriggerBudget fills missing limits on create/update for a session
// bound token. Existing explicit limits are preserved (and validated by the
// scheduler); malformed limits are left for the scheduler to reject with a
// JSON Pointer.
func applySelfTriggerBudget(p ports.Principal, body map[string]any, now time.Time) {
	if !mcpSelfScoped(p) {
		return
	}
	limits, ok := body["limits"].(map[string]any)
	if !ok {
		limits = map[string]any{}
		body["limits"] = limits
	}
	if _, exists := limits["max_runs"]; !exists {
		limits["max_runs"] = selfTriggerMaxRuns
	}
	if _, exists := limits["expires_at"]; !exists {
		limits["expires_at"] = now.Add(selfTriggerTTL).UTC().Format(time.RFC3339)
	}
}

func (s *Server) handleCreateTrigger(w http.ResponseWriter, r *http.Request) {
	p, _ := principalFrom(r)
	if err := s.authorize(r, "triggers:write", ports.ResourceRef{WorkspaceID: p.WorkspaceID, EnvironmentID: p.EnvironmentID, Kind: "trigger"}); err != nil {
		writeProblem(w, r, err)
		return
	}
	if s.deps.TriggerStore == nil {
		writeProblem(w, r, ports.ErrUnsupported)
		return
	}
	var body map[string]any
	if err := decodeJSON(r, &body); err != nil {
		writeProblem(w, r, invalidRequest("invalid JSON body"))
		return
	}
	applySelfTriggerBudget(p, body, time.Now().UTC())
	// A session-bound (mcp:self) token may only create triggers aimed at its own
	// session. The target is judged with the canonical scheduler representation,
	// so a missing or ephemeral target (no session) is rejected too (docs/09 §5.4).
	if mcpSelfScoped(p) && !s.selfOwnsTriggerTarget(r.Context(), p, body["target"]) {
		writeProblem(w, r, &ports.Error{
			Code:       "insufficient_scope",
			Message:    "mcp:self triggers must target the token's own session",
			HTTPStatus: http.StatusForbidden,
		})
		return
	}
	out, err := s.deps.TriggerStore.CreateTrigger(r.Context(), envScope(p), body)
	if err != nil {
		writeProblem(w, r, err)
		return
	}
	writeJSON(w, http.StatusCreated, out)
}

func (s *Server) handleListTriggers(w http.ResponseWriter, r *http.Request) {
	p, _ := principalFrom(r)
	if err := s.authorize(r, "triggers:read", ports.ResourceRef{WorkspaceID: p.WorkspaceID, EnvironmentID: p.EnvironmentID, Kind: "trigger"}); err != nil {
		writeProblem(w, r, err)
		return
	}
	if s.deps.TriggerStore == nil {
		writeProblem(w, r, ports.ErrUnsupported)
		return
	}
	items, err := s.deps.TriggerStore.ListTriggers(r.Context(), envScope(p), queryLimit(r))
	if err != nil {
		writeProblem(w, r, err)
		return
	}
	// mcp:self sees only triggers its session owns, so other sessions' target
	// ids never leak through the environment-wide list.
	if mcpSelfScoped(p) {
		owned := make([]map[string]any, 0, len(items))
		for _, it := range items {
			if s.canonicalTriggerTargetSession(r.Context(), envScope(p), it["target"]) == p.SessionID {
				owned = append(owned, it)
			}
		}
		items = owned
	}
	writeJSON(w, http.StatusOK, map[string]any{"triggers": items})
}

func (s *Server) handleGetTrigger(w http.ResponseWriter, r *http.Request) {
	p, _ := principalFrom(r)
	if err := s.authorize(r, "triggers:read", ports.ResourceRef{WorkspaceID: p.WorkspaceID, EnvironmentID: p.EnvironmentID, Kind: "trigger", Key: r.PathValue("id")}); err != nil {
		writeProblem(w, r, err)
		return
	}
	if s.deps.TriggerStore == nil {
		writeProblem(w, r, ports.ErrUnsupported)
		return
	}
	if err := s.selfTriggerOwnership(r.Context(), p, r.PathValue("id")); err != nil {
		writeProblem(w, r, err)
		return
	}
	out, err := s.deps.TriggerStore.GetTrigger(r.Context(), envScope(p), r.PathValue("id"))
	if err != nil {
		writeProblem(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, out)
}

func (s *Server) handlePatchTrigger(w http.ResponseWriter, r *http.Request) {
	p, _ := principalFrom(r)
	id := r.PathValue("id")
	if err := s.authorize(r, "triggers:write", ports.ResourceRef{WorkspaceID: p.WorkspaceID, EnvironmentID: p.EnvironmentID, Kind: "trigger", Key: id}); err != nil {
		writeProblem(w, r, err)
		return
	}
	if s.deps.TriggerStore == nil {
		writeProblem(w, r, ports.ErrUnsupported)
		return
	}
	var body map[string]any
	if err := decodeJSON(r, &body); err != nil {
		writeProblem(w, r, invalidRequest("invalid JSON body"))
		return
	}
	if err := s.selfTriggerOwnership(r.Context(), p, id); err != nil {
		writeProblem(w, r, err)
		return
	}
	// A self token may keep its trigger pointed at its own session but never
	// retarget it at another session (that would redirect future runs).
	if raw, ok := body["target"]; ok && mcpSelfScoped(p) && !s.selfOwnsTriggerTarget(r.Context(), p, raw) {
		writeProblem(w, r, &ports.Error{
			Code:       "insufficient_scope",
			Message:    "mcp:self triggers must target the token's own session",
			HTTPStatus: http.StatusForbidden,
		})
		return
	}
	if rawLimits, ok := body["limits"]; ok {
		if _, isMap := rawLimits.(map[string]any); isMap {
			applySelfTriggerBudget(p, body, time.Now().UTC())
		}
	}
	out, err := s.deps.TriggerStore.UpdateTrigger(r.Context(), envScope(p), id, body)
	if err != nil {
		writeProblem(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, out)
}

func (s *Server) handleDeleteTrigger(w http.ResponseWriter, r *http.Request) {
	p, _ := principalFrom(r)
	id := r.PathValue("id")
	if err := s.authorize(r, "triggers:write", ports.ResourceRef{WorkspaceID: p.WorkspaceID, EnvironmentID: p.EnvironmentID, Kind: "trigger", Key: id}); err != nil {
		writeProblem(w, r, err)
		return
	}
	if s.deps.TriggerStore == nil {
		writeProblem(w, r, ports.ErrUnsupported)
		return
	}
	if err := s.selfTriggerOwnership(r.Context(), p, id); err != nil {
		writeProblem(w, r, err)
		return
	}
	if err := s.deps.TriggerStore.DeleteTrigger(r.Context(), envScope(p), id); err != nil {
		writeProblem(w, r, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// selfTriggerRunAllowed enforces the per-session mcp:self trigger-run budget.
// It is independent of the optional global HTTP limiter so the MCP self
// self-trigger loop cannot bypass it when that limiter is disabled.
func (s *Server) selfTriggerRunAllowed(p ports.Principal) bool {
	if !mcpSelfScoped(p) || p.SessionID == "" {
		return true
	}
	now := s.deps.Now()
	cutoff := now.Add(-time.Minute)
	s.selfTriggerMu.Lock()
	defer s.selfTriggerMu.Unlock()
	hits := s.selfTriggerHits[p.SessionID]
	keep := hits[:0]
	for _, at := range hits {
		if at.After(cutoff) {
			keep = append(keep, at)
		}
	}
	if len(keep) >= selfTriggerRunsPerMinute {
		s.selfTriggerHits[p.SessionID] = keep
		return false
	}
	s.selfTriggerHits[p.SessionID] = append(keep, now)
	return true
}

func (s *Server) handleRunTrigger(w http.ResponseWriter, r *http.Request) {
	p, _ := principalFrom(r)
	id := r.PathValue("id")
	if err := s.authorize(r, "triggers:write", ports.ResourceRef{WorkspaceID: p.WorkspaceID, EnvironmentID: p.EnvironmentID, Kind: "trigger", Key: id}); err != nil {
		writeProblem(w, r, err)
		return
	}
	if s.deps.TriggerStore == nil {
		writeProblem(w, r, ports.ErrUnsupported)
		return
	}
	if err := s.selfTriggerOwnership(r.Context(), p, id); err != nil {
		writeProblem(w, r, err)
		return
	}
	if !s.selfTriggerRunAllowed(p) {
		w.Header().Set("Retry-After", "1")
		writeProblem(w, r, &ports.Error{Code: "rate_limited", Message: "self trigger run budget exceeded", HTTPStatus: http.StatusTooManyRequests})
		return
	}
	var req struct {
		Payload map[string]any `json:"payload"`
	}
	if r.ContentLength != 0 {
		if err := decodeJSON(r, &req); err != nil {
			writeProblem(w, r, invalidRequest("invalid JSON body"))
			return
		}
	}
	runID, err := s.deps.TriggerStore.RunTrigger(r.Context(), envScope(p), id, req.Payload)
	if err != nil {
		writeProblem(w, r, err)
		return
	}
	writeJSON(w, http.StatusAccepted, map[string]any{"run_id": runID})
}

func (s *Server) handleCreateWebhook(w http.ResponseWriter, r *http.Request) {
	p, _ := principalFrom(r)
	if err := s.authorize(r, "webhooks:write", ports.ResourceRef{WorkspaceID: p.WorkspaceID, EnvironmentID: p.EnvironmentID, Kind: "webhook_endpoint"}); err != nil {
		writeProblem(w, r, err)
		return
	}
	if s.deps.WebhookStore == nil {
		writeProblem(w, r, ports.ErrUnsupported)
		return
	}
	var body map[string]any
	if err := decodeJSON(r, &body); err != nil {
		writeProblem(w, r, invalidRequest("invalid JSON body"))
		return
	}
	// Generate a one-time secret when the caller did not supply one; it is only
	// echoed in this create response (webhook-endpoint detail never returns it).
	generated := false
	if _, ok := body["secret"]; !ok {
		if _, ok := body["secret_ref"]; !ok {
			body["secret"] = randomToken(32)
			generated = true
		}
	}
	out, err := s.deps.WebhookStore.CreateEndpoint(r.Context(), envScope(p), body)
	if err != nil {
		writeProblem(w, r, err)
		return
	}
	if generated {
		out["secret"] = body["secret"]
	}
	writeJSON(w, http.StatusCreated, out)
}

func (s *Server) handleListWebhooks(w http.ResponseWriter, r *http.Request) {
	p, _ := principalFrom(r)
	if err := s.authorize(r, "webhooks:read", ports.ResourceRef{WorkspaceID: p.WorkspaceID, EnvironmentID: p.EnvironmentID, Kind: "webhook_endpoint"}); err != nil {
		writeProblem(w, r, err)
		return
	}
	if s.deps.WebhookStore == nil {
		writeProblem(w, r, ports.ErrUnsupported)
		return
	}
	items, err := s.deps.WebhookStore.ListEndpoints(r.Context(), envScope(p), queryLimit(r))
	if err != nil {
		writeProblem(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"webhooks": items})
}

func (s *Server) handleGetWebhook(w http.ResponseWriter, r *http.Request) {
	p, _ := principalFrom(r)
	if err := s.authorize(r, "webhooks:read", ports.ResourceRef{WorkspaceID: p.WorkspaceID, EnvironmentID: p.EnvironmentID, Kind: "webhook_endpoint", Key: r.PathValue("id")}); err != nil {
		writeProblem(w, r, err)
		return
	}
	if s.deps.WebhookStore == nil {
		writeProblem(w, r, ports.ErrUnsupported)
		return
	}
	out, err := s.deps.WebhookStore.GetEndpoint(r.Context(), envScope(p), r.PathValue("id"))
	if err != nil {
		writeProblem(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, out)
}

func (s *Server) handleReplayDelivery(w http.ResponseWriter, r *http.Request) {
	p, _ := principalFrom(r)
	id := r.PathValue("id")
	if err := s.authorize(r, "webhooks:write", ports.ResourceRef{WorkspaceID: p.WorkspaceID, EnvironmentID: p.EnvironmentID, Kind: "webhook_delivery", Key: id}); err != nil {
		writeProblem(w, r, err)
		return
	}
	if s.deps.WebhookStore == nil {
		writeProblem(w, r, ports.ErrUnsupported)
		return
	}
	out, err := s.deps.WebhookStore.ReplayDelivery(r.Context(), envScope(p), id, p.Kind)
	if err != nil {
		writeProblem(w, r, err)
		return
	}
	writeJSON(w, http.StatusAccepted, out)
}

// hookHardCap bounds the raw read before the endpoint-specific cap applies, so
// an oversized body is rejected without unbounded allocation.
const hookHardCap = 8 << 20

func (s *Server) handleHook(w http.ResponseWriter, r *http.Request) {
	if s.deps.WebhookIngress == nil {
		writeProblem(w, r, &ports.Error{Code: "service_unavailable", Message: "webhook ingress not wired", HTTPStatus: http.StatusServiceUnavailable})
		return
	}
	key := r.PathValue("key")
	body, err := io.ReadAll(io.LimitReader(r.Body, hookHardCap+1))
	if err != nil {
		writeProblem(w, r, invalidRequest("read body failed"))
		return
	}
	if len(body) > hookHardCap {
		writeProblem(w, r, &ports.Error{Code: "payload_too_large", Message: "body exceeds limit", HTTPStatus: http.StatusRequestEntityTooLarge})
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 10*time.Second)
	defer cancel()
	res, err := s.deps.WebhookIngress.Ingest(ctx, key, ports.IngressRequest{
		Method:  r.Method,
		Path:    r.URL.Path,
		Headers: map[string][]string(r.Header),
		Body:    body,
	})
	if err != nil {
		writeProblem(w, r, err)
		return
	}
	status := res.HTTPStatus
	if status == 0 {
		status = http.StatusAccepted
	}
	writeJSON(w, status, map[string]any{"delivery_id": res.DeliveryID, "status": res.Status})
}

func queryLimit(r *http.Request) int {
	n, err := strconv.Atoi(strings.TrimSpace(r.URL.Query().Get("limit")))
	if err != nil || n <= 0 {
		return 100
	}
	if n > 1000 {
		return 1000
	}
	return n
}

func randomToken(nbytes int) string {
	b := make([]byte, nbytes)
	if _, err := rand.Read(b); err != nil {
		return ""
	}
	return hex.EncodeToString(b)
}
