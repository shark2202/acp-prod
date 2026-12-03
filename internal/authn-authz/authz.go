package authn

import (
	"context"

	"acpprod/internal/ports"
)

// ScopeAuthorizer enforces workspace/environment isolation and scope checks.
// Cross-environment and cross-tenant access is always not_found(404) so the
// existence of a foreign resource is never revealed (authn-authz.md §4, Z4).
type ScopeAuthorizer struct{}

func NewScopeAuthorizer() *ScopeAuthorizer { return &ScopeAuthorizer{} }

// Authorize implements ports.Authorizer.
func (ScopeAuthorizer) Authorize(ctx context.Context, p ports.Principal, action ports.Action, ref ports.ResourceRef) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	// An mcp:self token is bound to one session. A request naming another
	// session is not found, so the binding holds even if a future preset grants
	// a broader scope set (docs/07 §3, docs/09 §5.4).
	if p.Kind == "mcp_token" && p.SessionID != "" &&
		hasScope(p.Scopes, ports.MCPPresetSelf) &&
		ref.Kind == "session" && ref.Key != "" && ref.Key != p.SessionID {
		return ports.ErrNotFound
	}
	if err := EnforceEnv(p, ref.WorkspaceID, ref.EnvironmentID); err != nil {
		return err
	}
	if action.Name == "" {
		return nil
	}
	if hasScope(p.Scopes, action.Name) {
		return nil
	}
	return &ports.Error{
		Code:       "insufficient_scope",
		Message:    "missing scope " + action.Name,
		HTTPStatus: 403,
	}
}

// EnforceEnv rejects a requested workspace/environment that differs from the
// authenticated principal with a bare not_found. Empty request scope means
// "implicitly the principal's", so it passes.
func EnforceEnv(p ports.Principal, workspaceID, environmentID string) error {
	if workspaceID != "" && p.WorkspaceID != "" && workspaceID != p.WorkspaceID {
		return ports.ErrNotFound
	}
	if environmentID != "" && p.EnvironmentID != "" && environmentID != p.EnvironmentID {
		return ports.ErrNotFound
	}
	return nil
}
