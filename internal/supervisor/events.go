package supervisor

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"time"

	"acpprod/internal/ports"
)

// codeOfError returns the stable port error code, or a classified JSON-RPC
// error. Provider failures are not acp_prod internal errors: a real ACP agent
// returning -32603 (for example a 403 from its model provider) must be visible
// as provider_error so operators can distinguish auth/quota from a runtime bug.
func codeOfError(err error) string {
	var pe *ports.Error
	if errors.As(err, &pe) && pe.Code != "" {
		return pe.Code
	}
	var rpc *rpcError
	if errors.As(err, &rpc) {
		switch rpc.Code {
		case -32603:
			return "provider_error"
		case -32601:
			return "agent_method_not_found"
		}
	}
	return "internal_error"
}

// emit appends one lifecycle event to the configured EventLog, best-effort and
// bounded. A slow or failing log must never stall or fail a turn; observability
// is a side effect of the state machine, not a precondition for it.
func (s *Supervisor) emit(sessionID, turnID, typ string, data map[string]any) {
	if s.opts.EventLog == nil {
		return
	}
	rec, ok := s.store.Get(sessionID)
	if !ok {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	_, _ = s.opts.EventLog.Append(ctx, []ports.Event{{
		WorkspaceID:   rec.WorkspaceID,
		EnvironmentID: rec.EnvironmentID,
		SessionID:     sessionID,
		TurnID:        turnID,
		Type:          typ,
		Data:          data,
	}})
}

// permissionOption is one ACP permission option (allow_once, reject_always, …).
type permissionOption struct {
	OptionID string `json:"optionId"`
	Kind     string `json:"kind"`
}

// permissionParams is the subset of session/request_permission we act on.
type permissionParams struct {
	ToolCall struct {
		Kind  string `json:"kind"`
		Title string `json:"title"`
	} `json:"toolCall"`
	Options []permissionOption `json:"options"`
}

// permissionClass maps an ACP tool kind to the policy class. Unknown or absent
// kinds map to write, the stricter class, so they can never auto-approve.
func permissionClass(kind string) string {
	switch kind {
	case "read", "search", "think", "fetch":
		return "read"
	case "execute":
		return "execute"
	default: // edit, delete, move, other, "", unknown
		return "write"
	}
}

// decidePermission answers one inbound session/request_permission through the
// injected policy. Unattended requests are denied; a pending request with no
// decision within ApprovalTimeout is denied (FR-A2/A3). It runs off the read
// loop so a long approval window cannot stall other inbound traffic.
func (s *Supervisor) decidePermission(c *rpcConn, id json.RawMessage, sessionID string, params json.RawMessage) {
	policy := ""
	if rec, ok := s.store.Get(sessionID); ok {
		policy = rec.PermissionPolicy
	}
	var p permissionParams
	_ = json.Unmarshal(params, &p)
	class := permissionClass(p.ToolCall.Kind)
	interactive := s.opts.Interactive != nil && s.opts.Interactive(sessionID)

	verdict := s.opts.DecidePermission(policy, class, interactive, nil, false)
	if verdict == "pending" {
		select {
		case <-time.After(s.opts.ApprovalTimeout):
		case <-c.Done():
			return
		}
		// Expiry is a hard fail-safe: a pending request that timed out is
		// denied unconditionally, never re-delegated to the policy (FR-A3).
		verdict = "deny"
	}
	allowed := verdict == "allow"
	c.respond(id, permissionOutcome(allowed, p.Options))
	s.emit(sessionID, "", "approval.resolved", map[string]any{"class": class, "verdict": verdict})
}

// permissionOutcome renders the ACP response: select the first allow_*/reject_*
// option, or cancel when no matching option exists.
func permissionOutcome(allow bool, opts []permissionOption) map[string]any {
	want := "reject"
	if allow {
		want = "allow"
	}
	for _, o := range opts {
		if strings.HasPrefix(o.Kind, want) {
			return selected(o.OptionID)
		}
	}
	// No matching option: cancel rather than select an option of the wrong
	// polarity (never turn an allow into an accidental reject or vice versa).
	return map[string]any{"outcome": map[string]any{"outcome": "cancelled"}}
}

func selected(optionID string) map[string]any {
	return map[string]any{"outcome": map[string]any{"outcome": "selected", "optionId": optionID}}
}
