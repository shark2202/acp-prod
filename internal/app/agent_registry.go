package app

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"sync"

	agent "acpprod/internal/agent-adapter"
	"acpprod/internal/platform/db"
	"acpprod/internal/ports"
)

// agentEntry is the launch configuration of one workspace agent. The registry
// is a cache of the durable `agent` table; sessions select an entry by
// (workspace, environment, key).
type agentEntry struct {
	ID            string
	Key           string
	Name          string
	AdapterName   string
	Argv          []string
	CWD           string
	EnvAllow      []string
	EnvBlock      []string
	AuthRef       string
	AccessMode    string
	Status        string
	WorkspaceID   string
	EnvironmentID string
	Adapter       ports.AgentAdapter
}

type agentRegistry struct {
	mu              sync.RWMutex
	byKey           map[string]*agentEntry
	primary         *agentEntry
	protocolVersion int
}

func agentMapKey(ws, env, key string) string { return ws + "\x00" + env + "\x00" + key }

func buildAgentAdapter(adapterName string, argv []string, protocolVersion int) (ports.AgentAdapter, error) {
	if adapterName == "" {
		return nil, fmt.Errorf("agent: adapter is required")
	}
	if len(argv) == 0 {
		reg := agent.NewRegistry()
		adapter, err := reg.For(adapterName)
		if err != nil {
			return nil, err
		}
		return adapter.WithProtocolVersion(protocolVersion), nil
	}
	return agent.NewAdapter(adapterName, append([]string(nil), argv...)).WithProtocolVersion(protocolVersion), nil
}

// newAgentRegistry builds the primary entry and loads every durable agent row.
// A row that shadows the primary key is ignored so the process configuration
// remains authoritative for the boot agent.
func newAgentRegistry(ctx context.Context, database *db.DB, primaryKey string, primaryArgv []string, primaryAccessMode, primaryWS, primaryEnv string, protocolVersion int) (*agentRegistry, error) {
	if primaryAccessMode == "" {
		primaryAccessMode = "managed"
	}
	if primaryWS == "" {
		primaryWS = "default"
	}
	if primaryEnv == "" {
		primaryEnv = "dev"
	}
	primaryAdapter, err := buildAgentAdapter(primaryKey, primaryArgv, protocolVersion)
	if err != nil {
		return nil, err
	}
	primary := &agentEntry{
		Key: primaryKey, Name: primaryKey, AdapterName: primaryKey,
		Argv: append([]string(nil), primaryArgv...), AccessMode: primaryAccessMode,
		Status: "available", Adapter: primaryAdapter,
	}
	reg := &agentRegistry{byKey: map[string]*agentEntry{}, primary: primary, protocolVersion: protocolVersion}
	if database == nil {
		return reg, nil
	}
	rows, err := database.QueryContext(ctx, `
		SELECT id, key, name, adapter, COALESCE(argv,'[]'), COALESCE(cwd,''),
		       COALESCE(env_allow,'[]'), COALESCE(env_block,'[]'), COALESCE(auth_ref,''),
		       access_mode, status, workspace_id, environment_id
		  FROM agent
		 WHERE deleted_at IS NULL`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var e agentEntry
		var argv, allow, block string
		if err := rows.Scan(&e.ID, &e.Key, &e.Name, &e.AdapterName, &argv, &e.CWD,
			&allow, &block, &e.AuthRef, &e.AccessMode, &e.Status,
			&e.WorkspaceID, &e.EnvironmentID); err != nil {
			return nil, err
		}
		_ = json.Unmarshal([]byte(argv), &e.Argv)
		_ = json.Unmarshal([]byte(allow), &e.EnvAllow)
		_ = json.Unmarshal([]byte(block), &e.EnvBlock)
		if e.AccessMode == "" {
			e.AccessMode = "managed"
		}
		if e.Key == primaryKey && e.WorkspaceID == primaryWS && e.EnvironmentID == primaryEnv {
			continue // process configuration is authoritative for the boot agent
		}
		adapterImpl, err := buildAgentAdapter(e.AdapterName, e.Argv, reg.protocolVersion)
		if err == nil {
			e.Adapter = adapterImpl
		}
		reg.byKey[agentMapKey(e.WorkspaceID, e.EnvironmentID, e.Key)] = &e
	}
	return reg, rows.Err()
}

func (r *agentRegistry) protocolVersionOrDefault() int {
	if r == nil {
		return agent.DefaultProtocolVersion
	}
	return r.protocolVersion
}

func (r *agentRegistry) lookup(ws, env, key string) *agentEntry {
	r.mu.RLock()
	defer r.mu.RUnlock()
	return r.byKey[agentMapKey(ws, env, key)]
}

func (r *agentRegistry) specFor(spec ports.SessionSpec) ports.AgentSpec {
	entry := r.lookup(spec.WorkspaceID, spec.EnvironmentID, spec.AgentKey)
	if entry == nil {
		return ports.AgentSpec{
			AgentKey: spec.AgentKey, WorkspaceID: spec.WorkspaceID,
			EnvironmentID: spec.EnvironmentID, Adapter: spec.AgentKey,
			CWD: spec.Workdir, AccessMode: spec.Mode,
		}
	}
	out := ports.AgentSpec{
		AgentKey: spec.AgentKey, WorkspaceID: spec.WorkspaceID,
		EnvironmentID: spec.EnvironmentID, Adapter: entry.AdapterName,
		Argv: append([]string(nil), entry.Argv...), CWD: entry.CWD,
		EnvAllow: append([]string(nil), entry.EnvAllow...),
		EnvBlock: append([]string(nil), entry.EnvBlock...),
		AuthRef:  entry.AuthRef, AccessMode: entry.AccessMode,
	}
	if spec.Workdir != "" {
		out.CWD = spec.Workdir
	}
	if spec.Mode != "" {
		out.AccessMode = spec.Mode
	}
	return out
}

func (r *agentRegistry) adapterFor(spec ports.AgentSpec) (ports.AgentAdapter, error) {
	entry := r.lookup(spec.WorkspaceID, spec.EnvironmentID, spec.AgentKey)
	if entry == nil {
		return r.primary.Adapter, nil
	}
	if entry.Status != "available" || entry.Adapter == nil {
		return nil, &ports.Error{
			Code: "agent_unavailable", Message: "agent " + entry.Key + " is " + entry.Status,
			HTTPStatus: http.StatusServiceUnavailable,
		}
	}
	return entry.Adapter, nil
}

func (r *agentRegistry) add(e *agentEntry) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.byKey[agentMapKey(e.WorkspaceID, e.EnvironmentID, e.Key)] = e
}

func (r *agentRegistry) remove(e *agentEntry) {
	r.mu.Lock()
	defer r.mu.Unlock()
	delete(r.byKey, agentMapKey(e.WorkspaceID, e.EnvironmentID, e.Key))
}

func (r *agentRegistry) get(ws, env, key string) *agentEntry {
	return r.lookup(ws, env, key)
}

func (r *agentRegistry) replace(e *agentEntry) {
	r.add(e)
}
