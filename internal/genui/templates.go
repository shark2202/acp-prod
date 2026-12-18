package genui

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"

	"acpprod/internal/ports"
)

// TemplateFormat identifies an exported team template (structure + symbol
// references only; never business data, credentials or tenant identifiers).
const TemplateFormat = "acp-genui-template"

// RebindReport lists what an import downgraded because the receiver's
// principal lacks the required scope for the exported symbol.
type RebindReport struct {
	DroppedActions  []string `json:"dropped_actions"`
	DroppedQueries  []string `json:"dropped_queries"`
	DowngradedNodes []string `json:"downgraded_nodes"`
}

func hasScope(scopes []string, want string) bool {
	if want == "" {
		return true
	}
	for _, s := range scopes {
		switch {
		case s == "*", s == "admin:*", s == want:
			return true
		case strings.HasSuffix(s, ":*"):
			if strings.HasPrefix(want, strings.TrimSuffix(s, "*")) {
				return true
			}
		}
	}
	return false
}

// RebindForScopes deep-copies a definition and downgrades every symbol the
// receiver is not permitted to use: unpermitted actions/queries are removed and
// the nodes that referenced them become read-only text hints. It never widens a
// scope and never changes symbol semantics for the permitted subset.
func RebindForScopes(def Definition, scopes []string, reg *Registry) (Definition, RebindReport) {
	if reg == nil {
		reg = NewRegistry()
	}
	raw, _ := json.Marshal(def)
	var out Definition
	_ = json.Unmarshal(raw, &out)
	out.Base = 0
	report := RebindReport{DroppedActions: []string{}, DroppedQueries: []string{}, DowngradedNodes: []string{}}

	keptActions := map[string]bool{}
	for name, act := range out.Actions {
		spec, ok := reg.Action(act.Kind)
		if !ok {
			// Unknown symbol: keep so Compile reports an explicit dangling/unknown error.
			keptActions[name] = true
			continue
		}
		if spec.Scope != "" && !hasScope(scopes, spec.Scope) {
			report.DroppedActions = append(report.DroppedActions, name)
			continue
		}
		keptActions[name] = true
	}
	for name := range out.Actions {
		if !keptActions[name] {
			delete(out.Actions, name)
		}
	}

	keptQueries := map[string]bool{}
	for binding, registered := range out.Queries {
		spec, ok := reg.Queries[registered]
		if !ok {
			keptQueries[binding] = true
			continue
		}
		if spec.Scope != "" && !hasScope(scopes, spec.Scope) {
			report.DroppedQueries = append(report.DroppedQueries, binding)
			continue
		}
		keptQueries[binding] = true
	}
	for binding := range out.Queries {
		if !keptQueries[binding] {
			delete(out.Queries, binding)
		}
	}

	for _, name := range SortedKeys(out.Nodes) {
		nd := out.Nodes[name]
		if nd.Query != "" {
			if _, exists := def.Queries[nd.Query]; exists && !keptQueries[nd.Query] {
				out.Nodes[name] = Node{Kind: "Text", Text: "(无权限查看该数据)"}
				report.DowngradedNodes = append(report.DowngradedNodes, name)
				continue
			}
		}
		if nd.Action != "" {
			if _, exists := def.Actions[nd.Action]; exists && !keptActions[nd.Action] {
				out.Nodes[name] = Node{Kind: "Text", Text: "(无权限执行该动作)"}
				report.DowngradedNodes = append(report.DowngradedNodes, name)
			}
		}
	}
	return out, report
}

// ExportTemplate returns the shareable template for one workbench: only the
// structural definition and its symbol references (schema/theme/home/navigation/
// pages/nodes/queries/actions). It carries no revision/operator/timestamp,
// tenant or workspace identifier, business result, credential, ticket or audit.
func (s *Service) ExportTemplate(ctx context.Context, env ports.EnvScope, workbench string) (map[string]any, error) {
	if !identRe.MatchString(workbench) {
		return nil, invalidRequest("workbench name is invalid", "/workbench")
	}
	var defJSON, digest string
	err := s.db.QueryRowContext(ctx, `
		SELECT definition_json, digest FROM genui_workbench WHERE workspace_id=? AND environment_id=? AND workbench=?`,
		env.WorkspaceID, env.EnvironmentID, workbench).Scan(&defJSON, &digest)
	if err != nil {
		if strings.Contains(err.Error(), "no rows") {
			return nil, &ports.Error{Code: "not_found", Message: "workbench " + workbench + " has no published revision", HTTPStatus: 404}
		}
		return nil, err
	}
	var def Definition
	if err := json.Unmarshal([]byte(defJSON), &def); err != nil {
		return nil, err
	}
	def.Base = 0
	s.audit(ctx, env.WorkspaceID, env.EnvironmentID, "api_key", "genui.template.export", workbench, "exported", nil)
	return map[string]any{
		"format":     TemplateFormat,
		"schema":     def.Schema,
		"digest":     digest,
		"definition": def,
	}, nil
}

// ImportTemplate rebinds an exported template to the importing principal's
// scopes and publishes it as a new revision in the receiver's own scope. It
// uses the same optimistic base check as Publish: a stale base returns a 409
// RevisionConflict with current revision and field-level diff (no silent
// overwrite), and a definition that fails to compile after rebinding is
// rejected atomically with no partial publish.
func (s *Service) ImportTemplate(ctx context.Context, p ports.Principal, workbench string, body map[string]any) (map[string]any, error) {
	if !identRe.MatchString(workbench) {
		return nil, invalidRequest("workbench name is invalid", "/workbench")
	}
	base, hasBase := asInt(body["base"])
	if !hasBase || base < 0 {
		return nil, invalidRequest("base revision is required", "/base")
	}
	var tpl map[string]any
	if t, ok := body["template"].(map[string]any); ok {
		tpl = t
	} else if _, ok := body["definition"]; ok {
		tpl = map[string]any{"definition": body["definition"]}
	}
	if tpl == nil {
		return nil, invalidRequest("template or definition is required", "/template")
	}
	if f, has := tpl["format"]; has && f != TemplateFormat {
		return nil, &ports.Error{Code: "validation_failed", HTTPStatus: 422,
			Message: fmt.Sprintf("unsupported template format %q", fmt.Sprint(f)), Pointers: []string{"/template/format"}}
	}
	rawDef, err := json.Marshal(tpl["definition"])
	if err != nil || tpl["definition"] == nil {
		return nil, invalidRequest("template.definition is required", "/template/definition")
	}
	var def Definition
	if err := json.Unmarshal(rawDef, &def); err != nil {
		return nil, &ports.Error{Code: "validation_failed", HTTPStatus: 422,
			Message: "template definition is invalid: " + err.Error(), Pointers: []string{"/template/definition"}}
	}
	def.Base = 0
	// Compile the exported definition as-is first so unknown symbols / broken
	// structures fail with explicit field errors instead of being half-imported.
	if _, ferrs := Compile(rawDef, s.reg, s.reg.Limits); len(ferrs) > 0 {
		return nil, &ports.Error{Code: "validation_failed", HTTPStatus: 422,
			Message:  fmt.Sprintf("template failed validation: %s %s", ferrs[0].Pointer, ferrs[0].Message),
			Pointers: pointers(ferrs)}
	}
	rebound, report := RebindForScopes(def, p.Scopes, s.reg)
	out, err := s.Publish(ctx, envOf(p), PrincipalKey(p), workbench, map[string]any{"base": base, "definition": rebound})
	if err != nil {
		s.auditReject(ctx, p, "genui.template.import", workbench, err)
		return nil, err
	}
	out["rebound"] = report
	s.audit(ctx, p.WorkspaceID, p.EnvironmentID, PrincipalKey(p), "genui.template.import", workbench,
		fmt.Sprintf("revision=%v", out["revision"]), map[string]any{"rebound": report, "base": base})
	return out, nil
}

func envOf(p ports.Principal) ports.EnvScope {
	return ports.EnvScope{WorkspaceID: p.WorkspaceID, EnvironmentID: p.EnvironmentID}
}
