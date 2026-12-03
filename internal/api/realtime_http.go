package api

import (
	"net/http"
	"strings"

	"acpprod/internal/ports"
)

// handleSSE serves GET /v1/sessions/{id}/events and GET /v1/events (docs/04 §4).
func (s *Server) handleSSE(w http.ResponseWriter, r *http.Request) {
	if s.deps.EventLog == nil {
		writeProblem(w, r, ports.ErrUnsupported)
		return
	}
	p, _ := principalFrom(r)
	ref := ports.ResourceRef{WorkspaceID: p.WorkspaceID, EnvironmentID: p.EnvironmentID, Kind: "event"}
	if err := s.authorize(r, "events:read", ref); err != nil {
		writeProblem(w, r, err)
		return
	}
	spec, err := eventRequest(r, p)
	if err != nil {
		writeProblem(w, r, err)
		return
	}
	rt := NewRealtime(s.deps.EventLog, WithMaxBacklog(uint64(s.deps.MaxBacklog)))
	_ = rt.ServeSSERequest(w, r, spec)
}

// eventRequest derives the filter and type prefixes from the request. The
// workspace/environment scope always comes from the authenticated principal.
func eventRequest(r *http.Request, p ports.Principal) (Request, error) {
	sessionID := r.PathValue("id")
	if sessionID == "" {
		sessionID = r.URL.Query().Get("session_id")
	}
	// An mcp:self token is bound to one session: it may tail only its own
	// events, and naming another session is not found (docs/07 §3).
	if mcpSelfScoped(p) {
		if sessionID != "" && sessionID != p.SessionID {
			return Request{}, ports.ErrNotFound
		}
		sessionID = p.SessionID
	}
	debug := r.URL.Query().Get("debug") == "1"
	if debug && !hasAdmin(p.Scopes) {
		return Request{}, insufficientScope("admin:*")
	}
	return Request{
		Filter: ports.Filter{SessionID: sessionID, Debug: debug},
		Types:  splitTypes(r.URL.Query().Get("types")),
	}, nil
}

func splitTypes(raw string) []string {
	if raw == "" {
		return nil
	}
	var out []string
	for _, t := range strings.Split(raw, ",") {
		if t = strings.TrimSpace(t); t != "" {
			out = append(out, t)
		}
	}
	return out
}
