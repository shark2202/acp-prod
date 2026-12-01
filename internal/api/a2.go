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
	if err := s.deps.TriggerStore.DeleteTrigger(r.Context(), envScope(p), id); err != nil {
		writeProblem(w, r, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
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
