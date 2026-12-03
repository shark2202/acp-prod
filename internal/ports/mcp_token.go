package ports

import (
	"context"
	"strings"
	"time"
)

// MCP token presets (docs/09 §5.4). A stored token carries the canonical
// preset in mcp_token.scope plus the concrete API scopes derived from it in
// mcp_token.scopes; the authenticator replays those scopes as the Principal.
const (
	MCPPresetSelf     = "mcp:self"
	MCPPresetOperator = "mcp:operator"
	MCPPresetAdmin    = "mcp:admin"
)

// MCPToken is the non-secret view of a stored MCP token. The plaintext token
// is never part of this type; only the display prefix leaves the store.
type MCPToken struct {
	ID            string
	WorkspaceID   string
	EnvironmentID string
	SessionID     string
	Scope         string
	Scopes        []string
	Prefix        string
	ExpiresAt     time.Time
	CreatedAt     time.Time
	RevokedAt     *time.Time
}

// MCPTokenStore is the lifecycle surface for session-scoped MCP tokens. Every
// method is dual-scoped: a row in another workspace/environment is not found.
type MCPTokenStore interface {
	// CreateMCPToken mints an opaque token for an active session in env. It
	// returns the stored view and the plaintext token exactly once.
	CreateMCPToken(ctx context.Context, env EnvScope, sessionID, preset string, expiresAt time.Time) (MCPToken, string, error)
	ListMCPTokens(ctx context.Context, env EnvScope) ([]MCPToken, error)
	// RevokeMCPToken is idempotent for an already-revoked token and returns
	// not_found for an id outside env.
	RevokeMCPToken(ctx context.Context, env EnvScope, id string) error
}

// NormalizeMCPPreset accepts the short form (self|operator|admin) and the
// canonical mcp:* form, returning the canonical preset.
func NormalizeMCPPreset(preset string) (string, bool) {
	switch strings.ToLower(strings.TrimSpace(preset)) {
	case "self", MCPPresetSelf:
		return MCPPresetSelf, true
	case "operator", MCPPresetOperator:
		return MCPPresetOperator, true
	case "admin", MCPPresetAdmin:
		return MCPPresetAdmin, true
	}
	return "", false
}

// MCPPresetScopes returns the concrete API scopes granted by a preset. The
// sets are explicit rather than admin:* so an MCP token cannot decide
// approvals, reply to escalations, manage identity, or install plugins. The
// preset marker itself drives MCP tool visibility through /v1/whoami.
func MCPPresetScopes(preset string) ([]string, bool) {
	p, ok := NormalizeMCPPreset(preset)
	if !ok {
		return nil, false
	}
	base := []string{
		"approvals:read",
		"events:read",
		"sessions:read",
		"supervision:read",
		"supervision:write",
		"triggers:read",
		"triggers:write",
		"webhooks:read",
		"webhooks:write",
	}
	switch p {
	case MCPPresetSelf:
		return append([]string{MCPPresetSelf}, base...), true
	case MCPPresetOperator:
		return append([]string{MCPPresetOperator},
			"approvals:read",
			"channels:read",
			"channels:write",
			"events:read",
			"messages:write",
			"senders:read",
			"senders:write",
			"sessions:read",
			"supervision:read",
			"supervision:write",
			"triggers:read",
			"triggers:write",
			"webhooks:read",
			"webhooks:write",
		), true
	case MCPPresetAdmin:
		return append([]string{MCPPresetAdmin},
			"approvals:read",
			"channels:read",
			"channels:write",
			"events:read",
			"messages:write",
			"senders:read",
			"senders:write",
			"sessions:read",
			"supervision:read",
			"supervision:write",
			"triggers:read",
			"triggers:write",
			"webhooks:read",
			"webhooks:write",
		), true
	}
	return nil, false
}
