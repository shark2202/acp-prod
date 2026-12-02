package api

import (
	"context"
	"net/http"

	"acpprod/internal/ports"
)

// AgentAdmin is the agent registry write surface (P3).
type AgentAdmin interface {
	AgentCreate(ctx context.Context, env ports.EnvScope, in map[string]any) (map[string]any, error)
	AgentUpdate(ctx context.Context, env ports.EnvScope, id string, in map[string]any) (map[string]any, error)
	AgentDelete(ctx context.Context, env ports.EnvScope, id string) error
	AgentCatalog(ctx context.Context) ([]map[string]any, error)
	AgentProbe(ctx context.Context, env ports.EnvScope, id string) (map[string]any, error)
}

func (s *Server) agentAdminAvailable(w http.ResponseWriter, r *http.Request) bool {
	if s.deps.Agents == nil {
		writeProblem(w, r, ports.ErrUnsupported)
		return false
	}
	return true
}

func (s *Server) handleCreateAgent(w http.ResponseWriter, r *http.Request) {
	p, _ := principalFrom(r)
	if err := s.authorize(r, "agents:write", ports.ResourceRef{WorkspaceID: p.WorkspaceID, EnvironmentID: p.EnvironmentID, Kind: "agent"}); err != nil {
		writeProblem(w, r, err)
		return
	}
	if !s.agentAdminAvailable(w, r) {
		return
	}
	var body map[string]any
	if err := decodeJSON(r, &body); err != nil {
		writeProblem(w, r, invalidRequest("invalid JSON body"))
		return
	}
	out, err := s.deps.Agents.AgentCreate(r.Context(), envScope(p), body)
	if err != nil {
		writeProblem(w, r, err)
		return
	}
	writeJSON(w, http.StatusCreated, out)
}

func (s *Server) handlePatchAgent(w http.ResponseWriter, r *http.Request) {
	p, _ := principalFrom(r)
	id := r.PathValue("id")
	if err := s.authorize(r, "agents:write", ports.ResourceRef{WorkspaceID: p.WorkspaceID, EnvironmentID: p.EnvironmentID, Kind: "agent", Key: id}); err != nil {
		writeProblem(w, r, err)
		return
	}
	if !s.agentAdminAvailable(w, r) {
		return
	}
	var body map[string]any
	if err := decodeJSON(r, &body); err != nil {
		writeProblem(w, r, invalidRequest("invalid JSON body"))
		return
	}
	out, err := s.deps.Agents.AgentUpdate(r.Context(), envScope(p), id, body)
	if err != nil {
		writeProblem(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, out)
}

func (s *Server) handleDeleteAgent(w http.ResponseWriter, r *http.Request) {
	p, _ := principalFrom(r)
	id := r.PathValue("id")
	if err := s.authorize(r, "agents:write", ports.ResourceRef{WorkspaceID: p.WorkspaceID, EnvironmentID: p.EnvironmentID, Kind: "agent", Key: id}); err != nil {
		writeProblem(w, r, err)
		return
	}
	if !s.agentAdminAvailable(w, r) {
		return
	}
	if err := s.deps.Agents.AgentDelete(r.Context(), envScope(p), id); err != nil {
		writeProblem(w, r, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (s *Server) handleAgentCatalog(w http.ResponseWriter, r *http.Request) {
	p, _ := principalFrom(r)
	if err := s.authorize(r, "sessions:read", ports.ResourceRef{WorkspaceID: p.WorkspaceID, EnvironmentID: p.EnvironmentID, Kind: "agent"}); err != nil {
		writeProblem(w, r, err)
		return
	}
	if !s.agentAdminAvailable(w, r) {
		return
	}
	items, err := s.deps.Agents.AgentCatalog(r.Context())
	if err != nil {
		writeProblem(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"data": items, "count": len(items)})
}

func (s *Server) handleAgentProbe(w http.ResponseWriter, r *http.Request) {
	p, _ := principalFrom(r)
	id := r.PathValue("id")
	if err := s.authorize(r, "agents:write", ports.ResourceRef{WorkspaceID: p.WorkspaceID, EnvironmentID: p.EnvironmentID, Kind: "agent", Key: id}); err != nil {
		writeProblem(w, r, err)
		return
	}
	if !s.agentAdminAvailable(w, r) {
		return
	}
	out, err := s.deps.Agents.AgentProbe(r.Context(), envScope(p), id)
	if err != nil {
		writeProblem(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, out)
}
