package genui

import "sort"

// FieldSpec describes one validated argument or node field.
type FieldSpec struct {
	Type     string   `json:"type"`
	Required bool     `json:"required,omitempty"`
	MaxLen   int      `json:"max_len,omitempty"`
	Min      int      `json:"min,omitempty"`
	Max      int      `json:"max,omitempty"`
	Enum     []string `json:"enum,omitempty"`
}

// ComponentSpec is a trusted node kind and its allowed fields.
type ComponentSpec struct {
	Kind        string               `json:"kind"`
	Container   bool                 `json:"container,omitempty"`
	NeedsQuery  bool                 `json:"needs_query,omitempty"`
	NeedsAction bool                 `json:"needs_action,omitempty"`
	Fields      map[string]FieldSpec `json:"fields,omitempty"`
}

// QuerySpec is a registered read-only data binding. Scope is the caller scope
// required to bind/read it; a template import by a principal without the scope
// downgrades the binding instead of widening permissions.
type QuerySpec struct {
	Name   string               `json:"name"`
	Scope  string               `json:"scope,omitempty"`
	Args   map[string]FieldSpec `json:"args,omitempty"`
	Fields []string             `json:"fields,omitempty"`
	Unit   string               `json:"unit,omitempty"`
}

// ActionSpec is a registered action. Local actions only change the view; the
// rest are business operations that require a scope and server-side authorization.
type ActionSpec struct {
	Name         string               `json:"name"`
	Local        bool                 `json:"local,omitempty"`
	Risky        bool                 `json:"risky,omitempty"`
	Scope        string               `json:"scope,omitempty"`
	ResourceKind string               `json:"resource_kind,omitempty"`
	BindArgs     map[string]FieldSpec `json:"bind_args,omitempty"`
	SubmitArgs   map[string]FieldSpec `json:"submit_args,omitempty"`
	Description  string               `json:"description,omitempty"`
}

// Limits bounds a definition and its expansion.
type Limits struct {
	MaxBytes         int `json:"max_bytes"`
	MaxNodes         int `json:"max_nodes"`
	MaxDepth         int `json:"max_depth"`
	MaxInstances     int `json:"max_instances"`
	MaxSubscriptions int `json:"max_subscriptions"`
}

// DefaultLimits is the compile budget.
func DefaultLimits() Limits {
	return Limits{MaxBytes: 32768, MaxNodes: 64, MaxDepth: 8, MaxInstances: 96, MaxSubscriptions: 16}
}

// Registry is the trusted symbol table. Definitions may only reference symbols
// declared here.
type Registry struct {
	SchemaVersions []int                    `json:"schema_versions"`
	Themes         []string                 `json:"themes"`
	Limits         Limits                   `json:"limits"`
	Kinds          map[string]ComponentSpec `json:"kinds"`
	OpenUIKinds    map[string]ComponentSpec `json:"openui_kinds"`
	Queries        map[string]QuerySpec     `json:"queries"`
	Actions        map[string]ActionSpec    `json:"actions"`
}

func strField(required bool, maxLen int) FieldSpec {
	return FieldSpec{Type: "string", Required: required, MaxLen: maxLen}
}

// NewRegistry builds the v1 trusted registry. Every symbol here has a real
// executor in the headless service; nothing is declared without an implementation.
func NewRegistry() *Registry {
	return &Registry{
		SchemaVersions: []int{SchemaVersion},
		Themes:         []string{"default", "compact", "high-contrast", "mono"},
		Limits:         DefaultLimits(),
		Kinds: map[string]ComponentSpec{
			"Grid": {
				Kind: "Grid", Container: true,
				Fields: map[string]FieldSpec{
					"kind": strField(true, 32), "columns": {Type: "columns"}, "children": {Type: "children"},
				},
			},
			"Section": {
				Kind: "Section", Container: true,
				Fields: map[string]FieldSpec{
					"kind": strField(true, 32), "title": strField(true, 120), "children": {Type: "children"},
				},
			},
			"Metric": {
				Kind: "Metric", NeedsQuery: true,
				Fields: map[string]FieldSpec{
					"kind": strField(true, 32), "label": strField(true, 120), "query": strField(true, 64), "unit": strField(false, 16),
				},
			},
			"Table": {
				Kind: "Table", NeedsQuery: true,
				Fields: map[string]FieldSpec{
					"kind": strField(true, 32), "title": strField(false, 120), "query": strField(true, 64), "columns": {Type: "table_columns"},
				},
			},
			"List": {
				Kind: "List", NeedsQuery: true,
				Fields: map[string]FieldSpec{
					"kind": strField(true, 32), "title": strField(false, 120), "query": strField(true, 64),
					"primary": strField(true, 64), "secondary": strField(false, 64),
				},
			},
			"KeyValue": {
				Kind: "KeyValue", NeedsQuery: true,
				Fields: map[string]FieldSpec{
					"kind": strField(true, 32), "title": strField(false, 120), "query": strField(true, 64),
				},
			},
			"Chart": {
				Kind: "Chart", NeedsQuery: true,
				Fields: map[string]FieldSpec{
					"kind": strField(true, 32), "title": strField(true, 120), "query": strField(true, 64),
					"unit": strField(true, 16), "group": strField(false, 64),
				},
			},
			"Text": {
				Kind: "Text",
				Fields: map[string]FieldSpec{
					"kind": strField(true, 32), "text": strField(true, 500),
				},
			},
			"Button": {
				Kind: "Button", NeedsAction: true,
				Fields: map[string]FieldSpec{
					"kind": strField(true, 32), "label": strField(true, 120), "action": strField(true, 64),
				},
			},
			"OpenUI": {
				Kind: "OpenUI",
				Fields: map[string]FieldSpec{
					"kind": strField(true, 32), "content": strField(true, 4096),
				},
			},
		},
		OpenUIKinds: map[string]ComponentSpec{
			"Card": {Kind: "Card", Container: true, Fields: map[string]FieldSpec{"title": strField(true, 120)}},
			"Text": {Kind: "Text", Fields: map[string]FieldSpec{"text": strField(true, 500)}},
			"Badge": {
				Kind: "Badge",
				Fields: map[string]FieldSpec{
					"text": strField(true, 64),
					"tone": {Type: "enum", Enum: []string{"neutral", "info", "warning", "danger", "success"}},
				},
			},
			"Divider": {Kind: "Divider", Fields: map[string]FieldSpec{}},
		},
		Queries: map[string]QuerySpec{
			"sessions.page": {
				Scope: "sessions:read", Name: "sessions.page", Fields: []string{"id", "status", "agent_id", "name", "updated_at"},
				Args: map[string]FieldSpec{"limit": {Type: "int", Min: 1, Max: 100}},
			},
			"approvals.pendingCount": {Scope: "approvals:read", Name: "approvals.pendingCount", Unit: "条"},
			"approvals.pending": {
				Scope: "approvals:read", Name: "approvals.pending", Fields: []string{"id", "session_id", "kind", "status", "version", "expires_at", "created_at"},
				Args: map[string]FieldSpec{"limit": {Type: "int", Min: 1, Max: 100}},
			},
			"escalations.open": {
				Scope: "supervision:read", Name: "escalations.open", Fields: []string{"id", "session_id", "kind", "status", "reason", "created_at"},
				Args: map[string]FieldSpec{"limit": {Type: "int", Min: 1, Max: 100}},
			},
			"escalations.openCount": {Scope: "supervision:read", Name: "escalations.openCount", Unit: "条"},
			"turns.recent": {
				Scope: "sessions:read", Name: "turns.recent", Fields: []string{"id", "session_id", "status", "updated_at"},
				Args: map[string]FieldSpec{"session_id": strField(true, 128), "limit": {Type: "int", Min: 1, Max: 100}},
			},
			"turns.failed": {
				Scope: "sessions:read", Name: "turns.failed", Fields: []string{"id", "session_id", "status", "error", "updated_at"},
				Args: map[string]FieldSpec{"limit": {Type: "int", Min: 1, Max: 100}},
			},
			"turns.failedCount": {Scope: "sessions:read", Name: "turns.failedCount", Unit: "条"},
			"agents.list": {
				Scope: "sessions:read", Name: "agents.list", Fields: []string{"id", "key", "status"},
				Args: map[string]FieldSpec{"limit": {Type: "int", Min: 1, Max: 100}},
			},
		},
		Actions: map[string]ActionSpec{
			"navigate": {
				Name: "navigate", Local: true,
				BindArgs: map[string]FieldSpec{"page": strField(true, 64)},
			},
			"refresh": {
				Name: "refresh", Local: true,
				BindArgs: map[string]FieldSpec{},
			},
			"approval.decide": {
				Name: "approval.decide", Risky: true, Scope: "approvals:write", ResourceKind: "approval",
				BindArgs: map[string]FieldSpec{
					"decision": {Type: "enum", Required: true, Enum: []string{"approve", "deny"}},
				},
				SubmitArgs: map[string]FieldSpec{
					"approval_id": strField(true, 128),
					"decision":    {Type: "enum", Required: true, Enum: []string{"approve", "deny"}},
				},
				Description: "Approve or deny a pending approval; requires explicit confirmation bound to the intent.",
			},
		},
	}
}

// Query returns the spec for a registered query name.
func (r *Registry) Query(name string) (QuerySpec, bool) {
	q, ok := r.Queries[name]
	return q, ok
}

// Action returns the spec for a registered action name.
func (r *Registry) Action(name string) (ActionSpec, bool) {
	a, ok := r.Actions[name]
	return a, ok
}

// Contract is the client-facing registry view.
func (r *Registry) Contract() map[string]any {
	kinds := make([]string, 0, len(r.Kinds))
	for k := range r.Kinds {
		kinds = append(kinds, k)
	}
	sort.Strings(kinds)
	openui := make([]string, 0, len(r.OpenUIKinds))
	for k := range r.OpenUIKinds {
		openui = append(openui, k)
	}
	sort.Strings(openui)
	queries := make([]string, 0, len(r.Queries))
	for k := range r.Queries {
		queries = append(queries, k)
	}
	sort.Strings(queries)
	actions := make([]string, 0, len(r.Actions))
	for k := range r.Actions {
		actions = append(actions, k)
	}
	sort.Strings(actions)
	return map[string]any{
		"schema_versions": r.SchemaVersions,
		"themes":          r.Themes,
		"limits":          r.Limits,
		"kinds":           kinds,
		"openui_kinds":    openui,
		"queries":         queries,
		"actions":         actions,
	}
}

// Template is one built-in workbench definition both clients can load.
type Template struct {
	ID         string     `json:"id"`
	Title      string     `json:"title"`
	Definition Definition `json:"definition"`
}

// Templates returns the two built-in definitions required by TU01.
func Templates() []Template {
	return []Template{
		{ID: "sessions-approvals", Title: "会话与审批", Definition: sessionsApprovalsTemplate()},
		{ID: "incident-triage", Title: "异常排查", Definition: incidentTriageTemplate()},
	}
}

// TemplateByID looks up a built-in template.
func TemplateByID(id string) (Template, bool) {
	for _, t := range Templates() {
		if t.ID == id {
			return t, true
		}
	}
	return Template{}, false
}

func sessionsApprovalsTemplate() Definition {
	return Definition{
		Schema: SchemaVersion,
		Theme:  "default",
		Home:   "sessions",
		Navigation: Navigation{
			Placement: "top",
			Items:     []string{"sessions", "approvals", "escalations"},
		},
		Pages: map[string]Page{
			"sessions":    {Root: "sessions-page"},
			"approvals":   {Root: "approvals-page"},
			"escalations": {Root: "escalations-page"},
		},
		Nodes: map[string]Node{
			"sessions-page":  {Kind: "Section", Title: "会话", Children: []string{"sessions-list", "sessions-hint"}},
			"sessions-list":  {Kind: "List", Title: "会话列表", Query: "sessions", Primary: "id", Secondary: "status"},
			"sessions-hint":  {Kind: "Text", Text: "动作走可信 CLI：acp approvals decide --id ID --file body.json"},
			"approvals-page": {Kind: "Section", Title: "待决审批", Children: []string{"pending-metric", "approvals-table"}},
			"pending-metric": {Kind: "Metric", Label: "待决审批", Query: "pendingCount", Unit: "条"},
			"approvals-table": {Kind: "Table", Title: "审批列表", Query: "pendingApprovals",
				Columns: mustRaw(`[{"key":"id","label":"ID"},{"key":"kind","label":"类型"},{"key":"expires_at","label":"到期"}]`)},
			"escalations-page": {Kind: "Section", Title: "开放升级", Children: []string{"escalations-list"}},
			"escalations-list": {Kind: "List", Title: "升级列表", Query: "openEscalations", Primary: "id", Secondary: "reason"},
		},
		Queries: map[string]string{
			"sessions":         "sessions.page",
			"pendingCount":     "approvals.pendingCount",
			"pendingApprovals": "approvals.pending",
			"openEscalations":  "escalations.open",
		},
		Actions: map[string]ActionDef{
			"showSessions":    {Kind: "navigate", Page: "sessions"},
			"showApprovals":   {Kind: "navigate", Page: "approvals"},
			"showEscalations": {Kind: "navigate", Page: "escalations"},
			"approve":         {Kind: "approval.decide", Params: map[string]any{"decision": "approve"}},
			"deny":            {Kind: "approval.decide", Params: map[string]any{"decision": "deny"}},
		},
	}
}

func incidentTriageTemplate() Definition {
	return Definition{
		Schema: SchemaVersion,
		Theme:  "compact",
		Home:   "attention",
		Navigation: Navigation{
			Placement: "top",
			Items:     []string{"attention", "escalations", "failed"},
		},
		Pages: map[string]Page{
			"attention":   {Root: "attention-section"},
			"escalations": {Root: "esc-section"},
			"failed":      {Root: "failed-section"},
		},
		Nodes: map[string]Node{
			"attention-section": {Kind: "Section", Title: "需要关注", Children: []string{"attention-grid", "attention-hint"}},
			"attention-grid":    {Kind: "Grid", Columns: mustRaw(`{"wide":3,"narrow":1}`), Children: []string{"m-pending", "m-escalations", "m-failed"}},
			"m-pending":         {Kind: "Metric", Label: "待决审批", Query: "pendingCount", Unit: "条"},
			"m-escalations":     {Kind: "Metric", Label: "开放升级", Query: "escalationCount", Unit: "条"},
			"m-failed":          {Kind: "Metric", Label: "失败回合", Query: "failedCount", Unit: "条"},
			"attention-hint":    {Kind: "Text", Text: "数字键切换分区，j/k 选择条目，回车查看详情，q 退出。"},
			"esc-section":       {Kind: "Section", Title: "异常升级", Children: []string{"esc-chart", "esc-list"}},
			"esc-chart":         {Kind: "Chart", Title: "会话按状态", Query: "sessions", Unit: "个", Group: "status"},
			"esc-list":          {Kind: "List", Title: "升级列表", Query: "openEscalations", Primary: "id", Secondary: "reason"},
			"failed-section":    {Kind: "Section", Title: "失败回合", Children: []string{"failed-list", "failed-openui"}},
			"failed-list": {Kind: "Table", Title: "失败回合列表", Query: "failedTurns",
				Columns: mustRaw(`[{"key":"id","label":"回合"},{"key":"session_id","label":"会话"},{"key":"error","label":"错误"}]`)},
			"failed-openui": {Kind: "OpenUI", Content: `Card(title: "排障建议") { Text(text: "先看失败回合的 error 字段；需要回复升级时走可信 CLI。") }`},
		},
		Queries: map[string]string{
			"pendingCount":    "approvals.pendingCount",
			"escalationCount": "escalations.openCount",
			"failedCount":     "turns.failedCount",
			"openEscalations": "escalations.open",
			"failedTurns":     "turns.failed",
			"sessions":        "sessions.page",
		},
		Actions: map[string]ActionDef{
			"showAttention":   {Kind: "navigate", Page: "attention"},
			"showEscalations": {Kind: "navigate", Page: "escalations"},
			"showFailed":      {Kind: "navigate", Page: "failed"},
			"approve":         {Kind: "approval.decide", Params: map[string]any{"decision": "approve"}},
			"deny":            {Kind: "approval.decide", Params: map[string]any{"decision": "deny"}},
		},
	}
}

func mustRaw(s string) []byte { return []byte(s) }
