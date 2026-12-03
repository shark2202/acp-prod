package api

import (
	"net/http"
	"strings"

	"acpprod/internal/ports"
)

// handleListTurns serves GET /v1/sessions/{id}/turns.
func (s *Server) handleListTurns(w http.ResponseWriter, r *http.Request) {
	p, _ := principalFrom(r)
	sid := r.PathValue("id")
	if err := s.authorize(r, "sessions:read", ports.ResourceRef{
		WorkspaceID: p.WorkspaceID, EnvironmentID: p.EnvironmentID, Kind: "session", Key: sid,
	}); err != nil {
		writeProblem(w, r, err)
		return
	}
	if s.deps.Reads == nil {
		writeProblem(w, r, ports.ErrUnsupported)
		return
	}
	items, next, hasMore, err := s.deps.Reads.TurnList(r.Context(), envScope(p), sid,
		strings.TrimSpace(r.URL.Query().Get("after")), queryLimit(r))
	if err != nil {
		writeProblem(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"data": items, "next_cursor": next, "has_more": hasMore})
}

// handleGetTurn serves GET /v1/turns/{id}.
func (s *Server) handleGetTurn(w http.ResponseWriter, r *http.Request) {
	p, _ := principalFrom(r)
	id := r.PathValue("id")
	if err := s.authorize(r, "sessions:read", ports.ResourceRef{
		WorkspaceID: p.WorkspaceID, EnvironmentID: p.EnvironmentID, Kind: "turn", Key: id,
	}); err != nil {
		writeProblem(w, r, err)
		return
	}
	if s.deps.Reads == nil {
		writeProblem(w, r, ports.ErrUnsupported)
		return
	}
	out, err := s.deps.Reads.TurnGet(r.Context(), envScope(p), id)
	if err != nil {
		writeProblem(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, out)
}

// handleListTriggerRuns serves GET /v1/triggers/{id}/runs. The contract returns
// a bare array (not a data/has_more wrapper).
func (s *Server) handleListTriggerRuns(w http.ResponseWriter, r *http.Request) {
	p, _ := principalFrom(r)
	id := r.PathValue("id")
	if err := s.authorize(r, "triggers:read", ports.ResourceRef{
		WorkspaceID: p.WorkspaceID, EnvironmentID: p.EnvironmentID, Kind: "trigger", Key: id,
	}); err != nil {
		writeProblem(w, r, err)
		return
	}
	if s.deps.Reads == nil {
		writeProblem(w, r, ports.ErrUnsupported)
		return
	}
	// Run history is trigger-scoped; a session-bound token may only read runs
	// of a trigger it owns (foreign triggers stay not found).
	if err := s.selfTriggerOwnership(r.Context(), p, id); err != nil {
		writeProblem(w, r, err)
		return
	}
	items, err := s.deps.Reads.TriggerRunList(r.Context(), envScope(p), id, queryLimit(r))
	if err != nil {
		writeProblem(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, items)
}

// handleListAgents serves GET /v1/agents.
func (s *Server) handleListAgents(w http.ResponseWriter, r *http.Request) {
	p, _ := principalFrom(r)
	if err := s.authorize(r, "sessions:read", ports.ResourceRef{
		WorkspaceID: p.WorkspaceID, EnvironmentID: p.EnvironmentID, Kind: "agent",
	}); err != nil {
		writeProblem(w, r, err)
		return
	}
	if s.deps.Reads == nil {
		writeProblem(w, r, ports.ErrUnsupported)
		return
	}
	items, next, hasMore, err := s.deps.Reads.AgentList(r.Context(), envScope(p),
		strings.TrimSpace(r.URL.Query().Get("after")), queryLimit(r))
	if err != nil {
		writeProblem(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"data": items, "next_cursor": next, "has_more": hasMore})
}

// handleGetAgent serves GET /v1/agents/{id}.
func (s *Server) handleGetAgent(w http.ResponseWriter, r *http.Request) {
	p, _ := principalFrom(r)
	id := r.PathValue("id")
	if err := s.authorize(r, "sessions:read", ports.ResourceRef{
		WorkspaceID: p.WorkspaceID, EnvironmentID: p.EnvironmentID, Kind: "agent", Key: id,
	}); err != nil {
		writeProblem(w, r, err)
		return
	}
	if s.deps.Reads == nil {
		writeProblem(w, r, ports.ErrUnsupported)
		return
	}
	out, err := s.deps.Reads.AgentGet(r.Context(), envScope(p), id)
	if err != nil {
		writeProblem(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, out)
}
