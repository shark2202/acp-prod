package api

import (
	"net/http"

	"acpprod/internal/ports"
)

func (s *Server) eventSubAvailable(w http.ResponseWriter, r *http.Request) bool {
	if s.deps.EventSubs == nil {
		writeProblem(w, r, ports.ErrUnsupported)
		return false
	}
	return true
}

func (s *Server) handleCreateEventSubscription(w http.ResponseWriter, r *http.Request) {
	p, _ := principalFrom(r)
	if err := s.authorize(r, "admin:*", ports.ResourceRef{WorkspaceID: p.WorkspaceID, EnvironmentID: p.EnvironmentID, Kind: "event_subscription"}); err != nil {
		writeProblem(w, r, err)
		return
	}
	if !s.eventSubAvailable(w, r) {
		return
	}
	var body map[string]any
	if err := decodeJSON(r, &body); err != nil {
		writeProblem(w, r, invalidRequest("invalid JSON body"))
		return
	}
	out, err := s.deps.EventSubs.EventSubscriptionCreate(r.Context(), envScope(p), body)
	if err != nil {
		writeProblem(w, r, err)
		return
	}
	writeJSON(w, http.StatusCreated, out)
}

func (s *Server) handleListEventSubscriptions(w http.ResponseWriter, r *http.Request) {
	p, _ := principalFrom(r)
	if err := s.authorize(r, "events:read", ports.ResourceRef{WorkspaceID: p.WorkspaceID, EnvironmentID: p.EnvironmentID, Kind: "event_subscription"}); err != nil {
		writeProblem(w, r, err)
		return
	}
	if !s.eventSubAvailable(w, r) {
		return
	}
	items, err := s.deps.EventSubs.EventSubscriptionList(r.Context(), envScope(p))
	if err != nil {
		writeProblem(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"data": items})
}

func (s *Server) handleGetEventSubscription(w http.ResponseWriter, r *http.Request) {
	p, _ := principalFrom(r)
	id := r.PathValue("id")
	if err := s.authorize(r, "events:read", ports.ResourceRef{WorkspaceID: p.WorkspaceID, EnvironmentID: p.EnvironmentID, Kind: "event_subscription", Key: id}); err != nil {
		writeProblem(w, r, err)
		return
	}
	if !s.eventSubAvailable(w, r) {
		return
	}
	out, err := s.deps.EventSubs.EventSubscriptionGet(r.Context(), envScope(p), id)
	if err != nil {
		writeProblem(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, out)
}

func (s *Server) handlePatchEventSubscription(w http.ResponseWriter, r *http.Request) {
	p, _ := principalFrom(r)
	id := r.PathValue("id")
	if err := s.authorize(r, "admin:*", ports.ResourceRef{WorkspaceID: p.WorkspaceID, EnvironmentID: p.EnvironmentID, Kind: "event_subscription", Key: id}); err != nil {
		writeProblem(w, r, err)
		return
	}
	if !s.eventSubAvailable(w, r) {
		return
	}
	var body map[string]any
	if err := decodeJSON(r, &body); err != nil {
		writeProblem(w, r, invalidRequest("invalid JSON body"))
		return
	}
	out, err := s.deps.EventSubs.EventSubscriptionUpdate(r.Context(), envScope(p), id, body)
	if err != nil {
		writeProblem(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, out)
}

func (s *Server) handleDeleteEventSubscription(w http.ResponseWriter, r *http.Request) {
	p, _ := principalFrom(r)
	id := r.PathValue("id")
	if err := s.authorize(r, "admin:*", ports.ResourceRef{WorkspaceID: p.WorkspaceID, EnvironmentID: p.EnvironmentID, Kind: "event_subscription", Key: id}); err != nil {
		writeProblem(w, r, err)
		return
	}
	if !s.eventSubAvailable(w, r) {
		return
	}
	if err := s.deps.EventSubs.EventSubscriptionDelete(r.Context(), envScope(p), id); err != nil {
		writeProblem(w, r, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (s *Server) handleTestEventSubscription(w http.ResponseWriter, r *http.Request) {
	p, _ := principalFrom(r)
	id := r.PathValue("id")
	if err := s.authorize(r, "admin:*", ports.ResourceRef{WorkspaceID: p.WorkspaceID, EnvironmentID: p.EnvironmentID, Kind: "event_subscription", Key: id}); err != nil {
		writeProblem(w, r, err)
		return
	}
	if !s.eventSubAvailable(w, r) {
		return
	}
	out, err := s.deps.EventSubs.EventSubscriptionTest(r.Context(), envScope(p), id)
	if err != nil {
		writeProblem(w, r, err)
		return
	}
	writeJSON(w, http.StatusAccepted, out)
}

func (s *Server) handleReplayEventSubscription(w http.ResponseWriter, r *http.Request) {
	p, _ := principalFrom(r)
	id := r.PathValue("id")
	if err := s.authorize(r, "admin:*", ports.ResourceRef{WorkspaceID: p.WorkspaceID, EnvironmentID: p.EnvironmentID, Kind: "event_subscription", Key: id}); err != nil {
		writeProblem(w, r, err)
		return
	}
	if !s.eventSubAvailable(w, r) {
		return
	}
	var body map[string]any
	if err := decodeJSON(r, &body); err != nil {
		writeProblem(w, r, invalidRequest("invalid JSON body"))
		return
	}
	out, err := s.deps.EventSubs.EventSubscriptionReplay(r.Context(), envScope(p), id, body)
	if err != nil {
		writeProblem(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, out)
}

func (s *Server) handleEventSubscriptionDeliveries(w http.ResponseWriter, r *http.Request) {
	p, _ := principalFrom(r)
	id := r.PathValue("id")
	if err := s.authorize(r, "events:read", ports.ResourceRef{WorkspaceID: p.WorkspaceID, EnvironmentID: p.EnvironmentID, Kind: "event_subscription", Key: id}); err != nil {
		writeProblem(w, r, err)
		return
	}
	if !s.eventSubAvailable(w, r) {
		return
	}
	items, err := s.deps.EventSubs.EventSubscriptionDeliveries(r.Context(), envScope(p), id)
	if err != nil {
		writeProblem(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"data": items})
}
