package api

import (
	"context"
	"net/http"
	"strings"

	"acpprod/internal/ports"
)

// SupervisionAdmin is the structural Sentinel admin surface the access plane
// needs (policy, escalations, explicit completion). The evaluator implementation
// satisfies it; api never imports that package.
//
// None of these verbs is ever exposed to an agent: they are reachable only from
// /v1 behind a human Bearer principal, and the evaluator additionally rejects a
// non-human actor (A3-5).
type SupervisionAdmin interface {
	ListEscalations(ctx context.Context, env ports.EnvScope, status, sessionID string, limit int) ([]map[string]any, error)
	Reply(ctx context.Context, env ports.EnvScope, id, text, by string) (map[string]any, error)
	GetSupervisionPolicy(ctx context.Context, env ports.EnvScope, sessionID string) (map[string]any, bool, error)
	PutSupervisionPolicy(ctx context.Context, env ports.EnvScope, sessionID string, body map[string]any) (map[string]any, error)
	Complete(ctx context.Context, env ports.EnvScope, sessionID, summary, by string) (map[string]any, error)
}

// ApprovalAdmin is the structural approval surface. The approval service
// satisfies it. Decide is reachable only from /v1 (human); the service rejects a
// non-human/policy decider.
type ApprovalAdmin interface {
	List(ctx context.Context, env ports.EnvScope, status, sessionID string, limit int) ([]map[string]any, error)
	GetAPI(ctx context.Context, env ports.EnvScope, id string) (map[string]any, error)
	RequestAPI(ctx context.Context, env ports.EnvScope, body map[string]any) (map[string]any, error)
	DecideAPI(ctx context.Context, env ports.EnvScope, id string, body map[string]any) (map[string]any, error)
	ListRules(ctx context.Context, env ports.EnvScope, limit int) ([]ports.ApprovalRule, error)
	DeleteRule(ctx context.Context, env ports.EnvScope, tool string) error
}

func (s *Server) handleGetSupervision(w http.ResponseWriter, r *http.Request) {
	p, _ := principalFrom(r)
	sid := r.PathValue("id")
	if err := s.authorize(r, "supervision:read", ports.ResourceRef{WorkspaceID: p.WorkspaceID, EnvironmentID: p.EnvironmentID, Kind: "session", Key: sid}); err != nil {
		writeProblem(w, r, err)
		return
	}
	if s.deps.Supervision == nil {
		writeProblem(w, r, ports.ErrUnsupported)
		return
	}
	// A cross-tenant session id must 404, not return the default policy view.
	if s.deps.Supervisor != nil && !s.sessionInScope(r.Context(), p, sid) {
		writeProblem(w, r, ports.ErrNotFound)
		return
	}
	out, ok, err := s.deps.Supervision.GetSupervisionPolicy(r.Context(), envScope(p), sid)
	if err != nil {
		writeProblem(w, r, err)
		return
	}
	if !ok {
		out = defaultPolicyView()
	}
	writeJSON(w, http.StatusOK, out)
}

func (s *Server) handlePutSupervision(w http.ResponseWriter, r *http.Request) {
	p, _ := principalFrom(r)
	sid := r.PathValue("id")
	if err := s.authorize(r, "supervision:write", ports.ResourceRef{WorkspaceID: p.WorkspaceID, EnvironmentID: p.EnvironmentID, Kind: "session", Key: sid}); err != nil {
		writeProblem(w, r, err)
		return
	}
	if s.deps.Supervision == nil {
		writeProblem(w, r, ports.ErrUnsupported)
		return
	}
	if s.deps.Supervisor != nil && !s.sessionInScope(r.Context(), p, sid) {
		writeProblem(w, r, ports.ErrNotFound)
		return
	}
	var body map[string]any
	if err := decodeJSON(r, &body); err != nil {
		writeProblem(w, r, invalidRequest("invalid JSON body"))
		return
	}
	// FR-SEN16: nudge_append is an administrator-only field. It is writable from
	// the supervision.json file face and a direct human API call, but never
	// through the MCP acp_supervision_set tool (including mcp:self, which is
	// refused policy writes entirely). The field-level rejection runs before the
	// Approval branch so a rejected request cannot open an approval or write a
	// policy row; self is checked next so a self token always gets the structured
	// field error rather than a bare scope error for this field.
	if rejectMCPNudgeAppend(w, r, body) {
		return
	}
	// An mcp:self token may declare its own session complete, but it must never
	// change supervision policy (docs/09 §5.4). The coarse REST scope set grants
	// supervision:write for completion only, so this is the policy gate.
	if mcpSelfScoped(p) {
		writeProblem(w, r, insufficientScope("supervision:policy"))
		return
	}
	// A high-risk MCP action must enter Approval (FR-MCP4). The operator MCP
	// token can request the policy change, but only a human decision applies it;
	// the runtime installs the OnDecide callback. Direct human API calls keep the
	// existing immediate-write behavior.
	if p.Kind == "mcp_token" && strings.EqualFold(r.Header.Get("X-ACP-Surface"), "mcp") {
		if s.deps.ApprovalAdmin == nil {
			writeProblem(w, r, ports.ErrUnsupported)
			return
		}
		apr, aerr := s.deps.ApprovalAdmin.RequestAPI(r.Context(), envScope(p), map[string]any{
			"session_id": sid,
			"kind":       "supervision_policy",
			"request":    map[string]any{"policy": body},
		})
		if aerr != nil {
			writeProblem(w, r, aerr)
			return
		}
		writeJSON(w, http.StatusAccepted, map[string]any{
			"status": "pending_approval", "approval_id": apr["id"], "session_id": sid,
		})
		return
	}
	out, err := s.deps.Supervision.PutSupervisionPolicy(r.Context(), envScope(p), sid, body)
	if err != nil {
		writeProblem(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, out)
}

// rejectMCPNudgeAppend enforces FR-SEN16's surface split at the MCP boundary:
// nudge_append may be written from the supervision.json file face and a direct
// human API call, but never through the acp_supervision_set tool. The MCP bridge
// marks every bridged request with X-ACP-Surface: mcp, so a body field is
// rejected here with the same validation_failed/422 + JSON Pointer shape used
// by the admin validator, before Approval or any policy write. The nested
// `policy` form is checked too because the tool catalog documents that argument
// wrapper.
func rejectMCPNudgeAppend(w http.ResponseWriter, r *http.Request, body map[string]any) bool {
	if !strings.EqualFold(r.Header.Get("X-ACP-Surface"), "mcp") {
		return false
	}
	if _, ok := body["nudge_append"]; ok {
		writeProblem(w, r, validationFailed(
			"nudge_append is administrator-only and cannot be set through acp_supervision_set; use the API or supervision.json",
			"/nudge_append"))
		return true
	}
	if policy, ok := body["policy"].(map[string]any); ok {
		if _, ok := policy["nudge_append"]; ok {
			writeProblem(w, r, validationFailed(
				"nudge_append is administrator-only and cannot be set through acp_supervision_set; use the API or supervision.json",
				"/policy/nudge_append"))
			return true
		}
	}
	return false
}

// handleParkSession moves an idle session to status=waiting with a park reason.
// It is the explicit human/policy park source (the other being the supervisor's
// automatic turn-end park for supervised sessions); either way the Sentinel then
// evaluates the session as a candidate.
func (s *Server) handleParkSession(w http.ResponseWriter, r *http.Request) {
	p, _ := principalFrom(r)
	sid := r.PathValue("id")
	if err := s.authorize(r, "supervision:write", ports.ResourceRef{WorkspaceID: p.WorkspaceID, EnvironmentID: p.EnvironmentID, Kind: "session", Key: sid}); err != nil {
		writeProblem(w, r, err)
		return
	}
	if s.deps.Supervisor == nil {
		writeProblem(w, r, ports.ErrUnsupported)
		return
	}
	if !s.sessionInScope(r.Context(), p, sid) {
		writeProblem(w, r, ports.ErrNotFound)
		return
	}
	var req struct {
		WaitReason string `json:"wait_reason"`
	}
	if r.ContentLength != 0 {
		if err := decodeJSON(r, &req); err != nil {
			writeProblem(w, r, invalidRequest("invalid JSON body"))
			return
		}
	}
	reason := req.WaitReason
	if reason == "" {
		reason = "ask_user"
	}
	if !validWaitReason(reason) {
		writeProblem(w, r, validationFailed("unknown wait_reason", "/wait_reason"))
		return
	}
	if err := s.deps.Supervisor.Park(r.Context(), sid, reason); err != nil {
		writeProblem(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"session_id": sid, "status": "waiting", "wait_reason": reason})
}

// validWaitReason accepts exactly the reasons SessionParkRequest enumerates
// (contracts/openapi.yaml): the answer/permission/channel parks plus the two
// hard-blocker reasons. "supervision" is the supervisor's automatic turn-end
// reason, not a value a client picks.
func validWaitReason(reason string) bool {
	switch reason {
	case "ask_user", "permission", "channel_reply", "error", "blocker":
		return true
	}
	return false
}

func (s *Server) handleCompleteSession(w http.ResponseWriter, r *http.Request) {
	p, _ := principalFrom(r)
	sid := r.PathValue("id")
	if err := s.authorize(r, "supervision:write", ports.ResourceRef{WorkspaceID: p.WorkspaceID, EnvironmentID: p.EnvironmentID, Kind: "session", Key: sid}); err != nil {
		writeProblem(w, r, err)
		return
	}
	if s.deps.Supervision == nil {
		writeProblem(w, r, ports.ErrUnsupported)
		return
	}
	if s.deps.Supervisor != nil && !s.sessionInScope(r.Context(), p, sid) {
		writeProblem(w, r, ports.ErrNotFound)
		return
	}
	var req struct {
		Summary string `json:"summary"`
	}
	if r.ContentLength != 0 {
		if err := decodeJSON(r, &req); err != nil {
			writeProblem(w, r, invalidRequest("invalid JSON body"))
			return
		}
	}
	// Static API keys act for a human operator; a dynamic MCP token is the
	// session's own agent declaring completion, and the audit actor must say so.
	actor := "human"
	if p.Kind == "mcp_token" {
		actor = "agent"
	}
	out, err := s.deps.Supervision.Complete(r.Context(), envScope(p), sid, req.Summary, actor)
	if err != nil {
		writeProblem(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, sessionCompletionView(out))
}

func (s *Server) handleListEscalations(w http.ResponseWriter, r *http.Request) {
	p, _ := principalFrom(r)
	if err := s.authorize(r, "supervision:read", ports.ResourceRef{WorkspaceID: p.WorkspaceID, EnvironmentID: p.EnvironmentID, Kind: "escalation"}); err != nil {
		writeProblem(w, r, err)
		return
	}
	if s.deps.Supervision == nil {
		writeProblem(w, r, ports.ErrUnsupported)
		return
	}
	items, err := s.deps.Supervision.ListEscalations(r.Context(), envScope(p),
		r.URL.Query().Get("status"), r.URL.Query().Get("session_id"), queryLimit(r))
	if err != nil {
		writeProblem(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"data": items})
}

func (s *Server) handleReplyEscalation(w http.ResponseWriter, r *http.Request) {
	p, _ := principalFrom(r)
	id := r.PathValue("id")
	if err := s.authorize(r, "supervision:write", ports.ResourceRef{WorkspaceID: p.WorkspaceID, EnvironmentID: p.EnvironmentID, Kind: "escalation", Key: id}); err != nil {
		writeProblem(w, r, err)
		return
	}
	// Escalation replies are human-only. A dynamic MCP token is an agent
	// credential even at mcp:admin, so it is refused explicitly rather than
	// relying on the shared supervision:write scope.
	if p.Kind == "mcp_token" {
		writeProblem(w, r, &ports.Error{Code: "forbidden", Message: "escalation replies are human-only", HTTPStatus: http.StatusForbidden})
		return
	}
	if s.deps.Supervision == nil {
		writeProblem(w, r, ports.ErrUnsupported)
		return
	}
	var req struct {
		Text string `json:"text"`
	}
	if err := decodeJSON(r, &req); err != nil {
		writeProblem(w, r, invalidRequest("invalid JSON body"))
		return
	}
	// The actor is always a human here: /v1 is never reachable by an agent, and
	// the evaluator rejects a non-human actor regardless (A3-5).
	out, err := s.deps.Supervision.Reply(r.Context(), envScope(p), id, req.Text, "human")
	if err != nil {
		writeProblem(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, out)
}

func (s *Server) handleRequestApproval(w http.ResponseWriter, r *http.Request) {
	p, _ := principalFrom(r)
	if err := s.authorize(r, "approvals:write", ports.ResourceRef{WorkspaceID: p.WorkspaceID, EnvironmentID: p.EnvironmentID, Kind: "approval"}); err != nil {
		writeProblem(w, r, err)
		return
	}
	if s.deps.ApprovalAdmin == nil {
		writeProblem(w, r, ports.ErrUnsupported)
		return
	}
	var body map[string]any
	if err := decodeJSON(r, &body); err != nil {
		writeProblem(w, r, invalidRequest("invalid JSON body"))
		return
	}
	out, err := s.deps.ApprovalAdmin.RequestAPI(r.Context(), envScope(p), body)
	if err != nil {
		writeProblem(w, r, err)
		return
	}
	writeJSON(w, http.StatusCreated, out)
}

func (s *Server) handleListApprovals(w http.ResponseWriter, r *http.Request) {
	p, _ := principalFrom(r)
	if err := s.authorize(r, "approvals:read", ports.ResourceRef{WorkspaceID: p.WorkspaceID, EnvironmentID: p.EnvironmentID, Kind: "approval"}); err != nil {
		writeProblem(w, r, err)
		return
	}
	if s.deps.ApprovalAdmin == nil {
		writeProblem(w, r, ports.ErrUnsupported)
		return
	}
	items, err := s.deps.ApprovalAdmin.List(r.Context(), envScope(p),
		r.URL.Query().Get("status"), r.URL.Query().Get("session_id"), queryLimit(r))
	if err != nil {
		writeProblem(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"data": items})
}

func (s *Server) handleGetApproval(w http.ResponseWriter, r *http.Request) {
	p, _ := principalFrom(r)
	id := r.PathValue("id")
	if err := s.authorize(r, "approvals:read", ports.ResourceRef{WorkspaceID: p.WorkspaceID, EnvironmentID: p.EnvironmentID, Kind: "approval", Key: id}); err != nil {
		writeProblem(w, r, err)
		return
	}
	if s.deps.ApprovalAdmin == nil {
		writeProblem(w, r, ports.ErrUnsupported)
		return
	}
	out, err := s.deps.ApprovalAdmin.GetAPI(r.Context(), envScope(p), id)
	if err != nil {
		writeProblem(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, out)
}

func (s *Server) handleDecideApproval(w http.ResponseWriter, r *http.Request) {
	p, _ := principalFrom(r)
	id := r.PathValue("id")
	if err := s.authorize(r, "approvals:write", ports.ResourceRef{WorkspaceID: p.WorkspaceID, EnvironmentID: p.EnvironmentID, Kind: "approval", Key: id}); err != nil {
		writeProblem(w, r, err)
		return
	}
	if s.deps.ApprovalAdmin == nil {
		writeProblem(w, r, ports.ErrUnsupported)
		return
	}
	var body map[string]any
	if err := decodeJSON(r, &body); err != nil {
		writeProblem(w, r, invalidRequest("invalid JSON body"))
		return
	}
	out, err := s.deps.ApprovalAdmin.DecideAPI(r.Context(), envScope(p), id, body)
	if err != nil {
		writeProblem(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, out)
}

// handleListApprovalRules exposes the effective remembered rules for the
// caller's workspace+environment (FR-A5: the rule's scope is visible).
func (s *Server) handleListApprovalRules(w http.ResponseWriter, r *http.Request) {
	p, _ := principalFrom(r)
	if err := s.authorize(r, "approvals:read", ports.ResourceRef{WorkspaceID: p.WorkspaceID, EnvironmentID: p.EnvironmentID, Kind: "approval_rule"}); err != nil {
		writeProblem(w, r, err)
		return
	}
	if s.deps.ApprovalAdmin == nil {
		writeProblem(w, r, ports.ErrUnsupported)
		return
	}
	rules, err := s.deps.ApprovalAdmin.ListRules(r.Context(), envScope(p), queryLimit(r))
	if err != nil {
		writeProblem(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"data": rules})
}

// handleDeleteApprovalRule revokes one per-tool rule. The path tool is scoped
// by the caller's workspace+environment, so a cross-scope delete is a 404.
func (s *Server) handleDeleteApprovalRule(w http.ResponseWriter, r *http.Request) {
	p, _ := principalFrom(r)
	tool := r.PathValue("tool")
	if err := s.authorize(r, "approvals:write", ports.ResourceRef{WorkspaceID: p.WorkspaceID, EnvironmentID: p.EnvironmentID, Kind: "approval_rule", Key: tool}); err != nil {
		writeProblem(w, r, err)
		return
	}
	if s.deps.ApprovalAdmin == nil {
		writeProblem(w, r, ports.ErrUnsupported)
		return
	}
	if err := s.deps.ApprovalAdmin.DeleteRule(r.Context(), envScope(p), tool); err != nil {
		writeProblem(w, r, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// sessionCompletionView maps the evaluator's completion result onto the
// contract's SessionCompletion shape (status enum completed|pending_turn_end).
func sessionCompletionView(out map[string]any) map[string]any {
	status := "completed"
	if s, ok := out["status"].(string); ok && s != "" {
		status = s
	}
	view := map[string]any{
		"session_id": out["session_id"],
		"status":     status,
	}
	for _, k := range []string{"episode_id", "completed_at", "completed_by", "summary", "escalation_id"} {
		if v, ok := out[k]; ok && v != "" {
			view[k] = v
		}
	}
	return view
}

// defaultPolicyView is the SupervisionPolicy document returned when a session
// has no stored policy yet.
func defaultPolicyView() map[string]any {
	return map[string]any{
		"enabled":                  false,
		"classify_after_seconds":   300,
		"max_nudges":               5,
		"escalate_on_hard_blocker": true,
		"classifier_enabled":       true,
		"notify_order":             []string{"inbox", "callback"},
	}
}
