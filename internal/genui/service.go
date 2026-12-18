package genui

import (
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"acpprod/internal/platform/db"
	"acpprod/internal/ports"
)

// Options configures the shared GenUI service.
type Options struct {
	Now          func() time.Time
	Authz        ports.Authorizer
	Registry     *Registry
	TrustedHosts []string
}

// Service owns the shared contract state: revisions, intents, confirmations
// and handoff tickets. All writes serialize on the single SQLite writer.
type Service struct {
	db    *db.DB
	now   func() time.Time
	authz ports.Authorizer
	reg   *Registry
	hosts []string
}

// New builds the service over the shared database handle.
func New(database *db.DB, opt Options) *Service {
	if opt.Now == nil {
		opt.Now = func() time.Time { return time.Now().UTC() }
	}
	if opt.Registry == nil {
		opt.Registry = NewRegistry()
	}
	hosts := opt.TrustedHosts
	if len(hosts) == 0 {
		hosts = []string{"webui", "console"}
	}
	return &Service{db: database, now: opt.Now, authz: opt.Authz, reg: opt.Registry, hosts: hosts}
}

func nowRFC(t time.Time) string { return t.UTC().Format(time.RFC3339) }

func newID(prefix string) string {
	var b [8]byte
	if _, err := rand.Read(b[:]); err != nil {
		return prefix + "fallback"
	}
	return prefix + hex.EncodeToString(b[:])
}

// PrincipalKey is the identity partition used for scopes and handoff tickets.
func PrincipalKey(p ports.Principal) string {
	return p.Kind + ":" + p.WorkspaceID + ":" + p.EnvironmentID + ":" + p.SessionID
}

// Contract is the client-facing trusted registry view.
func (s *Service) Contract() map[string]any { return s.reg.Contract() }

// Templates is the built-in template list both clients load.
func (s *Service) Templates() map[string]any {
	return map[string]any{"templates": Templates()}
}

// GetWorkbench returns the current published revision for a workbench.
func (s *Service) GetWorkbench(ctx context.Context, env ports.EnvScope, workbench string) (map[string]any, error) {
	if !identRe.MatchString(workbench) {
		return nil, validationFailed("workbench name is invalid", "/workbench")
	}
	var (
		rev       int64
		defJSON   string
		planJSON  string
		digest    string
		updatedBy string
		updatedAt string
	)
	err := s.db.QueryRowContext(ctx, `
		SELECT revision, definition_json, plan_json, digest, updated_by, updated_at
		  FROM genui_workbench WHERE workspace_id=? AND environment_id=? AND workbench=?`,
		env.WorkspaceID, env.EnvironmentID, workbench).Scan(&rev, &defJSON, &planJSON, &digest, &updatedBy, &updatedAt)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, &ports.Error{Code: "not_found", Message: "workbench " + workbench + " has no published revision", HTTPStatus: 404}
	}
	if err != nil {
		return nil, err
	}
	var plan Plan
	if err := json.Unmarshal([]byte(planJSON), &plan); err != nil {
		return nil, err
	}
	var def any
	_ = json.Unmarshal([]byte(defJSON), &def)
	return map[string]any{
		"workbench":  workbench,
		"revision":   rev,
		"digest":     digest,
		"definition": def,
		"plan":       plan,
		"updated_by": updatedBy,
		"updated_at": updatedAt,
	}, nil
}

// Publish compiles and atomically publishes a definition at base+1. A stale
// base loses the race with a conflict and leaves the stored revision untouched.
func (s *Service) Publish(ctx context.Context, env ports.EnvScope, operator, workbench string, body map[string]any) (map[string]any, error) {
	if !identRe.MatchString(workbench) {
		return nil, validationFailed("workbench name is invalid", "/workbench")
	}
	base, _ := asInt(body["base"])
	if _, has := body["base"]; !has {
		return nil, validationFailed("base revision is required", "/base")
	}
	var defRaw []byte
	if tpl, ok := body["template"].(string); ok && tpl != "" {
		t, ok := TemplateByID(tpl)
		if !ok {
			return nil, validationFailed("unknown template "+tpl, "/template")
		}
		defRaw, _ = json.Marshal(t.Definition)
	} else if def, ok := body["definition"]; ok {
		var err error
		defRaw, err = json.Marshal(def)
		if err != nil {
			return nil, validationFailed("definition is not JSON-serializable", "/definition")
		}
	} else {
		return nil, validationFailed("definition or template is required", "/definition")
	}
	plan, ferrs := Compile(defRaw, s.reg, s.reg.Limits)
	if len(ferrs) > 0 {
		return nil, &ports.Error{
			Code: "validation_failed", HTTPStatus: 422,
			Message:  fmt.Sprintf("definition failed validation: %s %s", ferrs[0].Pointer, ferrs[0].Message),
			Pointers: pointers(ferrs),
		}
	}
	var def Definition
	_ = json.Unmarshal(defRaw, &def)
	if def.Base != 0 && def.Base != base {
		return nil, &ports.Error{Code: "validation_failed", HTTPStatus: 422,
			Message: fmt.Sprintf("definition.base %d does not match request base %d", def.Base, base), Pointers: []string{"/definition/base"}}
	}
	now := nowRFC(s.now())
	planJSON, _ := json.Marshal(plan)
	var out map[string]any
	err := s.db.Do(ctx, func(tx *sql.Tx) error {
		var current int64
		var curDef, curDigest string
		err := tx.QueryRowContext(ctx, `
			SELECT revision, COALESCE(definition_json,''), COALESCE(digest,'') FROM genui_workbench WHERE workspace_id=? AND environment_id=? AND workbench=?`,
			env.WorkspaceID, env.EnvironmentID, workbench).Scan(&current, &curDef, &curDigest)
		if err != nil && !errors.Is(err, sql.ErrNoRows) {
			return err
		}
		if base != current {
			return &RevisionConflict{
				Base: base, CurrentRevision: current, CurrentDigest: curDigest,
				Diff: DiffDefinitions([]byte(curDef), defRaw), Message: conflictMessage(base, current),
			}
		}
		next := current + 1
		plan.Generation = next
		planJSON, _ = json.Marshal(plan)
		if _, err := tx.ExecContext(ctx, `
			INSERT INTO genui_revision(workspace_id, environment_id, workbench, revision, definition_json, digest, parent_revision, schema_version, operator, created_at)
			VALUES (?,?,?,?,?,?,?,?,?,?)`,
			env.WorkspaceID, env.EnvironmentID, workbench, next, string(defRaw), plan.Digest, current, plan.Schema, operator, now); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `
			INSERT INTO genui_workbench(workspace_id, environment_id, workbench, revision, definition_json, plan_json, digest, updated_by, updated_at)
			VALUES (?,?,?,?,?,?,?,?,?)
			ON CONFLICT(workspace_id, environment_id, workbench) DO UPDATE SET
			  revision=excluded.revision, definition_json=excluded.definition_json, plan_json=excluded.plan_json,
			  digest=excluded.digest, updated_by=excluded.updated_by, updated_at=excluded.updated_at`,
			env.WorkspaceID, env.EnvironmentID, workbench, next, string(defRaw), string(planJSON), plan.Digest, operator, now); err != nil {
			return err
		}
		out = map[string]any{"workbench": workbench, "revision": next, "digest": plan.Digest, "plan": plan}
		return nil
	})
	if err != nil {
		return nil, err
	}
	s.audit(ctx, env.WorkspaceID, env.EnvironmentID, operator, "genui.workbench.publish", workbench,
		fmt.Sprintf("revision=%v", out["revision"]), map[string]any{"digest": plan.Digest, "base": base})
	return out, nil
}

// Rollback re-publishes a historical definition as a new revision after
// recompiling it; historical revision numbers are never reused.
func (s *Service) Rollback(ctx context.Context, env ports.EnvScope, operator, workbench string, body map[string]any) (map[string]any, error) {
	to, ok := asInt(body["to_revision"])
	if !ok || to < 1 {
		return nil, validationFailed("to_revision must be a positive integer", "/to_revision")
	}
	var defJSON string
	err := s.db.QueryRowContext(ctx, `
		SELECT definition_json FROM genui_revision
		 WHERE workspace_id=? AND environment_id=? AND workbench=? AND revision=?`,
		env.WorkspaceID, env.EnvironmentID, workbench, to).Scan(&defJSON)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, &ports.Error{Code: "not_found", Message: fmt.Sprintf("revision %d not found", to), HTTPStatus: 404}
	}
	if err != nil {
		return nil, err
	}
	var def any
	if err := json.Unmarshal([]byte(defJSON), &def); err != nil {
		return nil, err
	}
	cur, err := s.currentRevision(ctx, env, workbench)
	if err != nil {
		return nil, err
	}
	out, err := s.Publish(ctx, env, operator, workbench, map[string]any{"base": cur, "definition": def})
	if err != nil {
		return nil, err
	}
	s.audit(ctx, env.WorkspaceID, env.EnvironmentID, operator, "genui.workbench.rollback", workbench,
		fmt.Sprintf("revision=%v", out["revision"]), map[string]any{"to_revision": to})
	return out, nil
}

func (s *Service) currentRevision(ctx context.Context, env ports.EnvScope, workbench string) (int64, error) {
	var cur int64
	err := s.db.QueryRowContext(ctx, `
		SELECT revision FROM genui_workbench WHERE workspace_id=? AND environment_id=? AND workbench=?`,
		env.WorkspaceID, env.EnvironmentID, workbench).Scan(&cur)
	if errors.Is(err, sql.ErrNoRows) {
		return 0, nil
	}
	return cur, err
}

func pointers(errs []FieldError) []string {
	out := make([]string, 0, len(errs))
	for _, e := range errs {
		out = append(out, e.Pointer)
	}
	return out
}

func validationFailed(msg, ptr string) *ports.Error {
	var ptrs []string
	if ptr != "" {
		ptrs = []string{ptr}
	}
	return &ports.Error{Code: "validation_failed", Message: msg, HTTPStatus: 422, Pointers: ptrs}
}
