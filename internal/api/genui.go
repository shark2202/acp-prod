package api

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strings"

	"acpprod/internal/ports"
)

// GenUIAdmin is the shared GenUI semantic contract surface. Structural so api
// never imports the implementation package.
type GenUIAdmin interface {
	Contract() map[string]any
	Templates() map[string]any
	GetWorkbench(ctx context.Context, env ports.EnvScope, workbench string) (map[string]any, error)
	Publish(ctx context.Context, env ports.EnvScope, operator, workbench string, body map[string]any) (map[string]any, error)
	Rollback(ctx context.Context, env ports.EnvScope, operator, workbench string, body map[string]any) (map[string]any, error)
	ExportTemplate(ctx context.Context, env ports.EnvScope, workbench string) (map[string]any, error)
	ImportTemplate(ctx context.Context, p ports.Principal, workbench string, body map[string]any) (map[string]any, error)
	Query(ctx context.Context, env ports.EnvScope, body map[string]any) (map[string]any, error)
	QueryFor(ctx context.Context, p ports.Principal, body map[string]any) (map[string]any, error)
	ConfirmIntent(ctx context.Context, p ports.Principal, body map[string]any) (map[string]any, error)
	SubmitIntent(ctx context.Context, p ports.Principal, body map[string]any) (map[string]any, error)
	PutResult(ctx context.Context, p ports.Principal, callID string, body map[string]any) (map[string]any, error)
	GetResult(ctx context.Context, env ports.EnvScope, callID string) (map[string]any, error)
	IssueAppTicket(ctx context.Context, p ports.Principal, callID string, body map[string]any) (map[string]any, error)
	ServeAppView(ctx context.Context, ticket string) (map[string]any, error)
	PeekAppView(ctx context.Context, ticket string) (map[string]any, error)
	IssueHandoff(ctx context.Context, p ports.Principal, body map[string]any) (map[string]any, error)
	RedeemHandoff(ctx context.Context, p ports.Principal, ticketID string, body map[string]any) (map[string]any, error)
	RevokeHandoff(ctx context.Context, p ports.Principal, ticketID string) (map[string]any, error)
	SwitchEpoch(ctx context.Context, p ports.Principal, sessionID string) (map[string]any, error)
}

func (s *Server) genuiReady(w http.ResponseWriter, r *http.Request) bool {
	if s.deps.GenUI == nil {
		writeProblem(w, r, ports.ErrUnsupported)
		return false
	}
	return true
}

func (s *Server) genuiAuth(w http.ResponseWriter, r *http.Request, scope, kind, key string) (ports.Principal, bool) {
	p, _ := principalFrom(r)
	if err := s.authorizeP(r.Context(), p, scope, ports.ResourceRef{WorkspaceID: p.WorkspaceID, EnvironmentID: p.EnvironmentID, Kind: kind, Key: key}); err != nil {
		writeProblem(w, r, err)
		return p, false
	}
	return p, true
}

func (s *Server) handleGenUIRegistry(w http.ResponseWriter, r *http.Request) {
	if !s.genuiReady(w, r) {
		return
	}
	if _, ok := s.genuiAuth(w, r, "genui:read", "genui_registry", ""); !ok {
		return
	}
	writeJSON(w, http.StatusOK, s.deps.GenUI.Contract())
}

func (s *Server) handleGenUITemplates(w http.ResponseWriter, r *http.Request) {
	if !s.genuiReady(w, r) {
		return
	}
	if _, ok := s.genuiAuth(w, r, "genui:read", "genui_template", ""); !ok {
		return
	}
	writeJSON(w, http.StatusOK, s.deps.GenUI.Templates())
}

func (s *Server) handleGenUIWorkbenchGet(w http.ResponseWriter, r *http.Request) {
	if !s.genuiReady(w, r) {
		return
	}
	p, ok := s.genuiAuth(w, r, "genui:read", "genui_workbench", r.URL.Query().Get("workbench"))
	if !ok {
		return
	}
	workbench := r.URL.Query().Get("workbench")
	if workbench == "" {
		workbench = "default"
	}
	out, err := s.deps.GenUI.GetWorkbench(r.Context(), envScope(p), workbench)
	if err != nil {
		writeProblem(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, out)
}

func (s *Server) handleGenUIWorkbenchPublish(w http.ResponseWriter, r *http.Request) {
	if !s.genuiReady(w, r) {
		return
	}
	workbench := r.PathValue("workbench")
	p, ok := s.genuiAuth(w, r, "genui:write", "genui_workbench", workbench)
	if !ok {
		return
	}
	var body map[string]any
	if err := decodeJSON(r, &body); err != nil {
		writeProblem(w, r, invalidRequest("invalid JSON body"))
		return
	}
	out, err := s.deps.GenUI.Publish(r.Context(), envScope(p), p.Kind, workbench, body)
	if err != nil {
		var conflict interface{ ConflictBody() map[string]any }
		if errors.As(err, &conflict) {
			w.Header().Set("Content-Type", "application/problem+json")
			w.WriteHeader(http.StatusConflict)
			_ = json.NewEncoder(w).Encode(conflict.ConflictBody())
			return
		}
		writeProblem(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, out)
}

func (s *Server) handleGenUIWorkbenchRollback(w http.ResponseWriter, r *http.Request) {
	if !s.genuiReady(w, r) {
		return
	}
	workbench := r.PathValue("workbench")
	p, ok := s.genuiAuth(w, r, "genui:write", "genui_workbench", workbench)
	if !ok {
		return
	}
	var body map[string]any
	if err := decodeJSON(r, &body); err != nil {
		writeProblem(w, r, invalidRequest("invalid JSON body"))
		return
	}
	out, err := s.deps.GenUI.Rollback(r.Context(), envScope(p), p.Kind, workbench, body)
	if err != nil {
		writeProblem(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, out)
}

func (s *Server) handleGenUIQuery(w http.ResponseWriter, r *http.Request) {
	if !s.genuiReady(w, r) {
		return
	}
	p, ok := s.genuiAuth(w, r, "genui:read", "genui_query", "")
	if !ok {
		return
	}
	var body map[string]any
	if err := decodeJSON(r, &body); err != nil {
		writeProblem(w, r, invalidRequest("invalid JSON body"))
		return
	}
	out, err := s.deps.GenUI.QueryFor(r.Context(), p, body)
	if err != nil {
		writeProblem(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, out)
}

func (s *Server) handleGenUIIntentConfirm(w http.ResponseWriter, r *http.Request) {
	if !s.genuiReady(w, r) {
		return
	}
	p, ok := s.genuiAuth(w, r, "genui:write", "genui_intent", "")
	if !ok {
		return
	}
	var body map[string]any
	if err := decodeJSON(r, &body); err != nil {
		writeProblem(w, r, invalidRequest("invalid JSON body"))
		return
	}
	out, err := s.deps.GenUI.ConfirmIntent(r.Context(), p, body)
	if err != nil {
		writeProblem(w, r, err)
		return
	}
	writeJSON(w, http.StatusCreated, out)
}

func (s *Server) handleGenUIIntentSubmit(w http.ResponseWriter, r *http.Request) {
	if !s.genuiReady(w, r) {
		return
	}
	p, ok := s.genuiAuth(w, r, "genui:write", "genui_intent", "")
	if !ok {
		return
	}
	var body map[string]any
	if err := decodeJSON(r, &body); err != nil {
		writeProblem(w, r, invalidRequest("invalid JSON body"))
		return
	}
	out, err := s.deps.GenUI.SubmitIntent(r.Context(), p, body)
	if err != nil {
		writeProblem(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, out)
}

func (s *Server) handleGenUIHandoffIssue(w http.ResponseWriter, r *http.Request) {
	if !s.genuiReady(w, r) {
		return
	}
	p, ok := s.genuiAuth(w, r, "genui:write", "genui_handoff", "")
	if !ok {
		return
	}
	var body map[string]any
	if err := decodeJSON(r, &body); err != nil {
		writeProblem(w, r, invalidRequest("invalid JSON body"))
		return
	}
	out, err := s.deps.GenUI.IssueHandoff(r.Context(), p, body)
	if err != nil {
		writeProblem(w, r, err)
		return
	}
	writeJSON(w, http.StatusCreated, out)
}

func (s *Server) handleGenUIHandoffRedeem(w http.ResponseWriter, r *http.Request) {
	if !s.genuiReady(w, r) {
		return
	}
	id := r.PathValue("id")
	p, ok := s.genuiAuth(w, r, "genui:write", "genui_handoff", id)
	if !ok {
		return
	}
	body := map[string]any{}
	if r.ContentLength != 0 {
		_ = decodeJSON(r, &body)
	}
	out, err := s.deps.GenUI.RedeemHandoff(r.Context(), p, id, body)
	if err != nil {
		writeProblem(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, out)
}

func (s *Server) handleGenUIHandoffRevoke(w http.ResponseWriter, r *http.Request) {
	if !s.genuiReady(w, r) {
		return
	}
	id := r.PathValue("id")
	p, ok := s.genuiAuth(w, r, "genui:write", "genui_handoff", id)
	if !ok {
		return
	}
	out, err := s.deps.GenUI.RevokeHandoff(r.Context(), p, id)
	if err != nil {
		writeProblem(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, out)
}

func (s *Server) handleGenUIEpochSwitch(w http.ResponseWriter, r *http.Request) {
	if !s.genuiReady(w, r) {
		return
	}
	p, ok := s.genuiAuth(w, r, "genui:write", "genui_epoch", "")
	if !ok {
		return
	}
	var body map[string]any
	if err := decodeJSON(r, &body); err != nil {
		writeProblem(w, r, invalidRequest("invalid JSON body"))
		return
	}
	sid, _ := body["session_id"].(string)
	out, err := s.deps.GenUI.SwitchEpoch(r.Context(), p, strings.TrimSpace(sid))
	if err != nil {
		writeProblem(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, out)
}

func (s *Server) handleGenUIResultPut(w http.ResponseWriter, r *http.Request) {
	if !s.genuiReady(w, r) {
		return
	}
	callID := r.PathValue("call_id")
	p, ok := s.genuiAuth(w, r, "genui:write", "genui_result", callID)
	if !ok {
		return
	}
	var body map[string]any
	if err := decodeJSON(r, &body); err != nil {
		writeProblem(w, r, invalidRequest("invalid JSON body"))
		return
	}
	out, err := s.deps.GenUI.PutResult(r.Context(), p, callID, body)
	if err != nil {
		writeProblem(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, out)
}

// requireResultDataScope: a result envelope carries business/tool output
// (structured/safe_text/app_ref), so reading it requires the data-read scope
// sessions:read in addition to the GenUI contract scope genui:read.
func (s *Server) requireResultDataScope(w http.ResponseWriter, r *http.Request, p ports.Principal, callID string) bool {
	if err := s.authorizeP(r.Context(), p, "sessions:read", ports.ResourceRef{
		WorkspaceID: p.WorkspaceID, EnvironmentID: p.EnvironmentID, Kind: "result", Key: callID,
	}); err != nil {
		writeProblem(w, r, err)
		return false
	}
	return true
}

func (s *Server) handleGenUIResultGet(w http.ResponseWriter, r *http.Request) {
	if !s.genuiReady(w, r) {
		return
	}
	p, ok := s.genuiAuth(w, r, "genui:read", "genui_result", r.PathValue("call_id"))
	if !ok {
		return
	}
	if !s.requireResultDataScope(w, r, p, r.PathValue("call_id")) {
		return
	}
	out, err := s.deps.GenUI.GetResult(r.Context(), envScope(p), r.PathValue("call_id"))
	if err != nil {
		writeProblem(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, out)
}

func (s *Server) handleGenUIWorkbenchExport(w http.ResponseWriter, r *http.Request) {
	if !s.genuiReady(w, r) {
		return
	}
	workbench := r.PathValue("workbench")
	p, ok := s.genuiAuth(w, r, "genui:read", "genui_workbench", workbench)
	if !ok {
		return
	}
	out, err := s.deps.GenUI.ExportTemplate(r.Context(), envScope(p), workbench)
	if err != nil {
		writeProblem(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, out)
}

func (s *Server) handleGenUIWorkbenchImport(w http.ResponseWriter, r *http.Request) {
	if !s.genuiReady(w, r) {
		return
	}
	workbench := r.PathValue("workbench")
	p, ok := s.genuiAuth(w, r, "genui:write", "genui_workbench", workbench)
	if !ok {
		return
	}
	var body map[string]any
	if err := decodeJSON(r, &body); err != nil {
		writeProblem(w, r, invalidRequest("invalid JSON body"))
		return
	}
	out, err := s.deps.GenUI.ImportTemplate(r.Context(), p, workbench, body)
	if err != nil {
		var conflict interface{ ConflictBody() map[string]any }
		if errors.As(err, &conflict) {
			w.Header().Set("Content-Type", "application/problem+json")
			w.WriteHeader(http.StatusConflict)
			_ = json.NewEncoder(w).Encode(conflict.ConflictBody())
			return
		}
		writeProblem(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, out)
}

func (s *Server) handleGenUIAppTicket(w http.ResponseWriter, r *http.Request) {
	if !s.genuiReady(w, r) {
		return
	}
	callID := r.PathValue("call_id")
	p, ok := s.genuiAuth(w, r, "genui:read", "genui_result", callID)
	if !ok {
		return
	}
	if !s.requireResultDataScope(w, r, p, callID) {
		return
	}
	body := map[string]any{}
	if r.ContentLength != 0 {
		_ = decodeJSON(r, &body)
	}
	out, err := s.deps.GenUI.IssueAppTicket(r.Context(), p, callID, body)
	if err != nil {
		writeProblem(w, r, err)
		return
	}
	writeJSON(w, http.StatusCreated, out)
}

const appViewCSP = "sandbox allow-scripts; default-src 'none'; script-src 'unsafe-inline'; style-src 'unsafe-inline'; img-src data:; font-src 'none'; connect-src 'none'; form-action 'none'; base-uri 'none'; frame-src 'none'; object-src 'none'"

// handleAppView serves a third-party MCP App HTML resource for a one-time,
// short-lived ticket. It intentionally bypasses Bearer auth (the sandboxed
// iframe must not carry the parent credential); the ticket grants exactly one
// read of one authorized result and the response is locked down by CSP sandbox.
func (s *Server) handleAppView(w http.ResponseWriter, r *http.Request) {
	if s.deps.GenUI == nil {
		writeProblem(w, r, ports.ErrUnsupported)
		return
	}
	var out map[string]any
	var err error
	if r.Method == http.MethodHead {
		// HEAD is a probe: validate the ticket without consuming it.
		out, err = s.deps.GenUI.PeekAppView(r.Context(), r.PathValue("ticket"))
	} else {
		out, err = s.deps.GenUI.ServeAppView(r.Context(), r.PathValue("ticket"))
	}
	if err != nil {
		writeProblem(w, r, err)
		return
	}
	html, _ := out["html"].(string)
	mime, _ := out["mime_type"].(string)
	if mime == "" {
		mime = "text/html"
	}
	w.Header().Set("Content-Type", mime+"; charset=utf-8")
	w.Header().Set("Content-Security-Policy", appViewCSP)
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Referrer-Policy", "no-referrer")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	if r.Method == http.MethodHead {
		w.WriteHeader(http.StatusOK)
		return
	}
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write([]byte(html))
}
