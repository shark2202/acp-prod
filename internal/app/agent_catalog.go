package app

import (
	"context"
	"os/exec"

	agent "acpprod/internal/agent-adapter"
	"acpprod/internal/ports"
)

// AgentCatalog lists builtin adapter templates and whether their command is
// resolvable on this host. It never starts a process.
func (r *Runtime) AgentCatalog(_ context.Context) ([]map[string]any, error) {
	entries := agent.Catalog()
	out := make([]map[string]any, 0, len(entries))
	for _, e := range entries {
		out = append(out, map[string]any{
			"key": e.Key, "argv": e.Argv, "available": e.Available,
			"resolved_path": e.ResolvedPath,
		})
	}
	return out, nil
}

// AgentProbe resolves a registered agent's command and reports whether the
// executable is available. It is intentionally a command probe, not an ACP
// handshake: starting an agent during a read-only probe would have side effects.
func (r *Runtime) AgentProbe(ctx context.Context, env ports.EnvScope, id string) (map[string]any, error) {
	e, err := r.loadAgentEntry(ctx, env, id)
	if err != nil {
		return nil, err
	}
	adapter := e.Adapter
	if adapter == nil {
		adapter, err = buildAgentAdapter(e.AdapterName, e.Argv, r.agents.protocolVersionOrDefault())
		if err != nil {
			return nil, err
		}
	}
	argv, err := adapter.Command(ports.AgentSpec{Adapter: e.AdapterName, Argv: e.Argv})
	if err != nil {
		return map[string]any{
			"agent_id": e.ID, "key": e.Key, "adapter": e.AdapterName,
			"available": false, "error_class": "command_unavailable",
		}, nil
	}
	out := map[string]any{
		"agent_id": e.ID, "key": e.Key, "adapter": e.AdapterName,
		"command": argv, "available": false,
	}
	if len(argv) == 0 {
		out["error_class"] = "command_unavailable"
		return out, nil
	}
	if path, lookErr := exec.LookPath(argv[0]); lookErr == nil {
		out["available"] = true
		out["resolved_path"] = path
	} else {
		out["error_class"] = "executable_not_found"
	}
	return out, nil
}
