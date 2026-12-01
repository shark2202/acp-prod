package webhookmatcher

import (
	"context"
	"database/sql"
	"encoding/json"
	"strconv"
	"strings"

	"acpprod/internal/ports"
)

// webhookTrigger is the minimal trigger row the matcher and injector need.
type webhookTrigger struct {
	ID             string
	WorkspaceID    string
	EnvironmentID  string
	Name           string
	Key            string
	Target         string
	PromptTemplate string
	PayloadMode    string
	Schedule       string
}

// webhookFilter is the stored form of trigger.webhook_filter.
type webhookFilter struct {
	Endpoint   string `json:"endpoint"`
	EndpointID string `json:"endpoint_id"`
	Method     string `json:"method"`
	Conditions []struct {
		Path   string `json:"path"`
		Equals any    `json:"equals"`
	} `json:"conditions"`
}

// Match implements ports.WebhookMatcher: it selects the enabled webhook triggers
// whose endpoint+method+JSONPath conditions all match the delivery's body.
func (ing *Ingress) Match(ctx context.Context, env ports.EnvScope, d ports.WebhookDelivery) ([]ports.TriggerRef, error) {
	ep, err := ing.endpointByID(ctx, d.EndpointID)
	if err != nil {
		return nil, err
	}
	var body any
	if len(d.Body) > 0 {
		_ = json.Unmarshal(d.Body, &body)
	}
	rows, err := ing.matchTriggers(ctx, env, ep, d.Method, body)
	if err != nil {
		return nil, err
	}
	out := make([]ports.TriggerRef, 0, len(rows))
	for _, r := range rows {
		out = append(out, ports.TriggerRef{TriggerID: r.ID})
	}
	return out, nil
}

func (ing *Ingress) matchTriggers(ctx context.Context, env ports.EnvScope, ep endpointRow, method string, body any) ([]webhookTrigger, error) {
	rows, err := ing.db.QueryContext(ctx, `
		SELECT id, workspace_id, environment_id, name, key, target,
		       prompt_template, payload_mode, schedule, webhook_filter
		  FROM trigger
		 WHERE workspace_id = ? AND environment_id = ?
		   AND type = 'webhook' AND enabled = 1 AND completed = 0
		 ORDER BY created_at ASC`,
		env.WorkspaceID, env.EnvironmentID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []webhookTrigger
	seen := map[string]bool{}
	for rows.Next() {
		var (
			r                                        webhookTrigger
			name, target, tmpl, pm, schedule, filter sql.NullString
		)
		if err := rows.Scan(&r.ID, &r.WorkspaceID, &r.EnvironmentID, &name, &r.Key,
			&target, &tmpl, &pm, &schedule, &filter); err != nil {
			return nil, err
		}
		if seen[r.ID] {
			continue
		}
		var f webhookFilter
		if filter.Valid && filter.String != "" {
			if err := json.Unmarshal([]byte(filter.String), &f); err != nil {
				continue
			}
		}
		if !filterMatches(f, ep, method, body) {
			continue
		}
		r.Name = name.String
		r.Target = target.String
		r.PromptTemplate = tmpl.String
		r.PayloadMode = pm.String
		r.Schedule = schedule.String
		seen[r.ID] = true
		out = append(out, r)
	}
	return out, rows.Err()
}

// filterMatches applies endpoint + method + all conditions (AND). An empty
// method matches any method.
func filterMatches(f webhookFilter, ep endpointRow, method string, body any) bool {
	// `endpoint` is the resource key in config, but API examples also use the
	// public endpoint_key / id; accept any of the endpoint's identifiers.
	if f.Endpoint != "" && f.Endpoint != ep.Key && f.Endpoint != ep.EndpointKey && f.Endpoint != ep.ID {
		return false
	}
	if f.EndpointID != "" && f.EndpointID != ep.ID && f.EndpointID != ep.EndpointKey {
		return false
	}
	if f.Method != "" && !strings.EqualFold(f.Method, method) {
		return false
	}
	for _, c := range f.Conditions {
		got, ok := jsonPathGet(body, c.Path)
		if !ok || !valuesEqual(got, c.Equals) {
			return false
		}
	}
	return true
}

// jsonPathGet resolves the supported JSONPath subset: $, .key and [index].
func jsonPathGet(root any, path string) (any, bool) {
	if !strings.HasPrefix(path, "$") {
		return nil, false
	}
	rest := path[1:]
	cur := root
	for len(rest) > 0 {
		switch rest[0] {
		case '.':
			rest = rest[1:]
			end := 0
			for end < len(rest) && rest[end] != '.' && rest[end] != '[' {
				end++
			}
			key := rest[:end]
			rest = rest[end:]
			m, ok := cur.(map[string]any)
			if !ok {
				return nil, false
			}
			cur, ok = m[key]
			if !ok {
				return nil, false
			}
		case '[':
			end := strings.IndexByte(rest, ']')
			if end < 0 {
				return nil, false
			}
			raw := strings.Trim(rest[1:end], `"' `)
			rest = rest[end+1:]
			arr, ok := cur.([]any)
			if !ok {
				return nil, false
			}
			idx, err := strconv.Atoi(raw)
			if err != nil || idx < 0 || idx >= len(arr) {
				return nil, false
			}
			cur = arr[idx]
		default:
			return nil, false
		}
	}
	return cur, true
}

func valuesEqual(a, b any) bool {
	if af, ok := toFloat(a); ok {
		if bf, ok := toFloat(b); ok {
			return af == bf
		}
	}
	ra, errA := json.Marshal(a)
	rb, errB := json.Marshal(b)
	if errA == nil && errB == nil {
		return string(ra) == string(rb)
	}
	return false
}

func toFloat(v any) (float64, bool) {
	switch n := v.(type) {
	case float64:
		return n, true
	case float32:
		return float64(n), true
	case int:
		return float64(n), true
	case int64:
		return float64(n), true
	case json.Number:
		f, err := n.Float64()
		return f, err == nil
	}
	return 0, false
}
