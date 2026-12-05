package app

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"time"
	"unicode"

	"acpprod/internal/ports"
)

// AgentCreate registers a workspace agent. key is derived from name unless the
// body supplies an explicit key; the id is the same stable id sessions use.
func (r *Runtime) AgentCreate(ctx context.Context, env ports.EnvScope, in map[string]any) (map[string]any, error) {
	name, _ := in["name"].(string)
	name = strings.TrimSpace(name)
	adapterName, _ := in["adapter"].(string)
	adapterName = strings.TrimSpace(adapterName)
	if name == "" {
		return nil, subValidation("name is required", "/name")
	}
	if adapterName == "" {
		return nil, subValidation("adapter is required", "/adapter")
	}
	key := strings.TrimSpace(stringField(in, "key"))
	if key == "" {
		key = agentSlug(name)
	}
	if key == "" || !validAgentKey(key) {
		return nil, subValidation("key must contain letters, digits, '-' or '_'", "/key")
	}
	argv, err := optionalStringSlice(in["argv"])
	if err != nil {
		return nil, subValidation("argv must be an array of strings", "/argv")
	}
	envAllow, err := optionalStringSlice(in["env_allow"])
	if err != nil {
		return nil, subValidation("env_allow must be an array of strings", "/env_allow")
	}
	envBlock, err := optionalStringSlice(in["env_block"])
	if err != nil {
		return nil, subValidation("env_block must be an array of strings", "/env_block")
	}
	accessMode := strings.TrimSpace(stringField(in, "access_mode"))
	if accessMode == "" {
		accessMode = "managed"
	}
	if !validAccessMode(accessMode) {
		return nil, subValidation("access_mode must be managed|gateway|both", "/access_mode")
	}
	adapterImpl, err := buildAgentAdapter(adapterName, argv, r.agents.protocolVersionOrDefault())
	if err != nil {
		return nil, subValidation("adapter cannot be resolved: "+err.Error(), "/adapter")
	}
	id := stableAgentID(env.WorkspaceID, env.EnvironmentID, key)
	var existingID, deletedAt string
	err = r.DB.QueryRowContext(ctx,
		`SELECT id, COALESCE(deleted_at,'') FROM agent WHERE workspace_id = ? AND environment_id = ? AND key = ?`,
		env.WorkspaceID, env.EnvironmentID, key).Scan(&existingID, &deletedAt)
	if err == nil && deletedAt == "" {
		return nil, &ports.Error{Code: "conflict", Message: "agent key already exists", HTTPStatus: http.StatusConflict}
	}
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return nil, err
	}
	if existingID != "" {
		id = existingID // revive the tombstone instead of violating the unique key
	}
	now := time.Now().UTC().Format(time.RFC3339)
	rawArgv, _ := json.Marshal(argv)
	rawAllow, _ := json.Marshal(envAllow)
	rawBlock, _ := json.Marshal(envBlock)
	authRef := strings.TrimSpace(stringField(in, "auth_ref"))
	if authRef != "" {
		if err := r.checkSecretRefAt(ctx, authRef, "/auth_ref"); err != nil {
			return nil, err
		}
	}
	cwd := strings.TrimSpace(stringField(in, "cwd"))
	if existingID != "" {
		if _, err := r.DB.ExecContext(ctx, `
			UPDATE agent SET name = ?, adapter = ?, argv = ?, cwd = ?, env_allow = ?,
			                 env_block = ?, auth_ref = ?, access_mode = ?, status = 'available',
			                 deleted_at = NULL, updated_at = ?
			 WHERE id = ? AND workspace_id = ? AND environment_id = ?`,
			name, adapterName, string(rawArgv), cwd, string(rawAllow), string(rawBlock),
			authRef, accessMode, now, id, env.WorkspaceID, env.EnvironmentID); err != nil {
			return nil, err
		}
	} else if _, err := r.DB.ExecContext(ctx, `
		INSERT INTO agent
		  (id, key, workspace_id, environment_id, name, adapter, argv, cwd,
		   env_allow, env_block, auth_ref, capabilities, access_mode, status,
		   created_at, updated_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, '{}', ?, 'available', ?, ?)`,
		id, key, env.WorkspaceID, env.EnvironmentID, name, adapterName,
		string(rawArgv), cwd, string(rawAllow), string(rawBlock), authRef,
		accessMode, now, now); err != nil {
		return nil, err
	}
	r.agents.add(&agentEntry{
		ID: id, Key: key, Name: name, AdapterName: adapterName, Argv: argv,
		CWD: cwd, EnvAllow: envAllow, EnvBlock: envBlock, AuthRef: authRef,
		AccessMode: accessMode, Status: "available",
		WorkspaceID: env.WorkspaceID, EnvironmentID: env.EnvironmentID, Adapter: adapterImpl,
	})
	return r.AgentGet(ctx, env, id)
}

// AgentUpdate mutates the launch configuration. Existing sessions keep their
// already-running process; new sessions pick up the new registry entry.
func (r *Runtime) AgentUpdate(ctx context.Context, env ports.EnvScope, id string, in map[string]any) (map[string]any, error) {
	e, err := r.loadAgentEntry(ctx, env, id)
	if err != nil {
		return nil, err
	}
	if v, ok := in["name"]; ok {
		name, _ := v.(string)
		name = strings.TrimSpace(name)
		if name == "" {
			return nil, subValidation("name must not be empty", "/name")
		}
		e.Name = name
	}
	if v, ok := in["adapter"]; ok {
		adapterName, _ := v.(string)
		adapterName = strings.TrimSpace(adapterName)
		if adapterName == "" {
			return nil, subValidation("adapter must not be empty", "/adapter")
		}
		e.AdapterName = adapterName
	}
	if v, ok := in["argv"]; ok {
		argv, err := optionalStringSlice(v)
		if err != nil {
			return nil, subValidation("argv must be an array of strings", "/argv")
		}
		e.Argv = argv
	}
	if v, ok := in["cwd"]; ok {
		e.CWD, _ = v.(string)
	}
	if v, ok := in["env_allow"]; ok {
		allow, err := optionalStringSlice(v)
		if err != nil {
			return nil, subValidation("env_allow must be an array of strings", "/env_allow")
		}
		e.EnvAllow = allow
	}
	if v, ok := in["env_block"]; ok {
		block, err := optionalStringSlice(v)
		if err != nil {
			return nil, subValidation("env_block must be an array of strings", "/env_block")
		}
		e.EnvBlock = block
	}
	if v, ok := in["auth_ref"]; ok {
		authRef, _ := v.(string)
		authRef = strings.TrimSpace(authRef)
		if authRef != "" {
			if err := r.checkSecretRefAt(ctx, authRef, "/auth_ref"); err != nil {
				return nil, err
			}
		}
		e.AuthRef = authRef
	}
	if v, ok := in["access_mode"]; ok {
		mode, _ := v.(string)
		if !validAccessMode(mode) {
			return nil, subValidation("access_mode must be managed|gateway|both", "/access_mode")
		}
		e.AccessMode = mode
	}
	if v, ok := in["status"]; ok {
		status, _ := v.(string)
		switch status {
		case "available", "unavailable", "misconfigured":
		default:
			return nil, subValidation("status must be available|unavailable|misconfigured", "/status")
		}
		e.Status = status
	}
	adapterImpl, err := buildAgentAdapter(e.AdapterName, e.Argv, r.agents.protocolVersionOrDefault())
	if err != nil {
		return nil, subValidation("adapter cannot be resolved: "+err.Error(), "/adapter")
	}
	e.Adapter = adapterImpl
	rawArgv, _ := json.Marshal(e.Argv)
	rawAllow, _ := json.Marshal(e.EnvAllow)
	rawBlock, _ := json.Marshal(e.EnvBlock)
	if _, err := r.DB.ExecContext(ctx, `
		UPDATE agent SET name = ?, adapter = ?, argv = ?, cwd = ?, env_allow = ?,
		                env_block = ?, auth_ref = ?, access_mode = ?, status = ?, updated_at = ?
		 WHERE id = ? AND workspace_id = ? AND environment_id = ?`,
		e.Name, e.AdapterName, string(rawArgv), e.CWD, string(rawAllow), string(rawBlock),
		e.AuthRef, e.AccessMode, e.Status, time.Now().UTC().Format(time.RFC3339),
		e.ID, env.WorkspaceID, env.EnvironmentID); err != nil {
		return nil, err
	}
	r.agents.add(e)
	return r.AgentGet(ctx, env, id)
}

// AgentDelete soft-deletes an agent only when no non-closed session references
// it. Hard deletion is impossible while agent_session rows keep the FK, so the
// row is tombstoned (deleted_at) and hidden from reads; the key can be revived
// by a later create.
func (r *Runtime) AgentDelete(ctx context.Context, env ports.EnvScope, id string) error {
	e, err := r.loadAgentEntry(ctx, env, id)
	if err != nil {
		return err
	}
	var active int
	if err := r.DB.QueryRowContext(ctx,
		`SELECT COUNT(*) FROM agent_session WHERE agent_id = ? AND status <> 'closed'`,
		id).Scan(&active); err != nil {
		return err
	}
	if active > 0 {
		return &ports.Error{Code: "conflict", Message: "agent has active sessions", HTTPStatus: http.StatusConflict}
	}
	now := time.Now().UTC().Format(time.RFC3339)
	if _, err := r.DB.ExecContext(ctx,
		`UPDATE agent SET deleted_at = ?, status = 'unavailable', updated_at = ?
		  WHERE id = ? AND workspace_id = ? AND environment_id = ?`,
		now, now, id, env.WorkspaceID, env.EnvironmentID); err != nil {
		return err
	}
	r.agents.remove(e)
	return nil
}

func (r *Runtime) loadAgentEntry(ctx context.Context, env ports.EnvScope, id string) (*agentEntry, error) {
	var e agentEntry
	var argv, allow, block string
	err := r.DB.QueryRowContext(ctx, `
		SELECT id, key, name, adapter, COALESCE(argv,'[]'), COALESCE(cwd,''),
		       COALESCE(env_allow,'[]'), COALESCE(env_block,'[]'), COALESCE(auth_ref,''),
		       access_mode, status
		  FROM agent WHERE id = ? AND workspace_id = ? AND environment_id = ?
		   AND deleted_at IS NULL`,
		id, env.WorkspaceID, env.EnvironmentID).Scan(
		&e.ID, &e.Key, &e.Name, &e.AdapterName, &argv, &e.CWD,
		&allow, &block, &e.AuthRef, &e.AccessMode, &e.Status)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ports.ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	_ = json.Unmarshal([]byte(argv), &e.Argv)
	_ = json.Unmarshal([]byte(allow), &e.EnvAllow)
	_ = json.Unmarshal([]byte(block), &e.EnvBlock)
	e.WorkspaceID, e.EnvironmentID = env.WorkspaceID, env.EnvironmentID
	return &e, nil
}

func stringField(in map[string]any, key string) string {
	v, _ := in[key].(string)
	return v
}

func optionalStringSlice(v any) ([]string, error) {
	if v == nil {
		return nil, nil
	}
	return stringSlice(v)
}

func validAccessMode(v string) bool { return v == "managed" || v == "gateway" || v == "both" }

func validAgentKey(v string) bool {
	for _, r := range v {
		if !(r == '-' || r == '_' || unicode.IsLetter(r) || unicode.IsDigit(r)) {
			return false
		}
	}
	return v != ""
}

func agentSlug(name string) string {
	var b strings.Builder
	lastDash := false
	for _, r := range strings.ToLower(name) {
		if unicode.IsLetter(r) || unicode.IsDigit(r) {
			b.WriteRune(r)
			lastDash = false
			continue
		}
		if !lastDash {
			b.WriteByte('-')
			lastDash = true
		}
	}
	return strings.Trim(b.String(), "-")
}
