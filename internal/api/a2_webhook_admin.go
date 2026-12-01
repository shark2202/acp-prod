package api

import (
	"net/http"

	"acpprod/internal/ports"
)

// Webhook endpoint update/delete and delivery listing complete the CRUD surface
// the routes in api.go expose. They stay in the access plane and call only the
// structural WebhookAdmin seam so api never imports the webhook implementation.

func (s *Server) handlePatchWebhook(w http.ResponseWriter, r *http.Request) {
	p, _ := principalFrom(r)
	id := r.PathValue("id")
	if err := s.authorize(r, "webhooks:write", ports.ResourceRef{WorkspaceID: p.WorkspaceID, EnvironmentID: p.EnvironmentID, Kind: "webhook_endpoint", Key: id}); err != nil {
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
	out, err := s.deps.WebhookStore.UpdateEndpoint(r.Context(), envScope(p), id, body)
	if err != nil {
		writeProblem(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, out)
}

func (s *Server) handleDeleteWebhook(w http.ResponseWriter, r *http.Request) {
	p, _ := principalFrom(r)
	id := r.PathValue("id")
	if err := s.authorize(r, "webhooks:write", ports.ResourceRef{WorkspaceID: p.WorkspaceID, EnvironmentID: p.EnvironmentID, Kind: "webhook_endpoint", Key: id}); err != nil {
		writeProblem(w, r, err)
		return
	}
	if s.deps.WebhookStore == nil {
		writeProblem(w, r, ports.ErrUnsupported)
		return
	}
	if err := s.deps.WebhookStore.DeleteEndpoint(r.Context(), envScope(p), id); err != nil {
		writeProblem(w, r, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (s *Server) handleListDeliveries(w http.ResponseWriter, r *http.Request) {
	p, _ := principalFrom(r)
	if err := s.authorize(r, "webhooks:read", ports.ResourceRef{WorkspaceID: p.WorkspaceID, EnvironmentID: p.EnvironmentID, Kind: "webhook_delivery"}); err != nil {
		writeProblem(w, r, err)
		return
	}
	if s.deps.WebhookStore == nil {
		writeProblem(w, r, ports.ErrUnsupported)
		return
	}
	items, err := s.deps.WebhookStore.ListDeliveries(r.Context(), envScope(p), queryLimit(r))
	if err != nil {
		writeProblem(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"deliveries": items})
}
