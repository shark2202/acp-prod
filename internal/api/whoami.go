package api

import "net/http"

// handleWhoami is the token introspection surface (identity plane). It returns
// only the authenticated principal; the token value is never echoed.
func (s *Server) handleWhoami(w http.ResponseWriter, r *http.Request) {
	p, _ := principalFrom(r)
	scopes := p.Scopes
	if scopes == nil {
		scopes = []string{}
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"workspace_id":   p.WorkspaceID,
		"environment_id": p.EnvironmentID,
		"scopes":         scopes,
		"kind":           p.Kind,
		"session_id":     p.SessionID,
	})
}
