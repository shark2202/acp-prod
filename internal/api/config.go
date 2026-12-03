package api

import (
	"context"
	"net/http"

	"acpprod/internal/ports"
)

// ConfigReader is the bounded configuration inventory/status surface. The
// runtime satisfies it; nil degrades closed with 501.
type ConfigReader interface {
	ConfigInventory(ctx context.Context) (map[string]any, error)
	ConfigStatus(ctx context.Context) (map[string]any, error)
	ConfigExport(ctx context.Context) (map[string]any, error)
}

func (s *Server) handleConfigInventory(w http.ResponseWriter, r *http.Request) {
	p, _ := principalFrom(r)
	if err := s.authorize(r, "config:read", ports.ResourceRef{WorkspaceID: p.WorkspaceID, EnvironmentID: p.EnvironmentID, Kind: "config"}); err != nil {
		writeProblem(w, r, err)
		return
	}
	if s.deps.Config == nil {
		writeProblem(w, r, ports.ErrUnsupported)
		return
	}
	out, err := s.deps.Config.ConfigInventory(r.Context())
	if err != nil {
		writeProblem(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, out)
}

func (s *Server) handleConfigStatus(w http.ResponseWriter, r *http.Request) {
	p, _ := principalFrom(r)
	if err := s.authorize(r, "config:read", ports.ResourceRef{WorkspaceID: p.WorkspaceID, EnvironmentID: p.EnvironmentID, Kind: "config"}); err != nil {
		writeProblem(w, r, err)
		return
	}
	if s.deps.Config == nil {
		writeProblem(w, r, ports.ErrUnsupported)
		return
	}
	out, err := s.deps.Config.ConfigStatus(r.Context())
	if err != nil {
		writeProblem(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, out)
}

func (s *Server) handleConfigExport(w http.ResponseWriter, r *http.Request) {
	p, _ := principalFrom(r)
	if err := s.authorize(r, "config:read", ports.ResourceRef{WorkspaceID: p.WorkspaceID, EnvironmentID: p.EnvironmentID, Kind: "config"}); err != nil {
		writeProblem(w, r, err)
		return
	}
	if s.deps.Config == nil {
		writeProblem(w, r, ports.ErrUnsupported)
		return
	}
	out, err := s.deps.Config.ConfigExport(r.Context())
	if err != nil {
		writeProblem(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, out)
}
