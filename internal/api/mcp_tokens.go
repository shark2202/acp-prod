package api

import (
	"net/http"
	"strings"
	"time"

	"acpprod/internal/ports"
)

// The MCP token lifecycle is human/admin-only. A dynamic MCP token can never
// mint or revoke tokens: its preset scopes deliberately omit admin:* so the
// same mcp:admin preset cannot escalate itself (docs/09 §5.4).

const mcpTokenDefaultTTL = 24 * time.Hour

func (s *Server) handleCreateMCPToken(w http.ResponseWriter, r *http.Request) {
	p, ok := s.requireScope(w, r, "admin:*", "mcp_token")
	if !ok {
		return
	}
	if s.deps.MCPTokens == nil {
		writeProblem(w, r, ports.ErrUnsupported)
		return
	}
	var req struct {
		SessionID string `json:"session_id"`
		Scope     string `json:"scope"`
		ExpiresAt string `json:"expires_at"`
	}
	if err := decodeJSON(r, &req); err != nil {
		writeProblem(w, r, invalidRequest("invalid JSON body"))
		return
	}
	req.SessionID = strings.TrimSpace(req.SessionID)
	if req.SessionID == "" {
		writeProblem(w, r, validationFailed("session_id is required", "/session_id"))
		return
	}
	preset := strings.TrimSpace(req.Scope)
	if preset == "" {
		preset = "self"
	}
	if _, ok := ports.NormalizeMCPPreset(preset); !ok {
		writeProblem(w, r, validationFailed("scope must be self, operator, or admin", "/scope"))
		return
	}
	expiresAt := s.deps.Now().Add(mcpTokenDefaultTTL)
	if strings.TrimSpace(req.ExpiresAt) != "" {
		parsed, err := time.Parse(time.RFC3339, strings.TrimSpace(req.ExpiresAt))
		if err != nil || !parsed.After(s.deps.Now()) {
			writeProblem(w, r, validationFailed("expires_at must be an RFC3339 timestamp in the future", "/expires_at"))
			return
		}
		expiresAt = parsed
	}

	tok, plaintext, err := s.deps.MCPTokens.CreateMCPToken(r.Context(), envScope(p), req.SessionID, preset, expiresAt)
	if err != nil {
		writeProblem(w, r, err)
		return
	}
	view := mcpTokenView(tok)
	// The plaintext token is returned exactly once, on create.
	view["token"] = plaintext
	writeJSON(w, http.StatusCreated, view)
}

func (s *Server) handleListMCPTokens(w http.ResponseWriter, r *http.Request) {
	p, ok := s.requireScope(w, r, "admin:*", "mcp_token")
	if !ok {
		return
	}
	if s.deps.MCPTokens == nil {
		writeProblem(w, r, ports.ErrUnsupported)
		return
	}
	items, err := s.deps.MCPTokens.ListMCPTokens(r.Context(), envScope(p))
	if err != nil {
		writeProblem(w, r, err)
		return
	}
	data := make([]map[string]any, 0, len(items))
	for _, t := range items {
		// No token, hash, or other secret field is ever part of the list view.
		data = append(data, mcpTokenView(t))
	}
	writeJSON(w, http.StatusOK, map[string]any{"data": data})
}

func (s *Server) handleRevokeMCPToken(w http.ResponseWriter, r *http.Request) {
	p, ok := s.requireScope(w, r, "admin:*", "mcp_token")
	if !ok {
		return
	}
	if s.deps.MCPTokens == nil {
		writeProblem(w, r, ports.ErrUnsupported)
		return
	}
	id := strings.TrimSpace(r.PathValue("id"))
	if id == "" {
		writeProblem(w, r, ports.ErrNotFound)
		return
	}
	if err := s.deps.MCPTokens.RevokeMCPToken(r.Context(), envScope(p), id); err != nil {
		writeProblem(w, r, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func mcpTokenView(t ports.MCPToken) map[string]any {
	scopes := t.Scopes
	if scopes == nil {
		scopes = []string{}
	}
	view := map[string]any{
		"id":             t.ID,
		"workspace_id":   t.WorkspaceID,
		"environment_id": t.EnvironmentID,
		"session_id":     t.SessionID,
		"scope":          t.Scope,
		"scopes":         scopes,
		"prefix":         t.Prefix,
		"expires_at":     t.ExpiresAt.UTC().Format(time.RFC3339),
		"created_at":     t.CreatedAt.UTC().Format(time.RFC3339),
		"revoked_at":     nil,
	}
	if t.RevokedAt != nil {
		view["revoked_at"] = t.RevokedAt.UTC().Format(time.RFC3339)
	}
	return view
}

// mcpSelfScoped reports whether the caller is a dynamic mcp:self token. The
// coarse REST scope set lets self complete its own session; this helper is the
// extra gate that keeps it from changing supervision policy (docs/09 §5.4).
func mcpSelfScoped(p ports.Principal) bool {
	if p.Kind != "mcp_token" {
		return false
	}
	for _, s := range p.Scopes {
		if s == ports.MCPPresetSelf {
			return true
		}
	}
	return false
}
